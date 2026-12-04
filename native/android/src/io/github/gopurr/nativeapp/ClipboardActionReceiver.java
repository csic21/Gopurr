package io.github.gopurr.nativeapp;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import org.json.JSONObject;

/** Handles background Dismiss actions (and legacy Copy fallback) from clipboard notifications. */
public final class ClipboardActionReceiver extends BroadcastReceiver {
    static final String ACTION_COPY = "io.github.gopurr.nativeapp.CLIPBOARD_COPY";
    static final String ACTION_DISMISS = "io.github.gopurr.nativeapp.CLIPBOARD_DISMISS";
    static final String EXTRA_TOKEN = "token";

    @Override public void onReceive(Context context, Intent intent) {
        if (intent == null) return;
        String action = intent.getAction();
        String token = intent.getStringExtra(EXTRA_TOKEN);
        if (token == null || token.isEmpty()) return;

        final Context appCtx = context.getApplicationContext();
        ClipboardBridge.cancelNotification(appCtx);

        if (ACTION_COPY.equals(action)) {
            Intent bridge = new Intent(appCtx, ClipboardBridgeActivity.class)
                    .setAction(ClipboardBridgeActivity.ACTION_APPLY_INCOMING)
                    .putExtra(ClipboardBridgeActivity.EXTRA_TOKEN, token)
                    .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK
                            | Intent.FLAG_ACTIVITY_CLEAR_TOP
                            | Intent.FLAG_ACTIVITY_NO_ANIMATION);
            try { appCtx.startActivity(bridge); }
            catch (RuntimeException ignored) { }
            return;
        }

        if (ACTION_DISMISS.equals(action)) {
            final PendingResult pending = goAsync();
            NativeEngine.WORKER.execute(() -> {
                try {
                    String req = new JSONObject().put("method", "clipboard.dismiss")
                            .put("params", new JSONObject().put("token", token)).toString();
                    NativeEngine.get(appCtx).dispatch(req);
                } catch (Exception ignored) {
                } finally {
                    pending.finish();
                }
            });
        }
    }
}
