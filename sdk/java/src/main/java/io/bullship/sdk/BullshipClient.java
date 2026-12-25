package io.bullship.sdk;

import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.ObjectMapper;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.URI;
import java.net.URLEncoder;
import java.net.MalformedURLException;
import java.net.URL;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.Base64;
import java.util.Collections;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.ScheduledFuture;
import java.util.concurrent.ThreadLocalRandom;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicReference;
import java.util.logging.Level;
import java.util.logging.Logger;

/** Threaded SSE client for Bullship's remote-evaluation stream. */
public final class BullshipClient implements AutoCloseable {
    private static final String VERSION = "0.6.0";
    private static final int MAX_EVENT_BYTES = 16 << 20;
    private static final ObjectMapper JSON =
            new ObjectMapper().enable(DeserializationFeature.FAIL_ON_TRAILING_TOKENS);
    private static final Logger LOG = Logger.getLogger(BullshipClient.class.getName());

    private final String url;
    private final String key;
    private final String env;
    private final String contextHeader;
    private final String instance = String.format("%016x", ThreadLocalRandom.current().nextLong());
    private final long reconnectMillis;
    private final long idleMillis;
    private final HttpClient http;
    private final AtomicBoolean closed = new AtomicBoolean();
    private final AtomicReference<ExperimentReporter.Snapshot> state =
            new AtomicReference<>(ExperimentReporter.Snapshot.EMPTY);
    private final ExperimentReporter reporter;
    private final AtomicReference<IOException> permanentError = new AtomicReference<>();
    private final AtomicReference<InputStream> activeBody = new AtomicReference<>();
    private final CountDownLatch ready = new CountDownLatch(1);
    private final ScheduledExecutorService watchdog = Executors.newSingleThreadScheduledExecutor(task -> {
        Thread thread = new Thread(task, "bullship-sdk-watchdog");
        thread.setDaemon(true);
        return thread;
    });
    private final Thread worker;
    private int attempt;
    private long retryAfterMillis;

    public static Builder builder(String url, String key, String env) {
        return new Builder(url, key, env);
    }

    public static final class Builder {
        private final String url;
        private final String key;
        private final String env;
        private Map<String, ?> context = Collections.emptyMap();
        private Duration reconnectMax = Duration.ofSeconds(30);
        private Duration idleTimeout = Duration.ofSeconds(50);
        private boolean experiments;

        private Builder(String url, String key, String env) {
            this.url = url;
            this.key = key;
            this.env = env;
        }

        public Builder context(Map<String, ?> context) {
            this.context = context;
            return this;
        }

        public Builder reconnectMax(Duration reconnectMax) {
            this.reconnectMax = reconnectMax;
            return this;
        }

        public Builder idleTimeout(Duration idleTimeout) {
            this.idleTimeout = idleTimeout;
            return this;
        }

        public Builder experiments(boolean experiments) {
            this.experiments = experiments;
            return this;
        }

        public BullshipClient build() {
            return new BullshipClient(url, key, env, context, reconnectMax, idleTimeout, experiments);
        }
    }

    public BullshipClient(String url, String key, String env, Map<String, ?> context) {
        this(url, key, env, context, Duration.ofSeconds(30));
    }

    public BullshipClient(String url, String key, String env, Map<String, ?> context, Duration reconnectMax) {
        this(url, key, env, context, reconnectMax, Duration.ofSeconds(50), false);
    }

    BullshipClient(String url, String key, String env, Map<String, ?> context, Duration reconnectMax,
            Duration idleTimeout, boolean experiments) {
        try {
            URI parsedUri = URI.create(url);
            URL parsed = parsedUri.toURL();
            if (!("http".equals(parsed.getProtocol()) || "https".equals(parsed.getProtocol()))) {
                throw new IllegalArgumentException("url scheme must be http or https");
            }
            if (parsedUri.getQuery() != null || parsedUri.getFragment() != null) {
                throw new IllegalArgumentException("url must not include a query or fragment");
            }
        } catch (MalformedURLException | NullPointerException e) {
            throw new IllegalArgumentException("valid http(s) url is required", e);
        }
        if (key == null || key.isBlank() || env == null || env.isBlank()) {
            throw new IllegalArgumentException("key and env are required");
        }
        this.url = url.replaceAll("/+$", "");
        this.key = key;
        this.env = env;
        this.reconnectMillis = Math.max(10, reconnectMax.toMillis());
        this.idleMillis = Math.max(100, idleTimeout.toMillis());
        try {
            byte[] contextJson = JSON.writeValueAsBytes(context == null ? Collections.emptyMap() : context);
            if (contextJson.length > 8 << 10) {
                throw new IllegalArgumentException("context exceeds the 8 KiB limit");
            }
            this.contextHeader = Base64.getEncoder().encodeToString(contextJson);
        } catch (IOException e) {
            throw new IllegalArgumentException("context must be JSON serializable", e);
        }
        this.http = HttpClient.newBuilder()
                .connectTimeout(Duration.ofSeconds(10))
                .followRedirects(HttpClient.Redirect.NEVER)
                .build();
        this.reporter = experiments ? new ExperimentReporter(http, this.url, identified(), state) : null;
        this.worker = new Thread(this::run, "bullship-sdk");
        this.worker.setDaemon(true);
        this.worker.start();
    }

