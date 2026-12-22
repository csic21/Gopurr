use crate::{
    bridge::{NativeBridge, OpenOutcome, ShutdownOutcome},
    plist::{LaunchConfig, has_fresh_relaunch_show, read_initial_prefs, resolve_launch_config},
    tray::{TrayCallbacks, TrayController},
    window::{
        DEFAULT_HEIGHT, DEFAULT_WIDTH, TITLEBAR_HEIGHT, TITLEBAR_INSET, apply_appearance,
        apply_chrome, apply_mode, create_window, focus_window, install_main_menu, is_fullscreen,
        parse_appearance, save_placement, window_placement,
    },
};
use block2::RcBlock;
use dispatch2::DispatchQueue;
use nsh_core::desktop::{WindowMode, WindowPlacement};
use nsh_engine::{HostChannel, Policy, parse_capabilities};
use nsh_platform_macos::{App, AppOptions, AppView, AssetBase, Bundle, Limits};
use objc2::{
    DefinedClass, MainThreadMarker, MainThreadOnly, define_class, msg_send,
    rc::Retained,
    runtime::{AnyObject, ProtocolObject},
};
use objc2_app_kit::{
    NSAlert, NSAlertStyle, NSApplication, NSApplicationActivationPolicy, NSApplicationDelegate,
    NSApplicationTerminateReply, NSAutoresizingMaskOptions, NSEvent, NSEventModifierFlags,
    NSEventType, NSWindow, NSWindowDelegate,
};
use objc2_foundation::{
    NSAppleEventDescriptor, NSAppleEventManager, NSArray, NSNotification, NSObject,
    NSObjectProtocol, NSPoint, NSProcessInfo, NSRect, NSString, NSTimer, NSURL,
};
use serde_json::{Value, json};
use std::{
    cell::{Cell, RefCell},
    path::Path,
    ptr::NonNull,
    rc::Rc,
    sync::Arc,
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

thread_local! {
    static CONTROLLER: RefCell<Option<Rc<AppController>>> = const { RefCell::new(None) };
}

fn with_controller<R>(f: impl FnOnce(&Rc<AppController>) -> R) -> Option<R> {
    let ctrl = CONTROLLER.with(|slot| slot.borrow().clone());
    ctrl.as_ref().map(f)
}

fn run_on_main(f: impl FnOnce() + Send + 'static) {
    DispatchQueue::main().exec_async(f);
}

/// Detects whether AppKit's current termination request originates from macOS
/// logout, restart, or shutdown via `keyAEQuitReason` (`'why?'` = `0x7768793f`).
fn is_system_quit() -> bool {
    const KEY_AE_QUIT_REASON: u32 = u32::from_be_bytes(*b"why?");
    let Some(event) = NSAppleEventManager::sharedAppleEventManager().currentAppleEvent() else {
        return false;
    };
    // SAFETY: `attributeDescriptorForKeyword:` takes a 4-byte AEKeyword (`u32`)
    // and returns a retained-or-nil `NSAppleEventDescriptor`.
    let reason: Option<Retained<NSAppleEventDescriptor>> =
        unsafe { msg_send![&*event, attributeDescriptorForKeyword: KEY_AE_QUIT_REASON] };
    reason.is_some_and(|desc| desc.enumCodeValue() != 0 || desc.int32Value() != 0)
}

/// Stops `NSApplication::run()` immediately by calling `stop:` and posting a
/// dummy `ApplicationDefined` event so `nextEventMatchingMask:` wakes up even
/// when triggered from a dispatch block instead of user input.
fn stop_event_loop(app: &NSApplication) {
    if app.modalWindow().is_some() {
        app.abortModal();
    }
    app.stop(None);
    if let Some(event) = NSEvent::otherEventWithType_location_modifierFlags_timestamp_windowNumber_context_subtype_data1_data2(
        NSEventType::ApplicationDefined,
        NSPoint::new(0.0, 0.0),
        NSEventModifierFlags::empty(),
        0.0,
        0,
        None,
        0,
        0,
        0,
    ) {
        app.postEvent_atStart(&event, true);
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum ExitAction {
    ReplyTerminate(bool),
    StopEventLoop,
    NoOp,
}

/// Pure main-thread state machine coordinating AppKit `NSTerminateLater`
/// replies, system logout/restart/shutdown detection, and backend `quit` events.
#[derive(Debug, Default)]
struct TerminationState {
    quitting: bool,
    pending_appkit_terminate: bool,
    system_shutdown: bool,
    terminating_now: bool,
}

impl TerminationState {
    /// Handles `applicationShouldTerminate:`. Returns `(reply, should_start_shutdown)`.
    fn on_should_terminate(&mut self, is_system_quit: bool) -> (NSApplicationTerminateReply, bool) {
        if self.terminating_now {
            return (NSApplicationTerminateReply::TerminateNow, false);
        }
        self.pending_appkit_terminate = true;
        if is_system_quit {
            self.system_shutdown = true;
        }
        let start = !self.quitting;
        self.quitting = true;
        (NSApplicationTerminateReply::TerminateLater, start)
    }

    /// Starts a non-AppKit quit request (no-tray window close). Returns whether
    /// to spawn `bridge.shutdown()`.
    fn begin_manual_quit(&mut self) -> bool {
        if self.terminating_now || self.quitting {
            return false;
        }
        self.quitting = true;
        true
    }

    /// Completes exit (either `bridge.shutdown()` succeeded/backend-gone or
    /// backend sent a `quit` event).
    fn finish_exit(&mut self) -> ExitAction {
        if self.terminating_now {
            return ExitAction::NoOp;
        }
        self.quitting = true;
        self.terminating_now = true;
        if self.pending_appkit_terminate {
            self.pending_appkit_terminate = false;
            ExitAction::ReplyTerminate(true)
        } else {
            ExitAction::StopEventLoop
        }
    }

    /// Handles a failed `bridge.shutdown()` from a live backend (e.g. proxy
    /// restore error). Returns the AppKit action if a termination reply was
    /// pending.
    fn on_shutdown_failed(&mut self) -> ExitAction {
        if self.terminating_now {
            return ExitAction::NoOp;
        }
        self.quitting = false;
        self.system_shutdown = false;
        if self.pending_appkit_terminate {
            self.pending_appkit_terminate = false;
            ExitAction::ReplyTerminate(false)
        } else {
            ExitAction::NoOp
        }
    }
}

define_class!(
    #[unsafe(super(NSObject))]
    #[thread_kind = MainThreadOnly]
    #[ivars = ()]
    #[name = "GopurrAppDelegate"]
    struct GopurrAppDelegate;

    unsafe impl NSObjectProtocol for GopurrAppDelegate {}

    unsafe impl NSApplicationDelegate for GopurrAppDelegate {
        #[unsafe(method(applicationDidFinishLaunching:))]
        fn did_finish_launching(&self, _notification: &NSNotification) {
            with_controller(|c| c.on_did_finish_launching());
        }

        #[unsafe(method(applicationShouldHandleReopen:hasVisibleWindows:))]
        fn should_handle_reopen(
            &self,
            _sender: &NSApplication,
            _has_visible_windows: bool,
        ) -> bool {
            with_controller(|c| c.show_desktop());
            true
        }

        #[unsafe(method(applicationDidBecomeActive:))]
        fn did_become_active(&self, _notification: &NSNotification) {
            with_controller(|c| c.on_did_become_active());
        }

        #[unsafe(method(application:openURLs:))]
        fn open_urls(&self, _application: &NSApplication, urls: &NSArray<NSURL>) {
            let mut incoming = Vec::new();
            for url in urls {
                if let Some(s) = url.absoluteString() {
                    let s = s.to_string();
                    if s.starts_with("gopurr://") || s.starts_with("clash://") {
                        incoming.push(s);
                    }
                }
            }
            if !incoming.is_empty() {
                with_controller(|c| {
                    for url in incoming {
                        c.bridge.import_url(url);
                    }
                });
            }
        }

        #[unsafe(method(applicationShouldTerminate:))]
        fn should_terminate(&self, _sender: &NSApplication) -> NSApplicationTerminateReply {
            let sys = is_system_quit();
            with_controller(|c| c.on_should_terminate(sys))
                .unwrap_or(NSApplicationTerminateReply::TerminateNow)
        }

        #[unsafe(method(applicationWillTerminate:))]
        fn will_terminate(&self, _notification: &NSNotification) {
            with_controller(|c| c.teardown_for_exit());
        }
    }

    impl GopurrAppDelegate {
        #[unsafe(method(openSettings:))]
        fn open_settings(&self, _sender: Option<&AnyObject>) {
            with_controller(|c| c.open_page("settings"));
        }
    }
);

struct FatalAlertContent {
    title: String,
    detail: String,
}

define_class!(
    #[unsafe(super(NSObject))]
    #[thread_kind = MainThreadOnly]
    #[ivars = FatalAlertContent]
    #[name = "GopurrFatalAlertDelegate"]
    struct GopurrFatalAlertDelegate;

    unsafe impl NSObjectProtocol for GopurrFatalAlertDelegate {}

    unsafe impl NSApplicationDelegate for GopurrFatalAlertDelegate {
        #[unsafe(method(applicationDidFinishLaunching:))]
        fn did_finish_launching(&self, _notification: &NSNotification) {
            let mtm = unsafe { MainThreadMarker::new_unchecked() };
            let app = NSApplication::sharedApplication(mtm);
            let content = self.ivars();
            let alert = NSAlert::new(mtm);
            alert.setAlertStyle(NSAlertStyle::Critical);
            alert.setMessageText(&NSString::from_str(&content.title));
            alert.setInformativeText(&NSString::from_str(&content.detail));
            #[allow(deprecated)]
            app.activateIgnoringOtherApps(true);
            alert.runModal();
            stop_event_loop(&app);
        }
    }
);

define_class!(
    #[unsafe(super(NSObject))]
    #[thread_kind = MainThreadOnly]
    #[ivars = ()]
    #[name = "GopurrWindowDelegate"]
    struct GopurrWindowDelegate;

    unsafe impl NSObjectProtocol for GopurrWindowDelegate {}

    unsafe impl NSWindowDelegate for GopurrWindowDelegate {
        #[unsafe(method(windowShouldClose:))]
        fn window_should_close(&self, _sender: &NSWindow) -> bool {
            with_controller(|c| c.request_window_close());
            false
        }

        #[unsafe(method(windowDidMiniaturize:))]
        fn window_did_miniaturize(&self, _notification: &NSNotification) {
            with_controller(|c| c.on_window_miniaturized());
        }

        #[unsafe(method(windowDidDeminiaturize:))]
        fn window_did_deminiaturize(&self, _notification: &NSNotification) {
            with_controller(|c| c.on_window_deminiaturized());
        }

        #[unsafe(method(windowShouldZoom:toFrame:))]
        fn window_should_zoom(&self, window: &NSWindow, _frame: NSRect) -> bool {
            with_controller(|c| c.on_window_should_zoom(window.frame()));
            true
        }

        #[unsafe(method(windowWillStartLiveResize:))]
        fn window_will_start_live_resize(&self, _notification: &NSNotification) {
            with_controller(|c| c.on_live_resize_started());
        }

        #[unsafe(method(windowDidEndLiveResize:))]
        fn window_did_end_live_resize(&self, _notification: &NSNotification) {
            with_controller(|c| c.on_live_resize_ended());
        }

        #[unsafe(method(windowDidMove:))]
        fn window_did_move(&self, _notification: &NSNotification) {
            with_controller(|c| c.on_window_frame_changed());
        }

        #[unsafe(method(windowDidResize:))]
        fn window_did_resize(&self, _notification: &NSNotification) {
            with_controller(|c| {
                c.on_window_frame_changed();
                c.sync_chrome();
            });
        }

        #[unsafe(method(windowWillEnterFullScreen:))]
        fn window_will_enter_fullscreen(&self, _notification: &NSNotification) {
            with_controller(|c| c.begin_window_transition());
        }

        #[unsafe(method(windowDidEnterFullScreen:))]
        fn window_did_enter_fullscreen(&self, _notification: &NSNotification) {
            with_controller(|c| c.on_window_fullscreen_changed());
        }

        #[unsafe(method(windowDidFailToEnterFullScreen:))]
        fn window_did_fail_to_enter_fullscreen(&self, _notification: &NSNotification) {
            with_controller(|c| c.on_window_fullscreen_changed());
        }

        #[unsafe(method(windowWillExitFullScreen:))]
        fn window_will_exit_fullscreen(&self, _notification: &NSNotification) {
            with_controller(|c| c.begin_window_transition());
        }

        #[unsafe(method(windowDidExitFullScreen:))]
        fn window_did_exit_fullscreen(&self, _notification: &NSNotification) {
            with_controller(|c| c.on_window_fullscreen_changed());
        }

        #[unsafe(method(windowDidFailToExitFullScreen:))]
        fn window_did_fail_to_exit_fullscreen(&self, _notification: &NSNotification) {
            with_controller(|c| c.on_window_fullscreen_changed());
        }

        #[unsafe(method(windowDidBecomeKey:))]
        fn window_did_become_key(&self, _notification: &NSNotification) {
            with_controller(|c| c.sync_chrome());
        }
    }
);

struct AppController {
    mtm: MainThreadMarker,
    app: Retained<NSApplication>,
    window: Retained<NSWindow>,
    _window_delegate: Retained<GopurrWindowDelegate>,
    config: LaunchConfig,
    show_window_on_launch: bool,
    bundle: Bundle,
    signed_updates: bool,
    restart_after_exit: Rc<Cell<bool>>,
    bridge: Arc<NativeBridge>,
    tray: RefCell<Option<TrayController>>,
    view: RefCell<Option<Rc<AppView>>>,
    channel: RefCell<Option<HostChannel>>,
    prefs: RefCell<Value>,
    last_page: RefCell<String>,
    window_visible: Cell<bool>,
    window_shown: Cell<bool>,
    restore_mode: Cell<WindowMode>,
    windowed_frame: Cell<Option<NSRect>>,
    window_transitioning: Cell<bool>,
    live_resize: Cell<bool>,
    placement_timer: RefCell<Option<Retained<NSTimer>>>,
    last_saved_placement: RefCell<Option<WindowPlacement>>,
    launch_finished: Cell<bool>,
    initial_activation_pending: Cell<bool>,
    has_unsaved_drafts: Cell<bool>,
    termination: RefCell<TerminationState>,
    torn_down: Cell<bool>,
    tray_menu_pending: Cell<bool>,
    titlebar_inset: Cell<f64>,
    light_timer: RefCell<Option<Retained<NSTimer>>>,
}

impl AppController {
    fn on_did_finish_launching(self: &Rc<Self>) {
        // Install the menu bar tray item.
        let on_left = {
            let weak = Rc::downgrade(self);
            Box::new(move || {
                if let Some(ctrl) = weak.upgrade() {
                    ctrl.show_desktop();
                }
            })
        };
        let on_right = {
            let weak = Rc::downgrade(self);
            Box::new(move || {
                if let Some(ctrl) = weak.upgrade() {
                    ctrl.request_tray_menu();
                }
            })
        };
        let on_command: Rc<dyn Fn(String)> = {
            let weak = Rc::downgrade(self);
            Rc::new(move |command| {
                if let Some(ctrl) = weak.upgrade() {
                    ctrl.activate_tray_command(command);
                }
            })
        };

        match TrayController::new(
            self.mtm,
            &self.config.resources_dir,
            TrayCallbacks {
                on_left_click: on_left,
                on_right_click: on_right,
                on_command,
            },
        ) {
            Ok(tray) => {
                *self.tray.borrow_mut() = Some(tray);
            }
            Err(err) => {
                log::warn!("tray unavailable: {err}");
            }
        }

        let initial_prefs = self.prefs.borrow().clone();
        let tray_ready = self.tray.borrow().is_some();
        let start_hidden = tray_ready
            && initial_prefs["silentStart"].as_bool() == Some(true)
            && !self.show_window_on_launch;

        if start_hidden {
            self.window_visible.set(false);
            self.window.orderOut(None);
            self.apply_dock_policy();
            self.schedule_light_release();
        } else {
            self.ensure_view_mounted();
            self.window_visible.set(true);
            self.window_shown.set(true);
            focus_window(&self.app, &self.window);
            self.sync_chrome();
            self.apply_restore_mode();
            self.apply_dock_policy();
            self.bridge.visible(true);
        }
        if self.config.geometry_log {
            self.log_geometry();
        }
        self.launch_finished.set(true);
        // `open`/Finder activate a regular app during launch and deliver
        // applicationDidBecomeActive before this main-queue block runs. Ignore
        // that launch activation so silentStart stays hidden; later user
        // activations (Cmd-Tab, Dock reopen, menu bar) still reveal the window.
        if start_hidden && self.app.isActive() {
            self.initial_activation_pending.set(true);
            run_on_main(|| {
                with_controller(|c| c.initial_activation_pending.set(false));
            });
        }

        // Start background backend event loop.
        self.bridge.start_event_loop(|event| {
            run_on_main(move || {
                with_controller(|c| c.handle_backend_event(event));
            });
        });

        // Forward startup URLs (gopurr://, clash://).
        for url in &self.config.startup_urls {
            self.bridge.import_url(url.clone());
        }

        // Automated close-window test hook.
        if self.config.test_close_window {
            let block = RcBlock::new(|_timer: NonNull<NSTimer>| {
                with_controller(|c| c.request_window_close());
            });
            unsafe {
                let _ = NSTimer::scheduledTimerWithTimeInterval_repeats_block(5.0, false, &block);
            }
        }
    }

    fn on_window_miniaturized(&self) {
        self.cancel_placement_timer();
        self.save_window_placement();
        self.window_visible.set(false);
        self.bridge.visible(false);
        self.apply_dock_policy();
        self.schedule_light_release();
    }

    fn on_did_become_active(&self) {
        if self.initial_activation_pending.replace(false) {
            return;
        }
        if !self.launch_finished.get() {
            return;
        }
        let quitting = self.termination.borrow().quitting;
        if !self.window_visible.get() && !quitting {
            self.show_desktop();
        }
    }

    fn on_window_deminiaturized(&self) {
        self.cancel_light_release();
        self.ensure_view_mounted();
        self.window_visible.set(true);
        self.sync_chrome();
        self.apply_dock_policy();
        self.bridge.visible(true);
    }

    fn sync_chrome(&self) {
        let inset = apply_chrome(&self.window);
        if (inset - self.titlebar_inset.get()).abs() > 0.5 {
            self.titlebar_inset.set(inset);
            self.send_ui_event(json!({
                "kind": "chrome",
                "value": { "left": inset, "height": TITLEBAR_HEIGHT },
            }));
        }
    }

    fn log_geometry(&self) {
        let frame = self.window.frame();
        let scale = self.window.backingScaleFactor();
        let tray_visible = self
            .tray
            .borrow()
            .as_ref()
            .is_some_and(|t| t.is_visible());
        eprintln!(
            "[gopurr-macos] geometry frame={}x{} scale={} tray_visible={} visible={}",
            frame.size.width,
            frame.size.height,
            scale,
            tray_visible,
            self.window_visible.get()
        );
    }

    fn ensure_view_mounted(&self) {
        if self.view.borrow().is_some() {
            return;
        }
        let channel = HostChannel::default();
        self.install_host_handlers(&channel);
        self.set_host_params(&channel);

        let appearance = parse_appearance(self.prefs.borrow()["appearance"].as_str());
        let mut limits = Limits::default();
        limits.memory_bytes = 128 * 1024 * 1024;
        limits.call_budget = Duration::from_secs(2);
        limits.max_nodes = 50_000;

        let content_bounds = self
            .window
            .contentView()
            .map(|v| v.bounds().size)
            .filter(|s| s.width > 0.0 && s.height > 0.0)
            .unwrap_or(objc2_foundation::NSSize::new(DEFAULT_WIDTH, DEFAULT_HEIGHT));

        let view = AppView::new(
            self.mtm,
            AppOptions {
                fps: std::env::var_os("GOPURR_NATIVE_PERF").is_some(),
                app_id: if self.config.is_production_home {
                    "io.github.gopurr.app".into()
                } else {
                    "io.github.gopurr.native".into()
                },
                title: "Gopurr".into(),
                size: (content_bounds.width.round() as i32, content_bounds.height.round() as i32),
                host: channel.clone(),
                asset_base: Some(AssetBase::Directory(
                    self.config.resources_dir.join("nsh/assets"),
                )),
                data_dir: Some(self.config.home_dir.join("ui")),
                appearance,
                limits,
                ..AppOptions::default()
            },
        );

        let ns_view = view.view();
        ns_view.setAutoresizingMask(
            NSAutoresizingMaskOptions::ViewWidthSizable
                | NSAutoresizingMaskOptions::ViewHeightSizable,
        );
        self.window.setContentView(Some(&ns_view));
        view.load(App::Js(self.bundle.clone()));

        *self.channel.borrow_mut() = Some(channel);
        *self.view.borrow_mut() = Some(view);
    }

    fn release_view(&self) {
        self.cancel_light_release();
        if let Some(view) = self.view.borrow_mut().take() {
            view.stop();
            let ns_view = view.view();
            ns_view.removeFromSuperview();
            self.window.setContentView(None);
        }
        self.channel.borrow_mut().take();
        self.bridge.light_released();
    }

    fn set_host_params(&self, channel: &HostChannel) {
        let page = self.last_page.borrow().clone();
        let inset = self.titlebar_inset.get();
        let params = json!({
            "nativeHost": true,
            "desktop": true,
            "platform": "darwin",
            "nativeTitlebarInset": inset,
            "nativeTitlebarHeight": TITLEBAR_HEIGHT,
            "page": page,
            "nshUpdates": true,
            "signedUpdates": self.signed_updates,
            "engine": {
                "transport": "native",
                "vpnAvailable": false,
            }
        });
        if let Some(map) = params.as_object() {
            channel.set_params(map.clone());
        }
    }

    fn install_host_handlers(&self, channel: &HostChannel) {
        for &name in CHANNELS {
            let bridge = Arc::clone(&self.bridge);
            channel.handle(name, move |call| {
                let data = call.data().clone();
                match name {
                    "desktop.window.close" => {
                        run_on_main(|| {
                            with_controller(|c| {
                                if c.tray.borrow().is_some() {
                                    c.hide_desktop();
                                } else {
                                    c.request_quit();
                                }
                            });
                        });
                        call.resolve(json!({ "ok": true }));
                        return;
                    }
                    "desktop.window.restart" => {
                        run_on_main(|| {
                            with_controller(|c| c.request_restart());
                        });
                        call.resolve(json!({ "ok": true }));
                        return;
                    }
                    "desktop.window.repaint" => {
                        run_on_main(|| {
                            with_controller(|c| {
                                if let Some(content) = c.window.contentView() {
                                    content.setNeedsDisplay(true);
                                }
                            });
                        });
                        call.resolve(json!({ "ok": true }));
                        return;
                    }
                    "desktop.window.dirty" => {
                        if let Some(dirty) = data.get("dirty").and_then(|v| v.as_bool()) {
                            run_on_main(move || {
                                with_controller(|c| c.set_dirty(dirty));
                            });
                            call.resolve(json!({ "ok": true }));
                        } else {
                            call.reject("A draft state is required");
                        }
                        return;
                    }
                    _ => {}
                }

                let bridge = Arc::clone(&bridge);
                thread::spawn(move || {
                    let reply = if name == "desktop.dispatch" {
                        let method = data
                            .get("method")
                            .and_then(|v| v.as_str())
                            .unwrap_or("");
                        let params = data
                            .get("params")
                            .cloned()
                            .unwrap_or_else(|| json!({}));
                        bridge.request(method, params).inspect(|envelope| {
                            if method == "desktop.snapshot"
                                && envelope.get("error").is_none_or(|v| v.is_null())
                            {
                                if let Some(result) = envelope.get("result") {
                                    let summary = snapshot_summary_event(result);
                                    run_on_main(move || {
                                        with_controller(|c| c.apply_snapshot(&summary["value"]));
                                    });
                                }
                            }
                        })
                    } else {
                        let host_method = name.replacen("desktop.", "host.", 1);
                        bridge.result(&host_method, data)
                    };

                    if matches!(name, "desktop.file.open" | "desktop.file.save") && reply.is_ok() {
                        run_on_main(|| {
                            with_controller(|c| {
                                if c.window_visible.get() {
                                    focus_window(&c.app, &c.window);
                                }
                            });
                        });
                    }

                    call.reply(reply);
                });
            });
        }
    }

    fn show_desktop(&self) {
        self.cancel_light_release();
        self.ensure_view_mounted();
        self.window_visible.set(true);
        self.window_shown.set(true);
        self.apply_dock_policy();
        focus_window(&self.app, &self.window);
        self.sync_chrome();
        self.apply_restore_mode();
        self.bridge.visible(true);
    }

    fn apply_restore_mode(&self) {
        let mode = self.restore_mode.replace(WindowMode::Normal);
        if mode == WindowMode::Normal {
            return;
        }
        if mode == WindowMode::FullScreen && !self.window_visible.get() {
            self.restore_mode.set(mode);
            return;
        }
        apply_mode(&self.window, mode);
    }

    fn on_window_frame_changed(&self) {
        if self.window_transitioning.get() {
            return;
        }
        if !self.window.isZoomed() && !is_fullscreen(&self.window) {
            self.windowed_frame.set(Some(self.window.frame()));
        }
        if !self.live_resize.get() && self.window_visible.get() {
            self.schedule_placement_save(0.25, false);
        }
    }

    fn on_window_should_zoom(&self, frame: NSRect) {
        if !self.window.isZoomed() && !is_fullscreen(&self.window) {
            self.windowed_frame.set(Some(frame));
        }
        self.window_transitioning.set(true);
        self.schedule_placement_save(0.5, true);
    }

    fn on_live_resize_started(&self) {
        self.live_resize.set(true);
        self.cancel_placement_timer();
    }

    fn on_live_resize_ended(&self) {
        self.live_resize.set(false);
        if self.window_transitioning.get() {
            return;
        }
        if !self.window.isZoomed() && !is_fullscreen(&self.window) {
            self.windowed_frame.set(Some(self.window.frame()));
        }
        if self.window_visible.get() {
            self.cancel_placement_timer();
            self.save_window_placement();
        }
    }

    fn begin_window_transition(&self) {
        self.window_transitioning.set(true);
        self.cancel_placement_timer();
    }

    fn on_window_fullscreen_changed(&self) {
        self.window_transitioning.set(false);
        self.cancel_placement_timer();
        if !is_fullscreen(&self.window) && !self.window.isZoomed() {
            self.windowed_frame.set(Some(self.window.frame()));
        }
        self.sync_chrome();
        if self.window_visible.get() {
            self.save_window_placement();
        }
    }

    fn schedule_placement_save(&self, delay: f64, clear_transition: bool) {
        self.cancel_placement_timer();
        let block = RcBlock::new(move |_timer: NonNull<NSTimer>| {
            with_controller(|c| {
                *c.placement_timer.borrow_mut() = None;
                if clear_transition {
                    c.window_transitioning.set(false);
                }
                if c.window_visible.get() {
                    c.save_window_placement();
                }
            });
        });
        let timer =
            unsafe { NSTimer::scheduledTimerWithTimeInterval_repeats_block(delay, false, &block) };
        *self.placement_timer.borrow_mut() = Some(timer);
    }

    fn cancel_placement_timer(&self) {
        if let Some(timer) = self.placement_timer.borrow_mut().take() {
            timer.invalidate();
        }
    }

    fn save_window_placement(&self) {
        if !self.window_shown.get() {
            return;
        }
        let placement =
            window_placement(&self.window, self.windowed_frame.get(), self.mtm);
        let mut last = self.last_saved_placement.borrow_mut();
        if last.as_ref() == Some(&placement) {
            return;
        }
        save_placement(&self.config.home_dir.join("ui"), &placement);
        *last = Some(placement);
    }

    fn open_page(&self, page: &str) {
        *self.last_page.borrow_mut() = page.to_owned();
        let was_released = self.view.borrow().is_none();
        self.show_desktop();
        if !was_released {
            self.send_ui_event(json!({
                "kind": "show",
                "value": { "page": page },
            }));
        }
    }

    fn hide_desktop(&self) {
        if self.tray.borrow().is_none() {
            return;
        }
        self.cancel_placement_timer();
        self.save_window_placement();
        self.window_visible.set(false);
        self.window.orderOut(None);
        self.bridge.visible(false);
        self.apply_dock_policy();
        self.schedule_light_release();
    }

    fn request_window_close(&self) {
        if self.tray.borrow().is_none() {
            self.request_quit();
            return;
        }
        let acknowledged = self.prefs.borrow()["closeToTrayAcknowledged"].as_bool() == Some(true);
        if acknowledged {
            self.hide_desktop();
        } else {
            self.send_ui_event(json!({ "kind": "closeRequested" }));
        }
    }

    fn set_dirty(&self, dirty: bool) {
        self.has_unsaved_drafts.set(dirty);
        if dirty {
            self.cancel_light_release();
        } else {
            self.schedule_light_release();
        }
    }

    fn apply_snapshot(&self, snapshot: &Value) {
        if let Some(page) = snapshot.get("page").and_then(|v| v.as_str()) {
            *self.last_page.borrow_mut() = page.to_owned();
        }
        if let Some(prefs) = snapshot.get("prefs")
            && prefs.is_object()
        {
            self.apply_prefs(prefs);
        }
    }

    fn apply_prefs(&self, new_prefs: &Value) {
        let release_changed = {
            let prev = self.prefs.borrow();
            if *prev == *new_prefs {
                return;
            }
            prev["lightMode"] != new_prefs["lightMode"]
                || prev["lightDelaySeconds"] != new_prefs["lightDelaySeconds"]
        };
        *self.prefs.borrow_mut() = new_prefs.clone();

        let appearance = parse_appearance(new_prefs["appearance"].as_str());
        let view_ref = self.view.borrow().clone();
        apply_appearance(&self.app, &self.window, view_ref.as_deref(), appearance);
        self.apply_dock_policy();
        if release_changed {
            self.schedule_light_release();
        }
    }

    fn apply_dock_policy(&self) {
        let tray_ready = self.tray.borrow().is_some();
        let policy = self
            .prefs
            .borrow()
            .get("dockVisibility")
            .and_then(|v| v.as_str())
            .unwrap_or("show")
            .to_owned();
        let hide_dock = tray_ready
            && (policy == "hide" || (policy == "follow-window" && !self.window_visible.get()));
        let desired = if hide_dock {
            NSApplicationActivationPolicy::Accessory
        } else {
            NSApplicationActivationPolicy::Regular
        };
        if self.app.activationPolicy() != desired {
            self.app.setActivationPolicy(desired);
            if desired == NSApplicationActivationPolicy::Regular && self.window_visible.get() {
                focus_window(&self.app, &self.window);
            }
        }
    }

    fn cancel_light_release(&self) {
        if let Some(timer) = self.light_timer.borrow_mut().take() {
            timer.invalidate();
        }
    }

    fn schedule_light_release(&self) {
        self.cancel_light_release();
        if self.window_visible.get() || self.has_unsaved_drafts.get() {
            return;
        }
        if self.prefs.borrow()["lightMode"].as_bool() != Some(true) {
            return;
        }
        let seconds = self
            .prefs
            .borrow()
            .get("lightDelaySeconds")
            .and_then(|v| v.as_f64())
            .unwrap_or(60.0)
            .max(1.0);
        let block = RcBlock::new(|_timer: NonNull<NSTimer>| {
            with_controller(|c| {
                if !c.window_visible.get() && !c.has_unsaved_drafts.get() {
                    c.release_view();
                }
            });
        });
        let timer =
            unsafe { NSTimer::scheduledTimerWithTimeInterval_repeats_block(seconds, false, &block) };
        *self.light_timer.borrow_mut() = Some(timer);
    }

    fn request_tray_menu(&self) {
        if self.tray_menu_pending.replace(true) {
            return;
        }
        let bridge = Arc::clone(&self.bridge);
        thread::spawn(move || {
            let reply = bridge.result("host.tray.menu", json!({}));
            run_on_main(move || {
                with_controller(|c| {
                    c.tray_menu_pending.set(false);
                    match reply {
                        Ok(items) => {
                            if let Some(tray) = c.tray.borrow().as_ref() {
                                tray.show_menu(&items);
                            }
                        }
                        Err(err) => {
                            c.show_desktop();
                            c.send_ui_event(json!({ "kind": "error", "value": err }));
                        }
                    }
                });
            });
        });
    }

    fn activate_tray_command(&self, command: String) {
        let bridge = Arc::clone(&self.bridge);
        thread::spawn(move || {
            if let Err(err) = bridge.result("host.tray.activate", json!({ "command": command })) {
                run_on_main(move || {
                    with_controller(|c| {
                        c.show_desktop();
                        c.send_ui_event(json!({ "kind": "error", "value": err }));
                    });
                });
            }
        });
    }

    fn on_should_terminate(&self, sys_quit: bool) -> NSApplicationTerminateReply {
        let (reply, should_start) = self
            .termination
            .borrow_mut()
            .on_should_terminate(sys_quit);
        if should_start {
            self.spawn_shutdown();
        }
        reply
    }

    fn request_quit(&self) {
        if self.termination.borrow_mut().begin_manual_quit() {
            self.spawn_shutdown();
        }
    }

    fn request_restart(&self) {
        if self.termination.borrow().quitting {
            return;
        }
        if let Err(err) = crate::plist::mark_relaunch_show(&self.config.home_dir) {
            log::warn!("restart marker: {err}");
        }
        self.restart_after_exit.set(true);
        self.request_quit();
    }

    fn spawn_shutdown(&self) {
        let bridge = Arc::clone(&self.bridge);
        let relaunch = self.restart_after_exit.get();
        thread::spawn(move || {
            let outcome = bridge.shutdown(relaunch);
            run_on_main(move || {
                with_controller(|c| match outcome {
                    ShutdownOutcome::Ok | ShutdownOutcome::BackendGone => {
                        c.finish_exit();
                    }
                    ShutdownOutcome::Failed(err) => {
                        c.restart_after_exit.set(false);
                        let action = c.termination.borrow_mut().on_shutdown_failed();
                        if let ExitAction::ReplyTerminate(false) = action {
                            c.app.replyToApplicationShouldTerminate(false);
                        }
                        c.show_desktop();
                        c.send_ui_event(json!({ "kind": "error", "value": err }));
                    }
                });
            });
        });
    }

    fn teardown_for_exit(&self) {
        if self.torn_down.replace(true) {
            return;
        }
        self.cancel_placement_timer();
        self.save_window_placement();
        self.cancel_light_release();
        self.bridge.stop_events();
        if let Some(view) = self.view.borrow_mut().take() {
            view.stop();
            let ns_view = view.view();
            ns_view.removeFromSuperview();
            self.window.setContentView(None);
        }
        self.channel.borrow_mut().take();
        self.tray.borrow_mut().take();
        self.window.setDelegate(None);
        self.window.orderOut(None);
    }

    fn finish_exit(&self) {
        self.teardown_for_exit();
        match self.termination.borrow_mut().finish_exit() {
            ExitAction::ReplyTerminate(approved) => {
                self.app.replyToApplicationShouldTerminate(approved);
            }
            ExitAction::StopEventLoop => {
                stop_event_loop(&self.app);
            }
            ExitAction::NoOp => {}
        }
    }

    fn handle_backend_event(&self, event: Value) {
        match event.get("kind").and_then(|v| v.as_str()).unwrap_or("") {
            "quit" => {
                // Exit cleanly via AppKit run loop / termination reply so
                // `gopurr-desktop --wait-for-frontend-exit` unblocks cleanly
                // without tearing down C++/Metal/QuickJS statics via exit(0).
                self.finish_exit();
                return;
            }
            "show" => {
                if let Some(page) = event
                    .get("value")
                    .and_then(|v| v.get("page"))
                    .and_then(|v| v.as_str())
                {
                    *self.last_page.borrow_mut() = page.to_owned();
                }
                let was_released = self.view.borrow().is_none();
                self.show_desktop();
                if was_released {
                    return;
                }
            }
            "prefs" => {
                if let Some(prefs) = event.get("value")
                    && prefs.is_object()
                {
                    self.apply_prefs(prefs);
                }
            }
            _ => {}
        }
        self.send_ui_event(event);
    }

    fn send_ui_event(&self, event: Value) {
        if let Some(channel) = self.channel.borrow().as_ref() {
            let _ = channel.send("desktop.event", event);
        }
    }
}

fn snapshot_summary_event(result: &Value) -> Value {
    let mut value = serde_json::Map::new();
    if let Some(prefs) = result.get("prefs").filter(|p| p.is_object()) {
        value.insert("prefs".into(), prefs.clone());
    }
    if let Some(page) = result.get("page").filter(|p| p.is_string()) {
        value.insert("page".into(), page.clone());
    }
    json!({
        "kind": "snapshot",
        "value": Value::Object(value),
    })
}

fn load_ui_bundle(resources_dir: &Path) -> Result<Bundle, String> {
    let bundle_path = resources_dir.join("nsh/bundle.nshc");
    let mut bundle = unsafe { Bundle::read_trusted(&bundle_path) }
        .map_err(|e| format!("Cannot load UI bundle {}: {e}", bundle_path.display()))?;
    let granted = parse_capabilities(
        &json!({
            "host": CHANNELS,
            "application": true,
            "windows": { "kinds": ["normal"], "max": 1 },
            "statusBar": true,
        })
        .to_string(),
    )?;
    let declared = bundle.policy.declared.clone();
    bundle = bundle.with_policy(Policy {
        declared,
        granted: Some(granted),
        ..Default::default()
    });
    Ok(bundle)
}

fn updater_signed(resources_dir: &Path, bundle: &Bundle) -> bool {
    let path = resources_dir.join("nsh/assets/nsh-updater.json");
    let bytes = match std::fs::read(&path) {
        Ok(bytes) => bytes,
        Err(_) => return false,
    };
    match nsh_updater::Config::parse(&bytes) {
        Ok(feed) => {
            feed.public_key.is_some() && bundle.app_id.as_deref() == Some(feed.id.as_str())
        }
        Err(err) => {
            log::warn!("{}: {err}", path.display());
            false
        }
    }
}

fn show_fatal_alert(mtm: MainThreadMarker, title: &str, detail: &str) {
    let app = NSApplication::sharedApplication(mtm);
    app.setActivationPolicy(NSApplicationActivationPolicy::Regular);
    let delegate = GopurrFatalAlertDelegate::alloc(mtm).set_ivars(FatalAlertContent {
        title: title.to_owned(),
        detail: detail.to_owned(),
    });
    let delegate: Retained<GopurrFatalAlertDelegate> =
        unsafe { msg_send![super(delegate), init] };
    app.setDelegate(Some(ProtocolObject::from_ref(&*delegate)));
    app.run();
    app.setDelegate(None);
    drop(delegate);
}

fn initial_activation_policy(
    prefs: &Value,
    show_window_on_launch: bool,
) -> NSApplicationActivationPolicy {
    let initial_silent =
        prefs["silentStart"].as_bool() == Some(true) && !show_window_on_launch;
    let initial_dock_hide = prefs["dockVisibility"].as_str() == Some("hide")
        || (prefs["dockVisibility"].as_str() == Some("follow-window") && initial_silent);
    if initial_silent || initial_dock_hide {
        NSApplicationActivationPolicy::Accessory
    } else {
        NSApplicationActivationPolicy::Regular
    }
}

pub fn run() -> Result<(), String> {
    let mtm =
        MainThreadMarker::new().ok_or_else(|| "Gopurr must run on the main thread".to_owned())?;
    let config = match resolve_launch_config() {
        Ok(config) => config,
        Err(err) => {
            show_fatal_alert(mtm, "Cannot start Gopurr", &err);
            return Err(err);
        }
    };

    // Preflight single-instance lock BEFORE initializing AppKit so a second-instance
    // launch forwards activation and exits immediately with zero Dock bounce.
    let preflight = match NativeBridge::preflight(&config) {
        Ok(preflight) => preflight,
        Err(err) => {
            show_fatal_alert(mtm, "Cannot start Gopurr", &err);
            return Err(err);
        }
    };
    if !preflight {
        NativeBridge::activate_existing(&config);
        return Ok(());
    }

    // Ensure launchd/loginwindow always delivers `applicationShouldTerminate:`
    // instead of abrupt SIGKILL on logout/restart/shutdown.
    NSProcessInfo::processInfo().disableSuddenTermination();

    // Check in with LaunchServices and claim the Dock launch ASN BEFORE spawning
    // `gopurr-desktop`, so the child backend never steals the launch ticket.
    let app = NSApplication::sharedApplication(mtm);
    let prelaunch_prefs = read_initial_prefs(&config.home_dir);
    let prelaunch_show_window =
        config.show_window_on_launch || has_fresh_relaunch_show(&config.home_dir);
    app.setActivationPolicy(initial_activation_policy(
        &prelaunch_prefs,
        prelaunch_show_window,
    ));

    let bridge = match NativeBridge::open_after_preflight(config.clone()) {
        Ok(OpenOutcome::Ready(bridge)) => bridge,
        Ok(OpenOutcome::AlreadyRunning) => {
            NativeBridge::activate_existing(&config);
            return Ok(());
        }
        Err(err) => {
            show_fatal_alert(mtm, "Cannot start Gopurr", &err);
            return Err(err);
        }
    };

    // Query initial desktop.snapshot once from the ready backend so post-migration
    // prefs and one-shot `startup.showWindow` (e.g. post-update relaunch) are known
    // before choosing the authoritative activation policy and window visibility.
    let initial_snapshot = bridge.result("desktop.snapshot", json!({})).ok();
    let initial_prefs = initial_snapshot
        .as_ref()
        .and_then(|s| s.get("prefs"))
        .filter(|p| p.is_object())
        .cloned()
        .unwrap_or(prelaunch_prefs);
    let snapshot_show_window = initial_snapshot
        .as_ref()
        .and_then(|s| s.get("startup"))
        .and_then(|st| st.get("showWindow"))
        .and_then(|v| v.as_bool())
        == Some(true);
    let show_window_on_launch = config.show_window_on_launch || snapshot_show_window;
    let initial_page = if std::env::var_os("GOPURR_NATIVE_PAGE").is_some() {
        config.initial_page.clone()
    } else {
        initial_snapshot
            .as_ref()
            .and_then(|s| s.get("page"))
            .and_then(|v| v.as_str())
            .filter(|p| crate::plist::VALID_PAGES.contains(p))
            .map(str::to_owned)
            .unwrap_or_else(|| config.initial_page.clone())
    };

    let mut bundle = match load_ui_bundle(&config.resources_dir) {
        Ok(b) => b,
        Err(err) => {
            let _ = bridge.shutdown(false);
            show_fatal_alert(mtm, "Cannot start Gopurr", &err);
            return Err(err);
        }
    };
    let saved_placement = {
        let mut read_bundle = bundle.clone();
        if let Some(window) = read_bundle.main_window.as_mut() {
            window.restore_bounds = true;
        }
        let mut placement = nsh_engine::EngineConfig::new(App::Js(read_bundle));
        placement.data_dir = Some(config.home_dir.join("ui"));
        placement.main_window_placement(&crate::window::displays(mtm))
    };
    if let Some(window) = bundle.main_window.as_mut() {
        window.restore_bounds = false;
    }
    let restore_mode = saved_placement.map_or(WindowMode::Normal, |placement| placement.mode);
    let signed_updates = updater_signed(&config.resources_dir, &bundle);
    let restart_after_exit = Rc::new(Cell::new(false));

    nsh_platform_macos::set_ui_sets(vec![nsh_base::registry()]);

    let initial_silent =
        initial_prefs["silentStart"].as_bool() == Some(true) && !show_window_on_launch;
    let initial_policy = initial_activation_policy(&initial_prefs, show_window_on_launch);
    if app.activationPolicy() != initial_policy {
        app.setActivationPolicy(initial_policy);
    }

    let app_delegate = GopurrAppDelegate::alloc(mtm).set_ivars(());
    let app_delegate: Retained<GopurrAppDelegate> = unsafe { msg_send![super(app_delegate), init] };
    app.setDelegate(Some(ProtocolObject::from_ref(&*app_delegate)));

    install_main_menu(mtm, &app, "Gopurr", &app_delegate);

    let initial_appearance = parse_appearance(initial_prefs["appearance"].as_str());
    let window = create_window(mtm, "Gopurr", initial_appearance, saved_placement);
    let initial_windowed_frame = window.frame();
    let window_delegate = GopurrWindowDelegate::alloc(mtm).set_ivars(());
    let window_delegate: Retained<GopurrWindowDelegate> =
        unsafe { msg_send![super(window_delegate), init] };
    window.setDelegate(Some(ProtocolObject::from_ref(&*window_delegate)));
    apply_appearance(&app, &window, None, initial_appearance);

    let controller = Rc::new(AppController {
        mtm,
        app: app.clone(),
        window,
        _window_delegate: window_delegate,
        last_page: RefCell::new(initial_page),
        config,
        show_window_on_launch,
        bundle,
        signed_updates,
        restart_after_exit: Rc::clone(&restart_after_exit),
        bridge,
        tray: RefCell::new(None),
        view: RefCell::new(None),
        channel: RefCell::new(None),
        prefs: RefCell::new(initial_prefs),
        window_visible: Cell::new(!initial_silent),
        window_shown: Cell::new(false),
        restore_mode: Cell::new(restore_mode),
        windowed_frame: Cell::new(Some(initial_windowed_frame)),
        window_transitioning: Cell::new(false),
        live_resize: Cell::new(false),
        placement_timer: RefCell::new(None),
        last_saved_placement: RefCell::new(saved_placement),
        launch_finished: Cell::new(false),
        initial_activation_pending: Cell::new(false),
        has_unsaved_drafts: Cell::new(false),
        termination: RefCell::new(TerminationState::default()),
        torn_down: Cell::new(false),
        tray_menu_pending: Cell::new(false),
        titlebar_inset: Cell::new(TITLEBAR_INSET),
        light_timer: RefCell::new(None),
    });

    CONTROLLER.with(|slot| *slot.borrow_mut() = Some(Rc::clone(&controller)));

    app.run();

    // Tear down and release all controller/AppKit resources cleanly before
    // returning from main().
    controller.teardown_for_exit();
    CONTROLLER.with(|slot| *slot.borrow_mut() = None);
    drop(controller);
    app.setDelegate(None);
    drop(app_delegate);
    nsh_core::restart::run_at_exit();
    if restart_after_exit.get() {
        if let Err(err) = nsh_core::restart::spawn_after_exit() {
            log::error!("restart after update: {err}");
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn termination_state_handles_normal_appkit_quit_and_reentry() {
        let mut state = TerminationState::default();
        assert_eq!(
            state.on_should_terminate(false),
            (NSApplicationTerminateReply::TerminateLater, true)
        );
        assert!(!state.system_shutdown);
        assert!(state.pending_appkit_terminate);

        // Second Cmd+Q while shutdown is in flight does not spawn a duplicate shutdown.
        assert_eq!(
            state.on_should_terminate(false),
            (NSApplicationTerminateReply::TerminateLater, false)
        );

        // Once shutdown finishes, reply approved and mark terminating_now.
        assert_eq!(state.finish_exit(), ExitAction::ReplyTerminate(true));
        assert!(state.terminating_now);

        // Any subsequent re-entry from AppKit returns TerminateNow.
        assert_eq!(
            state.on_should_terminate(false),
            (NSApplicationTerminateReply::TerminateNow, false)
        );
        // Duplicate finish_exit (e.g. concurrent backend quit event) is a no-op.
        assert_eq!(state.finish_exit(), ExitAction::NoOp);
    }

    #[test]
    fn termination_state_cancels_cleanly_on_shutdown_failure() {
        let mut state = TerminationState::default();
        assert_eq!(
            state.on_should_terminate(true),
            (NSApplicationTerminateReply::TerminateLater, true)
        );
        assert!(state.system_shutdown);

        assert_eq!(state.on_shutdown_failed(), ExitAction::ReplyTerminate(false));
        assert!(!state.quitting);
        assert!(!state.system_shutdown);
        assert!(!state.pending_appkit_terminate);
        assert!(!state.terminating_now);

        // User can retry Quit after fixing the issue.
        assert_eq!(
            state.on_should_terminate(false),
            (NSApplicationTerminateReply::TerminateLater, true)
        );
        assert_eq!(state.finish_exit(), ExitAction::ReplyTerminate(true));
    }

    #[test]
    fn termination_state_stops_event_loop_on_backend_quit_without_appkit_request() {
        let mut state = TerminationState::default();
        assert_eq!(state.finish_exit(), ExitAction::StopEventLoop);
        assert!(state.terminating_now);
        assert_eq!(state.finish_exit(), ExitAction::NoOp);
    }

    #[test]
    fn termination_state_manual_quit_deduplicates_with_appkit_terminate() {
        let mut state = TerminationState::default();
        assert!(state.begin_manual_quit());
        assert!(!state.begin_manual_quit());

        // If macOS logout arrives while manual quit is already running, attach
        // pending_appkit_terminate without starting a second shutdown.
        assert_eq!(
            state.on_should_terminate(true),
            (NSApplicationTerminateReply::TerminateLater, false)
        );
        assert!(state.system_shutdown);
        assert_eq!(state.finish_exit(), ExitAction::ReplyTerminate(true));
    }

    #[test]
    fn initial_activation_policy_matches_prefs_and_show_override() {
        assert_eq!(
            initial_activation_policy(&json!({}), false),
            NSApplicationActivationPolicy::Regular
        );
        assert_eq!(
            initial_activation_policy(
                &json!({ "dockVisibility": "hide", "silentStart": false }),
                false
            ),
            NSApplicationActivationPolicy::Accessory
        );
        assert_eq!(
            initial_activation_policy(
                &json!({ "dockVisibility": "follow-window", "silentStart": true }),
                false
            ),
            NSApplicationActivationPolicy::Accessory
        );
        assert_eq!(
            initial_activation_policy(
                &json!({ "dockVisibility": "follow-window", "silentStart": true }),
                true
            ),
            NSApplicationActivationPolicy::Regular
        );
    }
}
