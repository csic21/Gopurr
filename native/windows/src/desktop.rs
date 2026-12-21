use crate::bridge::NativeBridge;
use nsh_engine::{HostChannel, Policy, parse_capabilities};
use nsh_platform_windows::{App, AppOptions, AppView, Appearance, AssetBase, Bundle};
use serde_json::{Value, json};
use std::{
    cell::{Cell, RefCell},
    path::{Path, PathBuf},
    rc::Rc,
    sync::{
        Arc,
        atomic::{AtomicBool, Ordering},
    },
    thread,
    time::Duration,
};
use windows::{
    Win32::{
        Foundation::{ERROR_SUCCESS, HWND, LPARAM, LRESULT, POINT, RECT, WPARAM},
        System::{
            Ole::{OleInitialize, OleUninitialize},
            Registry::{HKEY_CURRENT_USER, RRF_RT_REG_DWORD, RegGetValueW},
            Threading::{
                GetCurrentProcessId, OpenProcess, PROCESS_SYNCHRONIZE, WaitForSingleObject,
            },
        },
        UI::{
            HiDpi::{
                AdjustWindowRectExForDpi, DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2,
                GetDpiForWindow, GetSystemMetricsForDpi, SetProcessDpiAwarenessContext,
            },
            Shell::{
                DefSubclassProc, NIF_ICON, NIF_MESSAGE, NIF_SHOWTIP, NIF_TIP, NIM_ADD, NIM_DELETE,
                NIM_MODIFY, NIN_SELECT, NOTIFY_ICON_DATA_FLAGS, NOTIFYICONDATAW,
                RemoveWindowSubclass, SetCurrentProcessExplicitAppUserModelID, SetWindowSubclass,
                Shell_NotifyIconW,
            },
            WindowsAndMessaging::*,
        },
    },
    core::{BOOL, HSTRING, PCWSTR, w},
};

// Enabled only for a disposable acceptance session. Never record RPC payloads
// or credentials: lifecycle, page names and engine failures are sufficient.
fn trace(message: &str) {
    use std::io::Write;
    if let Ok(path) = std::env::var("GOPURR_NATIVE_SESSION_OUTPUT") {
        let path = PathBuf::from(path).with_extension("host.log");
        if let Ok(mut file) = std::fs::OpenOptions::new()
            .create(true)
            .append(true)
            .open(path)
        {
            let _ = writeln!(
                file,
                "pid={} {:?} {message}",
                std::process::id(),
                std::time::SystemTime::now()
            );
        }
    }
}
struct DiagnosticLogger;
impl log::Log for DiagnosticLogger {
    fn enabled(&self, metadata: &log::Metadata<'_>) -> bool {
        metadata.level() <= diagnostic_level()
    }
    fn log(&self, record: &log::Record<'_>) {
        if self.enabled(record.metadata()) {
            trace(&format!(
                "{} {}: {}",
                record.level(),
                record.target(),
                record.args()
            ));
        }
    }
    fn flush(&self) {}
}
static LOGGER: DiagnosticLogger = DiagnosticLogger;

fn perf_diagnostics() -> bool {
    std::env::var_os("GOPURR_NATIVE_PERF").is_some()
}

fn diagnostic_level() -> log::Level {
    if perf_diagnostics() {
        log::Level::Info
    } else {
        log::Level::Warn
    }
}

const EVENT: u32 = WM_APP + 0x47;
const TRAY: u32 = WM_APP + 0x48;
const TRAY_TIMER: usize = 0x4751;
const TRAY_TIP: &str = "Gopurr · 左键显示窗口，右键打开菜单";

// Keep the original number for the "main" tray icon: Windows remembers whether
// the user shows an icon in the notification area by its executable and id.
const fn tray_number(id: &str) -> u32 {
    let bytes = id.as_bytes();
    let mut hash = 2166136261u32;
    let mut i = 0;
    while i < bytes.len() {
        hash ^= bytes[i] as u32;
        hash = hash.wrapping_mul(16777619);
        i += 1;
    }
    hash | (1 << 31)
}
const TRAY_ID: u32 = tray_number("main");
const CHANNELS: &[&str] = &[
    "desktop.dispatch",
    "desktop.file.open",
    "desktop.file.save",
    "desktop.clipboard.write",
    "desktop.openURL",
    "desktop.reveal",
    "desktop.window.close",
    "desktop.window.restart",
    "desktop.window.dirty",
    "desktop.window.repaint",
];
fn taskbar_dark() -> bool {
    let mut light = 0u32;
    let mut size = std::mem::size_of::<u32>() as u32;
    let status = unsafe {
        RegGetValueW(
            HKEY_CURRENT_USER,
            w!("Software\\Microsoft\\Windows\\CurrentVersion\\Themes\\Personalize"),
            w!("SystemUsesLightTheme"),
            RRF_RT_REG_DWORD,
            None,
            Some((&mut light as *mut u32).cast()),
            Some(&mut size),
        )
    };
    status == ERROR_SUCCESS && light == 0
}

