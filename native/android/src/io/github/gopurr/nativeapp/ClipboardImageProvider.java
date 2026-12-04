package io.github.gopurr.nativeapp;

import android.content.ContentProvider;
import android.content.ContentValues;
import android.database.Cursor;
import android.database.MatrixCursor;
import android.net.Uri;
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
    private static final Object LOCK = new Object();

    private static final class PendingImage {
        final String token;
        final byte[] bytes;
        final long expiresAtMs;

        PendingImage(String token, byte[] bytes, long expiresAtMs) {
            this.token = token;
            this.bytes = bytes;
            this.expiresAtMs = expiresAtMs;
        }
    }

    private static volatile PendingImage current;

    static Uri put(byte[] pngBytes, long ttlMs) {
        byte[] raw = new byte[16];
        RANDOM.nextBytes(raw);
        StringBuilder sb = new StringBuilder(32);
        for (byte b : raw) sb.append(String.format("%02x", b & 0xff));
        String token = sb.toString();
        byte[] copy = Arrays.copyOf(pngBytes, pngBytes.length);
        synchronized (LOCK) {
            if (current != null) Arrays.fill(current.bytes, (byte) 0);
            current = new PendingImage(token, copy, System.currentTimeMillis() + ttlMs);
        }
        return Uri.parse("content://" + AUTHORITY + "/image/" + token + ".png");
    }

    static void clear() {
        synchronized (LOCK) {
            if (current != null) {
                Arrays.fill(current.bytes, (byte) 0);
                current = null;
            }
        }
    }

    private static PendingImage match(Uri uri) {
        if (uri == null) return null;
        String path = uri.getPath();
        if (path == null || !path.startsWith("/image/") || !path.endsWith(".png")) return null;
        String token = path.substring("/image/".length(), path.length() - ".png".length());
        synchronized (LOCK) {
            PendingImage item = current;
            if (item == null || !item.token.equals(token) || System.currentTimeMillis() > item.expiresAtMs) {
                if (item != null && System.currentTimeMillis() > item.expiresAtMs) {
                    Arrays.fill(item.bytes, (byte) 0);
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
        PendingImage item = match(uri);
        if (item == null) throw new FileNotFoundException("Clipboard image expired or missing");
        final byte[] snapshot = Arrays.copyOf(item.bytes, item.bytes.length);
        return openPipeHelper(uri, "image/png", null, snapshot, (output, u, mimeType, opts, bytes) -> {
            try (FileOutputStream out = new FileOutputStream(output.getFileDescriptor())) {
                out.write(bytes);
            } catch (IOException ignored) {
            } finally {
                Arrays.fill(bytes, (byte) 0);
            }
        });
    }

    @Override public Uri insert(Uri uri, ContentValues values) { return null; }
    @Override public int delete(Uri uri, String selection, String[] selectionArgs) { return 0; }
    @Override public int update(Uri uri, ContentValues values, String selection, String[] selectionArgs) { return 0; }
}
