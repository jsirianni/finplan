import { test, expect } from './fixtures.mjs'

// A two-year loan costs $1,000 a year. With flat pay and 10% inflation
// the account receives $3,000 then $2,800. Its initial half dollar
// exercises whole-dollar rounding in the chart, table and summaries.
async function seed(page) {
  const id = await page.getByLabel('Select plan').inputValue()
  const url = new URL('/api/v1/plans/' + id, page.url()).href
  const plan = await (await page.request.get(url)).json()
  const saved = await page.request.put(url, { data: {
    ...plan, Year: 2030, LifeAge: 34, Inflation: 1000, Spending: 200_000,
    People: [{ ...plan.People[0], Age: 32, Income: 600_000, Growth: 0 }],
    Assets: [{ Name: 'Savings', Type: 'cash', Amount: 1_000_050, Start: 2030, Return: 0 }],
    Liabilities: [{ Name: 'Car', Type: 'loan', Amount: 200_000, Start: 2030, Rate: 0, Duration: 2 }]
  } })
  expect(saved.ok()).toBe(true)
  await page.reload()
}

const opening = { heading: 'Opening · 2030 · Age 32', assets: '$10,001', debt: '$2,000', worth: '$8,001' }
const first = { heading: '2030 · Age 32', income: '$6,000', expenses: '$3,000' }
const last = { heading: '2031 · Age 33', debt: '$0', debtExact: '$0.00' }
const nominal = [
  opening,
  { ...first, assets: '$13,001', debt: '$1,000', worth: '$12,001',
    assetsExact: '$13,000.50', debtExact: '$1,000.00', flow: '$3,000.00' },
  { ...last, income: '$6,000', expenses: '$3,200', assets: '$15,801', worth: '$15,801',
    assetsExact: '$15,800.50', flow: '$2,800.00' }
]
// Flows use divisors 1 and 1.1. Closing balances use 1.1 and 1.21.
const real = [
  opening,
  { ...first, assets: '$11,819', debt: '$909', worth: '$10,910',
    assetsExact: '$11,818.64', debtExact: '$909.09', flow: '$3,000.00' },
  { ...last, income: '$5,455', expenses: '$2,909', assets: '$13,058', worth: '$13,058',
    assetsExact: '$13,058.26', flow: '$2,545.45' }
]

async function checkRows(page, rows) {
  const metric = name => page.locator('#metrics section').filter({ hasText: name }).locator('strong')
  await expect(metric('Current net worth')).toHaveText(opening.worth)
  await expect(metric('Ending net worth')).toHaveText(rows[2].worth)
  await expect(page.locator('#records tr[data-row]')).toHaveCount(3)
  for (const [i, row] of rows.entries()) {
    const record = page.locator('[data-row="' + i + '"]')
    await expect(record.locator('td:nth-child(n+4)')).toHaveText([
      row.income ?? '—', row.expenses ?? '—', i ? '$0' : '—', row.assets, row.debt, row.worth
    ])
    if (!i) continue
    const expand = record.getByRole('button')
    await expand.click()
    await expect(expand).toHaveAttribute('aria-expanded', 'true')
    const details = page.locator('#records .details')
    await expect(details).toContainText('Cash flow' + row.flow)
    await expect(details).toContainText('SavingsBalance' + row.assetsExact)
    await expect(details).toContainText('Balance' + row.debtExact)
    await expand.click()
  }
}

async function checkCharts(page, rows) {
  const chart = page.getByRole('img', { name: /Annual projection/ })
  const tip = chart.locator('#tip')
  for (const [name, series, start] of [
    ['Net worth', { 'Net worth': 'worth' }, 0],
    ['Balances', { Assets: 'assets', Liabilities: 'debt' }, 0],
    ['Cash flow', { 'Net income': 'income', Expenses: 'expenses' }, 1]
  ]) {
    const view = page.getByRole('button', { name, exact: true })
    await view.click()
    await expect(view).toHaveAttribute('aria-pressed', 'true')
    await expect(page.locator('#legend span')).toHaveText(Object.keys(series))
    async function checkTip(row) {
      await expect(tip).toBeVisible()
      await expect(tip.locator('strong')).toHaveText(row.heading)
      await expect(tip.locator('div')).toHaveText(Object.entries(series).map(([key, field]) => key + ' ' + row[field]))
    }
    // The left edge is the opening snapshot except in the cash-flow view.
    await chart.hover({ position: { x: 2, y: 50 } })
    await checkTip(rows[start])
    await chart.press('ArrowLeft')
    await checkTip(rows[start])
    for (const row of rows.slice(start + 1)) {
      await chart.press('ArrowRight')
      await checkTip(row)
    }
    await chart.press('ArrowRight')
    await checkTip(rows[2])
    await chart.press('ArrowLeft')
    await checkTip(rows[1])
    await chart.press('Escape')
    await expect(tip).toBeHidden()
  }
}

test('chart navigation, annual records and summaries agree in both dollar modes', async ({ page }) => {
  await seed(page)
  await expect(page.getByRole('button', { name: 'Future dollars' })).toHaveAttribute('aria-pressed', 'true')
  await checkRows(page, nominal)
  await checkCharts(page, nominal)

  const today = page.getByRole('button', { name: 'Today’s dollars' })
  const saved = page.waitForResponse(r => r.url().endsWith('/preferences') && r.request().method() === 'PUT')
  await today.click()
  expect((await saved).ok()).toBe(true)
  await expect(today).toHaveAttribute('aria-pressed', 'true')
  await checkRows(page, real)
  await checkCharts(page, real)

  await page.reload()
  await expect(today).toHaveAttribute('aria-pressed', 'true')
  await expect(page.locator('[data-row="2"] td:last-child')).toHaveText(real[2].worth)
})
