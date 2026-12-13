package web

import (
	"encoding/json"
	"strings"
	"testing"

	"finplan/internal/finance"
)

func TestReplacementRequiresUniqueExactKeys(t *testing.T) {
	p := finance.Default(2027)
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{`"Spending":0`, `"Spending":0,"Spending":1`},
		{`"Spending":0`, `"spending":0`},
		{`"Amount":0`, `"Amount":0,"Extra":false`},
		{`"Amount":0`, `"Amount":0,"amount":1`},
		{`"Age":32`, `"Age":"32"`},
	} {
		modified := strings.Replace(string(raw), pair[0], pair[1], 1)
		if _, err := replacementPlan([]byte(modified)); err == nil {
			t.Error("accepted invalid field", pair)
		}
	}
}