fn load_icon_file(path: &Path, size: i32) -> Result<HICON, String> {
    let path = HSTRING::from(path.to_string_lossy().as_ref());
    unsafe {
        LoadImageW(
            None,
            PCWSTR(path.as_ptr()),
            IMAGE_ICON,
            size,
            size,
            LR_LOADFROMFILE,
        )
        .map(|handle| HICON(handle.0))
        .map_err(|error| error.to_string())
    }
}

struct TrayIcon {
    id: u32,
    light: HICON,
    dark: HICON,
    appearance_dark: Cell<bool>,
    added: Cell<bool>,
}
impl TrayIcon {
    fn new(root: &Path, hwnd: HWND) -> Result<Self, String> {
        let dpi = unsafe { GetDpiForWindow(hwnd) }.max(96);
        let size = unsafe { GetSystemMetricsForDpi(SM_CXSMICON, dpi) }.max(16);
        let fallback = load_icon_file(&root.join("Gopurr.ico"), size).ok();
        let light = load_icon_file(&root.join("tray-windows-light.ico"), size).or_else(|_| {
            fallback.ok_or_else(|| String::from("tray-windows-light.ico unavailable"))
        })?;
        let dark = load_icon_file(&root.join("tray-windows-dark.ico"), size).unwrap_or(light);
        Ok(Self {
            id: TRAY_ID,
            light,
            dark,
            appearance_dark: Cell::new(taskbar_dark()),
            added: Cell::new(false),
        })
    }
    fn icon(&self) -> HICON {
        if self.appearance_dark.get() {
            self.dark
        } else {
            self.light
        }
    }
    fn data(&self, hwnd: HWND, flags: NOTIFY_ICON_DATA_FLAGS) -> NOTIFYICONDATAW {
        let mut data = NOTIFYICONDATAW {
            cbSize: std::mem::size_of::<NOTIFYICONDATAW>() as u32,
            hWnd: hwnd,
            uID: self.id,
            uFlags: flags | NIF_MESSAGE | NIF_ICON | NIF_TIP | NIF_SHOWTIP,
            uCallbackMessage: TRAY,
            hIcon: self.icon(),
            ..Default::default()
        };
        let tip: Vec<u16> = TRAY_TIP.encode_utf16().take(127).collect();
        data.szTip[..tip.len()].copy_from_slice(&tip);
        data
    }
    fn add(&self, hwnd: HWND) -> bool {
        let data = self.data(hwnd, NIF_MESSAGE);
        let added = unsafe { Shell_NotifyIconW(NIM_ADD, &data) }.as_bool();
        self.added.set(added);
        if !added {
            trace("tray add failed");
        }
        added
    }
    fn refresh(&self, hwnd: HWND) {
        let dark = taskbar_dark();
        if self.appearance_dark.replace(dark) == dark || !self.added.get() {
            return;
        }
        let data = self.data(hwnd, NIF_ICON);
        if !unsafe { Shell_NotifyIconW(NIM_MODIFY, &data) }.as_bool() {
            trace("tray appearance update failed");
        }
    }
    fn remove(&self, hwnd: HWND) {
        if !self.added.replace(false) {
            return;
        }
        let data = self.data(hwnd, NIF_MESSAGE);
        let _ = unsafe { Shell_NotifyIconW(NIM_DELETE, &data) };
    }
}

fn append_tray_items(menu: HMENU, items: &[Value], commands: &mut Vec<String>) {
    for item in items {
        let kind = item["type"].as_str().unwrap_or("");
        if kind == "separator" {
            let _ = unsafe { AppendMenuW(menu, MF_SEPARATOR, 0, PCWSTR::null()) };
            continue;
        }
        let label = item["label"].as_str().unwrap_or("").replace('&', "&&");
        let label: Vec<u16> = label.encode_utf16().chain(Some(0)).collect();
        let mut flags = MF_STRING;
        if item["disabled"].as_bool() == Some(true) {
            flags |= MF_GRAYED;
        }
        if item["checked"].as_bool() == Some(true) {
            flags |= MF_CHECKED;
        }
        if let Some(submenu_items) = item["submenu"].as_array() {
            let Ok(submenu) = (unsafe { CreatePopupMenu() }) else {
                continue;
            };
            append_tray_items(submenu, submenu_items, commands);
            flags |= MF_POPUP;
            let _ = unsafe { AppendMenuW(menu, flags, submenu.0 as usize, PCWSTR(label.as_ptr())) };
            continue;
        }
        match item["command"]
            .as_str()
            .filter(|command| !command.is_empty())
        {
            Some(command) => {
                commands.push(command.to_owned());
                let _ = unsafe { AppendMenuW(menu, flags, commands.len(), PCWSTR(label.as_ptr())) };
            }
            None => {
                let _ = unsafe { AppendMenuW(menu, flags | MF_GRAYED, 0, PCWSTR(label.as_ptr())) };
            }
        }
    }
}

