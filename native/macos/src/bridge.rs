use crate::plist::LaunchConfig;
use serde::Deserialize;
use serde_json::{Value, json};
use std::{
    env,
    fs::{self, File, OpenOptions},
    io::{BufReader, Read, Write},
    os::fd::AsRawFd,
    os::unix::{
        fs::{MetadataExt, OpenOptionsExt, PermissionsExt},
        net::UnixStream,
    },
    path::{Path, PathBuf},
    process::{Child, Command, Stdio},
    sync::{
        Arc, Condvar, Mutex,
        atomic::{AtomicBool, Ordering},
    },
    thread,
    time::{Duration, Instant},
};

const MAX_RESPONSE_BYTES: usize = 32 * 1024 * 1024;
const MAX_STDERR_LOG_BYTES: u64 = 4 * 1024 * 1024;
const DEFAULT_RPC_TIMEOUT: Duration = Duration::from_secs(155);
const RESTART_WINDOW: Duration = Duration::from_secs(30);
const MAX_RESTART_FAILURES: u32 = 3;
const ALREADY_RUNNING_EXIT_CODE: i32 = 23;

pub enum OpenOutcome {
    Ready(Arc<NativeBridge>),
    AlreadyRunning,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ShutdownOutcome {
    Ok,
    BackendGone,
    Failed(String),
}

#[derive(Debug, Deserialize)]
struct StaleSession {
    socket: String,
    token: String,
    #[serde(rename = "backendPid")]
    backend_pid: i32,
    #[serde(default)]
    version: String,
}

#[derive(Clone)]
struct Connection {
    socket: PathBuf,
    token: String,
    exited: Arc<AtomicBool>,
    exit_code: Arc<Mutex<Option<i32>>>,
}

struct BridgeState {
    conn: Option<Connection>,
    restarting: bool,
    shutting_down: bool,
    failures: u32,
    first_failure: Option<Instant>,
}

pub struct NativeBridge {
    config: LaunchConfig,
    state: Mutex<BridgeState>,
    restart_cv: Condvar,
    running: AtomicBool,
}

enum CallFailure {
    BackendExited(String),
    Transport { message: String, disconnected: bool },
    Fatal(String),
}

impl CallFailure {
    fn is_retryable(&self) -> bool {
        matches!(self, Self::BackendExited(_) | Self::Transport { .. })
    }

    fn is_backend_gone(&self) -> bool {
        matches!(
            self,
            Self::BackendExited(_) | Self::Transport { disconnected: true, .. }
        )
    }

    fn into_message(self) -> String {
        match self {
            Self::BackendExited(m) | Self::Transport { message: m, .. } | Self::Fatal(m) => m,
        }
    }
}

fn is_disconnect_io_error(kind: std::io::ErrorKind) -> bool {
    matches!(
        kind,
        std::io::ErrorKind::NotFound
            | std::io::ErrorKind::ConnectionRefused
            | std::io::ErrorKind::ConnectionReset
            | std::io::ErrorKind::ConnectionAborted
            | std::io::ErrorKind::BrokenPipe
            | std::io::ErrorKind::UnexpectedEof
    )
}

fn classify_shutdown_call(
    call_result: Result<Value, CallFailure>,
    backend_exited: bool,
) -> ShutdownOutcome {
    match call_result {
        Ok(envelope) => {
            if let Some(msg) = envelope
                .get("error")
                .and_then(|e| e.get("message"))
                .and_then(|v| v.as_str())
                .filter(|s| !s.is_empty())
            {
                return ShutdownOutcome::Failed(msg.to_owned());
            }
            ShutdownOutcome::Ok
        }
        Err(err) if backend_exited || err.is_backend_gone() => ShutdownOutcome::BackendGone,
        Err(err) => ShutdownOutcome::Failed(err.into_message()),
    }
}

impl NativeBridge {
    /// Validates the home directory, retires any stale pre-0.6.112 session,
    /// and preflights `<home>/desktop.lock`. Returns `Ok(true)` if this process
    /// may launch the backend, or `Ok(false)` if another instance owns it.
    pub fn preflight(config: &LaunchConfig) -> Result<bool, String> {
        validate_home_dir(&config.home_dir)?;

        // Retire any stale pre-0.6.112 native-session.json from an older bundle version.
        retire_stale_session(&config.home_dir, &config.bundle_version);

        // Preflight the home lock before spawning the backend so second-instance
        // launches activate the existing instance immediately.
        preflight_home_lock(&config.home_dir)
    }

