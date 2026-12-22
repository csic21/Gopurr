use nsh_core::{
    desktop::{Display, DisplayId, WindowMode, WindowPlacement},
    geometry::{Bounds, Points, point, px, size},
    storage::{StorageBackend, StorageChange},
};
use nsh_platform_macos::{AppView, Appearance};
use objc2::{MainThreadMarker, MainThreadOnly, rc::Retained, runtime::AnyObject, sel};
use objc2_app_kit::{
    NSAppearance, NSAppearanceCustomization, NSAppearanceNameAqua, NSAppearanceNameDarkAqua,
    NSApplication, NSBackingStoreType, NSColor, NSEventModifierFlags, NSMenu, NSMenuItem, NSScreen,
    NSWindow, NSWindowButton, NSWindowStyleMask, NSWindowTitleVisibility,
};
use objc2_foundation::{NSArray, NSPoint, NSRect, NSSize, NSString};
use std::path::Path;

pub const DEFAULT_WIDTH: f64 = 1060.0;
pub const DEFAULT_HEIGHT: f64 = 720.0;
pub const MIN_WIDTH: f64 = 840.0;
pub const MIN_HEIGHT: f64 = 560.0;
pub const MAX_WIDTH: f64 = 7680.0;
pub const MAX_HEIGHT: f64 = 4320.0;
pub const TITLEBAR_HEIGHT: f64 = 38.0;
pub const TITLEBAR_INSET: f64 = 80.0;
const PLACEMENT_KEY: &str = "nsh.window:main";

const LIGHT_BG: (f64, f64, f64) = (238.0 / 255.0, 241.0 / 255.0, 246.0 / 255.0);
const DARK_BG: (f64, f64, f64) = (8.0 / 255.0, 9.0 / 255.0, 13.0 / 255.0);

pub fn parse_appearance(value: Option<&str>) -> Appearance {
    match value {
        Some("dark") => Appearance::Dark,
        Some("light") => Appearance::Light,
        _ => Appearance::System,
    }
}

pub fn create_window(
    mtm: MainThreadMarker,
    title: &str,
    appearance: Appearance,
    placement: Option<WindowPlacement>,
) -> Retained<NSWindow> {
    let rect = NSRect::new(
        NSPoint::new(0.0, 0.0),
        NSSize::new(DEFAULT_WIDTH, DEFAULT_HEIGHT),
    );
    let style = NSWindowStyleMask::Titled
        | NSWindowStyleMask::Closable
        | NSWindowStyleMask::Miniaturizable
        | NSWindowStyleMask::Resizable
        | NSWindowStyleMask::FullSizeContentView;

    let window = unsafe {
        NSWindow::initWithContentRect_styleMask_backing_defer(
            NSWindow::alloc(mtm),
            rect,
            style,
            NSBackingStoreType::Buffered,
            false,
        )
    };
    window.setTitle(&NSString::from_str(title));
    window.setTitlebarAppearsTransparent(true);
    window.setTitleVisibility(NSWindowTitleVisibility::Hidden);
    unsafe { window.setReleasedWhenClosed(false) };
    window.setRestorable(false);
    window.setContentMinSize(NSSize::new(MIN_WIDTH, MIN_HEIGHT));
    window.setContentMaxSize(NSSize::new(MAX_WIDTH, MAX_HEIGHT));
    if let Some(placement) = placement {
        apply_bounds(&window, placement.bounds, mtm);
    } else {
        window.center();
    }

    apply_window_appearance(&window, appearance);
    let _ = apply_chrome(&window);
    window
}

fn apply_bounds(window: &NSWindow, bounds: Bounds<Points>, mtm: MainThreadMarker) {
    window.setFrame_display(
        from_bounds(clamp_bounds(bounds), primary_height(mtm)),
        false,
    );
}

