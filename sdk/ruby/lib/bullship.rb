require "base64"
require "json"
require "net/http"
require "thread"
require "timeout"
require "uri"

module Bullship
  class Client
    MAX_EVENT_BYTES = 16 * 1024 * 1024

    def initialize(url:, key:, env:, context: {}, reconnect_max: 30, idle_timeout: 50, on_change: nil, on_error: nil)
      parsed = URI.parse(url)
      raise ArgumentError, "url must be an absolute http(s) base URL" unless %w[http https].include?(parsed.scheme) && parsed.host && !parsed.query && !parsed.fragment
      raise ArgumentError, "key and env are required" if [key, env].any?(&:empty?)
      raise ArgumentError, "context must be a JSON object" unless context.is_a?(Hash)
      raise ArgumentError, "context exceeds the 8 KiB limit" if JSON.generate(context).bytesize > 8 * 1024

      @url = url.sub(%r{/+$}, "")
      @key = key
      @env = env
      @context = context
      @reconnect_max = [reconnect_max.to_f, 0.01].max
      @idle_timeout = [idle_timeout.to_f, 0.1].max
      @on_change = on_change
      @on_error = on_error
      @values = {}
      @received = false
      @closed = false
      @permanent_error = nil
      @attempt = 0
      @mutex = Mutex.new
      @condition = ConditionVariable.new
      @worker = Thread.new { run }
      @worker.name = "bullship-sdk" if @worker.respond_to?(:name=)
    end

    def ready(timeout: nil)
      deadline = timeout && Process.clock_gettime(Process::CLOCK_MONOTONIC) + timeout
      @mutex.synchronize do
        until @received || @permanent_error
          remaining = deadline && deadline - Process.clock_gettime(Process::CLOCK_MONOTONIC)
          raise Timeout::Error, "bullship: not ready before timeout" if remaining && remaining <= 0

          @condition.wait(@mutex, remaining)
        end
        raise @permanent_error if @permanent_error
      end
    end

    def is_enabled?(key)
      get_value(key, false) == true
    end

    def get_value(key, fallback = nil)
      @mutex.synchronize { @values.fetch(key, fallback) }
    end

    def close
      @mutex.synchronize { @closed = true }
      @worker.kill
      @worker.join(2)
    end

    private

    def run
      path = "/api/environments/#{URI::DEFAULT_PARSER.escape(@env)}/stream"
      context = Base64.strict_encode64(JSON.generate(@context))
      until closed?
        begin
          uri = URI("#{@url}#{path}")
          request = Net::HTTP::Get.new(uri)
          request["Accept"] = "text/event-stream"
          request["Authorization"] = "Bearer #{@key}"
          request["Bullship-Context"] = context
          http = Net::HTTP.new(uri.host, uri.port)
          http.use_ssl = uri.scheme == "https"
          http.open_timeout = 10
          http.read_timeout = @idle_timeout
          http.max_retries = 0
          permanent = false
          http.start do |connection|
            connection.request(request) do |response|
              if [401, 403].include?(response.code.to_i)
                @mutex.synchronize do
                  @permanent_error = "bullship: stream returned #{response.code}"
                  @condition.broadcast
                end
                permanent = true
                next
              end
              raise IOError, "bullship: stream returned #{response.code}" unless response.code.to_i == 200

              consume(response)
            end
          end
          return if permanent
        rescue StandardError => error
          # The snapshot is retained; the next connection retries with jitter.
          report(error)
        end
        ceiling = [@reconnect_max, 2**[@attempt, 16].min].min
        sleep(rand * ceiling)
        @attempt += 1
      end
    end

    def report(error)
      return warn("Bullship stream reconnecting: #{error.message}") unless @on_error

      @on_error.call(error)
    rescue StandardError => callback_error
      warn("Bullship on_error callback failed: #{callback_error.message}")
    end

    def consume(response)
      event = ""
      data = []
      size = 0
      buffer = +""
      response.read_body do |chunk|
        buffer << chunk
        while (newline = buffer.index("\n"))
          line = buffer.slice!(0, newline + 1)
          size += line.bytesize
          raise IOError, "bullship: SSE event exceeds size limit" if size > MAX_EVENT_BYTES

          line = line.chomp
          if line.empty?
            apply(data.join("\n")) if event == "flags" && !data.empty?
            event = ""
            data = []
            size = 0
          elsif line.start_with?("event:")
            event = line.delete_prefix("event:").strip
          elsif line.start_with?("data:")
            data << line.delete_prefix("data:").sub(/\A /, "")
          end
        end
        raise IOError, "bullship: SSE event exceeds size limit" if buffer.bytesize + size > MAX_EVENT_BYTES
      end
    end

    def apply(json)
      next_values = JSON.parse(json)
      raise JSON::ParserError, "flags event must be a JSON object" unless next_values.is_a?(Hash)

      @attempt = 0
      changed = @mutex.synchronize do
        changed = !@received || @values != next_values
        @values = next_values
        @received = true
        @condition.broadcast
        changed
      end
      @on_change&.call(next_values) if changed
    end

    def closed?
      @mutex.synchronize { @closed }
    end
  end
end
