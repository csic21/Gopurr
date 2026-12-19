use serde_json::{Value, json};
use std::os::unix::fs::PermissionsExt;
use std::{
    fs,
    io::{Read, Write},
    os::unix::net::UnixStream,
    path::{Path, PathBuf},
    process::{Child, Command},
    sync::Arc,
    thread,
    time::{Duration, Instant},
};
use tempfile::TempDir;

pub type Result<T> = std::result::Result<T, String>;

pub struct Session {
    pub bridge: Arc<Bridge>,
    pub child: Child,
    _dir: TempDir,
}

pub struct Bridge {
    socket: PathBuf,
    token: String,
}

impl Session {
    pub fn start(root: &Path, home: &Path) -> Result<Option<Self>> {
        let dir = tempfile::Builder::new()
            .prefix("gp-")
            .permissions(fs::Permissions::from_mode(0o700))
            .tempdir_in("/tmp")
            .map_err(|e| e.to_string())?;
        let mut bytes = [0u8; 32];
        fs::File::open("/dev/urandom")
            .and_then(|mut f| f.read_exact(&mut bytes))
            .map_err(|e| e.to_string())?;
        let token: String = bytes.iter().map(|v| format!("{v:02x}")).collect();
        let file = dir.path().join("token");
        use std::os::unix::fs::OpenOptionsExt;
        fs::OpenOptions::new()
            .write(true)
            .create_new(true)
            .mode(0o600)
            .open(&file)
            .and_then(|mut f| f.write_all(token.as_bytes()))
            .map_err(|e| e.to_string())?;
        let socket = dir.path().join("native.sock");
        let backend = root.join("gopurr-desktop");
        let mut child = Command::new(&backend)
            .args(["--native-backend", "--production-home", "--frontend-tray"])
            .arg("--home")
            .arg(home)
            .arg("--socket")
            .arg(&socket)
            .arg("--token-file")
            .arg(file)
            .arg("--frontend")
            .arg(root.join("gopurr"))
            .arg("--parent")
            .arg(std::process::id().to_string())
            .spawn()
            .map_err(|e| e.to_string())?;
        let bridge = Arc::new(Bridge { socket, token });
        let start = Instant::now();
        loop {
            if let Some(status) = child.try_wait().map_err(|e| e.to_string())? {
                if status.code() == Some(23) {
                    let status = Command::new(backend)
                        .arg("--native-activate")
                        .args(std::env::args_os().skip(1))
                        .status()
                        .map_err(|e| e.to_string())?;
                    if status.success() {
                        return Ok(None);
                    }
                }
                return Err(format!("desktop backend exited: {status}"));
            }
            if bridge.socket.exists() && bridge.result("host.ping", json!({})).is_ok() {
                break;
            }
            if start.elapsed() > Duration::from_secs(30) {
                return Err("backend startup timed out".into());
            }
            thread::sleep(Duration::from_millis(60));
        }
        Ok(Some(Self {
            bridge,
            child,
            _dir: dir,
        }))
    }
}

impl Bridge {
    pub fn request(&self, method: &str, params: Value) -> Result<Value> {
        let mut stream = UnixStream::connect(&self.socket).map_err(|e| e.to_string())?;
        let limit = Some(Duration::from_secs(155));
        stream
            .set_read_timeout(limit)
            .and_then(|_| stream.set_write_timeout(limit))
            .map_err(|e| e.to_string())?;
        let req = json!({"token":self.token,"method":method,"params":params});
        serde_json::to_writer(&mut stream, &req).map_err(|e| e.to_string())?;
        let mut data = Vec::new();
        const MAX: u64 = 32 << 20;
        stream
            .take(MAX + 1)
            .read_to_end(&mut data)
            .map_err(|e| e.to_string())?;
        if data.len() as u64 > MAX {
            return Err("desktop response too large".into());
        }
        serde_json::from_slice(&data).map_err(|e| e.to_string())
    }
    pub fn result(&self, method: &str, params: Value) -> Result<Value> {
        let mut reply = self.request(method, params)?;
        if let Some(message) = reply["error"]["message"].as_str() {
            return Err(message.into());
        }
        Ok(reply["result"].take())
    }
}
