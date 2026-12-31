package wire

import (
	"bytes"
	"errors"
	"io"
	"math"
	"strings"
	"testing"
	"time"
)

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

// TestValidService checks that a service name is 1 to 255 bytes of valid UTF-8 without a NUL.
func TestValidService(t *testing.T) {
	for name, s := range map[string]string{
		"one byte":              "a",
		"typical":               "credential.sign",
		"255 bytes":             strings.Repeat("s", MaxServiceLen),
		"multi-byte characters": "服务/ü",
		"255 bytes of text":     strings.Repeat("é", MaxServiceLen/2) + "x",
		"control and space":     "a b\t\n",
	} {
		if err := ValidService(s); err != nil {
			t.Errorf("%s: %q rejected: %v", name, s, err)
		}
	}
	for name, s := range map[string]string{
		"empty":          "",
		"256 bytes":      strings.Repeat("s", MaxServiceLen+1),
		"NUL":            "a\x00b",
		"only a NUL":     "\x00",
		"invalid UTF-8":  "a\xffb",
		"truncated rune": "\xe6\x9c",
	} {
		if err := ValidService(s); err == nil {
			t.Errorf("%s: %q accepted", name, s)
		}
	}
}

func bodyOf(n int) []byte { return bytes.Repeat([]byte{'b'}, n) }

// TestCallFramePayloads checks that request and reply frame payloads survive encoding and decoding,
// at their extremes, and that the bytes are the documented layout.
func TestCallFramePayloads(t *testing.T) {
	longest := strings.Repeat("s", MaxServiceLen)
	for name, want := range map[string]CallRequest{
		"typical":             {ID: 7, Service: "svc", Body: []byte("body")},
		"empty body":          {ID: 0, Service: "svc"},
		"longest service":     {ID: math.MaxUint64, Service: longest, Body: bodyOf(100)},
		"body with NUL bytes": {ID: 1, Service: "s", Body: []byte{0, 0, 0xff, 0}},
	} {
		p, err := EncodeCallRequest(want)
		if err != nil {
			t.Fatalf("request %s: encode: %v", name, err)
		}
		got, err := DecodeCallRequest(p)
		if err != nil {
			t.Fatalf("request %s: decode: %v", name, err)
		}
		if got.ID != want.ID || got.Service != want.Service || !bytes.Equal(got.Body, want.Body) {
			t.Errorf("request %s: round trip = %+v, want %+v", name, got, want)
		}
	}
	for name, want := range map[string]CallReply{
		"answer":             {ID: 7, Code: CallCodeOK, Body: []byte("answer")},
		"empty answer":       {ID: 0, Code: CallCodeOK},
		"failed":             {ID: math.MaxUint64, Code: CallCodeFailed, Cause: "boom"},
		"failed, no cause":   {ID: 2, Code: CallCodeFailed},
		"no handler":         {ID: 3, Code: CallCodeNoHandler, Cause: "no handler for x"},
		"longest cause":      {ID: 4, Code: CallCodeFailed, Cause: strings.Repeat("c", MaxCallCause)},
		"answer of NUL":      {ID: 5, Code: CallCodeOK, Body: []byte{0, 0}},
		"cause with unicode": {ID: 6, Code: CallCodeNoHandler, Cause: "没有处理方"},
	} {
		p, err := EncodeCallReply(want)
		if err != nil {
			t.Fatalf("reply %s: encode: %v", name, err)
		}
		got, err := DecodeCallReply(p)
		if err != nil {
			t.Fatalf("reply %s: decode: %v", name, err)
		}
		if got.ID != want.ID || got.Code != want.Code || got.Cause != want.Cause || !bytes.Equal(got.Body, want.Body) {
			t.Errorf("reply %s: round trip = %+v, want %+v", name, got, want)
		}
	}

	p, err := EncodeCallRequest(CallRequest{ID: 0x0102030405060708, Service: "s", Body: []byte("b")})
	if want := []byte{1, 2, 3, 4, 5, 6, 7, 8, 0, 0, 0, 1, 's', 'b'}; err != nil || !bytes.Equal(p, want) {
		t.Errorf("request payload = %v, %v; want %v", p, err, want)
	}
	p, err = EncodeCallReply(CallReply{ID: 258, Code: CallCodeFailed, Cause: "x"})
	if want := []byte{0, 0, 0, 0, 0, 0, 1, 2, 1, 'x'}; err != nil || !bytes.Equal(p, want) {
		t.Errorf("failed reply payload = %v, %v; want %v", p, err, want)
	}
	p, err = EncodeCallReply(CallReply{ID: 1, Code: CallCodeOK, Body: []byte("ab")})
	if want := []byte{0, 0, 0, 0, 0, 0, 0, 1, 0, 'a', 'b'}; err != nil || !bytes.Equal(p, want) {
		t.Errorf("answer reply payload = %v, %v; want %v", p, err, want)
	}
	p, err = EncodeCallReply(CallReply{ID: 1, Code: CallCodeNoHandler})
	if want := []byte{0, 0, 0, 0, 0, 0, 0, 1, 68}; err != nil || !bytes.Equal(p, want) {
		t.Errorf("no-handler reply payload = %v, %v; want %v", p, err, want)
	}
}

