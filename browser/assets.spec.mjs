import { test, expect } from './fixtures.mjs'

const assets = '[data-group="Assets"]'

test('asset editors track their records and expose invalid edits', async ({ page }) => {
  const group = page.locator(assets)
  const row = i => group.locator(`[data-asset="${i}"]`)
  const field = (i, key) => group.locator(`[data-path="Assets.${i}.${key}"]`)
  await group.locator('> summary').click()
  await expect(row(0)).toHaveAttribute('aria-expanded', 'false')
  await row(0).press('Enter')
  const name = 'Fictional investment account '.repeat(3)
  await field(0, 'Name').fill(name)
  await field(0, 'Amount').fill('oops')
  await row(0).click()
  await expect(field(0, 'Amount')).toBeFocused()
  await expect(field(0, 'Amount')).toHaveValue('oops')
  await field(0, 'Amount').fill('45000')
  await field(0, 'Return').fill('111')
  await row(0).click()
  await expect(page.getByRole('alert')).toContainText('asset 1')
  await expect(field(0, 'Return')).toBeVisible()
  await field(0, 'Return').fill('4')
  await row(0).press('Space')
  await expect(row(0)).toContainText('$45,000')
  await expect(row(0)).toContainText(name.trim())
  await group.getByText('Add asset').click()
  await expect(field(1, 'Type')).toBeFocused()
  await field(1, 'Type').selectOption('pension')
  await expect(row(0)).toHaveAttribute('aria-expanded', 'false')
  await group.getByText('Estimate Social Security').click()
  await group.getByLabel('Average annual earnings').fill('65000')
  await page.getByLabel('Joint planning').check()
  await expect(group.getByLabel('Average annual earnings')).toHaveValue('65000')
  await group.getByText('Use estimate').click()
  await expect(row(1)).toContainText(/\$[1-9].*\/yr/)
  await expect(page.getByRole('status')).toHaveText('Saved')
  await page.reload()
  await group.locator('> summary').click()
  await expect(group.locator('.asset-summary[aria-expanded="false"]')).toHaveCount(2)
  await expect(row(0)).toContainText('$45,000')
  await row(1).click()
  await row(0).click()
  page.once('dialog', dialog => dialog.accept())
  await group.getByLabel('Remove asset 1').click()
  await expect(row(0)).toHaveAttribute('aria-expanded', 'true')
  await expect(row(0)).toContainText('/yr')
  await expect(page.getByRole('status')).toHaveText('Saved')
  await expect(page.locator('[data-group="Liabilities"] .asset-summary')).toHaveCount(0)
})

for (const width of [1440, 390]) {
  test(`single-line portfolio at ${width}px`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width, height: 900 })
    if (width === 390) await page.getByRole('button', { name: 'Plan inputs' }).click()
    for (const section of ['Household', 'Accumulation']) {
      await page.locator(`[data-group="${section}"] > summary`).click()
    }
    const group = page.locator(assets)
    await group.locator('> summary').click()
    const examples = [
      ['equity', 'Index funds', 124500],
      ['cash', 'Emergency savings', 18000],
      ['retirement', 'Workplace retirement account with a very long name', 83250],
      ['property', 'Home', 310000],
      ['pension', 'Pension', 27600],
    ]
    for (const [i, [type, name, amount]] of examples.entries()) {
      const summary = group.locator(`[data-asset="${i}"]`)
      if (i) await group.getByText('Add asset').click()
      else await summary.click()
      const editor = group.locator(`#asset-${i}`)
      await editor.locator('select').selectOption(type)
      await editor.getByLabel('Name').fill(name)
      await editor.locator('[data-kind="usd"]').fill(String(amount))
      await summary.click()
      await expect(summary).toHaveAttribute('aria-expanded', 'false')
      expect(await summary.evaluate(el => el.offsetHeight)).toBeLessThanOrEqual(46)
    }
    await expect(page.getByRole('status')).toHaveText('Saved')
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)
    await group.scrollIntoViewIfNeeded()
    await page.screenshot({ path: testInfo.outputPath(`assets-${width}.png`) })
  })
}