    /// Spawns the backend helper and waits for readiness after `preflight` has
    /// already confirmed the home lock is free.
    pub fn open_after_preflight(config: LaunchConfig) -> Result<OpenOutcome, String> {
        validate_home_dir(&config.home_dir)?;

        let bridge = Arc::new(Self {
            config,
            state: Mutex::new(BridgeState {
                conn: None,
                restarting: false,
                shutting_down: false,
                failures: 0,
                first_failure: None,
            }),
            restart_cv: Condvar::new(),
            running: AtomicBool::new(true),
        });

        match bridge.spawn_and_wait_ready() {
            Ok(conn) => {
                let mut state = bridge.state.lock().unwrap_or_else(|e| e.into_inner());
                state.conn = Some(conn);
                drop(state);
                Ok(OpenOutcome::Ready(bridge))
            }
            Err(SpawnError::AlreadyRunning) => Ok(OpenOutcome::AlreadyRunning),
            Err(SpawnError::Failed(msg)) => Err(msg),
        }
    }

    pub fn activate_existing(config: &LaunchConfig) {
        let helper = config.resources_dir.join("gopurr-desktop");
        if !helper.is_file() {
            return;
        }
        let mut cmd = Command::new(&helper);
        cmd.arg("--native-activate");
        cmd.args(&config.raw_args);
        cmd.env("GOPURR_HOME", &config.home_dir);
        cmd.env("GOPURR_NATIVE_HOME", &config.home_dir);
        cmd.stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null());
        if let Ok(mut child) = cmd.spawn() {
            let deadline = Instant::now() + Duration::from_secs(10);
            while Instant::now() < deadline {
                match child.try_wait() {
                    Ok(Some(_)) | Err(_) => return,
                    Ok(None) => thread::sleep(Duration::from_millis(25)),
                }
            }
        }
    }

    /// Calls a JSON-RPC method and returns the full response envelope
    /// (`{"result": ...}` or `{"error": {"message": ...}}`), matching the
    /// `desktop.dispatch` contract expected by `native/ui/src/desktop/client.ts`.
    pub fn request(&self, method: &str, params: Value) -> Result<Value, String> {
        let timeout = rpc_timeout(method, &params);
        let mut retried = false;
        loop {
            let conn = self.current_or_restart(None)?;
            match call_unix(&conn.socket, &conn.token, method, &params, timeout, &conn.exited) {
                Ok(envelope) => {
                    self.record_success();
                    return Ok(envelope);
                }
                Err(err) => {
                    if !retried && err.is_retryable() && !self.is_shutting_down() {
                        retried = true;
                        match self.current_or_restart(Some(&conn.socket)) {
                            Ok(_) => continue,
                            Err(restart_err) => return Err(restart_err),
                        }
                    }
                    return Err(err.into_message());
                }
            }
        }
    }

    /// Calls a JSON-RPC method and unwraps `result`, converting `error.message` into `Err`.
    pub fn result(&self, method: &str, params: Value) -> Result<Value, String> {
        let envelope = self.request(method, params)?;
        if let Some(error) = envelope.get("error").filter(|v| !v.is_null()) {
            let msg = error
                .get("message")
                .and_then(|v| v.as_str())
                .filter(|s| !s.is_empty())
                .unwrap_or("Desktop backend request failed");
            return Err(msg.to_owned());
        }
        Ok(envelope.get("result").cloned().unwrap_or(Value::Null))
    }

    pub fn visible(self: &Arc<Self>, visible: bool) {
        let bridge = Arc::clone(self);
        thread::spawn(move || {
            let _ = bridge.result("host.visible", json!({ "visible": visible }));
        });
    }

    pub fn light_released(self: &Arc<Self>) {
        let bridge = Arc::clone(self);
        thread::spawn(move || {
            let _ = bridge.result("host.lightReleased", json!({}));
        });
    }

    pub fn import_url(self: &Arc<Self>, url: String) {
        let bridge = Arc::clone(self);
        thread::spawn(move || {
            let _ = bridge.result("host.importURL", json!({ "url": url }));
        });
    }

    pub fn shutdown(&self, relaunch: bool) -> ShutdownOutcome {
        let conn = {
            let mut state = self.state.lock().unwrap_or_else(|e| e.into_inner());
            state.shutting_down = true;
            state.conn.clone()
        };
        let Some(conn) = conn else {
            self.running.store(false, Ordering::Release);
            return ShutdownOutcome::BackendGone;
        };
        if conn.exited.load(Ordering::Acquire) {
            self.running.store(false, Ordering::Release);
            return ShutdownOutcome::BackendGone;
        }
        let call_result = call_unix(
            &conn.socket,
            &conn.token,
            "host.shutdown",
            &json!({ "relaunch": relaunch }),
            Duration::from_secs(25),
            &conn.exited,
        );
        let outcome = classify_shutdown_call(call_result, conn.exited.load(Ordering::Acquire));
        match &outcome {
            ShutdownOutcome::Ok | ShutdownOutcome::BackendGone => {
                self.running.store(false, Ordering::Release);
            }
            ShutdownOutcome::Failed(_) => {
                let mut state = self.state.lock().unwrap_or_else(|e| e.into_inner());
                state.shutting_down = false;
            }
        }
        outcome
    }

