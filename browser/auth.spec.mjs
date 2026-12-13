import { test, expect, signIn } from './auth-fixtures.mjs'

test('switching accounts clears other tabs and isolates plans and preferences', async ({ page, context, url }) => {
  const signOut = async () => {
    await page.locator('#manage summary').click()
    await page.getByRole('button', { name: 'Sign out' }).click()
    await expect(page.getByRole('link', { name: 'Sign in with Google' })).toBeVisible()
    await expect(page.locator('#plans')).toHaveCount(0)
  }
  await page.goto(url)
  await signIn(page, 'alice')
  await page.locator('[data-action="new"]').click()
  await page.locator('#name').fill('Alice private')
  await page.locator('#submit').click()
  await expect(page.locator('#plans option:checked')).toHaveText('Alice private')
  await expect(page.locator('nav')).not.toHaveAttribute('inert')
  for (const selector of ['#theme', '[data-real="true"]']) {
    const saved = page.waitForResponse(r => r.url().endsWith('/preferences') && r.request().method() === 'PUT')
    await page.locator(selector).click()
    expect((await saved).ok()).toBeTruthy()
  }
  const other = await context.newPage()
  await other.goto(url)
  await expect(other.locator('#plans option:checked')).toHaveText('Alice private')
  await signOut()
  await expect(other.getByRole('link', { name: 'Sign in with Google' })).toBeVisible()
  await signIn(page, 'bob')
  await expect(page.locator('#plans option')).toHaveText(['Baseline'])
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light')
  await expect(page.locator('[data-real="true"]')).toHaveAttribute('aria-pressed', 'false')
  await signOut()
  await signIn(page, 'alice')
  await expect(page.locator('#plans option:checked')).toHaveText('Alice private')
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await expect(page.locator('[data-real="true"]')).toHaveAttribute('aria-pressed', 'true')
})

// Revoke the session without broadcasting logout to the page.
async function revoke(page, url) {
  const info = await (await page.request.get(url + '/api/v1/session')).json()
  const logout = await page.request.post(url + '/api/v1/logout', {
    headers: { Origin: url, 'X-Finplan-View': info.View }
  })
  expect(logout.status()).toBe(204)
}

for (const offset of [-120_000, 120_000]) {
  test('one-minute expiry with browser offset ' + offset + 'ms', async ({ page, url }) => {
    await page.clock.install({ time: new Date(Date.now() + offset) })
    await page.goto(url)
    await signIn(page, 'alice')
    await revoke(page, url)
    await page.clock.fastForward(30_000)
    await expect(page.locator('#records [data-row="1"]')).toBeVisible()
    await page.clock.fastForward(31_000)
    await expect(page.getByRole('link', { name: 'Sign in with Google' })).toBeVisible()
    await expect(page.locator('#plans')).toHaveCount(0)
  })
}

test('a resumed tab rechecks the session before showing its plan', async ({ page, url }) => {
  await page.goto(url)
  await signIn(page, 'alice')
  const resume = () => page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  const checked = page.waitForResponse(r => r.url().endsWith('/api/v1/session'))
  await resume()
  expect((await checked).status()).toBe(200)
  await expect(page.locator('#records [data-row="1"]')).toBeVisible()
  await revoke(page, url)
  await resume()
  await expect(page.getByRole('link', { name: 'Sign in with Google' })).toBeVisible()
  await expect(page.locator('#plans')).toHaveCount(0)
})

test('named API keys show the secret once and revoke independently', async ({ page, url, playwright }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto(url)
  await signIn(page, 'alice')
  const dialog = page.getByRole('dialog', { name: 'API keys' })
  const open = async () => {
    await page.locator('#manage summary').click()
    await page.getByRole('button', { name: 'API keys' }).click()
    await expect(dialog).toContainText('full access to your financial data')
  }
  const create = async name => {
    await dialog.getByLabel('Key name').fill(name)
    await dialog.getByRole('button', { name: 'Create key' }).click()
    await expect(dialog.getByText('Save this key now')).toBeVisible()
    const secret = await dialog.locator('code').textContent()
    expect(secret.length).toBeGreaterThan(40)
    return secret
  }
  await open()
  const first = await create('Agent <one>')
  await dialog.getByRole('button', { name: 'I saved it' }).click()
  await expect(page.locator('#secret')).toBeEmpty()
  const second = await create('Import')
  await page.keyboard.press('Escape')
  await expect(page.locator('#secret')).toBeEmpty()
  await open()
  const rows = dialog.getByRole('listitem')
  await expect(rows).toHaveCount(2)
  const agent = rows.filter({ hasText: 'Agent <one>' })
  await expect(agent).toContainText(first.slice(0, 11) + '…')
  await expect(agent).toContainText('Created')
  await expect(page.locator('#secret')).toBeEmpty()
  page.once('dialog', d => d.accept())
  await agent.getByRole('button', { name: 'Revoke' }).click()
  await expect(rows).toHaveCount(1)
  await expect(rows).toContainText('Import')
  const client = await playwright.request.newContext({ ignoreHTTPSErrors: true })
  try {
    for (const [secret, status] of [[first, 401], [second, 200]]) {
      const response = await client.get(url + '/api/v1/plans', { headers: { Authorization: 'Bearer ' + secret } })
      expect(response.status()).toBe(status)
    }
  } finally {
    await client.dispose()
  }
})
