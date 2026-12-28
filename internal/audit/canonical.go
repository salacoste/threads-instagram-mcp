// Package audit implements the append-only, hash-chained audit log (STORY-09-01, STORY-09-02).
package audit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"
)

// GenesisPrevHash is the 64-character hex prev_hash used for seq 1.
const GenesisPrevHash = "0000000000000000000000000000000000000000000000000000000000000000"

// canonicalTimeLayout is fixed-width UTC RFC 3339 with nanosecond precision.
const canonicalTimeLayout = "2006-01-02T15:04:05.000000000Z"

// Entry is a single audit event to be appended to the hash-chained audit log.
type Entry struct {
	At          time.Time
	PrincipalID string
	Actor       string
	Action      string
	Target      string
	OpID        string
	Detail      map[string]any
}

// Hash computes hex(sha256(prevHashHex || canonical)).
func Hash(prevHash string, canonical []byte) string {
	h := sha256.New()
	_, _ = h.Write([]byte(prevHash))
	_, _ = h.Write(canonical)
	return hex.EncodeToString(h.Sum(nil))
}

// Canonical encodes (seq, e) as deterministic canonical JSON:
//   - keys sorted lexicographically at every object level (after NFC normalization)
//   - no insignificant whitespace
//   - timestamps in RFC 3339 UTC with nanoseconds
//   - numbers in shortest canonical form
//   - all strings and object keys NFC-normalized
func Canonical(seq int64, e Entry) ([]byte, error) {
	detail := e.Detail
	if detail == nil {
		detail = map[string]any{}
	}

	var buf bytes.Buffer
	buf.WriteByte('{')

	// Top-level keys in strict lexicographical order:
	// action, actor, at, detail, op_id, principal_id, seq, target.
	writeCanonicalString(&buf, "action")
	buf.WriteByte(':')
	writeCanonicalString(&buf, e.Action)

	buf.WriteByte(',')
	writeCanonicalString(&buf, "actor")
	buf.WriteByte(':')
	writeCanonicalString(&buf, e.Actor)

	buf.WriteByte(',')
	writeCanonicalString(&buf, "at")
	buf.WriteByte(':')
	writeCanonicalString(&buf, formatCanonicalTime(e.At))

	buf.WriteByte(',')
	writeCanonicalString(&buf, "detail")
	buf.WriteByte(':')
	if err := writeCanonicalMap(&buf, detail); err != nil {
		return nil, fmt.Errorf("audit: canonical detail: %w", err)
	}

	buf.WriteByte(',')
	writeCanonicalString(&buf, "op_id")
	buf.WriteByte(':')
	writeCanonicalString(&buf, e.OpID)

	buf.WriteByte(',')
	writeCanonicalString(&buf, "principal_id")
	buf.WriteByte(':')
	writeCanonicalString(&buf, e.PrincipalID)

	buf.WriteByte(',')
	writeCanonicalString(&buf, "seq")
	buf.WriteByte(':')
	buf.WriteString(strconv.FormatInt(seq, 10))

	buf.WriteByte(',')
	writeCanonicalString(&buf, "target")
	buf.WriteByte(':')
	writeCanonicalString(&buf, e.Target)

	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func formatCanonicalTime(t time.Time) string {
	return t.UTC().Format(canonicalTimeLayout)
}

func encodeCanonicalDetail(detail map[string]any) (string, error) {
	if detail == nil {
		return "{}", nil
	}
	var buf bytes.Buffer
	if err := writeCanonicalMap(&buf, detail); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func writeCanonicalMap(buf *bytes.Buffer, m map[string]any) error {
	if len(m) == 0 {
		buf.WriteString("{}")
		return nil
	}
	normalized := make(map[string]any, len(m))
	keys := make([]string, 0, len(m))
	for k, v := range m {
		nk := norm.NFC.String(k)
		if _, exists := normalized[nk]; exists {
			return fmt.Errorf("duplicate key %q after NFC normalization", nk)
		}
		normalized[nk] = v
		keys = append(keys, nk)
	}
	slices.Sort(keys)

	buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		writeCanonicalString(buf, k)
		buf.WriteByte(':')
		if err := writeCanonicalValue(buf, normalized[k]); err != nil {
			return fmt.Errorf("key %q: %w", k, err)
		}
	}
	buf.WriteByte('}')
	return nil
}

func writeCanonicalValue(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
		return nil
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
		return nil
	case string:
		writeCanonicalString(buf, x)
		return nil
	case int:
		buf.WriteString(strconv.FormatInt(int64(x), 10))
		return nil
	case int8:
		buf.WriteString(strconv.FormatInt(int64(x), 10))
		return nil
	case int16:
		buf.WriteString(strconv.FormatInt(int64(x), 10))
		return nil
	case int32:
		buf.WriteString(strconv.FormatInt(int64(x), 10))
		return nil
	case int64:
		buf.WriteString(strconv.FormatInt(x, 10))
		return nil
	case uint:
		buf.WriteString(strconv.FormatUint(uint64(x), 10))
		return nil
	case uint8:
		buf.WriteString(strconv.FormatUint(uint64(x), 10))
		return nil
	case uint16:
		buf.WriteString(strconv.FormatUint(uint64(x), 10))
		return nil
	case uint32:
		buf.WriteString(strconv.FormatUint(uint64(x), 10))
		return nil
	case uint64:
		buf.WriteString(strconv.FormatUint(x, 10))
		return nil
	case float32:
		return writeCanonicalFloat(buf, float64(x))
	case float64:
		return writeCanonicalFloat(buf, x)
	case json.Number:
		return writeCanonicalJSONNumber(buf, x)
	case time.Time:
		writeCanonicalString(buf, formatCanonicalTime(x))
		return nil
	case map[string]any:
		return writeCanonicalMap(buf, x)
	case map[string]string:
		m := make(map[string]any, len(x))
		for k, val := range x {
			m[k] = val
		}
		return writeCanonicalMap(buf, m)
	case []any:
		buf.WriteByte('[')
		for i, elem := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalValue(buf, elem); err != nil {
				return fmt.Errorf("index %d: %w", i, err)
			}
		}
		buf.WriteByte(']')
		return nil
	case []string:
		buf.WriteByte('[')
		for i, elem := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeCanonicalString(buf, elem)
		}
		buf.WriteByte(']')
		return nil
	default:
		raw, err := json.Marshal(x)
		if err != nil {
			return fmt.Errorf("unsupported value %T: %w", x, err)
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var parsed any
		if err := dec.Decode(&parsed); err != nil {
			return fmt.Errorf("re-decode value %T: %w", x, err)
		}
		return writeCanonicalValue(buf, parsed)
	}
}

