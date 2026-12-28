package frozenskip

import "testing"

func TestSkips(t *testing.T) {
	t.Skip("later")        // want `frozen-analyzer: skip in frozen test`
	t.Skipf("later %d", 1) // want `frozen-analyzer: skip in frozen test`
	t.SkipNow()            // want `frozen-analyzer: skip in frozen test`
	t.Run("sub", func(t *testing.T) {
		t.Skip("nested") // want `frozen-analyzer: skip in frozen test`
	})
}

func TestNoSkip(t *testing.T) {
	t.Log("fine")
	t.Run("sub", func(t *testing.T) {})
}
