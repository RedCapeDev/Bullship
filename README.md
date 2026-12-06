# Bullship

A feature flag server in one binary, made to run from a Helm chart on Kubernetes.

## Run it safely

Bullship runs as one pod. An upgrade or a node drain stops it for a few seconds.
The SDKs make this safe:

- An SDK keeps the last flags it received and uses them while the server is down.
- It reconnects after a random wait. The first wait is below 1 s, and the limit
  doubles after each failed attempt, up to 30 s. A restart therefore does not
  bring all clients back at the same moment. (The TypeScript SDK also waits for
  a `Retry-After` it gets, up to the same limit.)
- It replaces a stream that sends nothing for 50 s (two server heartbeats), for
  example after a NAT or a proxy dropped the connection without a reset.

Follow two rules in your application.

### 1. Gate readiness on the first config

A pod that takes traffic before it has the flags uses the defaults in your code.
Make the readiness probe wait for the SDK.

Go:

```go
client, err := bullship.New(ctx, bullship.Options{URL: url, Key: key, Env: "production"})
if err != nil {
	return err
}
http.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
	select {
	case <-client.Ready():
		w.WriteHeader(http.StatusOK)
	default:
		http.Error(w, "flags not loaded", http.StatusServiceUnavailable)
	}
})
```

TypeScript:

```ts
const flags = new BullshipClient({ url, key, env: 'production' })
let flagsLoaded = false
flags.ready().then(() => (flagsLoaded = true), (e) => console.error(e)) // rejects on 401 or 403
app.get('/readyz', (_req, res) => res.sendStatus(flagsLoaded ? 200 : 503))
```

A pod that is already running keeps its flags while Bullship is down. Only new
pods wait. If Bullship is down during a rollout of your application, the rollout
waits too, and the old pods keep serving with their flags.

Where nothing can wait, such as a script or a browser page, use
`await flags.ready({ timeoutMs: 3000 })` and continue with the defaults after a
timeout. The client keeps trying after the timeout.

### 2. Make both defaults the safe state

A flag has two defaults:

| Default | Where you set it | When it applies |
|---|---|---|
| In code | `client.Bool(key, ctx, def)`, `getValue(key, fallback)`; `isEnabled` gives `false` | before the first config, and for a flag that does not exist |
| On the server | the flag's default value in the UI | when the flag is disabled, and when no rule matches |

Set both to the value that is safe when nobody has decided anything: the old code
path, the feature off. Then a new pod, a deleted flag and a disabled flag all fall
back to the same safe behaviour.

### Wrong key or environment

- A 401 or 403 does not go away on its own. The TypeScript SDK stops and
  `ready()` rejects. The Go SDK keeps trying and reports each failure to
  `Options.OnError`: log it.
- A 404 (the environment does not exist yet) and a 5xx are retried.
- A server that has no free stream answers 503 with `Retry-After`. The TypeScript
  SDK waits that long before it tries again. The Go SDK reads the config with
  plain requests until it gets a stream.
