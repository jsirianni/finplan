# Editing a saved plan

Use one request for one change. These REST operations share the normal save
checks with the editor. The browser still uses `PUT /api/v1/plans/{id}` for
autosave because its working document can include several related changes,
such as a new starting year and updated schedules. Both paths validate the
complete plan and projection. Neither changes selection or display settings.

## Choose the item

1. Find the plan ID and current `Revision` with `GET /api/v1/plans`
   (`listPlans`). An append needs only that ID, the revision and a complete
   new item. Use the plan's starting year or a later year for `Start`.
2. To edit or remove an existing item, read `GET /api/v1/plans/{id}`
   (`getPlan`). Locate it in `Assets`, `Liabilities` or `People`. Names may
   repeat. Use the **zero-based array position and Revision from that same
   response**. Write the position as decimal digits without a sign or
   leading zeroes. Position 0 is the first item.
3. Use the matching operation below. A successful request returns HTTP 200
   and advances `Revision` exactly once. The server checks the revision
   before using a position and again when committing the plan, history
   entry and any API key success record in one transaction.

A position is valid only for its revision. Removing an item shifts later
positions down by one. Reordering, browser autosave and restoring older
inputs all invalidate earlier addresses. Even if two items have identical
names, a stale request cannot change the replacement at its position.

## Operations

Append each path to `/api/v1/plans/{id}`. Send `Content-Type: application/json`
and no query parameters. Every body requires a positive integer `Revision`.
Use only the documented keys, each exactly once with the indicated case.
Omit untouched fields on PATCH. An explicit zero sets zero. Nulls, empty
patches and numeric strings are invalid. Use whole numbers without decimal
points or exponents.

| OpenAPI operation | Method and path | Fields in addition to `Revision` |
| --- | --- | --- |
| `addAsset` | `POST /assets` | `Asset` with every asset field |
| `updateAsset` | `PATCH /assets/{position}` | `Asset` with one or more asset fields |
| `removeAsset` | `POST /assets/{position}/remove` | None |
| `addLiability` | `POST /liabilities` | `Liability` with every liability field |
| `updateLiability` | `PATCH /liabilities/{position}` | `Liability` with one or more liability fields |
| `removeLiability` | `POST /liabilities/{position}/remove` | None |
| `updateIncome` | `PATCH /people/{position}/income` | One or more of `Income`, `Growth`, `FIIncome`, `RetirementIncome` |
| `updateSpending` | `PATCH /spending` | One or more of `Spending`, `FISpending`, `RetirementSpending` |

The response includes `Revision`, `Position` and the complete affected
`Asset`, `Liability` or `Person`. Removal returns the removed item and its
**former** position. Spending returns `Revision` and all three spending
amounts. Appends go at the end. Other items retain their relative order,
including the asset withdrawal order.

Amounts are USD cents, with income and spending expressed annually. Rates
are basis points (100 = 1%). FI values remain saved when financial
independence is disabled and only affect projections when it is enabled.
FI income and spending must each be between 0 and 1,000,000,000,000,000
cents even when disabled. Plan, asset and liability names must be nonblank,
at most 256 UTF-8 bytes and free of NUL characters (`\u0000`).

- Assets have `Name`, `Type`, `Amount`, `Start` and `Return`. Types are
  `cash`, `equity`, `property`, `crypto`, `bonds`, `retirement`,
  `inheritance` and `pension`.
- Liabilities have `Name`, `Type`, `Amount`, `Start`, `Duration` and `Rate`.
  For `mortgage` and `loan`, specify outstanding principal and nonnegative
  interest. For `expense` and `transfer`, specify an annual amount and cost
  growth. Duration is 1–150 years, including the starting calendar year.

See [the calculation guide](CALCULATIONS.md) for financial assumptions
and the running server's [API reference](http://127.0.0.1:8080/docs/) for
field ranges and examples.

## Example

Suppose `plan-example` starts in 2027, has one asset and is at revision 3.
Append $100 in cash with `POST /api/v1/plans/plan-example/assets`.

```json
{
  "Revision": 3,
  "Asset": {"Name":"Example cash","Type":"cash","Amount":10000,"Start":2027,"Return":0}
}
```

The response gives the new address at revision 4.

```json
{
  "Revision": 4,
  "Position": 1,
  "Asset": {"Name":"Example cash","Type":"cash","Amount":10000,"Start":2027,"Return":0}
}
```

To set this balance to zero, send
`{"Revision":4,"Asset":{"Amount":0}}` to
`PATCH /api/v1/plans/plan-example/assets/1`. After that succeeds, remove
the same item with `POST /api/v1/plans/plan-example/assets/1/remove` and
`{"Revision":5}`. A concurrent change between these requests returns 409.

## Authorization and recovery

All eight operations require both `plans:read` and `plans:write` for API
keys. Responses include existing financial inputs. Removing an individual
item uses the same grants. Deleting an entire plan requires
`plans:delete` and `preferences:write`. Internal projection validation
requires no `projections:run` grant. Hosted browser clients need their
normal session, matching Origin and current `X-Finplan-View`. MCP is
read-only. See [authentication](AUTHENTICATION.md).

- **400** means malformed input, an invalid position, a limit violation
  or an invalid resulting plan or projection. Each collection supports
  up to 256 assets or 256 liabilities. The request limit is 1 MiB.
  The serialized plan must also fit in 1 MiB after reserving room for
  the longest escaped plan name and a 19-digit revision.
- **401** requires valid authentication and **403** indicates insufficient
  permission or an untrusted request. **404** covers missing plans and
  plans belonging to someone else.
- **409** means another write won. Read the latest plan, review the
  differences and locate the intended item again. Never attach a newer
  revision to an old position without checking.
- **503** indicates busy projection capacity. Respect `Retry-After`.
- **408**, **500**, **504** or a lost connection can leave the result
  uncertain. Read the plan before deciding whether to act. Compare the
  expected next revision, item, position and unchanged inputs. If another
  save intervened or the result is unclear, inspect revision history in
  the browser. Never blindly repeat an append.

The [Node.js example](scripts/add-asset.mjs) discovers operations from
OpenAPI, lists plans, reads a disposable plan to choose its starting year,
sends only the append and verifies the saved document. If the response is
lost, it makes a read-only check of the expected outcome and stops. An
identical document confirms the desired state without proving which client
wrote it. Follow the [setup instructions](AUTHENTICATION.md#add-an-asset-from-nodejs)
to run the example.
