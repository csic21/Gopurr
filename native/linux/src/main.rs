mod applications;
mod bridge;

use bridge::{Bridge, Result, Session};
use gtk::{glib, prelude::*};
use ksni::blocking::TrayMethods;
use nsh_engine::{HostChannel, Policy, parse_capabilities};
use nsh_platform_linux::{App, AppOptions, AppView, AssetBase, Bundle, gtk4 as gtk};
use serde_json::{Value, json};
use std::{
    cell::RefCell,
    env,
    path::PathBuf,
    rc::Rc,
    sync::{Arc, mpsc},
    thread,
    time::Duration,
};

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

const DEFAULT_WIDTH: i32 = 1060;
const DEFAULT_HEIGHT: i32 = 720;
const MIN_WIDTH: i32 = 840;
const MIN_HEIGHT: i32 = 560;
const MAX_WIDTH: i32 = 7680;
const MAX_HEIGHT: i32 = 4320;

fn displays() -> Vec<nsh_core::desktop::Display> {
    use nsh_core::{
        desktop::{Display, DisplayId},
        geometry::{Bounds, Points, point, size},
    };
    let Some(display) = gtk::gdk::Display::default() else {
        return Vec::new();
    };
    let monitors = display.monitors();
    (0..monitors.n_items())
        .filter_map(|i| monitors.item(i).and_downcast::<gtk::gdk::Monitor>())
        .enumerate()
        .map(|(i, monitor)| {
            let g = monitor.geometry();
            let bounds = Bounds::new(
                point(Points(g.x() as f32), Points(g.y() as f32)),
                size(Points(g.width() as f32), Points(g.height() as f32)),
            );
            Display::new(DisplayId::default(), bounds, bounds, i == 0)
        })
        .collect()
}

fn restored_size(placement: Option<nsh_core::desktop::WindowPlacement>) -> (i32, i32) {
    placement.map_or((DEFAULT_WIDTH, DEFAULT_HEIGHT), |placement| {
        (
            (placement.bounds.size.width.0.round() as i32).clamp(MIN_WIDTH, MAX_WIDTH),
            (placement.bounds.size.height.0.round() as i32).clamp(MIN_HEIGHT, MAX_HEIGHT),
        )
    })
}

struct Tray {
    sender: mpsc::Sender<Value>,
    path: PathBuf,
}
impl ksni::Tray for Tray {
    fn id(&self) -> String {
        "gopurr".into()
    }
    fn title(&self) -> String {
        "Gopurr".into()
    }
    fn icon_name(&self) -> String {
        "tray".into()
    }
    fn icon_theme_path(&self) -> String {
        self.path.to_string_lossy().into_owned()
    }
    fn activate(&mut self, _: i32, _: i32) {
        let _ = self.sender.send(json!({"kind":"show"}));
    }
    fn menu(&self) -> Vec<ksni::MenuItem<Self>> {
        [("Gopurr", "show"), ("Quit Gopurr", "shutdown")]
            .into_iter()
            .map(|(label, kind)| {
                ksni::menu::StandardItem {
                    label: label.into(),
                    activate: Box::new(move |this: &mut Self| {
                        let _ = this.sender.send(json!({"kind":kind}));
                    }),
                    ..Default::default()
                }
                .into()
            })
            .collect()
    }
}

fn connect(
    bridge: Arc<Bridge>,
    sender: mpsc::Sender<Value>,
    page: &str,
    signed: bool,
) -> HostChannel {
    let channel = HostChannel::new();
    channel.set_params(
        json!({"desktop":true,"nativeHost":true,"nshUpdates":true,"signedUpdates":signed,"platform":"linux","nativeTitlebarInset":0,
 "nativeTitlebarHeight":38,"page":page,"showWindow":true})
        .as_object()
        .unwrap()
        .clone(),
    );
    for &name in CHANNELS {
        let bridge = bridge.clone();
        let sender = sender.clone();
        channel.handle(name, move |call| {
            let bridge = bridge.clone();
            let data = call.data().clone();
            if let Some(action) = name.strip_prefix("desktop.window.") {
                let _ = sender.send(json!({"kind":action,"value":data}));
                call.resolve(json!({"ok":true}));
                return;
            }
            thread::spawn(move || {
                let reply = if name == "desktop.dispatch" {
                    if data["method"] == "desktop.applications.scan" {
                        call.resolve(json!({"result":applications::scan()}));
                        return;
                    }
                    bridge.request(
                        data["method"].as_str().unwrap_or_default(),
                        data["params"].clone(),
                    )
                } else {
                    bridge.result(&name.replacen("desktop.", "host.", 1), data)
                };
                call.reply(reply);
            });
        });
    }
    thread::spawn(move || {
        let mut after = 0;
        loop {
            let events = match bridge.result("host.events", json!({"after":after,"waitMs":15000})) {
                Ok(v) => v,
                Err(_) => {
                    let _ = sender.send(json!({"kind":"quit"}));
                    return;
                }
            };
            for event in events.as_array().into_iter().flatten() {
                after = after.max(event["id"].as_u64().unwrap_or(0));
                if sender.send(event.clone()).is_err() {
                    return;
                }
            }
        }
    });
    channel
}

