use objc2_foundation::{
    NSData, NSDictionary, NSPropertyListFormat, NSPropertyListMutabilityOptions,
    NSPropertyListSerialization, NSString,
};
use serde_json::{Map, Value};
use std::{
    collections::HashMap,
    env, fs,
    path::{Path, PathBuf},
    ptr::NonNull,
    time::{Duration, SystemTime},
};

const RELAUNCH_SHOW_FILE: &str = ".relaunch-show";
const RELAUNCH_SHOW_TTL: Duration = Duration::from_secs(600);

pub const VALID_PAGES: &[&str] = &[
    "overview",
    "profiles",
    "subs",
    "proxies",
    "conns",
    "mesh",
    "rules",
    "logs",
    "settings",
];

#[derive(Debug, Clone)]
pub struct LaunchConfig {
    pub exe_path: PathBuf,
    pub resources_dir: PathBuf,
    pub bundle_version: String,
    pub is_production_home: bool,
    pub home_dir: PathBuf,
    pub show_window_on_launch: bool,
    pub startup_urls: Vec<String>,
    pub initial_page: String,
    pub test_close_window: bool,
    pub geometry_log: bool,
    pub raw_args: Vec<String>,
}

/// Reads a top-level string value from an XML or binary Info.plist using
/// Foundation's `NSPropertyListSerialization` (safe before AppKit/WindowServer init).
pub fn read_plist_string(path: &Path, key: &str) -> Option<String> {
    let bytes = fs::read(path).ok()?;
    let data = NSData::with_bytes(&bytes);
    let mut format = NSPropertyListFormat::XMLFormat_v1_0;
    let format_ptr = NonNull::from(&mut format);
    let plist = unsafe {
        NSPropertyListSerialization::propertyListWithData_options_format_error(
            &data,
            NSPropertyListMutabilityOptions::Immutable,
            format_ptr.as_ptr(),
        )
    }
    .ok()?;
    let dict = plist.downcast::<NSDictionary>().ok()?;
    let ns_key = NSString::from_str(key);
    let value = dict.objectForKey(&*ns_key)?;
    let ns_str = value.downcast::<NSString>().ok()?;
    let text = ns_str.to_string();
    let trimmed = text.trim();
    if trimmed.is_empty() {
        None
    } else {
        Some(trimmed.to_owned())
    }
}

/// Resolves the `Contents/Info.plist` path relative to the running executable.
pub fn info_plist_path_for_exe(exe_path: &Path) -> Option<PathBuf> {
    let contents_dir = exe_path.parent()?.parent()?;
    Some(contents_dir.join("Info.plist"))
}

/// Resolves the `Contents/Resources` path relative to the running executable.
pub fn resources_dir_for_exe(exe_path: &Path) -> Option<PathBuf> {
    let contents_dir = exe_path.parent()?.parent()?;
    Some(contents_dir.join("Resources"))
}

/// Reads `CFBundleShortVersionString` dynamically from the bundle's `Info.plist`.
pub fn read_bundle_version(exe_path: &Path) -> String {
    info_plist_path_for_exe(exe_path)
        .and_then(|path| read_plist_string(&path, "CFBundleShortVersionString"))
        .unwrap_or_else(|| "dev".to_owned())
}

/// Reads `<home>/prefs.json` synchronously for pre-launch activation policy,
/// appearance, and silent-start decisions.
pub fn read_initial_prefs(home_dir: &Path) -> Value {
    let path = home_dir.join("prefs.json");
    fs::read_to_string(path)
        .ok()
        .and_then(|raw| serde_json::from_str::<Value>(&raw).ok())
        .filter(|v| v.is_object())
        .unwrap_or_else(|| Value::Object(Map::new()))
}

/// Non-destructively checks whether `<home>/.relaunch-show` exists as a fresh
/// regular file (age <= 10 minutes, matching `internal/nativehost/relaunch.go`).
/// The Go backend remains responsible for consuming and removing the marker.
pub fn has_fresh_relaunch_show(home_dir: &Path) -> bool {
    let path = home_dir.join(RELAUNCH_SHOW_FILE);
    let Ok(meta) = fs::symlink_metadata(path) else {
        return false;
    };
    if !meta.file_type().is_file() {
        return false;
    }
    let Ok(modified) = meta.modified() else {
        return false;
    };
    let age = SystemTime::now()
        .duration_since(modified)
        .unwrap_or(Duration::ZERO);
    age <= RELAUNCH_SHOW_TTL
}

