package strictjson

import (
	"errors"
	"testing"
)

func TestDecodeLabels(t *testing.T) {
	type msg struct {
		Status string `json:"status"`
	}
	cases := map[string]string{
		`{"status":"ok"}`:                "",
		` {"status":"ok"} ` + "\n":       "",
		``:                               "empty_body",
		`null`:                           "expected_object",
		`[1]`:                            "expected_object",
		`{"status":`:                     "malformed_json",
		`{"status":"a","Status":"b"}`:    "duplicate_field",
		`{"status":"a","ſtatus":"b"}`:    "duplicate_field",
		`{"status":1}`:                   "invalid_field_type",
		`{"status":"ok","extra":true}`:   "unknown_field",
		`{"status":"ok"}{"status":"ok"}`: "trailing_data",
		`{"status":"ok"} x`:              "trailing_data",
	}
	for in, want := range cases {
		var m msg
		err := Decode([]byte(in), &m)
		var je *Error
		switch {
		case want == "" && err != nil:
			t.Errorf("%q: unexpected %v", in, err)
		case want != "" && (!errors.As(err, &je) || je.Label != want):
			t.Errorf("%q: got %v, want %s", in, err, want)
		}
	}
}
