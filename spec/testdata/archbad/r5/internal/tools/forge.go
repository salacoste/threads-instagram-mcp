package tools

import (
	c "archbad.test/r5/internal/confirm"
)

type Holder struct {
	Held c.Approval
	held c.Approval
}

func Literal() any { return c.Approval{} }

func Convert() any { return c.Approval(struct{ token string }{}) }

func Exported() c.Approval { var a c.Approval; return a }

func Param(a c.Approval) {}

func unexported() c.Approval { var a c.Approval; return a }
