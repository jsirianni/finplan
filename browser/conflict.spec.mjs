import { test, expect } from './fixtures.mjs'

test('a stale tab keeps its draft until the user discards it', async ({ page, context }) => {
  // Leave Baseline available as a switch target.
  await page.getByRole('button', { name: 'New plan' }).click()
  await page.getByLabel('Plan name').fill('Shared')
  const selected = page.waitForResponse(r => r.url().endsWith('/preferences') && r.request().method() === 'PUT')
  await page.getByRole('button', { name: 'Create' }).click()
  expect((await selected).ok()).toBe(true)

  const id = await page.getByLabel('Select plan').inputValue()
  const path = '/api/v1/plans/' + id
  const response = (tab, method) => tab.waitForResponse(r => r.url().endsWith(path) && r.request().method() === method)
  const income = tab => tab.locator('[data-path="People.0.Income"]')
  const stale = await context.newPage()
  const loading = response(stale, 'GET')
  await stale.goto(page.url())
  const original = await (await loading).json()
  await expect(stale.locator('#plans option:checked')).toHaveText('Shared')
  await expect(stale.locator('[data-row="1"] td:last-child')).toHaveText('$0')

  const saving = response(page, 'PUT')
  await income(page).fill('81000')
  const winner = await (await saving).json()
  expect(winner.Revision).toBe(original.Revision + 1)
  expect(winner.People[0].Income).toBe(8_100_000)
  await expect(page.getByRole('status')).toHaveText('Saved')

  const conflict = response(stale, 'PUT')
  await income(stale).fill('92000')
  const rejected = await conflict
  expect(rejected.status()).toBe(409)
  expect(rejected.request().postDataJSON().Revision).toBe(original.Revision)
  async function expectDraft() {
    await expect(stale.getByRole('alert')).toContainText('changed in another window')
    await expect(stale.getByRole('status')).toHaveText('Unsaved')
    await expect(income(stale)).toHaveValue(/^92,?000$/)
    await expect(stale.getByLabel('Select plan')).toHaveValue(id)
  }
  await expectDraft()

  // Switching flushes the pending draft and must also respect the conflict.
  const retry = response(stale, 'PUT')
  await stale.getByLabel('Select plan').selectOption({ label: 'Baseline' })
  expect((await retry).status()).toBe(409)
  await expectDraft()

  const discard = stale.waitForEvent('dialog').then(async dialog => {
    expect(dialog.type()).toBe('beforeunload')
    await dialog.accept()
  })
  const reloading = response(stale, 'GET')
  await Promise.all([discard, stale.reload()])
  expect(await (await reloading).json()).toEqual(winner)
  await expect(income(stale)).toHaveValue('81,000')
  await expect(stale.getByRole('status')).toHaveText('Saved')
})
