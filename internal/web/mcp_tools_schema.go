package web

import (
	"math"

	"finplan/internal/finance"
	"finplan/internal/storage"

	"github.com/google/jsonschema-go/jsonschema"
)

// Use the SDK's schema generator for closed objects, field descriptions and
// presence rules. Supply Finplan's bounds and remove nullable alternatives:
// optional arguments may be omitted, but explicit nulls are never amounts.
func mcpToolSchema[T any]() *jsonschema.Schema {
	s, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err) // Invalid declaration, like mcp.AddTool itself.
	}
	mcpFieldBounds(s)
	var value T
	switch any(value).(type) {
	case mcpProjectionInput:
		s.Properties["mode"].Default = []byte(`"nominal"`)
	case compareInput:
		s.Description = "Use plain JSON integers for revisions and spending changes. Decimal points and exponents are invalid."
		// A closed object with two required and two optional members.
		// Exactly three properties requires one and only one alternative.
		s.MinProperties, s.MaxProperties = new(3), new(3)
	}
	return s
}

func resolvedSchema(schema *jsonschema.Schema) *jsonschema.Resolved {
	resolved, err := schema.Resolve(nil)
	if err != nil {
		panic(err)
	}
	return resolved
}

func mcpFieldBounds(s *jsonschema.Schema) {
	const maxMoney = float64(finance.MaxMoney)
	for name, p := range s.Properties {
		switch name {
		case "offset", "next_offset":
			p.Minimum, p.Maximum = new(0.0), new(float64(math.MaxInt32))
		case "plans":
			p.Type, p.Types, p.MaxItems = "array", nil, new(storage.PageSize)
			mcpFieldBounds(p.Items)
		case "plan_id":
			p.MinLength, p.MaxLength, p.Pattern = new(1), new(128), "^[A-Za-z0-9_-]+$"
		case "name":
			p.MinLength, p.MaxLength = new(1), new(256)
		case "revision":
			p.Minimum = new(1.0)
		case "mode":
			p.Enum = []any{"nominal", "real"}
		case "baseline", "alternative", "differences", "last_common_close":
			p.Type, p.Types = "object", nil
			mcpFieldBounds(p)
		case "fi_status", "shortfall_status":
			p.Enum = []any{"both", "newly_reached", "lost", "neither"}
		case "retirement_balance_timing":
			p.Enum = []any{"opening", "close", "outside_horizon"}
		case "retirement_worth_unavailable":
			p.Enum = []any{"outside_horizon", "different_retirement_dates", differentBaseYears}
		case "ending_worth_unavailable":
			p.Enum = []any{"different_ending_years", differentBaseYears}
		case "unavailable":
			p.Enum = []any{"no_common_close", differentBaseYears}
		case "progress_unavailable":
			p.Enum = []any{"different_opening_years"}
		case "fi_year_delta", "fi_age_delta", "shortfall_year_delta", "progress_delta_bp":
			p.Type, p.Types = "integer", nil
			p.Minimum, p.Maximum = new(-10000.0), new(10000.0)
		case "retirement_worth_delta_cents", "ending_worth_delta_cents", "worth_delta_cents":
			p.Type, p.Types = "integer", nil
			p.Minimum, p.Maximum = new(-2*maxMoney), new(2*maxMoney)
		case "inflation_bp":
			p.Minimum, p.Maximum = new(-500.0), new(2000.0)
		case "annual_spending_delta_cents", "applied_delta_cents", "annual_spending_cents":
			p.Type, p.Types, p.MinProperties = "object", nil, new(1)
			minimum := -maxMoney
			if name == "annual_spending_cents" {
				minimum = 0
			}
			for _, phase := range p.Properties {
				phase.Type, phase.Types = "integer", nil
				phase.Minimum, phase.Maximum = &minimum, new(maxMoney)
			}
		case "progress_bp":
			p.Minimum, p.Maximum = new(0.0), new(10000.0)
		case "fi_age", "start_age":
			p.Minimum, p.Maximum = new(18.0), new(120.0)
		case "ending_worth_cents", "retirement_worth_cents", "baseline_worth_cents", "alternative_worth_cents":
			p.Type, p.Types = "integer", nil
			p.Minimum, p.Maximum = new(-maxMoney), new(maxMoney)
		case "annual_earnings_cents", "amount_cents":
			p.Minimum, p.Maximum = new(0.0), new(maxMoney)
		case "years_worked":
			p.Minimum, p.Maximum = new(0.0), new(80.0)
		case "claim_age":
			p.Minimum, p.Maximum = new(62.0), new(70.0)
		case "currency":
			p.Enum = []any{"USD"}
		case "period":
			p.Enum = []any{"annual"}
		}
	}
}
