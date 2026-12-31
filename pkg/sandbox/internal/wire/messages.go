package wire

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// Message is a request or response header. Every header type of this file implements it, and
// the two functions below are the only way the package encodes and decodes one, so both sides
// check the same fields.
type Message interface {
	// Validate reports the first field that is missing or out of its range.
	Validate() error
}

// EncodeMessage validates m and encodes it as the payload of a header frame.
func EncodeMessage(m Message) ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return EncodeHeader(m)
}

// DecodeMessage decodes a header payload into m, which must be a pointer, and validates it.
// Unknown fields and trailing content are rejected as DecodeHeader does.
func DecodeMessage(p []byte, m Message) error {
	if err := DecodeHeader(p, m); err != nil {
		return err
	}
	return m.Validate()
}

// TTYSize is the size of a pseudo-terminal. Its fields are those of the root package's
// TerminalSize, which this package does not import.
type TTYSize struct {
	Rows uint16 `json:"rows"`
	Cols uint16 `json:"cols"`
}

// Validate rejects a size with zero rows or zero columns.
func (s TTYSize) Validate() error {
	if s.Rows == 0 || s.Cols == 0 {
		return fmt.Errorf("wire: terminal size %dx%d: rows and cols must be at least 1", s.Rows, s.Cols)
	}
	return nil
}

// Code is the result an answering side reports in a response header. The set is closed.
type Code string

const (
	// CodeOK means the call did what it was asked.
	CodeOK Code = "ok"
	// CodeNotFound means the file or command asked for does not exist.
	CodeNotFound Code = "not-found"
	// CodeNotRegular means the path is not a regular file, a symbolic link and a FIFO included.
	CodeNotRegular Code = "not-regular"
	// CodeIsDirectory means the path is a directory.
	CodeIsDirectory Code = "is-directory"
	// CodePermission means the file system refused access.
	CodePermission Code = "permission"
	// CodeTooLarge means the file is larger than the caller's Limit.
	CodeTooLarge Code = "too-large"
	// CodeMountTarget means the path is the Target of a mount.
	CodeMountTarget Code = "mount-target"
	// CodeStaleGeneration means the request's Generation is older than the sandbox's.
	CodeStaleGeneration Code = "stale-generation"
	// CodeNoInput means the command was started without standard input, or it is already closed.
	CodeNoInput Code = "no-input"
	// CodeNoTTY means the command has no terminal to resize.
	CodeNoTTY Code = "no-tty"
	// CodeFinished means the command has already ended.
	CodeFinished Code = "finished"
	// CodeInvalid means the request cannot be decoded or its content is not acceptable.
	CodeInvalid Code = "invalid"
	// CodeNotDirectory means a write-file with Parents found a path element on the way that
	// exists and is not a directory, a symbolic link included.
	CodeNotDirectory Code = "not-directory"
)

// Validate rejects a value outside the thirteen codes, the empty one included.
func (c Code) Validate() error {
	switch c {
	case CodeOK, CodeNotFound, CodeNotRegular, CodeIsDirectory, CodePermission, CodeTooLarge,
		CodeMountTarget, CodeStaleGeneration, CodeNoInput, CodeNoTTY, CodeFinished, CodeInvalid,
		CodeNotDirectory:
		return nil
	}
	return fmt.Errorf("wire: unknown result code %q", string(c))
}

// UnmarshalJSON decodes a code and rejects one outside the set.
func (c *Code) UnmarshalJSON(p []byte) error {
	var s string
	if err := json.Unmarshal(p, &s); err != nil {
		return err
	}
	if err := Code(s).Validate(); err != nil {
		return err
	}
	*c = Code(s)
	return nil
}

// MaxStatusCommands is the most commands one status exchange carries. A StatusRequest holds 1
// to MaxStatusCommands queries, and the StatusResponse holds at most as many commands, in the
// same order as the request. A full request and a full response each encode to no more than
// MaxHeaderPayload.
const MaxStatusCommands = 2048