    public void ready(Duration timeout) throws IOException, InterruptedException {
        if (!ready.await(timeout.toMillis(), TimeUnit.MILLISECONDS)) {
            throw new IllegalStateException("bullship: not ready before timeout");
        }
        IOException error = permanentError.get();
        if (error != null) throw error;
    }

    public boolean isEnabled(String flag) {
        return Boolean.TRUE.equals(read(flag).values.get(flag));
    }

    @SuppressWarnings("unchecked")
    public <T> T getValue(String flag, T fallback) {
        Map<String, Object> snapshot = read(flag).values;
        return snapshot.containsKey(flag) ? (T) snapshot.get(flag) : fallback;
    }

    public void track(String metric) {
        track(metric, 1);
    }

    public void track(String metric, double value) {
        if (reporter != null) reporter.track(metric, value);
    }

    @Override
    public void close() {
        if (reporter != null) reporter.stop();
        if (closed.compareAndSet(false, true)) stopStream();
        if (reporter != null) reporter.join();
    }

    private ExperimentReporter.Snapshot read(String flag) {
        return reporter == null ? state.get() : reporter.expose(flag);
    }

    private HttpRequest.Builder identified() {
        return HttpRequest.newBuilder()
                .header("Authorization", "Bearer " + key)
                .header("User-Agent", "bullship-java/" + VERSION)
                .header("X-Bullship-Instance", instance);
    }

    private void stopStream() {
        InputStream body = activeBody.getAndSet(null);
        if (body != null) {
            try { body.close(); } catch (IOException ignored) { }
        }
        worker.interrupt();
        watchdog.shutdownNow();
        try { worker.join(2_000); } catch (InterruptedException e) { Thread.currentThread().interrupt(); }
    }

    private void run() {
        String path = "/api/environments/" + URLEncoder.encode(env, StandardCharsets.UTF_8).replace("+", "%20") + "/stream";
        while (!closed.get()) {
            try {
                HttpRequest.Builder stream = identified().uri(URI.create(url + path))
                        .header("Accept", "text/event-stream")
                        .header("Bullship-Context", contextHeader);
                if (reporter != null) stream.header("Bullship-Experiments", "1");
                HttpRequest request = stream.GET().build();
                HttpResponse<InputStream> response = send(request);
                if (response.statusCode() == 401 || response.statusCode() == 403) {
                    permanentError.set(new IOException("bullship: stream returned " + response.statusCode()));
                    ready.countDown();
                    return;
                }
                if (response.statusCode() != 200) {
                    response.body().close();
                    retryAfterMillis = retryAfter(response);
                    throw new IOException("bullship: stream returned " + response.statusCode());
                }
                InputStream body = response.body();
                activeBody.set(body);
                consume(body);
                activeBody.compareAndSet(body, null);
                if (closed.get()) return;
            } catch (InterruptedException e) {
                if (closed.get()) return;
                Thread.currentThread().interrupt();
            } catch (IOException | RuntimeException error) {
                if (closed.get()) return;
                LOG.log(Level.WARNING, "Bullship stream reconnecting: " + error.getMessage(), error);
            }
            long ceiling = Math.min(reconnectMillis, 1000L << Math.min(attempt++, 16));
            long wait = retryAfterMillis + (long) (Math.random() * ceiling);
            retryAfterMillis = 0;
            try { Thread.sleep(wait); }
            catch (InterruptedException e) { if (closed.get()) return; }
        }
    }

