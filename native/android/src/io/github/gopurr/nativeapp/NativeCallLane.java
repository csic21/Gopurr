package io.github.gopurr.nativeapp;

import java.util.concurrent.ExecutorService;

/** Keeps long latency probes off the interactive native-call pool. */
public final class NativeCallLane {
    public enum Kind { QUERY, DELAY, WORKER }

    private NativeCallLane() { }

    public static Kind forMethod(String method) {
        if (method == null) return Kind.WORKER;
        if ("proxies.delay".equals(method)) return Kind.DELAY;
        if (method.equals("engine.status") || method.equals("engine.traffic") || method.equals("mesh.status")
                || method.equals("clipboard.status") || method.endsWith(".list") || method.endsWith(".get")
                || method.equals("proxies.groups")) return Kind.QUERY;
        return Kind.WORKER;
    }

    public static ExecutorService executorFor(
            String method,
            ExecutorService queries,
            ExecutorService delays,
            ExecutorService workers) {
        switch (forMethod(method)) {
            case QUERY: return queries;
            case DELAY: return delays;
            default: return workers;
        }
    }
}
