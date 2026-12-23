package io.bullship.sdk;

import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.Test;

import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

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
}
