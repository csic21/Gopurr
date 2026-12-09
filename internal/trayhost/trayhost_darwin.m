//go:build darwin && cgo && !ios

#import <AppKit/AppKit.h>
#include <dispatch/dispatch.h>
#include <CoreFoundation/CoreFoundation.h>
#include <objc/message.h>
#include <string.h>

// Backend-owned status item for lightweight mode, when no frontend process
// exists to host the tray. The shim mirrors the frontend DesktopTray
// behavior: left click shows the window, right click (or Ctrl+click) opens
// the model-built menu, menu items carry their command in representedObject.

extern void gopurrTrayActionC(const char *action, uint32_t eventType, uint32_t modifiers);

@interface GopurrTrayTarget : NSObject
@property(nonatomic, strong) id item;
@end

static GopurrTrayTarget *gopurrTarget;
static id gopurrStatusItem;

static id traySend(id object, NSString *selector) {
    return ((id (*)(id, SEL))objc_msgSend)(object, NSSelectorFromString(selector));
}
static void traySet(id object, NSString *selector, id value) {
    ((void (*)(id, SEL, id))objc_msgSend)(object, NSSelectorFromString(selector), value);
}

@implementation GopurrTrayTarget
- (void)clicked:(id)sender {
    id app = traySend(NSClassFromString(@"NSApplication"), @"sharedApplication");
    id event = traySend(app, @"currentEvent");
    NSUInteger type = ((NSUInteger (*)(id, SEL))objc_msgSend)(event, NSSelectorFromString(@"type"));
    NSUInteger modifiers = ((NSUInteger (*)(id, SEL))objc_msgSend)(event, NSSelectorFromString(@"modifierFlags"));
    // Right-button down (3) or up (4), or Ctrl+click, opens the menu; the
    // event actually delivered depends on the AppKit tracking path, so accept
    // both. Left clicks show the window.
    const char *action = (type == 3 || type == 4 || (modifiers & (1UL << 18)) != 0) ? "menu" : "show";
    gopurrTrayActionC(action, (uint32_t)type, (uint32_t)modifiers);
}
- (void)activate:(id)sender {
    id command = traySend(sender, @"representedObject");
    if ([command isKindOfClass:[NSString class]]) {
        gopurrTrayActionC([command UTF8String], 0, 0);
    }
}
@end

static id buildTrayMenu(NSArray *entries) {
    id menu = [NSClassFromString(@"NSMenu") new];
    ((void (*)(id, SEL, BOOL))objc_msgSend)(menu, NSSelectorFromString(@"setAutoenablesItems:"), NO);
    for (id entryObj in entries) {
        if (![entryObj isKindOfClass:[NSDictionary class]]) continue;
        NSDictionary *entry = entryObj;
        id item;
        if ([entry[@"type"] isEqual:@"separator"]) {
            item = traySend(NSClassFromString(@"NSMenuItem"), @"separatorItem");
        } else {
            item = [[NSClassFromString(@"NSMenuItem") alloc] initWithTitle:entry[@"label"] ?: @"" action:@selector(activate:) keyEquivalent:@""];
            traySet(item, @"setTarget:", gopurrTarget);
            traySet(item, @"setRepresentedObject:", entry[@"command"]);
            traySet(item, @"setToolTip:", entry[@"toolTip"]);
            ((void (*)(id, SEL, BOOL))objc_msgSend)(item, NSSelectorFromString(@"setEnabled:"), ![entry[@"disabled"] boolValue]);
            ((void (*)(id, SEL, NSInteger))objc_msgSend)(item, NSSelectorFromString(@"setState:"), [entry[@"checked"] boolValue] ? 1 : 0);
            if ([entry[@"submenu"] isKindOfClass:[NSArray class]]) traySet(item, @"setSubmenu:", buildTrayMenu(entry[@"submenu"]));
        }
        traySet(menu, @"addItem:", item);
    }
    return menu;
}