fn main() -> Result<()> {
    nsh_platform_linux::set_ui_sets(vec![nsh_base::registry()]);
    if env::var_os("GOPURR_NATIVE_DIAGNOSTICS").is_some() {
        let _ = log::set_logger(&Diagnostics);
        log::set_max_level(log::LevelFilter::Info);
    }
    let exe = env::current_exe().map_err(|e| e.to_string())?;
    let root = exe
        .parent()
        .ok_or("missing executable directory")?
        .to_owned();
    let home = glib::user_config_dir().join("Gopurr");
    // The installed bundle ships with this executable, never with an imported profile.
    let bundle = unsafe { Bundle::read_trusted(&root.join("nsh/bundle.nshc")) }
        .map_err(|e| e.to_string())?;
    let granted = parse_capabilities(
        &json!({
            "host": CHANNELS, "application": true,
            "windows": {"kinds":["normal"],"max":1}, "statusBar": true
        })
        .to_string(),
    )?;
    let declared = bundle.policy.declared.clone();
    let bundle = bundle.with_policy(Policy {
        declared,
        granted: Some(granted),
        ..Default::default()
    });
    let config = root.join("nsh/assets/nsh-updater.json");
    let signed = if config.exists() {
        let bytes = std::fs::read(config).map_err(|e| e.to_string())?;
        let feed = nsh_updater::Config::parse(&bytes).map_err(|e| e.to_string())?;
        if feed.public_key.is_none() || bundle.app_id.as_deref() != Some(&feed.id) {
            return Err("Expected a signed update feed for this application".into());
        }
        true
    } else {
        false
    };
    let Some(mut session) = Session::start(&root, &home)? else {
        return Ok(());
    };
    let bridge = session.bridge.clone();
    let (tx, rx) = mpsc::channel();
    let tray = Tray {
        sender: tx.clone(),
        path: root.clone(),
    }
    .spawn()
    .ok();
    let page = env::args()
        .skip_while(|a| a != "--gopurr-page")
        .nth(1)
        .unwrap_or_else(|| "overview".into());

    let channel = connect(bridge.clone(), tx.clone(), &page, signed);
    let data_dir = home.join("nsh/io.github.gopurr.nsh.preview");
    let saved_placement = {
        let mut config = nsh_engine::EngineConfig::new(App::Js(bundle.clone()));
        config.data_dir = Some(data_dir.clone());
        config.main_window_placement(&displays())
    };
    let size = restored_size(saved_placement);
    let options = AppOptions {
        title: "Gopurr".into(),
        app_id: "io.github.csic21.Gopurr".into(),
        size,
        asset_base: Some(AssetBase::Directory(root.join("nsh/assets"))),
        data_dir: Some(data_dir),
        host: channel.clone(),
        ..Default::default()
    };
    let app = gtk::Application::builder()
        .application_id("io.github.csic21.Gopurr")
        .flags(gtk::gio::ApplicationFlags::NON_UNIQUE)
        .build();
    let state = Rc::new(RefCell::new(None));
    let current = state.clone();
    let has_tray = tray.is_some();
    let quit = tx.clone();
    app.connect_activate(move |app| {
        if let Some(win) = app.active_window() {
            win.present();
            return;
        }
        let view = AppView::new(options.clone());
        let win = gtk::ApplicationWindow::builder()
            .application(app)
            .title("Gopurr")
            .default_width(size.0)
            .default_height(size.1)
            .child(&view.widget())
            .build();
        win.set_size_request(MIN_WIDTH, MIN_HEIGHT);
        let close = quit.clone();
        win.connect_close_request(move |_| {
            let _ = close.send(json!({"kind":if has_tray{"closeRequested"}else{"shutdown"}}));
            glib::Propagation::Stop
        });
        view.load(App::Js(bundle.clone()));
        win.present();
        *current.borrow_mut() = Some((win, view));
    });
    let restart = Rc::new(std::cell::Cell::new(false));
    let restarting = restart.clone();
    let desktop = app.clone();
    let backend = bridge.clone();
    glib::timeout_add_local(Duration::from_millis(50), move || {
        let state = state.borrow();
        let Some((win, view)) = state.as_ref() else {
            return glib::ControlFlow::Continue;
        };
        for event in rx.try_iter() {
            match event["kind"].as_str().unwrap_or_default() {
                "quit" => {
                    view.stop();
                    desktop.quit();
                    return glib::ControlFlow::Break;
                }
                "shutdown" | "restart" => {
                    restarting.set(event["kind"] == "restart");
                    let backend = backend.clone();
                    let sender = tx.clone();
                    thread::spawn(move || {
                        if let Err(e) = backend.result("host.shutdown", json!({})) {
                            let _ = sender.send(json!({"kind":"error","value":e}));
                        }
                    });
                    continue;
                }
                "repaint" => {
                    win.queue_draw();
                    continue;
                }
                "dirty" => continue,
                "close" | "hide" | "show" => {
                    let visible = event["kind"] == "show" || !has_tray;
                    if visible {
                        win.present()
                    } else {
                        win.set_visible(false)
                    }
                    let backend = backend.clone();
                    thread::spawn(move || {
                        let _ = backend.result("host.visible", json!({"visible":visible}));
                    });
                }
                "error" => {
                    restarting.set(false);
                    win.present()
                }
                _ => {}
            }
            let _ = channel.send("desktop.event", event);
        }
        glib::ControlFlow::Continue
    });
    app.run_with_args(&["gopurr"]);
    if session
        .child
        .try_wait()
        .map_err(|e| e.to_string())?
        .is_none()
    {
        let _ = bridge.result("host.shutdown", json!({}));
    }
    let status = session.child.wait().map_err(|e| e.to_string())?;
    if status.success() {
        nsh_core::restart::run_at_exit();
        if restart.get() {
            std::process::Command::new(exe)
                .spawn()
                .map_err(|e| e.to_string())?;
        }
    }
    Ok(())
}

struct Diagnostics;
impl log::Log for Diagnostics {
    fn enabled(&self, _: &log::Metadata) -> bool {
        true
    }
    fn log(&self, r: &log::Record) {
        eprintln!("{} {}: {}", r.level(), r.target(), r.args());
    }
    fn flush(&self) {}
}
