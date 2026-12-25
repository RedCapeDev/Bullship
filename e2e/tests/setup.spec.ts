import { admin, expect, open, row, signIn, test } from './fixtures'

const forms = [
  { page: 'Flags', thing: 'flag', path: '/api/flags/web', label: 'Description', value: 'New checkout' },
  { page: 'Projects', thing: 'project', path: '/api/projects/web', label: 'Description', value: 'Web team' },
  { page: 'Environments', thing: 'environment', path: '/api/environments/web', label: 'Name', value: 'Web' },
]

for (const form of forms) {
  test(`a failed create of a ${form.thing} keeps the form`, async ({ page }) => {
    await signIn(page)
    await open(page, form.page)
    await page.getByRole('button', { name: `New ${form.thing}` }).click()
    await page.getByLabel(form.label).fill(form.value)
    await page.getByLabel('Key').fill('web')
    await page.route(`**${form.path}`, (route) => route.fulfill({ status: 500, body: 'disk full' }))
    const create = page.getByRole('button', { name: `Create ${form.thing}` })
    await create.click()
    await expect(page.getByRole('status')).toHaveText('disk full')
    await expect(page.getByLabel(form.label)).toHaveValue(form.value)

    await page.unroute(`**${form.path}`)
    await create.click()
    await expect(create).toBeHidden()
    await expect(row(page, 'web')).toBeVisible()
  })
}

test('a new segment cannot overwrite one with the same key', async ({ page, server }) => {
  const beta = { key: 'beta', name: 'Beta', description: '', project: '', conditions: [{ attr: 'plan', op: 'eq', value: 'pro' }] }
  await server.api('PUT', '/api/segments/beta', beta)
  await signIn(page)
  await open(page, 'Segments')
  await page.getByRole('button', { name: 'New segment' }).click()
  await page.getByLabel('Key').fill('beta')
  await page.getByLabel('Attribute').fill('country')
  await page.getByLabel('Value JSON').fill('"PL"')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('alert')).toHaveText('"beta" already exists')
  expect(await server.api('GET', '/api/segments')).toEqual([{ ...beta, revision: expect.any(String) }])

  await page.getByLabel('Key').fill('poland')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(row(page, 'poland')).toBeVisible()
})

test('editing a used segment shows the affected flags and keeps the change of another person', async ({ page, server }) => {
  const beta = { name: 'Beta', description: '', project: '', conditions: [
    { attr: 'plan', op: 'in', value: ['pro', 'team'] },
    { attr: 'app', op: 'semver_gte', value: '2.0' },
    { attr: 'seats', op: 'gt', value: 5 },
  ] }
  const stored = async () => (await server.api('GET', '/api/segments'))[0]
  await server.api('PUT', '/api/segments/beta', beta)
  await server.api('PUT', '/api/flags/checkout', {})
  await server.api('PUT', '/api/environments/production/flags/checkout', { enabled: true, default: false, rules: [{ segments: ['beta'], value: true }] })
  await signIn(page)
  await open(page, 'Segments')
  await page.getByRole('button', { name: 'Edit beta' }).click()
  const form = page.getByRole('form', { name: 'Edit beta' })
  await expect(form.getByLabel('Key')).toHaveValue('beta')
  await expect(form.getByLabel('Key')).not.toBeEditable()

  await form.getByLabel('Name').fill('Beta users')
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(form).toBeHidden()
  expect(await stored()).toMatchObject({ ...beta, name: 'Beta users' })

  await page.getByRole('button', { name: 'Edit beta' }).click()
  await form.getByLabel('Value JSON').first().fill('["pro"]')
  await form.getByRole('button', { name: 'Save' }).click()
  const dialog = page.getByRole('dialog', { name: 'Save beta?' })
  await expect(dialog.getByRole('listitem')).toHaveText(['checkout in production Production'])
  await expect(dialog).toContainText('Flags in projects you cannot see may also use it.')
  await page.keyboard.press('Escape')
  await expect(form.getByRole('button', { name: 'Save' })).toBeFocused()
  expect((await stored()).conditions[0].value).toEqual(['pro', 'team'])

  await server.api('PUT', '/api/segments/beta', { ...beta, name: 'Changed elsewhere' })
  await form.getByRole('button', { name: 'Save' }).click()
  await dialog.getByRole('button', { name: 'Save segment' }).click()
  await expect(form.getByText('beta changed after you opened it')).toBeVisible()
  await expect(form.getByLabel('Value JSON').first()).toHaveValue('["pro"]')
  expect((await stored()).name).toBe('Changed elsewhere')

  await page.route('**/api/segments', (route) => route.abort(), { times: 1 })
  await form.getByRole('button', { name: 'Load current segment' }).click()
  await expect(form.getByLabel('Value JSON').first()).toHaveValue('["pro"]')
  await form.getByRole('button', { name: 'Load current segment' }).click()
  await expect(form.getByLabel('Name')).toHaveValue('Changed elsewhere')
  await form.getByLabel('Value JSON').first().fill('["pro"]')
  await form.getByRole('button', { name: 'Save' }).click()
  await dialog.getByRole('button', { name: 'Save segment' }).click()
  await expect(form).toBeHidden()
  expect((await stored()).conditions).toEqual([{ attr: 'plan', op: 'in', value: ['pro'] }, ...beta.conditions.slice(1)])

  let release = () => {}
  const held = new Promise<void>((resolve) => (release = resolve))
  await page.route('**/api/segments/beta/usage', async (route) => {
    await held
    await route.continue()
  })
  await page.getByRole('button', { name: 'Edit beta' }).click()
  await form.getByLabel('Operator').last().selectOption('contains')
  await expect(form.getByLabel('Value text').last()).toHaveValue('5')
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('button', { name: 'New segment' })).toBeDisabled()
  await expect(row(page, 'beta').getByRole('button', { name: 'Delete' })).toBeDisabled()
  release()
  await dialog.getByRole('button', { name: 'Save segment' }).click()
  await expect(form).toBeHidden()
  expect((await stored()).conditions[2]).toEqual({ attr: 'seats', op: 'contains', value: '5' })
})

