import { test, expect, serverEnv } from './fixtures.mjs'

test('the browser server ignores inherited Finplan settings', () => {
  const env = Object.freeze({
    FINPLAN_SERVER_PUBLIC_URL: 'http://127.0.0.1:8080',
    FinPlan_DB: 'production.db',
    FINPLAN_FUTURE_OPTION: 'enabled',
    PATH: 'bin',
  })
  expect(serverEnv(env)).toEqual({ PATH: 'bin' })
})

async function enterExample(page) {
  const field = path => page.locator('[data-path="' + path + '"]')
  const expand = name => page.locator('[data-group="' + name + '"] > summary').click()

  await field('People.0.Income').fill('90000')
  await field('Spending').fill('62000')
  await expand('Financial independence')
  await field('FISpending').fill('60000')
  await expand('Retirement')
  await field('RetirementSpending').fill('53000')
  await expand('Assets')
  await page.locator('[data-asset="0"]').click()
  await field('Assets.0.Amount').fill('64500')
  await field('Assets.0.Return').fill('5.8')
  await expect(page.getByRole('status')).toHaveText('Saved')
}

test('the example autosaves and restores the first annual close', { tag: '@smoke' }, async ({ page }) => {
  await expect(page.locator('#plans option:checked')).toHaveText('Baseline')
  const opening = page.locator('[data-row="0"] td:last-child')
  const close = page.locator('[data-row="1"] td:last-child')
  await expect(opening).toHaveText('$0')
  await enterExample(page)
  await expect(opening).toHaveText('$64,500')
  await expect(close).toHaveText('$96,241')

  await page.reload()
  await expect(close).toHaveText('$96,241')
  await page.locator('[data-row="1"] button').click()
  const details = page.locator('#records .details')
  await expect(details).toContainText('Growth$3,741.00')
  await expect(details).toContainText('Contributions$28,000.00')
})

test('plans, projections and theme survive a server restart', async ({ page, startServer }) => {
  await enterExample(page)
  await page.getByLabel('Plan actions').click()
  await page.getByRole('button', { name: 'Duplicate' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Plan name').fill('Second')
  await dialog.getByRole('button', { name: 'Duplicate' }).click()
  await expect(page.locator('#plans option:checked')).toHaveText('Second')
  const saved = page.waitForResponse(r => r.url().endsWith('/preferences') && r.request().method() === 'PUT')
  await page.locator('#theme').click()
  expect((await saved).ok()).toBeTruthy()

  await page.goto(await startServer())
  await expect(page.locator('#plans option')).toHaveText(['Baseline', 'Second'])
  await expect(page.locator('#plans option:checked')).toHaveText('Second')
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await expect(page.locator('[data-row="1"] td:last-child')).toHaveText('$96,241')
  await page.getByLabel('Select plan').selectOption({ label: 'Baseline' })
  await expect(page.locator('[data-row="0"] td:last-child')).toHaveText('$64,500')
})

test('changes to a duplicate leave the original plan intact', { tag: '@smoke' }, async ({ page }) => {
  await enterExample(page)
  await page.getByLabel('Plan actions').click()
  await page.getByRole('button', { name: 'Duplicate' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Plan name').fill('Later FI')
  await dialog.getByRole('button', { name: 'Duplicate' }).click()

  const selected = page.locator('#plans option:checked')
  const includeFI = page.getByLabel('Include FI phase')
  const readiness = page.locator('#metrics section').filter({ hasText: 'FI readiness' })
  await expect(selected).toHaveText('Later FI')
  await expect(page.locator('[data-row="1"] td:last-child')).toHaveText('$96,241')
  await includeFI.uncheck()
  await expect(page.getByRole('status')).toHaveText('Saved')
  await expect(readiness).toContainText('Age 60')

  await page.getByLabel('Select plan').selectOption({ label: 'Baseline' })
  await expect(includeFI).toBeChecked()
  await expect(readiness).toContainText('Unreached')
  await page.getByLabel('Select plan').selectOption({ label: 'Later FI' })
  await expect(includeFI).not.toBeChecked()
  await expect(readiness).toContainText('Age 60')
})

test('an invalid loan term blocks switching until corrected', async ({ page }) => {
  await page.getByRole('button', { name: 'New plan' }).click()
  await page.getByLabel('Plan name').fill('Loan')
  await page.getByRole('button', { name: 'Create' }).click()
  const selected = page.locator('#plans option:checked')
  await expect(selected).toHaveText('Loan')
  await page.locator('[data-group="Liabilities"] > summary').click()
  await page.getByRole('button', { name: 'Add liability' }).click()
  const duration = page.getByLabel('Duration in years')
  await duration.fill('0')
  await expect(page.getByRole('alert')).toContainText('duration')
  await expect(page.getByRole('status')).toHaveText('Unsaved')
  const plans = page.getByLabel('Select plan')
  await plans.selectOption({ label: 'Baseline' })
  await expect(selected).toHaveText('Loan')
  await duration.fill('5')
  await expect(page.getByRole('status')).toHaveText('Saved')
  await expect(page.getByRole('alert')).toBeHidden()
  await plans.selectOption({ label: 'Baseline' })
  await expect(duration).toHaveCount(0)
})

test('mobile inputs collapse and the annual table scrolls horizontally', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const toggle = page.getByRole('button', { name: 'Plan inputs' })
  const age = page.getByLabel('Current age')
  await expect(age).toBeHidden()
  await toggle.click()
  await expect(age).toBeVisible()
  await toggle.click()
  await expect(age).toBeHidden()
  const table = page.locator('.annual .scroll')
  await expect(table).toHaveCSS('overflow-x', 'auto')
  expect(await table.evaluate(el => el.scrollWidth > el.clientWidth)).toBe(true)
})

test('a busy preview never pairs the previous projection with the selected plan', async ({ page }) => {
  await page.getByRole('button', { name: 'New plan' }).click()
  await page.getByLabel('Plan name').fill('Empty plan')
  await page.getByRole('button', { name: 'Create' }).click()
  const plans = page.getByLabel('Select plan')
  await expect(page.locator('#plans option:checked')).toHaveText('Empty plan')
  await plans.selectOption({ label: 'Baseline' })
  await enterExample(page)
  const opening = page.locator('[data-row="0"] td:last-child')
  await expect(opening).toHaveText('$64,500')
  await page.route('**/api/v1/project?*', route => route.fulfill({
    status: 503, headers: { 'Retry-After': '1' }, json: { error: 'Projections are busy.' }
  }), { times: 1 })
  const selection = Promise.withResolvers()
  await page.route('**/api/v1/preferences', async route => {
    await selection.promise
    await route.continue()
  }, { times: 1 })
  await plans.selectOption({ label: 'Empty plan' })
  await expect(page.getByRole('alert')).toContainText('Projections are busy.')
  await expect(page.locator('#plans option:checked')).toHaveText('Empty plan')
  await expect(page.locator('#metrics strong').first()).toBeHidden()
  await expect(page.locator('#plot')).toBeHidden()
  await expect(opening).toBeHidden()
  const retry = page.getByRole('button', { name: 'Retry preview' })
  try {
    await expect(retry).toBeDisabled()
  } finally {
    selection.resolve()
  }
  await retry.click()
  await expect(page.getByRole('alert')).toBeHidden()
  await expect(page.locator('#metrics strong').first()).toHaveText('$0')
  await expect(page.locator('#empty-chart')).toBeVisible()
  await expect(opening).toHaveText('$0')
  await page.reload()
  await expect(page.locator('#plans option:checked')).toHaveText('Empty plan')
  await expect(opening).toHaveText('$0')
})
