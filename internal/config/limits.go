package config

import (
	"fmt"
	"strconv"

	"finplan/internal/storage"
	"github.com/spf13/viper"
)

func hostedLimits(v *viper.Viper) (storage.Limits, error) {
	limits := storage.DefaultLimits()
	for key, dst := range map[string]*int{"limits.max_plans": &limits.Plans, "limits.max_api_keys": &limits.Keys} {
		if v.IsSet(key) {
			raw := v.GetString(key)
			n, err := strconv.ParseUint(raw, 10, 32)
			if err != nil || n < 1 || n > 1000 {
				return limits, fmt.Errorf("%s must be an integer from 1 to 1000", envName(key))
			}
			*dst = int(n)
		}
	}
	return limits, nil
}
