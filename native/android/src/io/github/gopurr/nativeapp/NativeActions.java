package io.github.gopurr.nativeapp;

import android.Manifest;
import android.app.Activity;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.content.ActivityNotFoundException;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.ContentResolver;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.database.Cursor;
import android.net.Uri;
import android.os.Build;
import android.os.Looper;
import android.os.PowerManager;
import android.provider.OpenableColumns;
import android.provider.Settings;
import android.view.View;
import android.view.Window;
import android.view.WindowInsetsController;
import com.longbridge.nsh.NshHostReply;
import org.json.JSONObject;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.ByteBuffer;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.util.Locale;
import java.util.Map;

/** System pickers and optional notification permission belong to the visible Activity. */
final class NativeActions {
    static final int PICK_FILE = 20_000;
    static final int NOTIFICATIONS = 20_001;
    static final int REQUEST_BATTERY = 20_002;
    static final int SAVE_FILE = 20_003;
    private static final int MAX_PROFILE_BYTES = 8 * 1024 * 1024;
    private static final int MAX_EXPORT_BYTES = 16 * 1024 * 1024;
    private final Activity activity;
    private NshHostReply fileReply;
    private NshHostReply saveReply;
    private byte[] saveBytes;
    private String saveName;
    private NshHostReply notificationReply;
    private NshHostReply batteryReply;
    private String appearance;

    NativeActions(Activity activity) { this.activity = activity; }

    JSONObject appearance(JSONObject value) throws Exception {
        String scheme = value.optString("scheme");
        if (!scheme.equals("light") && !scheme.equals("dark")) throw new IllegalArgumentException("Appearance must be light or dark.");
        appearance = scheme;
        activity.getWindow().getDecorView().post(this::applyAppearance);
        return new JSONObject().put("scheme", scheme);
    }

    void applyAppearance() {
        if (appearance == null) return;
        Window window = activity.getWindow();
        boolean light = appearance.equals("light");
        if (Build.VERSION.SDK_INT >= 30 && window.getInsetsController() != null) {
            int mask = WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS | WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS;
            window.getInsetsController().setSystemBarsAppearance(light ? mask : 0, mask);
        } else {
            int mask = View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR;
            int flags = window.getDecorView().getSystemUiVisibility();
            window.getDecorView().setSystemUiVisibility(light ? flags | mask : flags & ~mask);
        }
        if (Build.VERSION.SDK_INT >= 29) {
            window.setStatusBarContrastEnforced(false);
            window.setNavigationBarContrastEnforced(false);
        }
    }

    void pickFile(NshHostReply reply) {
        if (fileReply != null) { reply.reject("A file chooser is already open."); return; }
        Intent picker = new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                .setType("*/*").putExtra(Intent.EXTRA_MIME_TYPES,
                        new String[]{"text/*", "application/yaml", "application/x-yaml", "application/octet-stream"})
                .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
        fileReply = reply;
        try { activity.startActivityForResult(picker, PICK_FILE); }
        catch (RuntimeException error) { fileReply = null; reply.reject(SessionController.message(error)); }
    }