/// Records that the next host launch belongs to an explicit update restart.
/// The Go backend consumes this marker to show the window even under silent
/// start, matching `internal/nativehost.MarkRelaunchShow`.
pub fn mark_relaunch_show(home_dir: &Path) -> std::io::Result<()> {
    use std::io::Write as _;
    use std::os::unix::fs::OpenOptionsExt as _;
    let path = home_dir.join(RELAUNCH_SHOW_FILE);
    match fs::remove_file(&path) {
        Ok(()) => {}
        Err(err) if err.kind() == std::io::ErrorKind::NotFound => {}
        Err(err) => return Err(err),
    }
    let mut file = fs::OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o600)
        .open(&path)?;
    file.write_all(b"1\n")
}

pub fn resolve_launch_config() -> Result<LaunchConfig, String> {
    let exe_path = env::current_exe()
        .and_then(|p| p.canonicalize().or(Ok(p)))
        .map_err(|e| format!("Cannot locate executable: {e}"))?;
    let args: Vec<String> = env::args().collect();
    let env_map: HashMap<String, String> = env::vars().collect();
    resolve_launch_config_from(&exe_path, &args, &env_map)
}

pub fn resolve_launch_config_from(
    exe_path: &Path,
    args: &[String],
    env_map: &HashMap<String, String>,
) -> Result<LaunchConfig, String> {
    let resources_dir = resources_dir_for_exe(exe_path)
        .ok_or_else(|| "Cannot locate Contents/Resources".to_owned())?;
    let info_plist = info_plist_path_for_exe(exe_path);

    let bundle_version = info_plist
        .as_deref()
        .and_then(|p| read_plist_string(p, "CFBundleShortVersionString"))
        .unwrap_or_else(|| "dev".to_owned());
    let data_directory = info_plist
        .as_deref()
        .and_then(|p| read_plist_string(p, "GopurrDataDirectory"))
        .unwrap_or_else(|| "Gopurr".to_owned());
    let is_production_home = data_directory == "Gopurr";

    let raw_args = if args.len() > 1 {
        args[1..].to_vec()
    } else {
        Vec::new()
    };

    let home_dir = resolve_home_dir(&raw_args, env_map, &data_directory)?;
    let has_gopurr_home = raw_args.iter().any(|a| a == "--gopurr-home");
    let has_autostart = raw_args.iter().any(|a| a == "--autostart");
    let show_window_on_launch = has_gopurr_home && !has_autostart;

    let startup_urls = raw_args
        .iter()
        .filter(|arg| arg.starts_with("gopurr://") || arg.starts_with("clash://"))
        .cloned()
        .collect();

    let initial_page = env_map
        .get("GOPURR_NATIVE_PAGE")
        .map(|s| s.as_str())
        .filter(|page| VALID_PAGES.contains(page))
        .unwrap_or("overview")
        .to_owned();

    let test_close_window = env_map
        .get("GOPURR_TEST_CLOSE_WINDOW")
        .is_some_and(|v| v == "1");
    let geometry_log = env_map
        .get("GOPURR_NATIVE_GEOMETRY_LOG")
        .is_some_and(|v| v == "1");

    Ok(LaunchConfig {
        exe_path: exe_path.to_path_buf(),
        resources_dir,
        bundle_version,
        is_production_home,
        home_dir,
        show_window_on_launch,
        startup_urls,
        initial_page,
        test_close_window,
        geometry_log,
        raw_args,
    })
}

