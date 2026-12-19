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
	return s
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
			p.Default = []byte(`"nominal"`)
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
		case "fi_age":
			p.Minimum, p.Maximum = new(18.0), new(120.0)
		case "ending_worth_cents", "retirement_worth_cents":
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
