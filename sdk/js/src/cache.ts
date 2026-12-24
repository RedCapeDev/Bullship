export interface Storage {
  load(): string | null | Promise<string | null>
  save(data: string): void | Promise<void>
}

export type Stored = { context: string; values: Record<string, unknown> }

export const timing = { fallbackMs: 3000, saveEveryMs: 1000, closeMs: 5000 }

const MAX_CHARS = 16 << 20

export function stable(value: unknown): string {
  if (Array.isArray(value)) return `[${value.map(stable).join(',')}]`
  if (value === null || typeof value !== 'object') return JSON.stringify(value)
  const object = value as Record<string, unknown>
  return `{${Object.keys(object)
    .sort()
    .map((k) => `${JSON.stringify(k)}:${stable(object[k])}`)
    .join(',')}}`
}

export function contextKey(context: unknown): string {
  return stable(JSON.parse(JSON.stringify(context)))
}

function withoutCredentials(url: string): string {
  return url.replace(/^([a-z][a-z0-9+.-]*:\/\/)[^/?#]*@/i, '$1')
}

export class ValueCache {
  readonly #storage: Storage
  readonly #url: string
  readonly #env: string
  readonly #report: (error: Error) => void
  #pending: string | null = null
  #writing: Promise<void> = Promise.resolve()
  #cooling = false
  #closed = false
  #timer: ReturnType<typeof setTimeout> | undefined

  constructor(storage: Storage, url: string, env: string, report: (error: Error) => void) {
    this.#storage = storage
    this.#url = withoutCredentials(url)
    this.#env = env
    this.#report = report
  }

  load(): Promise<Stored | null> {
    return Promise.resolve()
      .then(() => this.#storage.load())
      .then((data) => (data === null || data === undefined ? null : this.#parse(data)))
      .catch((e) => {
        this.#fail('load', e)
        return null
      })
  }

  save(context: string, values: Record<string, unknown>): void {
    if (this.#closed) return
    this.#pending = JSON.stringify({ url: this.#url, env: this.#env, context: JSON.parse(context), values })
    if (!this.#cooling) this.#write()
  }

  close(): Promise<void> {
    this.#closed = true
    clearTimeout(this.#timer)
    this.#write()
    let limit: ReturnType<typeof setTimeout> | undefined
    const late = new Promise<void>((resolve) => {
      limit = setTimeout(resolve, timing.closeMs)
    })
    return Promise.race([this.#writing, late]).finally(() => clearTimeout(limit))
  }

  #write(): void {
    const data = this.#pending
    if (data === null) return
    this.#pending = null
    this.#cooling = true
    this.#writing = this.#writing
      .then(() => this.#storage.save(data))
      .catch((e) => this.#fail('save', e))
      .then(() => {
        if (this.#closed) return
        this.#timer = setTimeout(() => {
          this.#cooling = false
          this.#write()
        }, timing.saveEveryMs)
      })
  }

  #parse(data: string): Stored {
    if (data.length > MAX_CHARS) throw new Error(`the record is over ${MAX_CHARS} characters`)
    const record = JSON.parse(data) as { url?: unknown; env?: unknown; context?: unknown; values?: unknown } | null
    if (record?.url !== this.#url || record.env !== this.#env) throw new Error('written for another URL or environment')
    const { context, values } = record
    if (context === undefined || values === null || typeof values !== 'object' || Array.isArray(values)) {
      throw new Error('the record has no context or values')
    }
    return { context: stable(context), values: values as Record<string, unknown> }
  }

  #fail(action: string, cause: unknown): void {
    const message = cause instanceof Error ? cause.message : String(cause)
    this.#report(new Error(`bullship: storage ${action}: ${message}`, { cause }))
  }
}
