// Package obs holds observability: the slog JSON logger (ADR-14).
package obs

import (
	"io"
	"log/slog"
)

// NewLogger returns a JSON slog.Logger that writes one line per record to w, drops records below level,
// and redacts secrets via DefaultRegistry.
func NewLogger(w io.Writer, level slog.Level) *slog.Logger {
	if w == nil {
		w = io.Discard
	}
	base := slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level: level,
	})
	return slog.New(NewRedactingHandler(base, DefaultRegistry()))
}