static int installTray(const char *iconPath) {
    if (gopurrStatusItem) return 1;
    id bar = traySend(NSClassFromString(@"NSStatusBar"), @"systemStatusBar");
    id item = ((id (*)(id, SEL, CGFloat))objc_msgSend)(bar, NSSelectorFromString(@"statusItemWithLength:"), -1);
    if (!item) return 0;
    id image = [[NSClassFromString(@"NSImage") alloc] initWithContentsOfFile:[NSString stringWithUTF8String:iconPath]];
    if (!image) {
        ((void (*)(id, SEL, id))objc_msgSend)(bar, NSSelectorFromString(@"removeStatusItem:"), item);
        return 0;
    }
    ((void (*)(id, SEL, CGSize))objc_msgSend)(image, NSSelectorFromString(@"setSize:"), CGSizeMake(18, 18));
    ((void (*)(id, SEL, BOOL))objc_msgSend)(image, NSSelectorFromString(@"setTemplate:"), YES);
    gopurrTarget = [GopurrTrayTarget new];
    gopurrTarget.item = item;
    gopurrStatusItem = item;
    id button = traySend(item, @"button");
    traySet(button, @"setImage:", image);
    traySet(button, @"setToolTip:", @"Gopurr");
    traySet(button, @"setTarget:", gopurrTarget);
    ((void (*)(id, SEL, SEL))objc_msgSend)(button, NSSelectorFromString(@"setAction:"), @selector(clicked:));
    ((NSUInteger (*)(id, SEL, NSUInteger))objc_msgSend)(button, NSSelectorFromString(@"sendActionOn:"), (1UL << 2) | (1UL << 4));
    ((void (*)(id, SEL, id))objc_msgSend)(item, NSSelectorFromString(@"setAutosaveName:"), @"Gopurr.Backend");
    return 1;
}

static void showTrayMenu(const char *json) {
    if (!gopurrStatusItem) return;
    NSData *data = [NSData dataWithBytes:json length:strlen(json)];
    id entries = [NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
    if (![entries isKindOfClass:[NSArray class]]) return;
    id menu = buildTrayMenu(entries);
    traySet(gopurrStatusItem, @"setMenu:", menu);
    traySet(traySend(gopurrStatusItem, @"button"), @"performClick:", nil);
    traySet(gopurrStatusItem, @"setMenu:", nil);
}

static void removeTray(void) {
    if (!gopurrStatusItem) return;
    id bar = traySend(NSClassFromString(@"NSStatusBar"), @"systemStatusBar");
    ((void (*)(id, SEL, id))objc_msgSend)(bar, NSSelectorFromString(@"removeStatusItem:"), gopurrStatusItem);
    gopurrStatusItem = nil;
    gopurrTarget = nil;
}

// Runs installTray on the main queue and waits for the result.
int gopurrTrayInstallSync(const char *iconPath) {
    __block int result = 0;
    dispatch_semaphore_t done = dispatch_semaphore_create(0);
    dispatch_async(dispatch_get_main_queue(), ^{
        result = installTray(iconPath);
        dispatch_semaphore_signal(done);
    });
    dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(10 * NSEC_PER_SEC)));
    return result;
}

void gopurrTrayShowMenuAsync(const char *json) {
    char *copy = strdup(json);
    if (!copy) return;
    dispatch_async(dispatch_get_main_queue(), ^{
        showTrayMenu(copy);
        free(copy);
    });
}

void gopurrTrayRemoveSync(void) {
    dispatch_semaphore_t done = dispatch_semaphore_create(0);
    dispatch_async(dispatch_get_main_queue(), ^{
        removeTray();
        dispatch_semaphore_signal(done);
    });
    dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(10 * NSEC_PER_SEC)));
}

// Creates the shared application as an accessory process (no Dock icon, no
// occlusion of other apps). Must be called on the main OS thread.
int gopurrUIInit(void) {
    @try {
        id app = [NSApplication sharedApplication];
        if (!app) return 0;
        ((void (*)(id, SEL, NSInteger))objc_msgSend)(app, NSSelectorFromString(@"setActivationPolicy:"), 1);
        return 1;
    } @catch (id exception) {
        return 0;
    }
}

// Runs the full NSApplication lifecycle. A bare CFRunLoopRun is not enough:
// without [NSApp run] the application never finishes launching or registers
// with WindowServer, so status items are created but never displayed (the
// tray icon vanishes when the frontend exits in lightweight mode).
void gopurrUIRun(void) {
    @try {
        [[NSApplication sharedApplication] run];
    } @catch (id exception) {
    }
}

void gopurrUIStop(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [[NSApplication sharedApplication] terminate:nil];
    });
}
