package finance

import (
	"context"
	"errors"
	"math"
	"slices"
)

// All input and output postings are bounded, including the combined household
// totals. With at most 256 accounts of either kind, intermediate integer sums
// fit in int64. An out-of-range posting invalidates the entire projection.
type ledger struct {
	invalid  bool
	holdings []holding
	loans    []int64
	debt     int64
}

func (l *ledger) round(v float64) int64 {
	if math.IsNaN(v) || math.Abs(v) > float64(MaxMoney) {
		l.invalid = true
		return 0
	}
	return int64(math.Round(v))
}
func rate(bp int) float64                        { return float64(bp) / 10000 }
func factor(bp, years int) float64               { return math.Pow(1+rate(bp), float64(years)) }
func (l *ledger) scale(v int64, f float64) int64 { return l.round(float64(v) * f) }
func (l *ledger) bound(v int64) int64            { return l.round(float64(v)) }

// percent rounds signed interest on a nonnegative balance to cents. Split
// the quotient so even the maximum balance times 10,000 cannot overflow.
func percent(balance int64, bp int) int64 {
	if bp < 0 {
		return -percent(balance, -bp)
	}
	return balance/10000*int64(bp) + (balance%10000*int64(bp)+5000)/10000
}

type holding struct {
	position int
	kind     string
	yield    int
	Account
}

func phase(v Person, fi bool, t int) string {
	if v.Age+t >= v.RetirementAge {
		return "Retirement"
	}
	if fi && v.Age+t >= v.FIAge {
		return "FI"
	}
	return "Accumulation"
}

func (l *ledger) activate(p Plan, year int, infl float64) int64 {
	var change int64
	for pos, a := range p.Assets {
		if a.Start != year || a.Type == "pension" {
			continue
		}
		amount := a.Amount
		if a.Type == "inheritance" {
			amount = l.scale(amount, infl)
		}
		change += amount
		// Activation order can differ from the user's withdrawal order.
		idx := len(l.holdings)
		for idx > 0 && l.holdings[idx-1].position > pos {
			idx--
		}
		l.holdings = slices.Insert(l.holdings, idx, holding{pos, a.Type, a.Return, Account{Name: a.Name, Balance: amount}})
	}
	for i, v := range p.Liabilities {
		if v.Start == year && (v.Type == "loan" || v.Type == "mortgage") {
			l.loans[i] = v.Amount
			change -= v.Amount
		}
	}
	return l.bound(change)
}

func (l *ledger) close(r *Row) {
	for _, a := range l.holdings {
		r.Accounts = append(r.Accounts, a.Account)
		r.Assets += a.Balance
	}
	r.Debt = l.debt
	r.Liabilities = l.debt
	for _, v := range l.loans {
		r.Liabilities += v
	}
	r.Assets = l.bound(r.Assets)
	r.Liabilities = l.bound(r.Liabilities)
	r.NetWorth = r.Assets - r.Liabilities
}

func (l *ledger) income(p Plan, r *Row, t int, infl float64) int64 {
	var retired int64
	for _, v := range p.People {
		switch phase(v, p.FIEnabled, t) {
		case "Retirement":
			retired += l.scale(v.RetirementIncome, infl)
		case "FI":
			r.FIIncome += l.scale(v.FIIncome, infl)
		default:
			r.Employment += l.scale(v.Income, factor(v.Growth, t))
		}
	}
	for _, a := range p.Assets {
		if a.Type == "pension" && a.Start <= r.Year {
			r.Pension += l.scale(a.Amount, infl)
		}
	}
	r.RetirementIncome = retired
	r.GrossIncome = l.bound(r.Employment + r.FIIncome + retired + r.Pension)
	if p.Gross {
		r.Taxes = EstimateTaxes(r.GrossIncome, p.State, len(p.People) == 2, infl)
		// The FI benchmark excludes wages and treats the pension as a direct offset.
		tax := EstimateTaxes(l.bound(retired), p.State, len(p.People) == 2, infl)
		retired -= tax.Federal + tax.State + tax.FICA
	}
	r.NetIncome = r.GrossIncome - r.Taxes.Federal - r.Taxes.State - r.Taxes.FICA
	return retired + r.Pension
}

