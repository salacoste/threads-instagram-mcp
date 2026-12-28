package pkg_test

import "testing"

func FuzzC(f *testing.F) {
	f.Add("seed")
	f.Fuzz(func(t *testing.T, s string) {})
}

func ExampleThing() {}
