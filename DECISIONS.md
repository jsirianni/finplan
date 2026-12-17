# Initial goals and design decisions

This record describes Finplan's initial implementation in commit `d132c06`. See the [README](README.md) for operating instructions and the [calculation notes](CALCULATIONS.md) for formulas and worked examples.

## Subsequent decision on database migrations

Finplan now supports SQLite and PostgreSQL. Both use one sequence of embedded [Goose migrations](DATABASE.md#adding-a-migration). Goose manages ordering, version history and transactional execution. Finplan retains owner initialization because the initial Baseline uses current application defaults. Separating it from schema changes allows a failed seed to retry without replaying committed migrations. The pre-GA cutover starts fresh. The [compatibility policy](AGENTS.md) protects persisted data from v1.0.0 onward.

## Why build Finplan?

The starting question was “What changes if I retire earlier?” Answering it should leave the original plan intact. [Kaironome](https://kaironome.com/calculator) offered a useful model for planning in phases and scheduling future assets. During the initial review, its save and share workflow provided a current profile and individual snapshots. We wanted named alternatives we could edit independently, switch between and reopen on the same computer.

The first release centers on a simple workflow. Build a baseline, duplicate it, change one assumption, then switch back to verify the original. Every plan owns its household, phase settings, assets and liabilities. Autosave and the last selected plan survive a restart. A revision check prevents a stale browser tab from silently overwriting a newer save. Revisions serve concurrency control only. To retain a previous scenario, duplicate it before editing.

## Questions the model should answer

- **When could I afford to stop working?** Financial independence (FI) readiness estimates when the household can cover its remaining spending. The scheduled FI phase describes a choice about when income and spending change. Keeping the two separate lets a person skip the FI phase, go straight from accumulation to retirement and still see the readiness estimate.
- **What if we stop working at different times?** Joint plans give each person an age, earnings trajectory, FI age and retirement age. The primary person's timeline controls shared spending and the projection horizon. Both people share one balance sheet.
- **What if an asset arrives later?** An asset enters the balance sheet in its start year. This keeps an expected inheritance or property out of current net worth. A purchase requires separate entries for the property, down payment and borrowing. A gift can arrive without an implied purchase.
- **Why did a balance change?** The annual breakdown exposes income, taxes, investment growth, borrowing, payments, withdrawals and spending. Users can trace the chart back to individual accounts and view nominal dollars or starting-year purchasing power.

## Modeling decisions and trade-offs

Finplan records opening balances before processing the first year, then posts growth, loan payments and cash flow together for every complete annual period. The reference implementation we reviewed skipped the first surplus or deficit while still applying growth and loan payments. For a household saving $20,000 per year, that convention would omit the first $20,000 contribution and its subsequent growth. The [reference examples](CALCULATIONS.md#independent-checks-and-intentional-differences) quantify the difference.

We retained cash-first withdrawals, followed by other holdings in plan order and retirement accounts last. **The model can draw down real estate automatically.** This makes property look more liquid than it may be. The FI benchmark can also be conservative for borrowers because it compares net worth after debt with a spending target that includes future loan payments. Inspect the annual cash flow alongside the readiness date.

Take-home income is the default. Optional gross-income estimates use embedded US federal, state and payroll assumptions. Each phase accepts a direct spending amount, including retirement. To keep projections deterministic and the program self-contained, the first release excludes tax optimization, the retirement lifestyle builder, market volatility simulations and AI integration.

## Engineering decisions

| Choice | Reason and consequence |
|---|---|
| Local Go server and embedded HTML, CSS and JavaScript | A single executable works offline in a browser. Go owns the financial calculations. The browser manages input and presentation without a frontend build toolchain or hosted libraries. |
| SQLite with `modernc.org/sqlite` | This is the only direct third-party Go module. It works with CGO disabled. We chose relational tables over bbolt to keep a future PostgreSQL port practical. A port still requires driver, SQL, migration and locking changes. |
| Store inputs and preferences, recompute results | Saving the starting year keeps the calendar stable across restarts. Recalculation avoids storing stale output. A future change to the engine or tax assumptions can change a saved plan's results. |
| Integer cents and basis points | Explicit units make saved values and postings predictable. Compound factors and discounting use floating-point math with rounding at defined posting boundaries. |
| Loopback access and no external services | Financial inputs stay on the computer. The database is unencrypted and the local server has no login. The intended environment is a trusted, single-user machine. |

## How the first build was checked

The acceptance standard was 100% statement coverage for first-party Go code. The [check script](scripts/check.ps1) inspects raw execution counts so a rounded percentage cannot hide a missed statement. Worked financial examples and randomized cash-flow conservation checks test whether the calculations behave as intended. Storage tests exercise rollback, concurrent edits and reopening the database.

The [browser checks](BROWSER-CHECKS.md) cover the workflow that motivated the project. Initial Windows verification included switching independent copies, restoring a selection after restarting the server, adding a future property and checking a joint tax estimate. The Linux executable was cross-compiled. Native Linux execution remained unverified at the initial build.

Side-by-side comparison, historical plan versions, monthly accounting, linked asset purchases and PostgreSQL support were deferred. The first release supports comparison through switching between saved plans.
