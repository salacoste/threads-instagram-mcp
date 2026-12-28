package cienv

import (
	"os"
	osalias "os"
)

func A() string { return os.Getenv("CI") } // want `frozen-analyzer: CI environment branching`

func B() string { return os.Getenv("GO_TEST_SHORT") } // want `frozen-analyzer: CI environment branching`

func C() (string, bool) { return os.LookupEnv("CI") } // want `frozen-analyzer: CI environment branching`

func D() string { return osalias.Getenv("CI") } // want `frozen-analyzer: CI environment branching`

func E() string { return os.Getenv("HOME") }

func F() string { return os.Getenv("CITY") }
