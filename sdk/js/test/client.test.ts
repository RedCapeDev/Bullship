import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import http from 'node:http'
import type { AddressInfo } from 'node:net'
import { BullshipClient } from '../src/index'

type Conn = { res: http.ServerResponse; url: URL; auth?: string; instance?: string; ctx?: string; closed: boolean; at: number; status: number }

const ctxOf = (c: Conn) => JSON.parse(Buffer.from(c.ctx!, 'base64').toString('utf8'))

let server: http.Server
let base: string
let conns: Conn[]
let status: number
let retryAfter: string | undefined
let clients: BullshipClient[]

function sleep(ms: number) {
  const { promise, resolve } = Promise.withResolvers<void>()
  setTimeout(resolve, ms)
  return promise
}

const firstOk = () => conns.find((c) => c.status === 200)!

function send(c: Conn, values: unknown) {
  c.res.write(`event: flags\ndata: ${JSON.stringify(values)}\n\n`)
}

// Exception: exercises genuine node:http socket tear-down and HTTP client reconnect loops.
async function until(fn: () => boolean, ms = 2000) {
  const end = Date.now() + ms
  while (Date.now() < end) {
    if (fn()) return
    const { promise, resolve } = Promise.withResolvers<void>()
    setTimeout(resolve, 5)
    await promise
  }
  throw new Error('timeout')
}

function mk(o: Partial<ConstructorParameters<typeof BullshipClient>[0]> = {}) {
  const c = new BullshipClient({ url: base, key: 'bs_client_x', env: 'production', reconnectMs: 20, ...o })
  clients.push(c)
  return c
}

