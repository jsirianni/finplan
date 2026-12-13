import { execFile } from 'node:child_process'
import { promisify } from 'node:util'
import { test, expect, signIn } from './auth-fixtures.mjs'

test('the asset example uses a key without browser credentials and preserves unrelated fields', async ({ page, url, ca }) => {
  await page.goto(url)
  await signIn(page, 'alice')
  const { View } = await (await page.request.get(url + '/api/v1/session')).json()
  const headers = { Origin: url, 'X-Finplan-View': View }
  const created = await page.request.post(url + '/api/v1/api-keys', { headers, data: { Name: 'Example' } })
  expect(created.status()).toBe(200)
  const { Secret } = await created.json()
  const run = (id = '') => promisify(execFile)(process.execPath, ['../scripts/add-asset.mjs'], {
    cwd: import.meta.dirname,
    env: { ...process.env, NODE_EXTRA_CA_CERTS: ca, FINPLAN_PUBLIC_URL: url, FINPLAN_API_KEY: Secret, FINPLAN_PLAN_ID: id }
  })

  const { stdout } = await run()
  const [{ ID, Name }] = JSON.parse(stdout)
  expect(Name).toBe('Baseline')
  const get = async () => (await page.request.get(url + '/api/v1/plans/' + ID, { headers })).json()
  const before = await get()
  const result = await run(ID)
  expect(result.stdout).toContain('Verified Example cash')
  const after = await get()
  expect(after).toEqual({
    ...before, Revision: before.Revision + 1,
    Assets: [...before.Assets, { Name: 'Example cash', Type: 'cash', Amount: 10000, Start: before.Year, Return: 0 }]
  })

  await expect(run(ID)).rejects.toThrow(/already exists/)
  expect(await get()).toEqual(after)
})