fn build_tray_menu(items: &Value, commands: &mut Vec<String>) -> Option<HMENU> {
    let items = items.as_array()?;
    if items.is_empty() {
        return None;
    }
    let menu = unsafe { CreatePopupMenu() }.ok()?;
    append_tray_items(menu, items, commands);
    Some(menu)
}

struct Window {
    view: Rc<AppView>,
    channel: HostChannel,
    bridge: Arc<NativeBridge>,
    bundle: Bundle,
    home: PathBuf,
    prefs: RefCell<Value>,
    page: RefCell<String>,
    silent_start: bool,
    visible: Cell<bool>,
    loaded: Cell<bool>,
    dirty: Cell<bool>,
    running: Arc<AtomicBool>,
    restart_requested: Arc<AtomicBool>,
    signed_updates: bool,
    tray: RefCell<Option<TrayIcon>>,
    tray_menu_pending: Cell<bool>,
    taskbar_created: u32,
}
impl Window {
    fn app_window(&self) -> Option<HWND> {
        struct Search {
            host: HWND,
            process: u32,
            found: Option<HWND>,
        }
        unsafe extern "system" fn each(window: HWND, data: LPARAM) -> BOOL {
            // SAFETY: `data` is the `Search` that outlives the enumeration.
            let search = unsafe { &mut *(data.0 as *mut Search) };
            if window == search.host {
                return true.into();
            }
            let mut process = 0u32;
            // SAFETY: a plain query with a local out value.
            unsafe { GetWindowThreadProcessId(window, Some(&mut process)) };
            if process != search.process {
                return true.into();
            }
            let mut title = [0u16; 128];
            // SAFETY: a query into a local buffer.
            let len = unsafe { GetWindowTextW(window, &mut title) };
            if String::from_utf16_lossy(&title[..len.max(0) as usize]) == "Gopurr" {
                search.found = Some(window);
                return false.into();
            }
            true.into()
        }
        let mut search = Search {
            host: self.view.hwnd(),
            process: unsafe { GetCurrentProcessId() },
            found: None,
        };
        // SAFETY: `each` only reads its `Search`, which outlives the call.
        unsafe {
            let _ = EnumWindows(Some(each), LPARAM(&mut search as *mut Search as isize));
        }
        search.found
    }
    fn hide(&self) {
        unsafe {
            let _ = ShowWindow(self.view.hwnd(), SW_HIDE);
            if let Some(window) = self.app_window() {
                let _ = ShowWindow(window, SW_HIDE);
            }
        }
        self.visible.set(false);
        self.bridge.visible(false);
    }
    fn show(&self) {
        if !self.loaded.get() {
            params(
                &self.channel,
                &self.page.borrow(),
                !self.silent_start,
                self.signed_updates,
            );
            self.view.load(App::Js(self.bundle.clone()));
            self.loaded.set(true);
        }
        self.visible.set(true);
        self.bridge.visible(true);
        unsafe {
            if let Some(window) = self.app_window() {
                let _ = ShowWindow(window, SW_RESTORE);
                let _ = SetForegroundWindow(window);
            } else {
                // A silent launch has no app window yet. The UI owns it, so
                // ask it to open one rather than showing the hidden host.
                let _ = self.channel.send(
                    "desktop.event",
                    json!({"kind":"show","value":{"page":self.page.borrow().as_str()}}),
                );
            }
        }
    }
    fn refresh_tray(&self) {
        if let Some(tray) = self.tray.borrow().as_ref() {
            tray.refresh(self.view.hwnd());
        }
    }
    fn request_tray_menu(&self) {
        if self.tray_menu_pending.replace(true) {
            return;
        }
        let bridge = self.bridge.clone();
        let hwnd = self.view.hwnd().0 as usize;
        thread::spawn(move || {
            let value = match bridge.result("host.tray.menu", json!({})) {
                Ok(items) => json!({"items":items}),
                Err(error) => json!({"error":error}),
            };
            post(hwnd, json!({"kind":"tray-menu","value":value}));
        });
    }
    fn show_tray_menu(&self, items: &Value) {
        let mut commands = Vec::new();
        let Some(menu) = build_tray_menu(items, &mut commands) else {
            return;
        };
        let hwnd = self.app_window().unwrap_or_else(|| self.view.hwnd());
        let mut point = POINT::default();
        unsafe {
            let _ = GetCursorPos(&mut point);
            let _ = SetForegroundWindow(hwnd);
        }
        let chosen = unsafe {
            TrackPopupMenuEx(
                menu,
                (TPM_RETURNCMD | TPM_RIGHTBUTTON | TPM_NONOTIFY).0,
                point.x,
                point.y,
                hwnd,
                None,
            )
            .0 as usize
        };
        unsafe {
            let _ = DestroyMenu(menu);
            // The menu needs a message after it closes for Windows to return
            // focus to the foreground application.
            let _ = PostMessageW(Some(hwnd), WM_NULL, WPARAM(0), LPARAM(0));
        }
        if let Some(command) = commands.get(chosen.wrapping_sub(1)) {
            self.activate_tray_command(command.clone());
        }
    }
    fn activate_tray_command(&self, command: String) {
        let bridge = self.bridge.clone();
        let hwnd = self.view.hwnd().0 as usize;
        thread::spawn(move || {
            if let Err(error) = bridge.result("host.tray.activate", json!({"command":command})) {
                trace(&format!("tray command failed: {error}"));
                post(hwnd, json!({"kind":"show"}));
                post(hwnd, json!({"kind":"error","value":error}));
            }
        });
    }
    fn event(&self, event: Value) {
        if event["kind"] != "snapshot" {
            trace(&format!(
                "event {} page={}",
                event["kind"], event["value"]["page"]
            ));
        }
        match event["kind"].as_str().unwrap_or("") {
            "quit" => {
                self.running.store(false, Ordering::Release);
                // The backend has restored the proxy/core state; exit cleanly
                // so NSH can install a staged update before the process ends.
                unsafe {
                    let _ = AllowSetForegroundWindow(self.bridge.pid);
                    trace("destroying window");
                    if let Some(window) = self.app_window() {
                        let _ = DestroyWindow(window);
                    }
                    let _ = DestroyWindow(self.view.hwnd());
                    PostQuitMessage(0);
                    trace("window destroyed");
                }
                return;
            }
            "restart" => {
                if let Err(error) = mark_relaunch_show(&self.home) {
                    trace(&format!("restart marker failed: {error}"));
                }
                self.restart_requested.store(true, Ordering::Release);
                let bridge = self.bridge.clone();
                let hwnd = self.view.hwnd().0 as usize;
                thread::spawn(move || match bridge.result("host.shutdown", json!({"relaunch":true})) {
                    Ok(_) => post(hwnd, json!({"kind":"quit"})),
                    Err(error) => post(hwnd, json!({"kind":"restart-failed","value":error})),
                });
                return;
            }
            "restart-failed" => {
                self.restart_requested.store(false, Ordering::Release);
                self.show();
                let _ = self
                    .channel
                    .send("desktop.event", json!({"kind":"error","value":event["value"]}));
                return;
            }
            "tray-menu" => {
                self.tray_menu_pending.set(false);
                if let Some(error) = event["value"]["error"].as_str() {
                    self.show();
                    let _ = self
                        .channel
                        .send("desktop.event", json!({"kind":"error","value":error}));
                } else {
                    self.show_tray_menu(&event["value"]["items"]);
                }
                return;
            }
            "show" => {
                if let Some(page) = event["value"]["page"].as_str() {
                    *self.page.borrow_mut() = page.into();
                }
                self.show();
            }
            "prefs" => *self.prefs.borrow_mut() = event["value"].clone(),
            "snapshot" => {
                *self.prefs.borrow_mut() = event["value"]["prefs"].clone();
                if let Some(page) = event["value"]["page"].as_str() {
                    *self.page.borrow_mut() = page.into();
                }
                return;
            }
            "repaint" => {
                if let Some(window) = self.app_window() {
                    unsafe {
                        let _ = PostMessageW(Some(window), WM_PAINT, WPARAM(0), LPARAM(0));
                    }
                }
                return;
            }
            "focus" => {
                self.show();
                return;
            }
            "hide" => {
                self.hide();
                return;
            }
            "dirty" => {
                self.dirty.set(event["value"].as_bool().unwrap_or(true));
                return;
            }
            _ => (),
        }
        let _ = self.channel.send("desktop.event", event);
    }
}
fn params(channel: &HostChannel, page: &str, show_window: bool, signed_updates: bool) {
    channel.set_params(json!({"desktop":true,"nativeHost":true,"nshUpdates":true,"signedUpdates":signed_updates,"platform":"windows","nativeTitlebarInset":0,"nativeTitlebarHeight":38,"page":page,"showWindow":show_window}).as_object().unwrap().clone());
}
fn mark_relaunch_show(home: &Path) -> Result<(), String> {
    use std::io::Write as _;
    let path = home.join(".relaunch-show");
    match std::fs::remove_file(&path) {
        Ok(()) => {}
        Err(err) if err.kind() == std::io::ErrorKind::NotFound => {}
        Err(err) => return Err(err.to_string()),
    }
    let mut file = std::fs::OpenOptions::new()
        .write(true)
        .create_new(true)
        .open(&path)
        .map_err(|err| err.to_string())?;
    file.write_all(b"1\n").map_err(|err| err.to_string())
}
fn snapshot_summary_event(result: &Value) -> Value {
    let mut value = serde_json::Map::new();
    value.insert("prefs".into(), result["prefs"].clone());
    if let Some(page) = result.get("page").filter(|page| page.is_string()) {
        value.insert("page".into(), page.clone());
    }
    json!({
        "kind": "snapshot",
        "value": Value::Object(value),
    })
}
fn post(hwnd: usize, value: Value) {
    let ptr = Box::into_raw(Box::new(value));
    if unsafe {
        PostMessageW(
            Some(HWND(hwnd as _)),
            EVENT,
            WPARAM(0),
            LPARAM(ptr as isize),
        )
    }
    .is_err()
    {
        unsafe {
            drop(Box::from_raw(ptr));
        }
    }
}
unsafe extern "system" fn subclass(
    hwnd: HWND,
    message: u32,
    w: WPARAM,
    l: LPARAM,
    _: usize,
    data: usize,
) -> LRESULT {
    let state = unsafe { &*(data as *const Window) };
    match message {
        TRAY => {
            match (l.0 as u32) & 0xffff {
                WM_LBUTTONUP | WM_LBUTTONDBLCLK | NIN_SELECT => state.show(),
                WM_RBUTTONUP | WM_CONTEXTMENU => state.request_tray_menu(),
                _ => (),
            }
            return LRESULT(0);
        }
        EVENT => {
            let event = unsafe { Box::from_raw(l.0 as *mut Value) };
            state.event(*event);
            return LRESULT(0);
        }
        WM_CLOSE => {
            if state.prefs.borrow()["closeToTrayAcknowledged"].as_bool() == Some(true) {
                state.hide();
            } else {
                let _ = state
                    .channel
                    .send("desktop.event", json!({"kind":"closeRequested"}));
            }
            return LRESULT(0);
        }
        WM_GETMINMAXINFO => {
            let dpi = unsafe { GetDpiForWindow(hwnd) }.max(96);
            let mut rect = RECT {
                left: 0,
                top: 0,
                right: 840 * dpi as i32 / 96,
                bottom: 560 * dpi as i32 / 96,
            };
            unsafe {
                let _ = AdjustWindowRectExForDpi(
                    &mut rect,
                    WINDOW_STYLE(GetWindowLongW(hwnd, GWL_STYLE) as u32),
                    false,
                    WINDOW_EX_STYLE(GetWindowLongW(hwnd, GWL_EXSTYLE) as u32),
                    dpi,
                );
            }
            let info = unsafe { &mut *(l.0 as *mut MINMAXINFO) };
            info.ptMinTrackSize.x = rect.right - rect.left;
            info.ptMinTrackSize.y = rect.bottom - rect.top;
            return LRESULT(0);
        }
        WM_TIMER if w.0 == TRAY_TIMER => {
            if let Some(tray) = state.tray.borrow().as_ref() {
                if tray.add(hwnd) {
                    unsafe {
                        let _ = KillTimer(Some(hwnd), TRAY_TIMER);
                    }
                }
            }
            return LRESULT(0);
        }
        WM_SETTINGCHANGE | WM_THEMECHANGED | WM_DWMCOLORIZATIONCOLORCHANGED | WM_SYSCOLORCHANGE => {
            state.refresh_tray()
        }
        message if message == state.taskbar_created => {
            if let Some(tray) = state.tray.borrow().as_ref() {
                if !tray.add(hwnd) {
                    unsafe {
                        SetTimer(Some(hwnd), TRAY_TIMER, 1000, None);
                    }
                }
            }
            return LRESULT(0);
        }
        WM_NCDESTROY => {
            if let Some(tray) = state.tray.borrow().as_ref() {
                tray.remove(hwnd);
            }
            unsafe {
                let _ = RemoveWindowSubclass(hwnd, Some(subclass), 1);
            }
        }
        _ => (),
    }
    unsafe { DefSubclassProc(hwnd, message, w, l) }
}
fn argument(args: &[String], name: &str) -> Option<String> {
    args.iter()
        .position(|arg| arg == name)
        .and_then(|i| args.get(i + 1))
        .cloned()
}
fn wait_for_process(pid: u32) -> Result<(), String> {
    unsafe {
        match OpenProcess(PROCESS_SYNCHRONIZE, false, pid) {
            Ok(handle) => {
                let result = WaitForSingleObject(handle, 30000);
                let _ = windows::Win32::Foundation::CloseHandle(handle);
                if result.0 != 0 {
                    return Err("Previous desktop backend did not exit".into());
                }
            }
            Err(error) if error.code().0 as u32 == 0x80070057 => (), // already exited
            Err(error) => return Err(error.to_string()),
        }
    }
    Ok(())
}

