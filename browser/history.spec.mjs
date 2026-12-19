import { test, expect, signIn } from './auth-fixtures.mjs'

test('history saves a delayed pension estimate exactly once before preview', async ({ page, url }) => {
  await page.goto(url)
  await signIn(page, 'alice')
  const path = url + '/api/v1/plans/' + await page.locator('#plans').inputValue()
  await page.locator('[data-group="Assets"] > summary').click()
  await page.locator('[data-asset="0"]').click()
  await page.locator('[data-path="Assets.0.Type"]').selectOption('pension')
  await page.getByText('Estimate Social Security').click()
  await page.getByLabel('Average annual earnings').fill('60000')
  await expect(page.locator('#status')).toHaveText('Saved')
  const events = []
  page.on('request', r => {
    if (r.url() === path && r.method() === 'PUT') events.push(r.postDataJSON().Assets[0].Amount)
    if (r.url() === path + '/revisions') events.push('history')
  })
  const pending = Promise.withResolvers()
  await page.route('**/benefit?*', route => pending.resolve(route))
  await page.getByRole('button', { name: 'Use estimate' }).click()
  const benefit = await pending.promise
  await page.getByLabel('Plan actions').click()
  await page.locator('#show-history').click()
  const history = page.locator('#history')
  await expect(history).toBeHidden()
  await benefit.fulfill({ json: { Amount: 2345600 } })
  await history.getByText('Revision 2', { exact: true }).click()
  await expect(history).toContainText('$23,456.00')
  expect(events).toEqual([2345600, 'history'])
  await history.getByRole('button', { name: 'Confirm restore of revision 2' }).click()
  await expect(history).toBeHidden()
  const { View } = await (await page.request.get(url + '/api/v1/session')).json()
  const saved = await page.request.get(path + '/revisions/3', { headers: { 'X-Finplan-View': View } })
  const { Historical, Current } = await saved.json()
  expect(Historical.Assets[0].Amount).toBe(2345600)
  expect(Current.Revision).toBe(4)
  expect(Current.Assets[0].Amount).toBe(0)
})

test('the changes filter distinguishes an empty state from literal Default', async ({ page, url }) => {
  await page.goto(url)
  await signIn(page, 'alice')
  const path = url + '/api/v1/plans/' + await page.locator('#plans').inputValue()
  const { View } = await (await page.request.get(url + '/api/v1/session')).json()
  const headers = { Origin: url, 'X-Finplan-View': View }
  const plan = await (await page.request.get(path, { headers })).json()
  expect(plan.State).toBe('')
  const edit = await page.request.put(path, { headers, data: { ...plan, State: 'Default', Spending: 100 } })
  expect(edit.status()).toBe(200)
  await page.getByLabel('Plan actions').click()
  await page.locator('#show-history').click()
  const history = page.locator('#history')
  await history.getByText('Revision 1', { exact: true }).click()
  await expect(history).toContainText('2 changed fields')
  await expect(history.locator('tbody tr:visible')).toHaveCount(2)
  const row = history.getByRole('row').filter({ hasText: 'State' })
  await expect(row.locator('td')).toHaveText(['State', '"Default"', 'Default (empty)'])
})

test('restore an agent edit without letting a stale tab overwrite it', async ({ page, url, context, request }) => {
  await page.goto(url)
  await signIn(page, 'alice')
  const api = url + '/api/v1/'
  const { View } = await (await page.request.get(api + 'session')).json()
  const headers = { Origin: url, 'X-Finplan-View': View }
  const issued = await page.request.post(api + 'api-keys', { headers, data: {
    Name: 'Edit fixture', LifetimeSeconds: 3600, Grants: ['plans:read', 'plans:write']
  } })
  const { Secret } = await issued.json()
  const path = api + 'plans/' + await page.locator('#plans').inputValue()
  const read = async () => (await page.request.get(path, { headers })).json()
  const original = await read()
  const edit = await request.patch(path + '/spending', {
    headers: { Authorization: 'Bearer ' + Secret }, data: { Revision: original.Revision, RetirementSpending: 98765 }
  })
  expect(edit.status()).toBe(200)
  const stale = await context.newPage()
  await stale.goto(url)
  await expect(stale.locator('#records [data-row="1"]')).toBeVisible()
  await page.getByLabel('Plan actions').click()
  await page.getByRole('button', { name: 'Revision history' }).click()
  const history = page.locator('#history')
  await expect(history).toContainText('API key')
  await history.getByText('Revision 1', { exact: true }).click()
  await expect(history).toContainText('$987.65')
  await history.getByRole('button', { name: 'Confirm restore of revision 1' }).click()
  await expect(history).toBeHidden()
  expect(await read()).toEqual({ ...original, Revision: 3 })
  const rejected = stale.waitForResponse(r => r.url() === path && r.request().method() === 'PUT')
  await stale.locator('[data-path="People.0.Income"]').fill('12000')
  expect((await rejected).status()).toBe(409)
  expect(await read()).toEqual({ ...original, Revision: 3 })
})

test('history waits for a pending save and invalidates a stale confirmation', async ({ page, url }) => {
  await page.goto(url)
  await signIn(page, 'alice')
  const path = url + '/api/v1/plans/' + await page.locator('#plans').inputValue()
  const { View } = await (await page.request.get(url + '/api/v1/session')).json()
  const headers = { Origin: url, 'X-Finplan-View': View }
  const gate = Promise.withResolvers()
  const started = Promise.withResolvers()
  await page.route(path, async route => {
    if (route.request().method() === 'PUT') {
      started.resolve()
      await gate.promise
    }
    await route.continue()
  })
  await page.locator('[data-path="People.0.Income"]').fill('14000')
  await started.promise
  await page.getByLabel('Plan actions').click()
  await page.locator('#show-history').click()
  const history = page.locator('#history')
  await expect(history).toBeHidden()
  gate.resolve()
  await history.getByText('Revision 1', { exact: true }).click()
  await expect(history).toContainText('$14,000.00')
  const edit = await page.request.patch(path + '/spending', { headers, data: { Revision: 2, Spending: 500000 } })
  expect(edit.status()).toBe(200)
  await history.getByRole('button', { name: 'Confirm restore of revision 1' }).click()
  await expect(history).toContainText('The plan changed')
  const saved = await (await page.request.get(path, { headers })).json()
  expect(saved.Revision).toBe(3)
  expect(saved.Spending).toBe(500000)
  expect(saved.People[0].Income).toBe(1400000)
})
