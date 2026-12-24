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

  class InstantClient < Bullship::Client
    attr_reader :waits

    def initialize(**options)
      @waits = Queue.new
      super
    end

    private

    def rand
      1.0
    end

    def sleep(seconds)
      @waits << seconds
    end
  end

  def test_backoff_doubles_until_a_snapshot_arrives
    unavailable = "HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
    empty = "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\n"
    responses = [unavailable, unavailable, empty, "#{empty}event: flags\ndata: {}\n\n", unavailable]
    server = TCPServer.new("127.0.0.1", 0)
    server_thread = Thread.new do
      responses.each do |response|
        socket = server.accept
        nil while (line = socket.gets) && line != "\r\n"
        socket.write(response)
        socket.close
      end
    end
    errors = Queue.new
    client = InstantClient.new(url: "http://127.0.0.1:#{server.addr[1]}", key: "k", env: "prod", on_error: ->(error) { errors << error })

    assert_equal [1, 2, 4, 1, 2], Array.new(5) { client.waits.pop(timeout: 2) }
    assert_equal "bullship: stream returned 503", errors.pop(timeout: 2).message
  ensure
    client&.close
    server_thread&.kill
    server&.close
  end

  def test_worker_survives_a_name_resolution_error_and_a_failing_callback
    errors = Queue.new
    client = Bullship::Client.new(url: "http://bullship.invalid", key: "k", env: "prod", reconnect_max: 0.01, on_error: ->(error) { errors << error; raise "callback failed" })

    _, output = capture_io do
      2.times { assert_kind_of SocketError, errors.pop(timeout: 10) }
    end
    assert_includes output, "callback failed"
  ensure
    client&.close
  end
end