pub fn apply_mode(window: &NSWindow, mode: WindowMode) {
    match mode {
        WindowMode::Normal => {
            if window.isZoomed() {
                window.zoom(None);
            }
        }
        WindowMode::Maximized => {
            if !window.isZoomed() {
                window.zoom(None);
            }
        }
        WindowMode::FullScreen => {
            if !window.styleMask().contains(NSWindowStyleMask::FullScreen) {
                window.toggleFullScreen(None);
            }
        }
    }
}

pub fn is_fullscreen(window: &NSWindow) -> bool {
    window.styleMask().contains(NSWindowStyleMask::FullScreen)
}

pub fn window_placement(
    window: &NSWindow,
    windowed_frame: Option<NSRect>,
    mtm: MainThreadMarker,
) -> WindowPlacement {
    let mode = if is_fullscreen(window) {
        WindowMode::FullScreen
    } else if window.isZoomed() {
        WindowMode::Maximized
    } else {
        WindowMode::Normal
    };
    let frame = if mode == WindowMode::Normal {
        window.frame()
    } else {
        windowed_frame.unwrap_or_else(|| window.frame())
    };
    WindowPlacement::new(mode, to_bounds(frame, primary_height(mtm)))
}

pub fn save_placement(data_dir: &Path, placement: &WindowPlacement) {
    let Ok(value) = serde_json::to_string(placement) else {
        return;
    };
    let storage = nsh_engine::FileStorage::open(data_dir);
    if let Err(err) = storage.write(StorageChange::Set(PLACEMENT_KEY.to_owned(), value)) {
        log::warn!("window placement: {err}");
    }
}

pub fn displays(mtm: MainThreadMarker) -> Vec<Display> {
    let primary = primary_height(mtm);
    NSScreen::screens(mtm)
        .iter()
        .map(|screen| {
            let frame = screen.frame();
            Display::new(
                DisplayId::default(),
                to_bounds(frame, primary),
                to_bounds(screen.visibleFrame(), primary),
                frame.origin.x == 0.0 && frame.origin.y == 0.0,
            )
        })
        .collect()
}

fn primary_height(mtm: MainThreadMarker) -> f64 {
    NSScreen::screens(mtm)
        .firstObject()
        .map_or(0.0, |screen| screen.frame().size.height)
}

fn to_bounds(rect: NSRect, primary_height: f64) -> Bounds<Points> {
    let top = primary_height - (rect.origin.y + rect.size.height);
    Bounds::new(
        point(px(rect.origin.x as f32), px(top as f32)),
        size(px(rect.size.width as f32), px(rect.size.height as f32)),
    )
}

fn from_bounds(bounds: Bounds<Points>, primary_height: f64) -> NSRect {
    let height = f64::from(bounds.size.height.0);
    NSRect::new(
        NSPoint::new(
            f64::from(bounds.origin.x.0),
            primary_height - f64::from(bounds.origin.y.0) - height,
        ),
        NSSize::new(f64::from(bounds.size.width.0), height),
    )
}

fn clamp_bounds(bounds: Bounds<Points>) -> Bounds<Points> {
    let width = f64::from(bounds.size.width.0);
    let width = if width.is_finite() {
        width.clamp(MIN_WIDTH, MAX_WIDTH)
    } else {
        MIN_WIDTH
    };
    let height = f64::from(bounds.size.height.0);
    let height = if height.is_finite() {
        height.clamp(MIN_HEIGHT, MAX_HEIGHT)
    } else {
        MIN_HEIGHT
    };
    Bounds::new(
        bounds.origin,
        size(Points(width as f32), Points(height as f32)),
    )
}

pub fn apply_appearance(
    app: &NSApplication,
    window: &NSWindow,
    view: Option<&AppView>,
    appearance: Appearance,
) {
    let ns_appearance = match appearance {
        Appearance::Light => NSAppearance::appearanceNamed(unsafe { NSAppearanceNameAqua }),
        Appearance::Dark => NSAppearance::appearanceNamed(unsafe { NSAppearanceNameDarkAqua }),
        Appearance::System => None,
    };
    app.setAppearance(ns_appearance.as_deref());
    apply_window_appearance(window, appearance);
    if let Some(view) = view {
        view.set_appearance(appearance);
    }
    let _ = apply_chrome(window);
}

