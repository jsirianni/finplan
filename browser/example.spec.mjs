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
  const activity = await (await page.request.get(url + '/api/v1/api-key-activity', { headers })).json()
  expect(activity.Items.filter(item => item.OperationID === 'addAsset')).toHaveLength(1)
  expect(activity.Items.some(item => item.OperationID === 'savePlan')).toBe(false)
  const after = await get()
  expect(after).toEqual({
    ...before, Revision: before.Revision + 1,
    Assets: [...before.Assets, { Name: 'Example cash', Type: 'cash', Amount: 10000, Start: before.Year, Return: 0 }]
  })

  await expect(run(ID)).rejects.toThrow(/already exists/)
  expect(await get()).toEqual(after)
})

function runFixture(mode, id = '') {
  return promisify(execFile)(process.execPath,
    ['--import', './plan-list-fixture.mjs', '../scripts/add-asset.mjs'], {
      cwd: import.meta.dirname, timeout: 5000,
      env: { ...process.env, LIST_MODE: mode, FINPLAN_SERVER_PUBLIC_URL: 'https://fixture.invalid',
        FINPLAN_API_KEY: 'fake', FINPLAN_PLAN_ID: id }
    })
}

test('plan listing stops at the last page and rejects repeated pages', async () => {
  expect(JSON.parse((await runFixture('legacy')).stdout)).toHaveLength(100)
  await expect(runFixture('legacy', 'missing')).rejects.toThrow(/not in your plan list/)
  await expect(runFixture('repeat')).rejects.toThrow(/repeated plan ID/)
  await expect(runFixture('repeat', 'missing')).rejects.toThrow(/repeated plan ID/)
  const paged = JSON.parse((await runFixture('pages')).stdout)
  expect(paged.map(p => p.ID)).toEqual(Array.from({ length: 101 }, (_, i) => String(i)))
})

test('the asset example reconciles uncertain outcomes without repeating an append', async () => {
  for (const mode of ['timeout', 'unknown']) {
    const result = await runFixture(mode, '0')
    expect(result.stderr).toContain('without retrying')
    expect(result.stdout).toContain('Verified Example cash at revision 8')
  }
  await expect(runFixture('conflict', '0')).rejects.toThrow(/Edit conflict \(409\)/)
  for (const mode of ['lost', 'changed', 'wrong-position']) {
    await expect(runFixture(mode, '0')).rejects.toThrow(/Could not verify the append/)
  }
})
