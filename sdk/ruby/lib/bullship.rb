require "base64"
require "json"
require "net/http"
require "securerandom"
require "thread"
require "timeout"
require "uri"
require_relative "bullship/experiments"

module Bullship
  class Client
    VERSION = "0.4.0"
    MAX_EVENT_BYTES = 16 * 1024 * 1024

    def initialize(url:, key:, env:, context: {}, reconnect_max: 30, idle_timeout: 50, experiments: false, on_change: nil, on_error: nil)
      parsed = URI.parse(url)
      raise ArgumentError, "url must be an absolute http(s) base URL" unless %w[http https].include?(parsed.scheme) && parsed.host && !parsed.query && !parsed.fragment
      raise ArgumentError, "key and env are required" if [key, env].any?(&:empty?)
      raise ArgumentError, "context must be a JSON object" unless context.is_a?(Hash)

      context_json = JSON.generate(context)
      raise ArgumentError, "context exceeds the 8 KiB limit" if context_json.bytesize > 8 * 1024

      @url = url.sub(%r{/+$}, "")
      @key = key
      @env = env
      @context = Base64.strict_encode64(context_json)
      @instance = SecureRandom.hex(8)
      @reconnect_max = [reconnect_max.to_f, 0.01].max
      @idle_timeout = [idle_timeout.to_f, 0.1].max
      @on_change = on_change
      @on_error = on_error
      @values = {}
      @received = false
      @closed = false
      @permanent_error = nil
      @attempt = 0
      @retry_after = 0
      @mutex = Mutex.new
      @condition = ConditionVariable.new
      @reporter = experiments ? experiment_reporter : nil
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
      @mutex.synchronize do
        @reporter&.expose(key)
        @values.fetch(key, fallback)
      end
    end

    def track(metric, value = 1)
      @reporter&.track(metric.to_s, value)
    end

    def close
      @reporter&.stop
      @mutex.synchronize { @closed = true }
      unless Thread.current == @worker
        @worker.kill
        @worker.join(2)
      end
      @reporter&.join
      @worker.kill
    end

    private

    def experiment_reporter
      ExperimentReporter.new(
        url: @url,
        headers: identity.merge("Authorization" => "Bearer #{@key}"),
        report: ->(error) { report(error, "experiment events failed") }
      )
    end

    def identity
      { "User-Agent" => "bullship-ruby/#{VERSION}", "X-Bullship-Instance" => @instance }
    end

    def run
      path = "/api/environments/#{URI.encode_www_form_component(@env).gsub("+", "%20")}/stream"
      until closed?
        begin
          uri = URI("#{@url}#{path}")
          request = Net::HTTP::Get.new(uri)
          request["Accept"] = "text/event-stream"
          request["Authorization"] = "Bearer #{@key}"
          request["Bullship-Context"] = @context
          identity.each { |name, value| request[name] = value }
          request["Bullship-Experiments"] = "1" if @reporter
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
              unless response.code.to_i == 200
                @retry_after = seconds(response["Retry-After"])
                raise IOError, "bullship: stream returned #{response.code}"
              end

              consume(response)
            end
          end
          return if permanent
        rescue StandardError => error
          # The snapshot is retained; the next connection retries with jitter.
          report(error)
        end
        ceiling = [@reconnect_max, 2**[@attempt, 16].min].min
        sleep(@retry_after + rand * ceiling)
        @retry_after = 0
        @attempt += 1
      end
    end

    def seconds(header)
      header.to_s.match?(/\A\d{1,9}\z/) ? [header.to_i, @reconnect_max].min : 0
    end

    def report(error, problem = "stream reconnecting")
      return warn("Bullship #{problem}: #{error.message}") unless @on_error

      @on_error.call(error)
    rescue StandardError => callback_error
      warn("Bullship on_error callback failed: #{callback_error.message}")
    end

    def consume(response)
      event = ""
      data = []
      size = 0
      buffer = +""
      assignments = {}
      response.read_body do |chunk|
        buffer << chunk
        while (newline = buffer.index("\n"))
          line = buffer.slice!(0, newline + 1)
          size += line.bytesize
          raise IOError, "bullship: SSE event exceeds size limit" if size > MAX_EVENT_BYTES

          line = line.chomp
          if line.empty?
            if event == "flags" && !data.empty?
              apply(data.join("\n"), assignments)
              assignments = {}
            elsif event == "experiments" && !data.empty? && @reporter
              assignments = parse_assignments(data.join("\n"))
            end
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

    def parse_assignments(json)
      assignments = JSON.parse(json)
      valid = assignments.is_a?(Hash) && assignments.each_value.all? do |assignment|
        assignment.is_a?(Hash) && assignment["experiment"].is_a?(String) && assignment["unit"].is_a?(String) &&
          assignment["variant"].is_a?(Integer) && assignment["metrics"].is_a?(Array)
      end
      raise JSON::ParserError, "experiments event must map flags to assignments" unless valid

      assignments
    end

    def apply(json, assignments)
      next_values = JSON.parse(json)
      raise JSON::ParserError, "flags event must be a JSON object" unless next_values.is_a?(Hash)

      @attempt = 0
      changed = @mutex.synchronize do
        changed = !@received || @values != next_values
        @values = next_values
        @reporter&.assign(assignments)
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
