package io.github.gopurr.nativeapp;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Context;
import android.content.BroadcastReceiver;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.pm.ServiceInfo;
import android.net.ConnectivityManager;
import android.net.LinkAddress;
import android.net.LinkProperties;
import android.net.Network;
import android.net.RouteInfo;
import android.net.VpnService;
import android.os.Build;
import android.os.ParcelFileDescriptor;
import android.os.Handler;
import android.os.Looper;
import android.os.PowerManager;
import android.widget.RemoteViews;
import org.json.JSONObject;
import java.net.Inet4Address;
import java.net.InetAddress;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.function.Consumer;

/** Owns Android resources; SessionController owns commands, generations and state. */
public final class GopurrVpnService extends VpnService {
    static final String CONNECT = "io.github.gopurr.nativeapp.CONNECT";
    static final String CONNECT_MESH = "io.github.gopurr.nativeapp.CONNECT_MESH";
    static final String DISCONNECT = "io.github.gopurr.nativeapp.DISCONNECT";
    static final String CHANNEL = "gopurr-connection";
    static final String NOTIFICATION_CHANGED = "io.github.gopurr.nativeapp.NOTIFICATION_CHANGED";
    private static final int NOTIFICATION = 1;
    private volatile boolean destroyed;
    private volatile int latestStartId;
    private SessionController controller;
    // Touched only by SessionController's serial control executor.
    private ParcelFileDescriptor tun;
    private ConnectivityManager connectivity;
    private ConnectivityManager.NetworkCallback networkCallback;
    private final NetworkTracker networkTracker = new NetworkTracker();
    private final Handler main = new Handler(Looper.getMainLooper());
    private final long notificationTime = System.currentTimeMillis();
    private JSONObject notificationState;
    private JSONObject traffic;
    private long notificationEpoch;
    private long lastWakeNotifyAtMs;
    private boolean sampling;
    private boolean receiverRegistered;
    private String lastNotification = "";
    private NotificationManager notificationManager;
    private PowerManager powerManager;
    private PendingIntent openIntent;
    private PendingIntent disconnectIntent;
    private PendingIntent sendClipIntent;
    private final Runnable trafficTick = this::sampleTraffic;
    private final BroadcastReceiver notificationChanges = new BroadcastReceiver() {
        @Override public void onReceive(Context context, Intent intent) {
            if (destroyed) return;
            String action = intent == null ? "" : intent.getAction();
            if (Intent.ACTION_SCREEN_ON.equals(action)) {
                notifyDeviceWakeIfReady();
            } else if (PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED.equals(action)) {
                PowerManager power = getSystemService(PowerManager.class);
                if (power != null && !power.isDeviceIdleMode()) {
                    notifyDeviceWakeIfReady();
                }
            }
            if (notificationState == null) return;
            traffic = null;
            showNotification(false);
            restartTraffic();
        }
    };

    public static void connect(Context context, Consumer<String> callback) { SessionController.get(context).connect(callback); }
    public static void disconnect(Context context, Consumer<String> callback) { SessionController.get(context).disconnect(callback); }

    @Override public void onCreate() {
        super.onCreate();
        controller = SessionController.get(this);
        controller.attach(this);
        notificationManager = getSystemService(NotificationManager.class);
        powerManager = getSystemService(PowerManager.class);
        openIntent = PendingIntent.getActivity(this, 0,
                new Intent(this, MainActivity.class).putExtra("page", "overview").addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP | Intent.FLAG_ACTIVITY_SINGLE_TOP),
                PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
        disconnectIntent = PendingIntent.getService(this, 1,
                new Intent(this, GopurrVpnService.class).setAction(DISCONNECT),
                PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
        sendClipIntent = PendingIntent.getActivity(this, 2,
                new Intent(this, ClipboardBridgeActivity.class)
                        .setAction(ClipboardBridgeActivity.ACTION_SEND_CLIPBOARD)
                        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TOP | Intent.FLAG_ACTIVITY_NO_ANIMATION),
                PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
        notificationManager.createNotificationChannel(
                new NotificationChannel(CHANNEL, "Gopurr", NotificationManager.IMPORTANCE_LOW));
        IntentFilter changes = new IntentFilter(NOTIFICATION_CHANGED);
        changes.addAction(Intent.ACTION_SCREEN_ON);
        changes.addAction(Intent.ACTION_SCREEN_OFF);
        changes.addAction(PowerManager.ACTION_POWER_SAVE_MODE_CHANGED);
        changes.addAction(PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED);
        if (Build.VERSION.SDK_INT >= 33) registerReceiver(notificationChanges, changes, Context.RECEIVER_NOT_EXPORTED);
        else registerReceiver(notificationChanges, changes);
        receiverRegistered = true;
    }

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        latestStartId = startId;
        if (intent == null) { stopSelf(startId); return START_NOT_STICKY; }
        try {
            refreshNotification(controller.snapshot());
            controller.serviceCommand(this, intent.getAction(), intent.getLongExtra("generation", 0), startId);
        } catch (RuntimeException error) {
            controller.serviceFailed(this, error);
            stopSelf(startId);
        }
        return START_NOT_STICKY;
    }

