//go:build darwin && cgo && !ios

#import <Carbon/Carbon.h>
#include <dispatch/dispatch.h>
#include <stdatomic.h>
#include <stdint.h>
#include <stdlib.h>

// Carbon global hotkeys for the backend process. Registration calls are
// dispatched to the main queue (where the backend's AppKit run loop lives)
// and waited on, so callers on any goroutine get a definite result.

extern void gopurrHotkeyPressedC(uint32_t id);

static NSMutableDictionary *gopurrHotkeyRefs;
static EventHandlerRef gopurrHotkeyHandler;

static OSStatus hotkeyHandler(EventHandlerCallRef nextHandler, EventRef event, void *userData) {
    EventHotKeyID id;
    OSStatus err = GetEventParameter(event, kEventParamDirectObject, typeEventHotKeyID, NULL, sizeof(id), NULL, &id);
    if (err == noErr) gopurrHotkeyPressedC(id.id);
    return noErr;
}

static int installHandler(void) {
    if (gopurrHotkeyHandler) return 1;
    EventTypeSpec spec = {kEventClassKeyboard, kEventHotKeyPressed};
    OSStatus err = InstallEventHandler(GetEventDispatcherTarget(), hotkeyHandler, 1, &spec, NULL, &gopurrHotkeyHandler);
    if (err != noErr) return 0;
    gopurrHotkeyRefs = [NSMutableDictionary dictionary];
    return 1;
}

static int registerHotkey(uint32_t keycode, uint32_t modifiers, uint32_t id) {
    if (!installHandler()) return 0;
    EventHotKeyID hotkeyID = {'gprr', id};
    EventHotKeyRef ref = NULL;
    OSStatus err = RegisterEventHotKey((UInt32)keycode, (UInt32)modifiers, hotkeyID, GetEventDispatcherTarget(), 0, &ref);
    if (err != noErr || !ref) return 0;
    gopurrHotkeyRefs[@(id)] = [NSValue valueWithPointer:ref];
    return 1;
}

static int unregisterHotkey(uint32_t id) {
    NSValue *value = gopurrHotkeyRefs[@(id)];
    if (!value) return 1;
    OSStatus err = UnregisterEventHotKey((EventHotKeyRef)[value pointerValue]);
    [gopurrHotkeyRefs removeObjectForKey:@(id)];
    return err == noErr ? 1 : 0;
}

// Runs work on the main queue when it is being serviced; otherwise (early
// startup, or a process without a running loop) runs it on the caller thread
// after a short wait. The atomic claim guarantees exactly one execution even
// if the queued block runs after the caller gave up waiting. The context is
// intentionally leaked: the losing path may still dereference it.
typedef struct {
    _Atomic int claimed;
    int result;
    dispatch_semaphore_t done;
} syncCtx;

static int runOnceSync(int (^work)(void)) {
    syncCtx *ctx = calloc(1, sizeof(syncCtx));
    ctx->done = dispatch_semaphore_create(0);
    dispatch_async(dispatch_get_main_queue(), ^{
        int expected = 0;
        if (atomic_compare_exchange_strong(&ctx->claimed, &expected, 1)) {
            ctx->result = work();
            dispatch_semaphore_signal(ctx->done);
        }
    });
    if (dispatch_semaphore_wait(ctx->done, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(2 * NSEC_PER_SEC))) == 0) {
        return ctx->result;
    }
    int expected = 0;
    if (atomic_compare_exchange_strong(&ctx->claimed, &expected, 1)) {
        ctx->result = work();
        dispatch_semaphore_signal(ctx->done);
    }
    return ctx->result;
}

int gopurrHotkeyRegisterSync(uint32_t keycode, uint32_t modifiers, uint32_t id) {
    return runOnceSync(^int { return registerHotkey(keycode, modifiers, id); });
}

int gopurrHotkeyUnregisterSync(uint32_t id) {
    return runOnceSync(^int { return unregisterHotkey(id); });
}

// Invokes the same Go callback entry the Carbon handler uses. Exists so tests
// can verify the dispatch path without posting OS keyboard events.
void gopurrHotkeySimulate(uint32_t id) { gopurrHotkeyPressedC(id); }
