package io.bullship.sdk;

import com.fasterxml.jackson.annotation.JsonCreator;
import com.fasterxml.jackson.annotation.JsonIgnoreProperties;
import com.fasterxml.jackson.annotation.JsonProperty;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;

import java.io.IOException;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Deque;
import java.util.Iterator;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionException;
import java.util.concurrent.ThreadLocalRandom;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;
import java.util.logging.Level;
import java.util.logging.Logger;
import java.util.stream.Collectors;

final class ExperimentReporter {
    private static final String PATH = "/api/experiment-events";
    private static final long INTERVAL_NANOS = TimeUnit.SECONDS.toNanos(10);
    private static final long REQUEST_NANOS = TimeUnit.SECONDS.toNanos(10);
    private static final long CLOSE_NANOS = TimeUnit.SECONDS.toNanos(5);
    private static final long MAX_BATCH_AGE_NANOS = TimeUnit.MINUTES.toNanos(30);
    private static final long DROP_REPORT_NANOS = TimeUnit.MINUTES.toNanos(1);
    private static final int BATCH = 500;
    private static final int MAX_QUEUED = 10_000;
    private static final int MAX_SEEN = 10_000;
    private static final int MAX_UNIT_BYTES = 128;
    private static final double MAX_VALUE = 1e12;
    private static final ObjectMapper JSON = new ObjectMapper();
    private static final Logger LOG = Logger.getLogger(BullshipClient.class.getName());

    @JsonIgnoreProperties(ignoreUnknown = true)
    static final class Assignment {
        private final String experiment;
        private final String unit;
        private final int variant;
        private final List<String> metrics;

        @JsonCreator
        Assignment(@JsonProperty("experiment") String experiment, @JsonProperty("unit") String unit,
                @JsonProperty("variant") Integer variant, @JsonProperty("metrics") List<String> metrics) {
            this.experiment = Objects.requireNonNull(experiment);
            this.unit = Objects.requireNonNull(unit);
            this.variant = Objects.requireNonNull(variant);
            this.metrics = Objects.requireNonNull(metrics);
        }
    }

    static final class Snapshot {
        static final Snapshot EMPTY = new Snapshot(Collections.emptyMap(), Collections.emptyMap());

        final Map<String, Object> values;
        private final Map<String, Assignment> assignments;

        Snapshot(Map<String, Object> values, Map<String, Assignment> assignments) {
            this.values = Collections.unmodifiableMap(values);
            this.assignments = assignments;
        }

        private Set<String> experiments() {
            return assignments.values().stream().map(a -> a.experiment).collect(Collectors.toSet());
        }
    }

    private final Object lock = new Object();
    private final HttpClient http;
    private final HttpRequest.Builder request;
    private final AtomicReference<Snapshot> state;
    private final Set<List<String>> seen = new LinkedHashSet<>();
    private final Deque<ObjectNode> exposures = new ArrayDeque<>();
    private final Deque<ObjectNode> values = new ArrayDeque<>();
    private final Thread thread;
    private boolean stopping;
    private long closeBy;
    private int dropped;
    private long dropReported = System.nanoTime() - DROP_REPORT_NANOS;
    private byte[] unsent;
    private long unsentSince;

    ExperimentReporter(HttpClient http, String url, HttpRequest.Builder identified, AtomicReference<Snapshot> state) {
        this.http = http;
        this.request = identified.uri(URI.create(url + PATH))
                .header("Content-Type", "application/json")
                .timeout(Duration.ofNanos(REQUEST_NANOS));
        this.state = state;
        this.thread = new Thread(this::run, "bullship-sdk-experiments");
        thread.setDaemon(true);
        thread.start();
    }

    void publish(Snapshot next) {
        synchronized (lock) {
            if (!next.experiments().containsAll(state.get().experiments())) seen.clear();
            state.set(next);
        }
    }

    Snapshot expose(String flag) {
        synchronized (lock) {
            Snapshot snapshot = state.get();
            Assignment assignment = snapshot.assignments.get(flag);
            if (assignment == null || stopping) return snapshot;
            List<String> pair = List.of(assignment.experiment, assignment.unit);
            if (seen.contains(pair) || !fits(assignment.unit)) return snapshot;
            if (seen.size() >= MAX_SEEN) {
                Iterator<List<String>> oldest = seen.iterator();
                oldest.next();
                oldest.remove();
            }
            seen.add(pair);
            exposures.add(JSON.createObjectNode()
                    .put("experiment", assignment.experiment)
                    .put("unit", assignment.unit)
                    .put("variant", assignment.variant)
                    .put("at", System.currentTimeMillis()));
            wakeWhenFull();
            return snapshot;
        }
    }

    void track(String metric, double value) {
        if (!(Math.abs(value) <= MAX_VALUE)) return;
        synchronized (lock) {
            if (stopping) return;
            for (Assignment assignment : state.get().assignments.values()) {
                if (!assignment.metrics.contains(metric) || !fits(assignment.unit)) continue;
                values.add(JSON.createObjectNode()
                        .put("experiment", assignment.experiment)
                        .put("metric", metric)
                        .put("unit", assignment.unit)
                        .put("value", value)
                        .put("at", System.currentTimeMillis()));
                wakeWhenFull();
            }
        }
    }