// TestCallFramePayloadsReject checks that every malformed request or reply payload, and every
// request or reply that cannot be encoded, is answered with ErrMalformed.
func TestCallFramePayloadsReject(t *testing.T) {
	id := []byte{0, 0, 0, 0, 0, 0, 0, 1}
	req := func(nameLen byte, rest string) []byte {
		return append(append(append([]byte{}, id...), 0, 0, 0, nameLen), rest...)
	}
	reply := func(code byte, rest string) []byte {
		return append(append(append([]byte{}, id...), code), rest...)
	}
	longName := strings.Repeat("s", MaxServiceLen+1)
	for name, p := range map[string][]byte{
		"request shorter than the fixed part": req(1, "s")[:11],
		"request that is empty":               nil,
		"service length beyond the payload":   req(5, "abc"),
		"service length one over the rest":    req(4, "abc"),
		"service length of zero":              req(0, "body"),
		"service name of 256 bytes":           append(append(append([]byte{}, id...), 0, 0, 1, 0), longName...),
		"service name with a NUL":             req(3, "a\x00b"),
		"service name that is not UTF-8":      req(2, "\xff\xfe"),
		"service length of 4 GiB":             append(append([]byte{}, id...), 0xff, 0xff, 0xff, 0xff, 's'),
	} {
		if _, err := DecodeCallRequest(p); !errors.Is(err, ErrMalformed) {
			t.Errorf("request, %s: %v, want ErrMalformed", name, err)
		}
	}
	for name, p := range map[string][]byte{
		"reply shorter than the fixed part": reply(0, "")[:8],
		"reply that is empty":               nil,
		"code 2":                            reply(2, ""),
		"code 69":                           reply(69, "no server"),
		"code 255":                          reply(255, ""),
		"cause over the limit":              reply(1, strings.Repeat("c", MaxCallCause+1)),
		"no-handler cause over the limit":   reply(68, strings.Repeat("c", MaxCallCause+1)),
	} {
		if _, err := DecodeCallReply(p); !errors.Is(err, ErrMalformed) {
			t.Errorf("reply, %s: %v, want ErrMalformed", name, err)
		}
	}
	if _, err := DecodeCallReply(reply(0, strings.Repeat("a", MaxCallCause+1))); err != nil {
		t.Errorf("an answer longer than MaxCallCause is not a cause: %v", err)
	}

	for name, r := range map[string]CallRequest{
		"empty service":     {},
		"256-byte service":  {Service: longName},
		"NUL in service":    {Service: "a\x00"},
		"service not UTF-8": {Service: "\xc3"},
	} {
		if p, err := EncodeCallRequest(r); !errors.Is(err, ErrMalformed) || p != nil {
			t.Errorf("encoding a request with %s: %q, %v; want ErrMalformed", name, p, err)
		}
	}
	for name, r := range map[string]CallReply{
		"code 2":                    {Code: 2},
		"code 69":                   {Code: CallCodeNoServer},
		"cause with code 0":         {Code: CallCodeOK, Cause: "x"},
		"body with code 1":          {Code: CallCodeFailed, Body: []byte("x")},
		"body with code 68":         {Code: CallCodeNoHandler, Body: []byte("x")},
		"cause over the limit":      {Code: CallCodeFailed, Cause: strings.Repeat("c", MaxCallCause+1)},
		"no-handler cause too long": {Code: CallCodeNoHandler, Cause: strings.Repeat("c", MaxCallCause+1)},
	} {
		if p, err := EncodeCallReply(r); !errors.Is(err, ErrMalformed) || p != nil {
			t.Errorf("encoding a reply with %s: %q, %v; want ErrMalformed", name, p, err)
		}
	}
}

