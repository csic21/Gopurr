package io.github.gopurr.nativeapp;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.os.Handler;
import android.os.Looper;
import android.util.Base64;
import android.widget.Toast;
import org.json.JSONObject;
import java.util.Arrays;

/** Handles one-tap Copy and Dismiss actions from private clipboard notifications. */
public final class ClipboardActionReceiver extends BroadcastReceiver {
    static final String ACTION_COPY = "io.github.gopurr.nativeapp.CLIPBOARD_COPY";
    static final String ACTION_DISMISS = "io.github.gopurr.nativeapp.CLIPBOARD_DISMISS";
    static final String EXTRA_TOKEN = "token";
    private static final Handler MAIN = new Handler(Looper.getMainLooper());

    @Override public void onReceive(Context context, Intent intent) {
        if (intent == null) return;
        String action = intent.getAction();
        String token = intent.getStringExtra(EXTRA_TOKEN);
        if (token == null || token.isEmpty()) return;

        final Context appCtx = context.getApplicationContext();
        final boolean chinese = appCtx.getResources().getConfiguration().getLocales().get(0).getLanguage().equals("zh");
        ClipboardBridge.cancelNotification(appCtx);

        final PendingResult pending = goAsync();
        NativeEngine.WORKER.execute(() -> {
            byte[] imageBytes = null;
            try {
                if (ACTION_COPY.equals(action)) {
                    String req = new JSONObject().put("method", "clipboard.consume")
                            .put("params", new JSONObject().put("token", token)).toString();
                    JSONObject resp = new JSONObject(NativeEngine.get(appCtx).dispatch(req));
                    if (resp.has("error")) {
                        String msg = resp.getJSONObject("error").optString("message", chinese ? "剪贴板已过期" : "Expired");
                        MAIN.post(() -> Toast.makeText(appCtx, msg, Toast.LENGTH_SHORT).show());
                        return;
                    }
                    JSONObject res = resp.getJSONObject("result");
                    String kind = res.optString("kind", "text");
                    String text = res.optString("text", "");
                    if ("image".equals(kind)) {
                        String b64 = res.optString("dataBase64", "");
                        imageBytes = Base64.decode(b64, Base64.DEFAULT);
                    }
                    final byte[] finalImg = imageBytes;
                    MAIN.post(() -> {
                        ClipboardBridge.applyToSystemClipboard(appCtx, kind, text, finalImg);
                        if (finalImg != null) Arrays.fill(finalImg, (byte) 0);
                        Toast.makeText(appCtx, chinese ? "已复制到剪贴板" : "Copied to clipboard", Toast.LENGTH_SHORT).show();
                    });
                    imageBytes = null; // cleared on main after apply
                } else if (ACTION_DISMISS.equals(action)) {
                    String req = new JSONObject().put("method", "clipboard.dismiss")
                            .put("params", new JSONObject().put("token", token)).toString();
                    NativeEngine.get(appCtx).dispatch(req);
                }
            } catch (Exception ignored) {
                if (imageBytes != null) Arrays.fill(imageBytes, (byte) 0);
            } finally {
                pending.finish();
            }
        });
    }
}
