export type Assignments = Record<string, { experiment: string; unit: string; variant: number; metrics: string[] }>

type Exposure = { experiment: string; unit: string; variant: number; at: number }
type Value = { experiment: string; metric: string; unit: string; value: number; at: number }
type Batch = { created: number; body: string }

const PATH = '/api/experiment-events'
const INTERVAL_MS = 10_000
const REQUEST_MS = 10_000
const CLOSE_MS = 5_000
const BATCH = 500
const MAX_QUEUED = 10_000
const MAX_SEEN = 10_000
const MAX_UNIT_BYTES = 128
const MAX_VALUE = 1e12
const MAX_BATCH_AGE_MS = 30 * 60_000
const DROP_REPORT_MS = 60_000

export function randomId(bytes: number): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(bytes)), (b) => b.toString(16).padStart(2, '0')).join('')
}

export class ExperimentReporter {
  readonly #url: string
  readonly #key: string
  readonly #identity: Record<string, string>
  readonly #onError?: (error: Error) => void
  readonly #timer: ReturnType<typeof setInterval>
  readonly #abort = new AbortController()
  #assignments: Assignments = {}
  #exposures: Exposure[] = []
  #values: Value[] = []
  #seen = new Set<string>()
  #unsent: Batch | null = null
  #sending: Promise<void> | null = null
  #dropped = 0
  #dropReported = -Infinity
  #closing: Promise<void> | null = null

  constructor(url: string, key: string, identity: Record<string, string>, onError?: (error: Error) => void) {
    this.#url = url
    this.#key = key
    this.#identity = identity
    this.#onError = onError
    this.#timer = setInterval(() => void this.#flush(), INTERVAL_MS)
  }

  assign(next: Assignments): void {
    const kept = new Set(Object.values(next).map((a) => a.experiment))
    if (Object.values(this.#assignments).some((a) => !kept.has(a.experiment))) this.#seen.clear()
    this.#assignments = next
  }

  changeUser(): void {
    this.#assignments = {}
  }

  expose(flag: string): void {
    if (this.#closing || !Object.hasOwn(this.#assignments, flag)) return
    const { experiment, unit, variant } = this.#assignments[flag]
    const id = `${experiment}\n${unit}`
    if (this.#seen.has(id) || !this.#fits(unit)) return
    if (this.#seen.size >= MAX_SEEN) this.#seen.delete(this.#seen.values().next().value!)
    this.#seen.add(id)
    this.#exposures.push({ experiment, unit, variant, at: Date.now() })
    this.#sendWhenFull()
  }

  track(metric: string, value: number): void {
    if (this.#closing || !Number.isFinite(value) || Math.abs(value) > MAX_VALUE) return
    for (const { experiment, unit, metrics } of Object.values(this.#assignments)) {
      if (!metrics.includes(metric) || !this.#fits(unit)) continue
      this.#values.push({ experiment, metric, unit, value, at: Date.now() })
      this.#sendWhenFull()
    }
  }

  close(): Promise<void> {
    this.#closing ??= this.#finish()
    return this.#closing
  }

  async #finish(): Promise<void> {
    clearInterval(this.#timer)
    const limit = setTimeout(() => this.#abort.abort(), CLOSE_MS)
    await this.#sending
    await this.#flush()
    clearTimeout(limit)
  }

  #fits(unit: string): boolean {
    if (new TextEncoder().encode(unit).length > MAX_UNIT_BYTES) return false
    if (this.#exposures.length + this.#values.length < MAX_QUEUED) return true
    this.#dropped++
    return false
  }

  #sendWhenFull(): void {
    if (!this.#unsent && this.#exposures.length + this.#values.length >= BATCH) void this.#flush()
  }

  #flush(): Promise<void> {
    this.#sending ??= this.#sendAll().finally(() => {
      this.#sending = null
    })
    return this.#sending
  }

  async #sendAll(): Promise<void> {
    if (this.#dropped > 0 && Date.now() - this.#dropReported >= DROP_REPORT_MS) {
      this.#report(new Error(`bullship: dropped ${this.#dropped} experiment events, because the queue is full`))
      this.#dropped = 0
      this.#dropReported = Date.now()
    }
    for (;;) {
      this.#unsent ??= this.#next()
      if (!this.#unsent) return
      const error = await this.#post(this.#unsent.body)
      if (!error || error.permanent || Date.now() - this.#unsent.created > MAX_BATCH_AGE_MS) this.#unsent = null
      if (error) {
        this.#report(error.cause)
        return
      }
    }
  }

  #next(): Batch | null {
    const exposures = this.#exposures.splice(0, BATCH)
    const values = this.#values.splice(0, BATCH - exposures.length)
    if (exposures.length + values.length === 0) return null
    return { created: Date.now(), body: JSON.stringify({ id: randomId(16), exposures, values }) }
  }

  async #post(body: string): Promise<{ permanent: boolean; cause: Error } | null> {
    const request = new AbortController()
    const stop = () => request.abort()
    if (this.#abort.signal.aborted) stop()
    this.#abort.signal.addEventListener('abort', stop)
    const timer = setTimeout(stop, REQUEST_MS)
    try {
      const res = await fetch(this.#url + PATH, {
        method: 'POST',
        signal: request.signal,
        redirect: 'error',
        headers: { ...this.#identity, Authorization: `Bearer ${this.#key}`, 'Content-Type': 'application/json' },
        body,
      })
      await res.body?.cancel()
      if (res.ok) return null
      const permanent = res.status >= 400 && res.status < 500 && res.status !== 408 && res.status !== 429
      return { permanent, cause: new Error(`bullship: ${PATH} returned ${res.status}`) }
    } catch (e) {
      return { permanent: false, cause: e instanceof Error ? e : new Error(String(e)) }
    } finally {
      clearTimeout(timer)
      this.#abort.signal.removeEventListener('abort', stop)
    }
  }

  #report(error: Error): void {
    try {
      this.#onError?.(error)
    } catch {
      return
    }
  }
}