// TestCallFrameLimit checks that the frame limit holds the largest request and reply frames for a
// call limit and not one byte more, and that the limits and the keepalive interval have their
// values.
func TestCallFrameLimit(t *testing.T) {
	if MaxServiceLen != 255 || MaxCallCause != 4096 || MaxCallLimit != math.MaxUint32 || KeepaliveInterval != 30*time.Second {
		t.Fatalf("limits: %d, %d, %d, %v", MaxServiceLen, MaxCallCause, int64(MaxCallLimit), KeepaliveInterval)
	}
	service := strings.Repeat("s", MaxServiceLen)
	for _, callLimit := range []int64{MaxCallCause, MaxCallCause + 1, 1 << 16, 1 << 20} {
		limit := CallFrameLimit(callLimit)
		if want := 12 + MaxServiceLen + int(callLimit); limit != want {
			t.Fatalf("CallFrameLimit(%d) = %d, want %d", callLimit, limit, want)
		}
		maxRequest, err := EncodeCallRequest(CallRequest{ID: 1, Service: service, Body: bodyOf(int(callLimit))})
		if err != nil {
			t.Fatal(err)
		}
		maxReply, err := EncodeCallReply(CallReply{ID: 1, Code: CallCodeOK, Body: bodyOf(int(callLimit))})
		if err != nil {
			t.Fatal(err)
		}
		maxCause, err := EncodeCallReply(CallReply{ID: 1, Code: CallCodeFailed, Cause: strings.Repeat("c", MaxCallCause)})
		if err != nil {
			t.Fatal(err)
		}
		for name, c := range map[string]struct {
			kind Kind
			p    []byte
		}{
			"request": {KindCall, maxRequest},
			"reply":   {KindReply, maxReply},
			"cause":   {KindReply, maxCause},
		} {
			var buf bytes.Buffer
			if err := WriteFrame(&buf, Frame{c.kind, c.p}); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadFrame(&buf, limit); err != nil {
				t.Errorf("call limit %d: the largest %s frame, %d bytes: %v", callLimit, name, len(c.p), err)
			}
		}
		if len(maxRequest) != limit {
			t.Errorf("call limit %d: the largest request is %d bytes, the limit %d", callLimit, len(maxRequest), limit)
		}
		var buf bytes.Buffer
		if err := WriteFrame(&buf, Frame{KindCall, append(maxRequest, 'x')}); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadFrame(&buf, limit); !errors.Is(err, ErrOversize) {
			t.Errorf("call limit %d: one byte over the largest request: %v, want ErrOversize", callLimit, err)
		}
	}

	if got, want := CallFrameLimit(1), 12+MaxServiceLen+MaxCallCause; got != want {
		t.Errorf("CallFrameLimit(1) = %d, want %d: a cause must fit", got, want)
	}
	want := min(int64(12+MaxServiceLen)+MaxCallLimit, math.MaxInt)
	if got := CallFrameLimit(MaxCallLimit); int64(got) != want {
		t.Errorf("CallFrameLimit(MaxCallLimit) = %d, want %d", got, want)
	}
	if got := CallFrameLimit(math.MaxInt64); int64(got) != want {
		t.Errorf("CallFrameLimit(math.MaxInt64) = %d, want %d", got, want)
	}
}