fn resolve_home_dir(
    raw_args: &[String],
    env_map: &HashMap<String, String>,
    data_directory: &str,
) -> Result<PathBuf, String> {
    if let Some(pos) = raw_args.iter().position(|a| a == "--gopurr-home")
        && let Some(dir) = raw_args.get(pos + 1)
        && dir.starts_with('/')
    {
        return Ok(PathBuf::from(dir));
    }
    for key in ["GOPURR_NATIVE_HOME", "GOPURR_HOME"] {
        if let Some(dir) = env_map.get(key)
            && dir.starts_with('/')
        {
            return Ok(PathBuf::from(dir));
        }
    }
    let user_home = env_map
        .get("HOME")
        .filter(|h| h.starts_with('/'))
        .ok_or_else(|| "Cannot determine user home directory".to_owned())?;
    Ok(PathBuf::from(user_home)
        .join("Library")
        .join("Application Support")
        .join(data_directory))
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::process::Command;

    fn make_temp_dir(label: &str) -> PathBuf {
        let dir = env::temp_dir().join(format!(
            "gopurr-plist-test-{}-{}",
            label,
            std::process::id()
        ));
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(&dir).unwrap();
        dir
    }

    #[test]
    fn reads_xml_and_binary_info_plist() {
        let dir = make_temp_dir("formats");
        let xml_path = dir.join("Info.plist");
        fs::write(
            &xml_path,
            r#"<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleShortVersionString</key><string>0.9.9-test</string>
<key>GopurrDataDirectory</key><string>Gopurr Native</string>
</dict></plist>
"#,
        )
        .unwrap();

        assert_eq!(
            read_plist_string(&xml_path, "CFBundleShortVersionString").as_deref(),
            Some("0.9.9-test")
        );
        assert_eq!(
            read_plist_string(&xml_path, "GopurrDataDirectory").as_deref(),
            Some("Gopurr Native")
        );
        assert_eq!(read_plist_string(&xml_path, "MissingKey"), None);

        let bin_path = dir.join("Binary.plist");
        fs::copy(&xml_path, &bin_path).unwrap();
        let status = Command::new("/usr/bin/plutil")
            .args(["-convert", "binary1"])
            .arg(&bin_path)
            .status()
            .unwrap();
        assert!(status.success());

        assert_eq!(
            read_plist_string(&bin_path, "CFBundleShortVersionString").as_deref(),
            Some("0.9.9-test")
        );
        assert_eq!(
            read_plist_string(&bin_path, "GopurrDataDirectory").as_deref(),
            Some("Gopurr Native")
        );

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn resolves_home_precedence_and_flags() {
        let dir = make_temp_dir("resolve");
        let app_contents = dir.join("Gopurr.app/Contents");
        let exe_path = app_contents.join("MacOS/Gopurr");
        fs::create_dir_all(exe_path.parent().unwrap()).unwrap();
        fs::write(
            app_contents.join("Info.plist"),
            r#"<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleShortVersionString</key><string>1.2.3</string>
<key>GopurrDataDirectory</key><string>Gopurr</string>
</dict></plist>
"#,
        )
        .unwrap();

        let mut env_map = HashMap::new();
        env_map.insert("HOME".into(), "/Users/tester".into());
        env_map.insert("GOPURR_HOME".into(), "/tmp/env-home".into());
        env_map.insert("GOPURR_NATIVE_HOME".into(), "/tmp/native-home".into());
        env_map.insert("GOPURR_NATIVE_PAGE".into(), "settings".into());
        env_map.insert("GOPURR_TEST_CLOSE_WINDOW".into(), "1".into());

        // --gopurr-home beats env vars and sets show_window_on_launch unless --autostart is present.
        let args = vec![
            exe_path.to_string_lossy().into_owned(),
            "--gopurr-home".into(),
            "/tmp/arg-home".into(),
            "gopurr://install?url=https://example.com".into(),
            "clash://install-config?url=https://example.com".into(),
        ];
        let cfg = resolve_launch_config_from(&exe_path, &args, &env_map).unwrap();
        assert_eq!(cfg.bundle_version, "1.2.3");
        assert!(cfg.is_production_home);
        assert_eq!(cfg.home_dir, PathBuf::from("/tmp/arg-home"));
        assert!(cfg.show_window_on_launch);
        assert_eq!(cfg.initial_page, "settings");
        assert!(cfg.test_close_window);
        assert_eq!(cfg.startup_urls.len(), 2);

        // --autostart suppresses show_window_on_launch even with --gopurr-home.
        let args_auto = vec![
            exe_path.to_string_lossy().into_owned(),
            "--gopurr-home".into(),
            "/tmp/arg-home".into(),
            "--autostart".into(),
        ];
        let cfg_auto = resolve_launch_config_from(&exe_path, &args_auto, &env_map).unwrap();
        assert!(!cfg_auto.show_window_on_launch);

        // Non-absolute env paths are ignored and fall back to Application Support.
        let mut rel_env = HashMap::new();
        rel_env.insert("HOME".into(), "/Users/tester".into());
        rel_env.insert("GOPURR_NATIVE_HOME".into(), "relative/path".into());
        rel_env.insert("GOPURR_NATIVE_PAGE".into(), "invalid-page".into());
        let cfg_default =
            resolve_launch_config_from(&exe_path, &[exe_path.to_string_lossy().into_owned()], &rel_env)
                .unwrap();
        assert_eq!(
            cfg_default.home_dir,
            PathBuf::from("/Users/tester/Library/Application Support/Gopurr")
        );
        assert_eq!(cfg_default.initial_page, "overview");
        assert!(!cfg_default.show_window_on_launch);

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn peeks_relaunch_show_without_removing() {
        let dir = make_temp_dir("relaunch");
        assert!(!has_fresh_relaunch_show(&dir));

        let marker = dir.join(RELAUNCH_SHOW_FILE);
        fs::write(&marker, "1\n").unwrap();
        assert!(has_fresh_relaunch_show(&dir));
        assert!(marker.exists(), "peek must not delete .relaunch-show");

        fs::remove_file(&marker).unwrap();
        let target = dir.join("target");
        fs::write(&target, "1\n").unwrap();
        std::os::unix::fs::symlink(&target, &marker).unwrap();
        assert!(!has_fresh_relaunch_show(&dir));

        let _ = fs::remove_dir_all(&dir);
    }
}
