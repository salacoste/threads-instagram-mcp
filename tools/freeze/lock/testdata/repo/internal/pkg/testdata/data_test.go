package data

import "testing"

// Go never runs packages under testdata, so these names must stay out of the lock.
func TestInTestdata(t *testing.T) {}
