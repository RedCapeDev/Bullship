import { contextKey, timing, ValueCache, type Storage, type Stored } from './cache.js'
import { ExperimentReporter, type Assignments } from './experiments.js'

export type { Storage } from './cache.js'

export type Context = Record<string, unknown>

export interface Options {
  url: string
  key: string
  env: string
  context?: Context
  /**
   * Longest wait between two attempts to reach the server, default 30 000 ms. The first
   * wait is random between 0 and 1000 ms (or this value, if lower), and the limit doubles
   * after each failed attempt, so clients that lost the same server come back at different times.
   */
  reconnectMs?: number
  /** Reconnect when the stream sends nothing for this long, default 50 000 ms: two server heartbeats. */
  idleMs?: number
  /** Report A/B test exposures and `track` values. Needs a server key, so never use it in a browser. */
  experiments?: boolean
  storage?: Storage
  onError?: (error: Error) => void
}

type Values = Record<string, unknown>
type Listener = (values: Values) => void
type Timer = ReturnType<typeof setTimeout> | undefined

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

/** Longest event the client buffers; a stream that never ends an event is dropped, not stored without limit. */
const MAX_EVENT_CHARS = 16 << 20

/**
 * Remote-evaluation client: subscribes to the evaluated flag map of one environment.
 * Works in browsers and Node 20+ (fetch + streams, no EventSource).
 * The last values stay in use while the server cannot be reached.
 */
export class BullshipClient {
  readonly #instance = typeof process !== 'undefined' && process.release?.name === 'node'
    ? Array.from(crypto.getRandomValues(new Uint8Array(8)), (b) => b.toString(16).padStart(2, '0')).join('')
    : undefined
  readonly #url: string
  readonly #key: string
  readonly #env: string
  readonly #reconnectMs: number
  readonly #idleMs: number
  #context: Context
  #values: Values = {}
  #received = false
  #live = false
  #denied = false
  #fallbackDue = false
  #fallback: Timer = undefined
  #stored: Stored | null = null
  #cache: ValueCache | null = null
  #wanted = ''
  readonly #onError?: (error: Error) => void
  #closed = false
  #attempt = 0
  #retryAfterMs = 0
  #abort: AbortController | null = null
  #retry: Timer = undefined
  #reporter: ExperimentReporter | null = null
  #assigned: Assignments = {}
  #listeners = new Set<Listener>()
  #ready: Promise<void>
  #resolveReady!: () => void
  #rejectReady!: (e: Error) => void

