package helperwire

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

// SSH agent message types used by the signing entry.
const (
	AgentFailure           = 5
	AgentSuccess           = 6
	AgentRequestIdentities = 11
	AgentIdentitiesAnswer  = 12
	AgentSignRequest       = 13
	AgentSignResponse      = 14
	AgentExtension         = 27
)

// MaxAgentMessage is OpenSSH's limit on an agent message, to be passed as the
// limit wherever an agent message is read.
const MaxAgentMessage = 256 << 10

const sessionBindExtension = "session-bind@openssh.com"

// AgentSignReq is a parsed SSH_AGENT_SIGN_REQUEST.
type AgentSignReq struct {
	Key   []byte // Public key blob.
	Data  []byte
	Flags uint32
}

// AgentIdentity is one key of an SSH_AGENT_IDENTITIES_ANSWER.
type AgentIdentity struct {
	Blob    []byte // Public key blob.
	Comment string
}

// ReadAgentMessage reads one message framed with a four-byte big-endian
// length and returns its content without the prefix. A length of zero or over
// limit gives an error wrapping ErrMalformed, and the body is not read. It
// returns io.EOF when r ends at a frame boundary and io.ErrUnexpectedEOF when
// it ends inside a frame.
func ReadAgentMessage(r io.Reader, limit int) ([]byte, error) {
	var prefix [4]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(prefix[:])
	if n == 0 || limit < 0 || uint64(n) > uint64(limit) {
		return nil, fmt.Errorf("%w: agent message length %d is outside 1 to %d", ErrMalformed, n, limit)
	}
	msg := make([]byte, int(n))
	if _, err := io.ReadFull(r, msg); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return msg, nil
}

// WriteAgentMessage writes msg with its four-byte big-endian length prefix in
// a single Write call. An empty msg gives an error wrapping ErrMalformed and
// writes nothing.
func WriteAgentMessage(w io.Writer, msg []byte) error {
	if len(msg) == 0 {
		return fmt.Errorf("%w: empty agent message", ErrMalformed)
	}
	if uint64(len(msg)) > math.MaxUint32 {
		return fmt.Errorf("%w: agent message of %d bytes is too long", ErrMalformed, len(msg))
	}
	frame := appendAgentString(make([]byte, 0, 4+len(msg)), msg)
	if _, err := w.Write(frame); err != nil {
		return fmt.Errorf("helperwire: write agent message: %w", err)
	}
	return nil
}

// ParseSessionBind reports whether msg is a complete session-bind@openssh.com
// extension and returns its host public key, a copy that does not alias msg.
// It does not verify the signature.
func ParseSessionBind(msg []byte) (hostKey []byte, ok bool) {
	c := agentCursor{b: msg}
	if c.u8() != AgentExtension || string(c.str()) != sessionBindExtension {
		return nil, false
	}
	hostKey = c.str()
	c.str() // session identifier
	c.str() // signature
	c.u8()  // is_forwarding
	if !c.done() {
		return nil, false
	}
	return bytes.Clone(hostKey), true
}

// ParseSignRequest parses an SSH_AGENT_SIGN_REQUEST. The result does not
// alias msg. Any other message type, a truncated message and extra bytes
// after the flags give an error wrapping ErrMalformed.
func ParseSignRequest(msg []byte) (AgentSignReq, error) {
	c := agentCursor{b: msg}
	if t := c.u8(); c.bad || t != AgentSignRequest {
		return AgentSignReq{}, fmt.Errorf("%w: not an agent sign request", ErrMalformed)
	}
	req := AgentSignReq{Key: c.str(), Data: c.str(), Flags: c.u32()}
	if !c.done() {
		return AgentSignReq{}, fmt.Errorf("%w: agent sign request is truncated or has extra bytes", ErrMalformed)
	}
	req.Key, req.Data = bytes.Clone(req.Key), bytes.Clone(req.Data)
	return req, nil
}

// IdentitiesAnswer returns an SSH_AGENT_IDENTITIES_ANSWER message without a
// length prefix.
func IdentitiesAnswer(keys []AgentIdentity) []byte {
	msg := []byte{AgentIdentitiesAnswer}
	msg = binary.BigEndian.AppendUint32(msg, uint32(len(keys))) //nolint:gosec // G115: a key count over MaxUint32 cannot be an agent message.
	for _, k := range keys {
		msg = appendAgentString(msg, k.Blob)
		msg = appendAgentString(msg, []byte(k.Comment))
	}
	return msg
}

// SignResponse returns an SSH_AGENT_SIGN_RESPONSE message without a length
// prefix. sig is the encoded SSH signature: its format name and blob, each
// as a string.
func SignResponse(sig []byte) []byte {
	return appendAgentString([]byte{AgentSignResponse}, sig)
}

// Failure returns an SSH_AGENT_FAILURE message without a length prefix.
func Failure() []byte { return []byte{AgentFailure} }

// Success returns an SSH_AGENT_SUCCESS message without a length prefix.
func Success() []byte { return []byte{AgentSuccess} }

func appendAgentString(dst, s []byte) []byte {
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(s))) //nolint:gosec // G115: WriteAgentMessage rejects frames over MaxUint32 bytes.
	return append(dst, s...)
}

// agentCursor reads the fields of an agent message and remembers whether any
// read ran past the end.
type agentCursor struct {
	b   []byte
	bad bool
}

func (c *agentCursor) take(n uint64) []byte {
	if c.bad || uint64(len(c.b)) < n {
		c.bad = true
		return nil
	}
	out := c.b[:n]
	c.b = c.b[n:]
	return out
}

func (c *agentCursor) u8() byte {
	if b := c.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (c *agentCursor) u32() uint32 {
	if b := c.take(4); b != nil {
		return binary.BigEndian.Uint32(b)
	}
	return 0
}

func (c *agentCursor) str() []byte {
	n := c.u32()
	if c.bad {
		return nil
	}
	return c.take(uint64(n))
}

func (c *agentCursor) done() bool { return !c.bad && len(c.b) == 0 }
