//go:build darwin && cgo && !ios

#import <AppKit/AppKit.h>
#import <Foundation/Foundation.h>
#include <dispatch/dispatch.h>

// Main-loop plumbing for the desktop backend: a prohibited (BackgroundOnly)
// NSApplication whose run loop services Carbon hotkey registration on the main
// queue and responds cleanly to macOS logout/restart/shutdown via
// NSTerminateLater. Using Prohibited ensures the backend never registers as a
// Dock/UIElement app or steals Dock activation from the frontend process.
// It owns no windows and no status item (the frontend owns the tray).

extern int gopurrUIShouldTerminateC(void);

int gopurrUIInit(void);
void gopurrUIRun(void);
void gopurrUIStop(void);
void gopurrUICancelTerminate(void);

static BOOL gopurrPendingTerminate = NO;
static BOOL gopurrTerminating = NO;

@interface GopurrBackendAppDelegate : NSObject <NSApplicationDelegate>
@end

@implementation GopurrBackendAppDelegate
- (NSApplicationTerminateReply)applicationShouldTerminate:(NSApplication *)sender {
    (void)sender;
    if (gopurrTerminating) {
        return NSTerminateNow;
    }
    if (!gopurrPendingTerminate) {
        if (gopurrUIShouldTerminateC() == 0) {
            return NSTerminateNow;
        }
        gopurrPendingTerminate = YES;
    }
    return NSTerminateLater;
}
@end

static GopurrBackendAppDelegate *gopurrAppDelegate = nil;

int gopurrUIInit(void) {
    @try {
        [[NSProcessInfo processInfo] disableSuddenTermination];
        NSApplication *app = [NSApplication sharedApplication];
        if (!app) return 0;
        [app setActivationPolicy:NSApplicationActivationPolicyProhibited];
        gopurrPendingTerminate = NO;
        gopurrTerminating = NO;
        if (!gopurrAppDelegate) {
            gopurrAppDelegate = [GopurrBackendAppDelegate new];
        }
        [app setDelegate:gopurrAppDelegate];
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
        @try {
            NSApplication *app = [NSApplication sharedApplication];
            gopurrTerminating = YES;
            if (gopurrPendingTerminate) {
                gopurrPendingTerminate = NO;
                [app replyToApplicationShouldTerminate:YES];
                return;
            }
            [app stop:nil];
            NSEvent *wakeup = [NSEvent otherEventWithType:NSEventTypeApplicationDefined
                                                 location:NSZeroPoint
                                            modifierFlags:0
                                                timestamp:0
                                             windowNumber:0
                                                  context:nil
                                                  subtype:0
                                                    data1:0
                                                    data2:0];
            if (wakeup) {
                [app postEvent:wakeup atStart:NO];
            }
        } @catch (id exception) {
        }
    });
}

void gopurrUICancelTerminate(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        @try {
            if (gopurrPendingTerminate) {
                gopurrPendingTerminate = NO;
                [[NSApplication sharedApplication] replyToApplicationShouldTerminate:NO];
            }
        } @catch (id exception) {
        }
    });
}
