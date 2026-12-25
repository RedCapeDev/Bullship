require "json"
require "bullship"

client = nil
commands = {
  "new" => lambda do |c|
    client = Bullship::Client.new(
      url: c["url"], key: c["key"], env: c["env"], context: c["context"],
      reconnect_max: c["reconnectMs"] / 1000.0, idle_timeout: c["idleMs"] / 1000.0
    )
    nil
  end,
  "ready" => ->(c) { client.ready(timeout: c["timeoutMs"] / 1000.0) },
  "enabled" => ->(c) { client.is_enabled?(c["flag"]) },
  "value" => ->(c) { client.get_value(c["flag"], c["fallback"]) },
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
