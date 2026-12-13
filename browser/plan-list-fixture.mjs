// Offline responses for the real example CLI. Bound the number of requests
// so a broken pagination loop fails promptly.
const mode = process.env.LIST_MODE
const plans = Array.from({ length: 101 }, (_, i) => ({ ID: String(i), Name: 'Plan ' + i }))
let calls = 0
globalThis.fetch = async input => {
  const url = new URL(input)
  if (url.pathname === '/openapi.json') {
    const get = { operationId: 'listPlans' }
    if (mode !== 'legacy') get.parameters = [{ in: 'query', name: 'offset' }]
    return Response.json({ paths: { '/api/v1/plans': { get } } })
  }
  const offset = Number(url.searchParams.get('offset'))
  if (url.pathname !== '/api/v1/plans' || offset !== calls * 100 || ++calls > (mode === 'legacy' ? 1 : 2)) {
    throw new Error('Unexpected listing request')
  }
  return Response.json(mode === 'pages' ? plans.slice(offset, offset + 100) : plans.slice(0, 100))
}
