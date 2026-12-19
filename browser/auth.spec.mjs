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
  await expect(page.locator('#manage-apps')).toHaveAttribute('hidden', '')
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
  expect((await submitted).postDataJSON()).toEqual({ Name: 'Agent <one>', LifetimeSeconds: 2592000, Grants: ['plans:read', 'projections:run'] })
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

for (const action of ['Escape', 'I saved it']) {
  test(`a slow list refresh allows secret dismissal with ${action}`, async ({ page, url }) => {
    await page.goto(url)
    await signIn(page, 'alice')
    await page.locator('#manage summary').click()
    await page.locator('#manage-keys').click()
    const dialog = page.locator('#keys')
    await dialog.getByLabel('Key name').fill('Trial')
    const pending = Promise.withResolvers()
    await page.route('**/api/v1/api-keys', route => {
      if (route.request().method() === 'GET') return pending.resolve(route)
      return route.continue()
    })
    await dialog.locator('#create-key').click()
    const refresh = await pending.promise
    await expect(dialog.locator('#secret')).not.toBeEmpty()
    if (action === 'Escape') await page.keyboard.press('Escape')
    else await dialog.getByRole('button', { name: action }).click()
    await expect(dialog.locator('#secret')).toBeEmpty()
    const finished = page.waitForResponse(r => r.request() === refresh.request())
    await refresh.continue()
    await (await finished).finished()
    if (action === 'Escape') {
      await expect(dialog).toBeHidden()
      await expect(dialog.locator('#key-list li')).toHaveCount(0)
    } else {
      await expect(dialog.locator('#key-list')).toContainText('Trial')
    }
    await expect(dialog.locator('#secret')).toBeEmpty()
    await expect(dialog.locator('#disclosure')).toBeHidden()
  })
}