    void saveFile(JSONObject data, NshHostReply reply) {
        if (saveReply != null) { reply.reject("A file chooser is already open."); return; }
        Object raw = data == null ? null : data.opt("content");
        if (!(raw instanceof String) || ((String) raw).isEmpty()) { reply.reject("The configuration to export is empty."); return; }
        String content = (String) raw;
        byte[] bytes = content.getBytes(StandardCharsets.UTF_8);
        if (bytes.length > MAX_EXPORT_BYTES) { reply.reject("The configuration exceeds 16 MiB."); return; }
        String name = sanitizeFileName(data == null ? "" : data.optString("name", ""));
        Intent picker = new Intent(Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                .setType("text/yaml").putExtra(Intent.EXTRA_TITLE, name);
        saveReply = reply;
        saveBytes = bytes;
        saveName = name;
        try { activity.startActivityForResult(picker, SAVE_FILE); }
        catch (RuntimeException error) { saveReply = null; saveBytes = null; saveName = null; reply.reject(SessionController.message(error)); }
    }

    private static String sanitizeFileName(String name) {
        StringBuilder out = new StringBuilder();
        for (int i = 0; i < name.length(); i++) {
            char c = name.charAt(i);
            if (c == '/' || c == '\\' || c == ':' || c == '*' || c == '?' || c == '"' || c == '<' || c == '>' || c == '|' || Character.isISOControl(c)) out.append('-');
            else out.append(c);
        }
        String clean = out.toString().trim();
        while (clean.startsWith(".") || clean.startsWith(" ")) clean = clean.substring(1);
        while (clean.endsWith(".") || clean.endsWith(" ")) clean = clean.substring(0, clean.length() - 1);
        return clean.isEmpty() ? "configuration.yaml" : clean;
    }

    boolean activityResult(int request, int result, Intent data) {
        if (request == REQUEST_BATTERY) {
            NshHostReply reply = batteryReply;
            batteryReply = null;
            if (reply != null) reply.resolve(clipboardPermissions());
            return true;
        }
        if (request == SAVE_FILE) {
            NshHostReply reply = saveReply;
            byte[] bytes = saveBytes;
            String name = saveName;
            saveReply = null; saveBytes = null; saveName = null;
            if (reply == null) return true;
            if (result != Activity.RESULT_OK || data == null || data.getData() == null || bytes == null) {
                try { reply.resolve(new JSONObject().put("cancelled", true)); }
                catch (Exception ignored) { reply.resolve(null); }
                return true;
            }
            Uri uri = data.getData();
            NativeEngine.WORKER.execute(() -> {
                try {
                    ContentResolver resolver = activity.getApplicationContext().getContentResolver();
                    try (OutputStream output = resolver.openOutputStream(uri, "wt")) {
                        if (output == null) throw new IllegalArgumentException("The selected file could not be opened for writing.");
                        output.write(bytes);
                    }
                    reply.resolve(new JSONObject().put("saved", true).put("name", name == null ? "" : name));
                }
                catch (Exception error) { reply.reject(SessionController.message(error)); }
            });
            return true;
        }
        if (request != PICK_FILE) return false;
        NshHostReply reply = fileReply; fileReply = null;
        if (reply == null) return true;
        if (result != Activity.RESULT_OK || data == null || data.getData() == null) {
            try { reply.resolve(new JSONObject().put("cancelled", true)); }
            catch (Exception ignored) { reply.resolve(null); }
            return true;
        }
        Uri uri = data.getData();
        ContentResolver resolver = activity.getApplicationContext().getContentResolver();
        NativeEngine.WORKER.execute(() -> {
            try { reply.resolve(read(resolver, uri)); }
            catch (Exception error) { reply.reject(SessionController.message(error)); }
        });
        return true;
    }

    private static JSONObject read(ContentResolver resolver, Uri uri) throws Exception {
        String name = "configuration.yaml";
        try (Cursor cursor = resolver.query(uri, new String[]{OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE}, null, null, null)) {
            if (cursor != null && cursor.moveToFirst()) {
                int nameColumn = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME);
                if (nameColumn >= 0 && !cursor.isNull(nameColumn)) name = cursor.getString(nameColumn);
                int sizeColumn = cursor.getColumnIndex(OpenableColumns.SIZE);
                if (sizeColumn >= 0 && !cursor.isNull(sizeColumn) && cursor.getLong(sizeColumn) > MAX_PROFILE_BYTES) throw new IllegalArgumentException("The selected configuration exceeds 8 MiB.");
            }
        }
        ByteArrayOutputStream output = new ByteArrayOutputStream();
        try (InputStream input = resolver.openInputStream(uri)) {
            if (input == null) throw new IllegalArgumentException("The selected file could not be opened.");
            byte[] buffer = new byte[16 * 1024]; int count;
            while ((count = input.read(buffer)) != -1) {
                if (output.size() + count > MAX_PROFILE_BYTES) throw new IllegalArgumentException("The selected configuration exceeds 8 MiB.");
                output.write(buffer, 0, count);
            }
        }
        String text = StandardCharsets.UTF_8.newDecoder().onMalformedInput(CodingErrorAction.REPORT)
                .onUnmappableCharacter(CodingErrorAction.REPORT).decode(ByteBuffer.wrap(output.toByteArray())).toString();
        if (text.startsWith("\uFEFF")) text = text.substring(1);
        if (text.isEmpty()) throw new IllegalArgumentException("The selected file is empty.");
        return new JSONObject().put("name", name).put("content", text).put("cancelled", false);
    }

