package io.github.gopurr.nativeapp;

/** Runnable on the host JVM, without Android stubs or a device. */
public final class VpnTileStateTest {
    public static void main(String[] args) {
        phasesMapToKinds();
        meshTunnelOnlyShowsAsMeshDirect();
        clickDisconnectsOnlyWhileWanted();
        System.out.println("VpnTileState: 3 tile-state regressions passed");
    }

    private static void phasesMapToKinds() {
        require(VpnTileState.of(SessionMachine.Phase.CONNECTED, false) == VpnTileState.Kind.CONNECTED,
                "Connected stays connected without a mesh tunnel");
        require(VpnTileState.of(SessionMachine.Phase.CONNECTED, true) == VpnTileState.Kind.CONNECTED,
                "Proxy connection takes precedence over the mesh tunnel");
        require(VpnTileState.of(SessionMachine.Phase.CONNECTING, false) == VpnTileState.Kind.CONNECTING,
                "Connecting phase");
        require(VpnTileState.of(SessionMachine.Phase.AWAITING_PERMISSION, false) == VpnTileState.Kind.AWAITING_PERMISSION,
                "Awaiting permission phase");
        require(VpnTileState.of(SessionMachine.Phase.DISCONNECTING, false) == VpnTileState.Kind.DISCONNECTING,
                "Disconnecting phase");
        require(VpnTileState.of(SessionMachine.Phase.IDLE, false) == VpnTileState.Kind.OFF, "Idle without mesh is off");
        require(VpnTileState.of(SessionMachine.Phase.FAILED, false) == VpnTileState.Kind.OFF, "Failed without mesh is off");
        require(VpnTileState.of(null, false) == VpnTileState.Kind.OFF, "Unknown phase without mesh is off");
    }

    private static void meshTunnelOnlyShowsAsMeshDirect() {
        require(VpnTileState.of(SessionMachine.Phase.IDLE, true) == VpnTileState.Kind.MESH_ONLY,
                "Idle with only the mesh tunnel is mesh-direct");
        require(VpnTileState.of(SessionMachine.Phase.FAILED, true) == VpnTileState.Kind.MESH_ONLY,
                "Failed proxy attempt keeps the mesh-direct indication");
        require(VpnTileState.of(null, true) == VpnTileState.Kind.MESH_ONLY, "Unknown phase with mesh tunnel");
    }

    private static void clickDisconnectsOnlyWhileWanted() {
        require(VpnTileState.disconnectsOnClick(VpnTileState.Kind.CONNECTED), "Tap disconnects when connected");
        require(VpnTileState.disconnectsOnClick(VpnTileState.Kind.CONNECTING), "Tap cancels while connecting");
        require(VpnTileState.disconnectsOnClick(VpnTileState.Kind.AWAITING_PERMISSION), "Tap cancels while awaiting permission");
        require(!VpnTileState.disconnectsOnClick(VpnTileState.Kind.DISCONNECTING), "Tap is ignored while disconnecting");
        require(!VpnTileState.disconnectsOnClick(VpnTileState.Kind.OFF), "Tap connects when off");
        require(!VpnTileState.disconnectsOnClick(VpnTileState.Kind.MESH_ONLY), "Tap connects the proxy over the mesh tunnel");
    }

    private static void require(boolean condition, String message) {
        if (!condition) throw new AssertionError(message);
    }
}
