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
import android.os.SystemClock;
import android.util.Base64;
import android.widget.Toast;
import org.json.JSONObject;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.lang.ref.WeakReference;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.Arrays;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;

/** Bridges Android ClipboardManager, system Share/ProcessText targets, Quick Tile, and privacy notifications. */
final class ClipboardBridge {
    static final String CHANNEL = "gopurr-clipboard";
    static final String CHANNEL_SILENT = "gopurr-clipboard-synced";
    static final int NOTIFICATION_ID = 42;
    private static final int MAX_TEXT_BYTES = 1 << 20;
    private static final int MAX_IMAGE_BYTES = 10 << 20;
    private static final long PRIVACY_TTL_MS = 60_000L;
    private static final long CLIP_DEBOUNCE_MS = 150L;
    private static final long SELF_WRITE_SUPPRESS_MS = 800L;
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static final Object POLLER_LOCK = new Object();
    private static final Object FOCUS_LOCK = new Object();

    private static volatile boolean pollerWanted;
    private static volatile boolean clipboardActive;
    private static volatile Thread pollerThread;
    private static volatile long lastSeenTimestamp;
    private static volatile String lastKnownHash = "";
    private static volatile long suppressListenerUntilMs;
    private static WeakReference<Activity> foregroundActivity;
    private static ClipboardManager.OnPrimaryClipChangedListener clipListener;
    private static Runnable pendingClipSyncTask;
    private static Runnable pendingExpireTask;

    private ClipboardBridge() { }

    static boolean isActive() {
        return clipboardActive;
    }

    static void setForegroundActivity(Activity activity, boolean focused) {
        synchronized (FOCUS_LOCK) {
            if (focused && activity != null && !activity.isFinishing() && !activity.isDestroyed()) {
                foregroundActivity = new WeakReference<>(activity);
            } else if (!focused && foregroundActivity != null) {
                Activity cur = foregroundActivity.get();
                if (cur == null || activity == null || cur == activity) {
                    foregroundActivity = null;
                }
            }
        }
    }

    private static Activity currentFocusedActivity() {
        synchronized (FOCUS_LOCK) {
            if (foregroundActivity == null) return null;
            Activity a = foregroundActivity.get();
            if (a == null || a.isFinishing() || a.isDestroyed() || !a.hasWindowFocus()) {
                return null;
            }
            return a;
        }
    }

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

    static boolean applyToSystemClipboard(Context context, String kind, String text, byte[] pngBytes) {
        ClipboardManager cm = context.getSystemService(ClipboardManager.class);
        if (cm == null) return false;
        String prevHash = lastKnownHash;
        long prevSuppress = suppressListenerUntilMs;
        try {
            ClipData clip;
            String nextHash;
            if ("image".equals(kind) && pngBytes != null && pngBytes.length > 0) {
                nextHash = sha256Hex(pngBytes);
                Uri uri = ClipboardImageProvider.put(pngBytes, PRIVACY_TTL_MS);
                clip = ClipData.newUri(context.getContentResolver(), "Gopurr", uri);
            } else if (text != null) {
                nextHash = sha256Hex(text.getBytes(StandardCharsets.UTF_8));
                clip = ClipData.newPlainText("Gopurr", text);
            } else {
                return false;
            }
            lastKnownHash = nextHash;
            suppressListenerUntilMs = SystemClock.elapsedRealtime() + SELF_WRITE_SUPPRESS_MS;
            cm.setPrimaryClip(clip);
            ClipDescription desc = cm.getPrimaryClipDescription();
            if (desc != null && Build.VERSION.SDK_INT >= 26) {
                lastSeenTimestamp = desc.getTimestamp();
            }
            return true;
        } catch (RuntimeException err) {
            lastKnownHash = prevHash;
            suppressListenerUntilMs = prevSuppress;
            return false;
        }
    }

