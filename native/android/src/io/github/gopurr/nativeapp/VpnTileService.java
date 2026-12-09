package io.github.gopurr.nativeapp;

import android.app.PendingIntent;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.net.VpnService;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.service.quicksettings.Tile;
import android.service.quicksettings.TileService;
import org.json.JSONObject;

/**
 * Quick Settings tile for the device VPN. A tap toggles the same
 * SessionController intent as the Connect page: disconnect while wanted or
 * established, otherwise connect in place when VPN permission is already
 * granted and a profile (or mesh) can connect. Without permission, without
 * anything to connect, or when the background foreground-service start is
 * refused, the app opens instead and the in-app permission flow takes over.
 */
public final class VpnTileService extends TileService {
    private static final int TILE_REQUEST_CODE = 104;
    private static final Handler MAIN = new Handler(Looper.getMainLooper());

    @Override public void onStartListening() {
        super.onStartListening();
        updateTile();
    }

    @Override public void onClick() {
        super.onClick();
        SessionController controller = SessionController.get(this);
        VpnTileState.Kind kind = kindOf(controller.snapshot());
        if (VpnTileState.disconnectsOnClick(kind)) {
            controller.disconnect();
            updateTile();
            return;
        }
        if (kind == VpnTileState.Kind.DISCONNECTING) {
            updateTile();
            return;
        }
        if (VpnService.prepare(this) != null) {
            openApp(true);
            return;
        }
        NativeEngine.QUERIES.execute(() -> {
            if (!canConnect()) {
                MAIN.post(() -> openApp(false));
                return;
            }
            controller.connect();
            if ("failed".equals(controller.snapshot().optString("phase"))) {
                // Foreground-service launch refused from the background: retry in-app.
                MAIN.post(() -> openApp(true));
            } else {
                MAIN.post(this::updateTile);
            }
        });
    }

    private boolean canConnect() {
        try {
            JSONObject envelope = new JSONObject(
                    NativeEngine.get(this).dispatch("{\"method\":\"engine.status\"}"));
            if (envelope.has("error")) return false;
            JSONObject result = envelope.optJSONObject("result");
            if (result == null) return false;
            if (!result.optString("activeProfile").isEmpty()) return true;
            JSONObject mesh = result.optJSONObject("mesh");
            return mesh != null && (mesh.optBoolean("managed") || mesh.optBoolean("running"));
        } catch (Exception ignored) {
            return false;
        }
    }

    private void openApp(boolean tileConnect) {
        Intent intent = new Intent(this, MainActivity.class)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK
                        | Intent.FLAG_ACTIVITY_CLEAR_TOP
                        | Intent.FLAG_ACTIVITY_SINGLE_TOP)
                .putExtra("page", "overview");
        if (tileConnect) intent.putExtra("tileConnect", true);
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
        VpnTileState.Kind kind = kindOf(SessionController.get(this).snapshot());
        boolean chinese = getResources().getConfiguration().getLocales().get(0).getLanguage().equals("zh");
        tile.setLabel(getString(R.string.vpn_tile_label));
        tile.setState(kind == VpnTileState.Kind.CONNECTED
                || kind == VpnTileState.Kind.CONNECTING
                || kind == VpnTileState.Kind.AWAITING_PERMISSION
                ? Tile.STATE_ACTIVE : Tile.STATE_INACTIVE);
        if (Build.VERSION.SDK_INT >= 29) {
            String subtitle;
            switch (kind) {
                case CONNECTED: subtitle = chinese ? "已连接" : "Connected"; break;
                case CONNECTING: subtitle = chinese ? "连接中…" : "Connecting…"; break;
                case AWAITING_PERMISSION: subtitle = chinese ? "等待授权…" : "Waiting for permission…"; break;
                case DISCONNECTING: subtitle = chinese ? "断开中…" : "Disconnecting…"; break;
                case MESH_ONLY: subtitle = chinese ? "组网直连中" : "Mesh direct"; break;
                default: subtitle = chinese ? "未连接" : "Disconnected"; break;
            }
            tile.setSubtitle(subtitle);
        }
        tile.updateTile();
    }

    private static VpnTileState.Kind kindOf(JSONObject snapshot) {
        SessionMachine.Phase phase;
        switch (snapshot.optString("phase")) {
            case "connected": phase = SessionMachine.Phase.CONNECTED; break;
            case "connecting": phase = SessionMachine.Phase.CONNECTING; break;
            case "awaitingPermission": phase = SessionMachine.Phase.AWAITING_PERMISSION; break;
            case "disconnecting": phase = SessionMachine.Phase.DISCONNECTING; break;
            case "failed": phase = SessionMachine.Phase.FAILED; break;
            default: phase = SessionMachine.Phase.IDLE; break;
        }
        return VpnTileState.of(phase, snapshot.optBoolean("meshTunnel"));
    }

    static void requestRefresh(Context context) {
        if (context == null) return;
        try {
            Context appCtx = context.getApplicationContext();
            TileService.requestListeningState(appCtx, new ComponentName(appCtx, VpnTileService.class));
        } catch (RuntimeException ignored) { }
    }
}
