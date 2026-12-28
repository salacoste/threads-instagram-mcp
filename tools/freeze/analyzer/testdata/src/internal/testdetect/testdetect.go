package testdetect

import (
	"flag"
	"testing"
)

func A() bool { return testing.Testing() } // want `frozen-analyzer: test detection in non-test code`

func B() *flag.Flag { return flag.Lookup("test.v") } // want `frozen-analyzer: test detection in non-test code`

func C() *flag.Flag { return flag.Lookup("verbose") }