// validCommandID applies the command ID rule of ParseArgs.
func validCommandID(id string) error {
	if _, _, err := ParseArgs(Args(SubCancel, id)); err != nil {
		return err
	}
	return nil
}

func nonNegative(name string, v int64) error {
	if v < 0 {
		return fmt.Errorf("wire: %s is negative: %d", name, v)
	}
	return nil
}

func positive(name string, v int64) error {
	if v <= 0 {
		return fmt.Errorf("wire: %s is not positive: %d", name, v)
	}
	return nil
}

func validText(name, s string) error {
	if strings.ContainsRune(s, 0) {
		return fmt.Errorf("wire: %s holds a NUL byte", name)
	}
	return nil
}

// RunRequest asks the supervisor to start a command. Argv, Env and Dir travel only in this
// header, over the supervisor's standard input, never in its arguments.
//
// Generation is the sandbox's generation the caller read, at least 0. Argv is non-empty and
// its first element, the program, is not empty. Dir is empty when the mirrored working
// directory is meant. Env keys are non-empty and hold no "=" or NUL. Timeout, CancelGrace and
// RecordLimit are sent already resolved against the manager's settings. Timeout is in
// nanoseconds, as encoding/json writes a time.Duration, and is at least 0, 0 meaning no limit.
// CancelGrace is in nanoseconds and RecordLimit is in bytes; both are required and positive, so a
// header that leaves one out is rejected instead of decoding as 0. TTY is nil when no terminal
// is wanted.
type RunRequest struct {
	Generation  int64             `json:"generation"`
	Argv        []string          `json:"argv"`
	Dir         string            `json:"dir"`
	Env         map[string]string `json:"env"`
	Timeout     time.Duration     `json:"timeout"`
	CancelGrace time.Duration     `json:"cancel_grace"`
	RecordLimit int64             `json:"record_limit"`
	NoOutput    bool              `json:"no_output"`
	Stdin       bool              `json:"stdin"`
	TTY         *TTYSize          `json:"tty"`
}

// Validate implements Message.
func (r RunRequest) Validate() error {
	if err := nonNegative("generation", r.Generation); err != nil {
		return err
	}
	if len(r.Argv) == 0 || r.Argv[0] == "" {
		return errors.New("wire: run: argv needs a program")
	}
	for _, a := range r.Argv {
		if err := validText("argv", a); err != nil {
			return err
		}
	}
	if err := validText("dir", r.Dir); err != nil {
		return err
	}
	for k, v := range r.Env {
		if k == "" || strings.ContainsAny(k, "=\x00") {
			return fmt.Errorf("wire: run: invalid environment name %q", k)
		}
		if err := validText("environment value", v); err != nil {
			return err
		}
	}
	if r.Timeout < 0 {
		return errors.New("wire: run: negative timeout")
	}
	if r.CancelGrace <= 0 {
		return fmt.Errorf("wire: run: cancel grace %d is not positive", r.CancelGrace)
	}
	if r.RecordLimit <= 0 {
		return fmt.Errorf("wire: run: record limit %d is not positive", r.RecordLimit)
	}
	if r.TTY != nil {
		return r.TTY.Validate()
	}
	return nil
}

// RunResponse answers a run: CodeOK, or CodeStaleGeneration when the supervisor refuses to
// start the command.
type RunResponse struct {
	Code Code `json:"code"`
}

// Validate implements Message.
func (r RunResponse) Validate() error { return r.Code.Validate() }

// StatusQuery names one command a status request asks about. PastGrace is true when the
// caller states the command's latest run attempt is older than the start grace, which lets the
// supervisor declare a command that never started lost. ID follows the command ID rule of
// ParseArgs.
type StatusQuery struct {
	ID        string `json:"id"`
	PastGrace bool   `json:"past_grace"`
}

// StatusRequest asks about 1 to MaxStatusCommands commands.
type StatusRequest struct {
	Commands []StatusQuery `json:"commands"`
}

// Validate implements Message.
func (r StatusRequest) Validate() error {
	if len(r.Commands) == 0 || len(r.Commands) > MaxStatusCommands {
		return fmt.Errorf("wire: status: %d commands, want 1 to %d", len(r.Commands), MaxStatusCommands)
	}
	for _, q := range r.Commands {
		if err := validCommandID(q.ID); err != nil {
			return err
		}
	}
	return nil
}