    static void consumeAndApplyFromFocusedActivity(Activity activity, String token, Runnable onDone) {
        final Context appCtx = activity.getApplicationContext();
        final boolean chinese = isChinese(appCtx);
        cancelNotification(appCtx);
        if (token == null || token.isEmpty()) {
            if (onDone != null) MAIN.post(onDone);
            return;
        }
        NativeEngine.WORKER.execute(() -> {
            byte[] imageBytes = null;
            try {
                String req = new JSONObject().put("method", "clipboard.consume")
                        .put("params", new JSONObject().put("token", token)).toString();
                JSONObject resp = new JSONObject(NativeEngine.get(appCtx).dispatch(req));
                if (resp.has("error")) {
                    String msg = resp.getJSONObject("error").optString("message", chinese ? "剪贴板已过期" : "Expired");
                    MAIN.post(() -> {
                        Toast.makeText(appCtx, msg, Toast.LENGTH_SHORT).show();
                        if (onDone != null) onDone.run();
                    });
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
                imageBytes = null;
                MAIN.post(() -> {
                    boolean applied = applyToSystemClipboard(activity, kind, text, finalImg);
                    if (finalImg != null) Arrays.fill(finalImg, (byte) 0);
                    Toast.makeText(appCtx,
                            applied
                                    ? (chinese ? "已复制到剪贴板" : "Copied to clipboard")
                                    : (chinese ? "复制失败，请重试" : "Copy failed, please try again"),
                            Toast.LENGTH_SHORT).show();
                    if (onDone != null) onDone.run();
                });
            } catch (Exception err) {
                if (imageBytes != null) Arrays.fill(imageBytes, (byte) 0);
                MAIN.post(() -> {
                    Toast.makeText(appCtx, SessionController.message(err), Toast.LENGTH_SHORT).show();
                    if (onDone != null) onDone.run();
                });
            }
        });
    }

    static void sendClipboardFromFocusedActivity(Activity activity, Runnable onReadyToFinish) {
        final Context appCtx = activity.getApplicationContext();
        final boolean chinese = isChinese(appCtx);
        ClipboardManager cm = activity.getSystemService(ClipboardManager.class);
        if (cm == null) {
            Toast.makeText(appCtx, chinese ? "剪贴板服务不可用" : "Clipboard service unavailable", Toast.LENGTH_SHORT).show();
            if (onReadyToFinish != null) onReadyToFinish.run();
            return;
        }
        ClipData clip = cm.getPrimaryClip();
        if (clip == null || clip.getItemCount() == 0) {
            Toast.makeText(appCtx, chinese ? "当前剪贴板为空" : "Clipboard is empty", Toast.LENGTH_SHORT).show();
            if (onReadyToFinish != null) onReadyToFinish.run();
            return;
        }
        ClipDescription desc = clip.getDescription();
        if (desc != null && Build.VERSION.SDK_INT >= 33) {
            PersistableBundle extras = desc.getExtras();
            if (extras != null && extras.getBoolean(ClipDescription.EXTRA_IS_SENSITIVE, false)) {
                Toast.makeText(appCtx, chinese ? "检测到敏感剪贴板内容，已跳过发送" : "Skipped sensitive clipboard content", Toast.LENGTH_SHORT).show();
                if (onReadyToFinish != null) onReadyToFinish.run();
                return;
            }
        }
        final long clipTs = (desc != null && Build.VERSION.SDK_INT >= 26) ? desc.getTimestamp() : 0L;
        ClipData.Item item = clip.getItemAt(0);
        Uri uri = item.getUri();
        if (uri != null && hasImageMime(desc)) {
            NativeEngine.WORKER.execute(() -> {
                byte[] bytes = null;
                boolean finished = false;
                try {
                    bytes = readUriBytes(appCtx.getContentResolver(), uri, MAX_IMAGE_BYTES);
                    String hash = sha256Hex(bytes);
                    String b64 = Base64.encodeToString(bytes, Base64.NO_WRAP);
                    Arrays.fill(bytes, (byte) 0);
                    bytes = null;
                    if (onReadyToFinish != null) {
                        MAIN.post(onReadyToFinish);
                        finished = true;
                    }
                    String req = new JSONObject().put("method", "clipboard.send")
                            .put("params", new JSONObject().put("kind", "image").put("dataBase64", b64)).toString();
                    JSONObject resp = new JSONObject(NativeEngine.get(appCtx).dispatch(req));
                    if (!resp.has("error")) {
                        if (!hash.isEmpty()) lastKnownHash = hash;
                        if (clipTs > 0) lastSeenTimestamp = clipTs;
                    }
                    showShareResult(appCtx, chinese, resp);
                } catch (Exception err) {
                    if (!finished && onReadyToFinish != null) MAIN.post(onReadyToFinish);
                    MAIN.post(() -> Toast.makeText(appCtx, SessionController.message(err), Toast.LENGTH_SHORT).show());
                } finally {
                    if (bytes != null) Arrays.fill(bytes, (byte) 0);
                }
            });
            return;
        }

        CharSequence cs = item.coerceToText(appCtx);
        String text = cs == null ? "" : cs.toString();
        if (text.isEmpty()) {
            Toast.makeText(appCtx, chinese ? "当前剪贴板没有可发送的文本或图片" : "No text or image in clipboard", Toast.LENGTH_SHORT).show();
            if (onReadyToFinish != null) onReadyToFinish.run();
            return;
        }
        final byte[] utf8 = text.getBytes(StandardCharsets.UTF_8);
        if (utf8.length > MAX_TEXT_BYTES) {
            Toast.makeText(appCtx, chinese ? "剪贴板文本超过 1 MiB 上限" : "Clipboard text exceeds 1 MiB limit", Toast.LENGTH_SHORT).show();
            if (onReadyToFinish != null) onReadyToFinish.run();
            return;
        }
        if (onReadyToFinish != null) onReadyToFinish.run();
        NativeEngine.WORKER.execute(() -> {
            try {
                String hash = sha256Hex(utf8);
                String req = new JSONObject().put("method", "clipboard.send")
                        .put("params", new JSONObject().put("kind", "text").put("text", text)).toString();
                JSONObject resp = new JSONObject(NativeEngine.get(appCtx).dispatch(req));
                if (!resp.has("error")) {
                    if (!hash.isEmpty()) lastKnownHash = hash;
                    if (clipTs > 0) lastSeenTimestamp = clipTs;
                }
                showShareResult(appCtx, chinese, resp);
            } catch (Exception err) {
                MAIN.post(() -> Toast.makeText(appCtx, SessionController.message(err), Toast.LENGTH_SHORT).show());
            }
        });
    }

    static void sendExplicitText(Context context, CharSequence cs) {
        final Context appCtx = context.getApplicationContext();
        final boolean chinese = isChinese(appCtx);
        if (cs == null || cs.length() == 0) {
            Toast.makeText(appCtx, chinese ? "选中文本为空" : "Selected text is empty", Toast.LENGTH_SHORT).show();
            return;
        }
        final String text = cs.toString();
        if (text.getBytes(StandardCharsets.UTF_8).length > MAX_TEXT_BYTES) {
            Toast.makeText(appCtx, chinese ? "所选文本超过 1 MiB 上限" : "Selected text exceeds 1 MiB limit", Toast.LENGTH_SHORT).show();
            return;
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
    }

    /** Auto-broadcasts local clipboard changes when Gopurr regains window focus. */
    static void syncForegroundIfChanged(Activity activity) {
        if (activity == null || activity.isFinishing() || !activity.hasWindowFocus()) return;
        syncClipboardIfChanged(activity);
    }

    private static void syncClipboardIfChanged(Context context) {
        if (!pollerWanted || context == null || SystemClock.elapsedRealtime() < suppressListenerUntilMs) return;
        final Context appCtx = context.getApplicationContext();
        ClipboardManager cm = appCtx.getSystemService(ClipboardManager.class);
        if (cm == null) return;
        ClipDescription desc;
        ClipData clip;
        long ts = 0L;
        try {
            desc = cm.getPrimaryClipDescription();
            if (desc == null) return;
            ts = Build.VERSION.SDK_INT >= 26 ? desc.getTimestamp() : 0L;
            if (ts > 0 && ts == lastSeenTimestamp) return;
            if (Build.VERSION.SDK_INT >= 33) {
                PersistableBundle extras = desc.getExtras();
                if (extras != null && extras.getBoolean(ClipDescription.EXTRA_IS_SENSITIVE, false)) {
                    if (ts > 0) lastSeenTimestamp = ts;
                    return;
                }
            }
            clip = cm.getPrimaryClip();
        } catch (RuntimeException err) {
            return;
        }
        if (clip == null || clip.getItemCount() == 0) return;
        if (ts > 0) lastSeenTimestamp = ts;

        ClipData.Item item = clip.getItemAt(0);
        Uri uri = item.getUri();
        boolean isImage = uri != null && hasImageMime(desc);

        if (isImage) {
            NativeEngine.WORKER.execute(() -> {
                byte[] bytes = null;
                String prevHash = lastKnownHash;
                String hash = "";
                try {
                    bytes = readUriBytes(appCtx.getContentResolver(), uri, MAX_IMAGE_BYTES);
                    hash = sha256Hex(bytes);
                    if (hash.isEmpty() || hash.equals(prevHash)) return;
                    lastKnownHash = hash;
                    String b64 = Base64.encodeToString(bytes, Base64.NO_WRAP);
                    String req = new JSONObject().put("method", "clipboard.send")
                            .put("params", new JSONObject().put("kind", "image").put("dataBase64", b64)).toString();
                    JSONObject resp = new JSONObject(NativeEngine.get(appCtx).dispatch(req));
                    if (resp.has("error") && hash.equals(lastKnownHash)) {
                        lastKnownHash = prevHash;
                    }
                } catch (Exception ignored) {
                    if (!hash.isEmpty() && hash.equals(lastKnownHash)) lastKnownHash = prevHash;
                } finally {
                    if (bytes != null) Arrays.fill(bytes, (byte) 0);
                }
            });
            return;
        }

        CharSequence cs = item.coerceToText(appCtx);
        String text = cs == null ? "" : cs.toString();
        if (text.isEmpty()) return;
        final byte[] utf8 = text.getBytes(StandardCharsets.UTF_8);
        if (utf8.length > MAX_TEXT_BYTES) return;
        NativeEngine.WORKER.execute(() -> {
            String prevHash = lastKnownHash;
            String hash = "";
            try {
                hash = sha256Hex(utf8);
                if (hash.isEmpty() || hash.equals(prevHash)) return;
                lastKnownHash = hash;
                String req = new JSONObject().put("method", "clipboard.send")
                        .put("params", new JSONObject().put("kind", "text").put("text", text)).toString();
                JSONObject resp = new JSONObject(NativeEngine.get(appCtx).dispatch(req));
                if (resp.has("error") && hash.equals(lastKnownHash)) {
                    lastKnownHash = prevHash;
                }
            } catch (Exception ignored) {
                if (!hash.isEmpty() && hash.equals(lastKnownHash)) lastKnownHash = prevHash;
            }
        });
    }

    private static boolean hasImageMime(ClipDescription desc) {
        if (desc == null) return false;
        for (int i = 0; i < desc.getMimeTypeCount(); i++) {
            String mime = desc.getMimeType(i);
            if (mime != null && mime.startsWith("image/")) {
                return true;
            }
        }
        return false;
    }

    private static boolean isChinese(Context context) {
        return context.getResources().getConfiguration().getLocales().get(0).getLanguage().equals("zh");
    }

    private static String sha256Hex(byte[] data) {
        try {
            byte[] digest = MessageDigest.getInstance("SHA-256").digest(data);
            char[] hex = new char[digest.length * 2];
            final char[] digits = "0123456789abcdef".toCharArray();
            for (int i = 0; i < digest.length; i++) {
                int v = digest[i] & 0xFF;
                hex[i * 2] = digits[v >>> 4];
                hex[i * 2 + 1] = digits[v & 0x0F];
            }
            return new String(hex);
        } catch (Exception e) {
            return "";
        }
    }

    static void showIncomingNotification(Context context, String token, String fromDevice, String kind, int sizeBytes, boolean bgApplied) {
        NotificationManager nm = context.getSystemService(NotificationManager.class);
        if (nm == null) return;
        boolean chinese = isChinese(context);
        if (nm.getNotificationChannel(CHANNEL) == null) {
            NotificationChannel ch = new NotificationChannel(CHANNEL,
                    chinese ? "共享剪贴板" : "Shared Clipboard",
                    NotificationManager.IMPORTANCE_DEFAULT);
            ch.setLockscreenVisibility(Notification.VISIBILITY_PRIVATE);
            ch.setDescription(chinese ? "来自同组网设备的端到端加密剪贴板（隐藏正文）"
                    : "E2EE clipboard pushes from mesh devices (content hidden)");
            nm.createNotificationChannel(ch);
        }
        if (nm.getNotificationChannel(CHANNEL_SILENT) == null) {
            NotificationChannel silent = new NotificationChannel(CHANNEL_SILENT,
                    chinese ? "共享剪贴板（后台同步）" : "Shared Clipboard (Synced)",
                    NotificationManager.IMPORTANCE_LOW);
            silent.setLockscreenVisibility(Notification.VISIBILITY_PRIVATE);
            silent.setDescription(chinese ? "已在后台同步剪贴板时的静默通知（隐藏正文）"
                    : "Silent notification when clipboard is synced in background (content hidden)");
            nm.createNotificationChannel(silent);
        }
        String sender = (fromDevice == null || fromDevice.isEmpty()) ? (chinese ? "同组网设备" : "Mesh device") : fromDevice;
        String sizeText = TrafficText.bytes(Math.max(0, sizeBytes));
        String kindLabel = "image".equals(kind) ? (chinese ? "图片" : "Image") : (chinese ? "纯文本" : "Text");
        String title = bgApplied
                ? (chinese ? ("已同步来自 " + sender + " 的剪贴板") : ("Synced clipboard from " + sender))
                : (chinese ? ("来自 " + sender + " 的剪贴板") : ("Clipboard from " + sender));
        String body = bgApplied
                ? (chinese ? (kindLabel + " · " + sizeText + "（可直接粘贴；若系统拦截点此复制）")
                        : (kindLabel + " · " + sizeText + " (ready to paste; tap if blocked)"))
                : (chinese ? (kindLabel + " · " + sizeText + "（点击复制到剪贴板，60 秒后自动清除）")
                        : (kindLabel + " · " + sizeText + " (tap to copy, clears in 60s)"));

        Intent copyIntent = new Intent(context, ClipboardBridgeActivity.class)
                .setAction(ClipboardBridgeActivity.ACTION_APPLY_INCOMING)
                .putExtra(ClipboardBridgeActivity.EXTRA_TOKEN, token)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK
                        | Intent.FLAG_ACTIVITY_CLEAR_TOP
                        | Intent.FLAG_ACTIVITY_NO_ANIMATION);
        PendingIntent copyPi = PendingIntent.getActivity(context, 101, copyIntent,
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
        PendingIntent dismissPi = PendingIntent.getBroadcast(context, 102,
                new Intent(context, ClipboardActionReceiver.class)
                        .setAction(ClipboardActionReceiver.ACTION_DISMISS)
                        .putExtra(ClipboardActionReceiver.EXTRA_TOKEN, token),
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);

        Notification.Builder builder = new Notification.Builder(context, bgApplied ? CHANNEL_SILENT : CHANNEL)
                .setSmallIcon(R.drawable.notification_icon)
                .setContentTitle(title)
                .setContentText(body)
                .setContentIntent(copyPi)
                .setVisibility(Notification.VISIBILITY_PRIVATE)
                .setAutoCancel(false)
                .setOnlyAlertOnce(bgApplied)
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

    private static void setClipListenerEnabled(Context context, boolean enable) {
        if (context == null) return;
        final Context appCtx = context.getApplicationContext();
        MAIN.post(() -> {
            ClipboardManager cm = appCtx.getSystemService(ClipboardManager.class);
            if (cm == null) return;
            if (enable && pollerWanted) {
                if (clipListener == null) {
                    clipListener = () -> {
                        if (!pollerWanted || SystemClock.elapsedRealtime() < suppressListenerUntilMs) return;
                        if (pendingClipSyncTask != null) MAIN.removeCallbacks(pendingClipSyncTask);
                        pendingClipSyncTask = () -> {
                            pendingClipSyncTask = null;
                            syncClipboardIfChanged(appCtx);
                        };
                        MAIN.postDelayed(pendingClipSyncTask, CLIP_DEBOUNCE_MS);
                    };
                    try {
                        cm.addPrimaryClipChangedListener(clipListener);
                    } catch (RuntimeException err) {
                        clipListener = null;
                    }
                }
            } else {
                if (pendingClipSyncTask != null) {
                    MAIN.removeCallbacks(pendingClipSyncTask);
                    pendingClipSyncTask = null;
                }
                if (clipListener != null) {
                    try { cm.removePrimaryClipChangedListener(clipListener); }
                    catch (RuntimeException ignored) { }
                    clipListener = null;
                }
            }
        });
    }

    static void syncPoller(Context context, boolean active) {
        boolean notifyActive = false;
        boolean notifyInactive = false;
        synchronized (POLLER_LOCK) {
            if (!active) {
                pollerWanted = false;
                if (clipboardActive) {
                    clipboardActive = false;
                    notifyInactive = true;
                }
            } else {
                if (!clipboardActive) {
                    clipboardActive = true;
                    notifyActive = true;
                }
                if (!pollerWanted || pollerThread == null || !pollerThread.isAlive()) {
                    pollerWanted = true;
                    Context appCtx = context.getApplicationContext();
                    Thread t = new Thread(() -> runPoller(appCtx), "gopurr-clipboard-poll");
                    t.setDaemon(true);
                    pollerThread = t;
                    t.start();
                }
            }
        }
        if (context != null) {
            setClipListenerEnabled(context, active);
            if (notifyActive || notifyInactive) {
                Context appCtx = context.getApplicationContext();
                appCtx.sendBroadcast(new Intent(GopurrVpnService.NOTIFICATION_CHANGED).setPackage(appCtx.getPackageName()));
                ClipboardTileService.requestRefresh(appCtx);
            }
        }
    }

    private static boolean tryApplyInForeground(Context appCtx, Activity fg, String token, String fromDevice) {
        if (fg == null || fg.isFinishing() || fg.isDestroyed() || !fg.hasWindowFocus()) return false;
        final boolean chinese = isChinese(appCtx);
        final String sender = (fromDevice == null || fromDevice.isEmpty())
                ? (chinese ? "同组网设备" : "Mesh device")
                : fromDevice;
        byte[] imageBytes = null;
        try {
            String req = new JSONObject().put("method", "clipboard.consume")
                    .put("params", new JSONObject().put("token", token)).toString();
            JSONObject resp = new JSONObject(NativeEngine.get(appCtx).dispatch(req));
            if (resp.has("error")) return false;
            JSONObject res = resp.getJSONObject("result");
            String kind = res.optString("kind", "text");
            String text = res.optString("text", "");
            if ("image".equals(kind)) {
                String b64 = res.optString("dataBase64", "");
                imageBytes = Base64.decode(b64, Base64.DEFAULT);
            }
            final byte[] finalImg = imageBytes;
            imageBytes = null;
            MAIN.post(() -> {
                boolean applied = !fg.isFinishing() && !fg.isDestroyed()
                        && applyToSystemClipboard(fg, kind, text, finalImg);
                if (finalImg != null) Arrays.fill(finalImg, (byte) 0);
                if (applied) {
                    Toast.makeText(appCtx,
                            chinese ? ("已同步来自 " + sender + " 的剪贴板") : ("Synced clipboard from " + sender),
                            Toast.LENGTH_SHORT).show();
                } else {
                    Toast.makeText(appCtx,
                            chinese ? "复制失败，请重试" : "Copy failed, please try again",
                            Toast.LENGTH_SHORT).show();
                }
            });
            return true;
        } catch (Exception ignored) {
            if (imageBytes != null) Arrays.fill(imageBytes, (byte) 0);
            return false;
        }
    }

    private static boolean tryApplyInBackground(Context appCtx, String token) {
        byte[] imageBytes = null;
        try {
            String req = new JSONObject().put("method", "clipboard.peek")
                    .put("params", new JSONObject().put("token", token)).toString();
            JSONObject resp = new JSONObject(NativeEngine.get(appCtx).dispatch(req));
            if (resp.has("error")) return false;
            JSONObject res = resp.optJSONObject("result");
            if (res == null) return false;
            String kind = res.optString("kind", "text");
            String text = res.optString("text", "");
            if ("image".equals(kind)) {
                String b64 = res.optString("dataBase64", "");
                imageBytes = Base64.decode(b64, Base64.DEFAULT);
            }
            final byte[] finalImg = imageBytes;
            imageBytes = null;
            CountDownLatch latch = new CountDownLatch(1);
            AtomicBoolean applied = new AtomicBoolean(false);
            MAIN.post(() -> {
                try {
                    applied.set(applyToSystemClipboard(appCtx, kind, text, finalImg));
                } finally {
                    if (finalImg != null) Arrays.fill(finalImg, (byte) 0);
                    latch.countDown();
                }
            });
            if (!latch.await(1500, TimeUnit.MILLISECONDS)) {
                return false;
            }
            return applied.get();
        } catch (InterruptedException ie) {
            if (imageBytes != null) Arrays.fill(imageBytes, (byte) 0);
            Thread.currentThread().interrupt();
            return false;
        } catch (Exception ignored) {
            if (imageBytes != null) Arrays.fill(imageBytes, (byte) 0);
            return false;
        }
    }

    private static void runPoller(Context context) {
        String lastToken = "";
        try {
            while (pollerWanted) {
                try {
                    String req = new JSONObject()
                            .put("method", "clipboard.poll")
                            .put("params", new JSONObject().put("afterToken", lastToken).put("waitMs", 15000))
                            .toString();
                    String raw = NativeEngine.get(context).dispatch(req);
                    JSONObject resp = new JSONObject(raw);
                    if (resp.has("error")) {
                        JSONObject err = resp.optJSONObject("error");
                        String code = err != null ? err.optString("code", "") : "";
                        if ("closed".equals(code)) break;
                        Thread.sleep(1000);
                        continue;
                    }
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
                            String fromDevice = pending.optString("fromDevice", "");
                            String kind = pending.optString("kind", "text");
                            int size = pending.optInt("size", 0);
                            Activity fg = currentFocusedActivity();
                            if (fg != null && tryApplyInForeground(context, fg, token, fromDevice)) {
                                continue;
                            }
                            boolean bgApplied = tryApplyInBackground(context, token);
                            showIncomingNotification(context, token, fromDevice, kind, size, bgApplied);
                        }
                    }
                } catch (InterruptedException ie) {
                    break;
                } catch (Exception ignored) {
                    try { Thread.sleep(1000); } catch (InterruptedException ie) { break; }
                }
            }
        } finally {
            boolean becameInactive = false;
            boolean unregisterListener = false;
            synchronized (POLLER_LOCK) {
                if (pollerThread == Thread.currentThread()) {
                    pollerThread = null;
                }
                if (!pollerWanted) {
                    unregisterListener = true;
                }
                if (!pollerWanted && clipboardActive) {
                    clipboardActive = false;
                    becameInactive = true;
                }
            }
            if (unregisterListener && context != null) {
                setClipListenerEnabled(context, false);
            }
            if (becameInactive && context != null) {
                Context appCtx = context.getApplicationContext();
                appCtx.sendBroadcast(new Intent(GopurrVpnService.NOTIFICATION_CHANGED).setPackage(appCtx.getPackageName()));
                ClipboardTileService.requestRefresh(appCtx);
            }
        }
    }

    static boolean handleShareIntent(Activity activity, Intent intent, Runnable onReadyToFinish) {
        if (intent == null || !Intent.ACTION_SEND.equals(intent.getAction())) return false;
        String type = intent.getType();
        if (type == null) return false;
        final Context appCtx = activity.getApplicationContext();
        final boolean chinese = isChinese(appCtx);

        if (type.startsWith("text/")) {
            CharSequence cs = intent.getCharSequenceExtra(Intent.EXTRA_TEXT);
            if (cs == null || cs.length() == 0) return false;
            final String text = cs.toString();
            if (text.getBytes(StandardCharsets.UTF_8).length > MAX_TEXT_BYTES) {
                Toast.makeText(appCtx, chinese ? "分享文本超过 1 MiB 上限" : "Shared text exceeds 1 MiB limit", Toast.LENGTH_SHORT).show();
                if (onReadyToFinish != null) onReadyToFinish.run();
                return true;
            }
            if (onReadyToFinish != null) onReadyToFinish.run();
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
            Uri uri = sharedImageUri(intent);
            if (uri == null) return false;
            NativeEngine.WORKER.execute(() -> {
                byte[] bytes = null;
                boolean finished = false;
                try {
                    bytes = readUriBytes(appCtx.getContentResolver(), uri, MAX_IMAGE_BYTES);
                    String b64 = Base64.encodeToString(bytes, Base64.NO_WRAP);
                    Arrays.fill(bytes, (byte) 0);
                    bytes = null;
                    if (onReadyToFinish != null) {
                        MAIN.post(onReadyToFinish);
                        finished = true;
                    }
                    String req = new JSONObject().put("method", "clipboard.send")
                            .put("params", new JSONObject().put("kind", "image").put("dataBase64", b64)).toString();
                    JSONObject resp = new JSONObject(NativeEngine.get(appCtx).dispatch(req));
                    showShareResult(appCtx, chinese, resp);
                } catch (Exception err) {
                    if (!finished && onReadyToFinish != null) MAIN.post(onReadyToFinish);
                    MAIN.post(() -> Toast.makeText(appCtx, SessionController.message(err), Toast.LENGTH_SHORT).show());
                } finally {
                    if (bytes != null) Arrays.fill(bytes, (byte) 0);
                }
            });
            return true;
        }
        return false;
    }

    @SuppressWarnings("deprecation")
    private static Uri sharedImageUri(Intent intent) {
        if (Build.VERSION.SDK_INT >= 33) {
            return intent.getParcelableExtra(Intent.EXTRA_STREAM, Uri.class);
        }
        return intent.getParcelableExtra(Intent.EXTRA_STREAM);
    }

    private static void showShareResult(Context ctx, boolean chinese, JSONObject resp) {
        MAIN.post(() -> {
            if (resp.has("error")) {
                JSONObject err = resp.optJSONObject("error");
                String msg = err != null ? err.optString("message", "Send failed") : "Send failed";
                Toast.makeText(ctx, msg, Toast.LENGTH_SHORT).show();
            } else {
                Toast.makeText(ctx, chinese ? "已广播到在线组网设备" : "Broadcast to mesh devices", Toast.LENGTH_SHORT).show();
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
