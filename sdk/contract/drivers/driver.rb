require "json"
require "bullship"

NUMBERS = { "NaN" => Float::NAN, "Infinity" => Float::INFINITY, "-Infinity" => -Float::INFINITY }.freeze

client = nil
commands = {
  "new" => lambda do |c|
    client = Bullship::Client.new(
      url: c["url"], key: c["key"], env: c["env"], context: c["context"],
      reconnect_max: c["reconnectMs"] / 1000.0, idle_timeout: c["idleMs"] / 1000.0,
      experiments: c["experiments"]
    )
    nil
  end,
  "ready" => ->(c) { client.ready(timeout: c["timeoutMs"] / 1000.0) },
  "enabled" => ->(c) { client.is_enabled?(c["flag"]) },
  "value" => ->(c) { client.get_value(c["flag"], c["fallback"]) },
  "readMany" => lambda do |c|
    Array.new(8) { Thread.new { (c["count"] / 8).times { client.get_value(c["flag"]) } } }.each(&:join)
    nil
  end,
  "track" => lambda do |c|
    value = NUMBERS.fetch(c["value"], c["value"])
    c["count"].times { value ? client.track(c["metric"], value) : client.track(c["metric"]) }
    nil
  end,
  "close" => lambda do |_|
    client.close
    nil
  end
}

$stdout.sync = true
$stdin.each_line do |line|
  command = JSON.parse(line)
  answer = begin
    { value: commands.fetch(command["op"]).call(command) }
  rescue StandardError => e
    { error: e.message }
  end
  puts JSON.generate(answer)
end
