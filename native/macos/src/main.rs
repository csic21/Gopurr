mod app;
mod bridge;
mod plist;
mod tray;
mod window;

use std::{env, io::Write, path::PathBuf, process::ExitCode};

struct DiagnosticLogger;

impl log::Log for DiagnosticLogger {
    fn enabled(&self, metadata: &log::Metadata<'_>) -> bool {
        let max = if env::var_os("GOPURR_NATIVE_PERF").is_some() {
            log::Level::Info
        } else {
            log::Level::Warn
        };
        metadata.level() <= max
    }

    fn log(&self, record: &log::Record<'_>) {
        if !self.enabled(record.metadata()) {
            return;
        }
        if let Ok(path) = env::var("GOPURR_NATIVE_SESSION_OUTPUT") {
            let log_path = PathBuf::from(path).with_extension("host.log");
            if let Ok(mut file) = std::fs::OpenOptions::new()
                .create(true)
                .append(true)
                .open(log_path)
            {
                let _ = writeln!(
                    file,
                    "pid={} {} {}: {}",
                    std::process::id(),
                    record.level(),
                    record.target(),
                    record.args()
                );
            }
        }
    }

    fn flush(&self) {}
}

static LOGGER: DiagnosticLogger = DiagnosticLogger;

fn main() -> ExitCode {
    // Fast path for `--version`: read CFBundleShortVersionString dynamically
    // from ../Info.plist without initializing AppKit or spawning the backend.
    if env::args().skip(1).any(|arg| arg == "--version") {
        let version = env::current_exe()
            .and_then(|p| p.canonicalize().or(Ok(p)))
            .map(|exe| plist::read_bundle_version(&exe))
            .unwrap_or_else(|_| "dev".to_owned());
        println!("Gopurr {version}");
        return ExitCode::SUCCESS;
    }

    if env::var_os("GOPURR_NATIVE_SESSION_OUTPUT").is_some()
        || env::var_os("GOPURR_NATIVE_PERF").is_some()
    {
        let _ = log::set_logger(&LOGGER);
        log::set_max_level(if env::var_os("GOPURR_NATIVE_PERF").is_some() {
            log::LevelFilter::Info
        } else {
            log::LevelFilter::Warn
        });
    }

    match app::run() {
        Ok(()) => ExitCode::SUCCESS,
        Err(err) => {
            eprintln!("Gopurr: {err}");
            ExitCode::FAILURE
        }
    }
}