    pub fn stop_events(&self) {
        self.running.store(false, Ordering::Release);
    }

    pub fn start_event_loop<F>(self: &Arc<Self>, on_event: F)
    where
        F: Fn(Value) + Send + 'static,
    {
        let bridge = Arc::clone(self);
        if let Err(err) = thread::Builder::new()
            .name("gopurr-events".into())
            .spawn(move || {
                let mut after: u64 = 0;
                while bridge.running.load(Ordering::Acquire) {
                    let started = Instant::now();
                    match bridge.result("host.events", json!({ "after": after, "waitMs": 15000 })) {
                        Ok(Value::Array(events)) => {
                            if events.is_empty() {
                                if started.elapsed() < Duration::from_millis(200) {
                                    thread::sleep(Duration::from_millis(400));
                                }
                                continue;
                            }
                            for event in events {
                                if let Some(id) = event.get("id").and_then(|v| v.as_u64()) {
                                    after = after.max(id);
                                }
                                let is_quit =
                                    event.get("kind").and_then(|v| v.as_str()) == Some("quit");
                                on_event(event);
                                if is_quit {
                                    return;
                                }
                            }
                        }
                        Ok(_) => {
                            if started.elapsed() < Duration::from_millis(200) {
                                thread::sleep(Duration::from_millis(400));
                            }
                        }
                        Err(msg) => {
                            if !bridge.running.load(Ordering::Acquire) {
                                return;
                            }
                            if bridge.is_shutting_down() {
                                // A shutdown request is in flight: pause quietly so a
                                // canceled/failed quit does not kill the event loop or
                                // flash a spurious error.
                                thread::sleep(Duration::from_millis(250));
                                continue;
                            }
                            on_event(json!({ "kind": "error", "value": msg }));
                            thread::sleep(Duration::from_secs(1));
                        }
                    }
                }
            })
        {
            if let Ok(mut log_file) = open_stderr_log(&self.config.home_dir) {
                let _ = writeln!(
                    log_file,
                    "[gopurr-macos] cannot spawn event loop thread: {err}"
                );
            }
        }
    }

    fn is_shutting_down(&self) -> bool {
        self.state
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .shutting_down
    }

    fn record_success(&self) {
        let mut state = self.state.lock().unwrap_or_else(|e| e.into_inner());
        if state
            .first_failure
            .is_some_and(|t| t.elapsed() >= RESTART_WINDOW)
        {
            state.failures = 0;
            state.first_failure = None;
        }
    }

    fn current_or_restart(&self, failed_socket: Option<&Path>) -> Result<Connection, String> {
        let mut state = self.state.lock().unwrap_or_else(|e| e.into_inner());
        loop {
            if state.shutting_down {
                return Err("Desktop backend exited".to_owned());
            }
            if state.restarting {
                state = self
                    .restart_cv
                    .wait(state)
                    .unwrap_or_else(|e| e.into_inner());
                continue;
            }
            if let Some(conn) = &state.conn {
                let same_failed = failed_socket.is_some_and(|s| s == conn.socket);
                if !same_failed && !conn.exited.load(Ordering::Acquire) {
                    return Ok(conn.clone());
                }
            }

            let now = Instant::now();
            match state.first_failure {
                Some(first) if now.duration_since(first) < RESTART_WINDOW => {
                    state.failures += 1;
                }
                _ => {
                    state.first_failure = Some(now);
                    state.failures = 1;
                }
            }
            if state.failures > MAX_RESTART_FAILURES {
                return Err(
                    "The desktop service exited again. Quit Gopurr and reopen it.".to_owned(),
                );
            }

            state.restarting = true;
            drop(state);

            let spawned = self.spawn_and_wait_ready();

            let mut state = self.state.lock().unwrap_or_else(|e| e.into_inner());
            state.restarting = false;
            match spawned {
                Ok(conn) => {
                    state.conn = Some(conn.clone());
                    self.restart_cv.notify_all();
                    return Ok(conn);
                }
                Err(SpawnError::AlreadyRunning) => {
                    self.restart_cv.notify_all();
                    return Err("Another Gopurr instance is already running.".to_owned());
                }
                Err(SpawnError::Failed(msg)) => {
                    self.restart_cv.notify_all();
                    return Err(msg);
                }
            }
        }
    }