test('a segment is deleted only after a confirmation', async ({ page, server }) => {
  await server.api('PUT', '/api/segments/beta', { name: 'Beta', conditions: [{ attr: 'plan', op: 'eq', value: 'pro' }] })
  await signIn(page)
  await open(page, 'Segments')
  await row(page, 'beta').getByRole('button', { name: 'Delete' }).click()
  await row(page, 'beta').getByRole('button', { name: 'Keep' }).click()
  expect(await server.api('GET', '/api/segments')).toHaveLength(1)
  await row(page, 'beta').getByRole('button', { name: 'Delete' }).click()
  await row(page, 'beta').getByRole('button', { name: 'Delete' }).click()
  await expect(page.getByText('No segments yet')).toBeVisible()
})

test('a signal token and a webhook secret are rotated in the panel', async ({ page, server }) => {
  const { token } = await server.api('PUT', '/api/signal-endpoints/alerts', { name: 'Alerts' })
  const { secret } = await server.api('PUT', '/api/webhooks/feed', { url: 'http://127.0.0.1:9/feed', enabled: false })
  const signal = async (key: string) => (await server.send('POST', '/api/signals/alerts', {}, key)).status
  await signIn(page)
  await open(page, 'Signals')
  await page.getByRole('button', { name: 'Rotate token of alerts' }).click()
  const tokenDialog = page.getByRole('dialog', { name: 'Rotate the token of alerts?' })
  await tokenDialog.getByLabel('Old token').selectOption('Keep it for 24 hours')
  await tokenDialog.getByRole('button', { name: 'Rotate token' }).click()
  await expect(tokenDialog).toBeHidden()
  const second = await page.locator('.secret code').innerText()
  await expect(page.getByText('Old token works until')).toBeVisible()
  expect([await signal(token), await signal(second)]).toEqual([202, 202])

  await expect(page.getByRole('button', { name: 'Rotate token of alerts' })).toBeDisabled()
  await page.getByRole('button', { name: 'Done' }).click()
  await page.getByRole('button', { name: 'Rotate token of alerts' }).click()
  await expect(tokenDialog).toContainText('That one stops now in any case')
  await tokenDialog.getByRole('button', { name: 'Rotate token' }).click()
  await expect(tokenDialog).toBeHidden()
  const third = await page.locator('.secret code').innerText()
  expect([await signal(token), await signal(second), await signal(third)]).toEqual([401, 401, 202])

  await open(page, 'Webhooks')
  await page.getByRole('button', { name: 'Rotate secret of feed' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Rotate secret' }).click()
  await expect(page.locator('.secret code')).toHaveText(/^bs_whsec_/)
  await expect(page.locator('.secret code')).not.toHaveText(secret)
})

test('a link opens the same page and object, and Back returns to the last one', async ({ page, server }) => {
  await server.api('PUT', '/api/flags/checkout', { project: 'default' })
  const graph = { nodes: [{ id: 'start', type: 'start', label: 'Start', params: {}, position: { x: 0, y: 0 } }], edges: [] }
  const pipeline = await server.api('POST', '/api/pipelines', { project: 'default', name: 'Ship', graph })
  await server.api('PUT', '/api/projects/default/environments/production/change-requests', { enabled: true, required_approvals: 1 })
  const state = { enabled: true, default: true, rules: [] }
  const request = await server.api('POST', '/api/change-requests', {
    project: 'default', env: 'production', title: 'Turn on checkout', state: 'in_review',
    changes: [{ flag: 'checkout', op: 'set_state', payload: state }],
  })

  await page.goto(`/#/change-requests/${request.id}`)
  await page.getByLabel('Email').fill(admin.email)
  await page.getByLabel('Password').fill(admin.password)
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page.getByRole('heading', { name: 'Turn on checkout' })).toBeVisible()

  await open(page, 'Flags')
  await page.getByRole('button', { name: 'checkout No description' }).click()
  await expect(page).toHaveURL(/#\/flags\/checkout$/)
  await page.reload()
  await expect(page.getByRole('button', { name: 'Save rules' })).toBeVisible()
  await page.getByRole('button', { name: 'Close' }).click()
  await expect(page).toHaveURL(/#\/flags$/)
  await page.goBack()
  await expect(page.getByRole('button', { name: 'Save rules' })).toBeVisible()
  await page.goBack()
  await expect(page.getByRole('button', { name: 'Save rules' })).toBeHidden()
  await page.goBack()
  await expect(page.getByRole('heading', { name: 'Turn on checkout' })).toBeVisible()

  await page.goto(`/#/pipelines/${pipeline.id}`)
  await expect(page.getByRole('heading', { name: 'Ship' })).toBeVisible()
  await page.getByRole('button', { name: 'Script', exact: true }).click()
  page.once('dialog', (dialog) => dialog.dismiss())
  await page.goBack()
  await expect(page.getByText('unsaved changes')).toBeVisible()
  await expect(page).toHaveURL(new RegExp(`#/pipelines/${pipeline.id}$`))
  page.once('dialog', (dialog) => dialog.accept())
  await page.goBack()
  await expect(page.getByRole('heading', { name: 'Ship' })).toBeHidden()
})

test('Back closes an experiment form and keeps the project filter of the flags', async ({ page, server }) => {
  await server.api('PUT', '/api/projects/web', { name: 'Web' })
  await server.api('PUT', '/api/flags/pay', { project: 'web' })
  await server.api('PUT', '/api/flags/other', { project: 'default' })
  const rules = [{ conditions: [], segments: [], variants: [{ value: 'a', weight: 500 }, { value: 'b', weight: 500 }] }]
  await server.api('PUT', '/api/environments/production/flags/pay', { enabled: true, default: 'a', rules })
  await server.api('PUT', '/api/experiments/pay-button', {
    name: 'Pay button', env: 'production', flag: 'pay', rule: 0, control: 0,
    metrics: [{ key: 'purchase', kind: 'conversion', direction: 'increase', primary: true }],
  })
  await signIn(page)
  await open(page, 'Experiments')
  await page.getByRole('button', { name: /Pay button/ }).click()
  await page.getByRole('button', { name: 'Edit' }).click()
  await expect(page.getByRole('button', { name: 'Cancel' })).toBeVisible()
  await page.goBack()
  await expect(page).toHaveURL(/#\/experiments$/)
  await expect(page.getByRole('button', { name: 'Cancel' })).toBeHidden()

  await open(page, 'Flags')
  await page.getByRole('button', { name: 'web', exact: true }).click()
  await page.getByRole('button', { name: 'pay No description' }).click()
  await page.goBack()
  await expect(page.getByRole('button', { name: 'Save rules' })).toBeHidden()
  await expect(page.getByRole('button', { name: 'other No description' })).toBeHidden()
})

test('a link to something that does not exist says so', async ({ page }) => {
  await signIn(page)
  const missing = {
    '#/flags/gone': 'Flag gone was not found',
    '#/experiments/gone': 'Experiment gone does not exist',
    '#/pipelines/gone': 'not found',
    '#/runs/gone': 'not found',
    '#/change-requests/99': 'Change request 99 is not in this list',
  }
  for (const [hash, message] of Object.entries(missing)) {
    await page.goto('/' + hash)
    await expect(page.getByRole('alert')).toContainText(message)
  }
  await page.goto('/#/no-such-page/x')
  await expect(page).toHaveURL(/#\/change-requests\/99$/)
  await page.goto('/#/flags/%E0%A4%A')
  await expect(page).toHaveURL(/#\/flags$/)
})

test('single sign-on returns to the link', async ({ page }) => {
  await page.route('**/api/auth/methods', (route) => route.fulfill({ json: { oidc: true } }))
  await page.route('**/api/auth/oidc/start', (route) => route.fulfill({ contentType: 'text/html', body: '<a href="/">Provider</a>' }))
  await page.goto('/#/change-requests/12')
  await page.getByRole('link', { name: 'Sign in with single sign-on' }).click()
  await page.getByRole('link', { name: 'Provider' }).click()
  await expect(page).toHaveURL(/#\/change-requests\/12$/)
})

test('night mode is saved and applies on the sign-in page and in the app', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'light' })
  await page.goto('/')
  const night = page.getByRole('switch', { name: 'Night mode' })
  await expect(night).not.toBeChecked()

  await night.press('Space')
  await expect(night).toBeChecked()
  await page.reload()
  await expect(night).toBeChecked()

  await signIn(page)
  await expect(night).toBeChecked()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
})
