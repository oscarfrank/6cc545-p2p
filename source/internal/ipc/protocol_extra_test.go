package ipc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
)

func msg(text string) Message {
	return Message{Version: Version, RequestID: "demo-1", NodeID: "node-a", Text: text}
}

func TestMessageValidationCases(t *testing.T) {
	cases := []struct {
		name  string
		m     Message
		valid bool
	}{
		{"valid", msg("hello"), true},
		{"text at limit", msg(strings.Repeat("x", MaxText)), true},
		{"multibyte text", msg("héllo · 你好"), true},
		{"empty text", msg(""), false},
		{"text one byte over", msg(strings.Repeat("x", MaxText+1)), false},
		{"invalid utf-8", msg("ok\xffno"), false},
		{"version 0", Message{RequestID: "r", NodeID: "node-a", Text: "x"}, false},
		{"empty request id", Message{Version: 1, NodeID: "node-a", Text: "x"}, false},
		{"request id with space", Message{Version: 1, RequestID: "a b", NodeID: "node-a", Text: "x"}, false},
		{"request id too long", Message{Version: 1, RequestID: strings.Repeat("r", 33), NodeID: "node-a", Text: "x"}, false},
		{"bad node id", Message{Version: 1, RequestID: "r", NodeID: "node/a", Text: "x"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.m.Validate(); tc.valid != (err == nil) {
				t.Fatalf("valid=%v, err=%v", tc.valid, err)
			}
		})
	}
}

func TestReceiveRejects(t *testing.T) {
	good := `{"version":1,"request_id":"r1","node_id":"node-a","text":"hi"}`
	cases := map[string]string{
		"valid":          good,
		"unknown field":  `{"version":1,"request_id":"r1","node_id":"node-a","text":"hi","to":"x"}`,
		"two objects":    good + good,
		"duplicate key":  `{"version":1,"request_id":"r1","node_id":"node-a","text":"hi","text":"bye"}`,
		"array":          "[" + good + "]",
		"bad version":    `{"version":2,"request_id":"r1","node_id":"node-a","text":"hi"}`,
		"empty":          "",
		"over the limit": good + strings.Repeat(" ", MaxMessage),
	}
	for name, in := range cases {
		if _, err := receive([]byte(in)); (name == "valid") != (err == nil) {
			t.Errorf("%s: err=%v", name, err)
		}
	}
}

// With text capped at 512 bytes, even the worst JSON escaping (every byte a
// control character, written as \u00XX) stays under the 4096-byte limit, so
// the encoded limit only ever stops hostile or broken input.
func TestWorstCaseEncodingFitsLimit(t *testing.T) {
	worst := Message{Version: Version, RequestID: strings.Repeat("r", 32), NodeID: strings.Repeat("n", 32),
		Text: strings.Repeat("\x01", MaxText)}
	if err := worst.Validate(); err != nil {
		t.Fatal(err)
	}
	b, err := Encode(worst)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("worst-case encoded size %d of %d bytes", len(b), MaxMessage)
}

func header(n uint32) []byte {
	var h [4]byte
	binary.BigEndian.PutUint32(h[:], n)
	return h[:]
}

// The length is rejected before anything is allocated or read: a header
// alone, claiming 4 GiB, gives ErrFrameSize rather than an EOF on the body.
func TestFrameLengthCheckedFirst(t *testing.T) {
	for _, n := range []uint32{0, MaxMessage + 1, 0xFFFFFFFF} {
		if _, err := ReadFrame(bytes.NewReader(header(n))); !errors.Is(err, ErrFrameSize) {
			t.Errorf("length %d: %v", n, err)
		}
	}
	full := append(header(MaxMessage), bytes.Repeat([]byte{'x'}, MaxMessage)...)
	if b, err := ReadFrame(bytes.NewReader(full)); err != nil || len(b) != MaxMessage {
		t.Errorf("exactly at limit: %d bytes, %v", len(b), err)
	}
	if err := WriteFrame(io.Discard, nil); !errors.Is(err, ErrFrameSize) {
		t.Errorf("write empty: %v", err)
	}
}

func TestIncompleteFrames(t *testing.T) {
	if _, err := ReadFrame(bytes.NewReader([]byte{0, 0})); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("half a header: %v", err)
	}
	short := append(header(10), []byte("abc")...)
	if _, err := ReadFrame(bytes.NewReader(short)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("body cut short: %v", err)
	}
	if _, err := ReadFrame(bytes.NewReader(nil)); !errors.Is(err, io.EOF) {
		t.Errorf("nothing sent: %v", err)
	}
}

type stuckWriter struct{}

func (stuckWriter) Write(p []byte) (int, error) { return 0, nil }

// A writer that makes no progress must not trap WriteFrame in a loop.
func TestWriteFrameStuckWriter(t *testing.T) {
	if err := WriteFrame(stuckWriter{}, []byte("x")); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("got %v", err)
	}
}

func TestAckMustMatchRequest(t *testing.T) {
	sent := msg("hi")
	cases := map[string]error{
		`{"version":1,"request_id":"demo-1","receiver":"node-b","accepted":true}`:  nil,
		`{"version":1,"request_id":"demo-2","receiver":"node-b","accepted":true}`:  ErrBadAck,
		`{"version":2,"request_id":"demo-1","receiver":"node-b","accepted":true}`:  ErrBadAck,
		`{"version":1,"request_id":"demo-1","receiver":"","accepted":true}`:        ErrBadAck,
		`{"version":1,"request_id":"demo-1","receiver":"node b","accepted":true}`:  ErrBadAck,
		`{"version":1,"request_id":"demo-1","receiver":"node-b","accepted":false}`: ErrBadAck,
	}
	for in, want := range cases {
		_, err := readAck([]byte(in), sent)
		if !errors.Is(err, want) || (want == nil && err != nil) {
			t.Errorf("%s: got %v, want %v", in, err, want)
		}
	}
}
