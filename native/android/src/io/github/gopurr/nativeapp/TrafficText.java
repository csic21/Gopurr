package io.github.gopurr.nativeapp;

import java.util.Locale;

/** Shared formatting for the compact and expanded native notification. */
public final class TrafficText {
    private TrafficText() { }

    public static String bytes(long value) {
        double size = Math.max(0, value);
        String[] units = {"B", "KB", "MB", "GB", "TB", "PB", "EB"};
        int unit = 0;
        while (size >= 1024 && unit < units.length - 1) { size /= 1024; unit++; }
        return unit == 0 ? String.format(Locale.ROOT, "%.0f B", size)
                : String.format(Locale.ROOT, size < 10 ? "%.1f %s" : "%.0f %s", size, units[unit]);
    }

    /** One-line fallback for hosts that ignore the custom view: arrows only,
     *  so both rates survive a single-line truncation. */
    public static String rates(boolean chinese, long down, long up) {
        return "↓ " + bytes(down) + "/s  ↑ " + bytes(up) + "/s";
    }

    public static String downRate(boolean chinese, long down) {
        return "↓ " + (chinese ? "下载 " : "Down ") + bytes(down) + "/s";
    }

    public static String upRate(boolean chinese, long up) {
        return "↑ " + (chinese ? "上传 " : "Up ") + bytes(up) + "/s";
    }

    /** Secondary totals line under the two rate lines. */
    public static String totalLine(boolean chinese, long down, long up) {
        return (chinese ? "累计 ↓ " : "Total ↓ ") + bytes(down) + " · ↑ " + bytes(up);
    }

    public static String totals(boolean chinese, long down, long up) {
        return (chinese ? "累计下载 " : "Downloaded ") + bytes(down) + "   "
                + (chinese ? "上传 " : "Uploaded ") + bytes(up);
    }
}