// TestSocketRequest checks that a socket request survives writing and reading with its body left
// unread, that a malformed head is refused, and that end of input is io.EOF only between requests.
func TestSocketRequest(t *testing.T) {
	for name, c := range map[string]struct {
		service string
		body    []byte
	}{
		"typical":         {"svc", []byte("hello")},
		"empty body":      {"svc", nil},
		"longest service": {strings.Repeat("s", MaxServiceLen), bodyOf(1000)},
		"one-byte name":   {"x", []byte{0, 0xff}},
	} {
		var buf bytes.Buffer
		if err := WriteSocketRequest(&buf, c.service, c.body); err != nil {
			t.Fatalf("%s: write: %v", name, err)
		}
		buf.WriteString("next")
		head, err := ReadSocketRequestHead(&buf)
		if err != nil || head.Service != c.service || int(head.BodyLen) != len(c.body) {
			t.Fatalf("%s: head = %+v, %v; want %q and %d body bytes", name, head, err, c.service, len(c.body))
		}
		rest := buf.Bytes()
		if want := append(append([]byte{}, c.body...), "next"...); !bytes.Equal(rest, want) {
			t.Errorf("%s: after the head %q is left, want the body and what follows: %q", name, rest, want)
		}
	}

	headOf := func(b ...byte) io.Reader { return bytes.NewReader(b) }
	nameLen256 := append([]byte{0, 0, 1, 0}, strings.Repeat("s", 256)...)
	for name, r := range map[string]io.Reader{
		"name length 0":            headOf(0, 0, 0, 0, 0, 0, 0, 1),
		"name length 256, unread":  headOf(0, 0, 1, 0),
		"name length 256, present": bytes.NewReader(nameLen256),
		"name length 4 GiB":        headOf(0xff, 0xff, 0xff, 0xff),
		"NUL in the name":          headOf(0, 0, 0, 3, 'a', 0, 'b', 0, 0, 0, 0),
		"name that is not UTF-8":   headOf(0, 0, 0, 2, 0xff, 0xfe, 0, 0, 0, 0),
		"name starting with a NUL": headOf(0, 0, 0, 1, 0, 0, 0, 0, 0),
	} {
		if _, err := ReadSocketRequestHead(r); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v, want ErrMalformed", name, err)
		}
	}

	if _, err := ReadSocketRequestHead(bytes.NewReader(nil)); !errors.Is(err, io.EOF) {
		t.Errorf("empty input: %v, want io.EOF", err)
	}
	var full bytes.Buffer
	if err := WriteSocketRequest(&full, "svc", []byte("body")); err != nil {
		t.Fatal(err)
	}
	headLen := 4 + 3 + 4
	for cut := 1; cut < headLen; cut++ {
		if _, err := ReadSocketRequestHead(bytes.NewReader(full.Bytes()[:cut])); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("input cut after %d bytes: %v, want io.ErrUnexpectedEOF", cut, err)
		}
	}
	if _, err := ReadSocketRequestHead(bytes.NewReader(full.Bytes()[:headLen])); err != nil {
		t.Errorf("a head whose body has not arrived: %v", err)
	}

	for name, service := range map[string]string{"empty": "", "256 bytes": strings.Repeat("s", 256), "NUL": "a\x00"} {
		var buf bytes.Buffer
		if err := WriteSocketRequest(&buf, service, []byte("b")); !errors.Is(err, ErrMalformed) || buf.Len() != 0 {
			t.Errorf("writing a request with a %s service: %v, %d bytes written; want ErrMalformed and none", name, err, buf.Len())
		}
	}
	boom := errors.New("boom")
	if err := WriteSocketRequest(failingWriter{boom}, "svc", []byte("b")); !errors.Is(err, boom) {
		t.Errorf("a failing writer: %v", err)
	}
}

