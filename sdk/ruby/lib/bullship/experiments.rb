require "json"
require "net/http"
require "securerandom"
require "timeout"
require "uri"

module Bullship
  class ExperimentReporter
    PATH = "/api/experiment-events"
    INTERVAL_SECONDS = 10
    REQUEST_SECONDS = 10
    CLOSE_SECONDS = 5
    BATCH = 500
    MAX_QUEUED = 10_000
    MAX_SEEN = 10_000
    MAX_UNIT_BYTES = 128
    MAX_VALUE = 1e12
    MAX_BATCH_AGE_SECONDS = 30 * 60
    DROP_REPORT_SECONDS = 60

    def initialize(url:, headers:, report:)
      @uri = URI("#{url}#{PATH}")
      @headers = headers.merge("Content-Type" => "application/json")
      @report = report
      @mutex = Mutex.new
      @changed = ConditionVariable.new
      @assignments = {}
      @seen = {}
      @exposures = []
      @values = []
      @dropped = 0
      @drop_reported = -Float::INFINITY
      @deadline = nil
      @unsent = nil
      @unsent_since = nil
      @thread = Thread.new { run }
      @thread.name = "bullship-experiments"
    end

    def assign(assignments)
      kept = assignments.values.to_h { |assignment| [assignment["experiment"], true] }
      @mutex.synchronize do
        @seen.clear if @assignments.values.any? { |assignment| !kept[assignment["experiment"]] }
        @assignments = assignments
      end
    end

    def expose(flag)
      @mutex.synchronize do
        assignment = @assignments[flag]
        next if !assignment || @deadline

        experiment, unit, variant = assignment.values_at("experiment", "unit", "variant")
        next if @seen.key?([experiment, unit]) || !fits?(unit)

        @seen.shift if @seen.size >= MAX_SEEN
        @seen[[experiment, unit]] = true
        @exposures << { experiment: experiment, unit: unit, variant: variant, at: now_ms }
        wake_when_full
      end
    end

    def track(metric, value)
      value = Float(value)
      return unless value.abs <= MAX_VALUE

      @mutex.synchronize do
        next if @deadline

        @assignments.each_value do |assignment|
          experiment, unit, metrics = assignment.values_at("experiment", "unit", "metrics")
          next unless metrics.include?(metric) && fits?(unit)

          @values << { experiment: experiment, metric: metric, unit: unit, value: value, at: now_ms }
          wake_when_full
        end
      end
    end

    def stop
      @mutex.synchronize do
        next if @deadline

        @deadline = now + CLOSE_SECONDS
        @changed.broadcast
      end
    end

    def join
      @thread.join([@deadline - now, 0].max) unless Thread.current == @thread
    end

    private

    def now
      Process.clock_gettime(Process::CLOCK_MONOTONIC)
    end

    def now_ms
      Process.clock_gettime(Process::CLOCK_REALTIME, :millisecond)
    end

    def fits?(unit)
      return false if unit.bytesize > MAX_UNIT_BYTES
      return true if @exposures.size + @values.size < MAX_QUEUED

      @dropped += 1
      false
    end

    def full?
      !@unsent && @exposures.size + @values.size >= BATCH
    end

    def wake_when_full
      @changed.broadcast if full?
    end

    def run
      tick = now + INTERVAL_SECONDS
      loop do
        last = @mutex.synchronize do
          until @deadline || full? || (remaining = tick - now) <= 0
            @changed.wait(@mutex, remaining)
          end
          !@deadline.nil?
        end
        tick = now + INTERVAL_SECONDS if now >= tick
        report_dropped
        flush
        break if last
      end
    end

    def report_dropped
      dropped = @mutex.synchronize do
        next 0 if @dropped.zero? || now - @drop_reported < DROP_REPORT_SECONDS

        @drop_reported = now
        @dropped.tap { @dropped = 0 }
      end
      @report.call(RuntimeError.new("bullship: dropped #{dropped} experiment events, because the queue is full")) if dropped > 0
    end

    def flush
      while take
        limit = @deadline ? [REQUEST_SECONDS, @deadline - now].min : REQUEST_SECONDS
        return if limit <= 0

        status, error = post(limit)
        refused = status && (400..499).cover?(status) && ![408, 429].include?(status)
        @unsent = nil if !error || refused || now - @unsent_since > MAX_BATCH_AGE_SECONDS
        return @report.call(error) if error
      end
    end

    def take
      return true if @unsent

      exposures, values = @mutex.synchronize do
        exposures = @exposures.shift(BATCH)
        [exposures, @values.shift(BATCH - exposures.size)]
      end
      return false if exposures.empty? && values.empty?

      @unsent = JSON.generate(id: SecureRandom.hex(16), exposures: exposures, values: values)
      @unsent_since = now
      true
    end

    def post(limit)
      response = Timeout.timeout(limit) do
        http = Net::HTTP.new(@uri.host, @uri.port)
        http.use_ssl = @uri.scheme == "https"
        http.start { |connection| connection.post(@uri.request_uri, @unsent, @headers) }
      end
      status = response.code.to_i
      return [status, nil] if (200..299).cover?(status)

      [status, IOError.new("bullship: #{PATH} returned #{status}")]
    rescue StandardError => error
      [nil, error]
    end
  end
end
