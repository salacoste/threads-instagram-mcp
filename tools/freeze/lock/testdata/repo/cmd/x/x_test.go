package x_test

import "testing"

// Not matched by any frozen glob, so it must stay out of the lock.
func TestNotFrozen(t *testing.T) {}
