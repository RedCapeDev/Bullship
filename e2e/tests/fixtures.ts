import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createInterface } from 'node:readline'
import { fileURLToPath } from 'node:url'
import { expect, test as base, type Page } from '@playwright/test'

const binary = process.env.BULLSHIP_BINARY ?? fileURLToPath(new URL('../../bullship', import.meta.url))
const adminToken = 'bs_admin_e2e000000000000000000000'
export const admin = { email: 'admin@example.com', password: 'correct horse battery' }

export type Server = {
  url: string
  send: (method: string, path: string, body?: unknown, token?: string) => Promise<Response>
  api: (method: string, path: string, body?: unknown, token?: string) => Promise<any>
}

async function listenAddress(lines: AsyncIterable<string>): Promise<string> {
  for await (const line of lines) {
    const entry = JSON.parse(line)
    if (entry.msg === 'listening') return entry.addr
  }
  throw new Error('the server stopped before it was ready')
}

export const test = base.extend<{ server: Server }>({
  server: async ({}, use) => {
    const dir = await mkdtemp(join(tmpdir(), 'bullship-e2e-'))
    const child = spawn(binary, {
      env: {
        PATH: process.env.PATH,
        BULLSHIP_DB: join(dir, 'bullship.db'),
        BULLSHIP_ADDR: '127.0.0.1:0',
        BULLSHIP_ADMIN_TOKEN: adminToken,
        BULLSHIP_ADMIN_EMAIL: admin.email,
        BULLSHIP_ADMIN_PASSWORD: admin.password,
      },
      stdio: ['ignore', 'pipe', 'inherit'],
    })
    const exited = once(child, 'exit')
    try {
      const url = `http://${await listenAddress(createInterface({ input: child.stdout }))}`
      child.stdout.resume()
      const send: Server['send'] = (method, path, body, token = adminToken) =>
        fetch(url + path, { method, headers: { Authorization: `Bearer ${token}` }, body: body === undefined ? undefined : JSON.stringify(body) })
      await use({
        url,
        send,
        api: async (...request) => {
          const res = await send(...request)
          const text = await res.text()
          if (!res.ok) throw new Error(`${request[0]} ${request[1]}: ${res.status} ${text}`)
          return text ? JSON.parse(text) : null
        },
      })
    } finally {
      child.kill()
      await exited
      await rm(dir, { recursive: true })
    }
  },
  baseURL: async ({ server }, use) => use(server.url),
  page: async ({ page }, use) => {
    const errors: string[] = []
    page.on('pageerror', (error) => errors.push(error.message))
    await use(page)
    expect(errors, 'uncaught errors in the page').toEqual([])
  },
})

export { expect }

export const mainMenu = (page: Page) => page.getByRole('navigation', { name: 'Main' })

export async function signIn(page: Page, user = admin) {
  await page.goto('/')
  await page.getByLabel('Email').fill(user.email)
  await page.getByLabel('Password').fill(user.password)
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(mainMenu(page)).toBeVisible()
}

export async function open(page: Page, name: string) {
  await mainMenu(page).getByRole('button', { name: new RegExp(`^${name}( \\d+)?$`) }).click()
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(name === 'Dashboard' ? 'Welcome back' : name)
}

export const row = (page: Page, text: string) => page.locator('.tr').filter({ has: page.getByText(text, { exact: true }) })

export async function evaluate(server: Server, token: string, flag: string, context: unknown = {}) {
  return (await server.api('POST', `/api/environments/production/evaluate/${flag}`, context, token)).value
}
