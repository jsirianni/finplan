package config

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Logging controls the destination and bounded retention of server logs.
type Logging struct {
	Output, Path                      string
	MaxSizeMB, MaxBackups, MaxAgeDays int
	Compress                          bool
}

func logging(v *viper.Viper) (Logging, error) {
	l := Logging{Output: "stdio", Path: v.GetString("logging.file.path"), MaxSizeMB: 100, MaxBackups: 7, MaxAgeDays: 30, Compress: true}
	if v.IsSet("logging.output") {
		l.Output = v.GetString("logging.output")
	}
	switch l.Output {
	case "stdio":
	case "file":
		if strings.TrimSpace(l.Path) == "" {
			return l, errors.New("logging.file.path is required for file output")
		}
	default:
		return l, errors.New("logging.output must be stdio or file")
	}
	const prefix = "logging.file.rotation."
	for _, limit := range []struct {
		key string
		dst *int
		max uint64
	}{
		{"max_size_mb", &l.MaxSizeMB, math.MaxInt32},
		{"max_backups", &l.MaxBackups, math.MaxInt32},
		{"max_age_days", &l.MaxAgeDays, math.MaxInt64 / uint64(24*time.Hour)},
	} {
		key := prefix + limit.key
		if !v.IsSet(key) {
			continue
		}
		n, err := strconv.ParseUint(v.GetString(key), 10, 32)
		if err != nil || n < 1 || n > limit.max {
			return l, fmt.Errorf("%s must be an integer from 1 to %d", key, limit.max)
		}
		*limit.dst = int(n)
	}
	if key := prefix + "compress"; v.IsSet(key) {
		switch v.GetString(key) {
		case "true":
			l.Compress = true
		case "false":
			l.Compress = false
		default:
			return l, errors.New("logging.file.rotation.compress must be true or false")
		}
	}
	return l, nil
}