  constructor(o: Options) {
    this.#url = o.url.replace(/\/+$/, '')
    this.#key = o.key
    this.#env = o.env
    this.#context = o.context ?? {}
    // 0, a negative number or NaN (a bad env variable) would retry in a tight loop.
    this.#reconnectMs = o.reconnectMs! > 0 ? o.reconnectMs! : 30_000
    this.#idleMs = o.idleMs! > 0 ? o.idleMs! : 50_000
    if (o.experiments) this.#reporter = new ExperimentReporter(this.#url, this.#key, o.onError)
    const { promise, resolve, reject } = Promise.withResolvers<void>()
    this.#ready = promise
    this.#resolveReady = resolve
    this.#rejectReady = reject
    // A rejection nobody awaits must not crash the host process.
    this.#ready.catch(() => {})
    this.#onError = o.onError
    if (o.storage) {
      this.#cache = new ValueCache(o.storage, this.#url, this.#env, (e) => this.#report(e))
      void this.#cache.load().then((stored) => {
        this.#stored = stored
        this.#useStored()
      })
      this.#awaitServer()
    }
    this.#connect()
  }

  /**
   * Resolves after the first snapshot. Rejects on 401 or 403, and the client stops.
   * With timeoutMs, also rejects when that time passes first, and the client keeps trying.
   */
  ready(o: { timeoutMs?: number } = {}): Promise<void> {
    if (o.timeoutMs === undefined) return this.#ready
    let timer: Timer
    const late = new Promise<never>((_, reject) => {
      timer = setTimeout(() => reject(new Error(`bullship: not ready after ${o.timeoutMs} ms`)), o.timeoutMs)
    })
    return Promise.race([this.#ready, late]).finally(() => clearTimeout(timer))
  }

  isEnabled(key: string): boolean {
    this.#reporter?.expose(key)
    return this.#values[key] === true
  }

  getValue<T>(key: string, fallback: T): T {
    this.#reporter?.expose(key)
    return Object.hasOwn(this.#values, key) ? (this.#values[key] as T) : fallback
  }

  /** Records a value for the user in the current context, in every running experiment that measures the metric. */
  track(metric: string, value = 1): void {
    this.#reporter?.track(metric, value)
  }

  /** Reconnects with the new context; old values stay until the new snapshot arrives. */
  setContext(ctx: Context): void {
    this.#context = ctx
    if (this.#closed) return
    this.#reporter?.changeUser()
    this.#abort?.abort()
    this.#awaitServer()
    this.#connect()
  }

  on(event: 'change', fn: Listener): () => void {
    if (event !== 'change') throw new Error(`unknown event ${event}`)
    this.#listeners.add(fn)
    return () => {
      this.#listeners.delete(fn)
    }
  }

  /** Stops the client. The promise resolves when the last experiment events are sent and the last values are saved, after 5 s at most. */
  close(): Promise<void> {
    this.#closed = true
    this.#abort?.abort()
    clearTimeout(this.#retry)
    this.#retry = undefined
    clearTimeout(this.#fallback)
    const sent = this.#reporter?.close() ?? Promise.resolve()
    return this.#cache ? Promise.all([sent, this.#cache.close()]).then(() => {}) : sent
  }

  #awaitServer(): void {
    if (!this.#cache || this.#live) return
    clearTimeout(this.#fallback)
    this.#fallbackDue = false
    this.#fallback = setTimeout(() => this.#serverIsLate(), timing.fallbackMs)
  }

  #serverIsLate(): void {
    this.#fallbackDue = true
    this.#useStored()
  }

  #useStored(): void {
    const stored = this.#stored
    if (!stored || !this.#fallbackDue || this.#live || this.#denied || this.#closed) return
    if (stored.context !== this.#wanted) return
    this.#stored = null
    this.#values = stored.values
    this.#received = true
    this.#resolveReady()
    for (const fn of this.#listeners) {
      try {
        fn(stored.values)
      } catch (e) {
        this.#report(e instanceof Error ? e : new Error(String(e)))
      }
    }
  }

  #report(error: Error): void {
    try {
      this.#onError?.(error)
    } catch {
      return
    }
  }

  #connect(): void {
    clearTimeout(this.#retry)
    this.#retry = undefined
    const abort = new AbortController()
    this.#abort = abort
    if (this.#cache) {
      try {
        this.#wanted = contextKey(this.#context)
      } catch {
        this.#wanted = ''
      }
    }
    void this.#run(abort)
  }

  async #run(abort: AbortController): Promise<void> {
    try {
      await this.#consume(abort.signal)
    } catch (e) {
      if (abort.signal.aborted) return
      if (e instanceof PermanentError) {
        clearTimeout(this.#fallback)
        if (this.#cache && this.#received && !this.#live) this.#report(e)
        this.#rejectReady(e)
        return
      }
    }
    // Stream ended or failed; a newer connection (setContext) owns the client.
    if (abort.signal.aborted || this.#closed || this.#abort !== abort) return
    if (this.#cache && !this.#live) this.#serverIsLate()
    // Full jitter, after the wait the server asked for.
    const limit = Math.min(this.#reconnectMs, Math.min(1000, this.#reconnectMs) * 2 ** Math.min(this.#attempt++, 16))
    this.#retry = setTimeout(() => this.#connect(), this.#retryAfterMs + Math.random() * limit)
    this.#retryAfterMs = 0
  }

  async #consume(signal: AbortSignal): Promise<void> {
    // The key and the context go in headers, never in the URL: a URL ends up in proxy
    // and ingress logs. The context is UTF-8 JSON in base64, because a header is ASCII.
    let ctx = ''
    const json = JSON.stringify(this.#context)
    for (const b of new TextEncoder().encode(json)) ctx += String.fromCharCode(b)
    const sent = this.#cache ? contextKey(JSON.parse(json)) : ''
    const path = `/api/environments/${encodeURIComponent(this.#env)}/stream`
    // One controller ends the request: on close or setContext (signal), from the watchdog,
    // and in finally. Not AbortSignal.any, which older browsers do not have.
    // The watchdog starts before the request, so it also ends a connection that never answers.
    const ac = new AbortController()
    const stop = () => ac.abort()
    signal.addEventListener('abort', stop)
    let timer: Timer
    const kick = () => {
      clearTimeout(timer)
      timer = setTimeout(stop, this.#idleMs)
    }
    kick()
    this.#assigned = {}
    let reader: ReadableStreamDefaultReader<string> | undefined
    try {
      const res = await fetch(`${this.#url}${path}`, {
        signal: ac.signal,
        redirect: 'error',
        headers: {
          Accept: 'text/event-stream',
          Authorization: `Bearer ${this.#key}`,
          'Bullship-Context': btoa(ctx),
          ...(this.#instance && { 'User-Agent': 'bullship-js/0.3.0', 'X-Bullship-Instance': this.#instance }),
          ...(this.#reporter && { 'Bullship-Experiments': '1' }),
        },
      })
      if (!res.ok || !res.body) {
        const msg = `bullship: ${path} returned ${res.status}`
        if (res.status === 401 || res.status === 403) {
          this.#denied = true
          throw new PermanentError(msg)
        }
        // Anything else can pass: an environment created later (404), a restart (502),
        // a full server (503, with Retry-After in seconds). A proxy may send a much
        // longer Retry-After, so it is capped like any other wait.
        this.#retryAfterMs = Math.min(Math.max(Number(res.headers.get('Retry-After')) || 0, 0) * 1000, this.#reconnectMs)
        throw new Error(msg)
      }

      reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
      const delimiter = /\r?\n\r?\n/
      let parts: string[] = []
      let size = 0
      let tail = ''
      for (;;) {
        const { done, value } = await reader.read()
        if (done) return
        kick() // a heartbeat comment counts
        parts.push(value)
        size += value.length
        tail += value
        if (delimiter.test(tail)) {
          const blocks = parts.join('').split(delimiter)
          const rest = blocks.pop()!
          for (const block of blocks) this.#handle(block, sent)
          parts = [rest]
          size = rest.length
          tail = rest
        }
        tail = tail.slice(-3)
        if (size > MAX_EVENT_CHARS) throw new Error(`bullship: ${path} sent an event over ${MAX_EVENT_CHARS} characters`)
      }
    } finally {
      clearTimeout(timer)
      signal.removeEventListener('abort', stop)
      reader?.cancel().catch(() => {})
      stop() // closes the connection also when the body was not read to the end
    }
  }

  #handle(block: string, sent: string): void {
    let event = 'message'
    const data: string[] = []
    for (const line of block.split(/\r?\n/)) {
      if (line.startsWith(':')) continue
      if (line.startsWith('event:')) event = line.slice(6).trim()
      else if (line.startsWith('data:')) data.push(line.slice(5).replace(/^ /, ''))
    }
    if (data.length === 0) return
    if (event === 'experiments') this.#assigned = JSON.parse(data.join('\n')) as Assignments
    if (event !== 'flags') return
    const next = JSON.parse(data.join('\n')) as Values
    if (next === null || typeof next !== 'object' || Array.isArray(next)) throw new Error('bullship: flags must be a JSON object')
    const first = !this.#received
    const changed = first || JSON.stringify(next) !== JSON.stringify(this.#values)
    this.#values = next
    this.#reporter?.assign(this.#assigned)
    this.#assigned = {}
    this.#received = true
    this.#live = true
    this.#attempt = 0
    clearTimeout(this.#fallback)
    this.#cache?.save(sent, next)
    this.#resolveReady()
    if (changed) for (const fn of this.#listeners) fn(next)
  }
}
