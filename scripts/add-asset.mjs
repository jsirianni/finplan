// Node 24+. Set FINPLAN_PUBLIC_URL and FINPLAN_API_KEY. Leave FINPLAN_PLAN_ID
// unset to list choices, then choose a disposable plan for this example.
import { isDeepStrictEqual } from 'node:util'

const { FINPLAN_PUBLIC_URL: origin, FINPLAN_API_KEY: key, FINPLAN_PLAN_ID: id } = process.env

function stop(message) {
  console.error(message)
  process.exit(1)
}

if (!key || !origin || !URL.canParse(origin) || !origin.startsWith('https://') ||
    new URL(origin).origin !== origin) {
  stop('Set FINPLAN_API_KEY and FINPLAN_PUBLIC_URL (an HTTPS origin without a trailing slash).')
}

// Discover the requests by operationId. No cookie or key is needed for the spec.
async function discover() {
  const response = await fetch(origin + '/openapi.json', { redirect: 'error', signal: AbortSignal.timeout(30000) })
  if (!response.ok) stop('Could not load the API specification.')
  const { paths } = await response.json()
  const operations = new Map()
  for (const [path, item] of Object.entries(paths)) {
    for (const [verb, operation] of Object.entries(item)) {
      if (operation.operationId) operations.set(operation.operationId, { method: verb.toUpperCase(), path })
    }
  }
  return operations
}

async function request(operations, name, plan) {
  const { method, path } = operations.get(name)
  // Send credentials only to the configured Finplan origin.
  if (!path.startsWith('/api/v1/')) stop('Unexpected API path.')
  const headers = { Authorization: 'Bearer ' + key }
  if (plan) headers['Content-Type'] = 'application/json'
  const response = await fetch(origin + path.replace('{id}', encodeURIComponent(id)), {
    method, headers, body: JSON.stringify(plan), redirect: 'error', signal: AbortSignal.timeout(30000)
  })
  if (response.status === 409) {
    stop('Edit conflict (409). Fetch the latest plan, review changes and reapply only the missing asset.')
  }
  if (!response.ok) stop(method + ' failed with HTTP ' + response.status)
  return response.json()
}

async function main() {
  const operations = await discover()
  const plans = await request(operations, 'listPlans')
  if (!id) {
    console.log(JSON.stringify(plans.map(({ ID, Name }) => ({ ID, Name })), null, 2))
    return
  }
  if (!plans.some(p => p.ID === id)) stop('FINPLAN_PLAN_ID is not in your plan list.')

  const plan = await request(operations, 'getPlan')
  // Amounts are cents and rates are basis points. Start in the plan's first year.
  const asset = { Name: 'Example cash', Type: 'cash', Amount: 10000, Start: plan.Year, Return: 0 }
  if (plan.Assets.some(a => a.Name === asset.Name)) stop('Example cash already exists. No change made.')

  // PUT replaces the whole plan. Keep every field, including ID and Revision.
  plan.Assets.push(asset)
  const saved = await request(operations, 'savePlan', plan)
  const verified = await request(operations, 'getPlan')
  if (saved.Revision !== plan.Revision + 1 ||
      !isDeepStrictEqual(verified, { ...plan, Revision: saved.Revision })) {
    stop('The plan changed or verification failed. Review the saved plan before retrying.')
  }
  console.log('Verified Example cash at revision ' + saved.Revision)
}

// Raw errors can contain sensitive request or response data.
main().catch(() => stop('Request failed. Check connectivity and review the plan before retrying.'))
