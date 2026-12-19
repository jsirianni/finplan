import { test, expect, signIn } from './auth-fixtures.mjs'

test.use({ connectedApp: true })

async function openApps(page, url) {
  await page.goto(url)
  await signIn(page, 'alice')
  await page.locator('#manage summary').click()
  await page.getByRole('button', { name: 'Connected apps' }).click()
  return page.getByRole('dialog', { name: 'Connected apps' })
}

test('owners review permissions, activity and disconnect on a phone', async ({ page, url }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const dialog = await openApps(page, url)
  const list = dialog.getByRole('list', { name: 'Your connections' })
  await expect(list).toContainText('example-app')
  await expect(list).toContainText('Read plans, run projections and estimate benefits')
  await expect(list.locator('time')).toHaveCount(3)
  const id = await list.getByText(/^Connection /).textContent()
  const used = await list.locator('time').last().getAttribute('datetime')
  expect(used).toMatch(/Z$/)
  expect(await dialog.evaluate(d => d.scrollWidth <= d.clientWidth)).toBe(true)
  const activity = dialog.getByRole('button', { name: 'Activity' })
  await activity.click()
  const history = dialog.getByRole('list', { name: 'App activity' })
  await expect(history).toContainText('list_plans · Success')
  await expect(history).toContainText(id)
  await expect(history).toContainText(used)
  await dialog.getByRole('button', { name: 'Apps', exact: true }).click()
  const disconnect = dialog.getByRole('button', { name: 'Disconnect' })
  page.once('dialog', d => d.dismiss())
  await disconnect.click()
  await expect(list).toContainText(id)
  page.once('dialog', d => d.accept())
  await disconnect.click()
  await expect(dialog.getByRole('status')).toHaveText('No connected apps')
  await activity.click()
  await expect(history).toContainText(id)
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await page.locator('#manage summary').click()
  await page.getByRole('button', { name: 'Sign out' }).click()
  await signIn(page, 'bob')
  await page.locator('#manage summary').click()
  await page.getByRole('button', { name: 'Connected apps' }).click()
  await expect(dialog.getByRole('status')).toHaveText('No connected apps')
  await activity.click()
  await expect(dialog.getByRole('status')).toHaveText('No recent activity')
})

test('consent survives sign-in and returns only to the registered callback', async ({ page, url, server }) => {
  const { redirect } = server
  // Check the loopback client's response without printing the code or state.
  async function checkReply(allowed) {
    await expect(page.getByRole('heading', { name: 'Callback received' })).toBeVisible()
    const target = new URL(page.url())
    const q = target.searchParams
    expect(target.origin + target.pathname === redirect && q.get('iss') === url && q.get('state') === 'test').toBe(true)
    expect(q.has('code')).toBe(allowed)
    expect(q.get('error')).toBe(allowed ? null : 'access_denied')
  }
  const query = new URLSearchParams({
    client_id: 'example-app', redirect_uri: redirect, response_type: 'code', resource: url + '/mcp',
    scope: 'plans:read projections:run', state: 'test', code_challenge_method: 'S256', code_challenge: 'A'.repeat(43)
  })
  const authorize = url + '/oauth/authorize?' + query
  await page.goto(authorize)
  await page.getByRole('link', { name: 'alice' }).click()
  const heading = page.getByRole('heading', { name: 'Connect example-app?' })
  await expect(heading).toBeVisible()
  await expect(page.getByText('alice@example.test')).toBeVisible()
  const duration = page.getByRole('combobox')
  await expect(duration).toHaveValue('2592000')
  await expect(duration.locator('option')).toHaveCount(6)
  const consent = page.waitForRequest(r => r.method() === 'POST' && r.url() === url + '/oauth/consent')
  await page.getByRole('button', { name: 'Cancel' }).click()
  expect(await (await consent).headerValue('origin')).toBe(url)
  await checkReply(false)
  await page.goto(authorize)
  await expect(heading).toBeVisible()
  await page.getByRole('checkbox', { name: /Read names/ }).uncheck()
  await duration.selectOption('900')
  await page.getByRole('button', { name: 'Allow access' }).click()
  await checkReply(true)
})

test('activity pages can retry and distinguish unknown tools and failures', async ({ page, url }) => {
  const dialog = await openApps(page, url)
  await expect(dialog.locator('li')).toHaveCount(1)
  const call = { ID: 'older', At: '2027-01-10T17:16:00Z', Tool: '', Outcome: 'denied' }
  await page.route('**/api/v1/mcp-activity', route => route.fulfill({ json: { Items: [call], NextCursor: 'older-1' } }))
  await page.route('**/api/v1/mcp-activity?cursor=older-1', route => route.fulfill({
    json: { Items: [{ ...call, Tool: 'get_plan', Outcome: 'failed' }], NextCursor: null }
  }))
  await page.route('**/api/v1/mcp-activity?cursor=older-1', route => route.abort(), { times: 1 })
  await dialog.getByRole('button', { name: 'Activity' }).click()
  await expect(dialog.locator('li')).toContainText('Unknown tool · Denied')
  const more = dialog.getByRole('button', { name: 'Load more activity' })
  await more.click()
  await expect(dialog.getByRole('alert')).toContainText('Unable to load')
  await more.click()
  await expect(dialog.locator('li')).toHaveCount(2)
  await expect(dialog.locator('li').last()).toContainText('get_plan · Failed')
  await expect(more).toBeHidden()
  await dialog.getByRole('button', { name: 'Refresh' }).click()
  await expect(dialog.locator('li')).toHaveCount(1)
})

test('partial permissions and a lost disconnect response do not misstate access', async ({ page, url }) => {
  const metadata = { CreatedAt: '2027-01-10T17:15:00Z', ExpiresAt: '2027-01-10T18:15:00Z', LastUsedAt: null }
  await page.route('**/api/v1/mcp-connections', route => route.fulfill({ json: [
    { ...metadata, ID: 'first', Client: 'reader', Grants: ['plans:read'] },
    { ...metadata, ID: 'second', Client: 'estimator', Grants: ['projections:run'] }
  ] }))
  const dialog = await openApps(page, url)
  const rows = dialog.getByRole('listitem')
  await expect(rows.first()).toContainText('Read plans')
  await expect(rows.last()).toContainText('Estimate benefits')
  await expect(rows).toHaveCount(2)
  await expect(dialog).not.toContainText('run projections')
  await expect(rows.last()).toContainText('Last recorded use None')
  await page.route('**/api/v1/mcp-connections/first', route => route.abort())
  page.once('dialog', d => d.accept())
  await rows.first().getByRole('button', { name: 'Disconnect' }).click()
  await expect(dialog.getByRole('alert')).toContainText('Unable to confirm disconnection')
  await expect(rows).toHaveCount(2)
  await dialog.getByRole('button', { name: 'Refresh' }).click()
  await expect(dialog.getByRole('alert')).toBeHidden()
})
