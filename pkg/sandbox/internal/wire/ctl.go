package wire

import "fmt"

// The ctl socket carries the control messages a command's supervisor process accepts from the
// input, resize, cancel and discard calls. Frames are those of this package. One connection
// carries one request:
//
//   - input: a CtlRequest header frame, data frames each followed by an ack frame (the bytes
//     this connection has written so far, from 0, EncodeAck), then an end frame; the reply is a CtlResponse header
//     frame and an end frame.
//   - close, resize, cancel, discard: a CtlRequest header frame and an end frame; the reply is a
//     CtlResponse header frame and an end frame.
//
// The input call's Close flag does not travel on the input connection: after input answers ok the
// caller opens another connection and sends close.
//
// This protocol belongs to the formats a newer version must keep usable with a supervisor process
// started by an older one. Decoding is strict, so an older process rejects a field or an
// operation it does not know: a new field is tagged omitempty and sent only to a version that
// knows it, none is renamed or removed, and the operation set only grows.

// CtlOp is the operation a CtlRequest asks for. The set is closed.
type CtlOp string

const (
	// CtlInput writes the data frames that follow to the command's standard input.
	CtlInput CtlOp = "input"
	// CtlClose closes the command's standard input.
	CtlClose CtlOp = "close"
	// CtlResize sets the size of the command's terminal.
	CtlResize CtlOp = "resize"
	// CtlCancel cancels the command.
	CtlCancel CtlOp = "cancel"
	// CtlDiscard deletes the command's recorded output.
	CtlDiscard CtlOp = "discard"
)

// Validate rejects a value outside the five operations, the empty one included.
func (o CtlOp) Validate() error {
	switch o {
	case CtlInput, CtlClose, CtlResize, CtlCancel, CtlDiscard:
		return nil
	}
	return fmt.Errorf("wire: unknown ctl operation %q", string(o))
}

// CtlRequest is the header frame of a ctl connection. TTY is set only for resize and must be a
// valid size there; every other operation must leave it zero, so a request that carries a size
// it ignores is rejected rather than silently dropped.
type CtlRequest struct {
	Op  CtlOp   `json:"op"`
	TTY TTYSize `json:"tty"`
}

// Validate implements Message.
func (r CtlRequest) Validate() error {
	if err := r.Op.Validate(); err != nil {
		return err
	}
	if r.Op == CtlResize {
		return r.TTY.Validate()
	}
	if r.TTY != (TTYSize{}) {
		return fmt.Errorf("wire: ctl %s request carries a terminal size", r.Op)
	}
	return nil
}

// CtlResponse is the reply header of a ctl connection. Written is the number of bytes written to
// the command's standard input and is set only by the input operation. Like the ack count, it
// starts at 0 on every ctl connection, that is on every input call, and counts only the bytes
// that connection wrote.
type CtlResponse struct {
	Code    Code  `json:"code"`
	Written int64 `json:"written"`
}

// Validate implements Message. It checks what holds for every operation: Code is in the set and
// Written is not negative. ValidateFor adds the per-operation checks.
func (r CtlResponse) Validate() error {
	if err := r.Code.Validate(); err != nil {
		return err
	}
	return nonNegative("written", r.Written)
}

// ctlCodes lists the codes each operation may answer. A request the supervisor cannot decode or
// accept is answered invalid whatever the operation, which no caller of a well-formed request sees.
var ctlCodes = map[CtlOp][]Code{
	CtlInput:   {CodeOK, CodeNoInput, CodeFinished},
	CtlClose:   {CodeOK, CodeNoInput, CodeInvalid, CodeFinished},
	CtlResize:  {CodeOK, CodeNoTTY, CodeInvalid, CodeFinished},
	CtlCancel:  {CodeOK},
	CtlDiscard: {CodeOK},
}

// ValidateFor checks r as the reply to op: Code must be one of the codes op may answer, and
// Written must be zero unless op is input.
func (r CtlResponse) ValidateFor(op CtlOp) error {
	if err := r.Validate(); err != nil {
		return err
	}
	allowed, ok := ctlCodes[op]
	if !ok {
		return fmt.Errorf("wire: unknown ctl operation %q", string(op))
	}
	found := false
	for _, c := range allowed {
		if c == r.Code {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("wire: ctl %s does not answer %q", op, string(r.Code))
	}
	if op != CtlInput && r.Written != 0 {
		return fmt.Errorf("wire: ctl %s reply carries a written count", op)
	}
	return nil
}

// EncodeCtlResponse validates r as the reply to op and encodes it as a header payload.
func EncodeCtlResponse(op CtlOp, r CtlResponse) ([]byte, error) {
	if err := r.ValidateFor(op); err != nil {
		return nil, err
	}
	return EncodeHeader(r)
}

// DecodeCtlResponse decodes a header payload as the reply to op, rejecting unknown fields,
// trailing content, and what ValidateFor rejects.
func DecodeCtlResponse(p []byte, op CtlOp) (CtlResponse, error) {
	var r CtlResponse
	if err := DecodeHeader(p, &r); err != nil {
		return CtlResponse{}, err
	}
	if err := r.ValidateFor(op); err != nil {
		return CtlResponse{}, err
	}
	return r, nil
}
