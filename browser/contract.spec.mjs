import SwaggerParser from '@apidevtools/swagger-parser'
import Ajv from 'ajv/dist/2020.js'
import addFormats from 'ajv-formats'
import { test, expect, signIn } from './auth-fixtures.mjs'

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
    const res = await client.fetch(url + path.replace('{id}', encodeURIComponent(id)), { method, headers, data, params })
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
  session['X-Finplan-View'] = (await call('getSession')).View
  await call('createApiKey', { data: { Name: 'Missing grants' }, status: 400 })
  expect(await call('listApiKeys')).toEqual([])
  const dormant = await call('createApiKey', { data: { Name: 'Dormant', Grants: [] } })
  expect(dormant.Grants).toEqual([])
  key = dormant.Secret
  expect(await call('listPlans', { status: 403 })).toBe('insufficient API key permissions\n')
  const Grants = ['plans:read', 'projections:run', 'plans:write', 'plans:delete', 'preferences:read', 'preferences:write']
  const created = await call('createApiKey', { data: { Name: 'Contract test', Grants } })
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
  await call('estimateBenefit', { params: { earnings: 5000000, years: 30, age: 67 } })
  await call('duplicatePlan', { id, data: { Name: 'Copy' } })
  await call('savePreferences', { data: await call('getPreferences') })
  await call('deletePlan', { id, status: 204 })
  await call('getPlan', { id, status: 404 })
  await call('revokeApiKey', { id: created.ID, status: 204 })
  await call('listPlans', { status: 401 })
  await call('logout', { status: 204 })
  expect(tested).toEqual(new Set(operations.keys()))
})