fn apply_window_appearance(window: &NSWindow, appearance: Appearance) {
    let ns_appearance = match appearance {
        Appearance::Light => NSAppearance::appearanceNamed(unsafe { NSAppearanceNameAqua }),
        Appearance::Dark => NSAppearance::appearanceNamed(unsafe { NSAppearanceNameDarkAqua }),
        Appearance::System => None,
    };
    window.setAppearance(ns_appearance.as_deref());

    let is_dark = match appearance {
        Appearance::Dark => true,
        Appearance::Light => false,
        Appearance::System => {
            let names = NSArray::from_slice(&[
                unsafe { NSAppearanceNameAqua },
                unsafe { NSAppearanceNameDarkAqua },
            ]);
            window
                .effectiveAppearance()
                .bestMatchFromAppearancesWithNames(&names)
                .is_some_and(|matched| matched.isEqualToString(unsafe { NSAppearanceNameDarkAqua }))
        }
    };
    let (r, g, b) = if is_dark { DARK_BG } else { LIGHT_BG };
    let color = NSColor::colorWithSRGBRed_green_blue_alpha(r, g, b, 1.0);
    window.setBackgroundColor(Some(&color));
}

/// Positions the native macOS traffic-light buttons centered inside the 38pt
/// titlebar strip using public `NSWindow::standardWindowButton` APIs.
/// Returns the horizontal titlebar inset in points (80pt normally, 0pt in fullscreen).
pub fn apply_chrome(window: &NSWindow) -> f64 {
    if window.styleMask().contains(NSWindowStyleMask::FullScreen) {
        return 0.0;
    }

    let Some(close) = window.standardWindowButton(NSWindowButton::CloseButton) else {
        return TITLEBAR_INSET;
    };
    let Some(mini) = window.standardWindowButton(NSWindowButton::MiniaturizeButton) else {
        return TITLEBAR_INSET;
    };
    let Some(zoom) = window.standardWindowButton(NSWindowButton::ZoomButton) else {
        return TITLEBAR_INSET;
    };
    let Some(titlebar_view) = (unsafe { close.superview() }) else {
        return TITLEBAR_INSET;
    };
    let Some(container) = (unsafe { titlebar_view.superview() }) else {
        return TITLEBAR_INSET;
    };
    let Some(theme_frame) = (unsafe { container.superview() }) else {
        return TITLEBAR_INSET;
    };

    let close_frame = close.frame();
    let mini_frame = mini.frame();
    let measured_gap = mini_frame.origin.x - close_frame.origin.x;
    let gap = if measured_gap > 1.0 {
        measured_gap
    } else {
        20.0
    };
    let left = 20.0;
    let top = 12.0;
    let bar_h = (close_frame.size.height + top * 2.0).max(TITLEBAR_HEIGHT);

    let theme_bounds = theme_frame.bounds();
    let desired_container = NSRect::new(
        NSPoint::new(0.0, theme_bounds.size.height - bar_h),
        NSSize::new(theme_bounds.size.width, bar_h),
    );
    if !rects_close(container.frame(), desired_container) {
        container.setFrame(desired_container);
    }

    let desired_titlebar = NSRect::new(
        NSPoint::new(0.0, 0.0),
        NSSize::new(desired_container.size.width, bar_h),
    );
    if !rects_close(titlebar_view.frame(), desired_titlebar) {
        titlebar_view.setFrame(desired_titlebar);
    }

    let y = ((bar_h - close_frame.size.height) / 2.0).round();
    for (idx, button) in [&close, &mini, &zoom].into_iter().enumerate() {
        let mut frame = button.frame();
        frame.origin.x = left + (idx as f64) * gap;
        frame.origin.y = y;
        if !rects_close(button.frame(), frame) {
            button.setFrame(frame);
        }
    }

    TITLEBAR_INSET
}

