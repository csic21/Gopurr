package io.github.gopurr.nativeapp;

import java.io.IOException;
import java.net.ConnectException;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.Proxy;
import java.net.UnknownHostException;

/** Resolves the running local mihomo HTTP proxy for in-app Android update requests. */
final class UpdateProxy {
    // Android resolves getLoopbackAddress() to ::1, but mihomo binds only
    // 127.0.0.1. A refused IPv6 connect used to fall back to direct, and this
    // process is excluded from its own VPN, so that retry never entered the tunnel.
    private static final InetAddress IPV4_LOOPBACK = ipv4Loopback();

    private UpdateProxy() { }

    static Proxy localProxy(boolean running, int mixedPort) {
        if (!running || mixedPort < 1 || mixedPort > 65535) return null;
        return new Proxy(Proxy.Type.HTTP, new InetSocketAddress(IPV4_LOOPBACK, mixedPort));
    }

    private static InetAddress ipv4Loopback() {
        try {
            return InetAddress.getByAddress(new byte[] {127, 0, 0, 1});
        } catch (UnknownHostException impossible) {
            throw new IllegalStateException(impossible);
        }
    }

    static boolean shouldFallbackToDirect(Proxy proxy, IOException failure) {
        if (proxy == null || proxy.type() == Proxy.Type.DIRECT || failure == null) return false;
        Throwable current = failure;
        for (int depth = 0; depth < 8 && current != null; depth++) {
            if (current instanceof ConnectException) return true;
            Throwable next = current.getCause();
            if (next == current) break;
            current = next;
        }
        return false;
    }
}
