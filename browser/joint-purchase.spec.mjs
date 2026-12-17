import { test, expect } from './fixtures.mjs'

const household = {
  Year: '2030', Inflation: '0', State: 'IL', Spending: '54,840',
  'People.0.Age': '32', 'People.0.Income': '70,000', 'People.0.Growth': '0',
  'People.1.Age': '30', 'People.1.Income': '50,000', 'People.1.Growth': '0'
}
const savings = { Type: 'cash', Name: 'Savings', Amount: '50,000', Return: '0' }
const property = { Type: 'property', Name: 'Home', Start: '2031', Amount: '300,000', Return: '0' }
const loan = { Type: 'mortgage', Name: 'Mortgage', Start: '2031', Amount: '240,000', Rate: '5', Duration: '30' }
const down = { Type: 'expense', Name: 'Down payment', Start: '2031', Amount: '60,000', Rate: '0', Duration: '1' }

async function householdInputs(page, reload) {
  const section = name => page.locator('[data-group="' + name + '"] > summary').click()
  async function fields(prefix, inputs) {
    for (const [key, value] of Object.entries(inputs)) {
      const field = page.locator('[data-path="' + prefix + key + '"]:not([data-kind="age"])')
      if (reload) await expect(field).toHaveValue(value)
      else if (key === 'Type' || key === 'State') await field.selectOption(value)
      else await field.fill(value)
    }
  }
  for (const label of ['Joint planning', 'Use gross income']) {
    if (reload) await expect(page.getByLabel(label)).toBeChecked()
    else await page.getByLabel(label).check()
  }
  await fields('', household)
  await section('Assets')
  await page.locator('[data-asset="0"]').click()
  await fields('Assets.0.', savings)
  if (reload) await page.locator('[data-asset="1"]').click()
  else await page.getByRole('button', { name: 'Add asset' }).click()
  await fields('Assets.1.', property)
  await section('Liabilities')
  for (const [i, item] of [loan, down].entries()) {
    if (!reload) await page.getByRole('button', { name: 'Add liability' }).click()
    await fields('Liabilities.' + i + '.', item)
  }
}

async function checkPurchase(page) {
  const row = i => page.locator('[data-row="' + i + '"]')
  const details = page.locator('#records .details')
  const group = name => details.locator('> div').filter({ has: page.getByText(name, { exact: true }).and(page.locator('strong')) })

  await expect(page.locator('#metrics section').filter({ hasText: 'Current net worth' }).locator('strong')).toHaveText('$50,000')
  await expect(row(0).locator('td:nth-child(n+7)')).toHaveText(['$50,000', '$0', '$50,000'])
  await expect(row(1).locator('td:nth-child(n+7)')).toHaveText(['$90,000', '$0', '$90,000'])
  await row(1).getByRole('button', { name: '2030' }).click()
  await expect(details).not.toContainText(/Home|Mortgage|Down payment/)
  // Joint taxable wages are $87,800 after the $32,200 deduction.
  // Federal = 10% of $24,800 + 12% of $63,000. Illinois and payroll
  // use 4.95% and 7.65% of the combined $120,000, respectively.
  await expect(group('Income').locator('.row')).toHaveText([
    'Employment$120,000.00', 'FI income$0.00', 'Retirement income$0.00',
    'Gross (incl. pension)$120,000.00', 'Pension portion$0.00', 'Federal estimate$10,040.00',
    'State estimate$5,940.00', 'FICA estimate$9,180.00', 'Net income$94,840.00'
  ])
  await expect(group('Cash flow')).toContainText('Cash flow$40,000.00')
  await row(1).getByRole('button').click()

  // Annual payment = $240,000 × 5% / (1 − 1.05^-30). Only the first
  // cash flow also pays the $60,000 deposit. The house earns no return.
  for (const [i, year, principal, interest, balance, flow, savings, worth] of [
    [2, '2031', '$3,612.34', '$12,000.00', '$236,387.66', '-$35,612.34', '$54,387.66', '$118,000.00'],
    [3, '2032', '$3,792.96', '$11,819.38', '$232,594.70', '$24,387.66', '$78,775.32', '$146,180.62']
  ]) {
    const expand = row(i).getByRole('button', { name: year })
    await expand.click()
    await expect(group('Home')).toContainText('Balance$300,000.00')
    await expect(group('Savings')).toContainText('Balance' + savings)
    await expect(group('Mortgage').locator('.row')).toHaveText([
      'Expense$15,612.34', 'Principal' + principal, 'Interest' + interest, 'Balance' + balance
    ])
    if (i === 2) await expect(group('Down payment')).toContainText('Expense$60,000.00')
    else await expect(group('Down payment')).toHaveCount(0)
    await expect(group('Cash flow')).toContainText('Cash flow' + flow)
    await expect(row(i).locator('td:last-child')).toHaveAttribute('title', worth)
    await expand.click()
  }
}

test('joint earnings fund a scheduled home purchase and mortgage', async ({ page }) => {
  await householdInputs(page, false)
  await expect(page.getByRole('status')).toHaveText('Saved')
  await checkPurchase(page)
  await page.reload()
  await householdInputs(page, true)
  await checkPurchase(page)
})
