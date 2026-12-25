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
  'Release templates', 'Pipelines', 'Runs', 'Releases', 'Audit', 'API keys', 'Service accounts', 'Roles & groups', 'Signals', 'Webhooks',
]

test('an admin opens every page', async ({ page }) => {
  await signIn(page)
  for (const name of pages) {
    await open(page, name)
    await expect(page.locator('[aria-busy="true"]')).toHaveCount(0)
    await expect(page.getByRole('alert').filter({ hasText: /\S/ })).toHaveCount(0)
  }
})