    fn spawn_and_wait_ready(&self) -> Result<Connection, SpawnError> {
        let helper = self.config.resources_dir.join("gopurr-desktop");
        if !helper.is_file() {
            return Err(SpawnError::Failed(format!(
                "Desktop helper not found at {}",
                helper.display()
            )));
        }

        let dir = create_rpc_dir().map_err(SpawnError::Failed)?;
        let token = random_hex(32).map_err(|e| {
            let _ = fs::remove_dir_all(&dir);
            SpawnError::Failed(e)
        })?;
        let auth_path = dir.join("auth");
        if let Err(err) = write_secret_file(&auth_path, &token) {
            let _ = fs::remove_dir_all(&dir);
            return Err(SpawnError::Failed(err));
        }
        let socket_path = dir.join("rpc");
        let stderr_file = open_stderr_log(&self.config.home_dir).map_err(|e| {
            let _ = fs::remove_dir_all(&dir);
            SpawnError::Failed(e)
        })?;

        let mut cmd = Command::new(&helper);
        cmd.arg("--native-backend")
            .arg("--home")
            .arg(&self.config.home_dir)
            .arg("--socket")
            .arg(&socket_path)
            .arg("--token-file")
            .arg(&auth_path)
            .arg("--frontend")
            .arg(&self.config.exe_path)
            .arg("--parent")
            .arg(std::process::id().to_string())
            .arg("--wait-for-frontend-exit")
            .arg("--frontend-tray");
        if self.config.is_production_home {
            cmd.arg("--production-home");
        }
        cmd.stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::from(stderr_file));

        let child = cmd.spawn().map_err(|e| {
            let _ = fs::remove_dir_all(&dir);
            SpawnError::Failed(format!("Cannot start desktop backend: {e}"))
        })?;

        let child_pid = child.id() as libc::pid_t;
        let exited = Arc::new(AtomicBool::new(false));
        let exit_code = Arc::new(Mutex::new(None));
        if let Err(err) = spawn_child_waiter(
            child,
            self.config.home_dir.clone(),
            dir.clone(),
            Arc::clone(&exited),
            Arc::clone(&exit_code),
        ) {
            unsafe {
                libc::kill(child_pid, libc::SIGTERM);
            }
            let _ = fs::remove_dir_all(&dir);
            return Err(SpawnError::Failed(err));
        }

        let conn = Connection {
            socket: socket_path,
            token,
            exited,
            exit_code,
        };

        let deadline = Instant::now() + Duration::from_secs(30);
        while Instant::now() < deadline {
            if conn.exited.load(Ordering::Acquire) {
                let code = *conn.exit_code.lock().unwrap_or_else(|e| e.into_inner());
                if code == Some(ALREADY_RUNNING_EXIT_CODE) {
                    return Err(SpawnError::AlreadyRunning);
                }
                let message = match code {
                    Some(c) => format!("Desktop backend exited (code {c})"),
                    None => "Desktop backend exited".to_owned(),
                };
                return Err(SpawnError::Failed(with_stderr_tail(
                    &self.config.home_dir,
                    message,
                )));
            }
            if let Ok(envelope) = call_unix(
                &conn.socket,
                &conn.token,
                "host.ping",
                &json!({}),
                Duration::from_secs(1),
                &conn.exited,
            ) && envelope
                .get("result")
                .and_then(|r| r.get("ready"))
                .and_then(|v| v.as_bool())
                == Some(true)
            {
                return Ok(conn);
            }
            thread::sleep(Duration::from_millis(50));
        }

        // Avoid leaving an unready helper orphaned if readiness timed out.
        if !conn.exited.load(Ordering::Acquire) {
            let _ = call_unix(
                &conn.socket,
                &conn.token,
                "host.shutdown",
                &json!({}),
                Duration::from_secs(2),
                &conn.exited,
            );
            if !conn.exited.load(Ordering::Acquire) && child_pid > 0 {
                unsafe {
                    libc::kill(child_pid, libc::SIGINT);
                }
                let kill_deadline = Instant::now() + Duration::from_millis(500);
                while Instant::now() < kill_deadline && !conn.exited.load(Ordering::Acquire) {
                    thread::sleep(Duration::from_millis(25));
                }
                if !conn.exited.load(Ordering::Acquire) {
                    unsafe {
                        libc::kill(child_pid, libc::SIGKILL);
                    }
                }
            }
        }
        Err(SpawnError::Failed(with_stderr_tail(
            &self.config.home_dir,
            "Timed out waiting for desktop backend".to_owned(),
        )))
    }
}

enum SpawnError {
    AlreadyRunning,
    Failed(String),
}

