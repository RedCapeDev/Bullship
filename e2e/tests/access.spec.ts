import { admin, expect, mainMenu, open, row, signIn, test } from './fixtures'

test('a wrong password shows an error and a right one signs in until sign out', async ({ page }) => {
  await page.goto('/')
  await page.getByLabel('Email').fill(admin.email)
  await page.getByLabel('Password').fill('wrong password')
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page.getByRole('alert')).toContainText('invalid email or password')

  await signIn(page)
  await page.reload()
  await expect(mainMenu(page)).toBeVisible()

  await page.getByRole('button', { name: 'Sign out' }).click()
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
})

test('a new API key reads flags until it is revoked', async ({ page, server }) => {
  await signIn(page)
  await open(page, 'API keys')
  await page.getByRole('button', { name: 'New API key' }).click()
  await page.getByLabel('Name').fill('checkout')
  await page.getByRole('button', { name: 'Create key' }).click()
  const token = await page.locator('.secret code').innerText()
  const read = async () => (await server.send('POST', '/api/environments/production/evaluate', {}, token)).status
  expect(await read()).toBe(200)

  await page.getByRole('button', { name: 'Done' }).click()
  await expect(page.getByText(token)).toBeHidden()
  await row(page, 'checkout').getByRole('button', { name: 'Revoke' }).click()
  await row(page, 'checkout').getByRole('button', { name: 'Revoke' }).click()
  await expect(row(page, 'checkout')).toBeHidden()
  expect(await read()).toBe(401)
})

test('a viewer opens every page and cannot change a flag', async ({ page, server }) => {
  const viewer = { email: 'viewer@example.com', password: 'viewer password' }
  await server.api('POST', '/api/users', { ...viewer, name: 'Viewer', root_role: 'viewer' })
  await server.api('PUT', '/api/environments/staging', { name: 'Staging' })
  await server.api('PUT', '/api/flags/checkout', { project: 'default' })
  await signIn(page, viewer)
  await open(page, 'Flags')
  await page.getByRole('switch', { name: 'checkout in Staging' }).click()
  await expect(page.getByRole('status')).toContainText('forbidden')
  await expect(page.getByRole('switch', { name: 'checkout in Staging' })).not.toBeChecked()
  for (const name of pages) await open(page, name)
})

const pages = [
  'Dashboard', 'Flags', 'Experiments', 'Segments', 'Playground', 'Projects', 'Environments', 'Change requests', 'Insights',
  'Release templates', 'Pipelines', 'Runs', 'Releases', 'Audit', 'API keys', 'Users', 'Service accounts', 'Roles & groups', 'Signals', 'Webhooks',
]

test('an admin opens every page', async ({ page }) => {
  await signIn(page)
  for (const name of pages) {
    await open(page, name)
    await expect(page.locator('[aria-busy="true"]')).toHaveCount(0)
    await expect(page.getByRole('alert').filter({ hasText: /\S/ })).toHaveCount(0)
  }
})

test('an admin creates a user, changes the password and disables the account', async ({ page, server, browser }) => {
  const user = { email: 'dev@example.com', password: 'first password' }
  const status = async (password: string) => (await server.send('POST', '/api/auth/login', { email: user.email, password })).status
  await signIn(page)
  await open(page, 'Users')
  await page.getByRole('button', { name: 'New user' }).click()
  await page.getByLabel('Email').fill(user.email)
  await page.getByLabel('Name').fill('Dev')
  await page.getByLabel('Password').fill(user.password)
  await page.getByRole('button', { name: 'Create', exact: true }).click()
  await expect(row(page, user.email)).toContainText('viewer')
  const other = await browser.newPage({ baseURL: server.url })
  await signIn(other, user)

  await page.getByRole('button', { name: `Manage ${user.email}` }).click()
  await page.getByLabel('New password').fill('second password')
  let release!: () => void
  const pending = new Promise<void>((resolve) => { release = resolve })
  await page.route('**/api/users/*', async (route) => {
    await pending
    await route.continue()
  }, { times: 1 })
  const saving = page.waitForRequest((req) => req.method() === 'PUT' && req.url().includes('/api/users/'))
  await page.getByRole('button', { name: 'Change password' }).click()
  await saving
  try {
    await expect(page.getByRole('button', { name: `Manage ${admin.email}` })).toBeDisabled()
    await expect(page.getByLabel('New password')).toBeDisabled()
  } finally {
    release()
  }
  await expect(page.getByRole('status')).toContainText('Password of dev@example.com changed')
  await other.reload()
  await expect(other.getByRole('button', { name: 'Sign in' })).toBeVisible()
  await other.close()
  expect([await status(user.password), await status('second password')]).toEqual([401, 200])

  await page.getByRole('button', { name: 'Disable user' }).click()
  await expect(row(page, user.email)).toContainText('Disabled')
  expect(await status('second password')).toBe(401)

  await page.getByRole('button', { name: `Manage ${admin.email}` }).click()
  await page.getByRole('button', { name: 'Disable user' }).click()
  await expect(page.getByRole('alert').filter({ hasText: 'last enabled admin' })).toBeVisible()

  await row(page, user.email).getByRole('button', { name: 'Delete' }).click()
  await row(page, user.email).getByRole('button', { name: 'Delete' }).click()
  await expect(row(page, user.email)).toHaveCount(0)
})

