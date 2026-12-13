package finance

import (
	"strings"
	"testing"
)

func TestFederalBrackets(t *testing.T) {
	// Gross breakpoints include the standard deduction. Check one dollar
	// on each side to exercise the old and new marginal rates.
	cases := []struct {
		joint                    bool
		gross, due, below, above int64
	}{
		{false, 16100, 0, 0, 10},
		{false, 28500, 124000, 10, 12},
		{false, 66500, 580000, 12, 22},
		{false, 121800, 1796600, 22, 24},
		{false, 217875, 4102400, 24, 32},
		{false, 272325, 5844800, 32, 35},
		{false, 656700, 19297925, 35, 37},
		{true, 32200, 0, 0, 10},
		{true, 57000, 248000, 10, 12},
		{true, 133000, 1160000, 12, 22},
		{true, 243600, 3593200, 22, 24},
		{true, 435750, 8204800, 24, 32},
		{true, 544650, 11689600, 32, 35},
		{true, 800900, 20658350, 35, 37},
	}
	for _, tc := range cases {
		for d, expected := range []int64{tc.due - tc.below, tc.due, tc.due + tc.above} {
			gross := (tc.gross + int64(d) - 1) * 100
			if got := EstimateTaxes(gross, "TX", tc.joint, 1).Federal; got != expected {
				t.Errorf("joint=%v gross=%d cents: federal=%d want %d", tc.joint, gross, got, expected)
			}
		}
	}
}

func TestTaxComponents(t *testing.T) {
	cases := []struct {
		gross  int64
		state  string
		joint  bool
		factor float64
		want   Taxes
	}{
		{0, "TX", false, 1, Taxes{}},
		{10, "MA", false, 1, Taxes{0, 1, 1}},
		{1_610_005, "TX", false, 1, Taxes{1, 0, 123165}},
		{10_000_000, "CA", false, 1, Taxes{1317000, 930000, 765000}},
		{20_000_000, "CA", false, 2, Taxes{2634000, 1860000, 1530000}},
		{5_000_000, "NY", false, 0.5, Taxes{658500, 325000, 382500}},
		{20_000_000, "TX", true, 1, Taxes{2634000, 0, 1433900}},
		{20_000_000, "CA", false, 1, Taxes{3673400, 1860000, 1433900}},
		{40_000_000, "CA", false, 2, Taxes{7346800, 3720000, 2867800}},
	}
	for _, tc := range cases {
		got := EstimateTaxes(tc.gross, tc.state, tc.joint, tc.factor)
		if got != tc.want {
			t.Errorf("EstimateTaxes(%d,%s,%t,%g)=%+v want %+v", tc.gross, tc.state, tc.joint, tc.factor, got, tc.want)
		}
	}
}

func TestPayrollCap(t *testing.T) {
	for _, joint := range []bool{true, false} {
		for offset, want := range map[int64]int64{-10: 1411349, 0: 1411425, 10: 1411440} {
			got := EstimateTaxes((184500+offset)*100, "CA", joint, 1).FICA
			if got != want {
				t.Errorf("joint=%t offset=%d: payroll=%d want %d", joint, offset, got, want)
			}
		}
	}
}

func TestStateAssumptions(t *testing.T) {
	groups := map[int64]string{
		0:   "AK FL NH NV SD TN TX WA WY",
		200: "CA", 307: "PA", 315: "IN", 350: "NJ", 425: "MI", 440: "CO", 450: "NC", 465: "UT", 495: "IL",
		500: "AL AR AZ CT DC DE IA ID KS KY LA MA MD ME MO MS MT ND NE NM OH OK RI SC VT WI WV",
		549: "GA", 550: "NY", 575: "VA", 700: "MN", 800: "HI", 900: "OR",
	}
	count := 0
	for rate, states := range groups {
		for _, s := range strings.Fields(states) {
			count++
			if !ValidState(s) || EstimateTaxes(10000, s, false, 1).State != rate {
				t.Errorf("incorrect state rate %s", s)
			}
		}
	}
	if count != 51 || ValidState("") || ValidState("xx") || ValidState("PR") {
		t.Error("expected all US states and DC only")
	}
}

func TestStateThresholds(t *testing.T) {
	cases := []struct {
		state  string
		cents  int64
		factor float64
		want   int64
	}{
		{"", 10_000_000, 1, 500000}, {"CA", 1_000_000_000_000_000, 1e10, 20_000_000_000_000}, {"CA", 4_999_999, 1, 100000}, {"CA", 5_000_000, 1, 300000},
		{"CA", 5_500_000, 1.1, 330000},
		{"CA", 9_999_999, 1, 600000}, {"CA", 10_000_000, 1, 930000},
		{"CA", 29_999_999, 1, 2790000}, {"CA", 30_000_000, 1, 3300000},
		{"NY", 7_999_999, 1, 440000}, {"NY", 8_000_000, 1, 520000},
		{"NJ", 10_000_000, 1, 350000}, {"NJ", 10_000_001, 1, 637000},
	}
	for _, tc := range cases {
		if got := EstimateTaxes(tc.cents, tc.state, false, tc.factor).State; got != tc.want {
			t.Errorf("%s wages=%d inflation=%g: state=%d want %d", tc.state, tc.cents, tc.factor, got, tc.want)
		}
	}
}

func TestBenefitEstimator(t *testing.T) {
	for _, tc := range []struct {
		earnings   int64
		years, age int
		annual     int64
	}{
		{0, 35, 67, 0}, {50000, 0, 67, 0}, {5, 35, 67, 5},
		{12000, 35, 67, 10800}, {15432, 35, 67, 13889}, {92988, 35, 67, 38707},
		{120000, 30, 67, 40187}, {60000, 20, 62, 13945},
		{184500, 35, 67, 52434}, {400000, 50, 70, 65018},
	} {
		got := EstimateBenefit(tc.earnings*100, tc.years, tc.age)
		if got != tc.annual*100 {
			t.Errorf("EstimateBenefit(%d dollars,%d,%d)=%d cents want $%d", tc.earnings, tc.years, tc.age, got, tc.annual)
		}
	}
	for i, want := range []int64{7560, 8100, 8640, 9360, 10080, 10800, 11664, 12528, 13392} {
		if got := EstimateBenefit(1_200_000, 35, 62+i); got != want*100 {
			t.Errorf("age %d: got %d want %d cents", 62+i, got, want*100)
		}
	}
}