// The causes a status call gives for declaring a command lost.
const (
	// LostCauseNotStarted: the command never started, and the caller said its start grace had
	// passed.
	LostCauseNotStarted = "not-started"
	// LostCauseSupervisorGone: the command's supervisor process is gone without a status.
	LostCauseSupervisorGone = "supervisor-gone"
)

// CommandStatus is the state of one command: Running, or the Status it ended with, exactly one
// of the two. Status travels in the format of the status file.
//
// LostCause is empty unless this very call wrote the lost status, and then it is
// LostCauseNotStarted or LostCauseSupervisorGone. A command that was already lost when the call
// read it has an empty LostCause, because the status file does not record the cause. A non-empty
// LostCause means Running is false and Status.Reason is lost.
type CommandStatus struct {
	ID        string
	Running   bool
	Status    *Status
	LostCause string
}

type commandStatusJSON struct {
	ID        string          `json:"id"`
	Running   bool            `json:"running"`
	Status    json.RawMessage `json:"status,omitempty"`
	LostCause string          `json:"lost_cause,omitempty"`
}

// MarshalJSON writes Status in the format of the status file.
func (c CommandStatus) MarshalJSON() ([]byte, error) {
	w := commandStatusJSON{ID: c.ID, Running: c.Running, LostCause: c.LostCause}
	if c.Status != nil {
		w.Status = EncodeStatus(*c.Status)
	}
	return json.Marshal(w)
}

// UnmarshalJSON rejects unknown fields and decodes Status as DecodeStatus does.
func (c *CommandStatus) UnmarshalJSON(p []byte) error {
	dec := json.NewDecoder(bytes.NewReader(p))
	dec.DisallowUnknownFields()
	var w commandStatusJSON
	if err := dec.Decode(&w); err != nil {
		return err
	}
	out := CommandStatus{ID: w.ID, Running: w.Running, LostCause: w.LostCause}
	if len(w.Status) > 0 && string(w.Status) != "null" {
		st, err := DecodeStatus(w.Status)
		if err != nil {
			return err
		}
		out.Status = &st
	}
	*c = out
	return nil
}

// Validate rejects a bad ID, a command that is both running and ended or neither, a LostCause
// outside the empty string and the two causes, and a LostCause on a command that is not lost.
func (c CommandStatus) Validate() error {
	if err := validCommandID(c.ID); err != nil {
		return err
	}
	if c.Running == (c.Status != nil) {
		return fmt.Errorf("wire: command %q: exactly one of running and status is set", c.ID)
	}
	switch c.LostCause {
	case "":
	case LostCauseNotStarted, LostCauseSupervisorGone:
		if c.Running || c.Status == nil || c.Status.Reason != reasonLost {
			return fmt.Errorf("wire: command %q: lost cause %q on a command that is not lost", c.ID, c.LostCause)
		}
	default:
		return fmt.Errorf("wire: command %q: unknown lost cause %q", c.ID, c.LostCause)
	}
	return nil
}

// StatusResponse holds one CommandStatus per queried command, at most MaxStatusCommands, in the
// order of the request. With the longest legal ID one encodes to under 512 bytes, so a full
// response fits MaxHeaderPayload.
type StatusResponse struct {
	Commands []CommandStatus `json:"commands"`
}

