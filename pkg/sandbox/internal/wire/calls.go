package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"time"
	"unicode/utf8"
)

// serve-calls reads and writes frames of this package on its standard input and output, and the
// two directions carry different frames:
//
//   - standard input: a ServeCallsRequest header frame, then only KindReply frames until the
//     connection is closed. No end frame follows.
//   - standard output: only KindCall and KindKeepalive frames. There is no header frame and no
//     end frame.

const (
	// MaxServiceLen is the longest service name, in bytes.
	MaxServiceLen = 255

	// MaxCallCause is the most bytes of a failure cause a reply frame carries. A sender
	// truncates a longer cause; a receiver rejects one.
	MaxCallCause = 4 << 10

	// MaxCallLimit is the largest ServeCallsRequest.CallLimit and the largest request body or
	// answer body a socket message carries: what its four-byte length holds.
	MaxCallLimit = math.MaxUint32

	// KeepaliveInterval is how often serve-calls writes a KindKeepalive frame while it has
	// nothing else to write. sandbox.manager and the supervisor use this one value.
	KeepaliveInterval = 30 * time.Second
)

// ValidService reports whether name is a service name: 1 to MaxServiceLen bytes of valid UTF-8
// holding no NUL. Every place that takes a service name applies this rule.
func ValidService(name string) error {
	switch {
	case name == "":
		return errors.New("wire: service name is empty")
	case len(name) > MaxServiceLen:
		return fmt.Errorf("wire: service name is %d bytes, over %d", len(name), MaxServiceLen)
	}
	if err := validText("service name", name); err != nil {
		return err
	}
	if !utf8.ValidString(name) {
		return errors.New("wire: service name is not valid UTF-8")
	}
	return nil
}

func malformed(err error) error { return fmt.Errorf("%w: %w", ErrMalformed, err) }

// CallCode is the result of a call, as one byte in a CallReply and in a socket reply. The
// values are those of call's exit codes of the same meaning.
type CallCode uint8

const (
	// CallCodeOK means the answer body is the handler's answer.
	CallCodeOK CallCode = 0
	// CallCodeFailed means the handler answered with an error, timed out, or the request or the
	// answer was over the call limit. The cause is text.
	CallCodeFailed CallCode = 1
	// CallCodeNoHandler means no handler takes the service name.
	CallCodeNoHandler CallCode = 68
	// CallCodeNoServer is call's exit code when nobody serves its requests. It appears in no
	// message: every encoder and decoder of this file rejects it.
	CallCodeNoServer CallCode = 69
)

// Validate rejects a value outside CallCodeOK, CallCodeFailed and CallCodeNoHandler with an
// error that wraps ErrMalformed.
func (c CallCode) Validate() error {
	switch c {
	case CallCodeOK, CallCodeFailed, CallCodeNoHandler:
		return nil
	}
	return fmt.Errorf("%w: call code %d", ErrMalformed, uint8(c))
}

const (
	callIDSize         = 8
	callLenSize        = 4
	callRequestFixed   = callIDSize + callLenSize
	callReplyFixed     = callIDSize + 1
	socketReplyHeadLen = 1 + callLenSize
)

// CallFrameLimit is the limit both sides give ReadFrame for a KindCall or KindReply frame, where
// callLimit is the ServeCallsRequest.CallLimit in force. It is 12 + MaxServiceLen +
// max(callLimit, MaxCallCause) bytes: the request frame's fixed part, the longest service name,
// and the larger of a body and a cause. A reply frame, whose fixed part is 9 bytes, fits.
// callLimit is taken as at most MaxCallLimit, and the result is at most the largest int.
func CallFrameLimit(callLimit int64) int {
	callLimit = min(callLimit, MaxCallLimit)
	limit := int64(callRequestFixed) + MaxServiceLen + max(callLimit, MaxCallCause)
	return int(min(limit, math.MaxInt)) //nolint:gosec // G115: bounded by the min above.
}

// CallRequest is the payload of a KindCall frame, written by serve-calls. ID is chosen by
// serve-calls and is unique among the requests of one run of serve-calls; the reply carries it
// back. The body is not larger than the CallLimit of the ServeCallsRequest.
//
// The encoding is the ID as 8 bytes big-endian, the length of Service as 4 bytes big-endian,
// Service, and Body as the rest. It follows Version.
type CallRequest struct {
	ID      uint64
	Service string
	Body    []byte
}

