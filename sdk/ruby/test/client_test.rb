require "minitest/autorun"
require "socket"
require_relative "../lib/bullship"

class BullshipClientTest < Minitest::Test
  def test_receives_remote_snapshot_and_context
    server = TCPServer.new("127.0.0.1", 0)
    port = server.addr[1]
    request_seen = Queue.new
    server_thread = Thread.new do
      socket = server.accept
      request = +""
      while (line = socket.gets) && line != "\r\n"
        request << line
      end
      request_seen << request
      socket.write("HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\n")
      socket.write("event: flags\ndata: {\"checkout\":true,\"count\":3}\n\n")
      socket.flush
      sleep 0.1
      socket.close
    end

    client = Bullship::Client.new(
      url: "http://127.0.0.1:#{port}",
      key: "test-key",
      env: "prod",
      context: { userId: "42" },
      reconnect_max: 0.01,
      idle_timeout: 0.2
    )
    client.ready(timeout: 2)
    request = request_seen.pop
    assert_includes request, "Authorization: Bearer test-key"
    assert_includes request, "Bullship-Context: #{Base64.strict_encode64('{"userId":"42"}')}"
    assert client.is_enabled?("checkout")
    assert_equal 3, client.get_value("count", 0)
    assert_equal "fallback", client.get_value("missing", "fallback")
  ensure
    client&.close
    server_thread&.join(1)
    server&.close
  end
end
