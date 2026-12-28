package confirm

type Approval struct{ token string }

func Mint() Approval { return Approval{token: "x"} }
