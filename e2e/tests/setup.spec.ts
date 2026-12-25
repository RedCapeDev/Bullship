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
  expect(await server.api('GET', '/api/segments')).toEqual([beta])

  await page.getByLabel('Key').fill('poland')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(row(page, 'poland')).toBeVisible()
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
