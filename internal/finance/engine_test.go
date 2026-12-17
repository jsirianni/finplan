package finance

import (
	"math"
	"reflect"
	"testing"
)

func example(years int) Plan {
	p := Default(2026)
	p.LifeAge = 32 + years
	p.Inflation = 0
	p.Assets[0].Return = 0
	return p
}
func project(t *testing.T, p Plan) Projection {
	t.Helper()
	result, err := Project(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range result.Rows {
		if r.Assets-r.Liabilities != r.NetWorth || r.CashFlow != r.NetIncome-r.Expenses {
			t.Fatal("unbalanced", r)
		}
		var total int64
		for _, a := range r.Accounts {
			total += a.Balance
			if a.Balance < 0 {
				t.Fatal(a)
			}
		}
		if total != r.Assets {
			t.Fatal("accounts", r)
		}
		for _, c := range r.Costs {
			if c.Principal+c.Interest > 0 && c.Amount != c.Principal+c.Interest {
				t.Fatal(c)
			}
		}
	}
	return result
}
func TestInvestmentAndInflation(t *testing.T) {
	p := example(10)
	p.Assets[0].Amount = 10_000_000
	p.Assets[0].Return = 700
	x := project(t, p)
	if len(x.Rows) != 11 || !x.Rows[0].Opening || x.Rows[0].Growth != 0 || x.Rows[0].Assets != 10_000_000 || x.Summary.EndingWorth != 19_671_512 {
		t.Fatal(x.Summary)
	}
	if !reflect.DeepEqual(x, project(t, p)) {
		t.Fatal("not deterministic")
	}
	p = example(11)
	p.Inflation = 300
	p.Spending = 6_000_000
	p.Assets[0].Amount = 100_000_000
	x = project(t, p)
	if x.Rows[11].Living != 8_063_498 || x.Rows[1].Living != 6_000_000 {
		t.Fatal(x.Rows[11])
	}
	p.Inflation = -500
	if project(t, p).Rows[2].Living != 5_700_000 {
		t.Fatal("deflation")
	}
}

func TestJointPhases(t *testing.T) {
	p := example(4)
	p.People = []Person{
		{Age: 32, FIAge: 34, RetirementAge: 35, Income: 10000, Growth: 1000, FIIncome: 5000, RetirementIncome: 3000},
		{Age: 51, FIAge: 52, RetirementAge: 53, Income: 9000, FIIncome: 8000, RetirementIncome: 1000}}
	p.Spending, p.FISpending, p.RetirementSpending = 500, 400, 300
	x := project(t, p)
	for i, want := range []int64{19000, 19000, 6000, 4000} {
		r := x.Rows[i+1]
		if r.NetIncome != want || r.Phase != []string{"Accumulation", "Accumulation", "FI", "Retirement"}[i] || r.Living != []int64{500, 500, 400, 300}[i] {
			t.Fatal(r)
		}
	}
	if x.Summary.RetirementWorth != 42600 {
		t.Fatal(x.Summary)
	}
	p.FIEnabled = false
	x = project(t, p)
	if x.Rows[3].NetIncome != 13100 || x.Rows[3].Phase != "Accumulation" || x.Rows[4].Phase != "Retirement" || x.Summary.FIAge == 0 {
		t.Fatal(x)
	}
	p.Gross = true
	p.State = "TX"
	p.People[0].Income = 9_991_000
	r := project(t, p).Rows[1]
	if r.GrossIncome != 10_000_000 || r.Taxes.Federal != 764000 || r.Taxes.FICA != 765000 || r.NetIncome != 8471000 {
		t.Fatal(r)
	}
}

func TestScheduledBalances(t *testing.T) {
	p := example(3)
	p.Inflation = 1000
	p.People[0].RetirementAge = 33
	p.FIEnabled = false
	p.Assets = []Asset{{"House", "property", 100000, 2027, 1000}, {"Gift", "inheritance", 10000, 2028, 500}, {"Pension", "pension", 1000, 2027, 0}}
	p.Liabilities = []Liability{{"Taxes", "expense", 1000, 2027, 2, 500}, {"Gift", "transfer", 2000, 2028, 1, 0}}
	x := project(t, p)
	if x.Rows[0].NetWorth != 0 || x.Rows[1].Assets != 0 || x.Rows[1].Expenses != 0 {
		t.Fatal(x)
	}
	r := x.Rows[2]
	if r.Assets != 110050 || r.Pension != 1100 || r.Accounts[1].Balance != 50 || r.Expenses != 1050 {
		t.Fatal(r)
	}
	r = x.Rows[3]
	if r.Pension != 1210 || r.Expenses != 3103 || r.Accounts[1].Balance != 12705 || r.Accounts[2].Withdrawals != 50 || r.Accounts[0].Withdrawals != 1843 {
		t.Fatal(r)
	}
	if err := x.Today(1000); err != nil {
		t.Fatal(err)
	}
	r = x.Rows[3]
	if r.Pension != 1000 || r.Costs[0].Amount != 912 || r.Accounts[1].Balance != 9545 || x.Summary.EndingWorth != r.NetWorth {
		t.Fatal(r)
	}
}

func TestLoanSchedule(t *testing.T) {
	p := example(12)
	p.Liabilities = []Liability{{"Loan", "loan", 10000, 2026, 3, 0}, {"House", "mortgage", 10_000_000, 2027, 10, 500}}
	p.Assets[0].Amount = 20_000_000
	x := project(t, p)
	if x.Rows[0].Liabilities != 10000 || x.Rows[1].Payments != 3333 || x.Rows[3].Costs[0].Amount != 3334 {
		t.Fatal(x.Rows[:4])
	}
	c := x.Rows[2].Costs[1]
	if c.Amount != 1_295_046 || c.Interest != 500000 || c.Principal != 795046 || c.Balance != 9204954 {
		t.Fatal(c)
	}
	if x.Rows[11].Liabilities != 0 || x.Rows[12].Payments != 0 {
		t.Fatal("loan did not expire")
	}
	var principal int64
	for _, r := range x.Rows {
		for _, c := range r.Costs {
			principal += c.Principal
		}
	}
	if principal != 10_010_000 {
		t.Fatal(principal)
	}
}
func TestWaterfall(t *testing.T) {
	p := example(3)
	p.DebtRate = 1000
	p.Assets = []Asset{{"IRA", "retirement", 500, 2026, 0}, {"Stock", "equity", 300, 2026, 0}, {"Savings", "cash", 200, 2026, 0}}
	p.Liabilities = []Liability{{"Bill", "expense", 400, 2026, 1, 0}, {"Bill", "expense", 800, 2027, 1, 0}}
	p.People[0].RetirementAge = 34
	p.FIEnabled = false
	p.People[0].RetirementIncome = 500
	x := project(t, p)
	if x.Rows[1].Accounts[0].Balance != 500 || x.Rows[1].Accounts[1].Balance != 100 || x.Rows[1].Accounts[2].Balance != 0 {
		t.Fatal(x.Rows[1])
	}
	if !x.Rows[2].Shortfall || x.Rows[2].Debt != 200 || x.Summary.ShortfallYear != 2027 {
		t.Fatal(x.Rows[2])
	}
	r := x.Rows[3]
	if r.DebtInterest != 20 || r.DebtRepaid != 220 || r.Contributions != 280 || r.Accounts[1].Balance != 280 || r.Debt != 0 {
		t.Fatal(r)
	}
	p.Assets = []Asset{{"Savings", "cash", 0, 2026, 0}, {"Bonds", "bonds", 0, 2026, 200}}
	p.Liabilities = nil
	p.People[0].Income = 500
	if project(t, p).Rows[1].Accounts[1].Balance != 500 {
		t.Fatal("fallback investment")
	}
}

func TestFITarget(t *testing.T) {
	p := example(2)
	p.Assets[0].Return = 1000
	p.Assets[0].Amount = 10000
	p.Spending = 999
	p.FISpending = 11000
	p.RetirementSpending = 12100
	p.People[0].Income = 100000
	p.People[0].RetirementAge = 33
	p.People[0].FIAge = 32
	p.People[0].FIIncome = 50000
	x := project(t, p)
	if x.Rows[0].Target != 20000 || x.Rows[0].Passive != 400 || x.Summary.Progress != 5000 || x.Summary.FIAge != 33 || x.Summary.FIYear != 2027 || x.Rows[1].Target != 11000 {
		t.Fatal(x)
	}
	p.FIEnabled = false
	if project(t, p).Rows[0].Target != 21000 {
		t.Fatal("use retirement spending without FI")
	}
	p.People[0].RetirementIncome = 11000
	p.Assets = append(p.Assets, Asset{"Pension", "pension", 1100, 2027, 0})
	if project(t, p).Rows[0].Target != 11000 {
		t.Fatal("pension offset")
	}
	p.Assets = append(p.Assets, Asset{"Cash", "cash", 30000, 2026, 0})
	if discount(p) != 0.025 {
		t.Fatal(discount(p))
	}
	p.Assets = nil
	if discount(p) != .06 {
		t.Fatal("fallback")
	}
	if x := project(t, example(1)); x.Summary.Progress != 10000 || x.Summary.FIAge != 32 {
		t.Fatal(x)
	}
}

func TestLimits(t *testing.T) {
	p := example(2)
	p.Assets[0].Amount = MaxMoney
	p.Assets[0].Return = 100
	if _, err := Project(p); err == nil {
		t.Fatal("overflow")
	}
	p.Assets[0].Return = -10000
	if _, err := Project(p); err == nil {
		t.Fatal("undefined discount")
	}
	p.Assets[0].Return = 0
	x := project(t, p)
	if x.Today(-500) == nil {
		t.Fatal("real overflow")
	}
	p.Assets[0].Return = -5000
	if project(t, p).Rows[2].Assets != MaxMoney/4 {
		t.Fatal("loss")
	}
	var l ledger
	if l.round(math.NaN()) != 0 || !l.invalid {
		t.Fatal("non-finite")
	}
}

func TestInvalidPlans(t *testing.T) {
	for i, change := range []func(*Plan){
		func(p *Plan) { p.Name = " " }, func(p *Plan) { p.People = nil }, func(p *Plan) { p.LifeAge = 32 },
		func(p *Plan) { p.State = "NA"; p.Gross = true }, func(p *Plan) { p.DebtRate = -1 }, func(p *Plan) { p.Spending = -1 },
		func(p *Plan) { p.People[0].Income = -1 }, func(p *Plan) { p.People[0].FIAge = 80 },
		func(p *Plan) { p.Assets = make([]Asset, 257) }, func(p *Plan) { p.Assets[0].Type = "invalid" },
		func(p *Plan) { p.Assets[0].Start = 2025 }, func(p *Plan) { p.Liabilities[0].Rate = -1 },
		func(p *Plan) { p.Liabilities[0].Type = "invalid" }, func(p *Plan) { p.Liabilities[0].Duration = 0 },
	} {
		p := example(2)
		p.Liabilities = []Liability{{"Loan", "loan", 100, 2026, 1, 0}}
		change(&p)
		if _, err := Project(p); err == nil {
			t.Fatalf("case %d accepted", i)
		}
	}
}

func FuzzCashConservation(f *testing.F) {
	f.Add(uint32(30000), uint32(50000), uint32(10000), int16(300))
	f.Add(uint32(0), uint32(0), uint32(10000), int16(-400))
	// Exhaust both holdings, then repay part of the shortfall in year two.
	f.Add(uint32(100), uint32(2000), uint32(1000), int16(0))
	// Activate the holding and loan together with a negative return.
	f.Add(uint32(60000), uint32(10000), uint32(15000), int16(-1200))
	f.Fuzz(func(t *testing.T, balance, income, spending uint32, growth int16) {
		t.Logf("balance=%d income=%d spending=%d growth=%d", balance, income, spending, growth)
		p := example(5)
		p.Assets[0].Amount = int64(balance)
		p.Assets[0].Return = int(growth) % 3000
		p.People[0].Income = int64(income)
		p.Spending = int64(spending)
		x := project(t, p)
		for i, r := range x.Rows[1:] {
			prev := x.Rows[i]
			if r.NetWorth != prev.NetWorth+r.Growth+r.CashFlow-r.DebtInterest || r.Assets != prev.Assets+r.Growth+r.Contributions-r.Withdrawals {
				t.Fatal(prev, r)
			}
		}

		// Keep the same bounded five-year plan. Vary the two start years
		// independently and finish all three installments within the horizon.
		future := Asset{Name: "Property", Type: "property", Start: p.Year + 1 + int(balance%3),
			Amount: int64(income) + 1, Return: int(growth) % 2000}
		loan := Liability{Name: "Loan", Type: "loan", Start: p.Year + 1 + int(income%2),
			Amount: int64(spending)/2 + 1, Duration: 3, Rate: 500}
		p.Assets = append(p.Assets, Asset{Name: "Cash", Type: "cash", Start: p.Year, Amount: int64(balance) / 2}, future)
		p.Liabilities = []Liability{loan, {Name: "Transfer", Type: "transfer", Start: p.Year, Duration: 1, Amount: 4 * int64(spending)}}
		checkScheduledCash(t, project(t, p), future, loan)
	})
}

func checkScheduledCash(t *testing.T, x Projection, future Asset, loan Liability) {
	t.Helper()
	var outstanding int64
	for i, r := range x.Rows[1:] {
		prev := x.Rows[i]
		var added, borrowed, principal int64
		if r.Year == future.Start {
			added = future.Amount
		}
		if r.Year == loan.Start {
			borrowed = loan.Amount
		}
		for _, cost := range r.Costs {
			principal += cost.Principal
		}
		outstanding += borrowed - principal
		// Principal leaves cash but reduces outstanding debt by the same
		// amount. Only the interest portion reduces household net worth.
		start := prev.NetWorth + added - borrowed
		worth := start + r.Growth + r.CashFlow + principal - r.DebtInterest
		assets := prev.Assets + added + r.Growth + r.Contributions - r.Withdrawals
		interest := (prev.Debt*15 + 50) / 100 // Default 15% on existing shortfalls.
		repayment := min(prev.Debt+interest, max(0, r.CashFlow))
		debt := prev.Debt + interest - repayment + max(0, -r.CashFlow-r.Withdrawals)
		if r.StartWorth != start || r.NetWorth != worth || r.Assets != assets || r.Liabilities != outstanding+debt ||
			r.DebtInterest != interest || r.DebtRepaid != repayment || r.Debt != debt || r.Contributions != max(0, r.CashFlow-repayment) {
			t.Fatalf("year %d: expected start=%d worth=%d assets=%d loan=%d debt=%d interest=%d repaid=%d, got %+v",
				r.Year, start, worth, assets, outstanding, debt, interest, repayment, r)
		}
	}
	if outstanding != 0 {
		t.Fatalf("loan principal remaining after maturity: %d", outstanding)
	}
}

func TestFuturePriorityAndRetirement(t *testing.T) {
	p := example(3)
	p.Assets = []Asset{{"A", "equity", 0, 2027, 1000}, {"B", "equity", 0, 2026, 0}}
	p.People[0].Income = 1_000_000
	p.People[0].Growth = 0
	if s := project(t, p).Summary; s.EndingWorth != 3_100_000 {
		t.Fatal(s)
	}
	p.People[0].RetirementAge = 33
	p.FIEnabled = false
	p.Assets[0].Amount = 10_000_000
	p.Liabilities = []Liability{{"Mortgage", "mortgage", 5_000_000, 2027, 20, 500}}
	x := project(t, p)
	if x.Summary.RetirementWorth != 6_000_000 {
		t.Fatal(x.Summary)
	}
	p.People[0].RetirementAge = 35
	p.Inflation = 200
	x = project(t, p)
	if x.Summary.RetirementWorth != x.Summary.EndingWorth {
		t.Fatal(x.Summary)
	}
	if err := x.Today(p.Inflation); err != nil || x.Summary.RetirementWorth != x.Summary.EndingWorth {
		t.Fatal(x.Summary, err)
	}
}

func TestHalfCentAndLimits(t *testing.T) {
	for _, c := range []struct {
		v    int64
		bp   int
		want int64
	}{{100, 1450, 15}, {100, -1450, -15}, {MaxMoney, 10000, MaxMoney}, {1, 4999, 0}, {1, 5000, 1}} {
		if got := percent(c.v, c.bp); got != c.want {
			t.Fatal(c, got)
		}
	}
}

func TestThreeAnnualSurpluses(t *testing.T) {
	p := example(3)
	p.People[0].Income = 8_000_000
	p.People[0].Growth = 0
	p.Spending = 6_000_000
	p.Assets[0].Amount = 20_000_000
	p.Assets[0].Return = 500
	x := project(t, p)
	for i, want := range []int64{20_000_000, 23_000_000, 26_150_000, 29_457_500} {
		if x.Rows[i].NetWorth != want {
			t.Fatal(x.Rows[i])
		}
	}
}

func TestRealValuesAndFinancialMilestones(t *testing.T) {
	p := example(4)
	p.Inflation = 1000
	p.Gross = true
	p.State = "TX"
	p.People[0] = Person{Age: 32, FIAge: 33, RetirementAge: 34, Income: 5_000_000, Growth: 1000, FIIncome: 5_000_000, RetirementIncome: 5_000_000}
	p.Assets[0].Amount = 10_000_000
	p.Assets[0].Return = 1000
	p.Spending, p.FISpending, p.RetirementSpending = 1_000_000, 1_000_000, 1_000_000
	p.Liabilities = []Liability{{"Loan", "loan", 1_210_000, 2028, 2, 0}}
	x := project(t, p)
	if x.Summary.RetirementWorth != x.Rows[2].NetWorth-1_210_000 {
		t.Fatal(x.Summary)
	}
	milestones := x.Summary
	if err := x.Today(p.Inflation); err != nil {
		t.Fatal(err)
	}
	if x.Summary.FIAge != milestones.FIAge || x.Summary.RetirementWorth != x.Rows[2].NetWorth-1_000_000 {
		t.Fatal(x.Summary)
	}
	for _, row := range x.Rows[1:] {
		if row.GrossIncome != 5_000_000 || row.GrossIncome != row.Employment+row.FIIncome+row.RetirementIncome || row.Living != 1_000_000 || row.Taxes.FICA != 382500 || row.Taxes.Federal != 382000 || row.Taxes.State != 0 || row.NetIncome != 4235500 {
			t.Fatalf("wrong converted flow %+v", row)
		}
	}
	loan := x.Rows[3].Costs[0]
	if loan.Principal != 500000 || loan.Balance != 454545 {
		t.Fatal(loan)
	}
}

func TestFIToggleRetainsSettings(t *testing.T) {
	p := example(4)
	p.People[0].FIAge = 33
	p.People[0].RetirementAge = 35
	p.People[0].FIIncome = 4500000
	p.FISpending = 3000000
	first := project(t, p)
	p.FIEnabled = false
	off := project(t, p)
	if off.Rows[2].FIIncome != 0 || off.Rows[2].Living != 0 || off.Rows[2].Phase != "Accumulation" {
		t.Fatal(off.Rows[2])
	}
	p.FIEnabled = true
	if !reflect.DeepEqual(first, project(t, p)) {
		t.Fatal("toggle changed settings")
	}
}
