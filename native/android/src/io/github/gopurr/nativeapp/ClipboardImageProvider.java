package io.github.gopurr.nativeapp;

import android.content.ContentProvider;
import android.content.ContentValues;
import android.database.Cursor;
import android.database.MatrixCursor;
import android.net.Uri;
import android.os.Handler;
import android.os.Looper;
import android.os.ParcelFileDescriptor;
import android.provider.OpenableColumns;
import java.io.FileNotFoundException;
import java.io.FileOutputStream;
import java.io.IOException;
import java.security.SecureRandom;
import java.util.Arrays;

/** Ephemeral RAM-only ContentProvider for incoming clipboard images (zero flash writes). */
public final class ClipboardImageProvider extends ContentProvider {
    static final String AUTHORITY = "io.github.gopurr.nativeapp.clipboard";
    private static final SecureRandom RANDOM = new SecureRandom();
    private static final Handler CLEANUP = new Handler(Looper.getMainLooper());
    private static final Object LOCK = new Object();

    private static final class PendingImage {
        final String token;
        final byte[] bytes;
        final long expiresAtMs;
        int readers;
        boolean retired;

        PendingImage(String token, byte[] bytes, long expiresAtMs) {
            this.token = token;
            this.bytes = bytes;
            this.expiresAtMs = expiresAtMs;
        }
    }

    private static volatile PendingImage current;
    private static Runnable pendingExpiry;

    private static void retireLocked(PendingImage item) {
        if (item == null || item.retired) return;
        item.retired = true;
        if (item.readers == 0) Arrays.fill(item.bytes, (byte) 0);
    }

    static Uri put(byte[] pngBytes, long ttlMs) {
        byte[] raw = new byte[16];
        RANDOM.nextBytes(raw);
        StringBuilder sb = new StringBuilder(32);
        for (byte b : raw) sb.append(String.format("%02x", b & 0xff));
        String token = sb.toString();
        byte[] copy = Arrays.copyOf(pngBytes, pngBytes.length);
        long safeTtl = Math.max(0L, ttlMs);
        PendingImage item = new PendingImage(token, copy, System.currentTimeMillis() + safeTtl);
        synchronized (LOCK) {
            if (pendingExpiry != null) {
                CLEANUP.removeCallbacks(pendingExpiry);
                pendingExpiry = null;
            }
            retireLocked(current);
            current = item;
            Runnable expiry = () -> {
                synchronized (LOCK) {
                    if (current == item) {
                        retireLocked(item);
                        current = null;
                    }
                    if (pendingExpiry != null && System.currentTimeMillis() >= item.expiresAtMs) {
                        pendingExpiry = null;
                    }
                }
            };
            pendingExpiry = expiry;
            CLEANUP.postDelayed(expiry, safeTtl);
        }
        return Uri.parse("content://" + AUTHORITY + "/image/" + token + ".png");
    }

    static void clear() {
        synchronized (LOCK) {
            if (pendingExpiry != null) {
                CLEANUP.removeCallbacks(pendingExpiry);
                pendingExpiry = null;
            }
            retireLocked(current);
            current = null;
        }
    }

    private static PendingImage match(Uri uri) {
        if (uri == null) return null;
        String path = uri.getPath();
        if (path == null || !path.startsWith("/image/") || !path.endsWith(".png")) return null;
        String token = path.substring("/image/".length(), path.length() - ".png".length());
        synchronized (LOCK) {
            PendingImage item = current;
            if (item == null || item.retired || !item.token.equals(token) || System.currentTimeMillis() > item.expiresAtMs) {
                if (item != null && System.currentTimeMillis() > item.expiresAtMs) {
                    if (pendingExpiry != null) {
                        CLEANUP.removeCallbacks(pendingExpiry);
                        pendingExpiry = null;
                    }
                    retireLocked(item);
                    current = null;
                }
                return null;
            }
            return item;
        }
    }

    @Override public boolean onCreate() { return true; }

    @Override public String getType(Uri uri) {
        return match(uri) != null ? "image/png" : null;
    }

    @Override public Cursor query(Uri uri, String[] projection, String selection, String[] selectionArgs, String sortOrder) {
        PendingImage item = match(uri);
        if (item == null) return null;
        String[] cols = projection != null ? projection : new String[]{OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE};
        MatrixCursor cursor = new MatrixCursor(cols, 1);
        Object[] row = new Object[cols.length];
        for (int i = 0; i < cols.length; i++) {
            if (OpenableColumns.DISPLAY_NAME.equals(cols[i])) row[i] = "gopurr-clipboard.png";
            else if (OpenableColumns.SIZE.equals(cols[i])) row[i] = item.bytes.length;
        }
        cursor.addRow(row);
        return cursor;
    }

    @Override public ParcelFileDescriptor openFile(Uri uri, String mode) throws FileNotFoundException {
        if (mode == null || !mode.startsWith("r")) throw new FileNotFoundException("Read-only provider");
        final PendingImage item;
        synchronized (LOCK) {
            item = match(uri);
            if (item == null) throw new FileNotFoundException("Clipboard image expired or missing");
            item.readers++;
        }
        try {
            return openPipeHelper(uri, "image/png", null, item, (output, u, mimeType, opts, ref) -> {
                try (FileOutputStream out = new FileOutputStream(output.getFileDescriptor())) {
                    out.write(ref.bytes);
                } catch (IOException ignored) {
                } finally {
                    synchronized (LOCK) {
                        ref.readers--;
                        if (ref.retired && ref.readers == 0) Arrays.fill(ref.bytes, (byte) 0);
                    }
                }
            });
        } catch (Throwable err) {
            synchronized (LOCK) {
                item.readers--;
                if (item.retired && item.readers == 0) Arrays.fill(item.bytes, (byte) 0);
            }
            throw err;
        }
    }

    @Override public Uri insert(Uri uri, ContentValues values) { return null; }
    @Override public int delete(Uri uri, String selection, String[] selectionArgs) { return 0; }
    @Override public int update(Uri uri, ContentValues values, String selection, String[] selectionArgs) { return 0; }
}
