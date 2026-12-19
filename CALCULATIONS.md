# How Finplan calculates a year

The model follows the annual planning features of [Kaironome](https://kaironome.com/calculator). These notes describe Finplan's independent Go implementation. All user inputs are assumptions. No data is fetched from Kaironome or any financial service.

## Timeline and units

The opening row reports active balances before income, growth, spending or payments. Each subsequent row shows one complete year, labeled by the calendar year and age at its **start**. Balances are the close of that year. For a 32-year-old with life expectancy 100, the last year starts at 99 and closes at 100. An FI milestone at that close is recorded as age 100.

Annual cash flows use elapsed years starting at zero. For inflation `i` expressed as a decimal and elapsed years `t`, the index is `(1+i)^t`. Base spending, FI and retirement income, and recurring pensions use that index. Accumulation income uses each person's own growth rate. FI and retirement spending are independent inputs in starting-year dollars. Retirement takes precedence once that age is reached. With FI disabled, projections ignore the FI inputs and the FI age constraint is relaxed. Saved FI income and spending must still be within the supported range.

In today's dollars, amounts during a year use the index for its starting year. Closing balances, FI target and passive income use the index at the close. The retirement card shows the opening net worth of the first retirement year, including new balances scheduled that year. If already retired, it shows the starting snapshot. For retirement exactly at the horizon it shows the final close.

Inputs and postings use integer cents and basis points (100 basis points = 1%). Account growth, interest and passive income round half cents away from zero using integer arithmetic. Compound factors, annuities and discounting use Go float64 math with nearest-cent rounding at posting. The UI rounds summaries to whole dollars and shows cents in details. Display conversions round each figure independently. Dollar entries and calculated balances are limited to $10 trillion. Out-of-range projections are rejected instead of wrapping.

## Cash flow and balances

1. Activate assets and loans in their scheduled year. Ordinary assets start at the specified nominal value. Inheritances start at the entered amount multiplied by the inflation index. Pensions and Social Security are annual income from their start year and never add to invested assets. The benefit estimator proposes a start year using the primary person's age. Check the year if the income belongs to a partner.
2. Sum both people's phase incomes and pensions, then subtract the selected tax estimate once. Subtract living expenses, active one-time or recurring expenses, transfers and loan payments. Expense amounts grow from the plan start year at their own specified rate, including years before the expense begins. A duration of three starting in 2030 covers 2030 through 2032.
3. Calculate investment growth using the opening value of each active asset, including newly activated assets. End-of-year contributions first earn returns next year. Negative returns are allowed.
4. Accrue shortfall interest on existing debt. Apply a surplus first to that debt, then to the first active equity account in plan order. Without equities, use the highest-return active financial account. A household with only property or no accounts receives an unallocated cash balance with zero return.
5. Fund a deficit from cash first, then remaining assets in plan order, with retirement accounts last. **Real estate can be spent down automatically.** The model assumes fractional sales with no transaction costs, withdrawal penalties or tax on gains. Any remaining gap creates shortfall debt. The red shortfall marker identifies a newly unfunded expense. Debt interest increases debt directly and is never also deducted from cash flow.
6. Closing net worth equals the sum of active account balances less remaining loan principal and shortfall debt.

Loan payments are annual. With principal `P`, rate `r` and remaining years `n`, payment is `P × r / (1 − (1+r)^(-n))`, or `P / n` at 0%. Interest is current principal times rate. Payment less interest reduces principal. The final installment pays the remaining principal and interest, absorbing rounding differences.

**Example purchase.** Schedule a $300,000 property, a $240,000 mortgage and a $60,000 single-year expense at 0% growth in the same year. The expense represents the down payment. Record any additional costs separately. A loan alone creates debt without crediting cash. A future asset alone creates value without automatically charging for it.

## FI readiness

Each snapshot compares net worth to the discounted cost of the remaining years. Before retirement, use assumed FI spending if enabled, otherwise retirement spending. Add future payments, transfers and other scheduled expenses. Subtract pension income and estimated net retirement income as they become available. Exclude earned wages, FI work income and future asset windfalls from this benchmark.

The fixed discount rate is the opening balance-weighted nominal return on active non-pension holdings. When there is no starting balance, use the first configured non-pension return or 6% if absent. A discount rate at or below −100% is undefined. Starting from zero at the horizon, work backward one period at a time with `target = (annual requirement + next target) / (1 + discount rate)`. Preserve offsets while discounting and floor displayed targets at zero.

Progress is net worth divided by the displayed target, bounded to 0–100%. A zero target is met with nonnegative net worth and no new shortfall. The dashboard prompts for a budget on an empty plan. The first qualifying snapshot marks readiness and does not change the planned phase. Passive income is positive net worth times the configured withdrawal rate. It is shown for reference and is never added to spendable income.

This is a planning indicator. Comparing net worth after subtracting debt with a target that also includes loan payments can count principal twice and make readiness conservative. Conversely, liquidating property can make a plan look more sustainable than it would be in practice. Check the entire cash-flow path for later shortfalls.

## Scenario comparisons

[`compare_scenarios`](MCP-TOOLS.md#compare_scenarios) and `POST /api/v1/compare` use the ordinary projection engine twice. They read the current saved inputs at the requested revisions in a single snapshot. A temporary alternative adds signed annual amounts in starting-year USD cents only to the named spending phases. For example, `{"accumulation":500000}` adds $5,000 to each accumulation year's base budget. The usual inflation adjustment then applies. Changing an FI or retirement budget can also change the earlier FI benchmark described above.

All differences are **alternative minus baseline**. Each scenario retains its own start year, primary age, phase dates, inflation, budgets and summary. A phase may lie outside the projection. A present zero is a valid measurement. If balances cannot be compared, the result gives a reason in place of a numeric difference.

| Measure | Alignment rule |
| --- | --- |
| FI readiness | Compare the calendar years and primary ages at the first qualifying snapshots separately. Readiness at the close of 2030 is reported at the boundary in 2031. People of different ages can reach FI in the same year at different ages. |
| First shortfall | Compare the calendar years in which the first newly unfunded expense occurs. A positive difference means a later shortfall. |
| Opening FI progress | Compare basis points at the same opening year. Otherwise return `different_opening_years`. |
| Retirement worth | Check the actual `retirement_balance_year` and `retirement_balance_timing`. Already retired uses the opening snapshot. Retirement exactly at the exclusive end uses the final annual close. A later retirement gives `outside_horizon`. Different balance years or opening versus close gives `different_retirement_dates`. |
| Ending worth | Compare net worth only at the same final close, the year before each exclusive `end_year`. Different dates give `different_ending_years`. |
| Last common close | For unequal end years, take the earlier final close if it falls in both annual series. Include both net worths and, when compatible, the signed difference. Disjoint periods give `no_common_close`. |

Milestones describe each plan **within its own horizon**. The statuses `both`, `newly_reached`, `lost` and `neither` mean both plans, the alternative alone, the baseline alone or neither plan reached the milestone. Only `both` yields year or age differences. A longer horizon can reveal a shortfall that the shorter plan never modeled.

Nominal amounts compare at matching balance dates, regardless of starting year. In real mode, each scenario converts using its own inflation rate. Different rates still express balances in the same purchasing power when both start in the same year. Different starting years give `different_purchasing_power_years` for otherwise aligned dates. Finplan preserves individual values and makes no assumption about inflation between base years.

For example, a 2026–2030 plan and a 2028–2032 plan (both ranges inclusive) share the 2030 annual close. Compare nominal 2030 closing balances directly. In real mode the first balance uses 2026 dollars and the second uses 2028 dollars, so the common-close difference is unavailable. A plan opening in 2031 shares no annual close with the first plan. Its opening may include newly activated assets or debts.

## Tax and Social Security model

The embedded **Kaironome US 2026** assumptions reproduce the reviewed calculator's simplified rules. They are estimates for comparing scenarios and do not update automatically or constitute tax filing guidance.

- Net mode takes entered income as spendable. Gross mode applies one household calculation including pensions and retirement income. Federal marginal rates are 10%, 12%, 22%, 24%, 32%, 35% and 37%. The modeled standard deduction is $16,100 for one person and $32,200 for joint plans. The fixed brackets and state approximations are in [tax.go](internal/finance/tax.go).
- The state estimate uses a flat rate on gross income with income-dependent tiers in CA, NJ and NY, and a 5% fallback. Payroll is 6.2% up to a single household cap of $184,500 plus 1.45% on all income. The simplified household cap and payroll on retirement income can differ materially from actual taxes. Monetary thresholds scale with plan inflation. The separate FI benchmark taxes retirement income in isolation and treats pensions as direct offsets.
- The optional Social Security helper uses capped annual earnings, up to 35 years of work and monthly bend points of $1,286 and $7,749. It weights the three portions at 90%, 32% and 15%, then adjusts the annual benefit for claim ages 62–70 around age 67 and rounds to whole dollars. It does not use an earnings history or contact an agency.

## Independent checks and intentional differences

The checks below use synthetic inputs and the publicly delivered calculator's formulas. They are independent of any signed-in profile.

| Example | Expected result |
|---|---|
| $100,000 invested at 7% for ten periods | $196,715.12 with annual cent rounding, versus $196,715.14 when rounded only at the end |
| $60,000 spending after ten 3% increases | $80,634.98 |
| $100,000 loan at 5% over ten years | $12,950.46 first payment |
| $200,000 invested at 5%, $80,000 annual income, $60,000 spending, no taxes, inflation or income growth | First three closes of $230,000, $261,500 and $294,575 |

Kaironome's reviewed first-year formula grows investments and pays loans but skips the first cash surplus or deficit. For the last example that gives $210,000, $240,500 and $272,525. Finplan posts all flows from the first year, reports the opening balance separately, excludes scheduled assets from current progress, stops at life expectancy and converts every monetary field for the purchasing-power view.
