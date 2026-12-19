// Offline responses for the real example CLI. Bound the number of requests
// so a broken pagination loop fails promptly.
import assert from 'node:assert/strict'

const mode = process.env.LIST_MODE
const plans = Array.from({ length: 101 }, (_, i) => ({ ID: String(i), Name: 'Plan ' + i }))
const plan = { ...plans[0], Revision: 7, Year: 2027, Assets: [] }
let appends = 0
let calls = 0
globalThis.fetch = async (input, options) => {
  const url = new URL(input)
  if (url.pathname === '/openapi.json') {
    const get = { operationId: 'listPlans' }
    if (mode !== 'legacy') get.parameters = [{ in: 'query', name: 'offset' }]
    return Response.json({ paths: {
      '/api/v1/plans': { get },
      '/api/v1/inputs/{id}': { get: { operationId: 'getPlan' } },
      '/api/v1/append/{id}': { post: { operationId: 'addAsset' } }
    } })
  }
  if (url.pathname === '/api/v1/inputs/0') {
    assert.equal(options.method, 'GET')
    return Response.json(plan)
  }
  if (url.pathname === '/api/v1/append/0') {
    // A second POST must fail the test even if the script catches the error.
    if (++appends > 1) process.exit(2)
    assert.equal(options.method, 'POST')
    const Asset = { Name: 'Example cash', Type: 'cash', Amount: 10000, Start: 2027, Return: 0 }
    assert.deepEqual(JSON.parse(options.body), { Revision: 7, Asset })
    if (mode === 'conflict') return new Response(null, { status: 409 })
    if (mode !== 'lost') {
      plan.Revision++
      plan.Assets.push(Asset)
    }
    if (mode === 'changed') plan.Revision++
    if (mode === 'wrong-position') return Response.json({ Revision: 8, Position: 1, Asset })
    if (mode === 'unknown') return new Response(null, { status: 500 })
    throw new DOMException('timeout', 'TimeoutError')
  }
  const offset = Number(url.searchParams.get('offset'))
  if (url.pathname !== '/api/v1/plans' || offset !== calls * 100 || ++calls > (mode === 'legacy' ? 1 : 2)) {
    throw new Error('Unexpected listing request')
  }
  return Response.json(mode === 'pages' ? plans.slice(offset, offset + 100) : plans.slice(0, 100))
}
