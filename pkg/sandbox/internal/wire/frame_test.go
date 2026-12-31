package wire

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

// TestFrameRoundTrip checks that frames of every kind survive writing and reading in sequence, that
// the end of input at a frame boundary is io.EOF and that the wire form of a frame is a kind byte,
// a length and the payload.
func TestFrameRoundTrip(t *testing.T) {
	frames := []Frame{
		{KindHeader, []byte(`{"a":1}`)},
		{KindData, []byte("bytes")},
		{KindData, []byte{}},
		{KindAck, []byte{0, 0, 0, 0, 0, 0, 0, 9}},
		{KindEnd, []byte{}},
		{KindCall, []byte("request")},
		{KindReply, []byte("reply")},
		{KindReply, []byte{}},
		{KindKeepalive, []byte{}},
	}
	var buf bytes.Buffer
	for _, f := range frames {
		if err := WriteFrame(&buf, f); err != nil {
			t.Fatalf("WriteFrame(%q): %v", f.Kind, err)
		}
	}
	for _, want := range frames {
		got, err := ReadFrame(&buf, MaxDataPayload)
		if err != nil || got.Kind != want.Kind || !bytes.Equal(got.Payload, want.Payload) {
			t.Fatalf("ReadFrame = %q %q, %v; want %q %q", got.Kind, got.Payload, err, want.Kind, want.Payload)
		}
	}
	if _, err := ReadFrame(&buf, MaxDataPayload); !errors.Is(err, io.EOF) {
		t.Errorf("ReadFrame at the frame boundary = %v, want io.EOF", err)
	}

	var wire bytes.Buffer
	if err := WriteFrame(&wire, Frame{KindData, []byte("xy")}); err != nil {
		t.Fatal(err)
	}
	if want := []byte{'D', 0, 0, 0, 2, 'x', 'y'}; !bytes.Equal(wire.Bytes(), want) {
		t.Errorf("wire form = %v, want %v", wire.Bytes(), want)
	}
}

// TestKeepaliveFrameIsEmpty checks that a keepalive frame is accepted empty and that one with a
// payload is ErrMalformed on writing, which writes nothing, and on reading.
func TestKeepaliveFrameIsEmpty(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteFrame(&buf, Frame{Kind: KindKeepalive}); err != nil {
		t.Fatal(err)
	}
	if want := []byte{'K', 0, 0, 0, 0}; !bytes.Equal(buf.Bytes(), want) {
		t.Errorf("wire form = %v, want %v", buf.Bytes(), want)
	}
	if f, err := ReadFrame(&buf, 16); err != nil || f.Kind != KindKeepalive || len(f.Payload) != 0 {
		t.Errorf("ReadFrame = %+v, %v", f, err)
	}
	buf.Reset()
	if err := WriteFrame(&buf, Frame{KindKeepalive, []byte("x")}); !errors.Is(err, ErrMalformed) || buf.Len() != 0 {
		t.Errorf("WriteFrame of a non-empty keepalive: %v, %d bytes written", err, buf.Len())
	}
	if _, err := ReadFrame(bytes.NewReader([]byte{'K', 0, 0, 0, 1, 'x'}), 16); !errors.Is(err, ErrMalformed) {
		t.Errorf("non-empty keepalive frame: %v, want ErrMalformed", err)
	}
	for k, want := range map[Kind]byte{KindCall: 'C', KindReply: 'R', KindKeepalive: 'K'} {
		if byte(k) != want {
			t.Errorf("kind %q has the byte %q", byte(k), want)
		}
	}
}

