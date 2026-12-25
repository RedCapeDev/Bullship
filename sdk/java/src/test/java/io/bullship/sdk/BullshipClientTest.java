package io.bullship.sdk;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpHandler;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.Test;

import java.io.IOException;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.*;

class BullshipClientTest {
    @Test
    void receivesSnapshotAndSendsContextInHeader() throws Exception {
        CountDownLatch requested = new CountDownLatch(1);
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/api/environments/prod/stream", exchange -> {
            assertEquals("Bearer test-key", exchange.getRequestHeaders().getFirst("Authorization"));
            assertEquals("{\"userId\":\"42\"}", new String(
                    java.util.Base64.getDecoder().decode(exchange.getRequestHeaders().getFirst("Bullship-Context")),
                    StandardCharsets.UTF_8));
            exchange.getResponseHeaders().set("Content-Type", "text/event-stream");
            exchange.sendResponseHeaders(200, 0);
            exchange.getResponseBody().write("event: flags\ndata: {\"checkout\":true,\"count\":3}\n\n".getBytes(StandardCharsets.UTF_8));
            exchange.getResponseBody().flush();
            requested.countDown();
        });
        server.start();
        try (BullshipClient client = new BullshipClient(
                "http://127.0.0.1:" + server.getAddress().getPort(),
                "test-key", "prod", Map.of("userId", "42"), Duration.ofMillis(20))) {
            client.ready(Duration.ofSeconds(2));
            assertTrue(requested.await(1, TimeUnit.SECONDS));
            assertTrue(client.isEnabled("checkout"));
            assertEquals(3, client.getValue("count", 0));
            assertEquals("fallback", client.getValue("missing", "fallback"));
        } finally {
            server.stop(0);
        }
    }

    private static HttpServer startServer(HttpHandler handler) throws IOException {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/", handler);
        server.setExecutor(Executors.newCachedThreadPool(task -> {
            Thread thread = new Thread(task);
            thread.setDaemon(true);
            return thread;
        }));
        server.start();
        return server;
    }

    private static BullshipClient connect(HttpServer server, Duration reconnectMax, Duration idleTimeout) {
        return new BullshipClient("http://127.0.0.1:" + server.getAddress().getPort(),
                "test-key", "prod", Map.of(), reconnectMax, idleTimeout, false);
    }

    private static void write(HttpExchange exchange, String text) throws IOException {
        exchange.getResponseBody().write(text.getBytes(StandardCharsets.UTF_8));
        exchange.getResponseBody().flush();
    }

    @Test
    void startsTheBackoffAgainAfterEachSnapshot() throws Exception {
        CountDownLatch connections = new CountDownLatch(8);
        HttpServer server = startServer(exchange -> {
            connections.countDown();
            exchange.sendResponseHeaders(200, 0);
            write(exchange, "event: flags\ndata: {}\n\n");
            exchange.close();
        });
        try (BullshipClient client = connect(server, Duration.ofSeconds(30), Duration.ofSeconds(50))) {
            assertTrue(connections.await(8, TimeUnit.SECONDS));
        } finally {
            server.stop(0);
        }
    }

    @Test
    void keepsAnActiveStreamLongerThanTheIdleTimeout() throws Exception {
        AtomicInteger connections = new AtomicInteger();
        CountDownLatch finished = new CountDownLatch(1);
        HttpServer server = startServer(exchange -> {
            connections.incrementAndGet();
            exchange.sendResponseHeaders(200, 0);
            for (int i = 0; i < 15; i++) {
                write(exchange, ": heartbeat\n\n");
                pause(100);
            }
            finished.countDown();
            pause(1_000);
        });
        try (BullshipClient client = connect(server, Duration.ofMillis(20), Duration.ofMillis(600))) {
            assertTrue(finished.await(5, TimeUnit.SECONDS));
            assertEquals(1, connections.get());
        } finally {
            server.stop(0);
        }
    }

    @Test
    void replacesAConnectionThatNeverAnswers() throws Exception {
        CountDownLatch connections = new CountDownLatch(2);
        HttpServer server = startServer(exchange -> {
            connections.countDown();
            pause(3_000);
        });
        try (BullshipClient client = connect(server, Duration.ofMillis(20), Duration.ofMillis(200))) {
            assertTrue(connections.await(2, TimeUnit.SECONDS));
        } finally {
            server.stop(0);
        }
    }

    @Test
    void sendsTheLastEventsWhenTheClosingThreadIsInterrupted() throws Exception {
        CountDownLatch posted = new CountDownLatch(1);
        HttpServer server = startServer(exchange -> {
            if ("POST".equals(exchange.getRequestMethod())) {
                pause(300);
                posted.countDown();
                exchange.sendResponseHeaders(204, -1);
                return;
            }
            exchange.sendResponseHeaders(200, 0);
            write(exchange, "event: experiments\ndata: {\"a\":{\"experiment\":\"e\",\"unit\":\"1\","
                    + "\"variant\":0,\"metrics\":[]}}\n\nevent: flags\ndata: {\"a\":true}\n\n");
            pause(5_000);
        });
        BullshipClient client = BullshipClient
                .builder("http://127.0.0.1:" + server.getAddress().getPort(), "test-key", "prod")
                .experiments(true)
                .build();
        try {
            client.ready(Duration.ofSeconds(2));
            assertTrue(client.isEnabled("a"));
            Thread.currentThread().interrupt();
            client.close();
            assertTrue(Thread.interrupted());
            assertEquals(0, posted.getCount());
        } finally {
            server.stop(0);
        }
    }

    private static void pause(long millis) {
        try { Thread.sleep(millis); } catch (InterruptedException e) { Thread.currentThread().interrupt(); }
    }
}
