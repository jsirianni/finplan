import { test, expect } from './fixtures.mjs'

async function create(page, Name) {
  const url = new URL('/api/v1/plans', page.url()).href
  const response = await page.request.post(url, { data: { Name } })
  expect(response.ok()).toBe(true)
  return response.json()
}

test('rename and delete respect cancellation, selection fallback and the last plan', async ({ page }) => {
  await create(page, 'Alternative')
  const draft = await create(page, 'Draft')
  const url = new URL('/api/v1/plans/' + draft.ID, page.url()).href
  const selected = page.locator('#plans option:checked')
  const options = page.locator('#plans option')
  const actions = page.getByLabel('Plan actions')
  const dialog = page.getByRole('dialog')
  async function open(action) {
    await actions.click()
    await page.getByRole('button', { name: action, exact: true }).click()
    await expect(dialog).toBeVisible()
  }
  async function confirm(action) {
    const saved = page.waitForResponse(r => r.url().endsWith('/preferences') && r.request().method() === 'PUT')
    await dialog.getByRole('button', { name: action }).click()
    expect((await saved).ok()).toBe(true)
  }
  async function cancel(original) {
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    await expect(dialog).toBeHidden()
    await expect(selected).toHaveText(original.Name)
    expect(await (await page.request.get(url)).json()).toEqual(original)
  }

  await page.reload()
  await expect(selected).toHaveText('Draft')
  await open('Rename')
  await dialog.getByLabel('Plan name').fill('Unwanted change')
  await cancel(draft)
  await open('Rename')
  await expect(dialog.getByLabel('Plan name')).toHaveValue('Draft')
  await dialog.getByLabel('Plan name').fill('Revised')
  await confirm('Rename')
  await expect(selected).toHaveText('Revised')
  await page.reload()
  await expect(selected).toHaveText('Revised')
  await expect(options).toHaveText(['Alternative', 'Baseline', 'Revised'])

  await open('Delete')
  await expect(dialog).toContainText('Permanently delete “Revised” and all its revision history?')
  await cancel({ ...draft, Name: 'Revised', Revision: draft.Revision + 1 })
  await open('Delete')
  await confirm('Delete')
  expect((await page.request.get(url)).status()).toBe(404)
  await expect(selected).toHaveText('Alternative')
  await page.reload()
  await expect(options).toHaveText(['Alternative', 'Baseline'])
  await expect(selected).toHaveText('Alternative')

  await open('Delete')
  await confirm('Delete')
  await expect(options).toHaveText(['Baseline'])
  await actions.click()
  await expect(page.getByRole('button', { name: 'Delete' })).toBeDisabled()
})

test('loading the second page keeps the restored selection exactly once', async ({ page }) => {
  // Baseline and 99 more plans fill the first page. Creating the
  // alphabetically last plan also makes it the persisted selection.
  for (let i = 1; i <= 99; i++) await create(page, 'Plan ' + i)
  const last = await create(page, 'Weekend')
  last.People[0].Income = 8_900_000
  last.Spending = 5_600_000
  const url = new URL('/api/v1/plans/' + last.ID, page.url()).href
  expect((await page.request.put(url, { data: last })).ok()).toBe(true)

  const plans = page.getByLabel('Select plan')
  const more = plans.locator('option[value=""]')
  async function checkSelection() {
    await expect(plans).toHaveValue(last.ID)
    await expect(plans.locator('option:checked')).toHaveText('Weekend')
    await expect(plans.locator('option[value="' + last.ID + '"]')).toHaveCount(1)
    await expect(page.locator('[data-path="People.0.Income"]')).toHaveValue('89,000')
    await expect(page.locator('[data-path="Spending"]')).toHaveValue('56,000')
    await expect(page.locator('[data-row="1"] td:last-child')).toHaveText('$33,000')
  }
  await page.reload()
  await checkSelection()
  await expect(more).toHaveText('Load more plans…')
  const secondPage = page.waitForResponse(r => r.url().endsWith('/plans?offset=100'))
  await plans.selectOption({ label: 'Load more plans…' })
  expect(await (await secondPage).json()).toEqual([
    { ID: last.ID, Name: last.Name, Revision: last.Revision + 1 }
  ])
  await expect(more).toHaveCount(0)
  await expect(plans.locator('option')).toHaveCount(101)
  await checkSelection()
})