func payment(v Liability) int64 {
	principal := float64(v.Amount)
	if v.Rate == 0 {
		return int64(math.Round(principal / float64(v.Duration)))
	}
	i := rate(v.Rate)
	return int64(math.Round(principal * i / -math.Expm1(-float64(v.Duration)*math.Log1p(i))))
}

func (l *ledger) expenses(p Plan, r *Row, t int, infl float64) {
	base := p.Spending
	switch r.Phase {
	case "FI":
		base = p.FISpending
	case "Retirement":
		base = p.RetirementSpending
	}
	r.Living = l.scale(base, infl)
	r.Expenses = r.Living
	for i, v := range p.Liabilities {
		elapsed := r.Year - v.Start
		if elapsed < 0 || elapsed >= v.Duration {
			continue
		}
		c := Cost{Name: v.Name}
		if v.Type == "expense" || v.Type == "transfer" {
			c.Amount = l.scale(v.Amount, factor(v.Rate, t))
		} else {
			balance := l.loans[i]
			c.Interest = percent(balance, v.Rate)
			c.Principal = min(balance, max(0, payment(v)-c.Interest))
			if elapsed == v.Duration-1 {
				c.Principal = balance
			}
			c.Balance = balance - c.Principal
			l.loans[i] = c.Balance
			c.Amount = c.Principal + c.Interest
			r.Payments += c.Amount
		}
		r.Costs = append(r.Costs, c)
		r.Expenses += c.Amount
	}
	r.Expenses = l.bound(r.Expenses)
	r.CashFlow = r.NetIncome - r.Expenses
}

func (l *ledger) invest(amount int64) {
	selected := -1
	for i, h := range l.holdings {
		if h.kind == "equity" {
			selected = i
			break
		}
		if h.kind != "property" && (selected < 0 || h.yield > l.holdings[selected].yield) {
			selected = i
		}
	}
	if selected < 0 {
		selected = len(l.holdings)
		l.holdings = append(l.holdings, holding{position: math.MaxInt, kind: "cash", Account: Account{Name: "Unallocated cash"}})
	}
	h := &l.holdings[selected]
	h.Contributions = amount
	h.Balance += amount
}

func priority(kind string) int {
	switch kind {
	case "cash":
		return 0
	case "retirement":
		return 2
	}
	return 1
}

func (l *ledger) settle(p Plan, r *Row) {
	for i := range l.holdings {
		h := &l.holdings[i]
		h.Contributions, h.Withdrawals = 0, 0
		h.Growth = percent(h.Balance, h.yield)
		h.Balance = l.bound(h.Balance + h.Growth)
		r.Growth += h.Growth
	}
	r.Growth = l.bound(r.Growth)
	r.DebtInterest = percent(l.debt, p.DebtRate)
	l.debt = l.bound(l.debt + r.DebtInterest)
	if r.CashFlow >= 0 {
		r.DebtRepaid = min(l.debt, r.CashFlow)
		l.debt -= r.DebtRepaid
		r.Contributions = r.CashFlow - r.DebtRepaid
		if r.Contributions > 0 {
			l.invest(r.Contributions)
		}
		return
	}
	need := -r.CashFlow
	for k := 0; k < 3 && need > 0; k++ {
		for i := range l.holdings {
			h := &l.holdings[i]
			if priority(h.kind) != k {
				continue
			}
			h.Withdrawals = min(h.Balance, need)
			h.Balance -= h.Withdrawals
			need -= h.Withdrawals
			r.Withdrawals += h.Withdrawals
		}
	}
	r.Shortfall = need > 0
	l.debt = l.bound(l.debt + need)
}

func discount(p Plan) float64 {
	var sum, weighted float64
	fallback := 0.06
	first := true
	for _, a := range p.Assets {
		if a.Type == "pension" {
			continue
		}
		if first {
			fallback = rate(a.Return)
			first = false
		}
		if a.Start == p.Year {
			sum += float64(a.Amount)
			weighted += float64(a.Amount) * rate(a.Return)
		}
	}
	if sum == 0 {
		return fallback
	}
	return weighted / sum
}