test('discarding a new user clears the password and restores the viewer role', async ({ page }) => {
  await signIn(page)
  await open(page, 'Users')
  const add = page.getByRole('button', { name: 'New user' })
  await add.click()
  for (const dismiss of ['Cancel', 'New user']) {
    await page.getByLabel('Email').fill('discard@example.com')
    await page.getByLabel('Name', { exact: true }).fill('Discard')
    await page.getByLabel('Password').fill('discarded password')
    await page.getByLabel('Root role').selectOption('admin')
    await page.getByRole('button', { name: dismiss, exact: true }).click()
    await add.click()
    await expect(page.getByLabel('Email')).toHaveValue('')
    await expect(page.getByLabel('Name', { exact: true })).toHaveValue('')
    await expect(page.getByLabel('Password')).toHaveValue('')
    await expect(page.getByLabel('Root role')).toHaveValue('viewer')
  }
})

test('an action set is checked with a payload and shows that it is broken', async ({ page, server }) => {
  await server.api('PUT', '/api/flags/checkout', { project: 'default' })
  await server.api('PUT', '/api/environments/production/flags/checkout', { enabled: true, default: true, rules: [] })
  const account = await server.api('POST', '/api/service-accounts', { name: 'bot', root_role: 'admin' })
  const { token } = await server.api('PUT', '/api/signal-endpoints/alerts', {})
  await server.api('POST', '/api/signals/alerts', { status: 'resolved' }, token)
  await server.api('PUT', '/api/action-sets/stop', {
    endpoint: 'alerts', enabled: true, service_account_id: account.id,
    filters: [{ attr: 'status', op: 'eq', value: 'firing' }],
    actions: [{ type: 'disable_flag', project: 'default', env: 'production', flag: 'checkout' }],
  })
  await signIn(page)
  await open(page, 'Signals')
  await page.getByRole('button', { name: 'Check stop' }).click()
  const payload = page.getByLabel('Payload', { exact: true })
  await expect(payload).toHaveValue(/resolved/)
  await page.getByRole('button', { name: 'Check payload' }).click()
  await expect(page.getByRole('status')).toContainText('This payload does not match')
  await payload.fill('[1]')
  await expect(page.getByText('This payload does not match')).toHaveCount(0)
  await page.getByRole('button', { name: 'Check payload' }).click()
  await expect(page.getByText('The payload must be a JSON object')).toBeVisible()
  await payload.fill('{"status":"firing"}')
  await page.getByRole('button', { name: 'Check payload' }).click()
  await expect(page.getByRole('status')).toContainText('This payload matches.')
  expect((await server.api('GET', '/api/flags'))[0].environments.production.enabled).toBe(true)

  await server.api('DELETE', '/api/flags/checkout')
  await page.getByRole('button', { name: 'Refresh' }).click()
  await expect(row(page, 'stop')).toContainText('Broken')
  await expect(row(page, 'stop')).toContainText('default/production/checkout: not found')
})

test('a viewer changes their own password', async ({ page, server }) => {
  const user = { email: 'viewer@example.com', password: 'first password' }
  await server.api('POST', '/api/users', { ...user, name: 'Vera', root_role: 'viewer' })
  await signIn(page, user)
  await page.getByRole('button', { name: 'Your account, Vera' }).click()
  const dialog = page.getByRole('dialog', { name: 'Change password' })
  await dialog.getByLabel('Current password').fill('wrong password')
  await dialog.getByLabel('New password').fill('second password')
  await dialog.getByRole('button', { name: 'Change password' }).click()
  await expect(dialog.getByRole('alert')).toContainText('the current password is wrong')
  await dialog.getByLabel('Current password').fill(user.password)
  await dialog.getByRole('button', { name: 'Change password' }).click()
  await expect(dialog).toBeHidden()
  await page.reload()
  await expect(page.getByRole('button', { name: 'Your account, Vera' })).toBeVisible()
  await page.getByRole('button', { name: 'Sign out' }).click()
  await signIn(page, { ...user, password: 'second password' })
})
