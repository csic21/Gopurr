// Release-only adapter for the existing Go Ed25519 key format.
// The NSH CLI owns the manifest format and signs it with its own domain separator.
use base64::{Engine, engine::general_purpose::STANDARD};
use serde_json::Value;
use std::{env, fs, io::Write, process::Command};

fn seed(encoded: &str, public: &str) -> Result<String, &'static str> {
    let bytes = STANDARD
        .decode(encoded.trim())
        .map_err(|_| "Invalid signing key encoding")?;
    if bytes.len() != 64 || STANDARD.encode(&bytes[32..]) != public {
        return Err("Expected the Go Ed25519 release key matching the packaged public key");
    }
    Ok(STANDARD.encode(&bytes[..32]))
}

fn main() -> Result<(), Box<dyn std::error::Error>> {
    let config: Value =
        serde_json::from_slice(&fs::read("bin/linux/nsh/assets/nsh-updater.json")?)?;
    let public = config["publicKey"].as_str().ok_or("Missing public key")?;
    let version = config["version"].as_str().ok_or("Missing version")?;
    let repo = config["github"].as_str().ok_or("Missing repository")?;
    let archive = format!("Gopurr-{version}-linux-x86_64.tar.gz");
    let url = format!("https://github.com/{repo}/releases/download/v{version}");
    let mut key = tempfile::NamedTempFile::new()?;
    writeln!(
        key,
        "{}",
        seed(&env::var("MYGO_UPDATER_PRIVATE_KEY")?, public)?
    )?;
    let status = Command::new(".cache/nsh/nsh/bin/nsh")
        .env_remove("MYGO_UPDATER_PRIVATE_KEY")
        .args([
            "update-manifest",
            "--entry",
            "bin/native/linux-release/Desktop.tsx",
            "--notes",
            "docs/release-notes.md",
            "--base-url",
            &url,
            "--key",
        ])
        .arg(key.path())
        .arg(&archive)
        .status()?;
    key.close()?;
    if !status.success() {
        return Err("NSH manifest generation failed".into());
    }
    let bytes = fs::read("latest.json")?;
    nsh_updater::verify(public, &bytes, &fs::read("latest.json.sig")?)?;
    let manifest: Value = serde_json::from_slice(&bytes)?;
    let asset = &manifest["platforms"]["linux-x86_64"];
    if manifest["id"] != config["id"]
        || manifest["version"] != version
        || asset["url"] != format!("{url}/{archive}")
        || asset["size"] != fs::metadata(&archive)?.len()
    {
        return Err("NSH manifest does not match the packaged Linux application".into());
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn accepts_only_matching_go_key_format() {
        let public = STANDARD.encode([2; 32]);
        let key = STANDARD.encode([[1; 32], [2; 32]].concat());
        assert_eq!(seed(&key, &public).unwrap(), STANDARD.encode([1; 32]));
        assert!(seed(&public, &public).is_err());
        assert!(seed(&key, &STANDARD.encode([3; 32])).is_err());
        assert!(seed("", &public).is_err());
    }
}
