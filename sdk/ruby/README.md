# Bullship Ruby SDK

Ruby 3.1+ client for server-evaluated feature flags.

```ruby
require "bullship"

flags = Bullship::Client.new(
  url: "http://bullship.flags.svc",
  key: ENV.fetch("BULLSHIP_API_KEY"),
  env: "production",
  context: { user_id: "42", country: "PL" }
)
flags.ready(timeout: 3)
if flags.is_enabled?("new-checkout")
  # ...
end
flags.close
```

`get_value(key, fallback)` returns a typed JSON value. The last snapshot remains
available during reconnects; 401/403 permanently fails `ready`.
