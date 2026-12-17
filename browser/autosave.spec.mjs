import { test, expect } from './fixtures.mjs'

async function watchPlan(page) {
  const selector = page.getByLabel('Select plan')
  const id = await selector.inputValue()
  const url = new URL('/api/v1/plans/' + id, page.url()).href
  const writes = []
  page.on('request', request => {
    if (request.method() === 'PUT' && request.url().includes('/api/v1/plans/')) {
      const plan = request.postDataJSON()
      writes.push([plan.ID, plan.Revision, plan.People[0].Income])
    }
  })
  const read = async () => {
    const response = await page.request.get(url)
    expect(response.ok()).toBe(true)
    return response.json()
  }
  const original = await read()
  const income = page.locator('[data-path="People.0.Income"]')
  const status = page.getByRole('status')
  const close = page.locator('[data-row="1"] td:last-child')
  async function checkReload(amount, revision) {
    await expect(status).toHaveText('Saved')
    await page.reload()
    await expect(selector).toHaveValue(id)
    await expect(income).toHaveValue(amount)
    await expect(close).toHaveText('$' + amount)
    expect((await read()).Revision).toBe(revision)
  }
  return { id, url, original, writes, read, income, status, close, checkReload }
}

test('a delayed save cannot mark a newer draft saved', async ({ page }) => {
  const { id, url, original, writes, read, income, status, close, checkReload } = await watchPlan(page)
  const firstCommitted = Promise.withResolvers()
  const releaseFirst = Promise.withResolvers()
  const releaseSecond = Promise.withResolvers()
  await page.route(url, async route => {
    const response = await route.fetch()
    firstCommitted.resolve(response)
    await releaseFirst.promise
    await route.fulfill({ response })
  }, { times: 1 })

  try {
    await income.fill('41000')
    expect((await firstCommitted.promise).ok()).toBe(true)
    await expect(status).toHaveText('Saving…')
    // Hold the next request before it reaches the server. The first
    // response may advance the revision, but only the first edit is durable.
    await page.route(url, async route => {
      await releaseSecond.promise
      await route.continue()
    }, { times: 1 })
    await income.fill('52000')
    await expect(status).toHaveText('Editing…')
    const second = page.waitForRequest(r => r.url() === url && r.method() === 'PUT')
    releaseFirst.resolve()
    await second
    await expect(status).toHaveText('Saving…')
    await expect(close).toHaveText('$52,000')
    expect((await read()).People[0].Income).toBe(4_100_000)
  } finally {
    releaseFirst.resolve()
    releaseSecond.resolve()
  }

  await checkReload('52,000', original.Revision + 2)
  expect(writes).toEqual([[id, original.Revision, 4_100_000], [id, original.Revision + 1, 5_200_000]])
})

test('an overloaded save leaves the successful preview editable for recovery', async ({ page }) => {
  const { id, url, original, writes, read, income, status, close, checkReload } = await watchPlan(page)
  const preview = page.waitForResponse('**/api/v1/project?*')
  const rejected = page.waitForResponse(r => r.url() === url && r.request().method() === 'PUT')
  await page.route(url, route => route.fulfill({
    status: 503, headers: { 'Retry-After': '1' },
    json: { error: 'Projections are busy. Please retry in one second.' }
  }), { times: 1 })
  await income.fill('63000')
  expect((await preview).ok()).toBe(true)
  expect((await rejected).status()).toBe(503)
  await expect(page.getByRole('alert')).toContainText('Projections are busy.')
  await expect(status).toHaveText('Unsaved')
  await expect(income).toHaveValue('63000')
  await expect(close).toHaveText('$63,000')
  expect(await read()).toEqual(original)

  await income.fill('64000')
  await expect(page.getByRole('alert')).toBeHidden()
  await checkReload('64,000', original.Revision + 1)
  expect(writes).toEqual([[id, original.Revision, 6_300_000], [id, original.Revision, 6_400_000]])
})
