// Package testutil provides common test helpers.
package testutil

import (
	"io"
	"testing"
)

// Close reports cleanup failures without interrupting the rest of teardown.
func Close(tb testing.TB, c io.Closer) {
	tb.Helper()
	if err := c.Close(); err != nil {
		tb.Errorf("close %T: %v", c, err)
	}
}
