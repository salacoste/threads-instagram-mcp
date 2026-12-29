package obs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// RedactedValue is the replacement string emitted for redacted keys, secrets, and URL query parameters.
const RedactedValue = "[REDACTED]"

var denyListKeys = map[string]struct{}{
	"token":           {},
	"access_token":    {},
	"refresh_token":   {},
	"client_secret":   {},
	"app_secret":      {},
	"appsecret_proof": {},
	"secret":          {},
	"password":        {},
	"authorization":   {},
	"code":            {},
	"approval_code":   {},
	"kek":             {},
	"dek":             {},
	"hmac_key":        {},
	"pepper":          {},
}

var urlQuerySecretRe = regexp.MustCompile(`(?i)([?&])(access_token|appsecret_proof|client_secret|code)=([^&#\s"'<>]+)`)

// SecretRegistry is a thread-safe registry of secret values to scrub from logs and JSON payloads.
type SecretRegistry struct {
	mu     sync.RWMutex
	seen   map[string]struct{}
	values []string // kept sorted by descending length, then lexicographically
}

var (
	defaultRegOnce sync.Once
	defaultReg     *SecretRegistry
)

// NewSecretRegistry returns a new empty SecretRegistry.
func NewSecretRegistry() *SecretRegistry {
	return &SecretRegistry{
		seen: make(map[string]struct{}),
	}
}

// DefaultRegistry returns the process-wide SecretRegistry.
func DefaultRegistry() *SecretRegistry {
	defaultRegOnce.Do(func() {
		defaultReg = NewSecretRegistry()
	})
	return defaultReg
}

// Register adds secret to the registry. Empty strings and duplicates are ignored.
func (r *SecretRegistry) Register(secret string) {
	if r == nil || secret == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		r.seen = make(map[string]struct{})
	}
	if _, ok := r.seen[secret]; ok {
		return
	}
	r.seen[secret] = struct{}{}
	next := make([]string, len(r.values)+1)
	copy(next, r.values)
	next[len(r.values)] = secret
	sort.Slice(next, func(i, j int) bool {
		if len(next[i]) != len(next[j]) {
			return len(next[i]) > len(next[j])
		}
		return next[i] < next[j]
	})
	r.values = next
}

// Values returns a snapshot copy of all registered secret values.
func (r *SecretRegistry) Values() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.values) == 0 {
		return nil
	}
	out := make([]string, len(r.values))
	copy(out, r.values)
	return out
}

// RedactString replaces every occurrence of any registered secret in s with "[REDACTED]".
func (r *SecretRegistry) RedactString(s string) string {
	if r == nil || s == "" {
		return s
	}
	r.mu.RLock()
	vals := r.values
	r.mu.RUnlock()
	for _, secret := range vals {
		if strings.Contains(s, secret) {
			s = strings.ReplaceAll(s, secret, RedactedValue)
		}
	}
	return s
}

func isDeniedKey(key string) bool {
	_, ok := denyListKeys[strings.ToLower(strings.TrimSpace(key))]
	return ok
}

func scrubURLQuerySecrets(s string) string {
	if s == "" || !strings.ContainsAny(s, "?&") {
		return s
	}
	return urlQuerySecretRe.ReplaceAllString(s, "${1}${2}="+RedactedValue)
}

func scrubString(s string, reg *SecretRegistry) string {
	if s == "" {
		return s
	}
	if reg != nil {
		s = reg.RedactString(s)
	}
	return scrubURLQuerySecrets(s)
}

type redactingHandler struct {
	next slog.Handler
	reg  *SecretRegistry
}

// NewRedactingHandler wraps next so that deny-list attr keys, registered secrets in reg,
// and URL query secrets (access_token, client_secret, code) are replaced with "[REDACTED]".
func NewRedactingHandler(next slog.Handler, reg *SecretRegistry) slog.Handler {
	return &redactingHandler{
		next: next,
		reg:  reg,
	}
}

func (h *redactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *redactingHandler) Handle(ctx context.Context, r slog.Record) error {
	nr := slog.NewRecord(r.Time, r.Level, scrubString(r.Message, h.reg), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		nr.AddAttrs(h.redactAttr(a))
		return true
	})
	return h.next.Handle(ctx, nr)
}

func (h *redactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	redacted := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		redacted[i] = h.redactAttr(a)
	}
	return &redactingHandler{
		next: h.next.WithAttrs(redacted),
		reg:  h.reg,
	}
}

func (h *redactingHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return &redactingHandler{
		next: h.next.WithGroup(name),
		reg:  h.reg,
	}
}

func (h *redactingHandler) redactAttr(a slog.Attr) slog.Attr {
	a.Value = a.Value.Resolve()
	if isDeniedKey(a.Key) {
		return slog.String(a.Key, RedactedValue)
	}
	switch a.Value.Kind() {
	case slog.KindGroup:
		group := a.Value.Group()
		out := make([]slog.Attr, len(group))
		for i, ga := range group {
			out[i] = h.redactAttr(ga)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(out...)}
	case slog.KindString:
		return slog.String(a.Key, scrubString(a.Value.String(), h.reg))
	case slog.KindAny:
		v := a.Value.Any()
		if s, ok := safeErrorOrStringer(v); ok {
			return slog.String(a.Key, scrubString(s, h.reg))
		}
		return a
	case slog.KindBool, slog.KindDuration, slog.KindFloat64, slog.KindInt64, slog.KindTime, slog.KindUint64, slog.KindLogValuer:
		return a
	default:
		return a
	}
}

func safeErrorOrStringer(v any) (s string, ok bool) {
	if v == nil {
		return "", false
	}
	defer func() {
		if recover() != nil {
			s = ""
			ok = false
		}
	}()
	switch x := v.(type) {
	case error:
		return x.Error(), true
	case fmt.Stringer:
		return x.String(), true
	default:
		return "", false
	}
}

// RedactJSON redacts deny-list keys, DefaultRegistry secrets, and URL query secrets from JSON data.
func RedactJSON(data []byte) []byte {
	return RedactJSONWith(data, DefaultRegistry())
}

// RedactJSONWith redacts deny-list keys, secrets registered in reg, and URL query secrets from JSON data.
func RedactJSONWith(data []byte, reg *SecretRegistry) []byte {
	if len(bytes.TrimSpace(data)) == 0 {
		out := make([]byte, len(data))
		copy(out, data)
		return out
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		// Malformed JSON: fall back to scrubbing raw text so secrets never leak.
		return []byte(scrubString(string(data), reg))
	}

	redacted := redactJSONValue(parsed, reg)

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(redacted); err != nil {
		return []byte(scrubString(string(data), reg))
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

func redactJSONValue(v any, reg *SecretRegistry) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if isDeniedKey(k) {
				out[k] = RedactedValue
			} else {
				out[k] = redactJSONValue(val, reg)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = redactJSONValue(elem, reg)
		}
		return out
	case string:
		return scrubString(x, reg)
	default:
		return v
	}
}