// EncodeCallRequest returns the payload of a KindCall frame. It answers an error that wraps
// ErrMalformed for a Service that ValidService rejects.
func EncodeCallRequest(r CallRequest) ([]byte, error) {
	if err := ValidService(r.Service); err != nil {
		return nil, malformed(err)
	}
	p := make([]byte, 0, callRequestFixed+len(r.Service)+len(r.Body))
	p = binary.BigEndian.AppendUint64(p, r.ID)
	p = binary.BigEndian.AppendUint32(p, uint32(len(r.Service))) //nolint:gosec // G115: at most MaxServiceLen, checked above.
	p = append(p, r.Service...)
	return append(p, r.Body...), nil
}

// DecodeCallRequest splits the payload of a KindCall frame. Body aliases p. It answers an error
// that wraps ErrMalformed for a payload shorter than the fixed part, a service name length
// beyond the payload, or a service name that ValidService rejects.
func DecodeCallRequest(p []byte) (CallRequest, error) {
	if len(p) < callRequestFixed {
		return CallRequest{}, fmt.Errorf("%w: call request payload is %d bytes, under %d", ErrMalformed, len(p), callRequestFixed)
	}
	id := binary.BigEndian.Uint64(p)
	n := binary.BigEndian.Uint32(p[callIDSize:])
	rest := p[callRequestFixed:]
	if uint64(n) > uint64(len(rest)) {
		return CallRequest{}, fmt.Errorf("%w: service name of %d bytes in a payload with %d left", ErrMalformed, n, len(rest))
	}
	service := string(rest[:n])
	if err := ValidService(service); err != nil {
		return CallRequest{}, malformed(err)
	}
	return CallRequest{ID: id, Service: service, Body: rest[n:]}, nil
}

// CallReply is the payload of a KindReply frame, written by sandbox.manager. ID is that of the
// CallRequest it answers. Body is the answer when Code is CallCodeOK and Cause, text, is the
// reason otherwise; the other one is empty. Body is not larger than the CallLimit of the
// ServeCallsRequest, and Cause is at most MaxCallCause bytes.
//
// The encoding is the ID as 8 bytes big-endian, Code as one byte, and Body or Cause as the
// rest. It follows Version.
type CallReply struct {
	ID    uint64
	Code  CallCode
	Body  []byte
	Cause string
}

// Validate rejects a Code outside the three, a Cause with CallCodeOK, a Body without it, and a
// Cause over MaxCallCause bytes. Every error wraps ErrMalformed.
func (r CallReply) Validate() error {
	if err := r.Code.Validate(); err != nil {
		return err
	}
	if r.Code == CallCodeOK {
		if r.Cause != "" {
			return fmt.Errorf("%w: a successful call reply carries a cause", ErrMalformed)
		}
		return nil
	}
	if len(r.Body) != 0 {
		return fmt.Errorf("%w: a call reply with code %d carries a body", ErrMalformed, uint8(r.Code))
	}
	if len(r.Cause) > MaxCallCause {
		return fmt.Errorf("%w: cause is %d bytes, over %d", ErrMalformed, len(r.Cause), MaxCallCause)
	}
	return nil
}

// EncodeCallReply returns the payload of a KindReply frame, or the error of Validate.
func EncodeCallReply(r CallReply) ([]byte, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	p := make([]byte, 0, callReplyFixed+len(r.Body)+len(r.Cause))
	p = binary.BigEndian.AppendUint64(p, r.ID)
	p = append(p, byte(r.Code))
	p = append(p, r.Body...)
	return append(p, r.Cause...), nil
}

// DecodeCallReply splits the payload of a KindReply frame. Body aliases p. It answers an error
// that wraps ErrMalformed for a payload shorter than the fixed part, a code outside the three,
// and a cause over MaxCallCause bytes.
func DecodeCallReply(p []byte) (CallReply, error) {
	if len(p) < callReplyFixed {
		return CallReply{}, fmt.Errorf("%w: call reply payload is %d bytes, under %d", ErrMalformed, len(p), callReplyFixed)
	}
	r := CallReply{ID: binary.BigEndian.Uint64(p), Code: CallCode(p[callIDSize])}
	rest := p[callReplyFixed:]
	if r.Code == CallCodeOK {
		r.Body = rest
		return r, nil
	}
	r.Cause = string(rest)
	if err := r.Validate(); err != nil {
		return CallReply{}, err
	}
	return r, nil
}

// readFull fills buf. EOF is io.EOF only when atBoundary says no byte of the message was read
// before; otherwise it is io.ErrUnexpectedEOF.
func readFull(r io.Reader, buf []byte, atBoundary bool) error {
	_, err := io.ReadFull(r, buf)
	if err == io.EOF && !atBoundary {
		return io.ErrUnexpectedEOF
	}
	return err
}

