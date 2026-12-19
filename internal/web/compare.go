package web

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"

	"finplan/internal/finance"
	"finplan/internal/storage"
)

type savedScenario struct {
	PlanID   string `json:"plan_id" jsonschema:"Opaque saved plan ID, never a display name."`
	Revision int64  `json:"revision" jsonschema:"Expected current revision. Refresh both scenarios after a conflict."`
}

type compareInput struct {
	Baseline    savedScenario   `json:"baseline" jsonschema:"Unchanged saved plan."`
	Mode        string          `json:"mode" jsonschema:"One mode for both projections. Real uses each starting year's purchasing power."`
	Alternative *savedScenario  `json:"alternative,omitempty" jsonschema:"Saved alternative. Supply exactly one of alternative and annual_spending_delta_cents."`
	Deltas      *spendingDeltas `json:"annual_spending_delta_cents,omitempty" jsonschema:"Temporary alternative. Add signed starting-year USD cents to the baseline's annual budgets for these phases only. A $5,000 increase is 500000. Omit alternative."`
}

type comparison struct {
	Baseline        scenario     `json:"baseline"`
	Alternative     scenario     `json:"alternative"`
	Differences     differences  `json:"differences" jsonschema:"Alternative minus baseline. Zero is a valid result. Unavailable amounts have reasons instead of numbers."`
	LastCommonClose *commonClose `json:"last_common_close,omitempty" jsonschema:"Only for different final years. Compare the last shared annual close separately from each scenario's own ending worth."`
}

type scenario struct {
	projectionSummary
	phaseAssumptions
	StartAge              int    `json:"start_age" jsonschema:"Primary person's age at opening."`
	Inflation             int    `json:"inflation_bp" jsonschema:"Annual inflation in basis points. 100 means 1%."`
	EndingCloseYear       int    `json:"ending_close_year" jsonschema:"Calendar year of the final annual close, end_year minus one."`
	RetirementBalanceYear int    `json:"retirement_balance_year,omitempty" jsonschema:"Actual calendar year of retirement worth. Omitted outside the projection."`
	RetirementTiming      string `json:"retirement_balance_timing" jsonschema:"Opening of the reported year, its annual close for retirement at the horizon, or outside_horizon when unavailable."`
}

type differences struct {
	FIStatus         string `json:"fi_status" jsonschema:"Whether FI readiness was reached within each projection. Newly reached means alternative only, lost means baseline only."`
	FIYear           *int   `json:"fi_year_delta,omitempty" jsonschema:"Calendar years later (+) or earlier (-), only if both reached FI readiness."`
	FIAge            *int   `json:"fi_age_delta,omitempty" jsonschema:"Difference in primary ages at readiness, only if both reached it."`
	ShortfallStatus  string `json:"shortfall_status" jsonschema:"Newly reached means a shortfall only in the alternative. Lost means a shortfall only in the baseline."`
	ShortfallYear    *int   `json:"shortfall_year_delta,omitempty" jsonschema:"Years later (+) or earlier (-) for the first shortfall, only if both had one."`
	Progress         *int   `json:"progress_delta_bp,omitempty" jsonschema:"Difference in opening FI progress in basis points for the same starting year."`
	ProgressReason   string `json:"progress_unavailable,omitempty"`
	RetirementWorth  *int64 `json:"retirement_worth_delta_cents,omitempty" jsonschema:"Signed USD cents at the same retirement balance date and timing."`
	RetirementReason string `json:"retirement_worth_unavailable,omitempty"`
	EndingWorth      *int64 `json:"ending_worth_delta_cents,omitempty" jsonschema:"Signed USD cents at the same final close."`
	EndingReason     string `json:"ending_worth_unavailable,omitempty"`
}

type commonClose struct {
	Year        int    `json:"year,omitempty" jsonschema:"Last calendar year both scenarios close. Omitted if periods do not overlap."`
	Baseline    *int64 `json:"baseline_worth_cents,omitempty" jsonschema:"Baseline net worth at this close in its stated dollar basis."`
	Alternative *int64 `json:"alternative_worth_cents,omitempty" jsonschema:"Alternative net worth at this close in its stated dollar basis."`
	Delta       *int64 `json:"worth_delta_cents,omitempty" jsonschema:"Alternative minus baseline in USD cents, only on a common basis."`
	Reason      string `json:"unavailable,omitempty"`
}

// Validate the raw REST object against the same closed schema the SDK
// enforces. JSON v2 rejects duplicate keys. Decode directly from the bytes
// into the typed request too, so a revision is never rounded via float64.
var compareSchema = resolvedSchema(mcpToolSchema[compareInput]())

func compareHandler(store PlanStore) http.HandlerFunc {
	handle := body(func(r *http.Request, raw json.RawMessage) (any, error) {
		var value any
		var in compareInput
		if jsonv2.Unmarshal(raw, &value) != nil || compareSchema.Validate(value) != nil || jsonv2.Unmarshal(raw, &in) != nil {
			return nil, fmt.Errorf("%w: provide mode, baseline and exactly one saved alternative or annual spending change", storage.ErrInvalid)
		}
		return comparePlans(r.Context(), store, in)
	})
	// Count surrounding whitespace and unknown-length bodies before decoding.
	return withProjectionSlot(http.MaxBytesHandler(handle, 4096).ServeHTTP)
}

