package web

import (
	"testing"

	"go.uber.org/goleak"
)

// Call before setting up fixtures in sequential tests. Cleanup runs in
// reverse order so the check sees only goroutines that outlive the request
// and its fixtures, excluding those already running when the test started.
func checkRequestLeaks(t *testing.T) {
	t.Helper()
	before := goleak.IgnoreCurrent()
	t.Cleanup(func() { goleak.VerifyNone(t, before) })
}