fn spawn_child_waiter(
    mut child: Child,
    home_dir: PathBuf,
    rpc_dir: PathBuf,
    exited: Arc<AtomicBool>,
    exit_code: Arc<Mutex<Option<i32>>>,
) -> Result<(), String> {
    thread::Builder::new()
        .name("gopurr-backend-wait".into())
        .spawn(move || {
            let status = child.wait();
            let code = status.as_ref().ok().and_then(|s| s.code());
            *exit_code.lock().unwrap_or_else(|e| e.into_inner()) = code;
            exited.store(true, Ordering::Release);
            let _ = fs::remove_dir_all(&rpc_dir);
            if let Ok(status) = status
                && !status.success()
                && status.code() != Some(ALREADY_RUNNING_EXIT_CODE)
            {
                if let Ok(mut log_file) = open_stderr_log(&home_dir) {
                    let _ = writeln!(log_file, "[gopurr-macos] backend exited: {status}");
                }
            }
        })
        .map(|_| ())
        .map_err(|err| format!("Cannot spawn backend waiter thread: {err}"))
}

pub fn rpc_timeout(method: &str, params: &Value) -> Duration {
    if method == "host.events" {
        let wait_ms = params
            .get("waitMs")
            .and_then(|v| v.as_u64())
            .unwrap_or(0);
        if wait_ms > 0 {
            return Duration::from_millis(wait_ms.min(20_000) + 5_000);
        }
        return Duration::from_secs(2);
    }
    DEFAULT_RPC_TIMEOUT
}

fn call_unix(
    socket: &Path,
    token: &str,
    method: &str,
    params: &Value,
    timeout: Duration,
    exited: &AtomicBool,
) -> Result<Value, CallFailure> {
    if exited.load(Ordering::Acquire) {
        return Err(CallFailure::BackendExited(
            "Desktop backend exited".to_owned(),
        ));
    }

    let mut stream = UnixStream::connect(socket).map_err(|err| {
        if exited.load(Ordering::Acquire) {
            CallFailure::BackendExited("Desktop backend exited".to_owned())
        } else {
            CallFailure::Transport {
                disconnected: is_disconnect_io_error(err.kind()),
                message: format!("transport: {err}"),
            }
        }
    })?;
    let _ = stream.set_read_timeout(Some(timeout));
    let _ = stream.set_write_timeout(Some(timeout));

    let payload = json!({
        "token": token,
        "method": method,
        "params": params,
    });
    let mut line = serde_json::to_vec(&payload)
        .map_err(|e| CallFailure::Fatal(format!("encode rpc request: {e}")))?;
    line.push(b'\n');

    // CRITICAL: Do NOT call stream.shutdown(Shutdown::Write)!
    // Go's nativehost RPC server monitors client reads and cancels the request
    // context on client EOF. Write the newline-terminated JSON, flush, and read
    // until the server closes the connection.
    stream.write_all(&line).map_err(|err| {
        if exited.load(Ordering::Acquire) {
            CallFailure::BackendExited("Desktop backend exited".to_owned())
        } else {
            CallFailure::Transport {
                disconnected: is_disconnect_io_error(err.kind()),
                message: format!("transport: {err}"),
            }
        }
    })?;
    stream.flush().map_err(|err| {
        if exited.load(Ordering::Acquire) {
            CallFailure::BackendExited("Desktop backend exited".to_owned())
        } else {
            CallFailure::Transport {
                disconnected: is_disconnect_io_error(err.kind()),
                message: format!("transport: {err}"),
            }
        }
    })?;

    let mut response = Vec::new();
    let mut limited = BufReader::new(stream).take((MAX_RESPONSE_BYTES + 1) as u64);
    limited.read_to_end(&mut response).map_err(|err| {
        if exited.load(Ordering::Acquire) {
            CallFailure::BackendExited("Desktop backend exited".to_owned())
        } else {
            CallFailure::Transport {
                disconnected: is_disconnect_io_error(err.kind()),
                message: format!("transport: {err}"),
            }
        }
    })?;

    if response.len() > MAX_RESPONSE_BYTES {
        return Err(CallFailure::Fatal(
            "Desktop backend response exceeded 32 MiB limit".to_owned(),
        ));
    }
    if response.is_empty() {
        return Err(if exited.load(Ordering::Acquire) {
            CallFailure::BackendExited("Desktop backend exited".to_owned())
        } else {
            CallFailure::Transport {
                message: "EOF".to_owned(),
                disconnected: true,
            }
        });
    }

    serde_json::from_slice(&response)
        .map_err(|err| CallFailure::Fatal(format!("decode rpc response: {err}")))
}

