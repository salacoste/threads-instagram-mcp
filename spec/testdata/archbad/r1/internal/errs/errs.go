package errs

import "fmt"

func New(s string) error { return fmt.Errorf("%s", s) }
