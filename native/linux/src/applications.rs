use nsh_platform_linux::gtk4::{gio, glib, prelude::*};
use serde_json::{Value, json};
use std::{
    collections::BTreeMap,
    os::unix::fs::PermissionsExt,
    path::{Path, PathBuf},
};

// A rule for a shared launcher would redirect unrelated applications as well.
fn executable(path: &Path) -> Option<PathBuf> {
    let path = if path.is_absolute() {
        path.to_owned()
    } else if path.components().count() == 1 {
        glib::find_program_in_path(path)?
    } else {
        return None;
    };
    let path = path.canonicalize().ok()?;
    let meta = path.metadata().ok()?;
    if !meta.is_file() || meta.permissions().mode() & 0o111 == 0 {
        return None;
    }
    let name = path.file_name()?.to_str()?;
    if matches!(
        name,
        "env"
            | "sh"
            | "dash"
            | "bash"
            | "zsh"
            | "flatpak"
            | "snap"
            | "java"
            | "node"
            | "wine"
            | "wine64"
            | "gtk-launch"
            | "xdg-open"
            | "systemd-run"
            | "portable"
            | "perl"
            | "ruby"
    ) || name.starts_with("python")
        || name.starts_with("electron")
    {
        return None;
    }
    Some(path)
}

pub fn scan() -> Value {
    let mut entries = BTreeMap::new();
    for app in gio::AppInfo::all()
        .into_iter()
        .filter(|app| app.should_show())
    {
        if let Some(path) = executable(&app.executable()) {
            if let Some(path) = path.to_str() {
                let name = app.display_name().to_string();
                entries
                    .entry(path.to_owned())
                    .and_modify(|old: &mut String| {
                        if name < *old {
                            *old = name.clone()
                        }
                    })
                    .or_insert(name);
            }
        }
    }
    let mut apps: Vec<_> = entries.into_iter().collect();
    apps.sort_by_cached_key(|(_, name)| name.to_lowercase());
    Value::Array(
        apps.into_iter()
            .map(|(path, name)| json!({"name":name,"path":path,"executable":path}))
            .collect(),
    )
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn resolves_programs_and_excludes_launchers() {
        assert_eq!(
            executable(Path::new("true")),
            Some(Path::new("/usr/bin/true").canonicalize().unwrap())
        );
        for s in ["env", "/bin/sh", "./true", "/tmp", "/not-a-real-app"] {
            assert_eq!(executable(Path::new(s)), None);
        }
    }
    #[test]
    fn reads_desktop_entries() {
        let entries = scan();
        let list = entries.as_array().unwrap();
        for app in list {
            assert_eq!(app["path"], app["executable"]);
        }
        if let Ok(expected) = std::env::var("GOPURR_TEST_DESKTOP_NAME") {
            assert!(list.iter().any(|app| app["name"] == expected));
        }
    }
}
