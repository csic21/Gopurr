package io.github.gopurr.nativeapp;

import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;

public final class NativeCallLaneTest {
    public static void main(String[] args) throws Exception {
        for (String method : new String[]{
                "engine.status", "engine.traffic", "mesh.status", "clipboard.status",
                "profiles.list", "proxies.groups"}) {
            require(NativeCallLane.forMethod(method) == NativeCallLane.Kind.QUERY,
                    method + " must stay on the query lane");
        }
        require(NativeCallLane.forMethod("proxies.delay") == NativeCallLane.Kind.DELAY,
                "latency tests must use the delay lane");
        require(NativeCallLane.forMethod("proxies.select") == NativeCallLane.Kind.WORKER,
                "node selection must stay on the interactive lane");
        require(NativeCallLane.forMethod(null) == NativeCallLane.Kind.WORKER,
                "missing methods must use the interactive lane");

        ExecutorService queries = Executors.newSingleThreadExecutor();
        ExecutorService delays = Executors.newFixedThreadPool(6);
        ExecutorService workers = Executors.newFixedThreadPool(3);
        try {
            require(NativeCallLane.executorFor("proxies.delay", queries, delays, workers) == delays,
                    "delay tests must be dispatched to the delay executor");
            require(NativeCallLane.executorFor("proxies.select", queries, delays, workers) == workers,
                    "node selection must not queue behind delay tests");
            require(NativeCallLane.executorFor("proxies.groups", queries, delays, workers) == queries,
                    "group queries must use the query executor");
            CountDownLatch started = new CountDownLatch(6);
            CountDownLatch release = new CountDownLatch(1);
            try {
                for (int i = 0; i < 6; i++) {
                    delays.execute(() -> {
                        started.countDown();
                        try {
                            release.await();
                        } catch (InterruptedException ignored) {
                            Thread.currentThread().interrupt();
                        }
                    });
                }
                require(started.await(2, TimeUnit.SECONDS), "delay pool did not accept six probes");
                ExecutorService selectExecutor = NativeCallLane.executorFor(
                        "proxies.select", queries, delays, workers);
                Future<Boolean> selected = selectExecutor.submit(() -> true);
                require(selected.get(2, TimeUnit.SECONDS),
                        "node selection queued behind a full delay pool");
            } finally {
                release.countDown();
            }
        } finally {
            queries.shutdownNow();
            delays.shutdownNow();
            workers.shutdownNow();
        }
        System.out.println("NativeCallLane: dispatch lanes passed");
    }

    private static void require(boolean value, String message) {
        if (!value) throw new AssertionError(message);
    }
}