// TestSocketReply checks that a socket reply survives writing and reading with its payload left
// unread, that a code other than 0, 1 and 68 is refused on both sides, and that end of input is
// io.EOF only between replies.
func TestSocketReply(t *testing.T) {
	for name, c := range map[string]struct {
		code    CallCode
		payload []byte
	}{
		"answer":           {CallCodeOK, []byte("answer")},
		"empty answer":     {CallCodeOK, nil},
		"failure":          {CallCodeFailed, []byte("handler failed")},
		"failure, no text": {CallCodeFailed, nil},
		"no handler":       {CallCodeNoHandler, []byte("no handler for x")},
		"large answer":     {CallCodeOK, bodyOf(100 << 10)},
	} {
		var buf bytes.Buffer
		if err := WriteSocketReply(&buf, c.code, c.payload); err != nil {
			t.Fatalf("%s: write: %v", name, err)
		}
		buf.WriteString("next")
		head, err := ReadSocketReplyHead(&buf)
		if err != nil || head.Code != c.code || int(head.PayloadLen) != len(c.payload) {
			t.Fatalf("%s: head = %+v, %v; want code %d and %d payload bytes", name, head, err, c.code, len(c.payload))
		}
		if want := append(append([]byte{}, c.payload...), "next"...); !bytes.Equal(buf.Bytes(), want) {
			t.Errorf("%s: the payload was consumed or altered", name)
		}
	}

	for _, code := range []byte{2, 67, 69, 255} {
		if _, err := ReadSocketReplyHead(bytes.NewReader([]byte{code, 0, 0, 0, 0})); !errors.Is(err, ErrMalformed) {
			t.Errorf("reading code %d: %v, want ErrMalformed", code, err)
		}
		var buf bytes.Buffer
		if err := WriteSocketReply(&buf, CallCode(code), []byte("x")); !errors.Is(err, ErrMalformed) || buf.Len() != 0 {
			t.Errorf("writing code %d: %v, %d bytes written; want ErrMalformed and none", code, err, buf.Len())
		}
	}

	if _, err := ReadSocketReplyHead(bytes.NewReader(nil)); !errors.Is(err, io.EOF) {
		t.Errorf("empty input: %v, want io.EOF", err)
	}
	for cut := 1; cut < 5; cut++ {
		if _, err := ReadSocketReplyHead(bytes.NewReader([]byte{1, 0, 0, 0, 3}[:cut])); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("input cut after %d bytes: %v, want io.ErrUnexpectedEOF", cut, err)
		}
	}
	boom := errors.New("boom")
	if err := WriteSocketReply(failingWriter{boom}, CallCodeOK, []byte("a")); !errors.Is(err, boom) {
		t.Errorf("a failing writer: %v", err)
	}
}

// TestSocketMessagesAreStable checks the bytes of a socket request and of a reply of each code
// against literals, and the names the socket and the call program have, so a format change fails.
func TestSocketMessagesAreStable(t *testing.T) {
	if CallsSocket != "calls" || CallPath != "/.speed-sandbox/call" {
		t.Errorf("CallsSocket = %q, CallPath = %q", CallsSocket, CallPath)
	}
	var buf bytes.Buffer
	if err := WriteSocketRequest(&buf, "svc", []byte("hi")); err != nil {
		t.Fatal(err)
	}
	if want := []byte{0, 0, 0, 3, 's', 'v', 'c', 0, 0, 0, 2, 'h', 'i'}; !bytes.Equal(buf.Bytes(), want) {
		t.Errorf("request = %v, want %v", buf.Bytes(), want)
	}
	for name, c := range map[string]struct {
		code    CallCode
		payload string
		want    []byte
	}{
		"answer":     {CallCodeOK, "ok", []byte{0, 0, 0, 0, 2, 'o', 'k'}},
		"failure":    {CallCodeFailed, "bad", []byte{1, 0, 0, 0, 3, 'b', 'a', 'd'}},
		"no handler": {CallCodeNoHandler, "no", []byte{68, 0, 0, 0, 2, 'n', 'o'}},
	} {
		buf.Reset()
		if err := WriteSocketReply(&buf, c.code, []byte(c.payload)); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(buf.Bytes(), c.want) {
			t.Errorf("%s reply = %v, want %v", name, buf.Bytes(), c.want)
		}
	}
}
