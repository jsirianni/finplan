import { execFile } from 'node:child_process'
import { promisify } from 'node:util'
import { test, expect, signIn } from './auth-fixtures.mjs'

test('the asset example discovers operations from OpenAPI and verifies a bearer-only update', async ({ page, url, ca }) => {
  await page.goto(url)
  await signIn(page, 'alice')
  const { View } = await (await page.request.get(url + '/api/v1/session')).json()
  const headers = { Origin: url, 'X-Finplan-View': View }
  const created = await page.request.post(url + '/api/v1/api-keys', { headers, data: { LifetimeSeconds: 3600, Name: 'Example', Grants: ['plans:read', 'plans:write'] } })
  expect(created.status()).toBe(200)
  const { Secret } = await created.json()
  const run = (id = '') => promisify(execFile)(process.execPath, ['../scripts/add-asset.mjs'], {
    cwd: import.meta.dirname,
    env: { ...process.env, NODE_EXTRA_CA_CERTS: ca, FINPLAN_SERVER_PUBLIC_URL: url, FINPLAN_API_KEY: Secret, FINPLAN_PLAN_ID: id }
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

test('plan listing stops at the last page and rejects repeated pages', async () => {
  const run = (mode, id = '') => promisify(execFile)(process.execPath,
    ['--import', './plan-list-fixture.mjs', '../scripts/add-asset.mjs'], {
      cwd: import.meta.dirname, timeout: 5000,
      env: { ...process.env, LIST_MODE: mode, FINPLAN_SERVER_PUBLIC_URL: 'https://fixture.invalid',
        FINPLAN_API_KEY: 'fake', FINPLAN_PLAN_ID: id }
    })

  expect(JSON.parse((await run('legacy')).stdout)).toHaveLength(100)
  await expect(run('legacy', 'missing')).rejects.toThrow(/not in your plan list/)
  await expect(run('repeat')).rejects.toThrow(/repeated plan ID/)
  await expect(run('repeat', 'missing')).rejects.toThrow(/repeated plan ID/)
  const paged = JSON.parse((await run('pages')).stdout)
  expect(paged.map(p => p.ID)).toEqual(Array.from({ length: 101 }, (_, i) => String(i)))
})
