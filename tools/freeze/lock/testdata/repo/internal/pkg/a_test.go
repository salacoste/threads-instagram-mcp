package pkg_test

import "testing"

func TestB(t *testing.T) {
	t.Run("x", func(t *testing.T) {})
	name := "dynamic"
	t.Run(name, func(t *testing.T) {})
}

func TestA(t *testing.T) {}

func helper(t *testing.T) { t.Helper() }