pub fn validate_home_dir(home_dir: &Path) -> Result<(), String> {
    if !home_dir.is_absolute() {
        return Err(format!(
            "Refusing non-absolute Gopurr home directory: {}",
            home_dir.display()
        ));
    }
    let cleaned = normalize_path(home_dir);
    let forbidden_system = [Path::new("/"), Path::new("/tmp"), Path::new("/private/tmp")];
    if forbidden_system.iter().any(|p| *p == cleaned) {
        return Err(format!(
            "Refusing unsafe Gopurr home directory: {}",
            cleaned.display()
        ));
    }
    if let Ok(user_home) = env::var("HOME") {
        let user_home = normalize_path(Path::new(&user_home));
        if cleaned == user_home {
            return Err(format!(
                "Refusing user home root as Gopurr home directory: {}",
                cleaned.display()
            ));
        }
    }
    Ok(())
}

fn normalize_path(path: &Path) -> PathBuf {
    let mut out = PathBuf::new();
    for component in path.components() {
        match component {
            std::path::Component::ParentDir => {
                out.pop();
            }
            std::path::Component::CurDir => {}
            other => out.push(other.as_os_str()),
        }
    }
    out
}

/// Preflights `<home>/desktop.lock` with non-blocking `flock` retries (up to 1500ms).
/// Returns `Ok(true)` if free, `Ok(false)` if another instance holds the lock.
pub fn preflight_home_lock(home_dir: &Path) -> Result<bool, String> {
    fs::create_dir_all(home_dir)
        .map_err(|e| format!("Cannot create home directory {}: {e}", home_dir.display()))?;
    let _ = fs::set_permissions(home_dir, fs::Permissions::from_mode(0o700));

    let lock_path = home_dir.join("desktop.lock");
    let file = OpenOptions::new()
        .read(true)
        .write(true)
        .create(true)
        .mode(0o600)
        .custom_flags(libc::O_CLOEXEC | libc::O_NOFOLLOW)
        .open(&lock_path)
        .map_err(|e| format!("Cannot open {}: {e}", lock_path.display()))?;

    let meta = file
        .metadata()
        .map_err(|e| format!("Cannot stat {}: {e}", lock_path.display()))?;
    if !meta.file_type().is_file() {
        return Err(format!("{} is not a regular file", lock_path.display()));
    }
    let fd = file.as_raw_fd();
    unsafe {
        libc::fchmod(fd, 0o600);
    }

    let deadline = Instant::now() + Duration::from_millis(1500);
    loop {
        let rc = unsafe { libc::flock(fd, libc::LOCK_EX | libc::LOCK_NB) };
        if rc == 0 {
            unsafe {
                libc::flock(fd, libc::LOCK_UN);
            }
            return Ok(true);
        }
        let err = std::io::Error::last_os_error();
        let errno = err.raw_os_error().unwrap_or(0);
        if errno == libc::EWOULDBLOCK || errno == libc::EAGAIN {
            if Instant::now() >= deadline {
                return Ok(false);
            }
            thread::sleep(Duration::from_millis(50));
            continue;
        }
        return Err(format!("Cannot lock {}: {err}", lock_path.display()));
    }
}

fn retire_stale_session(home_dir: &Path, bundle_version: &str) {
    let Some(session) = load_stale_session(home_dir) else {
        return;
    };
    if !should_retire_session(&session.version, bundle_version) {
        return;
    }
    let never_exited = AtomicBool::new(false);
    let socket = PathBuf::from(&session.socket);
    let ready = call_unix(
        &socket,
        &session.token,
        "host.ping",
        &json!({}),
        Duration::from_secs(2),
        &never_exited,
    )
    .ok()
    .and_then(|v| v.get("result")?.get("ready")?.as_bool())
        == Some(true);
    if !ready {
        return;
    }

    let _ = call_unix(
        &socket,
        &session.token,
        "host.shutdown",
        &json!({}),
        Duration::from_secs(10),
        &never_exited,
    );

    let deadline = Instant::now() + Duration::from_secs(15);
    while Instant::now() < deadline {
        let alive = call_unix(
            &socket,
            &session.token,
            "host.ping",
            &json!({}),
            Duration::from_secs(1),
            &never_exited,
        )
        .is_ok();
        if !alive {
            break;
        }
        thread::sleep(Duration::from_millis(250));
    }

    // Remove native-session.json only if it still refers to the same retired backendPid.
    if let Some(current) = load_stale_session(home_dir)
        && current.backend_pid == session.backend_pid
    {
        let _ = fs::remove_file(home_dir.join("native-session.json"));
    }
}

fn should_retire_session(session_version: &str, bundle_version: &str) -> bool {
    let s = session_version.trim();
    let b = bundle_version.trim();
    !s.is_empty() && s != "dev" && !b.is_empty() && b != "dev" && s != b
}

