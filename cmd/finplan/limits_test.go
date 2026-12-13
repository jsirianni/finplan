package main

import (
	"testing"

	"finplan/internal/storage"
)

func TestHostedLimits(t *testing.T) {
	values := map[string]string{}
	lookup := func(key string) (string, bool) { v, ok := values[key]; return v, ok }
	if limits, err := hostedLimits(lookup); err != nil || limits != storage.DefaultLimits() {
		t.Fatal(limits, err)
	}
	for _, key := range []string{"FINPLAN_MAX_PLANS", "FINPLAN_MAX_API_KEYS"} {
		for _, bad := range []string{"", "0", "-1", "1001", "bad"} {
			values[key] = bad
			if _, err := hostedLimits(lookup); err == nil {
				t.Fatal(key, bad)
			}
		}
		delete(values, key)
	}
	values["FINPLAN_MAX_PLANS"] = "25"
	values["FINPLAN_MAX_API_KEYS"] = "1"
	if limits, err := hostedLimits(lookup); err != nil || limits.Plans != 25 || limits.Keys != 1 {
		t.Fatal(limits, err)
	}
}
