package wire

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
)

// Kind is the first byte of a frame.
type Kind byte

// The frame kinds.
const (
	// KindHeader carries a request or response header: a strictly decoded JSON object.
	KindHeader Kind = 'H'
	// KindData carries bytes: input, file content, or output. An output payload starts with
	// the 8-byte big-endian offset of its first byte. It may carry no bytes; the offset is then
	// the reader's next position.
	KindData Kind = 'D'
	// KindAck confirms an input frame. The payload is the number of bytes written so far,
	// a non-negative int64 as 8 bytes big-endian. The count starts at 0 on every ctl
	// connection, that is on every input call, and counts only the bytes written by that call.
	KindAck Kind = 'A'
	// KindEnd ends a request or a response. Its payload is empty.
	KindEnd Kind = 'E'
	// KindCall carries a request that serve-calls writes to its standard output; see
	// CallRequest.
	KindCall Kind = 'C'
	// KindReply carries the answer to a KindCall frame, written to serve-calls's standard
	// input; see CallReply.
	KindReply Kind = 'R'
	// KindKeepalive keeps an idle serve-calls connection open. Its payload is empty.
	KindKeepalive Kind = 'K'
)

// Frame is one unit on the wire: 1 byte of kind, 4 bytes of big-endian payload length, the payload.
type Frame struct {
	Kind    Kind
	Payload []byte
}

var (
	// ErrOversize is returned when a frame's payload exceeds the limit.
	ErrOversize = errors.New("wire: frame payload exceeds the limit")
	// ErrMalformed is returned for an unknown frame kind, or a non-empty end or keepalive frame.
	ErrMalformed = errors.New("wire: malformed frame")
)

const frameHeaderSize = 5

func validKind(k Kind) bool {
	switch k {
	case KindHeader, KindData, KindAck, KindEnd, KindCall, KindReply, KindKeepalive:
		return true
	default:
		return false
	}
}

// mustBeEmpty reports whether frames of kind k carry no payload.
func mustBeEmpty(k Kind) bool { return k == KindEnd || k == KindKeepalive }

// WriteFrame writes f in one Write call. It rejects an unknown kind or a non-empty end or
// keepalive frame with ErrMalformed and a payload longer than the length field holds with
// ErrOversize. Staying within MaxHeaderPayload or MaxDataPayload is the caller's duty.
func WriteFrame(w io.Writer, f Frame) error {
	if !validKind(f.Kind) || (mustBeEmpty(f.Kind) && len(f.Payload) != 0) {
		return fmt.Errorf("%w: kind %q with %d payload bytes", ErrMalformed, byte(f.Kind), len(f.Payload))
	}
	if uint64(len(f.Payload)) > math.MaxUint32 {
		return ErrOversize
	}
	buf := make([]byte, frameHeaderSize+len(f.Payload))
	buf[0] = byte(f.Kind)
	binary.BigEndian.PutUint32(buf[1:frameHeaderSize], uint32(len(f.Payload))) //nolint:gosec // G115: bounded by the check above.
	copy(buf[frameHeaderSize:], f.Payload)
	_, err := w.Write(buf)
	return err
}

// ReadFrame reads one frame whose payload is at most limit bytes. The length comes from the
// other side, so a longer one is answered with ErrOversize before the payload is read or
// allocated. An unknown kind or a non-empty end or keepalive frame is ErrMalformed. End of input
// at a frame boundary is io.EOF; end of input inside a frame is io.ErrUnexpectedEOF.
func ReadFrame(r io.Reader, limit int) (Frame, error) {
	var head [frameHeaderSize]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return Frame{}, err
	}
	kind := Kind(head[0])
	if !validKind(kind) {
		return Frame{}, fmt.Errorf("%w: unknown kind %q", ErrMalformed, head[0])
	}
	n := binary.BigEndian.Uint32(head[1:])
	if int64(n) > int64(limit) {
		return Frame{}, fmt.Errorf("%w: %d bytes, limit %d", ErrOversize, n, limit)
	}
	if mustBeEmpty(kind) && n != 0 {
		return Frame{}, fmt.Errorf("%w: %q frame with %d payload bytes", ErrMalformed, head[0], n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return Frame{}, err
	}
	return Frame{Kind: kind, Payload: payload}, nil
}

// EncodeHeader encodes v as the payload of a header frame. The encoding is that of
// encoding/json.
func EncodeHeader(v any) ([]byte, error) {
	return json.Marshal(v)
}

// DecodeHeader decodes a header payload into v, rejecting unknown fields and anything after the
// first JSON value. Otherwise it decodes as encoding/json.Unmarshal does.
func DecodeHeader(p []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(p))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("%w: trailing content after the header", ErrMalformed)
	}
	return nil
}