fn load_stale_session(home_dir: &Path) -> Option<StaleSession> {
    let path = home_dir.join("native-session.json");
    let meta = fs::symlink_metadata(&path).ok()?;
    if !meta.file_type().is_file() {
        return None;
    }
    if meta.len() > 8192 {
        return None;
    }
    if (meta.mode() & 0o077) != 0 {
        return None;
    }
    let uid = unsafe { libc::geteuid() };
    if meta.uid() != uid {
        return None;
    }
    let raw = fs::read_to_string(&path).ok()?;
    let session: StaleSession = serde_json::from_str(&raw).ok()?;
    if session.socket.is_empty() || session.token.is_empty() {
        return None;
    }
    Some(session)
}

fn create_rpc_dir() -> Result<PathBuf, String> {
    for _ in 0..16 {
        let suffix = random_hex(3)?;
        let dir = PathBuf::from(format!("/tmp/gp-nsh-{suffix}"));
        match fs::create_dir(&dir) {
            Ok(()) => {
                fs::set_permissions(&dir, fs::Permissions::from_mode(0o700))
                    .map_err(|e| format!("chmod rpc dir: {e}"))?;
                return Ok(dir);
            }
            Err(err) if err.kind() == std::io::ErrorKind::AlreadyExists => continue,
            Err(err) => return Err(format!("Cannot create rpc dir {}: {err}", dir.display())),
        }
    }
    Err("Cannot allocate unique rpc socket directory".to_owned())
}

fn write_secret_file(path: &Path, content: &str) -> Result<(), String> {
    let mut file = OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o600)
        .custom_flags(libc::O_CLOEXEC | libc::O_NOFOLLOW)
        .open(path)
        .map_err(|e| format!("Cannot create auth token file: {e}"))?;
    file.write_all(content.as_bytes())
        .map_err(|e| format!("Cannot write auth token file: {e}"))?;
    file.flush()
        .map_err(|e| format!("Cannot flush auth token file: {e}"))?;
    Ok(())
}

fn open_stderr_log(home_dir: &Path) -> Result<File, String> {
    let path = home_dir.join("backend-stderr.log");
    let truncate = fs::metadata(&path)
        .map(|m| m.len() > MAX_STDERR_LOG_BYTES)
        .unwrap_or(false);
    let file = OpenOptions::new()
        .create(true)
        .write(true)
        .truncate(truncate)
        .append(!truncate)
        .mode(0o600)
        .custom_flags(libc::O_CLOEXEC)
        .open(&path)
        .map_err(|e| format!("Cannot open {}: {e}", path.display()))?;
    unsafe {
        libc::fchmod(file.as_raw_fd(), 0o600);
    }
    Ok(file)
}

fn with_stderr_tail(home_dir: &Path, message: String) -> String {
    let path = home_dir.join("backend-stderr.log");
    let Ok(raw) = fs::read(path) else {
        return message;
    };
    let text = String::from_utf8_lossy(&raw);
    let trimmed = text.trim();
    if trimmed.is_empty() {
        return message;
    }
    let mut start = trimmed.len().saturating_sub(1200);
    while start < trimmed.len() && !trimmed.is_char_boundary(start) {
        start += 1;
    }
    format!("{message}: {}", &trimmed[start..])
}

