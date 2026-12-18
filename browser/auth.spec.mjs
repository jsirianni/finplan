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
    await expect(dialog).toContainText('all your current and future plans')
    await expect(dialog.locator('input:checked')).toHaveCount(2)
    await expect(dialog.getByLabel('Read plans')).toBeChecked()
    await expect(dialog.getByLabel('Run projections')).toBeChecked()
    await expect(dialog.locator('#create-key')).toBeDisabled()
    expect(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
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
  const submitted = page.waitForRequest(r => r.method() === 'POST' && r.url().endsWith('/api/v1/api-keys'))
  const first = await create('Agent <one>')
  expect((await submitted).postDataJSON()).toEqual({ Name: 'Agent <one>', Grants: ['plans:read', 'projections:run'] })
  const api = url + '/api/v1/'
  const session = await (await page.request.get(api + 'session')).json()
  const view = { 'X-Finplan-View': session.View }
  const read = async path => (await page.request.get(api + path, { headers: view })).json()
  const plans = await read('plans'), prefs = await read('preferences')
  const path = 'plans/' + prefs.Selected
  const plan = await read(path)
  const tool = await playwright.request.newContext({ ignoreHTTPSErrors: true, extraHTTPHeaders: { Authorization: 'Bearer ' + first } })
  try {
    expect(await (await tool.get(api + 'plans')).json()).toEqual(plans)
    expect(await (await tool.get(api + path)).json()).toEqual(plan)
    const changed = { ...plan, Spending: plan.Spending + 100 }
    expect((await tool.post(api + 'project?real=true', { data: changed })).status()).toBe(200)
    expect((await tool.get(api + 'benefit?age=67&years=30&earnings=5000000')).status()).toBe(200)
    for (const [method, route, data] of [
      ['PUT', path, changed], ['DELETE', path], ['POST', 'plans', { Name: 'New' }],
      ['POST', path + '/duplicate', { Name: 'Copy' }], ['GET', 'preferences'],
      ['PUT', 'preferences', { ...prefs, Real: !prefs.Real }]
    ]) {
      const response = await tool.fetch(api + route, { method, data })
      expect(response.status()).toBe(403)
    }
    expect(await read('plans')).toEqual(plans)
    expect(await read(path)).toEqual(plan)
    expect(await read('preferences')).toEqual(prefs)
  } finally {
    await tool.dispose()
  }
  await dialog.getByRole('button', { name: 'I saved it' }).click()
  await expect(page.locator('#secret')).toBeEmpty()
  await dialog.getByLabel('Key name').fill('Import')
  await dialog.getByLabel('Read plans').uncheck()
  await dialog.getByLabel('Run projections').uncheck()
  await expect(dialog.locator('#create-key')).toBeDisabled()
  await dialog.getByLabel('Delete plans').check()
  await expect(dialog).toContainText('No operations allowed')
  await expect(dialog).toContainText('Deleting also requires changing preferences')
  await dialog.getByRole('button', { name: 'Reset to Analyze' }).click()
  await expect(dialog.getByLabel('Delete plans')).not.toBeChecked()
  await dialog.getByLabel('Run projections').uncheck()
  await dialog.getByLabel('Write plans').check()
  await expect(dialog).toContainText('Saving can replace all inputs')
  await expect(dialog).toContainText('Creating a plan also requires changing preferences')
  const second = await create('Import')
  await page.keyboard.press('Escape')
  await expect(page.locator('#secret')).toBeEmpty()
  await open()
  const rows = dialog.getByRole('listitem')
  await expect(rows).toHaveCount(2)
  const agent = rows.filter({ hasText: 'Agent <one>' })
  await expect(agent).toContainText(first.slice(0, 11) + '…')
  await expect(agent).toContainText('Created')
  await expect(agent).toContainText('plans:read · projections:run')
  await expect(agent.locator('one')).toHaveCount(0)
  await expect(rows.filter({ hasText: 'Import' })).toContainText('plans:read · plans:write')
  expect(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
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

test('a saved delete-only key still explains its missing permission', async ({ page, url }) => {
  await page.goto(url)
  await signIn(page, 'alice')
  const dialog = page.locator('#keys')
  const open = async () => {
    await page.locator('#manage summary').click()
    await page.locator('#manage-keys').click()
  }
  await open()
  await dialog.getByLabel('Key name').fill('Delete only')
  await dialog.getByLabel('Read plans').uncheck()
  await dialog.getByLabel('Run projections').uncheck()
  await dialog.getByLabel('Delete plans').check()
  await dialog.locator('#create-key').click()
  await expect(dialog.locator('#disclosure')).toBeVisible()
  await dialog.locator('#close-keys').click()
  await expect(page.locator('#secret')).toBeEmpty()
  await open()
  const row = dialog.getByRole('listitem').filter({ hasText: 'Delete only' })
  await expect(row).toContainText('plans:delete')
  await expect(row).not.toContainText('preferences:write')
  await expect(row).toContainText('No operations allowed.')
  await expect(row).toContainText('Deleting also requires changing preferences')
})

test('key errors preserve the requested grants and damaged keys remain revocable', async ({ page, url }) => {
  await page.goto(url)
  await signIn(page, 'alice')
  const dialog = page.locator('#keys')
  const requests = []
  const fixture = { ID: 'damaged', Name: 'Broken', Masked: 'fp_damaged…', CreatedAt: '2026-06-01T00:00:00Z' }
  await page.route('**/api/v1/api-keys', route => {
    const request = route.request()
    if (request.method() === 'GET') return route.fulfill({ json: [
      { ...fixture, Grants: [], InvalidPermissions: true },
      { ...fixture, ID: 'unavailable', Name: 'Unknown' }
    ] })
    requests.push(request.postDataJSON())
    return route.fulfill({ status: 409, json: { error: 'Key limit reached' } })
  })
  await page.route('**/api/v1/api-keys/damaged', route => route.fulfill({ status: 204 }))
  await page.locator('#manage summary').click()
  await page.locator('#manage-keys').click()
  await expect(dialog).toContainText('Invalid permissions')
  await expect(dialog).toContainText('Permissions unavailable')
  page.once('dialog', d => d.accept())
  await dialog.getByRole('listitem').filter({ hasText: 'Broken' }).getByRole('button', { name: 'Revoke' }).click()
  await expect(dialog.getByRole('listitem')).toHaveCount(1)
  await dialog.getByLabel('Key name').fill('Read only')
  await dialog.getByLabel('Run projections').uncheck()
  await dialog.locator('#create-key').click()
  await expect(dialog.locator('#key-error')).toHaveText('Key limit reached')
  await expect(dialog.locator('#secret')).toBeEmpty()
  await expect(dialog.getByLabel('Run projections')).not.toBeChecked()
  expect(requests).toEqual([{ Name: 'Read only', Grants: ['plans:read'] }])
})