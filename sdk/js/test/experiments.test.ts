import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import http from 'node:http'
import type { AddressInfo } from 'node:net'
import { BullshipClient } from '../src/index'

type Batch = { id: string; exposures: { experiment: string; unit: string; variant: number }[]; values: { metric: string; unit: string; value: number }[] }

let server: http.Server
let base: string
let streams: { res: http.ServerResponse; header?: string }[]
let batches: Batch[]
let requests: http.IncomingHttpHeaders[]
let answer: number
let hang: boolean
let running: boolean
let clients: BullshipClient[]

const assigned = (unit: string) => ({ ab: { experiment: 'exp', unit, variant: 1, metrics: ['buy'] } })

function push(res: http.ServerResponse, unit: string) {
  if (running) res.write(`event: experiments\ndata: ${JSON.stringify(assigned(unit))}\n\n`)
  res.write('event: flags\ndata: {"ab":"b","on":true}\n\n')
}

beforeEach(async () => {
  streams = []
  batches = []
  requests = []
  clients = []
  answer = 204
  hang = false
  running = true
  server = http.createServer(async (req, res) => {
    requests.push(req.headers)
    if (req.method === 'POST') {
      let body = ''
      for await (const chunk of req) body += chunk
      batches.push(JSON.parse(body))
      if (!hang) res.writeHead(answer).end()
      return
    }
    streams.push({ res, header: req.headers['bullship-experiments'] as string | undefined })
    res.writeHead(200, { 'Content-Type': 'text/event-stream' })
    const ctx = JSON.parse(Buffer.from(req.headers['bullship-context'] as string, 'base64').toString())
    push(res, ctx.userId)
  })
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve))
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`
})

afterEach(async () => {
  vi.useRealTimers()
  server.closeAllConnections()
  await Promise.all(clients.map((c) => c.close()))
  await new Promise((resolve) => server.close(resolve))
})

async function mk(o: Partial<ConstructorParameters<typeof BullshipClient>[0]> = {}) {
  const c = new BullshipClient({ url: base, key: 'k', env: 'production', context: { userId: 'u1' }, experiments: true, ...o })
  clients.push(c)
  await c.ready({ timeoutMs: 2000 })
  return c
}

test('sends one exposure for repeated reads, and the tracked values, on close', async () => {
  const c = await mk()
  for (let i = 0; i < 5; i++) expect(c.getValue('ab', 'off')).toBe('b')
  c.isEnabled('ab')
  c.isEnabled('on')
  c.track('buy', 12.5)
  c.track('buy')
  c.track('other')
  c.track('buy', NaN)
  await Promise.all([c.close(), c.close()])
  c.track('buy')
  c.isEnabled('ab')
  expect(streams[0].header).toBe('1')
  expect(batches).toHaveLength(1)
  expect(requests[0]['x-bullship-instance']).toMatch(/^[0-9a-f]{16}$/)
  expect(requests[1]['x-bullship-instance']).toBe(requests[0]['x-bullship-instance'])
  expect(requests[1]['user-agent']).toBe(requests[0]['user-agent'])
  expect(batches[0].id).toMatch(/^[0-9a-f]{32}$/)
  expect(batches[0].exposures).toMatchObject([{ experiment: 'exp', unit: 'u1', variant: 1 }])
  expect(batches[0].values.map((v) => v.value)).toEqual([12.5, 1])
})

test('sends nothing without the option or without a running experiment', async () => {
  const off = await mk({ experiments: false })
  off.getValue('ab', '')
  off.track('buy')
  await off.close()
  expect(streams[0].header).toBeUndefined()
  running = false
  const none = await mk()
  none.getValue('ab', '')
  none.track('buy')
  await none.close()
  expect(batches).toHaveLength(0)
})

test('setContext moves later events to the new user', async () => {
  const c = await mk()
  c.getValue('ab', '')
  c.setContext({ userId: 'u2' })
  c.track('buy')
  await vi.waitFor(() => {
    c.getValue('ab', '')
    c.track('buy')
    expect(streams).toHaveLength(2)
  })
  await vi.waitFor(async () => {
    c.getValue('ab', '')
    expect(c.getValue('on', false)).toBe(true)
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
  c.getValue('ab', '')
  c.track('buy', 7)
  await c.close()
  expect(batches[0].exposures.map((x) => x.unit)).toEqual(['u1', 'u2'])
  expect(batches[0].values.every((v) => v.unit === 'u2')).toBe(true)
  expect(batches[0].values.at(-1)!.value).toBe(7)
})

test('retries a failed batch with the same id and drops a refused one', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  const errors: string[] = []
  const c = await mk({ onError: (e) => errors.push(e.message) })
  answer = 500
  c.getValue('ab', '')
  vi.advanceTimersByTime(10_000)
  await vi.waitFor(() => expect(errors).toHaveLength(1))
  answer = 400
  vi.advanceTimersByTime(10_000)
  await vi.waitFor(() => expect(errors).toHaveLength(2))
  expect(batches[1]).toEqual(batches[0])
  await c.close()
  expect(batches).toHaveLength(2)
})

test('a hanging server neither blocks nor grows the queue', async () => {
  hang = true
  const errors: string[] = []
  const c = await mk({ onError: (e) => errors.push(e.message) })
  for (let i = 0; i < 25_000; i++) c.track('buy', i)
  await vi.waitFor(() => expect(batches).toHaveLength(1))
  hang = false
  server.closeAllConnections()
  await vi.waitFor(() => expect(errors).toHaveLength(1))
  await c.close()
  expect(errors[1]).toBe('bullship: dropped 14500 experiment events, because the queue is full')
  expect(batches.slice(1).reduce((n, b) => n + b.values.length, 0)).toBe(10_500)
  expect(batches[1].id).toBe(batches[0].id)
})

test('counts a user again in a new experiment with the same key', async () => {
  const c = await mk()
  c.getValue('ab', '')
  streams[0].res.write('event: experiments\ndata: {}\n\nevent: flags\ndata: {"ab":"b"}\n\n')
  await vi.waitFor(() => expect(c.getValue('on', false)).toBe(false))
  push(streams[0].res, 'u1')
  await vi.waitFor(() => expect(c.getValue('on', false)).toBe(true))
  c.getValue('ab', '')
  await c.close()
  expect(batches[0].exposures).toHaveLength(2)
})
