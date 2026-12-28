package errs

import "fmt"

// ErrorBody is the object under the "error" key of structuredContent.
type ErrorBody struct {
	Kind      Code           `json:"kind"`
	Message   string         `json:"message"`
	Hint      string         `json:"hint"`
	Retryable bool           `json:"retryable"`
	Details   map[string]any `json:"details,omitempty"`
	Upstream  *UpstreamError `json:"upstream,omitempty"`
}

// Envelope is the structuredContent of an error CallToolResult: {"error": {...}}.
type Envelope struct {
	Error ErrorBody `json:"error"`
}

// WireError is what goes on the wire for one error.
type WireError struct {
	// Structured is the structuredContent object.
	Structured Envelope
	// Text is the one-line LLM text: "<kind>: <message> (hint: <hint>)".
	Text string
}

// Wire converts any error to its wire form. A non-errs error becomes code internal
// with message "internal error".
func Wire(err error) WireError {
	e, ok := As(err)
	if !ok {
		info, _ := lookupCode(CodeInternal)
		body := ErrorBody{
			Kind:      CodeInternal,
			Message:   "internal error",
			Hint:      info.Hint,
			Retryable: info.Retryable,
		}
		return WireError{
			Structured: Envelope{Error: body},
			Text:       formatWireText(body),
		}
	}

	hint := e.Hint
	if hint == "" {
		if info, found := lookupCode(e.Code); found {
			hint = info.Hint
		}
	}

	body := ErrorBody{
		Kind:      e.Code,
		Message:   e.msg,
		Hint:      hint,
		Retryable: e.Retryable,
		Details:   e.Details,
		Upstream:  e.Upstream,
	}
	return WireError{
		Structured: Envelope{Error: body},
		Text:       formatWireText(body),
	}
}

func formatWireText(b ErrorBody) string {
	return fmt.Sprintf("%s: %s (hint: %s)", b.Kind, b.Message, b.Hint)
}
