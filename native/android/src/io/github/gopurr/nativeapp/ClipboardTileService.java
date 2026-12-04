package io.github.gopurr.nativeapp;

import android.app.PendingIntent;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.os.Build;
import android.service.quicksettings.Tile;
import android.service.quicksettings.TileService;

/** Quick Settings tile that broadcasts the current clipboard via ClipboardBridgeActivity. */
public final class ClipboardTileService extends TileService {
    private static final int TILE_REQUEST_CODE = 103;

    @Override public void onStartListening() {
        super.onStartListening();
        updateTile();
    }

    @Override public void onClick() {
        super.onClick();
        Intent intent = new Intent(this, ClipboardBridgeActivity.class)
                .setAction(ClipboardBridgeActivity.ACTION_SEND_CLIPBOARD)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK
                        | Intent.FLAG_ACTIVITY_CLEAR_TOP
                        | Intent.FLAG_ACTIVITY_NO_ANIMATION);
        if (Build.VERSION.SDK_INT >= 34) {
            PendingIntent pi = PendingIntent.getActivity(
                    this,
                    TILE_REQUEST_CODE,
                    intent,
                    PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
            startActivityAndCollapse(pi);
        } else {
            startActivityAndCollapseCompat(intent);
        }
    }

    @SuppressWarnings("deprecation")
    private void startActivityAndCollapseCompat(Intent intent) {
        startActivityAndCollapse(intent);
    }

    private void updateTile() {
        Tile tile = getQsTile();
        if (tile == null) return;
        boolean active = ClipboardBridge.isActive();
        boolean chinese = getResources().getConfiguration().getLocales().get(0).getLanguage().equals("zh");
        tile.setState(active ? Tile.STATE_ACTIVE : Tile.STATE_INACTIVE);
        if (Build.VERSION.SDK_INT >= 29) {
            tile.setSubtitle(active
                    ? (chinese ? "点击发送" : "Tap to send")
                    : (chinese ? "未开启共享" : "Sharing off"));
        }
        tile.updateTile();
    }

    static void requestRefresh(Context context) {
        if (context == null) return;
        try {
            Context appCtx = context.getApplicationContext();
            TileService.requestListeningState(appCtx, new ComponentName(appCtx, ClipboardTileService.class));
        } catch (RuntimeException ignored) { }
    }
}