var errInactiveFI = fmt.Errorf("%w: the FI phase is disabled", storage.ErrInvalid)

// Both transports validate the exclusive choice and reserve a single slot
// for two sequential calculations. Release the database snapshot
// before starting either projection. Temporary changes touch only scalars.
func comparePlans(ctx context.Context, store PlanStore, in compareInput) (comparison, error) {
	var a, b finance.Plan
	var err error
	if in.Alternative != nil {
		a, b, err = store.GetPair(ctx, in.Baseline.PlanID, in.Alternative.PlanID)
	} else {
		a, err = store.Get(ctx, in.Baseline.PlanID)
		b = a
	}
	if err != nil {
		return comparison{}, err
	}
	if a.Revision != in.Baseline.Revision || in.Alternative != nil && b.Revision != in.Alternative.Revision {
		return comparison{}, storage.ErrConflict
	}
	b, err = applySpendingDeltas(b, in.Deltas)
	if err != nil {
		return comparison{}, err
	}
	first, err := projectScenario(ctx, a, in.Mode)
	if err != nil {
		return comparison{}, err
	}
	second, err := projectScenario(ctx, b, in.Mode)
	if err != nil {
		return comparison{}, err
	}
	base := describeScenario(a, first, in.Mode, nil)
	alt := describeScenario(b, second, in.Mode, in.Deltas)
	d := compareSummaries(base, alt)
	result := comparison{Baseline: base, Alternative: alt, Differences: d}
	if base.EndYear != alt.EndYear {
		result.LastCommonClose = lastCommonClose(first, second, in.Mode)
	}
	return result, nil
}

func describeScenario(p finance.Plan, out finance.Projection, mode string, deltas *spendingDeltas) scenario {
	s := scenario{projectionSummary: scenarioProjection(p, out, mode, deltas), phaseAssumptions: phases(p),
		StartAge: p.People[0].Age, Inflation: p.Inflation, EndingCloseYear: out.Rows[len(out.Rows)-1].Year}
	switch {
	case s.RetirementWorth == nil:
		s.RetirementTiming = "outside_horizon"
	case s.RetirementStartYear == s.EndYear:
		s.RetirementTiming, s.RetirementBalanceYear = "close", s.EndingCloseYear
	default:
		s.RetirementTiming, s.RetirementBalanceYear = "opening", max(s.StartYear, s.RetirementStartYear)
	}
	return s
}

func milestone(a, b int) (string, *int) {
	switch {
	case a != 0 && b != 0:
		return "both", new(b - a)
	case b != 0:
		return "newly_reached", nil
	case a != 0:
		return "lost", nil
	default:
		return "neither", nil
	}
}

const differentBaseYears = "different_purchasing_power_years"

func compareSummaries(a, b scenario) differences {
	var d differences
	d.FIStatus, d.FIYear = milestone(a.FIYear, b.FIYear)
	if d.FIYear != nil {
		d.FIAge = new(b.FIAge - a.FIAge)
	}
	d.ShortfallStatus, d.ShortfallYear = milestone(a.ShortfallYear, b.ShortfallYear)
	if a.StartYear == b.StartYear {
		d.Progress = new(b.Progress - a.Progress)
	} else {
		d.ProgressReason = "different_opening_years"
	}
	// Each balance is bounded by finance.MaxMoney. A signed difference
	// fits in int64 and remains an exact integer in a JavaScript client.
	incompatible := a.Mode == "real" && a.StartYear != b.StartYear
	switch {
	case a.RetirementWorth == nil || b.RetirementWorth == nil:
		d.RetirementReason = "outside_horizon"
	case a.RetirementBalanceYear != b.RetirementBalanceYear || a.RetirementTiming != b.RetirementTiming:
		d.RetirementReason = "different_retirement_dates"
	case incompatible:
		d.RetirementReason = differentBaseYears
	default:
		d.RetirementWorth = new(*b.RetirementWorth - *a.RetirementWorth)
	}
	switch {
	case a.EndYear != b.EndYear:
		d.EndingReason = "different_ending_years"
	case incompatible:
		d.EndingReason = differentBaseYears
	default:
		d.EndingWorth = new(b.EndingWorth - a.EndingWorth)
	}
	return d
}

func lastCommonClose(a, b finance.Projection, mode string) *commonClose {
	year := min(a.Rows[len(a.Rows)-1].Year, b.Rows[len(b.Rows)-1].Year)
	first, second := a.Rows[0].Year, b.Rows[0].Year
	if year < max(first, second) {
		return &commonClose{Reason: "no_common_close"}
	}
	// Row zero is an opening. The first annual close is row one.
	c := &commonClose{Year: year, Baseline: new(a.Rows[year-first+1].NetWorth), Alternative: new(b.Rows[year-second+1].NetWorth)}
	if mode == "real" && first != second {
		c.Reason = differentBaseYears
	} else {
		c.Delta = new(*c.Alternative - *c.Baseline)
	}
	return c
}
