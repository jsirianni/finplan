import SwaggerParser from '@apidevtools/swagger-parser'
import Ajv from 'ajv/dist/2020.js'
import addFormats from 'ajv-formats'
import { test, expect } from './fixtures.mjs'

test('the served OpenAPI document and all examples are valid', async ({ page }) => {
  const origin = new URL(page.url()).origin
  const raw = await page.request.get(origin + '/openapi.json')
  expect(raw.headers()['content-type']).toContain('application/json')
  const api = await SwaggerParser.validate(await raw.json(), { resolve: { external: false } })
  expect(api.openapi).toMatch(/^3\.1\./)
  const ajv = addFormats(new Ajv({ strict: true }))
  function check({ schema, example, examples }, label) {
    const validate = ajv.compile(schema)
    if (examples) {
      expect(example).toBeUndefined()
      expect(Object.keys(examples).length).toBeGreaterThan(0)
      for (const [name, item] of Object.entries(examples)) {
        expect(validate(item.value), label + ' ' + name + ' ' + ajv.errorsText(validate.errors)).toBe(true)
      }
    } else {
      expect(validate(example), label + ' ' + ajv.errorsText(validate.errors)).toBe(true)
    }
  }

  const ids = new Set()
  for (const [path, item] of Object.entries(api.paths)) {
    for (const [verb, op] of Object.entries(item)) {
      const label = verb + ' ' + path
      expect(op.operationId, label).toBeTruthy()
      expect(ids.has(op.operationId), label).toBe(false)
      ids.add(op.operationId)
      for (const param of op.parameters ?? []) check(param, label + ' ' + param.name)
      if (op.requestBody) check(op.requestBody.content['application/json'], label + ' request')
      for (const [code, response] of Object.entries(op.responses)) {
        if (code === '204' || code === '408') { expect(response.content).toBeUndefined(); continue }
        for (const media of Object.values(response.content)) check(media, label + ' ' + code)
      }
    }
  }

  // Compare calculation examples with actual results from the embedded engine.
  for (const path of ['/api/v1/project', '/api/v1/benefit']) {
    const [[method, op]] = Object.entries(api.paths[path])
    const response = await page.request.fetch(origin + path, {
      method: method.toUpperCase(),
      params: Object.fromEntries(op.parameters.map(p => [p.name, p.example])),
      data: op.requestBody?.content['application/json'].example,
    })
    expect(await response.json()).toEqual(op.responses[200].content['application/json'].example)
  }
})

test('the read-only Swagger reference uses only same-origin resources', async ({ page }) => {
  const origin = new URL(page.url()).origin
  const errors = []
  page.on('pageerror', e => errors.push(e.message))
  page.on('console', message => {
    if (message.type() === 'error') errors.push(message.text())
  })
  page.on('request', request => {
    if (new URL(request.url()).origin !== origin) errors.push(request.url())
  })
  const loaded = page.waitForResponse(origin + '/openapi.json')
  await page.goto(origin + '/docs/')
  const api = await (await loaded).json()
  await expect(page.getByRole('heading', { name: /Finplan API/ })).toBeVisible()
  await expect(page.locator('.opblock')).toHaveCount(Object.values(api.paths).flatMap(Object.keys).length)
  const save = page.locator('.opblock').filter({ hasText: 'savePlan' })
  await save.locator('.opblock-summary').click()
  await expect(save.getByText(/Example cash/).first()).toBeVisible()
  await expect(page.getByRole('button', { name: /Try it out|Authorize/ })).toHaveCount(0)
  expect(errors).toEqual([])
})
