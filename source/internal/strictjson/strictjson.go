// Package strictjson is the one JSON decoding policy every transport uses:
// exactly one object, no duplicate or unknown keys, nothing after it.
package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode"
)

// Error carries a stable label.
type Error struct{ Label string }

func (e *Error) Error() string { return "json: " + e.Label }
func fail(label string) error  { return &Error{label} }

// Decode parses data into dst. Callers must bound the input size first.
func Decode(data []byte, dst any) error {
	trimmed := bytes.TrimLeft(data, " \t\r\n")
	if len(trimmed) == 0 {
		return fail("empty_body")
	}
	if trimmed[0] != '{' {
		return fail("expected_object")
	}
	if err := rejectDupKeys(trimmed); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return decodeErr(err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return fail("trailing_data")
	}
	return nil
}

func rejectDupKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if _, err := dec.Token(); err != nil {
		return fail("malformed_json")
	}
	seen := make(map[string]bool)
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return fail("malformed_json")
		}
		k := foldKey(key)
		if seen[k] {
			return fail("duplicate_field")
		}
		seen[k] = true
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return fail("malformed_json")
		}
	}
	return nil
}

func foldKey(s string) string {
	return strings.Map(func(r rune) rune {
		min := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < min {
				min = f
			}
		}
		return min
	}, s)
}

func decodeErr(err error) error {
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.As(err, &typeErr):
		return fail("invalid_field_type")
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return fail("unknown_field")
	default:
		return fail("malformed_json")
	}
}