beforeEach(async () => {
  conns = []
  clients = []
  status = 200
  retryAfter = undefined
  server = http.createServer((req, res) => {
    const c: Conn = {
      res,
      url: new URL(req.url!, 'http://x'),
      auth: req.headers.authorization,
      instance: req.headers['x-bullship-instance'] as string | undefined,
      ctx: req.headers['bullship-context'] as string | undefined,
      closed: false,
      at: Date.now(),
      status,
    }
    conns.push(c)
    req.on('close', () => (c.closed = true))
    if (status !== 200) {
      res.writeHead(status, retryAfter ? { 'Retry-After': retryAfter } : {})
      res.end('nope')
      return
    }
    res.writeHead(200, { 'Content-Type': 'text/event-stream' })
    res.write(': hello\n\n')
  })
  const { promise, resolve } = Promise.withResolvers<void>()
  server.listen(0, '127.0.0.1', resolve)
  await promise
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`
})

afterEach(async () => {
  clients.forEach((c) => c.close())
  conns.forEach((c) => c.res.destroy())
  const { promise, resolve } = Promise.withResolvers<void>()
  server.close(() => resolve())
  await promise
})

test('first snapshot makes the client ready', async () => {
  const c = mk()
  await until(() => conns.length === 1)
  send(conns[0], { f: true, n: 3 })
  await c.ready()
  expect(c.isEnabled('f')).toBe(true)
  expect(c.getValue('n', 0)).toBe(3)
  expect(c.getValue('missing', 'x')).toBe('x')
  expect(c.isEnabled('n')).toBe(false)
})

test('stream request carries the key and the context in headers, not in the URL', async () => {
  mk({ context: { country: 'PL', name: 'Zażółć' } })
  await until(() => conns.length === 1)
  const u = conns[0].url
  expect(u.pathname).toBe('/api/environments/production/stream')
  expect(u.search).toBe('') // a URL is logged by proxies
  expect(conns[0].auth).toBe('Bearer bs_client_x')
  expect(ctxOf(conns[0])).toEqual({ country: 'PL', name: 'Zażółć' })
})

test('a browser stream omits the Node instance header', async () => {
  vi.stubGlobal('process', undefined)
  try {
    mk()
  } finally {
    vi.unstubAllGlobals()
  }
  await until(() => conns.length === 1)
  expect(conns[0].instance).toBeUndefined()
})

test('change event fires for the first snapshot and for updates only when different', async () => {
  const c = mk()
  const seen: Record<string, unknown>[] = []
  c.on('change', (v) => seen.push(v))
  await until(() => conns.length === 1)
  send(conns[0], { f: true })
  send(conns[0], { f: true })
  send(conns[0], { f: false })
  await until(() => c.isEnabled('f') === false && seen.length >= 2)
  expect(seen).toEqual([{ f: true }, { f: false }])
})

test('setContext reconnects with the new context', async () => {
  const c = mk({ context: { a: 1 } })
  await until(() => conns.length === 1)
  send(conns[0], { f: true })
  await c.ready()
  c.setContext({ a: 2 })
  await until(() => conns.length === 2)
  expect(ctxOf(conns[1])).toEqual({ a: 2 })
  await until(() => conns[0].closed)
  expect(c.isEnabled('f')).toBe(true) // old values kept until the new snapshot
  send(conns[1], { f: false })
  await until(() => !c.isEnabled('f'))
})

test('ready rejects on 401', async () => {
  status = 401
  const c = mk()
  await expect(c.ready()).rejects.toThrow(/401/)
})

test('ready rejects on 403 and the client stops', async () => {
  status = 403
  const c = mk()
  await expect(c.ready()).rejects.toThrow(/403/)
  await sleep(60)
  expect(conns.length).toBe(1)
})

test('retries on 404 and 5xx until the stream works', async () => {
  status = 404
  const c = mk()
  await until(() => conns.length >= 2)
  status = 502
  await until(() => conns.some((x) => x.status === 502))
  status = 200
  await until(() => conns.some((x) => x.status === 200))
  send(firstOk(), { f: true })
  await c.ready()
  expect(c.isEnabled('f')).toBe(true)
})

test('ready({ timeoutMs }) rejects in time and the client keeps trying', async () => {
  status = 500
  const c = mk()
  await expect(c.ready({ timeoutMs: 50 })).rejects.toThrow(/not ready after 50 ms/)
  status = 200
  await until(() => conns.some((x) => x.status === 200))
  send(firstOk(), { f: true })
  await c.ready({ timeoutMs: 1000 })
})

test('a 503 waits for Retry-After', async () => {
  status = 503
  retryAfter = '1'
  mk({ reconnectMs: 1000 })
  await until(() => conns.length === 2, 3000)
  expect(conns[1].at - conns[0].at).toBeGreaterThanOrEqual(1000)
})

test('a Retry-After longer than reconnectMs is capped', async () => {
  status = 503
  retryAfter = '86400' // a proxy, not Bullship
  mk()
  await until(() => conns.length >= 2)
})

test('a quiet stream is replaced and the values stay', async () => {
  const c = mk({ idleMs: 300 })
  await until(() => conns.length === 1)
  send(conns[0], { f: true })
  await c.ready()
  // The fake server sends nothing more, not even a heartbeat.
  await until(() => conns.length >= 2 && conns[0].closed)
  expect(c.isEnabled('f')).toBe(true)
})

test('a bad event closes the connection before the client reconnects', async () => {
  const c = mk()
  await until(() => conns.length === 1)
  send(conns[0], { f: true })
  await c.ready()
  conns[0].res.write('event: flags\ndata: {not json\n\n')
  await until(() => conns.length >= 2 && conns[0].closed)
  expect(c.isEnabled('f')).toBe(true)
  expect(c.getValue('constructor', 'x')).toBe('x') // own keys only, not Object.prototype
})

test('clients that lose the same server come back at different times', async () => {
  const n = 50
  for (let i = 0; i < n; i++) mk({ reconnectMs: 1000 })
  await until(() => conns.length === n)
  conns.forEach((x) => send(x, { f: true }))
  await Promise.all(clients.map((c) => c.ready()))
  const lost = Date.now()
  conns.forEach((x) => x.res.destroy())
  await until(() => conns.length === 2 * n, 3000)
  expect(clients.every((c) => c.isEnabled('f'))).toBe(true)
  // A fixed wait brings them all back within a few milliseconds.
  const back = conns.slice(n).map((x) => x.at - lost).sort((a, b) => a - b)
  for (let i = 0; i < n; i++) {
    let j = i
    while (j < n && back[j] - back[i] < 100) j++
    expect(j - i).toBeLessThanOrEqual(n / 2)
  }
})

test('reconnects after the server drops the stream', async () => {
  const c = mk()
  await until(() => conns.length === 1)
  send(conns[0], { f: true })
  await c.ready()
  conns[0].res.destroy()
  await until(() => conns.length === 2)
  send(conns[1], { f: false })
  await until(() => !c.isEnabled('f'))
})

test('close stops reconnecting', async () => {
  const c = mk()
  await until(() => conns.length === 1)
  send(conns[0], { f: true })
  await c.ready()
  c.close()
  conns[0].res.destroy()
  // Exception: short negative assertion that close suppressed a reconnection.
  const { promise, resolve } = Promise.withResolvers<void>()
  setTimeout(resolve, 60)
  await promise
  expect(conns.length).toBe(1)
})

test('a stream that never ends an event is dropped, then the client reconnects', async () => {
  const c = mk()
  await until(() => conns.length === 1)
  send(conns[0], { f: true })
  await c.ready()
  const chunk = 'x'.repeat(1 << 20)
  for (let i = 0; i < 20; i++) conns[0].res.write(chunk)
  await until(() => conns[0].closed, 10_000)
  await until(() => conns.length === 2)
  expect(c.isEnabled('f')).toBe(true) // the last values stay
}, 15_000)