test('only successful empty responses show the key and activity empty states', async ({ page, url }) => {
  await page.goto(url)
  await signIn(page, 'alice')
  await page.locator('#manage summary').click()
  const dialog = page.locator('#keys')
  for (const [button, path, message] of [
    ['#manage-keys', 'api-keys', 'No keys to show'],
    ['#show-activity', 'api-key-activity', 'No recent activity']
  ]) {
    const pending = Promise.withResolvers()
    await page.route('**/api/v1/' + path, route => pending.resolve(route), { times: 1 })
    await page.locator(button).click()
    const firstPage = await pending.promise
    await expect(dialog.locator('#key-updated')).toHaveText('Loading…')
    await expect(dialog.getByText(message)).toBeHidden()
    await firstPage.abort()
    await expect(dialog.getByRole('alert')).toContainText('Unable to load')
    await expect(dialog.getByText(message)).toBeHidden()
    await dialog.getByRole('button', { name: 'Retry' }).click()
    await expect(dialog.getByText(message)).toBeVisible()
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
  let revoked = false
  const fixture = { Status: 'invalid', ID: 'damaged', Name: 'Broken', Masked: 'fp_damaged…', CreatedAt: '2026-06-01T00:00:00Z' }
  await page.route('**/api/v1/api-keys', route => {
    const request = route.request()
    if (request.method() === 'GET') return route.fulfill({ json: [
      ...revoked ? [] : [{ ...fixture, Grants: [], InvalidPermissions: true }],
      { ...fixture, ID: 'unavailable', Name: 'Unknown' }
    ] })
    requests.push(request.postDataJSON())
    return route.fulfill({ status: 409, json: { error: 'Key limit reached' } })
  })
  await page.route('**/api/v1/api-keys/damaged', route => { revoked = true; return route.fulfill({ status: 204 }) })
  await page.locator('#manage summary').click()
  await page.locator('#manage-keys').click()
  await expect(dialog).toContainText('Invalid permissions')
  await expect(dialog).toContainText('Permissions unavailable')
  await page.route('**/api/v1/api-keys', route => route.abort(), { times: 1 })
  await dialog.locator('#refresh-keys').click()
  await expect(dialog.getByRole('alert')).toContainText('out of date')
  await expect(dialog.getByRole('listitem')).toHaveCount(2)
  page.once('dialog', d => d.accept())
  await dialog.getByRole('listitem').filter({ hasText: 'Broken' }).getByRole('button', { name: 'Revoke' }).click()
  await expect(dialog.getByRole('listitem')).toHaveCount(1)
  await dialog.getByLabel('Key name').fill('Read only')
  await dialog.getByLabel('Run projections').uncheck()
  await dialog.locator('#create-key').click()
  await expect(dialog.locator('#key-error')).toHaveText('Key limit reached')
  await expect(dialog.locator('#secret')).toBeEmpty()
  await expect(dialog.getByLabel('Run projections')).not.toBeChecked()
  expect(requests).toEqual([{ Name: 'Read only', LifetimeSeconds: 2592000, Grants: ['plans:read'] }])
})
test('temporary key expires while its owner can still inspect activity', async ({ page, request, url, server }) => {
  await page.setViewportSize({ width: 375, height: 812 })
  await page.goto(url)
  await signIn(page, 'alice')
  await page.locator('#manage summary').click()
  await page.locator('#manage-keys').click()
  const keys = page.locator('#keys')
  const lifetime = keys.getByLabel('Key lifetime')
  await expect(lifetime).toHaveValue('2592000')
  await lifetime.selectOption('900')
  await keys.locator('#key-analyze').click()
  await expect(lifetime).toHaveValue('900')
  await keys.getByLabel('Key name').fill('Trial')
  await keys.locator('#create-key').click()
  await expect(keys.locator('#secret')).not.toBeEmpty()
  const headers = { Authorization: 'Bearer ' + await keys.locator('#secret').textContent() }
  await keys.locator('#dismiss-key').click()
  await expect(keys).toContainText('Never used')
  const path = url + '/api/v1/preferences'
  expect((await request.get(path, { headers })).status()).toBe(403)
  await server.advance()
  expect((await request.get(path, { headers })).status()).toBe(401)
  await keys.locator('#refresh-keys').click()
  await expect(keys.locator('#key-list')).toContainText('Expired')
  await expect(keys.locator('#key-list time')).toHaveCount(3)
  await expect(keys.getByText('Revoke')).toHaveCount(0)
  await keys.locator('#show-activity').click()
  await expect(keys.locator('#activity-list li')).toHaveCount(3)
  await expect(keys).toContainText('Expired automatically')
  await expect(keys).toContainText('Denied (403)')
  await expect(keys.locator('#secret')).toBeEmpty()
  expect(await keys.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
})

test('activity can page, retry and refresh without redisplaying a secret', async ({ page, url }) => {
  await page.goto(url)
  await signIn(page, 'alice')
  const dialog = page.locator('#keys')
  let fail = false
  await page.route('**/api/v1/api-key-activity*', route => {
    if (fail) return route.abort()
    const second = new URL(route.request().url()).searchParams.get('cursor') === 'next'
    return route.fulfill({ json: {
      Items: [{
        Type: second ? 'issued' : 'revoked', KeyID: 'same-prefix-' + (second ? 'old' : 'new'),
        At: '2027-01-10T17:15:00Z', Outcome: 'success', Status: null, OperationID: null, Route: null
      }],
      NextCursor: second ? null : 'next'
    } })
  })
  await page.locator('#manage summary').click()
  await page.locator('#manage-keys').click()
  await dialog.locator('#show-activity').click()
  const rows = dialog.locator('#activity-list li')
  await expect(rows).toContainText('same-prefix-new')
  await dialog.locator('#more-activity').click()
  await expect(rows).toHaveCount(2)
  await expect(rows.last()).toContainText('same-prefix-old')
  await expect(dialog.locator('#more-activity')).toBeHidden()
  fail = true
  await dialog.locator('#refresh-keys').click()
  await expect(dialog.getByRole('alert')).toContainText('out of date')
  await expect(rows).toHaveCount(2)
  fail = false
  await dialog.getByRole('button', { name: 'Retry' }).click()
  await expect(rows).toHaveCount(1)
  await dialog.locator('#close-keys').click()
  await expect(rows).toHaveCount(0)
})
