package ipc

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/strictjson"
	"fmt"
	"io"
	"unicode/utf8"
)

const MaxMessage = 4096
const Version = 1
const MaxText = 512 // bytes of UTF-8

var ErrUnimplemented = errors.New("unimplemented protocol operation")

var (
	ErrFrameSize = errors.New("frame length out of range")
	ErrTooLarge  = errors.New("encoded message over limit")
	ErrBadAck    = errors.New("acknowledgement does not match the request")
)

type Message struct {
	Version   int    `json:"version"`
	RequestID string `json:"request_id"`
	NodeID    string `json:"node_id"`
	Text      string `json:"text"`
}
type Ack struct {
	Version   int    `json:"version"`
	RequestID string `json:"request_id"`
	Receiver  string `json:"receiver"`
	Accepted  bool   `json:"accepted"`
}

// Validate checks the version, both IDs and a 1-512 byte UTF-8 text. NodeID
// is the sender's claim about itself; nothing on this channel verifies it.
func (m Message) Validate() error {
	if m.Version != Version {
		return fmt.Errorf("unsupported version %d", m.Version)
	}
	if !config.ValidID(m.RequestID) {
		return errors.New("invalid request_id")
	}
	if !config.ValidID(m.NodeID) {
		return errors.New("invalid node_id")
	}
	if len(m.Text) == 0 || len(m.Text) > MaxText {
		return fmt.Errorf("text must be 1-%d bytes, got %d", MaxText, len(m.Text))
	}
	// encoding/json would quietly turn bad bytes into U+FFFD, so the sender
	// has to catch this before encoding or the receiver gets altered text.
	if !utf8.ValidString(m.Text) {
		return errors.New("text is not valid UTF-8")
	}
	return nil
}
func Encode(v any) ([]byte, error) {
	b, e := json.Marshal(v)
	if e != nil {
		return nil, e
	}
	if len(b) == 0 || len(b) > MaxMessage {
		return nil, errors.New("message exceeds limit")
	}
	return b, nil
}

// Decode is bounded and strict: one JSON object within MaxMessage bytes, no
// unknown or duplicate keys, nothing after it. Semantic checks are Validate's.
func Decode(data []byte, v any) error {
	if len(data) > MaxMessage {
		return fmt.Errorf("%w: %d bytes", ErrTooLarge, len(data))
	}
	return strictjson.Decode(data, v)
}

// WriteFrame sends a 4-byte big-endian length and the payload in one buffer,
// looping in case the writer takes fewer bytes than offered.
func WriteFrame(w io.Writer, data []byte) error {
	if len(data) == 0 || len(data) > MaxMessage {
		return fmt.Errorf("%w: %d", ErrFrameSize, len(data))
	}
	buf := make([]byte, 4+len(data))
	binary.BigEndian.PutUint32(buf, uint32(len(data)))
	copy(buf[4:], data)
	for len(buf) > 0 {
		n, err := w.Write(buf)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		buf = buf[n:]
	}
	return nil
}

// ReadFrame reads one frame. The length is checked before the body buffer
// is allocated, so a hostile header can't make us allocate gigabytes.
// Deadlines belong to the caller's connection, not to this function.
func ReadFrame(r io.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, fmt.Errorf("frame header: %w", err)
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > MaxMessage {
		return nil, fmt.Errorf("%w: %d", ErrFrameSize, n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, fmt.Errorf("frame body: %w", err)
	}
	return body, nil
}

// receive turns received bytes into a message the inbox may store.
func receive(data []byte) (Message, error) {
	var m Message
	if err := Decode(data, &m); err != nil {
		return m, err
	}
	return m, m.Validate()
}

// readAck decodes a reply and checks it belongs to the request that was
// sent, using the supplied checkAck plus a well-formed receiver ID.
func readAck(data []byte, sent Message) (Ack, error) {
	var a Ack
	if err := Decode(data, &a); err != nil {
		return a, fmt.Errorf("ack: %w", err)
	}
	if err := checkAck(a, sent); err != nil || !config.ValidID(a.Receiver) {
		return a, fmt.Errorf("%w: version=%d request_id=%q receiver=%q", ErrBadAck, a.Version, a.RequestID, a.Receiver)
	}
	return a, nil
}
