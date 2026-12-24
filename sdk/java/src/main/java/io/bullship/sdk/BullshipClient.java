package io.bullship.sdk;

import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.ObjectMapper;

import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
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
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicReference;
import java.util.logging.Level;
import java.util.logging.Logger;

/** Threaded SSE client for Bullship's remote-evaluation stream. */
public final class BullshipClient implements AutoCloseable {
    private static final int MAX_EVENT_CHARS = 16 << 20;
    private static final ObjectMapper JSON = new ObjectMapper();
    private static final Logger LOG = Logger.getLogger(BullshipClient.class.getName());

    private final String url;
    private final String key;
    private final String env;
    private final String contextHeader;
    private final long reconnectMillis;
    private final long idleMillis;
    private final HttpClient http;
    private final AtomicBoolean closed = new AtomicBoolean();
    private final AtomicReference<Map<String, Object>> values =
            new AtomicReference<>(Collections.emptyMap());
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

    public BullshipClient(String url, String key, String env, Map<String, ?> context) {
        this(url, key, env, context, Duration.ofSeconds(30));
    }

    public BullshipClient(String url, String key, String env, Map<String, ?> context, Duration reconnectMax) {
        this(url, key, env, context, reconnectMax, Duration.ofSeconds(50));
    }

    BullshipClient(String url, String key, String env, Map<String, ?> context, Duration reconnectMax, Duration idleTimeout) {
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
        this.idleMillis = idleTimeout.toMillis();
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
        return Boolean.TRUE.equals(values.get().get(flag));
    }

    @SuppressWarnings("unchecked")
    public <T> T getValue(String flag, T fallback) {
        Map<String, Object> snapshot = values.get();
        return snapshot.containsKey(flag) ? (T) snapshot.get(flag) : fallback;
    }

    @Override
    public void close() {
        if (!closed.compareAndSet(false, true)) return;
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
                HttpRequest request = HttpRequest.newBuilder(URI.create(url + path))
                        .header("Accept", "text/event-stream")
                        .header("Authorization", "Bearer " + key)
                        .header("Bullship-Context", contextHeader)
                        .GET().build();
                HttpResponse<InputStream> response = send(request);
                if (response.statusCode() == 401 || response.statusCode() == 403) {
                    permanentError.set(new IOException("bullship: stream returned " + response.statusCode()));
                    ready.countDown();
                    return;
                }
                if (response.statusCode() != 200) {
                    response.body().close();
                } else {
                    InputStream body = response.body();
                    activeBody.set(body);
                    consume(body);
                    activeBody.compareAndSet(body, null);
                }
                if (closed.get()) return;
            } catch (InterruptedException e) {
                if (closed.get()) return;
                Thread.currentThread().interrupt();
            } catch (IOException | RuntimeException error) {
                if (closed.get()) return;
                LOG.log(Level.WARNING, "Bullship stream reconnecting: " + error.getMessage(), error);
            }
            long ceiling = Math.min(reconnectMillis, 1000L << Math.min(attempt++, 16));
            try { Thread.sleep((long) (Math.random() * ceiling)); }
            catch (InterruptedException e) { if (closed.get()) return; }
        }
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
        try (BufferedReader reader = new BufferedReader(new InputStreamReader(body, StandardCharsets.UTF_8))) {
            String line;
            while (!closed.get() && (line = reader.readLine()) != null) {
                resetIdle.run();
                if (line.length() > MAX_EVENT_CHARS) throw new IOException("bullship: SSE line exceeds size limit");
                if (line.isEmpty()) {
                    if ("flags".equals(event) && data.length() > 0) {
                        Map<String, Object> snapshot = JSON.readValue(data.toString(), new TypeReference<Map<String, Object>>() {});
                        values.set(Collections.unmodifiableMap(snapshot));
                        attempt = 0;
                        ready.countDown();
                    }
                    event = "";
                    data.setLength(0);
                } else if (line.startsWith("event:")) {
                    event = line.substring(6).trim();
                } else if (line.startsWith("data:")) {
                    if (data.length() > 0) data.append('\n');
                    String part = line.substring(5);
                    data.append(part.startsWith(" ") ? part.substring(1) : part);
                    if (data.length() > MAX_EVENT_CHARS) throw new IOException("bullship: SSE event exceeds size limit");
                }
            }
        } finally {
            ScheduledFuture<?> task = idle.getAndSet(null);
            if (task != null) task.cancel(false);
        }
    }

    private static void closeQuietly(InputStream stream) {
        try { stream.close(); } catch (IOException ignored) { }
    }
}
