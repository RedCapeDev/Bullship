import { expect, open, row, signIn, test } from './fixtures'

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
