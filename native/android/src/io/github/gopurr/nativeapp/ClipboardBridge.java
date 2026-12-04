package io.github.gopurr.nativeapp;

import android.app.Activity;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.ClipData;
import android.content.ClipDescription;
import android.content.ClipboardManager;
import android.content.ContentResolver;
import android.content.Context;
import android.content.Intent;
import android.graphics.drawable.Icon;
import android.net.Uri;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.os.PersistableBundle;
import android.util.Base64;
import android.widget.Toast;
import org.json.JSONObject;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;

/** Bridges Android ClipboardManager, system Share targets, and privacy notifications. */
final class ClipboardBridge {
    static final String CHANNEL = "gopurr-clipboard";
    static final int NOTIFICATION_ID = 42;
    private static final int MAX_TEXT_BYTES = 1 << 20;
    private static final int MAX_IMAGE_BYTES = 10 << 20;
    private static final long PRIVACY_TTL_MS = 60_000L;
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static final Object POLLER_LOCK = new Object();

    private static volatile boolean pollerWanted;
    private static volatile Thread pollerThread;
    private static Runnable pendingExpireTask;

    private ClipboardBridge() { }

    static JSONObject readSystemClipboard(Context context) throws Exception {
        ClipboardManager cm = context.getSystemService(ClipboardManager.class);
        if (cm == null) throw new IllegalStateException("Clipboard service unavailable.");
        ClipData clip = cm.getPrimaryClip();
        if (clip == null || clip.getItemCount() == 0) {
            throw new IllegalArgumentException("当前剪贴板为空");
        }
        ClipDescription desc = clip.getDescription();
        if (desc != null && Build.VERSION.SDK_INT >= 33) {
            PersistableBundle extras = desc.getExtras();
            if (extras != null && extras.getBoolean(ClipDescription.EXTRA_IS_SENSITIVE, false)) {
                throw new IllegalArgumentException("检测到敏感剪贴板内容，已跳过发送");
            }
        }
        ClipData.Item item = clip.getItemAt(0);
        Uri uri = item.getUri();
        if (uri != null && desc != null) {
            for (int i = 0; i < desc.getMimeTypeCount(); i++) {
                String mime = desc.getMimeType(i);
                if (mime != null && mime.startsWith("image/")) {
                    byte[] bytes = readUriBytes(context.getContentResolver(), uri, MAX_IMAGE_BYTES);
                    try {
                        String b64 = Base64.encodeToString(bytes, Base64.NO_WRAP);
                        return new JSONObject().put("kind", "image").put("dataBase64", b64);
                    } finally {
                        Arrays.fill(bytes, (byte) 0);
                    }
                }
            }
        }
        CharSequence cs = item.coerceToText(context);
        String text = cs == null ? "" : cs.toString();
        if (text.isEmpty()) throw new IllegalArgumentException("当前剪贴板没有可发送的文本或图片");
        if (text.getBytes(StandardCharsets.UTF_8).length > MAX_TEXT_BYTES) {
            throw new IllegalArgumentException("剪贴板文本超过 1 MiB 上限");
        }
        return new JSONObject().put("kind", "text").put("text", text);
    }

    static void applyToSystemClipboard(Context context, String kind, String text, byte[] pngBytes) {
        ClipboardManager cm = context.getSystemService(ClipboardManager.class);
        if (cm == null) return;
        if ("image".equals(kind) && pngBytes != null && pngBytes.length > 0) {
            Uri uri = ClipboardImageProvider.put(pngBytes, PRIVACY_TTL_MS);
            cm.setPrimaryClip(ClipData.newUri(context.getContentResolver(), "Gopurr", uri));
        } else if (text != null) {
            cm.setPrimaryClip(ClipData.newPlainText("Gopurr", text));
        }
    }

