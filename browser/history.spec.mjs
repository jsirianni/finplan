import { test, expect, signIn } from './auth-fixtures.mjs'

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