pub fn run() -> Result<(), String> {
    thread::Builder::new()
        .name("gopurr-nsh-ui".into())
        .stack_size(8 << 20)
        .spawn(run_on_ui_thread)
        .map_err(|error| error.to_string())?
        .join()
        .map_err(|_| "The native desktop UI thread failed".to_owned())?
}

fn run_on_ui_thread() -> Result<(), String> {
    if std::env::var_os("GOPURR_NATIVE_SESSION_OUTPUT").is_some() {
        let _ = log::set_logger(&LOGGER);
        log::set_max_level(if perf_diagnostics() {
            log::LevelFilter::Info
        } else {
            log::LevelFilter::Warn
        });
    }
    // The embedding host serves the JS bundle, so every imported nsh/base
    // component must be registered. The platform default only registers the
    // core set used by Rust-only apps.
    nsh_platform_windows::set_ui_sets(vec![nsh_base::registry()]);
    trace("starting frontend");
    let args: Vec<String> = std::env::args().collect();
    if args.len() == 2 && args[1] == "--version" {
        println!("Gopurr {}", env!("GOPURR_VERSION"));
        return Ok(());
    }
    if let Some(pid) = argument(&args, "--wait-for-process") {
        wait_for_process(pid.parse().map_err(|_| "Invalid previous process")?)?;
    }
    if let Some(pid) = nsh_core::restart::wait_for_pid() {
        unsafe {
            std::env::remove_var(nsh_core::restart::WAIT_FOR_ENV);
        }
        wait_for_process(pid)?;
    }
    let exe = std::env::current_exe().map_err(|e| e.to_string())?;
    let root = exe.parent().ok_or("Missing installation directory")?;
    // Old shortcuts, registered service commands and core child commands all
    // continue to enter through Gopurr.exe. Forward only actual helper modes.
    if args.get(1).is_some_and(|arg| {
        arg == "--core"
            || arg.starts_with("--service-")
            || arg.starts_with("--sysproxy-")
            || arg == "--windows-service"
    }) {
        use std::os::windows::process::CommandExt;
        let status = std::process::Command::new(root.join("gopurr-desktop.exe"))
            .args(&args[1..])
            .creation_flags(0x08000000)
            .status()
            .map_err(|e| e.to_string())?;
        std::process::exit(status.code().unwrap_or(1));
    }
    if args.iter().any(|arg| arg == "--native-quit") {
        use std::os::windows::process::CommandExt;
        let status = std::process::Command::new(root.join("gopurr-desktop.exe"))
            .args(["--native-activate", "--native-quit"])
            .env_remove("GOPURR_HOME")
            .creation_flags(0x08000000)
            .status()
            .map_err(|e| e.to_string())?;
        if !status.success() {
            return Err("Could not request desktop shutdown".into());
        }
        return Ok(());
    }
    let home = argument(&args, "--gopurr-home")
        .or_else(|| std::env::var("GOPURR_NATIVE_HOME").ok())
        .or_else(|| std::env::var("GOPURR_HOME").ok())
        .map(PathBuf::from)
        .unwrap_or_else(|| {
            PathBuf::from(std::env::var_os("APPDATA").unwrap_or_default()).join("Gopurr")
        });
    if !home.is_absolute() {
        return Err("An absolute desktop data directory is required".into());
    }
    let (bridge, session) = match NativeBridge::open(root, &home, true, false) {
        Ok(value) => value,
        Err(error) if error.starts_with("already_running_canonical:") => {
            use std::os::windows::process::CommandExt;
            // The existing host singleton routes activation and protocol URLs
            // to the running backend. It never constructs a legacy window.
            let _ = std::process::Command::new(root.join("gopurr-desktop.exe"))
                .arg("--native-activate")
                .args(&args[1..])
                .env_remove("GOPURR_HOME")
                .creation_flags(0x08000000)
                .status();
            return Ok(());
        }
        Err(error) => return Err(error),
    };
    if let Ok(path) = std::env::var("GOPURR_NATIVE_SESSION_OUTPUT") {
        std::fs::write(path, session.to_string()).map_err(|e| e.to_string())?;
    }
    let page = argument(&args, "--gopurr-page").unwrap_or_else(|| "overview".into());
    trace("backend ready");
    let snapshot = bridge.result("desktop.snapshot", json!({"page":page}))?;
    let prefs = snapshot["prefs"].clone();
    let show_window_on_launch = snapshot["startup"]["showWindow"].as_bool().unwrap_or(false);
    let channel = HostChannel::new();
    unsafe {
        let _ = SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
        OleInitialize(None).map_err(|e| e.to_string())?;
        SetCurrentProcessExplicitAppUserModelID(&HSTRING::from("io.github.gopurr.app"))
            .map_err(|e| e.to_string())?;
    }
    let bundle_path = root.join("nsh/bundle.nshc");
    let mut bundle = unsafe { Bundle::read_trusted(&bundle_path) }.map_err(|e| e.to_string())?;
    let granted = parse_capabilities(
        &json!({
            "host":CHANNELS,
            "application":true,
            "windows":{"kinds":["normal"],"max":1},
            "statusBar":true
        })
        .to_string(),
    )?;
    let declared = bundle.policy.declared.clone();
    bundle = bundle.with_policy(Policy {
        declared,
        granted: Some(granted),
        ..Default::default()
    });
    let signed_updates = std::fs::read(root.join("nsh/assets/nsh-updater.json"))
        .ok()
        .and_then(|bytes| nsh_updater::Config::parse(&bytes).ok())
        .is_some_and(|feed| {
            feed.public_key.is_some() && bundle.app_id.as_deref() == Some(feed.id.as_str())
        });
    let width = argument(&args, "--gopurr-width")
        .and_then(|s| s.parse().ok())
        .unwrap_or(1060)
        .max(840);
    let height = argument(&args, "--gopurr-height")
        .and_then(|s| s.parse().ok())
        .unwrap_or(720)
        .max(560);
    let view = AppView::new(
        None,
        AppOptions {
            // `GOPURR_NATIVE_PERF=1` makes the host log a real `nsh::perf`
            // line every second for the disposable acceptance session.
            fps: perf_diagnostics(),
            app_id: "io.github.gopurr.app".into(),
            title: "Gopurr".into(),
            size: (width, height),
            host: channel.clone(),
            asset_base: Some(AssetBase::Directory(root.join("nsh/assets"))),
            // NSH 0.4.0 appended the app id to `data_dir`; 0.7.0 uses the
            // directory as given. Name that directory here so existing
            // `nsh/storage.json` preferences remain where they were.
            data_dir: Some(home.join("nsh").join("io.github.gopurr.nsh.preview")),
            appearance: match prefs["appearance"].as_str() {
                Some("dark") => Appearance::Dark,
                Some("light") => Appearance::Light,
                _ => Appearance::System,
            },
            ..Default::default()
        },
    )
    .map_err(|e| e.to_string())?;
    let hwnd = view.hwnd().0 as usize;
    for &name in CHANNELS {
        let bridge = bridge.clone();
        channel.handle(name, move |call| {
            let data = call.data().clone();
            let bridge = bridge.clone();
            if name == "desktop.window.close" {
                post(hwnd, json!({"kind":"hide"}));
                call.resolve(json!({"ok":true}));
                return;
            }
            if name == "desktop.window.repaint" {
                post(hwnd, json!({"kind":"repaint"}));
                call.resolve(json!({"ok":true}));
                return;
            }
            if name == "desktop.window.restart" {
                post(hwnd, json!({"kind":"restart"}));
                call.resolve(json!({"ok":true}));
                return;
            }
            if name == "desktop.window.dirty" {
                if let Some(dirty) = data["dirty"].as_bool() {
                    post(hwnd, json!({"kind":"dirty","value":dirty}));
                    call.resolve(json!({"ok":true}));
                } else {
                    call.reject("A draft state is required");
                }
                return;
            }
            if matches!(
                name,
                "desktop.file.open" | "desktop.file.save" | "desktop.openURL" | "desktop.reveal"
            ) {
                unsafe {
                    let _ = AllowSetForegroundWindow(bridge.pid);
                }
            }
            thread::spawn(move || {
                let result = if name == "desktop.dispatch" {
                    let method = data["method"].as_str().unwrap_or("");
                    bridge
                        .request(method, data["params"].clone())
                        .inspect(|reply| {
                            if method == "desktop.snapshot" && reply.get("error").is_none() {
                                post(hwnd, snapshot_summary_event(&reply["result"]));
                            }
                        })
                } else {
                    bridge.result(&name.replacen("desktop.", "host.", 1), data)
                };
                if matches!(name, "desktop.file.open" | "desktop.file.save") {
                    post(hwnd, json!({"kind":"focus"}));
                }
                call.reply(result);
            });
        });
    }
    let tray = match TrayIcon::new(root, view.hwnd()) {
        Ok(tray) => Some(tray),
        Err(error) => {
            trace(&format!("tray unavailable: {error}"));
            None
        }
    };
    let taskbar_created = unsafe { RegisterWindowMessageW(w!("TaskbarCreated")) };
    let running = Arc::new(AtomicBool::new(true));
    let restart_requested = Arc::new(AtomicBool::new(false));
    let tray_ready = tray
        .as_ref()
        .is_some_and(|tray| tray.add(view.hwnd()));
    if tray.is_some() && !tray_ready {
        unsafe {
            SetTimer(Some(view.hwnd()), TRAY_TIMER, 1000, None);
        }
    }
    let silent = tray_ready
        && prefs["silentStart"].as_bool() == Some(true)
        && !show_window_on_launch;
    params(&channel, &page, !silent, signed_updates);
    let state = Box::new(Window {
        view: view.clone(),
        channel: channel.clone(),
        bridge: bridge.clone(),
        bundle: bundle.clone(),
        home: home.clone(),
        prefs: RefCell::new(prefs),
        page: RefCell::new(page),
        silent_start: silent,
        visible: Cell::new(true),
        loaded: Cell::new(true),
        dirty: Cell::new(false),
        running: running.clone(),
        restart_requested: restart_requested.clone(),
        signed_updates,
        tray: RefCell::new(tray),
        tray_menu_pending: Cell::new(false),
        taskbar_created,
    });
    unsafe {
        if !SetWindowSubclass(
            view.hwnd(),
            Some(subclass),
            1,
            (&*state as *const Window) as usize,
        )
        .as_bool()
        {
            return Err("Cannot install desktop window lifecycle".into());
        }
        let icon = LoadImageW(
            None,
            PCWSTR(HSTRING::from(root.join("Gopurr.ico").to_string_lossy().as_ref()).as_ptr()),
            IMAGE_ICON,
            0,
            0,
            LR_LOADFROMFILE | LR_DEFAULTSIZE,
        );
        if let Ok(icon) = icon {
            SendMessageW(
                view.hwnd(),
                WM_SETICON,
                Some(WPARAM(ICON_BIG as usize)),
                Some(LPARAM(icon.0 as isize)),
            );
        }
    }
    view.load(App::Js(bundle));
    if !silent {
        bridge.visible(true);
    }
    let polling = bridge.clone();
    let alive = running.clone();
    thread::spawn(move || {
        let mut after = 0;
        let mut failures = 0;
        while alive.load(Ordering::Acquire) {
            match polling.result("host.events", json!({"after": after, "waitMs": 15000})) {
                Ok(events) => {
                    failures = 0;
                    for event in events.as_array().into_iter().flatten() {
                        after = after.max(event["id"].as_u64().unwrap_or(0));
                        trace(&format!(
                            "poll event {} kind={}",
                            event["id"], event["kind"]
                        ));
                        post(hwnd, event.clone());
                    }
                }
                Err(error) => {
                    trace(&format!("event poll failed: {error}"));
                    failures += 1;
                    post(hwnd, json!({"kind":"error","value":error}));
                    if failures >= 3 {
                        post(hwnd, json!({"kind":"quit"}));
                        break;
                    }
                    thread::sleep(Duration::from_millis(400));
                }
            }
        }
    });
    for url in args
        .iter()
        .skip(1)
        .filter(|arg| arg.starts_with("gopurr://") || arg.starts_with("clash://"))
    {
        let _ = bridge.result("host.importURL", json!({"url":url}));
    }
    unsafe {
        let mut message = MSG::default();
        while GetMessageW(&mut message, None, 0, 0).0 > 0 {
            let _ = TranslateMessage(&message);
            DispatchMessageW(&message);
        }
    }
    trace("message loop exited");
    running.store(false, Ordering::Release);
    if let Some(tray) = state.tray.borrow().as_ref() {
        tray.remove(view.hwnd());
    }
    view.stop();
    trace("view stopped");
    drop(state);
    drop(view);
    unsafe {
        OleUninitialize();
    }
    nsh_core::restart::run_at_exit();
    if restart_requested.load(Ordering::Acquire) {
        if let Err(error) = nsh_core::restart::spawn_after_exit() {
            trace(&format!("restart after update failed: {error}"));
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn snapshot_summary_keeps_only_prefs_and_page() {
        let full = json!({
            "page": "proxies",
            "prefs": {"appearance": "dark", "closeToTrayAcknowledged": true},
            "groups": [{"name": "Proxy", "all": ["a", "b"]}],
            "connections": [{"id": "1"}],
            "startup": {"showWindow": true},
        });
        let summary = snapshot_summary_event(&full);
        assert_eq!(summary["kind"], "snapshot");
        assert_eq!(summary["value"]["page"], "proxies");
        assert_eq!(summary["value"]["prefs"], full["prefs"]);
        assert!(summary["value"].get("groups").is_none());
        assert!(summary["value"].get("connections").is_none());
        assert!(summary["value"].get("startup").is_none());
    }
}