fn rects_close(a: NSRect, b: NSRect) -> bool {
    (a.origin.x - b.origin.x).abs() < 0.5
        && (a.origin.y - b.origin.y).abs() < 0.5
        && (a.size.width - b.size.width).abs() < 0.5
        && (a.size.height - b.size.height).abs() < 0.5
}

pub fn focus_window(app: &NSApplication, window: &NSWindow) {
    if window.isMiniaturized() {
        window.deminiaturize(None);
    }
    #[allow(deprecated)]
    app.activateIgnoringOtherApps(true);
    window.makeKeyAndOrderFront(None);
}

/// Installs a standard macOS menu bar (App, Edit, Window) so standard shortcuts
/// (`Cmd+C/V/X/A/Z`, `Cmd+W`, `Cmd+M`, `Cmd+H`, `Cmd+Q`, `Cmd+,`, `Ctrl+Cmd+F`)
/// work naturally via the AppKit responder chain.
pub fn install_main_menu(
    mtm: MainThreadMarker,
    app: &NSApplication,
    app_name: &str,
    settings_target: &AnyObject,
) {
    let main_menu = NSMenu::new(mtm);

    // Application menu
    let app_menu_item = NSMenuItem::new(mtm);
    let app_menu = NSMenu::initWithTitle(NSMenu::alloc(mtm), &NSString::from_str(app_name));

    add_item(
        mtm,
        &app_menu,
        &format!("About {app_name}"),
        Some(sel!(orderFrontStandardAboutPanel:)),
        "",
        None,
        None,
    );
    app_menu.addItem(&NSMenuItem::separatorItem(mtm));
    add_item(
        mtm,
        &app_menu,
        "Settings…",
        Some(sel!(openSettings:)),
        ",",
        None,
        Some(settings_target),
    );
    app_menu.addItem(&NSMenuItem::separatorItem(mtm));
    add_item(
        mtm,
        &app_menu,
        &format!("Hide {app_name}"),
        Some(sel!(hide:)),
        "h",
        None,
        None,
    );
    add_item(
        mtm,
        &app_menu,
        "Hide Others",
        Some(sel!(hideOtherApplications:)),
        "h",
        Some(NSEventModifierFlags::Command | NSEventModifierFlags::Option),
        None,
    );
    add_item(
        mtm,
        &app_menu,
        "Show All",
        Some(sel!(unhideAllApplications:)),
        "",
        None,
        None,
    );
    app_menu.addItem(&NSMenuItem::separatorItem(mtm));
    add_item(
        mtm,
        &app_menu,
        &format!("Quit {app_name}"),
        Some(sel!(terminate:)),
        "q",
        None,
        None,
    );

    app_menu_item.setSubmenu(Some(&app_menu));
    main_menu.addItem(&app_menu_item);

    // Edit menu (targets nil so responder chain delivers to focused text fields)
    let edit_menu_item = NSMenuItem::new(mtm);
    let edit_menu = NSMenu::initWithTitle(NSMenu::alloc(mtm), &NSString::from_str("Edit"));
    add_item(mtm, &edit_menu, "Undo", Some(sel!(undo:)), "z", None, None);
    add_item(
        mtm,
        &edit_menu,
        "Redo",
        Some(sel!(redo:)),
        "Z",
        Some(NSEventModifierFlags::Command | NSEventModifierFlags::Shift),
        None,
    );
    edit_menu.addItem(&NSMenuItem::separatorItem(mtm));
    add_item(mtm, &edit_menu, "Cut", Some(sel!(cut:)), "x", None, None);
    add_item(mtm, &edit_menu, "Copy", Some(sel!(copy:)), "c", None, None);
    add_item(
        mtm,
        &edit_menu,
        "Paste",
        Some(sel!(paste:)),
        "v",
        None,
        None,
    );
    add_item(
        mtm,
        &edit_menu,
        "Select All",
        Some(sel!(selectAll:)),
        "a",
        None,
        None,
    );
    edit_menu_item.setSubmenu(Some(&edit_menu));
    main_menu.addItem(&edit_menu_item);

    // Window menu
    let window_menu_item = NSMenuItem::new(mtm);
    let window_menu = NSMenu::initWithTitle(NSMenu::alloc(mtm), &NSString::from_str("Window"));
    add_item(
        mtm,
        &window_menu,
        "Close",
        Some(sel!(performClose:)),
        "w",
        None,
        None,
    );
    add_item(
        mtm,
        &window_menu,
        "Minimize",
        Some(sel!(performMiniaturize:)),
        "m",
        None,
        None,
    );
    add_item(
        mtm,
        &window_menu,
        "Zoom",
        Some(sel!(performZoom:)),
        "",
        None,
        None,
    );
    window_menu.addItem(&NSMenuItem::separatorItem(mtm));
    add_item(
        mtm,
        &window_menu,
        "Enter Full Screen",
        Some(sel!(toggleFullScreen:)),
        "f",
        Some(NSEventModifierFlags::Command | NSEventModifierFlags::Control),
        None,
    );
    window_menu_item.setSubmenu(Some(&window_menu));
    main_menu.addItem(&window_menu_item);

    app.setMainMenu(Some(&main_menu));
    app.setWindowsMenu(Some(&window_menu));
}

