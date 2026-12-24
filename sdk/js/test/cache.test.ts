import { afterEach, beforeEach, expect, test } from 'vitest'
import http from 'node:http'
import type { AddressInfo } from 'node:net'
import { BullshipClient, type Storage } from '../src/index'
import { stable, timing } from '../src/cache'

let server: http.Server
let base: string
let status: number
let streams: http.ServerResponse[]
let clients: BullshipClient[]
const defaults = { ...timing }

beforeEach(async () => {
  status = 200
  streams = []
  clients = []
  timing.saveEveryMs = 1
  timing.fallbackMs = 60_000
  server = http.createServer((_req, res) => {
    if (status !== 200) {
      res.writeHead(status).end('nope')
      return
    }
    res.writeHead(200, { 'Content-Type': 'text/event-stream' })
    res.write(': hello\n\n')
    streams.push(res)
  })
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve))
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`
})

afterEach(async () => {
  Object.assign(timing, defaults)
  await Promise.all(clients.map((c) => c.close()))
  server.closeAllConnections()
  await new Promise((resolve) => server.close(resolve))
})

function mk(storage: Storage, o: Partial<ConstructorParameters<typeof BullshipClient>[0]> = {}) {
  const errors: string[] = []
  const c = new BullshipClient({ url: base, key: 'secret-key', env: 'production', context: { a: 1, b: 2 }, reconnectMs: 20, storage, onError: (e) => errors.push(e.message), ...o })
  clients.push(c)
  return { c, errors }
}

function memory(initial: string | null = null) {
  const saved: string[] = []
  return { saved, load: () => initial, save: (data: string) => void saved.push(data) }
}

const record = (o: Record<string, unknown> = {}) => JSON.stringify({ url: base, env: 'production', context: { b: 2, a: 1 }, values: { f: true }, ...o })

const send = (res: http.ServerResponse, values: unknown) => res.write(`event: flags\ndata: ${JSON.stringify(values)}\n\n`)

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))

async function until(fn: () => boolean) {
  const end = Date.now() + 3000
  while (!fn()) {
    if (Date.now() > end) throw new Error('timeout')
    await sleep(5)
  }
}

const notReady = (c: BullshipClient) => expect(c.ready({ timeoutMs: 100 })).rejects.toThrow(/not ready/)

test('the stored values are used when the first attempt fails', async () => {
  status = 500
  const { c } = mk(memory(record()))
  const seen: unknown[] = []
  c.on('change', (v) => seen.push(v))
  await c.ready({ timeoutMs: 2000 })
  expect(c.isEnabled('f')).toBe(true)
  await sleep(60)
  expect(seen).toEqual([{ f: true }])
})

test('asynchronous storage is used when the server is slow, and live values replace it', async () => {
  timing.fallbackMs = 20
  const storage = memory()
  const { c } = mk({ load: async () => record(), save: async (d) => storage.save(d) })
  await c.ready({ timeoutMs: 2000 })
  expect(c.isEnabled('f')).toBe(true)
  await until(() => streams.length === 1)
  send(streams[0], { f: false })
  await until(() => !c.isEnabled('f') && storage.saved.length === 1)
  expect(JSON.parse(storage.saved[0])).toEqual({ url: base, env: 'production', context: { a: 1, b: 2 }, values: { f: false } })
  expect(storage.saved[0]).not.toContain('secret-key')
})

test('a load that ends after live values changes nothing', async () => {
  timing.fallbackMs = 5
  let finish!: (data: string) => void
  const { c } = mk({ load: () => new Promise((resolve) => (finish = resolve)), save: () => {} })
  await until(() => streams.length === 1)
  await sleep(20)
  send(streams[0], { f: false })
  await c.ready()
  finish(record())
  await sleep(20)
  expect(c.isEnabled('f')).toBe(false)
})

test.each([
  ['environment', () => record({ env: 'staging' }), /another URL or environment/],
  ['url', () => record({ url: 'http://elsewhere' }), /another URL or environment/],
  ['broken record', () => '{"url":', /storage load/],
  ['record without values', () => record({ values: null }), /no context or values/],
  ['too large record', () => 'x'.repeat((16 << 20) + 1), /over/],
])('a stored %s is ignored and reported', async (_name, data, message) => {
  status = 500
  const { c, errors } = mk(memory(data()))
  await notReady(c)
  expect(errors.join()).toMatch(message)
})

test('values of another context are ignored without an error', async () => {
  status = 500
  const { c, errors } = mk(memory(record({ context: { a: 2 } })))
  await notReady(c)
  expect(errors).toEqual([])
})

test.each([401, 403])('the stored values are never used after %i', async (code) => {
  status = code
  const { c } = mk(memory(record()))
  await expect(c.ready()).rejects.toThrow(String(code))
  await sleep(30)
  expect(c.isEnabled('f')).toBe(false)
})

test('a 401 that arrives after the limit but before the load ends wins', async () => {
  timing.fallbackMs = 5
  let finish!: (data: string) => void
  let response!: http.ServerResponse
  server.removeAllListeners('request')
  server.on('request', (_req, res) => (response = res))
  const { c } = mk({ load: () => new Promise((resolve) => (finish = resolve)), save: () => {} })
  await until(() => response !== undefined)
  await sleep(20)
  response.writeHead(401).end()
  await expect(c.ready()).rejects.toThrow('401')
  finish(record())
  await sleep(20)
  expect(c.isEnabled('f')).toBe(false)
})

test('setContext during a pending load does not apply the old context', async () => {
  status = 500
  let finish!: (data: string) => void
  const { c } = mk({ load: () => new Promise((resolve) => (finish = resolve)), save: () => {} })
  await sleep(30)
  c.setContext({ a: 2 })
  await sleep(30)
  finish(record())
  await notReady(c)
  expect(c.isEnabled('f')).toBe(false)
  c.setContext({ b: 2, a: 1 })
  await c.ready({ timeoutMs: 2000 })
  expect(c.isEnabled('f')).toBe(true)
})

test.each<[string, Storage]>([
  [
    'throws',
    {
      load: () => {
        throw new Error('no')
      },
      save: () => {
        throw new Error('no')
      },
    },
  ],
  ['rejects', { load: () => Promise.reject(new Error('no')), save: () => Promise.reject(new Error('no')) }],
])('a storage that %s does not break the client', async (_name, storage) => {
  const { c, errors } = mk(storage)
  await until(() => streams.length === 1)
  send(streams[0], { f: true })
  await c.ready()
  send(streams[0], { f: false })
  await until(() => !c.isEnabled('f'))
  await until(() => errors.some((e) => e.includes('storage load')) && errors.some((e) => e.includes('storage save')))
})

test('saves are spaced, and close saves the newest values', async () => {
  timing.saveEveryMs = 60_000
  const storage = memory()
  const { c } = mk(storage)
  await until(() => streams.length === 1)
  for (const n of [1, 2, 3]) send(streams[0], { n })
  await until(() => c.getValue('n', 0) === 3)
  expect(storage.saved.map((d) => JSON.parse(d).values.n)).toEqual([1])
  await c.close()
  expect(storage.saved.map((d) => JSON.parse(d).values.n)).toEqual([1, 3])
})

test('close does not wait forever for a save that never ends', async () => {
  timing.closeMs = 20
  let called = false
  const { c } = mk({ load: () => null, save: () => new Promise<void>(() => (called = true)) })
  await until(() => streams.length === 1)
  send(streams[0], { f: true })
  await until(() => called)
  await c.close()
})

test('the context is compared by content, not by key order', () => {
  expect(stable({ b: [{ d: 1, c: 2 }], a: null })).toBe(stable({ a: null, b: [{ c: 2, d: 1 }] }))
  expect(stable({ a: [1, 2] })).not.toBe(stable({ a: [2, 1] }))
})
