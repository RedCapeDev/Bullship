import { afterEach, beforeEach, expect, test } from 'vitest'
import http from 'node:http'
import type { AddressInfo } from 'node:net'
import { BullshipClient } from '../src/index'

type Conn = { res: http.ServerResponse; url: URL; auth?: string; closed: boolean }

let server: http.Server
let base: string
let conns: Conn[]
let status: number
let clients: BullshipClient[]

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
  server = http.createServer((req, res) => {
    const c: Conn = { res, url: new URL(req.url!, 'http://x'), auth: req.headers.authorization, closed: false }
    conns.push(c)
    req.on('close', () => (c.closed = true))
    if (status !== 200) {
      res.writeHead(status)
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

test('stream request carries the key in the Authorization header and the context in the query', async () => {
  mk({ context: { country: 'PL' } })
  await until(() => conns.length === 1)
  const u = conns[0].url
  expect(u.pathname).toBe('/api/environments/production/stream')
  expect(conns[0].auth).toBe('Bearer bs_client_x')
  expect(u.searchParams.has('key')).toBe(false) // a URL is logged by proxies
  expect(JSON.parse(u.searchParams.get('context')!)).toEqual({ country: 'PL' })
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
  expect(JSON.parse(conns[1].url.searchParams.get('context')!)).toEqual({ a: 2 })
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
