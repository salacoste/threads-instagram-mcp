// Package fixturegen reports on and redacts Meta API fixtures (impl lane).
// It must not import internal/ packages or metafake.
package fixturegen

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Placeholder classes.
const (
	classToken = "token"
	classID    = "id"
	classUser  = "user"
)

// tokenKeys hold secrets: their values become <redacted:token:N>.
var tokenKeys = map[string]bool{"access_token": true, "token": true, "client_secret": true, "code": true}

// idKeys hold identifiers: "id" becomes <redacted:id:N>; user ids and handles become <redacted:user:N>.
// owner.id is covered by "id".
var idKeys = map[string]string{"id": classID, "user_id": classUser, "username": classUser}

// secretPatterns are the live-secret patterns of STORY-02-01 AC3. A matching value is a token wherever it sits.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^TH[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`^EAA[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`^IG[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`^[0-9a-fA-F]{32}$`),
}

// now is the clock behind the _source date.
var now = time.Now

// Placeholders hands out stable redaction placeholders. One value maps to one placeholder
// for the lifetime of the Placeholders, across every Redact call that shares it.
type Placeholders struct {
	byValue map[string]string
	next    map[string]int
}

// NewPlaceholders returns an empty Placeholders.
func NewPlaceholders() *Placeholders {
	return &Placeholders{byValue: map[string]string{}, next: map[string]int{}}
}

// get returns the placeholder of value, handing out the next N of class on first sight.
func (p *Placeholders) get(class, value string) string {
	if ph, ok := p.byValue[value]; ok {
		return ph
	}
	p.next[class]++
	ph := fmt.Sprintf("<redacted:%s:%d>", class, p.next[class])
	p.byValue[value] = ph
	return ph
}

// Redact replaces tokens and ids in a recorded JSON response with stable placeholders
// and sets _origin=recorded, _source=recorded:YYYY-MM-DD and _redacted=true.
//
// A raw response body is wrapped as {"_origin", "_source", "_redacted", "body"}. A document that is
// already a fixture envelope (it has "body" and "_"-prefixed keys) keeps its envelope; only body is
// redacted. Values under token keys and values matching a live-secret pattern become
// <redacted:token:N>; values under id, owner.id, user_id and username become <redacted:id:N> or
// <redacted:user:N>, and their occurrences inside other strings (permalinks) are replaced too.
func Redact(in []byte, p *Placeholders) ([]byte, error) {
	if p == nil {
		return nil, errors.New("fixturegen: nil Placeholders")
	}
	dec := json.NewDecoder(bytes.NewReader(in))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("fixturegen: parse recording: %w", err)
	}

	env, isEnvelope := doc.(map[string]any)
	if isEnvelope {
		_, hasBody := env["body"]
		isEnvelope = hasBody && hasMetaKey(env)
	}
	var body any
	if isEnvelope {
		body = env["body"]
	} else {
		body = doc
		env = map[string]any{}
	}

	// Pass 1: hand out placeholders in a stable (sorted-key) walk order.
	collect(body, "", p)
	// Pass 2: replace the values and their occurrences inside other strings.
	known := knownValues(body, p)
	env["body"] = rewrite(body, "", p, known)
	env["_origin"] = "recorded"
	env["_source"] = "recorded:" + now().UTC().Format("2006-01-02")
	env["_redacted"] = true

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(env); err != nil {
		return nil, fmt.Errorf("fixturegen: encode: %w", err)
	}
	return buf.Bytes(), nil
}

func hasMetaKey(m map[string]any) bool {
	for k := range m {
		if strings.HasPrefix(k, "_") {
			return true
		}
	}
	return false
}

// scalar returns the text of a string or number value.
func scalar(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, x != ""
	case json.Number:
		return x.String(), true
	}
	return "", false
}

func isPlaceholder(s string) bool { return strings.HasPrefix(s, "<redacted:") }

