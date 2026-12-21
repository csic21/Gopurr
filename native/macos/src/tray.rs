use objc2::{
    AnyThread, DefinedClass, MainThreadMarker, MainThreadOnly, define_class, msg_send,
    rc::Retained, sel,
};
use objc2_app_kit::{
    NSAccessibility, NSApplication, NSControlStateValueOff, NSControlStateValueOn, NSEventMask,
    NSEventModifierFlags, NSEventType, NSImage, NSMenu, NSMenuItem, NSStatusBar, NSStatusItem,
    NSVariableStatusItemLength,
};
use objc2_foundation::{NSObject, NSObjectProtocol, NSSize, NSString};
use serde_json::Value;
use std::{cell::RefCell, path::Path, rc::Rc};

const TRAY_TOOLTIP: &str = "Gopurr · 左键显示窗口，右键打开菜单";
const TRAY_AUTOSAVE_NAME: &str = "Gopurr.Main";

pub struct TrayCallbacks {
    pub on_left_click: Box<dyn Fn()>,
    pub on_right_click: Box<dyn Fn()>,
    pub on_command: Rc<dyn Fn(String)>,
}

define_class!(
    #[unsafe(super(NSObject))]
    #[thread_kind = MainThreadOnly]
    #[ivars = RefCell<Option<TrayCallbacks>>]
    #[name = "GopurrTrayTarget"]
    struct TrayTarget;

    unsafe impl NSObjectProtocol for TrayTarget {}

    impl TrayTarget {
        #[unsafe(method(statusItemClicked:))]
        fn status_item_clicked(&self, _sender: Option<&NSObject>) {
            let mtm = self.mtm();
            let event = NSApplication::sharedApplication(mtm).currentEvent();
            let secondary = event.is_some_and(|ev| {
                matches!(
                    ev.r#type(),
                    NSEventType::RightMouseUp | NSEventType::RightMouseDown
                ) || ev.modifierFlags().contains(NSEventModifierFlags::Control)
            });
            if let Some(cb) = self.ivars().borrow().as_ref() {
                if secondary {
                    (cb.on_right_click)();
                } else {
                    (cb.on_left_click)();
                }
            }
        }
    }
);

struct MenuTargetIvars {
    commands: RefCell<Vec<String>>,
    on_command: Rc<dyn Fn(String)>,
}

define_class!(
    #[unsafe(super(NSObject))]
    #[thread_kind = MainThreadOnly]
    #[ivars = MenuTargetIvars]
    #[name = "GopurrTrayMenuTarget"]
    struct TrayMenuTarget;

    unsafe impl NSObjectProtocol for TrayMenuTarget {}

    impl TrayMenuTarget {
        #[unsafe(method(trayMenuItemChosen:))]
        fn tray_menu_item_chosen(&self, sender: &NSMenuItem) {
            let index = sender.tag();
            if index < 0 {
                return;
            }
            let command = self
                .ivars()
                .commands
                .borrow()
                .get(index as usize)
                .cloned();
            if let Some(command) = command {
                (self.ivars().on_command)(command);
            }
        }
    }
);

pub struct TrayController {
    mtm: MainThreadMarker,
    status_item: Retained<NSStatusItem>,
    target: Retained<TrayTarget>,
    on_command: Rc<dyn Fn(String)>,
    active_menu_target: RefCell<Option<Retained<TrayMenuTarget>>>,
}

impl TrayController {
    pub fn new(
        mtm: MainThreadMarker,
        resources_dir: &Path,
        callbacks: TrayCallbacks,
    ) -> Result<Self, String> {
        let status_item =
            NSStatusBar::systemStatusBar().statusItemWithLength(NSVariableStatusItemLength);
        status_item.setAutosaveName(Some(&NSString::from_str(TRAY_AUTOSAVE_NAME)));

        let on_command = Rc::clone(&callbacks.on_command);
        let target = TrayTarget::alloc(mtm).set_ivars(RefCell::new(Some(callbacks)));
        let target: Retained<TrayTarget> = unsafe { msg_send![super(target), init] };

        let button = status_item
            .button(mtm)
            .ok_or_else(|| "NSStatusItem button unavailable".to_owned())?;

        let icon_path = resources_dir.join("TrayTemplate.png");
        let ns_path = NSString::from_str(&icon_path.to_string_lossy());
        if let Some(image) = NSImage::initWithContentsOfFile(NSImage::alloc(), &ns_path) {
            image.setSize(NSSize::new(18.0, 18.0));
            image.setTemplate(true);
            button.setImage(Some(&image));
        } else {
            button.setTitle(&NSString::from_str("G"));
        }

        let tip = NSString::from_str(TRAY_TOOLTIP);
        button.setToolTip(Some(&tip));
        button.setAccessibilityLabel(Some(&NSString::from_str("Gopurr")));
        unsafe {
            button.setTarget(Some(&target));
            button.setAction(Some(sel!(statusItemClicked:)));
        }
        button.sendActionOn(NSEventMask::LeftMouseUp | NSEventMask::RightMouseUp);

        Ok(Self {
            mtm,
            status_item,
            target,
            on_command,
            active_menu_target: RefCell::new(None),
        })
    }

