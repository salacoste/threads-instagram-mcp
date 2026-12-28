package seam

// C is an exported constant.
const C = 1

// V is an exported variable.
var V = "v"

// T has one exported and one unexported field.
type T struct {
	X int
	y int
}

// M has a value receiver.
func (t T) M() string { return V }

// P has a pointer receiver.
func (t *T) P() {}

// F is an exported function.
func F(a int) error { return nil }