    boolean destroyed() { return destroyed; }

    String startTunnel(TunnelPlan plan) throws Exception {
        if (destroyed) throw new IllegalStateException("The VPN service has stopped.");
        if (VpnService.prepare(this) != null) throw new IllegalStateException("VPN permission was revoked.");
        NativeEngine engine = NativeEngine.get(this);
        tun = plan.configure(this).establish();
        if (tun == null) throw new IllegalStateException("Android did not create the VPN interface.");
        try {
            String response = engine.startVpn(tun.getFd(), this, plan.token);
            if (new JSONObject(response).has("error")) { stopTunnel(); return response; }
            watchUnderlyingNetwork();
            NativeEngine.QUERIES.execute(() -> {
                if (destroyed) return;
                try {
                    String clipRaw = engine.dispatch("{\"method\":\"clipboard.status\"}");
                    controller.onEngineDispatch("clipboard.status", clipRaw);
                } catch (Exception ignored) { }
            });
            return response;
        } catch (Exception error) { stopTunnel(); throw error; }
    }

    String stopTunnel() throws Exception {
        if (networkCallback != null && connectivity != null) {
            try { connectivity.unregisterNetworkCallback(networkCallback); }
            catch (RuntimeException ignored) { }
            networkCallback = null;
        }
        networkTracker.reset();
        try { return NativeEngine.get(this).stopVpn(); }
        finally {
            if (tun != null) { tun.close(); tun = null; }
        }
    }

    private void watchUnderlyingNetwork() {
        connectivity = getSystemService(ConnectivityManager.class);
        networkTracker.reset();
        networkCallback = new ConnectivityManager.NetworkCallback() {
            @Override public void onAvailable(Network network) {
                if (destroyed) return;
                LinkProperties lp = connectivity == null ? null : connectivity.getLinkProperties(network);
                applyNetworkTransition(networkTracker.onAvailable(network, interfaceName(lp), extractGateway(lp), linkSignature(lp)));
            }

            @Override public void onLinkPropertiesChanged(Network network, LinkProperties linkProperties) {
                if (destroyed) return;
                applyNetworkTransition(networkTracker.onLinkPropertiesChanged(network, interfaceName(linkProperties), extractGateway(linkProperties), linkSignature(linkProperties)));
            }

            @Override public void onLost(Network network) {
                if (destroyed) return;
                applyNetworkTransition(networkTracker.onLost(network));
            }
        };
        connectivity.registerDefaultNetworkCallback(networkCallback);
    }

    private void applyNetworkTransition(NetworkTracker.Transition transition) {
        if (destroyed || transition == null) return;
        if (transition.updateUnderlying) {
            Network next = transition.underlyingNetwork instanceof Network ? (Network) transition.underlyingNetwork : null;
            setUnderlyingNetworks(next == null ? null : new Network[]{next});
        }
        if (transition.notifyEngine) {
            dispatchNetworkChange(transition.reason, transition.interfaceName, transition.gateway, transition.forceRebind);
        }
    }