    private long retryAfter(HttpResponse<?> response) {
        String seconds = response.headers().firstValue("Retry-After").orElse("").trim();
        return seconds.matches("\\d{1,9}") ? Math.min(Long.parseLong(seconds) * 1000, reconnectMillis) : 0;
    }

    private HttpResponse<InputStream> send(HttpRequest request) throws IOException, InterruptedException {
        CompletableFuture<HttpResponse<InputStream>> pending =
                http.sendAsync(request, HttpResponse.BodyHandlers.ofInputStream());
        try {
            return pending.get(idleMillis, TimeUnit.MILLISECONDS);
        } catch (ExecutionException e) {
            throw new IOException("bullship: request failed: " + e.getCause(), e.getCause());
        } catch (TimeoutException e) {
            throw new IOException("bullship: no response within " + idleMillis + " ms", e);
        } finally {
            pending.cancel(true);
        }
    }

    private void consume(InputStream body) throws IOException {
        String event = "";
        StringBuilder data = new StringBuilder();
        ByteArrayOutputStream line = new ByteArrayOutputStream();
        int size = 0;
        Map<String, ExperimentReporter.Assignment> staged = Collections.emptyMap();
        AtomicReference<ScheduledFuture<?>> idle = new AtomicReference<>();
        Runnable resetIdle = () -> {
            if (closed.get()) return;
            try {
                ScheduledFuture<?> previous = idle.getAndSet(watchdog.schedule(() -> {
                    LOG.warning("Bullship stream idle; closing it to reconnect");
                    closeQuietly(body);
                }, idleMillis, TimeUnit.MILLISECONDS));
                if (previous != null) previous.cancel(false);
            } catch (java.util.concurrent.RejectedExecutionException ignored) {
                if (!closed.get()) throw ignored;
            }
        };
        resetIdle.run();
        try (body) {
            byte[] chunk = new byte[64 << 10];
            int count;
            while (!closed.get() && (count = body.read(chunk)) >= 0) {
                resetIdle.run();
                int start = 0;
                for (int i = 0; i < count; i++) {
                    if (chunk[i] != '\n') continue;
                    line.write(chunk, start, i - start);
                    size += i + 1 - start;
                    start = i + 1;
                    checkSize(size);
                    String text = line.toString(StandardCharsets.UTF_8);
                    line.reset();
                    if (text.endsWith("\r")) text = text.substring(0, text.length() - 1);
                    if (text.isEmpty()) {
                        if ("flags".equals(event) && data.length() > 0) {
                            apply(data.toString(), staged);
                            staged = Collections.emptyMap();
                        } else if (reporter != null && "experiments".equals(event) && data.length() > 0) {
                            staged = assignments(data.toString());
                        }
                        event = "";
                        data.setLength(0);
                        size = 0;
                    } else if (text.startsWith("event:")) {
                        event = text.substring(6).trim();
                    } else if (text.startsWith("data:")) {
                        if (data.length() > 0) data.append('\n');
                        data.append(text, text.startsWith("data: ") ? 6 : 5, text.length());
                    }
                }
                line.write(chunk, start, count - start);
                size += count - start;
                checkSize(size);
            }
        } finally {
            ScheduledFuture<?> task = idle.getAndSet(null);
            if (task != null) task.cancel(false);
        }
    }

    private static void checkSize(int size) throws IOException {
        if (size > MAX_EVENT_BYTES) throw new IOException("bullship: SSE event exceeds size limit");
    }

    private static Map<String, ExperimentReporter.Assignment> assignments(String json) throws IOException {
        Map<String, ExperimentReporter.Assignment> assignments =
                JSON.readValue(json, new TypeReference<Map<String, ExperimentReporter.Assignment>>() {});
        if (assignments == null || assignments.containsValue(null)) {
            throw new IOException("bullship: experiments event must map flags to assignments");
        }
        return assignments;
    }

    private void apply(String json, Map<String, ExperimentReporter.Assignment> assignments) throws IOException {
        Map<String, Object> snapshot = JSON.readValue(json, new TypeReference<Map<String, Object>>() {});
        if (snapshot == null) throw new IOException("bullship: flags event must be a JSON object");
        ExperimentReporter.Snapshot next = new ExperimentReporter.Snapshot(snapshot, assignments);
        if (reporter == null) state.set(next);
        else reporter.publish(next);
        attempt = 0;
        ready.countDown();
    }

    private static void closeQuietly(InputStream stream) {
        try { stream.close(); } catch (IOException ignored) { }
    }
}
