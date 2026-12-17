package finance

import (
	"slices"
	"strings"
	"testing"
)

func TestScheduledPropertyPurchase(t *testing.T) {
	p := example(3)
	p.Assets = []Asset{
		{Name: "Cash", Type: "cash", Start: 2026, Amount: 40_000_000},
		{Name: "House", Type: "property", Start: 2027, Amount: 30_000_000},
	}
	p.Liabilities = []Liability{
		{Name: "Mortgage", Type: "mortgage", Start: 2027, Amount: 24_000_000, Rate: 500, Duration: 2},
		{Name: "Down payment", Type: "expense", Start: 2027, Amount: 6_000_000, Duration: 1},
	}
	rows := project(t, p).Rows
	for _, r := range rows[:2] {
		if r.StartWorth != 40_000_000 || r.NetWorth != 40_000_000 || r.Liabilities != 0 ||
			r.CashFlow != 0 || len(r.Costs) != 0 || len(r.Accounts) != 1 || r.Accounts[0].Balance != 40_000_000 {
			t.Fatalf("before purchase: %+v", r)
		}
	}

	// The two payments settle $240,000 compounded for two years.
	// 2.05 payments = $264,600, giving a first installment of $129,073.17.
	// The down payment cancels the new equity. Only interest reduces worth.
	for _, tc := range []struct {
		name                     string
		index                    int
		start, cash, flow, worth int64
		costs                    []Cost
	}{
		{"purchase", 2, 46_000_000, 21_092_683, -18_907_317, 38_800_000, []Cost{
			{Name: "Mortgage", Amount: 12_907_317, Interest: 1_200_000, Principal: 11_707_317, Balance: 12_292_683},
			{Name: "Down payment", Amount: 6_000_000},
		}},
		{"final installment", 3, 38_800_000, 8_185_366, -12_907_317, 38_185_366, []Cost{
			{Name: "Mortgage", Amount: 12_907_317, Interest: 614_634, Principal: 12_292_683},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := rows[tc.index]
			wantAccounts := []Account{
				{Name: "Cash", Balance: tc.cash, Withdrawals: -tc.flow},
				{Name: "House", Balance: 30_000_000},
			}
			if !slices.Equal(r.Accounts, wantAccounts) || !slices.Equal(r.Costs, tc.costs) ||
				r.StartWorth != tc.start || r.CashFlow != tc.flow || r.Payments != tc.costs[0].Amount ||
				r.Liabilities != tc.costs[0].Balance || r.NetWorth != tc.worth {
				t.Fatalf("unexpected purchase accounting: %+v", r)
			}
		})
	}
}

func TestShortfallRepaymentPriority(t *testing.T) {
	p := example(4)
	p.People[0].Income, p.People[0].Growth = 10_000, 0
	p.DebtRate = 1000
	p.Liabilities = []Liability{
		{Name: "First", Type: "expense", Start: 2026, Duration: 1, Amount: 20_000},
		{Name: "Second", Type: "expense", Start: 2027, Duration: 1, Amount: 4_000},
		{Name: "Third", Type: "expense", Start: 2028, Duration: 1, Amount: 4_500},
	}
	x := project(t, p)
	// $100 grows to $110, then a $60 surplus leaves $50. The next
	// $55 covers that balance and its $5 interest exactly.
	for i, tc := range []struct {
		name                                          string
		flow, interest, repaid, debt, invested, worth int64
	}{
		{"shortfall", -10_000, 0, 0, 10_000, 0, -10_000},
		{"partial payment", 6_000, 1_000, 6_000, 5_000, 0, -5_000},
		{"full payoff", 5_500, 500, 5_500, 0, 0, 0},
		{"investment", 10_000, 0, 0, 0, 10_000, 10_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := x.Rows[i+1]
			if r.Shortfall != (i == 0) || r.CashFlow != tc.flow || r.DebtInterest != tc.interest ||
				r.DebtRepaid != tc.repaid || r.Debt != tc.debt || r.Contributions != tc.invested ||
				r.Accounts[0].Balance != tc.invested || r.NetWorth != tc.worth {
				t.Fatalf("unexpected debt accounting: %+v", r)
			}
		})
	}
}

func TestProjectionAmountBoundaries(t *testing.T) {
	t.Run("half cent loss on a large holding", func(t *testing.T) {
		p := example(1)
		p.Assets[0].Amount, p.Assets[0].Return = 999_999_999_995_000, -1
		r := project(t, p).Rows[1]
		// A one-basis-point loss of 99,999,999,999.5 cents rounds away from zero.
		if r.Growth != -100_000_000_000 || r.NetWorth != 999_899_999_995_000 {
			t.Fatal(r)
		}
	})
	// One cent of earnings at each of the 102 annual closes from 18 to 120.
	p := example(1)
	p.FIEnabled, p.LifeAge = false, 120
	p.People[0] = Person{Age: 18, RetirementAge: 120, Income: 1}
	p.Assets[0].Amount = MaxMoney - 102
	t.Run("last cent at age 120", func(t *testing.T) {
		x := project(t, p)
		if len(x.Rows) != 103 || x.Rows[101].NetWorth != MaxMoney-1 || x.Summary.EndingWorth != MaxMoney {
			t.Fatal(x.Summary)
		}
	})
	t.Run("one cent over at age 120", func(t *testing.T) {
		p.Assets[0].Amount++
		x, err := Project(p)
		if err == nil || !strings.Contains(err.Error(), "projection exceeds supported amount range") || len(x.Rows) != 0 {
			t.Fatalf("expected a range error with no partial rows, got %v and %d rows", err, len(x.Rows))
		}
	})
}
