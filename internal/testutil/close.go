// Package testutil provides common test helpers.
package testutil

import (
	"io"
	"testing"
)

// Close reports cleanup failures without interrupting the rest of teardown.
func Close(t testing.TB, c io.Closer) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Errorf("close %T: %v", c, err)
	}
}