    JSONObject notifications() {
        boolean granted = Build.VERSION.SDK_INT < 33 || activity.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED;
        NotificationManager manager = activity.getSystemService(NotificationManager.class);
        NotificationChannel channel = manager.getNotificationChannel(GopurrVpnService.CHANNEL);
        boolean enabled = granted && manager.areNotificationsEnabled()
                && (channel == null || channel.getImportance() != NotificationManager.IMPORTANCE_NONE);
        boolean requested = activity.getSharedPreferences("android-session", Activity.MODE_PRIVATE).getBoolean("notificationRequested", false);
        boolean canRequest = Build.VERSION.SDK_INT >= 33 && !granted && (!requested || activity.shouldShowRequestPermissionRationale(Manifest.permission.POST_NOTIFICATIONS));
        JSONObject state = new JSONObject();
        try { state.put("granted", granted).put("enabled", enabled).put("canRequest", canRequest)
                .put("traffic", activity.getSharedPreferences("android-session", Activity.MODE_PRIVATE).getBoolean("notificationTraffic", true)); }
        catch (Exception ignored) { }
        return state;
    }

    JSONObject configureNotifications(JSONObject value) {
        Object traffic = value.opt("traffic");
        if (!(traffic instanceof Boolean)) throw new IllegalArgumentException("Notification traffic must be true or false.");
        activity.getSharedPreferences("android-session", Activity.MODE_PRIVATE).edit().putBoolean("notificationTraffic", (Boolean) traffic).apply();
        refreshNotifications();
        return notifications();
    }

    JSONObject openNotificationSettings() {
        NotificationChannel channel = activity.getSystemService(NotificationManager.class).getNotificationChannel(GopurrVpnService.CHANNEL);
        Intent intent = new Intent(channel == null ? Settings.ACTION_APP_NOTIFICATION_SETTINGS : Settings.ACTION_CHANNEL_NOTIFICATION_SETTINGS)
                .putExtra(Settings.EXTRA_APP_PACKAGE, activity.getPackageName());
        if (channel != null) intent.putExtra(Settings.EXTRA_CHANNEL_ID, GopurrVpnService.CHANNEL);
        activity.startActivity(intent);
        return notifications();
    }

    JSONObject openURL(JSONObject value) throws Exception {
        String raw = value.optString("url", "").trim();
        String lower = raw.toLowerCase(Locale.ROOT);
        if (!lower.startsWith("http://") && !lower.startsWith("https://")) {
            throw new IllegalArgumentException("Only http and https URLs are supported.");
        }
        Uri uri = Uri.parse(raw);
        String scheme = uri.getScheme();
        if (scheme == null || (!scheme.equalsIgnoreCase("http") && !scheme.equalsIgnoreCase("https"))
                || uri.getHost() == null || uri.getHost().isEmpty()) {
            throw new IllegalArgumentException("URL must include a valid host.");
        }
        Intent intent = new Intent(Intent.ACTION_VIEW, uri);
        try {
            activity.startActivity(intent);
        } catch (ActivityNotFoundException error) {
            throw new IllegalStateException("No application can open this URL.", error);
        }
        return new JSONObject().put("opened", true);
    }

    JSONObject writeClipboard(JSONObject value) throws Exception {
        Object raw = value.opt("text");
        if (!(raw instanceof String)) {
            throw new IllegalArgumentException("Clipboard text must be a string.");
        }
        String text = (String) raw;
        if (text.isEmpty()) {
            throw new IllegalArgumentException("Clipboard text must not be empty.");
        }
        ClipboardManager clipboard = activity.getSystemService(ClipboardManager.class);
        if (clipboard == null) {
            throw new IllegalStateException("Clipboard service is unavailable.");
        }
        clipboard.setPrimaryClip(ClipData.newPlainText("Gopurr", text));
        return new JSONObject().put("written", true);
    }

    JSONObject clipboardPermissions() {
        PowerManager pm = activity.getSystemService(PowerManager.class);
        boolean batteryIgnored = pm != null && pm.isIgnoringBatteryOptimizations(activity.getPackageName());
        JSONObject notif = notifications();
        JSONObject state = new JSONObject();
        try {
            state.put("batteryIgnored", batteryIgnored)
                    .put("notificationsGranted", notif.optBoolean("granted", false))
                    .put("notificationsCanRequest", notif.optBoolean("canRequest", false));
        } catch (Exception ignored) { }
        return state;
    }