fn random_hex(num_bytes: usize) -> Result<String, String> {
    let mut buf = vec![0u8; num_bytes];
    let mut urandom =
        File::open("/dev/urandom").map_err(|e| format!("Cannot open /dev/urandom: {e}"))?;
    urandom
        .read_exact(&mut buf)
        .map_err(|e| format!("Cannot read /dev/urandom: {e}"))?;
    let mut out = String::with_capacity(num_bytes * 2);
    for b in buf {
        out.push_str(&format!("{b:02x}"));
    }
    Ok(out)
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::{
        io::{BufRead, BufReader},
        os::unix::net::UnixListener,
    };

    #[test]
    fn rpc_timeout_clamps_host_events() {
        assert_eq!(
            rpc_timeout("host.events", &json!({ "waitMs": 0 })),
            Duration::from_secs(2)
        );
        assert_eq!(
            rpc_timeout("host.events", &json!({ "waitMs": 15000 })),
            Duration::from_secs(20)
        );
        assert_eq!(
            rpc_timeout("host.events", &json!({ "waitMs": 999999 })),
            Duration::from_secs(25)
        );
        assert_eq!(
            rpc_timeout("desktop.snapshot", &json!({})),
            Duration::from_secs(155)
        );
    }

    #[test]
    fn home_dir_validation_rejects_unsafe_paths() {
        assert!(validate_home_dir(Path::new("relative/home")).is_err());
        assert!(validate_home_dir(Path::new("/")).is_err());
        assert!(validate_home_dir(Path::new("/tmp")).is_err());
        assert!(validate_home_dir(Path::new("/private/tmp")).is_err());
        if let Ok(home) = env::var("HOME") {
            assert!(validate_home_dir(Path::new(&home)).is_err());
        }
        assert!(validate_home_dir(Path::new("/tmp/gopurr-valid-home")).is_ok());
    }

    #[test]
    fn stale_session_version_check() {
        assert!(should_retire_session("0.6.110", "0.6.112"));
        assert!(!should_retire_session("0.6.112", "0.6.112"));
        assert!(!should_retire_session("dev", "0.6.112"));
        assert!(!should_retire_session("0.6.112", "dev"));
        assert!(!should_retire_session("", "0.6.112"));
    }

    #[test]
    fn unix_rpc_does_not_half_close_write_before_server_reply() {
        let dir = create_rpc_dir().unwrap();
        let sock = dir.join("rpc");
        let listener = UnixListener::bind(&sock).unwrap();

        let server = thread::spawn(move || {
            let (mut conn, _) = listener.accept().unwrap();
            let mut reader = BufReader::new(conn.try_clone().unwrap());
            let mut line = String::new();
            reader.read_line(&mut line).unwrap();
            let req: Value = serde_json::from_str(&line).unwrap();
            assert_eq!(req["token"], "secret-token");
            assert_eq!(req["method"], "host.ping");

            // Emulate Go nativehost's cancellation watcher: a non-blocking read
            // right after the newline MUST return WouldBlock (NOT Ok(0) EOF!).
            conn.set_nonblocking(true).unwrap();
            let mut extra = [0u8; 1];
            match conn.read(&mut extra) {
                Err(err) if err.kind() == std::io::ErrorKind::WouldBlock => {}
                other => panic!("unexpected read result (client half-closed?): {other:?}"),
            }
            conn.set_nonblocking(false).unwrap();

            conn.write_all(br#"{"result":{"ready":true}}"#).unwrap();
            conn.flush().unwrap();
        });

        let exited = AtomicBool::new(false);
        let reply = call_unix(
            &sock,
            "secret-token",
            "host.ping",
            &json!({}),
            Duration::from_secs(2),
            &exited,
        )
        .unwrap_or_else(|e| panic!("rpc failed: {}", e.into_message()));
        assert_eq!(reply["result"]["ready"], true);

        server.join().unwrap();
        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn preflight_lock_detects_busy_lock_file() {
        let dir = create_rpc_dir().unwrap();
        assert!(preflight_home_lock(&dir).unwrap());

        let lock_file = OpenOptions::new()
            .read(true)
            .write(true)
            .open(dir.join("desktop.lock"))
            .unwrap();
        let rc = unsafe { libc::flock(lock_file.as_raw_fd(), libc::LOCK_EX | libc::LOCK_NB) };
        assert_eq!(rc, 0);

        assert!(!preflight_home_lock(&dir).unwrap());
        drop(lock_file);
        assert!(preflight_home_lock(&dir).unwrap());

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn shutdown_outcome_classifies_ok_gone_and_real_errors() {
        assert_eq!(
            classify_shutdown_call(Ok(json!({ "result": { "ok": true } })), false),
            ShutdownOutcome::Ok
        );
        assert_eq!(
            classify_shutdown_call(
                Ok(json!({ "error": { "message": "failed to restore system proxy" } })),
                false,
            ),
            ShutdownOutcome::Failed("failed to restore system proxy".to_owned())
        );
        assert_eq!(
            classify_shutdown_call(
                Err(CallFailure::BackendExited("Desktop backend exited".into())),
                false,
            ),
            ShutdownOutcome::BackendGone
        );
        assert_eq!(
            classify_shutdown_call(
                Err(CallFailure::Transport {
                    message: "EOF".into(),
                    disconnected: true,
                }),
                false,
            ),
            ShutdownOutcome::BackendGone
        );
        assert_eq!(
            classify_shutdown_call(
                Err(CallFailure::Transport {
                    message: "transport: timed out".into(),
                    disconnected: false,
                }),
                false,
            ),
            ShutdownOutcome::Failed("transport: timed out".to_owned())
        );
        // Even a non-disconnect transport error becomes BackendGone if the
        // backend process has already exited.
        assert_eq!(
            classify_shutdown_call(
                Err(CallFailure::Transport {
                    message: "transport: timed out".into(),
                    disconnected: false,
                }),
                true,
            ),
            ShutdownOutcome::BackendGone
        );
        assert!(is_disconnect_io_error(std::io::ErrorKind::ConnectionRefused));
        assert!(is_disconnect_io_error(std::io::ErrorKind::NotFound));
        assert!(is_disconnect_io_error(std::io::ErrorKind::BrokenPipe));
        assert!(!is_disconnect_io_error(std::io::ErrorKind::TimedOut));
    }
}
