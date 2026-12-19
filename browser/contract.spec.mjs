import SwaggerParser from '@apidevtools/swagger-parser'
import Ajv from 'ajv/dist/2020.js'
import addFormats from 'ajv-formats'
import { test, expect, signIn } from './auth-fixtures.mjs'

test.use({ connectedApp: true })

test('a hosted client can use every documented operation and decode its responses', async ({ page, request, url }) => {
  // The isolated request fixture never shares the browser's session cookies.
  const raw = await request.get(url + '/openapi.json')
  expect(raw.status()).toBe(200)
  const api = await SwaggerParser.validate(await raw.json(), { resolve: { external: false } })
  const ajv = addFormats(new Ajv({ strict: true }))
  const operations = new Map()
  for (const [path, item] of Object.entries(api.paths)) {
    for (const [method, op] of Object.entries(item)) {
      operations.set(op.operationId, { method: method.toUpperCase(), path, op })
    }
  }

  const session = { Origin: url }
  const tested = new Set()
  let key
  async function call(name, { id, data, params, status = 200 } = {}) {
    tested.add(name)
    const { method, path, op } = operations.get(name)
    const bearer = op.security.some(scheme => 'BearerAuth' in scheme)
    const client = bearer ? request : page.request
    const headers = bearer ? { Authorization: 'Bearer ' + key } : session
    const res = await client.fetch(url + path.replace('{id}', encodeURIComponent(id)).replace('{position}','0').replace('{revision}','1'), { method, headers, data, params })
    expect(res.status(), name).toBe(status)
    expect(op.responses[status], name).toBeDefined()
    if (status === 204) {
      expect(await res.text()).toBe('')
      return
    }
    const media = res.headers()['content-type'].split(';')[0]
    const value = media === 'application/json' ? await res.json() : await res.text()
    const validate = ajv.compile(op.responses[status].content[media].schema)
    expect(validate(value), name + ': ' + ajv.errorsText(validate.errors)).toBe(true)
    return value
  }

  await page.goto(url)
  await signIn(page, 'alice')
  const info = await call('getSession')
  expect(info.MCP).toBe(true)
  session['X-Finplan-View'] = info.View
  const [app] = await call('listMcpConnections')
  expect(app.Grants).toEqual(['plans:read', 'projections:run'])
  expect(await call('listMcpActivity')).toEqual({
    Items: [{ ID: app.ID, At: app.LastUsedAt, Tool: 'list_plans', Outcome: 'success' }], NextCursor: null
  })
  await call('disconnectMcp', { id: app.ID, status: 204 })
  await call('disconnectMcp', { id: app.ID, status: 404 })
  expect(await call('listMcpConnections')).toEqual([])
  const issuance = operations.get('createApiKey').op
  const validRequest = ajv.compile(issuance.requestBody.content['application/json'].schema)
  const validResponse = ajv.compile(issuance.responses[200].content['application/json'].schema)
  const limited = ['plans:delete']
  for (const data of [
    { Name: 'Missing lifetime', Grants: limited }, { LifetimeSeconds: 1, Name: 'Too short', Grants: limited },
    { LifetimeSeconds: 3600, Name: 'Missing grants' }, { LifetimeSeconds: 3600, Name: 'Empty', Grants: [] },
    { LifetimeSeconds: 3600, Name: 'Embedded\nnewline', Grants: limited }, { LifetimeSeconds: 3600, Name: 'x'.repeat(81), Grants: limited }
  ]) {
    expect(validRequest(data)).toBe(false)
    const error = await call('createApiKey', { data, status: 400 })
    expect('Secret' in error).toBe(false)
  }
  expect(await call('listApiKeys')).toEqual([])
  const label = 'x'.repeat(80)
  const data = { LifetimeSeconds: 3600, Name: '  ' + label + '  ', Grants: limited }
  expect(validRequest(data)).toBe(true)
  const restricted = await call('createApiKey', { data })
  expect(restricted.Name).toBe(label)
  expect(restricted.Grants).toEqual(limited)
  expect(validResponse({ ...restricted, Grants: [] })).toBe(false)
  const [listed] = await call('listApiKeys')
  const validList = ajv.compile(operations.get('listApiKeys').op.responses[200].content['application/json'].schema)
  expect(validList([{ ...listed, Grants: [] }])).toBe(false)
  expect(validList([{ ...listed, Grants: [], InvalidPermissions: true }])).toBe(true)
  expect(validList([{ ...listed, InvalidPermissions: true }])).toBe(false)
  key = restricted.Secret
  expect(await call('listPlans', { status: 403 })).toBe('insufficient API key permissions\n')
  const Grants = ['plans:read', 'projections:run', 'plans:write', 'plans:delete', 'preferences:read', 'preferences:write']
  const created = await call('createApiKey', { data: { LifetimeSeconds: 3600, Name: 'Contract test', Grants } })
  expect(created.Grants).toEqual(Grants)
  key = created.Secret
  const keys = await call('listApiKeys')
  expect(keys.every(k => !('Secret' in k))).toBe(true)
  expect(keys.find(k => k.ID === created.ID).Grants).toEqual(Grants)

  const { ID: id } = await call('createPlan', { data: { Name: 'Test' } })
  await call('listPlans')
  const plan = await call('getPlan', { id })
  await call('savePlan', { id, data: plan })
  await call('savePlan', { id, data: plan, status: 409 })
  await call('projectPlan', { data: plan })
  let Revision = 2
  const edit = async (name, fields = {}) => {
    const result = await call(name, { id, data: { Revision, ...fields } })
    expect(result.Revision).toBe(++Revision)
  }
  await edit('addAsset', { Asset: { Name: 'Cash', Type: 'cash', Amount: 10000, Start: plan.Year, Return: 0 } })
  await edit('updateAsset', { Asset: { Amount: 1 } })
  await edit('removeAsset')
  await edit('addLiability', { Liability: { Name: 'Debt', Type: 'loan', Amount: 10000, Start: plan.Year, Rate: 0, Duration: 2 } })
  await edit('updateLiability', { Liability: { Amount: 0 } })
  await edit('removeLiability')
  await edit('updateIncome', { Income: 20000 })
  await edit('updateSpending', { Spending: 10000 })
  await call('compareScenarios', { data: { mode: 'nominal', baseline: { plan_id: id, revision: Revision }, annual_spending_delta_cents: { accumulation: 500000 } } })
  await call('listRevisions', { id })
  await call('getRevision', { id })
  expect(await call('restoreRevision', { id, data: { Revision } })).toEqual({ ...plan, Revision: Revision + 1 })
  await call('estimateBenefit', { params: { earnings: 5000000, years: 30, age: 67 } })
  await call('duplicatePlan', { id, data: { Name: 'Copy' } })
  await call('savePreferences', { data: await call('getPreferences') })
  await call('deletePlan', { id, status: 204 })
  await call('getPlan', { id, status: 404 })
  await call('revokeApiKey', { id: created.ID, status: 204 })
  await call('listPlans', { status: 401 })
  const history = await call('listApiKeyActivity')
  expect(history.Items).toHaveLength(25)
  expect(history.Items).toContainEqual(expect.objectContaining({ KeyID: restricted.ID, Type: 'operation', Outcome: 'denied', Status: 403, Route: 'GET /api/v1/plans' }))
  expect(history.Items).toContainEqual(expect.objectContaining({ KeyID: created.ID, Type: 'revoked', Status: null, Route: null }))
  expect(history.NextCursor).toBeNull()
  await call('logout', { status: 204 })
  expect(tested).toEqual(new Set(operations.keys()))
})
