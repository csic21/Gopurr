package io.github.gopurr.nativeapp;

/** Display state of the VPN quick-settings tile, derived from the session snapshot. */
public final class VpnTileState {
    public enum Kind { OFF, CONNECTED, CONNECTING, AWAITING_PERMISSION, DISCONNECTING, MESH_ONLY }

    private VpnTileState() { }

    public static Kind of(SessionMachine.Phase phase, boolean meshTunnel) {
        if (phase == null) return meshTunnel ? Kind.MESH_ONLY : Kind.OFF;
        switch (phase) {
            case CONNECTED: return Kind.CONNECTED;
            case CONNECTING: return Kind.CONNECTING;
            case AWAITING_PERMISSION: return Kind.AWAITING_PERMISSION;
            case DISCONNECTING: return Kind.DISCONNECTING;
            default: return meshTunnel ? Kind.MESH_ONLY : Kind.OFF; // IDLE, FAILED
        }
    }

    /** A tap disconnects while a connection is wanted or established; DISCONNECTING is busy. */
    public static boolean disconnectsOnClick(Kind kind) {
        return kind == Kind.CONNECTED || kind == Kind.CONNECTING || kind == Kind.AWAITING_PERMISSION;
    }
}
