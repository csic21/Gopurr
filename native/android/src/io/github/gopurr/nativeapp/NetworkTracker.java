package io.github.gopurr.nativeapp;

import java.util.Objects;

/**
 * Tracks the active default underlying network across Android ConnectivityManager
 * callbacks so transient Wi-Fi/cellular handoff races (onAvailable(new) before
 * onLost(old)) never clear setUnderlyingNetworks or drop mesh updates.
 */
final class NetworkTracker {
    static final class Transition {
        final boolean updateUnderlying;
        final Object underlyingNetwork;
        final boolean notifyEngine;
        final boolean forceRebind;
        final String reason;
        final String interfaceName;
        final String gateway;

        Transition(boolean updateUnderlying, Object underlyingNetwork,
                   boolean notifyEngine, boolean forceRebind,
                   String reason, String interfaceName, String gateway) {
            this.updateUnderlying = updateUnderlying;
            this.underlyingNetwork = underlyingNetwork;
            this.notifyEngine = notifyEngine;
            this.forceRebind = forceRebind;
            this.reason = reason;
            this.interfaceName = interfaceName;
            this.gateway = gateway;
        }
    }

    private static final Transition NOOP = new Transition(false, null, false, false, "", "", "");

    private Object activeNetwork;
    private String interfaceName = "";
    private String gateway = "";
    private String linkSignature = "";
    private boolean hasInitial;
    private boolean sawLoss;

    synchronized Transition onAvailable(Object network, String ifName, String gw, String signature) {
        if (network == null) {
            return NOOP;
        }
        String nextIf = nonNull(ifName);
        String nextGw = nonNull(gw);
        String nextSig = nonNull(signature);
        boolean sameNetwork = Objects.equals(activeNetwork, network);
        boolean linkChanged = !nextIf.equals(interfaceName) || !nextGw.equals(gateway) || !nextSig.equals(linkSignature);
        activeNetwork = network;
        interfaceName = nextIf;
        gateway = nextGw;
        linkSignature = nextSig;

        if (!hasInitial) {
            hasInitial = true;
            sawLoss = false;
            // First registration right after startTunnel already notified vpn_changed;
            // still refresh netmon hints without forcing a duplicate reconnect.
            return new Transition(true, network, true, false, "network_available", nextIf, nextGw);
        }
        boolean shouldRebind = !sameNetwork || linkChanged || sawLoss;
        sawLoss = false;
        return new Transition(true, network, shouldRebind, shouldRebind, "network_available", nextIf, nextGw);
    }

    synchronized Transition onLinkPropertiesChanged(Object network, String ifName, String gw, String signature) {
        if (network == null || !Objects.equals(activeNetwork, network)) {
            return NOOP;
        }
        String nextIf = nonNull(ifName);
        String nextGw = nonNull(gw);
        String nextSig = nonNull(signature);
        if (nextIf.equals(interfaceName) && nextGw.equals(gateway) && nextSig.equals(linkSignature)) {
            return NOOP;
        }
        interfaceName = nextIf;
        gateway = nextGw;
        linkSignature = nextSig;
        return new Transition(false, null, true, true, "link_changed", nextIf, nextGw);
    }

    synchronized Transition onLost(Object network) {
        if (network == null || !Objects.equals(activeNetwork, network)) {
            return NOOP;
        }
        activeNetwork = null;
        interfaceName = "";
        gateway = "";
        linkSignature = "";
        sawLoss = true;
        return new Transition(true, null, true, false, "network_lost", "", "");
    }

    synchronized void reset() {
        activeNetwork = null;
        interfaceName = "";
        gateway = "";
        linkSignature = "";
        hasInitial = false;
        sawLoss = false;
    }

    private static String nonNull(String value) {
        return value == null ? "" : value;
    }
}