fn add_item(
    mtm: MainThreadMarker,
    menu: &NSMenu,
    title: &str,
    action: Option<objc2::runtime::Sel>,
    key: &str,
    modifiers: Option<NSEventModifierFlags>,
    target: Option<&AnyObject>,
) {
    let item = unsafe {
        NSMenuItem::initWithTitle_action_keyEquivalent(
            NSMenuItem::alloc(mtm),
            &NSString::from_str(title),
            action,
            &NSString::from_str(key),
        )
    };
    if let Some(mods) = modifiers {
        item.setKeyEquivalentModifierMask(mods);
    }
    if let Some(target) = target {
        unsafe { item.setTarget(Some(target)) };
    }
    menu.addItem(&item);
}

#[cfg(test)]
mod tests {
    use super::*;

    fn bounds(x: f32, y: f32, width: f32, height: f32) -> Bounds<Points> {
        Bounds::new(point(px(x), px(y)), size(px(width), px(height)))
    }

    #[test]
    fn screen_bounds_round_trip_between_appkit_and_nsh_coordinates() {
        let primary = 900.0;
        let appkit = NSRect::new(NSPoint::new(100.0, 200.0), NSSize::new(800.0, 500.0));
        let nsh = to_bounds(appkit, primary);
        assert_eq!(nsh, bounds(100.0, 200.0, 800.0, 500.0));
        let back = from_bounds(nsh, primary);
        assert_eq!(back.origin.x, 100.0);
        assert_eq!(back.origin.y, 200.0);
        assert_eq!(back.size.width, 800.0);
        assert_eq!(back.size.height, 500.0);
    }

    #[test]
    fn restored_bounds_keep_the_minimum_and_maximum_window_size() {
        assert_eq!(
            clamp_bounds(bounds(10.0, 20.0, 300.0, 200.0)),
            bounds(10.0, 20.0, MIN_WIDTH as f32, MIN_HEIGHT as f32)
        );
        assert_eq!(
            clamp_bounds(bounds(10.0, 20.0, 9999.0, 9999.0)),
            bounds(10.0, 20.0, MAX_WIDTH as f32, MAX_HEIGHT as f32)
        );
        assert_eq!(
            clamp_bounds(bounds(10.0, 20.0, f32::NAN, f32::INFINITY)),
            bounds(10.0, 20.0, MIN_WIDTH as f32, MIN_HEIGHT as f32)
        );
    }
}
