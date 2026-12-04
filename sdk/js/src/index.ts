export type Context = Record<string, unknown>

export interface Options {
  url: string
  key: string
  env: string
  context?: Context
  /** Delay before reconnecting after a dropped stream, default 1000 ms. */
  reconnectMs?: number
}

type Values = Record<string, unknown>
type Listener = (values: Values) => void

if (typeof Promise.withResolvers !== 'function') {
  Object.defineProperty(Promise, 'withResolvers', {
    configurable: true,
    writable: true,
    value: function <T>() {
      let resolve!: (v: T | PromiseLike<T>) => void
      let reject!: (r?: unknown) => void
      const promise = new Promise<T>((res, rej) => {
        resolve = res
        reject = rej
      })
      return { promise, resolve, reject }
    },
  })
}

class PermanentError extends Error {}

/**
 * Remote-evaluation client: subscribes to the evaluated flag map of one environment.
 * Works in browsers and Node 20+ (fetch + streams, no EventSource).
 * ponytail: fixed reconnect delay, no jitter or backoff.
 */
export class BullshipClient {
  readonly #url: string
  readonly #key: string
  readonly #env: string
  readonly #reconnectMs: number
  #context: Context
  #values: Values = {}
  #received = false
  #closed = false
  #abort: AbortController | null = null
  #retry: NodeJS.Timeout | number | undefined = undefined
  #listeners = new Set<Listener>()
  #ready: Promise<void>
  #resolveReady!: () => void
  #rejectReady!: (e: Error) => void

  constructor(o: Options) {
    this.#url = o.url.replace(/\/+$/, '')
    this.#key = o.key
    this.#env = o.env
    this.#context = o.context ?? {}
    this.#reconnectMs = o.reconnectMs ?? 1000
    const { promise, resolve, reject } = Promise.withResolvers<void>()
    this.#ready = promise
    this.#resolveReady = resolve
    this.#rejectReady = reject
    // A rejection nobody awaits must not crash the host process.
    this.#ready.catch(() => {})
    this.#connect()
  }

  /** Resolves after the first snapshot; rejects on 401/403/404. */
  ready(): Promise<void> {
    return this.#ready
  }

  isEnabled(key: string): boolean {
    return this.#values[key] === true
  }

  getValue<T>(key: string, fallback: T): T {
    return key in this.#values ? (this.#values[key] as T) : fallback
  }

  /** Reconnects with the new context; old values stay until the new snapshot arrives. */
  setContext(ctx: Context): void {
    this.#context = ctx
    if (this.#closed) return
    this.#abort?.abort()
    this.#connect()
  }

  on(event: 'change', fn: Listener): () => void {
    if (event !== 'change') throw new Error(`unknown event ${event}`)
    this.#listeners.add(fn)
    return () => {
      this.#listeners.delete(fn)
    }
  }

  close(): void {
    this.#closed = true
    this.#abort?.abort()
    clearTimeout(this.#retry)
    this.#retry = undefined
  }

  #connect(): void {
    clearTimeout(this.#retry)
    this.#retry = undefined
    const abort = new AbortController()
    this.#abort = abort
    void this.#run(abort)
  }

  async #run(abort: AbortController): Promise<void> {
    try {
      await this.#consume(abort.signal)
    } catch (e) {
      if (abort.signal.aborted) return
      if (e instanceof PermanentError) {
        this.#rejectReady(e)
        return
      }
    }
    // Stream ended or failed transiently; a newer connection (setContext) owns the client.
    if (abort.signal.aborted || this.#closed || this.#abort !== abort) return
    this.#retry = setTimeout(() => this.#connect(), this.#reconnectMs)
  }

  async #consume(signal: AbortSignal): Promise<void> {
    // The key goes in the Authorization header, never in the URL: a URL ends up in proxy and ingress logs.
    const q = new URLSearchParams({ context: JSON.stringify(this.#context) })
    const path = `/api/environments/${encodeURIComponent(this.#env)}/stream`
    const res = await fetch(`${this.#url}${path}?${q}`, {
      signal,
      headers: { Accept: 'text/event-stream', Authorization: `Bearer ${this.#key}` },
    })
    if (res.status === 401 || res.status === 403 || res.status === 404) {
      throw new PermanentError(`bullship: ${path} returned ${res.status}`)
    }
    if (!res.ok || !res.body) throw new Error(`bullship: ${path} returned ${res.status}`)

    const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
    let buf = ''
    for (;;) {
      const { done, value } = await reader.read()
      if (done) return
      buf += value
      let i: number
      while ((i = buf.search(/\r?\n\r?\n/)) >= 0) {
        const block = buf.slice(0, i)
        buf = buf.slice(i).replace(/^\r?\n\r?\n/, '')
        this.#handle(block)
      }
    }
  }

  #handle(block: string): void {
    let event = 'message'
    const data: string[] = []
    for (const line of block.split(/\r?\n/)) {
      if (line.startsWith(':')) continue
      if (line.startsWith('event:')) event = line.slice(6).trim()
      else if (line.startsWith('data:')) data.push(line.slice(5).replace(/^ /, ''))
    }
    if (event !== 'flags' || data.length === 0) return
    const next = JSON.parse(data.join('\n')) as Values
    const first = !this.#received
    const changed = first || JSON.stringify(next) !== JSON.stringify(this.#values)
    this.#values = next
    this.#received = true
    this.#resolveReady()
    if (changed) for (const fn of this.#listeners) fn(next)
  }
}
