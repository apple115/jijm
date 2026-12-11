package app

import (
	"testing"
)

func noFailureRow(t *testing.T, c *chatState) {
	t.Helper()
	for _, item := range c.items {
		if item.Kind == ChatNotice && item.IsErr {
			t.Fatalf("a failure row appeared: %+v", item)
		}
	}
}
