//go:build darwin && cgo && !ios

#import <AppKit/AppKit.h>
#include <dispatch/dispatch.h>
#include <objc/message.h>

// Main-loop plumbing for the desktop backend: an accessory NSApplication
// whose run loop services Carbon hotkey registration on the main queue.
// It owns no windows and no status item (the frontend owns the tray), so
// it only needs to keep the loop alive until the backend stops.

int gopurrUIInit(void);
void gopurrUIRun(void);
void gopurrUIStop(void);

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
