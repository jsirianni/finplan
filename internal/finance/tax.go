package finance

import "math"

// TaxModelVersion identifies local planning assumptions, not a tax return engine.
// Figures reproduce the US calculator delivered by kaironome.com in December
// 2026. Update this snapshot and its tests together when changing the model.
const TaxModelVersion = "Kaironome US 2026"

const earningsCap = 184_500

// Taxes separates estimated annual income and payroll taxes.
type Taxes struct {
	Federal, State, FICA int64 // nominal cents
}

type filingSchedule struct {
	deduction int
	ceilings  [6]int
}

var singleSchedule = filingSchedule{16_100, [6]int{12_400, 50_400, 105_700, 201_775, 256_225, 640_600}}
var jointSchedule = filingSchedule{32_200, [6]int{24_800, 100_800, 211_400, 403_550, 512_450, 768_700}}

// These are flat rates in basis points, not statutory brackets. The model
// assigns 5% to states without a specific estimate. CA, NJ and NY have
// income-dependent rates and are listed with their lowest rate.
var stateRates = map[string]int64{
	"AK": 0, "FL": 0, "NV": 0, "NH": 0, "SD": 0, "TN": 0, "TX": 0, "WA": 0, "WY": 0,
	"CA": 200, "NJ": 350, "NY": 550,
	"IL": 495, "PA": 307, "NC": 450, "UT": 465, "CO": 440, "IN": 315, "MI": 425,
	"OR": 900, "HI": 800, "MN": 700, "GA": 549, "VA": 575,
	"AL": 500, "AR": 500, "AZ": 500, "CT": 500, "DC": 500, "DE": 500, "IA": 500,
	"ID": 500, "KS": 500, "KY": 500, "LA": 500, "MA": 500, "MD": 500, "ME": 500,
	"MO": 500, "MS": 500, "MT": 500, "ND": 500, "NE": 500, "NM": 500, "OH": 500,
	"OK": 500, "RI": 500, "SC": 500, "VT": 500, "WI": 500, "WV": 500,
}

// ValidState reports whether the tax model recognizes the state code.
func ValidState(state string) bool {
	_, ok := stateRates[state]
	return ok
}

func stateRate(state string, gross, centsPerDollar float64) int64 {
	// Compare wages and indexed thresholds at the same cent precision.
	threshold := func(amount float64) float64 { return math.Round(amount * centsPerDollar) }
	switch state {
	case "":
		return 500 // no state selected
	case "CA":
		switch {
		case gross >= threshold(300_000):
			return 1100
		case gross >= threshold(100_000):
			return 930
		case gross >= threshold(50_000):
			return 600
		}
	case "NJ":
		if gross > threshold(100_000) {
			return 637
		}
	case "NY":
		if gross >= threshold(80_000) {
			return 650
		}
	}
	return stateRates[state]
}

// EstimateTaxes applies the snapshot to gross household income in cents.
// Scaling all dollar thresholds by inflation is equivalent to deflating the
// income, applying the model, and reinflating the tax. The reference model
// uses one payroll cap per household, even for two earners.
func EstimateTaxes(gross int64, state string, joint bool, inflationFactor float64) Taxes {
	schedule := singleSchedule
	if joint {
		schedule = jointSchedule
	}
	unit := 100 * inflationFactor
	income := float64(gross)
	taxable := max(0, income-float64(schedule.deduction)*unit)
	// Accumulate marginal tax in hundredths of a cent before rounding.
	rates := [...]float64{10, 12, 22, 24, 32, 35}
	var federal, lower float64
	for i, ceiling := range schedule.ceilings {
		upper := min(taxable, float64(ceiling)*unit)
		federal += (upper - lower) * rates[i]
		lower = upper
	}
	federal += (taxable - lower) * 37
	payroll := min(income, earningsCap*unit)*620 + income*145
	return Taxes{
		Federal: int64(math.Round(federal / 100)),
		State:   (gross*stateRate(state, income, unit) + 5_000) / 10_000,
		FICA:    int64(math.Round(payroll / 10_000)),
	}
}

// EstimateBenefit returns annual Social Security income in cents. Annualize
// the monthly bend points and use integer fractions to round only once, to
// whole dollars as in the reference calculator. Valid claim ages are 62–70.
func EstimateBenefit(annualEarnings int64, yearsWorked, claimAge int) int64 {
	const first = 1_286 * 12 * 100 * 35
	const second = 7_749 * 12 * 100 * 35
	total := min(annualEarnings, earningsCap*100) * int64(min(max(yearsWorked, 0), 35))
	weighted := 90*min(total, first) + 32*max(0, min(total, second)-first) + 15*max(0, total-second)
	// A full benefit at 67 is 300/300. Early years reduce it by 20/300
	// for the first three years and 15/300 thereafter. Delays add 24/300.
	factors := [...]int64{210, 225, 240, 260, 280, 300, 324, 348, 372}
	const divisor = 35 * 100 * 300 * 100
	return ((weighted*factors[min(70, max(62, claimAge))-62] + divisor/2) / divisor) * 100
}
