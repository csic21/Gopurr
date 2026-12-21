use std::path::{Path, PathBuf};

fn main() {
    let args: Vec<String> = std::env::args().collect();
    if args.len() != 3 {
        eprintln!("usage: verify_update <installed-app-root> <update-archive>");
        std::process::exit(2);
    }
    let root = Path::new(&args[1]);
    let resources: PathBuf = root.join("Contents/Resources/nsh");
    let config =
        std::fs::read(resources.join("assets/nsh-updater.json")).expect("read nsh-updater.json");
    let parsed = nsh_updater::Config::parse(&config).expect("parse nsh-updater.json");
    let app: serde_json::Value =
        serde_json::from_slice(&std::fs::read(resources.join("app.json")).expect("read app.json"))
            .expect("parse app.json");
    let id = app["id"].as_str().expect("app id");
    assert_eq!(parsed.id, id);
    let executable = root.join("Contents/MacOS/Gopurr");
    let installation = nsh_updater::install::Installation::of(&executable, id, &config)
        .expect("installation identity does not match the bundle");
    let program = installation
        .install(Path::new(&args[2]))
        .expect("NSH install failed");
    println!("{}", program.display());
}