    private void notifyDeviceWakeIfReady() {
        if (destroyed || tun == null) return;
        long now = android.os.SystemClock.elapsedRealtime();
        if (lastWakeNotifyAtMs != 0 && now - lastWakeNotifyAtMs < 10_000L) return;
        lastWakeNotifyAtMs = now;
        dispatchNetworkChange("device_wake", "", "", false);
    }

    private void dispatchNetworkChange(String reason, String interfaceName, String gateway, boolean forceRebind) {
        NativeEngine.QUERIES.execute(() -> {
            if (destroyed) return;
            try {
                JSONObject params = new JSONObject()
                        .put("reason", reason == null ? "" : reason)
                        .put("interfaceName", interfaceName == null ? "" : interfaceName)
                        .put("gateway", gateway == null ? "" : gateway)
                        .put("forceRebind", forceRebind);
                NativeEngine.get(this).dispatch(new JSONObject()
                        .put("method", "mesh.networkChanged")
                        .put("params", params)
                        .toString());
            } catch (Exception ignored) { }
        });
    }

    private static String interfaceName(LinkProperties lp) {
        if (lp == null || lp.getInterfaceName() == null) return "";
        return lp.getInterfaceName();
    }

    private static String extractGateway(LinkProperties lp) {
        if (lp == null) return "";
        for (RouteInfo route : lp.getRoutes()) {
            if (route != null && route.isDefaultRoute() && route.hasGateway()) {
                InetAddress gw = route.getGateway();
                if (gw instanceof Inet4Address && gw.getHostAddress() != null) {
                    return gw.getHostAddress();
                }
            }
        }
        return "";
    }

    private static String linkSignature(LinkProperties lp) {
        if (lp == null) return "";
        List<String> addrs = new ArrayList<>();
        for (LinkAddress addr : lp.getLinkAddresses()) {
            if (addr != null) addrs.add(addr.toString());
        }
        Collections.sort(addrs);
        return interfaceName(lp) + "|" + extractGateway(lp) + "|" + String.join(",", addrs);
    }

    void finishStopped(int startId) {
        // A late command must not demote or stop a service handling newer work.
        if (startId != 0 && latestStartId != startId) return;
        notificationState = null;
        traffic = null;
        notificationEpoch++;
        main.removeCallbacks(trafficTick);
        lastNotification = "";
        stopForeground(STOP_FOREGROUND_REMOVE);
        if (startId == 0) stopSelf(); else stopSelf(startId);
    }

    void refreshNotification(JSONObject state) {
        if (notificationState == null || state.optLong("generation") != notificationState.optLong("generation") || !state.optBoolean("connected")) traffic = null;
        notificationState = state;
        showNotification(true);
        restartTraffic();
    }

    private boolean trafficEnabled() {
        return getSharedPreferences("android-session", MODE_PRIVATE).getBoolean("notificationTraffic", true);
    }

    private NotificationManager notifications() {
        if (notificationManager == null) notificationManager = getSystemService(NotificationManager.class);
        return notificationManager;
    }

    private PowerManager power() {
        if (powerManager == null) powerManager = getSystemService(PowerManager.class);
        return powerManager;
    }

    private boolean canSampleTraffic() {
        NotificationManager manager = notifications();
        NotificationChannel channel = manager.getNotificationChannel(CHANNEL);
        return !destroyed && notificationState != null && notificationState.optBoolean("connected")
                && trafficEnabled() && power().isInteractive()
                && manager.areNotificationsEnabled() && channel != null && channel.getImportance() != NotificationManager.IMPORTANCE_NONE;
    }

    private void restartTraffic() {
        notificationEpoch++;
        main.removeCallbacks(trafficTick);
        if (canSampleTraffic() && !sampling) main.post(trafficTick);
    }

    private void sampleTraffic() {
        if (!canSampleTraffic() || sampling) return;
        sampling = true;
        long epoch = notificationEpoch;
        long generation = notificationState.optLong("generation");
        NativeEngine.QUERIES.execute(() -> {
            JSONObject sample = null;
            try { sample = new JSONObject(NativeEngine.get(this).dispatch("{\"method\":\"engine.traffic\"}")).optJSONObject("result"); }
            catch (Exception ignored) { }
            JSONObject result = sample;
            main.post(() -> {
                sampling = false;
                JSONObject current = controller.snapshot();
                if (epoch == notificationEpoch && canSampleTraffic() && current.optBoolean("connected") && current.optLong("generation") == generation && result != null) {
                    traffic = result;
                    showNotification(false);
                }
                if (canSampleTraffic()) {
                    long delay = power().isPowerSaveMode() ? 10_000 : 2_000;
                    main.removeCallbacks(trafficTick);
                    main.postDelayed(trafficTick, delay);
                }
            });
        });
    }

