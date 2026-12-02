package io.github.gopurr.nativeapp;

/**
 * Pure-Java tests for NetworkTracker transition & Wi-Fi/cellular race handling.
 */
public final class NetworkTrackerTest {
    public static void main(String[] args) {
        testInitialOnAvailableDoesNotForceRebind();
        testWifiToCellularRaceIgnoresStaleOnLost();
        testActiveNetworkLossAndRecoveryPromotesRebind();
        testLinkPropertiesChangeDedupeAndDetection();
        testResetClearsInitialState();
    }

    private static void testInitialOnAvailableDoesNotForceRebind() {
        NetworkTracker tracker = new NetworkTracker();
        NetworkTracker.Transition t = tracker.onAvailable("wifi-1", "wlan0", "192.168.1.1", "wlan0|192.168.1.1|192.168.1.20/24");
        assertTrue(t.updateUnderlying, "initial onAvailable must update underlying network");
        assertEquals("wifi-1", t.underlyingNetwork, "underlyingNetwork");
        assertTrue(t.notifyEngine, "initial onAvailable should refresh netmon hints");
        assertFalse(t.forceRebind, "initial onAvailable must not force duplicate rebind");
        assertEquals("network_available", t.reason, "reason");
        assertEquals("wlan0", t.interfaceName, "interfaceName");
        assertEquals("192.168.1.1", t.gateway, "gateway");
    }

    private static void testWifiToCellularRaceIgnoresStaleOnLost() {
        NetworkTracker tracker = new NetworkTracker();
        tracker.onAvailable("wifi-1", "wlan0", "192.168.1.1", "sig-wifi");

        // Cellular becomes default before Wi-Fi reports onLost.
        NetworkTracker.Transition switchToCell = tracker.onAvailable("cell-2", "rmnet0", "10.0.0.1", "sig-cell");
        assertTrue(switchToCell.updateUnderlying, "switch must update underlying network");
        assertEquals("cell-2", switchToCell.underlyingNetwork, "new underlyingNetwork");
        assertTrue(switchToCell.notifyEngine && switchToCell.forceRebind, "switch must forceRebind");

        // Stale onLost for wifi-1 must be a complete no-op.
        NetworkTracker.Transition staleLoss = tracker.onLost("wifi-1");
        assertFalse(staleLoss.updateUnderlying, "stale onLost must NOT clear setUnderlyingNetworks");
        assertFalse(staleLoss.notifyEngine, "stale onLost must NOT notify network_lost");

        // Stale link properties update for wifi-1 must also be ignored.
        NetworkTracker.Transition staleLink = tracker.onLinkPropertiesChanged("wifi-1", "wlan0", "192.168.1.2", "sig-wifi-2");
        assertFalse(staleLink.notifyEngine, "stale onLinkPropertiesChanged must be ignored");
    }

    private static void testActiveNetworkLossAndRecoveryPromotesRebind() {
        NetworkTracker tracker = new NetworkTracker();
        tracker.onAvailable("wifi-1", "wlan0", "192.168.1.1", "sig-wifi");

        NetworkTracker.Transition lost = tracker.onLost("wifi-1");
        assertTrue(lost.updateUnderlying, "active loss must clear underlying network");
        assertTrue(lost.underlyingNetwork == null, "underlyingNetwork must be null on loss");
        assertTrue(lost.notifyEngine, "active loss must notify engine");
        assertFalse(lost.forceRebind, "network_lost does not forceRebind");
        assertEquals("network_lost", lost.reason, "reason");

        // Even if the same network handle comes back with identical fields after loss, forceRebind must be true.
        NetworkTracker.Transition recovered = tracker.onAvailable("wifi-1", "wlan0", "192.168.1.1", "sig-wifi");
        assertTrue(recovered.updateUnderlying, "recovery updates underlying network");
        assertTrue(recovered.notifyEngine && recovered.forceRebind, "recovery after loss must forceRebind");
    }

    private static void testLinkPropertiesChangeDedupeAndDetection() {
        NetworkTracker tracker = new NetworkTracker();
        tracker.onAvailable("wifi-1", "wlan0", "192.168.1.1", "sig-1");

        NetworkTracker.Transition same = tracker.onLinkPropertiesChanged("wifi-1", "wlan0", "192.168.1.1", "sig-1");
        assertFalse(same.notifyEngine, "identical link properties must be deduplicated");

        NetworkTracker.Transition changed = tracker.onLinkPropertiesChanged("wifi-1", "wlan0", "192.168.2.1", "sig-2");
        assertTrue(changed.notifyEngine && changed.forceRebind, "changed gateway/addresses must forceRebind");
        assertEquals("link_changed", changed.reason, "reason");
        assertEquals("192.168.2.1", changed.gateway, "gateway");
    }

    private static void testResetClearsInitialState() {
        NetworkTracker tracker = new NetworkTracker();
        tracker.onAvailable("wifi-1", "wlan0", "192.168.1.1", "sig-1");
        tracker.reset();
        NetworkTracker.Transition next = tracker.onAvailable("wifi-2", "wlan0", "192.168.1.1", "sig-1");
        assertFalse(next.forceRebind, "after reset, first onAvailable must not forceRebind");
    }

    private static void assertTrue(boolean cond, String message) {
        if (!cond) throw new AssertionError(message);
    }

    private static void assertFalse(boolean cond, String message) {
        if (cond) throw new AssertionError(message);
    }

    private static void assertEquals(Object expected, Object actual, String message) {
        if (expected == null ? actual != null : !expected.equals(actual)) {
            throw new AssertionError(message + ": expected=" + expected + " actual=" + actual);
        }
    }
}
