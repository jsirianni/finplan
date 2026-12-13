package main

import (
	"fmt"
	"strconv"

	"finplan/internal/storage"
)

func hostedLimits(lookup func(string) (string, bool)) (storage.Limits, error) {
	limits := storage.DefaultLimits()
	for key, dst := range map[string]*int{"FINPLAN_MAX_PLANS": &limits.Plans, "FINPLAN_MAX_API_KEYS": &limits.Keys} {
		if raw, ok := lookup(key); ok {
			n, err := strconv.ParseUint(raw, 10, 32)
			if err != nil || n < 1 || n > 1000 {
				return limits, fmt.Errorf("%s must be an integer from 1 to 1000", key)
			}
			*dst = int(n)
		}
	}
	return limits, nil
}
