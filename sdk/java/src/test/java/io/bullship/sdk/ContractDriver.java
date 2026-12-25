package io.bullship.sdk;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;

import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.Collections;
import java.util.Map;
import java.util.concurrent.Callable;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;

public final class ContractDriver {
    private static final ObjectMapper JSON = new ObjectMapper();
    private static BullshipClient client;

    public static void main(String[] args) throws Exception {
        BufferedReader commands = new BufferedReader(new InputStreamReader(System.in, StandardCharsets.UTF_8));
        for (String line = commands.readLine(); line != null; line = commands.readLine()) {
            Map<String, Object> answer;
            try {
                answer = Collections.singletonMap("value", run(JSON.readTree(line)));
            } catch (Exception e) {
                answer = Collections.singletonMap("error", e.toString());
            }
            System.out.println(JSON.writeValueAsString(answer));
        }
    }

    private static Object run(JsonNode c) throws Exception {
        switch (c.get("op").asText()) {
            case "new":
                client = BullshipClient.builder(c.get("url").asText(), c.get("key").asText(), c.get("env").asText())
                        .context(JSON.convertValue(c.get("context"), Map.class))
                        .reconnectMax(Duration.ofMillis(c.get("reconnectMs").asLong()))
                        .idleTimeout(Duration.ofMillis(c.get("idleMs").asLong()))
                        .experiments(c.get("experiments").asBoolean())
                        .build();
                return null;
            case "ready":
                client.ready(Duration.ofMillis(c.get("timeoutMs").asLong()));
                return null;
            case "enabled":
                return client.isEnabled(c.get("flag").asText());
            case "value":
                return client.getValue(c.get("flag").asText(), JSON.convertValue(c.get("fallback"), Object.class));
            case "readMany":
                readMany(c.get("flag").asText(), c.get("count").asInt());
                return null;
            case "track":
                track(c.get("metric").asText(), c.get("value"), c.get("count").asInt());
                return null;
            case "close":
                client.close();
                return null;
            default:
                throw new IllegalArgumentException(c.toString());
        }
    }

    private static void readMany(String flag, int count) throws Exception {
        ExecutorService readers = Executors.newFixedThreadPool(8);
        try {
            Callable<Object> read = () -> {
                for (int i = 0; i < count / 8; i++) client.getValue(flag, null);
                return null;
            };
            for (Future<Object> done : readers.invokeAll(Collections.nCopies(8, read))) done.get();
        } finally {
            readers.shutdown();
        }
    }

    private static void track(String metric, JsonNode value, int count) {
        for (int i = 0; i < count; i++) {
            if (value.isNull()) client.track(metric);
            else client.track(metric, Double.parseDouble(value.asText()));
        }
    }
}
