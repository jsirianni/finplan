package finance

import (
	"context"
	"errors"
)

// Today converts a freshly calculated projection in place. Monetary flows
// are expressed in start-of-period dollars and closing stocks at year end.
func (out *Projection) Today(inflation int) error {
	return out.TodayContext(context.Background(), inflation)
}

// TodayContext checks for cancellation between years. Discard the projection
// on error because some rows may have already been converted.
func (out *Projection) TodayContext(ctx context.Context, inflation int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var l ledger
	for i := 1; i < len(out.Rows); i++ {
		r := &out.Rows[i]
		flows := 1 / factor(inflation, i-1)
		balances := 1 / factor(inflation, i)
		convert := func(f float64, values ...*int64) {
			for _, v := range values {
				*v = l.scale(*v, f)
			}
		}
		convert(flows, &r.Employment, &r.FIIncome, &r.RetirementIncome)
		convert(flows, &r.StartWorth, &r.GrossIncome, &r.NetIncome, &r.Pension, &r.Living, &r.Expenses, &r.Payments, &r.CashFlow, &r.Growth, &r.Contributions, &r.Withdrawals, &r.DebtInterest, &r.DebtRepaid, &r.Taxes.Federal, &r.Taxes.State, &r.Taxes.FICA)
		convert(balances, &r.Assets, &r.Liabilities, &r.NetWorth, &r.Target, &r.Passive, &r.Debt)
		for j := range r.Accounts {
			a := &r.Accounts[j]
			convert(flows, &a.Growth, &a.Contributions, &a.Withdrawals)
			convert(balances, &a.Balance)
		}
		for j := range r.Costs {
			c := &r.Costs[j]
			convert(flows, &c.Amount, &c.Principal, &c.Interest)
			convert(balances, &c.Balance)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if l.invalid {
		return errors.New("inflation-adjusted amount exceeds supported range")
	}
	out.summarize()
	return nil
}