    void requestBackgroundPermission(NshHostReply reply) {
        JSONObject current = clipboardPermissions();
        if (current.optBoolean("batteryIgnored")) {
            reply.resolve(current);
            return;
        }
        if (batteryReply != null) {
            reply.reject("A background permission request is already open.");
            return;
        }
        touchClipboardMetadata();
        batteryReply = reply;
        Intent intent = new Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS,
                Uri.parse("package:" + activity.getPackageName()));
        try {
            activity.startActivityForResult(intent, REQUEST_BATTERY);
        } catch (RuntimeException error) {
            batteryReply = null;
            openClipboardPermissions();
            reply.resolve(clipboardPermissions());
        }
    }

    JSONObject openClipboardPermissions() {
        touchClipboardMetadata();
        String mfr = Build.MANUFACTURER == null ? "" : Build.MANUFACTURER.toLowerCase(Locale.ROOT);
        if (mfr.contains("xiaomi") || mfr.contains("redmi") || mfr.contains("poco")) {
            try {
                Intent miui = new Intent("miui.intent.action.APP_PERM_EDITOR")
                        .setClassName("com.miui.securitycenter", "com.miui.permcenter.permissions.AppPermissionsEditorActivity")
                        .putExtra("extra_pkgname", activity.getPackageName());
                activity.startActivity(miui);
                return clipboardPermissions();
            } catch (RuntimeException ignored) { }
        }
        Intent details = new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
                Uri.fromParts("package", activity.getPackageName(), null));
        try {
            activity.startActivity(details);
        } catch (RuntimeException ignored) { }
        return clipboardPermissions();
    }

    private void touchClipboardMetadata() {
        ClipboardManager clipboard = activity.getSystemService(ClipboardManager.class);
        if (clipboard != null) {
            try { clipboard.hasPrimaryClip(); }
            catch (RuntimeException ignored) { }
        }
    }

    void haptic(Object data) {
        String kind = "";
        if (data instanceof JSONObject) {
            kind = ((JSONObject) data).optString("kind", "");
        } else if (data instanceof Map) {
            Object value = ((Map<?, ?>) data).get("kind");
            if (value != null) kind = String.valueOf(value);
        } else {
            return;
        }
        int constant = Haptics.constantFor(kind, Build.VERSION.SDK_INT);
        if (constant == Haptics.NONE) return;
        Window window = activity.getWindow();
        if (window == null) return;
        View decor = window.getDecorView();
        if (Looper.myLooper() == Looper.getMainLooper()) {
            decor.performHapticFeedback(constant);
        } else {
            decor.post(() -> decor.performHapticFeedback(constant));
        }
    }

    void refreshNotifications() {
        activity.sendBroadcast(new Intent(GopurrVpnService.NOTIFICATION_CHANGED).setPackage(activity.getPackageName()));
    }

    void requestNotifications(NshHostReply reply) {
        JSONObject state = notifications();
        if (state.optBoolean("granted") || !state.optBoolean("canRequest")) { reply.resolve(state); return; }
        if (notificationReply != null) { reply.reject("A notification permission request is already open."); return; }
        notificationReply = reply;
        activity.getSharedPreferences("android-session", Activity.MODE_PRIVATE).edit().putBoolean("notificationRequested", true).apply();
        activity.requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, NOTIFICATIONS);
    }

    void permissionsResult(int request) {
        if (request != NOTIFICATIONS || notificationReply == null) return;
        NshHostReply reply = notificationReply; notificationReply = null; reply.resolve(notifications());
        refreshNotifications();
    }

    void close() {
        if (fileReply != null) { fileReply.reject("The file chooser was closed."); fileReply = null; }
        if (saveReply != null) { saveReply.reject("The file chooser was closed."); saveReply = null; saveBytes = null; saveName = null; }
        if (notificationReply != null) { notificationReply.reject("The notification prompt was closed."); notificationReply = null; }
        if (batteryReply != null) { batteryReply.reject("The background permission request was closed."); batteryReply = null; }
    }
}