// TestFrameRejectsOversizeAndTruncation checks that a payload over the limit is refused as
// ErrOversize without being read, that an unknown kind or non-empty end frame is ErrMalformed on
// read and write, and that input cut inside a frame is io.ErrUnexpectedEOF.
func TestFrameRejectsOversizeAndTruncation(t *testing.T) {
	// A header that claims a huge payload over a reader that holds only the header: the
	// payload must not be read, so the error is ErrOversize rather than an unexpected EOF.
	claim := []byte{'D', 0xff, 0xff, 0xff, 0xff}
	if _, err := ReadFrame(bytes.NewReader(claim), 16); !errors.Is(err, ErrOversize) {
		t.Errorf("a claimed 4 GiB payload: %v, want ErrOversize", err)
	}
	over := append([]byte{'H', 0, 0, 0, 17}, make([]byte, 17)...)
	if _, err := ReadFrame(bytes.NewReader(over), 16); !errors.Is(err, ErrOversize) {
		t.Errorf("a payload one over the limit: %v, want ErrOversize", err)
	}
	atLimit := append([]byte{'H', 0, 0, 0, 16}, make([]byte, 16)...)
	if _, err := ReadFrame(bytes.NewReader(atLimit), 16); err != nil {
		t.Errorf("a payload at the limit: %v", err)
	}

	if _, err := ReadFrame(bytes.NewReader([]byte{'Z', 0, 0, 0, 0}), 16); !errors.Is(err, ErrMalformed) {
		t.Errorf("unknown kind: %v, want ErrMalformed", err)
	}
	if _, err := ReadFrame(bytes.NewReader([]byte{'E', 0, 0, 0, 1, 'x'}), 16); !errors.Is(err, ErrMalformed) {
		t.Errorf("non-empty end frame: %v, want ErrMalformed", err)
	}

	cut := []struct {
		name string
		data []byte
	}{
		{"inside the header", []byte{'D', 0, 0}},
		{"after the header", []byte{'D', 0, 0, 0, 3}},
		{"inside the payload", []byte{'D', 0, 0, 0, 3, 'a'}},
	}
	for _, c := range cut {
		if _, err := ReadFrame(bytes.NewReader(c.data), 16); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("cut %s: %v, want io.ErrUnexpectedEOF", c.name, err)
		}
	}
	if _, err := ReadFrame(bytes.NewReader(nil), 16); !errors.Is(err, io.EOF) {
		t.Errorf("empty input: %v, want io.EOF", err)
	}

	var buf bytes.Buffer
	if err := WriteFrame(&buf, Frame{Kind: 'Z'}); !errors.Is(err, ErrMalformed) {
		t.Errorf("WriteFrame of an unknown kind: %v, want ErrMalformed", err)
	}
	if err := WriteFrame(&buf, Frame{KindEnd, []byte("x")}); !errors.Is(err, ErrMalformed) {
		t.Errorf("WriteFrame of a non-empty end frame: %v, want ErrMalformed", err)
	}
	if buf.Len() != 0 {
		t.Errorf("a rejected frame wrote %d bytes", buf.Len())
	}
}

// TestDecodeHeaderIsStrict checks that decoding a header accepts exactly one JSON object of the
// expected shape and refuses unknown fields, trailing content, other types and truncated documents.
func TestDecodeHeaderIsStrict(t *testing.T) {
	type hdr struct {
		A int    `json:"a"`
		B string `json:"b"`
	}
	p, err := EncodeHeader(hdr{A: 1, B: "x"})
	if err != nil {
		t.Fatal(err)
	}
	var got hdr
	if err := DecodeHeader(p, &got); err != nil || got != (hdr{1, "x"}) {
		t.Fatalf("DecodeHeader = %+v, %v", got, err)
	}
	if err := DecodeHeader([]byte(`{"a":1}  `), &got); err != nil {
		t.Errorf("trailing whitespace: %v", err)
	}
	bad := map[string]string{
		"unknown field":      `{"a":1,"c":2}`,
		"trailing garbage":   `{"a":1}x`,
		"second value":       `{"a":1}{"a":2}`,
		"second scalar":      `{"a":1} 7`,
		"not an object":      `[1]`,
		"empty":              ``,
		"wrong field type":   `{"a":"s"}`,
		"truncated document": `{"a":1`,
	}
	for name, in := range bad {
		var v hdr
		if err := DecodeHeader([]byte(in), &v); err == nil {
			t.Errorf("%s: %q was accepted", name, in)
		}
	}
	if !strings.Contains(string(p), `"a"`) {
		t.Errorf("EncodeHeader = %s", p)
	}
}
