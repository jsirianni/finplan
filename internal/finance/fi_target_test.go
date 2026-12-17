package finance

import "testing"

func TestFITargetFutureOffsets(t *testing.T) {
	// Opening wealth, inflation and discount rate stay fixed. The first
	// year earns wages and the second can include income from FI work.
	for _, tc := range []struct {
		name    string
		change  func(*Plan)
		targets [3]int64
	}{
		{"two years of need", nil, [3]int64{20_000, 10_000, 0}},
		{"future surplus", func(p *Plan) {
			// Year two needs $100 - $150 = -$50. Carry the full offset
			// back to opening even though the displayed target is zero.
			p.Assets = append(p.Assets, Asset{Name: "Pension", Type: "pension", Start: 2027, Amount: 15_000})
		}, [3]int64{5_000, 0, 0}},
		{"later loan with interest", func(p *Plan) {
			p.Liabilities = []Liability{{Name: "Loan", Type: "loan", Start: 2027, Amount: 1_000, Rate: 1000, Duration: 1}}
		}, [3]int64{21_100, 11_100, 0}},
		{"later transfer", func(p *Plan) {
			p.Liabilities = []Liability{{Name: "Gift", Type: "transfer", Start: 2027, Amount: 2_000, Duration: 1}}
		}, [3]int64{22_000, 12_000, 0}},
		{"wages", func(p *Plan) { p.People[0].Income = 50_000 }, [3]int64{20_000, 10_000, 0}},
		{"FI work", func(p *Plan) { p.People[0].FIIncome = 50_000 }, [3]int64{20_000, 10_000, 0}},
		{"future windfall", func(p *Plan) {
			p.Assets = append(p.Assets, Asset{Name: "Gift", Type: "inheritance", Start: 2027, Amount: 50_000, Return: 2000})
		}, [3]int64{20_000, 10_000, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := example(2)
			p.Assets[0].Amount = 10_000
			p.FISpending, p.People[0].FIAge = 10_000, 33
			if tc.change != nil {
				tc.change(&p)
			}
			x := project(t, p)
			for i, want := range tc.targets {
				if got := x.Rows[i].Target; got != want {
					t.Errorf("snapshot %d: target %d, want %d cents", i, got, want)
				}
			}
		})
	}
}

func TestFITargetJointGrossIncome(t *testing.T) {
	p := example(1)
	p.Gross, p.State, p.FISpending = true, "CO", 10_000_000
	p.People[0].Income = 5_000_000
	p.People = append(p.People, Person{Age: 67, FIAge: 55, RetirementAge: 67, RetirementIncome: 4_000_000})
	p.Assets = append(p.Assets, Asset{Name: "Pension", Type: "pension", Start: 2026, Amount: 1_000_000})
	x := project(t, p)
	r := x.Rows[1]
	// On $100,000 joint income, federal tax is 10% of $24,800 plus
	// 12% of $43,000. State and payroll use 4.4% and 7.65% of gross.
	want := Taxes{Federal: 764_000, State: 440_000, FICA: 765_000}
	if r.Employment != 5_000_000 || r.RetirementIncome != 4_000_000 || r.Pension != 1_000_000 ||
		r.GrossIncome != 10_000_000 || r.Taxes != want || r.NetIncome != 8_031_000 {
		t.Fatalf("unexpected household income or taxes: %+v", r)
	}
	// The $40,000 alone incurs $780 + $1,760 + $3,060 in taxes.
	// $100,000 need less $34,400 net retirement and $10,000 pension.
	if got := x.Rows[0].Target; got != 5_560_000 {
		t.Fatalf("opening target %d, want 5560000 cents", got)
	}
}

func TestFITargetRoundingAtFirstQualifyingYear(t *testing.T) {
	// Two 104-cent payments at 10% have present value 21840/121 =
	// 180.4958... cents. Rounding 104/1.1 to 95 before discounting
	// again would produce 181 cents and delay FI for the second case.
	for _, tc := range []struct {
		balance int64
		year    int
	}{{179, 2027}, {180, 2026}} {
		p := example(2)
		p.Assets[0].Amount, p.Assets[0].Return = tc.balance, 1000
		p.FISpending = 104
		x := project(t, p)
		if x.Rows[0].Target != 180 || x.Rows[1].Target != 95 || x.Summary.FIYear != tc.year {
			t.Errorf("opening %d: targets %d, %d, first FI year %d, want 180, 95, %d",
				tc.balance, x.Rows[0].Target, x.Rows[1].Target, x.Summary.FIYear, tc.year)
		}
	}
}