    void stop() {
        synchronized (lock) {
            if (stopping) return;
            stopping = true;
            closeBy = System.nanoTime() + CLOSE_NANOS;
            lock.notifyAll();
        }
    }

    void join() {
        if (Thread.currentThread() == thread) return;
        long end;
        synchronized (lock) {
            end = closeBy;
        }
        boolean interrupted = false;
        for (long left = end - System.nanoTime(); left > 0 && thread.isAlive(); left = end - System.nanoTime()) {
            try {
                TimeUnit.NANOSECONDS.timedJoin(thread, left);
            } catch (InterruptedException e) {
                interrupted = true;
            }
        }
        if (interrupted) Thread.currentThread().interrupt();
    }

    private boolean fits(String unit) {
        if (unit.getBytes(StandardCharsets.UTF_8).length > MAX_UNIT_BYTES) return false;
        if (exposures.size() + values.size() < MAX_QUEUED) return true;
        dropped++;
        return false;
    }

    private void wakeWhenFull() {
        if (exposures.size() + values.size() == BATCH) lock.notifyAll();
    }

    private void await(long nanos) {
        try {
            TimeUnit.NANOSECONDS.timedWait(lock, nanos);
        } catch (InterruptedException e) {
            LOG.log(Level.FINE, "Bullship experiment reporter interrupted", e);
        }
    }

    private void run() {
        long tick = System.nanoTime() + INTERVAL_NANOS;
        boolean last = false;
        while (!last) {
            synchronized (lock) {
                while (!stopping && (unsent != null || exposures.size() + values.size() < BATCH)
                        && tick - System.nanoTime() > 0) {
                    await(tick - System.nanoTime());
                }
                last = stopping;
            }
            if (tick - System.nanoTime() <= 0) tick = System.nanoTime() + INTERVAL_NANOS;
            reportDropped();
            flush();
        }
    }

    private void reportDropped() {
        int count;
        synchronized (lock) {
            if (dropped == 0 || System.nanoTime() - dropReported < DROP_REPORT_NANOS) return;
            count = dropped;
            dropped = 0;
            dropReported = System.nanoTime();
        }
        LOG.warning("Bullship dropped " + count + " experiment events, because the queue is full");
    }

    private void flush() {
        while (take()) {
            CompletableFuture<HttpResponse<Void>> pending = http.sendAsync(
                    request.POST(HttpRequest.BodyPublishers.ofByteArray(unsent)).build(),
                    HttpResponse.BodyHandlers.discarding());
            if (!answered(pending)) return;
            int status = 0;
            Throwable failure = null;
            try {
                status = pending.join().statusCode();
            } catch (CompletionException e) {
                failure = e.getCause();
            }
            boolean sent = status >= 200 && status < 300;
            boolean refused = status >= 400 && status < 500 && status != 408 && status != 429;
            if (sent || refused || System.nanoTime() - unsentSince > MAX_BATCH_AGE_NANOS) {
                synchronized (lock) {
                    unsent = null;
                }
            }
            if (!sent) {
                LOG.log(Level.WARNING, "Bullship experiment events failed"
                        + (failure == null ? " with status " + status : ": " + failure), failure);
                return;
            }
        }
    }

    private boolean answered(CompletableFuture<HttpResponse<Void>> pending) {
        long requestBy = System.nanoTime() + REQUEST_NANOS;
        pending.whenComplete((response, failure) -> {
            synchronized (lock) {
                lock.notifyAll();
            }
        });
        synchronized (lock) {
            while (!pending.isDone()) {
                long now = System.nanoTime();
                long left = stopping ? Math.min(requestBy - now, closeBy - now) : requestBy - now;
                if (left <= 0) break;
                await(left);
            }
        }
        if (pending.isDone()) return true;
        pending.cancel(true);
        LOG.warning("Bullship experiment events got no response in time");
        return false;
    }

    private static List<ObjectNode> drain(Deque<ObjectNode> queue, int limit) {
        List<ObjectNode> events = new ArrayList<>();
        while (events.size() < limit && !queue.isEmpty()) events.add(queue.remove());
        return events;
    }

    private boolean take() {
        synchronized (lock) {
            if (stopping && closeBy - System.nanoTime() <= 0) return false;
            if (unsent != null) return true;
            if (exposures.isEmpty() && values.isEmpty()) return false;
            ObjectNode batch = JSON.createObjectNode().put("id", String.format("%016x%016x",
                    ThreadLocalRandom.current().nextLong(), ThreadLocalRandom.current().nextLong()));
            List<ObjectNode> first = drain(exposures, BATCH);
            batch.putArray("exposures").addAll(first);
            batch.putArray("values").addAll(drain(values, BATCH - first.size()));
            unsent = batch.toString().getBytes(StandardCharsets.UTF_8);
            unsentSince = System.nanoTime();
            return true;
        }
    }
}