// The socket named CallsSocket carries one request and its reply for each connection, and the
// messages never change across versions. A request is the service name's length as 4 bytes
// big-endian, the service name, the request body's length as 4 bytes big-endian, and the body.
// A reply is a CallCode as 1 byte, the payload's length as 4 bytes big-endian, and the payload:
// the answer body for CallCodeOK, the cause as text otherwise.

// WriteSocketRequest writes a socket request. It answers an error that wraps ErrMalformed for a
// service that ValidService rejects, and ErrOversize for a body over MaxCallLimit bytes.
func WriteSocketRequest(w io.Writer, service string, body []byte) error {
	if err := ValidService(service); err != nil {
		return malformed(err)
	}
	if uint64(len(body)) > MaxCallLimit {
		return ErrOversize
	}
	head := make([]byte, 0, callLenSize+len(service)+callLenSize)
	head = binary.BigEndian.AppendUint32(head, uint32(len(service))) //nolint:gosec // G115: at most MaxServiceLen, checked above.
	head = append(head, service...)
	head = binary.BigEndian.AppendUint32(head, uint32(len(body))) //nolint:gosec // G115: at most MaxCallLimit, checked above.
	if _, err := w.Write(head); err != nil {
		return err
	}
	if len(body) == 0 {
		return nil
	}
	_, err := w.Write(body)
	return err
}

// SocketRequestHead is a socket request up to its body: the service name and the length of the
// body that follows on the connection.
type SocketRequestHead struct {
	Service string
	BodyLen uint32
}

// ReadSocketRequestHead reads a socket request up to its body, which it leaves unread, so the
// caller can refuse a body that is too long. A service name length of 0 or over MaxServiceLen, or
// a name that ValidService rejects, is an error that wraps ErrMalformed; the former is answered
// before the name is read. End of input before the first byte is io.EOF, and inside the head
// io.ErrUnexpectedEOF.
func ReadSocketRequestHead(r io.Reader) (SocketRequestHead, error) {
	var n [callLenSize]byte
	if err := readFull(r, n[:], true); err != nil {
		return SocketRequestHead{}, err
	}
	nameLen := binary.BigEndian.Uint32(n[:])
	if nameLen == 0 || nameLen > MaxServiceLen {
		return SocketRequestHead{}, fmt.Errorf("%w: service name of %d bytes", ErrMalformed, nameLen)
	}
	name := make([]byte, nameLen)
	if err := readFull(r, name, false); err != nil {
		return SocketRequestHead{}, err
	}
	if err := ValidService(string(name)); err != nil {
		return SocketRequestHead{}, malformed(err)
	}
	if err := readFull(r, n[:], false); err != nil {
		return SocketRequestHead{}, err
	}
	return SocketRequestHead{Service: string(name), BodyLen: binary.BigEndian.Uint32(n[:])}, nil
}

// WriteSocketReply writes a socket reply. It answers an error that wraps ErrMalformed for a code
// that CallCode.Validate rejects, and ErrOversize for a payload over MaxCallLimit bytes.
func WriteSocketReply(w io.Writer, code CallCode, payload []byte) error {
	if err := code.Validate(); err != nil {
		return err
	}
	if uint64(len(payload)) > MaxCallLimit {
		return ErrOversize
	}
	head := make([]byte, 0, socketReplyHeadLen)
	head = append(head, byte(code))
	head = binary.BigEndian.AppendUint32(head, uint32(len(payload))) //nolint:gosec // G115: at most MaxCallLimit, checked above.
	if _, err := w.Write(head); err != nil {
		return err
	}
	if len(payload) == 0 {
		return nil
	}
	_, err := w.Write(payload)
	return err
}

// SocketReplyHead is a socket reply up to its payload: the code and the length of the payload
// that follows on the connection.
type SocketReplyHead struct {
	Code       CallCode
	PayloadLen uint32
}

// ReadSocketReplyHead reads a socket reply up to its payload, which it leaves unread, so the
// caller can copy it on without holding it. A code outside CallCodeOK, CallCodeFailed and
// CallCodeNoHandler is an error that wraps ErrMalformed. End of input before the first byte is
// io.EOF, and inside the head io.ErrUnexpectedEOF.
func ReadSocketReplyHead(r io.Reader) (SocketReplyHead, error) {
	var head [socketReplyHeadLen]byte
	if err := readFull(r, head[:], true); err != nil {
		return SocketReplyHead{}, err
	}
	code := CallCode(head[0])
	if err := code.Validate(); err != nil {
		return SocketReplyHead{}, err
	}
	return SocketReplyHead{Code: code, PayloadLen: binary.BigEndian.Uint32(head[1:])}, nil
}