// Validate implements Message.
func (r StatusResponse) Validate() error {
	if len(r.Commands) > MaxStatusCommands {
		return fmt.Errorf("wire: status: %d commands, over %d", len(r.Commands), MaxStatusCommands)
	}
	for _, c := range r.Commands {
		if err := c.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// InputRequest opens an input call. Close asks the supervisor to close the command's standard
// input once the data is written.
type InputRequest struct {
	Close bool `json:"close"`
}

// Validate implements Message.
func (InputRequest) Validate() error { return nil }

// InputResponse closes an input call. Written is the number of bytes this call wrote to the
// command's standard input, at least 0. The count starts at 0 on every ctl connection, that is on
// every input call, and does not include bytes earlier calls wrote.
type InputResponse struct {
	Code    Code  `json:"code"`
	Written int64 `json:"written"`
}

// Validate implements Message.
func (r InputResponse) Validate() error {
	if err := r.Code.Validate(); err != nil {
		return err
	}
	return nonNegative("written", r.Written)
}

// ResizeRequest sets the size of the command's terminal.
type ResizeRequest struct {
	TTY TTYSize `json:"tty"`
}

// Validate implements Message.
func (r ResizeRequest) Validate() error { return r.TTY.Validate() }

// SimpleResponse answers resize, cancel and discard.
type SimpleResponse struct {
	Code Code `json:"code"`
}

// Validate implements Message.
func (r SimpleResponse) Validate() error { return r.Code.Validate() }

// CancelRequest asks the supervisor to cancel the command.
type CancelRequest struct{}

// Validate implements Message.
func (CancelRequest) Validate() error { return nil }

// DiscardRequest asks the supervisor to delete the command's recorded output.
type DiscardRequest struct{}

// Validate implements Message.
func (DiscardRequest) Validate() error { return nil }

// OutputRequest asks for one stream from Offset on. Stream is StdoutDir or StderrDir, Offset is
// at least 0, and Follow keeps the call open for bytes not yet written.
type OutputRequest struct {
	Stream string `json:"stream"`
	Offset int64  `json:"offset"`
	Follow bool   `json:"follow"`
}

// Validate implements Message.
func (r OutputRequest) Validate() error {
	if r.Stream != StdoutDir && r.Stream != StderrDir {
		return fmt.Errorf("wire: output: stream %q is neither %s nor %s", r.Stream, StdoutDir, StderrDir)
	}
	return nonNegative("offset", r.Offset)
}

// ReadFileRequest asks for the file at Path, which is not empty and holds no NUL. Limit is the
// largest size in bytes the caller accepts. It is required and positive, so a header that leaves
// it out is rejected instead of decoding as a limit of 0.
type ReadFileRequest struct {
	Path  string `json:"path"`
	Limit int64  `json:"limit"`
}

// Validate implements Message.
func (r ReadFileRequest) Validate() error {
	if r.Path == "" {
		return errors.New("wire: read-file: path is empty")
	}
	if err := validText("path", r.Path); err != nil {
		return err
	}
	return positive("limit", r.Limit)
}

// ReadFileResponse is the first frame of a read-file answer. Size, at least 0, is the file's
// size when Code is CodeOK; data frames follow only then.
type ReadFileResponse struct {
	Code Code  `json:"code"`
	Size int64 `json:"size"`
}

// Validate implements Message.
func (r ReadFileResponse) Validate() error {
	if err := r.Code.Validate(); err != nil {
		return err
	}
	return nonNegative("size", r.Size)
}

// WriteFileRequest announces a file of Size bytes to write at Path, which is not empty and holds
// no NUL. Size is at least 0. Limit is the largest size in bytes the caller accepts; it is
// required and positive, so a header that leaves it out is rejected.
//
// Mode holds the permission bits of the file, within 0o777; 0 means the default, and a header
// without the key decodes as 0. Parents asks for the missing directories on Path to be created.
type WriteFileRequest struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Limit   int64  `json:"limit"`
	Mode    uint32 `json:"mode"`
	Parents bool   `json:"parents"`
}

// maxFileMode is the permission bits a WriteFileRequest may carry.
const maxFileMode = 0o777

// Validate implements Message.
func (r WriteFileRequest) Validate() error {
	if r.Path == "" {
		return errors.New("wire: write-file: path is empty")
	}
	if err := validText("path", r.Path); err != nil {
		return err
	}
	if err := nonNegative("size", r.Size); err != nil {
		return err
	}
	if r.Mode&^maxFileMode != 0 {
		return fmt.Errorf("wire: write-file: mode %#o has bits beyond the permission bits", r.Mode)
	}
	return positive("limit", r.Limit)
}

// WriteFileResponse answers a write-file once the end frame has arrived.
type WriteFileResponse struct {
	Code Code `json:"code"`
}

// Validate implements Message.
func (r WriteFileResponse) Validate() error { return r.Code.Validate() }

// RemoveFileRequest asks for the file at Path to be removed, without following a symbolic link.
// Path is not empty and holds no NUL.
type RemoveFileRequest struct {
	Path string `json:"path"`
}

// Validate implements Message.
func (r RemoveFileRequest) Validate() error {
	if r.Path == "" {
		return errors.New("wire: remove-file: path is empty")
	}
	return validText("path", r.Path)
}

// RemoveFileResponse answers a remove-file once the end frame has arrived. Code is CodeOK when
// the file was removed or it does not exist, and also when a directory on its path does not
// exist or is not a directory; CodeIsDirectory, CodePermission, CodeMountTarget when the file
// system answers EBUSY, or CodeInvalid for a path the supervisor cannot use.
type RemoveFileResponse struct {
	Code Code `json:"code"`
}

// Validate implements Message.
func (r RemoveFileResponse) Validate() error { return r.Code.Validate() }

// ServeCallsRequest is the first frame serve-calls reads, a header frame. CallLimit is the most
// bytes of a request body or an answer body a call may carry, from 1 to MaxCallLimit; a header
// that leaves it out is rejected instead of decoding as 0.
type ServeCallsRequest struct {
	CallLimit int64 `json:"call_limit"`
}

// Validate implements Message.
func (r ServeCallsRequest) Validate() error {
	if r.CallLimit < 1 || r.CallLimit > MaxCallLimit {
		return fmt.Errorf("wire: serve-calls: call limit %d, want 1 to %d", r.CallLimit, int64(MaxCallLimit))
	}
	return nil
}

const int64Size = 8

// EncodeAck returns the payload of an acknowledgement frame: the number of bytes written so far,
// as 8 bytes big-endian. The count starts at 0 on every ctl connection, that is on every input
// call, and counts only the bytes that call wrote. written must not be negative.
func EncodeAck(written int64) []byte {
	return binary.BigEndian.AppendUint64(make([]byte, 0, int64Size), uint64(written)) //nolint:gosec // G115: a negative count is rejected by DecodeAck
}

// DecodeAck parses an acknowledgement payload. It is an error when the payload is not 8 bytes
// long or the count is negative.
func DecodeAck(p []byte) (written int64, err error) {
	if len(p) != int64Size {
		return 0, fmt.Errorf("wire: ack payload is %d bytes, want %d", len(p), int64Size)
	}
	written = int64(binary.BigEndian.Uint64(p)) //nolint:gosec // G115: a count above the int64 range reads as negative and is rejected below
	if written < 0 {
		return 0, fmt.Errorf("wire: ack count is negative: %d", written)
	}
	return written, nil
}

// EncodeOutputChunk returns the payload of an output data frame: the offset of data in the
// stream as 8 bytes big-endian, then data. offset must not be negative.
func EncodeOutputChunk(offset int64, data []byte) []byte {
	p := make([]byte, 0, int64Size+len(data))
	p = binary.BigEndian.AppendUint64(p, uint64(offset)) //nolint:gosec // G115: a negative offset is rejected by DecodeOutputChunk
	return append(p, data...)
}

// DecodeOutputChunk splits an output data payload. data aliases p. It is an error when p is
// shorter than 8 bytes or the offset is negative.
func DecodeOutputChunk(p []byte) (offset int64, data []byte, err error) {
	if len(p) < int64Size {
		return 0, nil, fmt.Errorf("wire: output payload is %d bytes, under %d: %w", len(p), int64Size, io.ErrUnexpectedEOF)
	}
	offset = int64(binary.BigEndian.Uint64(p)) //nolint:gosec // G115: an offset above the int64 range reads as negative and is rejected below
	if offset < 0 {
		return 0, nil, fmt.Errorf("wire: output offset is negative: %d", offset)
	}
	return offset, p[int64Size:], nil
}
