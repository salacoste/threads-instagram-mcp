package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
)

// PayloadDigest computes the lowercase hex SHA-256 of intent encoded as canonical JSON
// (sorted object keys at every level, no insignificant whitespace, UTF-8, shortest numbers,
// including "kind").
func PayloadDigest(intent Intent) (string, error) {
	sum, err := payloadDigestBytes(intent)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(sum[:]), nil
}

func payloadDigestBytes(intent Intent) ([32]byte, error) {
	if intent == nil || isNilIntent(intent) {
		return [32]byte{}, errors.New("domain: nil intent")
	}
	kind := intent.Kind()
	if kind == "" {
		return [32]byte{}, errors.New("domain: intent has empty kind")
	}

	raw, err := json.Marshal(intent)
	if err != nil {
		return [32]byte{}, fmt.Errorf("domain: marshal intent: %w", err)
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return [32]byte{}, fmt.Errorf("domain: decode intent object: %w", err)
	}
	if obj == nil {
		obj = make(map[string]any)
	}
	obj["kind"] = string(kind)

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(obj); err != nil {
		return [32]byte{}, fmt.Errorf("domain: encode canonical intent: %w", err)
	}
	canonical := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	return sha256.Sum256(canonical), nil
}

// Digest is an alias for PayloadDigest (STORY-07-01 AC5).
func Digest(intent Intent) (string, error) {
	return PayloadDigest(intent)
}

func isNilIntent(intent Intent) bool {
	if intent == nil {
		return true
	}
	rv := reflect.ValueOf(intent)
	k := rv.Kind()
	if k == reflect.Pointer || k == reflect.Interface || k == reflect.Map || k == reflect.Slice || k == reflect.Chan || k == reflect.Func {
		return rv.IsNil()
	}
	return false
}
