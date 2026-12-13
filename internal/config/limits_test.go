package config

import (
	"testing"

	"finplan/internal/storage"
	"github.com/spf13/viper"
)

func TestHostedLimits(t *testing.T) {
	v := viper.New()
	if limits, err := hostedLimits(v); err != nil || limits != storage.DefaultLimits() {
		t.Fatal(limits, err)
	}
	for _, key := range []string{"limits.max_plans", "limits.max_api_keys"} {
		for _, bad := range []string{"", "0", "-1", "1001", "bad"} {
			v.Set(key, bad)
			if _, err := hostedLimits(v); err == nil {
				t.Fatal(key, bad)
			}
		}
		v = viper.New()
	}
	v.Set("limits.max_plans", "25")
	v.Set("limits.max_api_keys", "1")
	if limits, err := hostedLimits(v); err != nil || limits.Plans != 25 || limits.Keys != 1 {
		t.Fatal(limits, err)
	}
}
