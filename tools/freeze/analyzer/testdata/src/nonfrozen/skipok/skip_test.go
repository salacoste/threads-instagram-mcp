package skipok

import "testing"

// Not matched by the frozen globs, so skipping is allowed here.
func TestSkipsAllowed(t *testing.T) {
	t.Skip("allowed outside frozen files")
}
