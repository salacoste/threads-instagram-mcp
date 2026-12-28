package testkit_test

import "testing"

// noPanic runs f and turns a panic from the code under test into a test failure.
// A bare panic would abort the whole test binary and hide every later test.
func noPanic(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("unexpected panic: %v", r)
		}
	}()
	f()
}
