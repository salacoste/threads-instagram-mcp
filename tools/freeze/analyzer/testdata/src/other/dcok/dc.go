package dcok

import "net/http"

// Outside internal/ the rule does not apply.
func A() { _, _ = http.Get("http://example.test/") }