func writeCanonicalJSONNumber(buf *bytes.Buffer, n json.Number) error {
	s := strings.TrimSpace(string(n))
	if s == "" {
		return errors.New("empty json.Number")
	}
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		buf.WriteString(strconv.FormatInt(i, 10))
		return nil
	}
	if u, err := strconv.ParseUint(s, 10, 64); err == nil {
		buf.WriteString(strconv.FormatUint(u, 10))
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("invalid json.Number %q: %w", s, err)
	}
	return writeCanonicalFloat(buf, f)
}

func writeCanonicalFloat(buf *bytes.Buffer, f float64) error {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return fmt.Errorf("non-finite float %v", f)
	}
	if f == 0 {
		buf.WriteByte('0')
		return nil
	}
	abs := math.Abs(f)
	if abs < 1e-6 || abs >= 1e21 {
		s := strconv.FormatFloat(f, 'e', -1, 64)
		// Strip leading zero from two-digit exponents (e.g. 1e-07 -> 1e-7) to match RFC 8785 / shortest form.
		if idx := strings.IndexByte(s, 'e'); idx != -1 && idx+3 < len(s) {
			sign := s[idx+1]
			exp := s[idx+2:]
			if (sign == '+' || sign == '-') && len(exp) == 2 && exp[0] == '0' {
				s = s[:idx+2] + exp[1:]
			}
		}
		buf.WriteString(s)
		return nil
	}
	buf.WriteString(strconv.FormatFloat(f, 'f', -1, 64))
	return nil
}

func writeCanonicalString(buf *bytes.Buffer, s string) {
	nfc := norm.NFC.String(s)
	buf.WriteByte('"')
	for _, r := range nfc {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			if r < 0x20 {
				buf.WriteString(`\u00`)
				const hexDigits = "0123456789abcdef"
				buf.WriteByte(hexDigits[(r>>4)&0xf])
				buf.WriteByte(hexDigits[r&0xf])
			} else {
				buf.WriteRune(r)
			}
		}
	}
	buf.WriteByte('"')
}