    static void showIncomingNotification(Context context, String token, String fromDevice, String kind, int sizeBytes) {
        NotificationManager nm = context.getSystemService(NotificationManager.class);
        if (nm == null) return;
        boolean chinese = context.getResources().getConfiguration().getLocales().get(0).getLanguage().equals("zh");
        if (nm.getNotificationChannel(CHANNEL) == null) {
            NotificationChannel ch = new NotificationChannel(CHANNEL,
                    chinese ? "共享剪贴板" : "Shared Clipboard",
                    NotificationManager.IMPORTANCE_DEFAULT);
            ch.setLockscreenVisibility(Notification.VISIBILITY_PRIVATE);
            ch.setDescription(chinese ? "来自已配对设备的端到端加密剪贴板（隐藏正文）"
                    : "E2EE clipboard pushes from paired devices (content hidden)");
            nm.createNotificationChannel(ch);
        }
        String sender = (fromDevice == null || fromDevice.isEmpty()) ? (chinese ? "已配对设备" : "Paired device") : fromDevice;
        String sizeText = TrafficText.bytes(Math.max(0, sizeBytes));
        String kindLabel = "image".equals(kind) ? (chinese ? "图片" : "Image") : (chinese ? "纯文本" : "Text");
        String title = chinese ? ("来自 " + sender + " 的剪贴板") : ("Clipboard from " + sender);
        String body = chinese ? (kindLabel + " · " + sizeText + "（60 秒后自动清除）")
                : (kindLabel + " · " + sizeText + " (clears in 60s)");

        PendingIntent copyPi = PendingIntent.getBroadcast(context, 101,
                new Intent(context, ClipboardActionReceiver.class)
                        .setAction(ClipboardActionReceiver.ACTION_COPY)
                        .putExtra(ClipboardActionReceiver.EXTRA_TOKEN, token),
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
        PendingIntent dismissPi = PendingIntent.getBroadcast(context, 102,
                new Intent(context, ClipboardActionReceiver.class)
                        .setAction(ClipboardActionReceiver.ACTION_DISMISS)
                        .putExtra(ClipboardActionReceiver.EXTRA_TOKEN, token),
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);

        Notification.Builder builder = new Notification.Builder(context, CHANNEL)
                .setSmallIcon(R.drawable.notification_icon)
                .setContentTitle(title)
                .setContentText(body)
                .setVisibility(Notification.VISIBILITY_PRIVATE)
                .setAutoCancel(false)
                .setOnlyAlertOnce(false)
                .setTimeoutAfter(PRIVACY_TTL_MS)
                .addAction(new Notification.Action.Builder((Icon) null,
                        chinese ? "复制到剪贴板" : "Copy", copyPi).build())
                .addAction(new Notification.Action.Builder((Icon) null,
                        chinese ? "忽略" : "Dismiss", dismissPi).build());
        nm.notify(NOTIFICATION_ID, builder.build());

        MAIN.post(() -> {
            if (pendingExpireTask != null) MAIN.removeCallbacks(pendingExpireTask);
            pendingExpireTask = () -> {
                nm.cancel(NOTIFICATION_ID);
                NativeEngine.WORKER.execute(() -> {
                    try {
                        String req = new JSONObject().put("method", "clipboard.dismiss")
                                .put("params", new JSONObject().put("token", token)).toString();
                        NativeEngine.get(context).dispatch(req);
                    } catch (Exception ignored) { }
                });
            };
            MAIN.postDelayed(pendingExpireTask, PRIVACY_TTL_MS);
        });
    }

    static void cancelNotification(Context context) {
        NotificationManager nm = context.getSystemService(NotificationManager.class);
        if (nm != null) nm.cancel(NOTIFICATION_ID);
        MAIN.post(() -> {
            if (pendingExpireTask != null) {
                MAIN.removeCallbacks(pendingExpireTask);
                pendingExpireTask = null;
            }
        });
    }

    static void syncPoller(Context context, boolean active) {
        synchronized (POLLER_LOCK) {
            if (!active) {
                pollerWanted = false;
                return;
            }
            if (pollerWanted && pollerThread != null && pollerThread.isAlive()) return;
            pollerWanted = true;
            Context appCtx = context.getApplicationContext();
            Thread t = new Thread(() -> runPoller(appCtx), "gopurr-clipboard-poll");
            t.setDaemon(true);
            pollerThread = t;
            t.start();
        }
    }

    private static void runPoller(Context context) {
        String lastToken = "";
        while (pollerWanted) {
            try {
                String req = new JSONObject()
                        .put("method", "clipboard.poll")
                        .put("params", new JSONObject().put("afterToken", lastToken).put("waitMs", 15000))
                        .toString();
                String raw = NativeEngine.get(context).dispatch(req);
                JSONObject resp = new JSONObject(raw);
                if (resp.has("error")) break;
                JSONObject res = resp.optJSONObject("result");
                if (res == null || !res.optBoolean("active", false)) {
                    synchronized (POLLER_LOCK) { pollerWanted = false; }
                    break;
                }
                JSONObject pending = res.optJSONObject("pending");
                if (pending != null) {
                    String token = pending.optString("token", "");
                    if (!token.isEmpty() && !token.equals(lastToken)) {
                        lastToken = token;
                        showIncomingNotification(context, token,
                                pending.optString("fromDevice", ""),
                                pending.optString("kind", "text"),
                                pending.optInt("size", 0));
                    }
                }
            } catch (Exception ignored) {
                try { Thread.sleep(1000); } catch (InterruptedException ie) { break; }
            }
        }
    }

    @SuppressWarnings("deprecation")
    static boolean handleShareIntent(Activity activity, Intent intent) {
        if (intent == null || !Intent.ACTION_SEND.equals(intent.getAction())) return false;
        String type = intent.getType();
        if (type == null) return false;
        final Context appCtx = activity.getApplicationContext();
        final boolean chinese = activity.getResources().getConfiguration().getLocales().get(0).getLanguage().equals("zh");

        if (type.startsWith("text/")) {
            CharSequence cs = intent.getCharSequenceExtra(Intent.EXTRA_TEXT);
            if (cs == null || cs.length() == 0) return false;
            final String text = cs.toString();
            if (text.getBytes(StandardCharsets.UTF_8).length > MAX_TEXT_BYTES) {
                Toast.makeText(appCtx, chinese ? "分享文本超过 1 MiB 上限" : "Shared text exceeds 1 MiB limit", Toast.LENGTH_SHORT).show();
                return true;
            }
            NativeEngine.WORKER.execute(() -> {
                try {
                    String req = new JSONObject().put("method", "clipboard.send")
                            .put("params", new JSONObject().put("kind", "text").put("text", text)).toString();
                    JSONObject resp = new JSONObject(NativeEngine.get(appCtx).dispatch(req));
                    showShareResult(appCtx, chinese, resp);
                } catch (Exception err) {
                    MAIN.post(() -> Toast.makeText(appCtx, SessionController.message(err), Toast.LENGTH_SHORT).show());
                }
            });
            return true;
        }
        if (type.startsWith("image/")) {
            Uri uri = intent.getParcelableExtra(Intent.EXTRA_STREAM);
            if (uri == null) return false;
            NativeEngine.WORKER.execute(() -> {
                byte[] bytes = null;
                try {
                    bytes = readUriBytes(appCtx.getContentResolver(), uri, MAX_IMAGE_BYTES);
                    String b64 = Base64.encodeToString(bytes, Base64.NO_WRAP);
                    String req = new JSONObject().put("method", "clipboard.send")
                            .put("params", new JSONObject().put("kind", "image").put("dataBase64", b64)).toString();
                    JSONObject resp = new JSONObject(NativeEngine.get(appCtx).dispatch(req));
                    showShareResult(appCtx, chinese, resp);
                } catch (Exception err) {
                    MAIN.post(() -> Toast.makeText(appCtx, SessionController.message(err), Toast.LENGTH_SHORT).show());
                } finally {
                    if (bytes != null) Arrays.fill(bytes, (byte) 0);
                }
            });
            return true;
        }
        return false;
    }

    private static void showShareResult(Context ctx, boolean chinese, JSONObject resp) {
        MAIN.post(() -> {
            if (resp.has("error")) {
                JSONObject err = resp.optJSONObject("error");
                String msg = err != null ? err.optString("message", "Send failed") : "Send failed";
                Toast.makeText(ctx, msg, Toast.LENGTH_SHORT).show();
            } else {
                Toast.makeText(ctx, chinese ? "已发送到已配对设备" : "Sent to paired devices", Toast.LENGTH_SHORT).show();
            }
        });
    }

    private static byte[] readUriBytes(ContentResolver cr, Uri uri, int maxBytes) throws Exception {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        try (InputStream in = cr.openInputStream(uri)) {
            if (in == null) throw new IllegalArgumentException("无法读取所选内容");
            byte[] buf = new byte[16 * 1024];
            int n;
            while ((n = in.read(buf)) != -1) {
                if (out.size() + n > maxBytes) {
                    throw new IllegalArgumentException("内容超过大小限制");
                }
                out.write(buf, 0, n);
            }
        }
        if (out.size() == 0) throw new IllegalArgumentException("内容为空");
        return out.toByteArray();
    }
}