    private void showNotification(boolean foreground) {
        if (notificationState == null || destroyed) return;
        JSONObject state = notificationState;
        boolean chinese = getResources().getConfiguration().getLocales().get(0).getLanguage().equals("zh");
        boolean connected = state.optBoolean("connected");
        boolean meshOnly = !connected && state.optBoolean("meshTunnel");
        String phase = state.optString("phase");
        String description;
        if (connected) description = chinese ? "VPN 已连接" : "VPN connected";
        else if (meshOnly) description = chinese ? "组网已连接" : "Mesh connected";
        else if (phase.equals("disconnecting")) description = chinese ? "正在断开 VPN…" : "Disconnecting VPN…";
        else description = chinese ? "正在连接 VPN…" : "Connecting VPN…";
        String content = meshOnly ? (chinese ? "仅接管组网流量（代理未开启）" : "Routing mesh traffic only (proxy off)") : description;
        String expanded = chinese ? "点击打开连接页" : "Tap to open Connect";
        if (connected && trafficEnabled() && traffic != null) {
            content = TrafficText.rates(chinese, traffic.optLong("down"), traffic.optLong("up"));
            expanded = content + "\n" + TrafficText.totals(chinese, traffic.optLong("downTotal"), traffic.optLong("upTotal"));
        } else if (connected && trafficEnabled() && !power().isInteractive()) {
            expanded = chinese ? "熄屏时暂停速率更新；亮屏后恢复。" : "Rate updates pause while the screen is off and resume when it wakes.";
        }
        boolean clipActive = ClipboardBridge.isActive();
        String signature = content + "\n" + expanded + "\n" + description + "\n" + meshOnly + "\n" + clipActive;
        if (!foreground && signature.equals(lastNotification)) return;
        PendingIntent open = openIntent;
        PendingIntent disconnect = disconnectIntent;
        RemoteViews compact = notificationContent(chinese, connected, meshOnly, clipActive, description, open, disconnect);
        Notification.Builder builder = new Notification.Builder(this, CHANNEL).setSmallIcon(R.drawable.notification_icon)
                .setContentTitle("Gopurr").setContentText(content).setSubText(description).setContentIntent(open)
                .setStyle(new Notification.DecoratedCustomViewStyle())
                .setCustomContentView(compact).setCustomBigContentView(compact.clone())
                .setCategory(Notification.CATEGORY_SERVICE).setWhen(notificationTime).setShowWhen(false)
                .setOngoing(true).setOnlyAlertOnce(true);
        if (Build.VERSION.SDK_INT >= 31) builder.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE);
        Notification notice = builder.build();
        if (!foreground) notifications().notify(NOTIFICATION, notice);
        else if (Build.VERSION.SDK_INT >= 34) startForeground(NOTIFICATION, notice, ServiceInfo.FOREGROUND_SERVICE_TYPE_SYSTEM_EXEMPTED);
        else startForeground(NOTIFICATION, notice);
        lastNotification = signature;
    }

    private RemoteViews notificationContent(boolean chinese, boolean connected, boolean meshOnly, boolean clipActive,
                                            String description, PendingIntent open, PendingIntent disconnect) {
        // One arrangement for every state: text on the left, actions in a
        // narrow vertical stack on the right. Live rates merge down/up
        // into the first line (hiding the up view below); other states
        // keep their two status lines.
        boolean liveRates = connected && trafficEnabled() && traffic != null;
        RemoteViews view = new RemoteViews(getPackageName(), R.layout.notification_compact);
        String down = description;
        String up = meshOnly ? (chinese ? "仅路由组网设备虚拟 IP" : "Mesh virtual IPs only") : (chinese ? "点击打开连接页" : "Tap to open Connect");
        String totals = "";
        String downDescription = down;
        String upDescription = up;
        if (liveRates) {
            long downRate = traffic.optLong("down");
            long upRate = traffic.optLong("up");
            long downTotal = traffic.optLong("downTotal");
            long upTotal = traffic.optLong("upTotal");
            down = TrafficText.downRate(chinese, downRate);
            up = TrafficText.upRate(chinese, upRate);
            totals = TrafficText.totalLine(chinese, downTotal, upTotal);
            downDescription = (chinese ? "下载 " : "Download ") + TrafficText.bytes(downRate) + "/s"
                    + (chinese ? "，累计下载 " : ", total downloaded ") + TrafficText.bytes(downTotal);
            upDescription = (chinese ? "上传 " : "Upload ") + TrafficText.bytes(upRate) + "/s"
                    + (chinese ? "，累计上传 " : ", total uploaded ") + TrafficText.bytes(upTotal);
        } else if (connected && trafficEnabled() && !getSystemService(PowerManager.class).isInteractive()) {
            up = chinese ? "熄屏暂停速率更新" : "Rate updates paused";
            upDescription = up;
        } else if (connected && trafficEnabled()) {
            // Fresh sample is still in flight (connect/wake): say so instead
            // of repeating the header status as if it were a rate.
            down = chinese ? "正在读取速率…" : "Reading rates…";
            downDescription = down;
        }
        String downText = down;
        String downTextDescription = downDescription;
        if (liveRates) {
            // The left column sits beside the app icon and the action
            // stack, so labelled rates truncate there; arrows alone fit
            // at any font scale (the totals line below carries the same
            // arrows) and the spoken description keeps the full labels.
            downText = TrafficText.rates(chinese, traffic.optLong("down"), traffic.optLong("up"));
            downTextDescription = downDescription + (chinese ? "；" : "; ") + upDescription;
        }
        view.setTextViewText(R.id.notification_down, downText);
        view.setTextViewText(R.id.notification_up, up);
        view.setViewVisibility(R.id.notification_up,
                liveRates ? android.view.View.GONE : android.view.View.VISIBLE);
        view.setTextViewText(R.id.notification_totals, totals);
        view.setViewVisibility(R.id.notification_totals,
                totals.isEmpty() ? android.view.View.GONE : android.view.View.VISIBLE);
        view.setContentDescription(R.id.notification_down, downTextDescription);
        view.setContentDescription(R.id.notification_up, upDescription);
        if (!totals.isEmpty()) {
            view.setContentDescription(R.id.notification_totals,
                    TrafficText.totals(chinese, traffic.optLong("downTotal"), traffic.optLong("upTotal")));
        }
        if (clipActive) {
            String sendLabel = chinese ? "发剪贴板" : "Send clip";
            view.setViewVisibility(R.id.notification_send_clip, android.view.View.VISIBLE);
            view.setTextViewText(R.id.notification_send_clip, sendLabel);
            view.setContentDescription(R.id.notification_send_clip, sendLabel);
            view.setOnClickPendingIntent(R.id.notification_send_clip, sendClipIntent);
        } else {
            view.setViewVisibility(R.id.notification_send_clip, android.view.View.GONE);
        }
        view.setTextViewText(R.id.notification_disconnect, meshOnly ? (chinese ? "断开组网" : "Disconnect") : (chinese ? "断开连接" : "Disconnect"));
        view.setOnClickPendingIntent(R.id.notification_body, open);
        view.setOnClickPendingIntent(R.id.notification_disconnect, disconnect);
        return view;
    }

    @Override public void onRevoke() {
        destroyed = true;
        NativeEngine.cancelPending();
        controller.revoked(this);
        super.onRevoke();
    }

    @Override public void onDestroy() {
        destroyed = true;
        notificationEpoch++;
        main.removeCallbacks(trafficTick);
        if (receiverRegistered) {
            receiverRegistered = false;
            try { unregisterReceiver(notificationChanges); } catch (IllegalArgumentException ignored) { }
        }
        if (controller != null) controller.serviceDestroyed(this);
        super.onDestroy();
    }
}