    pub fn is_visible(&self) -> bool {
        self.status_item.isVisible()
    }

    pub fn show_menu(&self, items: &Value) {
        let Some(entries) = items.as_array() else {
            return;
        };
        if entries.is_empty() {
            return;
        }
        let Some(button) = self.status_item.button(self.mtm) else {
            return;
        };

        let menu_target = TrayMenuTarget::alloc(self.mtm).set_ivars(MenuTargetIvars {
            commands: RefCell::new(Vec::new()),
            on_command: Rc::clone(&self.on_command),
        });
        let menu_target: Retained<TrayMenuTarget> = unsafe { msg_send![super(menu_target), init] };

        let menu = self.build_menu(entries, &menu_target);
        // Keep target alive across the menu tracking loop and any deferred callback.
        *self.active_menu_target.borrow_mut() = Some(menu_target);

        self.status_item.setMenu(Some(&menu));
        unsafe { button.performClick(None) };
        self.status_item.setMenu(None);
    }

    fn build_menu(&self, entries: &[Value], target: &TrayMenuTarget) -> Retained<NSMenu> {
        let menu = NSMenu::new(self.mtm);
        menu.setAutoenablesItems(false);

        for entry in entries {
            let item_type = entry.get("type").and_then(|v| v.as_str()).unwrap_or("");
            if item_type == "separator"
                || entry
                    .get("separator")
                    .and_then(|v| v.as_bool())
                    .unwrap_or(false)
            {
                menu.addItem(&NSMenuItem::separatorItem(self.mtm));
                continue;
            }

            let label = entry.get("label").and_then(|v| v.as_str()).unwrap_or("");
            let disabled = entry
                .get("disabled")
                .and_then(|v| v.as_bool())
                .unwrap_or(false);
            let checked = entry
                .get("checked")
                .and_then(|v| v.as_bool())
                .unwrap_or(false);
            let tooltip = entry
                .get("toolTip")
                .or_else(|| entry.get("tooltip"))
                .and_then(|v| v.as_str())
                .unwrap_or("");
            let submenu_entries = entry
                .get("submenu")
                .or_else(|| entry.get("children"))
                .and_then(|v| v.as_array());
            let command = entry
                .get("command")
                .and_then(|v| v.as_str())
                .filter(|s| !s.is_empty());

            let has_submenu = submenu_entries.is_some_and(|arr| !arr.is_empty());
            let action = if !has_submenu && command.is_some() && !disabled {
                Some(sel!(trayMenuItemChosen:))
            } else {
                None
            };

            let ns_item = unsafe {
                NSMenuItem::initWithTitle_action_keyEquivalent(
                    NSMenuItem::alloc(self.mtm),
                    &NSString::from_str(label),
                    action,
                    &NSString::new(),
                )
            };

            if !tooltip.is_empty() {
                ns_item.setToolTip(Some(&NSString::from_str(tooltip)));
            }
            ns_item.setState(if checked {
                NSControlStateValueOn
            } else {
                NSControlStateValueOff
            });

            if let Some(children) = submenu_entries
                && !children.is_empty()
            {
                let sub = self.build_menu(children, target);
                ns_item.setSubmenu(Some(&sub));
                ns_item.setEnabled(!disabled);
            } else if let Some(cmd) = command
                && !disabled
            {
                let mut cmds = target.ivars().commands.borrow_mut();
                let idx = cmds.len() as isize;
                cmds.push(cmd.to_owned());
                drop(cmds);
                ns_item.setTag(idx);
                unsafe { ns_item.setTarget(Some(target)) };
                ns_item.setEnabled(true);
            } else {
                ns_item.setEnabled(false);
            }

            menu.addItem(&ns_item);
        }

        menu
    }
}

impl Drop for TrayController {
    fn drop(&mut self) {
        self.target.ivars().borrow_mut().take();
        NSStatusBar::systemStatusBar().removeStatusItem(&self.status_item);
    }
}