func isSecret(s string) bool {
	for _, re := range secretPatterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// classOf returns the placeholder class for a value under key, or "".
func classOf(key string, v any) string {
	s, ok := scalar(v)
	if !ok || isPlaceholder(s) {
		return ""
	}
	if tokenKeys[key] || isSecret(s) {
		return classToken
	}
	return idKeys[key]
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func collect(v any, key string, p *Placeholders) {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range sortedKeys(x) {
			collect(x[k], k, p)
		}
	case []any:
		for _, e := range x {
			collect(e, key, p)
		}
	default:
		if class := classOf(key, v); class != "" {
			s, _ := scalar(v)
			p.get(class, s)
		}
	}
}

// knownValues lists the original values of this document that have placeholders, longest first,
// so a value that contains another is replaced first.
func knownValues(body any, p *Placeholders) []string {
	seen := map[string]bool{}
	var out []string
	var walk func(v any, key string)
	walk = func(v any, key string) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				walk(e, k)
			}
		case []any:
			for _, e := range x {
				walk(e, key)
			}
		default:
			if classOf(key, v) != "" {
				s, _ := scalar(v)
				if !seen[s] {
					seen[s] = true
					out = append(out, s)
				}
			}
		}
	}
	walk(body, "")
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

func rewrite(v any, key string, p *Placeholders, known []string) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = rewrite(e, k, p, known)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = rewrite(e, key, p, known)
		}
		return out
	default:
		if class := classOf(key, v); class != "" {
			s, _ := scalar(v)
			return p.get(class, s)
		}
		if s, ok := v.(string); ok {
			for _, orig := range known {
				s = replaceWord(s, orig, p.byValue[orig])
			}
			return s
		}
		return v
	}
}

// replaceWord replaces occurrences of old in s that are not part of a longer word
// (letters, digits and '_' around them).
func replaceWord(s, old, repl string) string {
	if old == "" || !strings.Contains(s, old) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		j := strings.Index(s[i:], old)
		if j < 0 {
			b.WriteString(s[i:])
			break
		}
		start, end := i+j, i+j+len(old)
		if (start == 0 || !isWordByte(s[start-1])) && (end == len(s) || !isWordByte(s[end])) {
			b.WriteString(s[i:start])
			b.WriteString(repl)
		} else {
			b.WriteString(s[i:end])
		}
		i = end
	}
	return b.String()
}

func isWordByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

var origins = []string{"recorded", "docs", "synthesized"}

// Report scans the *.json fixtures in dir and writes one line:
// "fixtures: N, recorded: a, docs: b, synthesized: c (P%)" with P to one decimal place.
// It returns an error that names the file when a fixture has no valid _origin.
func Report(dir string, w io.Writer) error {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return fmt.Errorf("fixturegen: %w", err)
	}
	sort.Strings(paths)
	counts := map[string]int{}
	for _, path := range paths {
		b, err := os.ReadFile(path) // #nosec G304 -- fixture file from filepath.Glob
		if err != nil {
			return fmt.Errorf("fixturegen: %w", err)
		}
		var env struct {
			Origin *string `json:"_origin"`
		}
		if err := json.Unmarshal(b, &env); err != nil {
			return fmt.Errorf("fixturegen: %s: not a JSON object: %w", path, err)
		}
		switch {
		case env.Origin == nil:
			return fmt.Errorf("fixturegen: %s: no _origin", path)
		case !contains(origins, *env.Origin):
			return fmt.Errorf("fixturegen: %s: _origin %q is not one of %s", path, *env.Origin, strings.Join(origins, ", "))
		}
		counts[*env.Origin]++
	}
	n := len(paths)
	share := 0.0
	if n > 0 {
		share = float64(counts["synthesized"]) * 100 / float64(n)
	}
	_, err = fmt.Fprintf(w, "fixtures: %d, recorded: %d, docs: %d, synthesized: %d (%.1f%%)\n",
		n, counts["recorded"], counts["docs"], counts["synthesized"], share)
	return err
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
