package io.github.gopurr.nativeapp;

import android.app.Activity;
import android.content.ComponentName;
import android.content.Intent;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.view.View;

/**
 * Ephemeral transparent activity used to hold brief foreground window focus for
 * sanctioned Android 10+ clipboard reads/writes, system Share, and Process Text
 * without bringing MainActivity to the foreground.
 */
public final class ClipboardBridgeActivity extends Activity {
    static final String ACTION_APPLY_INCOMING = "io.github.gopurr.nativeapp.CLIPBOARD_APPLY_INCOMING";
    static final String ACTION_SEND_CLIPBOARD = "io.github.gopurr.nativeapp.CLIPBOARD_SEND_CLIPBOARD";
    static final String EXTRA_TOKEN = "token";

    private static final long SAFETY_TIMEOUT_MS = 5_000L;
    private static final long FOCUS_FALLBACK_MS = 1_200L;

    private final Handler main = new Handler(Looper.getMainLooper());
    private Runnable timeoutTask;
    private Runnable fallbackTask;
    private boolean handled;
    private boolean finished;

    @Override protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        suppressTransition(true);
        timeoutTask = this::finishSilently;
        main.postDelayed(timeoutTask, SAFETY_TIMEOUT_MS);
        handleIntent(getIntent());
    }

    @Override protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        handled = false;
        cancelFallback();
        handleIntent(intent);
    }

    @Override protected void onResume() {
        super.onResume();
        if (!handled && isFocusAction(getIntent()) && fallbackTask == null) {
            fallbackTask = () -> executeFocusAction(getIntent());
            main.postDelayed(fallbackTask, FOCUS_FALLBACK_MS);
        }
    }

    @Override public void onWindowFocusChanged(boolean hasFocus) {
        super.onWindowFocusChanged(hasFocus);
        if (hasFocus && !handled && isFocusAction(getIntent())) {
            executeFocusAction(getIntent());
        }
    }

    @Override protected void onDestroy() {
        if (timeoutTask != null) {
            main.removeCallbacks(timeoutTask);
            timeoutTask = null;
        }
        cancelFallback();
        super.onDestroy();
    }

    private void handleIntent(Intent intent) {
        if (intent == null) {
            finishSilently();
            return;
        }
        String action = intent.getAction();
        if (Intent.ACTION_PROCESS_TEXT.equals(action)) {
            handled = true;
            CharSequence text = intent.getCharSequenceExtra(Intent.EXTRA_PROCESS_TEXT);
            ClipboardBridge.sendExplicitText(getApplicationContext(), text);
            finishSilently();
            return;
        }
        if (Intent.ACTION_SEND.equals(action)) {
            handled = true;
            if (!ClipboardBridge.handleShareIntent(this, intent, this::finishSilently)) {
                finishSilently();
            }
            return;
        }
        if (!isInternalCaller() || !isFocusAction(intent)) {
            finishSilently();
            return;
        }
        if (ACTION_APPLY_INCOMING.equals(action)) {
            String token = intent.getStringExtra(EXTRA_TOKEN);
            if (token == null || token.isEmpty()) {
                finishSilently();
                return;
            }
        }
        if (hasWindowFocus()) {
            executeFocusAction(intent);
        }
    }

    private boolean isInternalCaller() {
        ComponentName cn = getComponentName();
        return cn != null && ClipboardBridgeActivity.class.getName().equals(cn.getClassName());
    }

    private static boolean isFocusAction(Intent intent) {
        if (intent == null) return false;
        String action = intent.getAction();
        return ACTION_APPLY_INCOMING.equals(action) || ACTION_SEND_CLIPBOARD.equals(action);
    }

    private void executeFocusAction(Intent intent) {
        if (handled || finished || isFinishing() || isDestroyed()) return;
        if (!isInternalCaller() || intent == null) {
            finishSilently();
            return;
        }
        String action = intent.getAction();
        if (ACTION_APPLY_INCOMING.equals(action)) {
            handled = true;
            cancelFallback();
            String token = intent.getStringExtra(EXTRA_TOKEN);
            ClipboardBridge.consumeAndApplyFromFocusedActivity(this, token, this::finishSilently);
            return;
        }
        if (ACTION_SEND_CLIPBOARD.equals(action)) {
            handled = true;
            cancelFallback();
            View decor = getWindow() != null ? getWindow().getDecorView() : null;
            Runnable runRead = () -> ClipboardBridge.sendClipboardFromFocusedActivity(this, this::finishSilently);
            if (decor != null) decor.post(runRead);
            else main.post(runRead);
            return;
        }
        finishSilently();
    }

    private void cancelFallback() {
        if (fallbackTask != null) {
            main.removeCallbacks(fallbackTask);
            fallbackTask = null;
        }
    }

    private void finishSilently() {
        if (Looper.myLooper() != Looper.getMainLooper()) {
            main.post(this::finishSilently);
            return;
        }
        if (finished) return;
        finished = true;
        if (timeoutTask != null) {
            main.removeCallbacks(timeoutTask);
            timeoutTask = null;
        }
        cancelFallback();
        if (!isFinishing() && !isDestroyed()) {
            finish();
        }
        suppressTransition(false);
    }

    @SuppressWarnings("deprecation")
    private void suppressTransition(boolean open) {
        if (Build.VERSION.SDK_INT >= 34) {
            overrideActivityTransition(open ? OVERRIDE_TRANSITION_OPEN : OVERRIDE_TRANSITION_CLOSE, 0, 0);
        } else {
            overridePendingTransition(0, 0);
        }
    }
}