// Project returns nominal results. Row 0 is the opening snapshot; row t+1
// covers the year starting at age Age+t. No period is counted twice.
func Project(p Plan) (Projection, error) {
	return ProjectContext(context.Background(), p)
}

// ProjectContext checks for cancellation before validation and between
// projection years. It never returns a partial projection.
func ProjectContext(ctx context.Context, p Plan) (Projection, error) {
	if err := ctx.Err(); err != nil {
		return Projection{}, err
	}
	if err := p.Validate(); err != nil {
		return Projection{}, err
	}
	d := discount(p)
	if d <= -1 {
		return Projection{}, errors.New("FI discount rate must be above −100%")
	}
	who := p.People[0]
	n := p.LifeAge - who.Age
	l := ledger{loans: make([]int64, len(p.Liabilities))}
	out := Projection{retirementAge: who.RetirementAge, Rows: make([]Row, n+1)}
	opening := &out.Rows[0]
	*opening = Row{Opening: true, Age: who.Age, Year: p.Year, Phase: phase(who, p.FIEnabled, 0)}
	l.activate(p, p.Year, 1)
	l.close(opening)
	opening.StartWorth = opening.NetWorth
	needs := make([]int64, n)
	for t := 0; t < n; t++ {
		if err := ctx.Err(); err != nil {
			return Projection{}, err
		}
		r := &out.Rows[t+1]
		*r = Row{Year: p.Year + t, Age: who.Age + t, Phase: phase(who, p.FIEnabled, t)}
		infl := factor(p.Inflation, t)
		r.StartWorth = out.Rows[t].NetWorth
		if t > 0 {
			r.StartWorth = l.bound(r.StartWorth + l.activate(p, r.Year, infl))
		}
		offset := l.income(p, r, t, infl)
		l.expenses(p, r, t, infl)
		l.settle(p, r)
		l.close(r)
		// Price a hypothetical transition to FI, independent of actual employment.
		spend := p.RetirementSpending
		if p.FIEnabled && r.Phase != "Retirement" {
			spend = p.FISpending
		}
		needs[t] = l.scale(spend, infl) + r.Expenses - r.Living - offset
	}
	// Discount one year at a time, preserving negative future offsets until display.
	pv := 0.0
	for i := n; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return Projection{}, err
		}
		r := &out.Rows[i]
		if i < n {
			pv = (pv + float64(needs[i])) / (1 + d)
		}
		r.Target = max(0, l.round(pv))
		r.FI = !r.Shortfall && r.NetWorth >= r.Target
		if r.Target > 0 {
			r.Progress = int(math.Round(10000 * min(1, max(0, float64(r.NetWorth)/float64(r.Target)))))
		} else if r.FI {
			r.Progress = 10000
		}
		r.Passive = percent(max(0, r.NetWorth), p.WithdrawalRate)
	}
	if l.invalid {
		return Projection{}, errors.New("projection exceeds supported amount range; reduce amounts, rates or horizon")
	}
	out.summarize()
	return out, nil
}

func (out *Projection) summarize() {
	s := Summary{}
	first := out.Rows[0]
	s.Progress = first.Progress
	for i, r := range out.Rows {
		if r.FI && s.FIYear == 0 {
			s.FIYear = first.Year + i
			s.FIAge = first.Age + i
		}
		if r.Shortfall && s.ShortfallYear == 0 {
			s.ShortfallYear = r.Year
		}
		if r.Phase == "Retirement" && (i == 0 || out.Rows[i-1].Phase != "Retirement") {
			s.RetirementWorth = r.StartWorth
		}
	}
	s.EndingWorth = out.Rows[len(out.Rows)-1].NetWorth
	if out.retirementAge == first.Age+len(out.Rows)-1 {
		s.RetirementWorth = s.EndingWorth
	}
	out.Summary = s
}
