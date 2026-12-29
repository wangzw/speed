package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"
)

// Reasons a command ends, as the text status carries them. destroyed is not
// among them: it is recorded only in the database.
const (
	reasonExited    = "exited"
	reasonTimeout   = "timeout"
	reasonCancelled = "cancelled"
	reasonOOM       = "oom"
	reasonLost      = "lost"
)

// maxExitCode is the largest exit code a status carries.
const maxExitCode = 255

// maxMarkerLen bounds a proc marker.
const maxMarkerLen = 256

// Status is the content of a command's status file.
//
// The file's name, its existence meaning "the command has ended and its session
// holds no process", and the content of a status whose Reason is lost are fixed
// across versions. The rest of the format is JSON with the fields reason,
// exit_code, finished_at, stdout_length, stderr_length and oom_killed; a newer
// version must keep reading what the versions still in use write.
//
// ExitCode means something only when Reason is exited. When the supervisor
// declares a command lost it takes StdoutLength and StderrLength from the end
// of the last segment that still exists on each stream, and zero when the
// stream has no segment. The other fields of a lost status are ExitCode 0,
// FinishedAt the moment the status is written (UTC) and OOMKilled false.
//
// A command cancelled before it started has Reason cancelled, ExitCode 0,
// FinishedAt the moment the status is written (UTC), both stream lengths 0 and
// OOMKilled false.
type Status struct {
	// Reason is one of exited, timeout, cancelled, oom and lost. DecodeStatus
	// rejects destroyed.
	Reason       string
	ExitCode     int
	FinishedAt   time.Time
	StdoutLength int64
	StderrLength int64
	OOMKilled    bool
}

type statusWire struct {
	Reason       *string    `json:"reason"`
	ExitCode     *int       `json:"exit_code"`
	FinishedAt   *time.Time `json:"finished_at"`
	StdoutLength *int64     `json:"stdout_length"`
	StderrLength *int64     `json:"stderr_length"`
	OOMKilled    *bool      `json:"oom_killed"`
}

// EncodeStatus returns the status file's content. FinishedAt is written in UTC.
func EncodeStatus(s Status) []byte {
	t := s.FinishedAt.UTC()
	p, err := json.Marshal(statusWire{
		Reason: &s.Reason, ExitCode: &s.ExitCode, FinishedAt: &t,
		StdoutLength: &s.StdoutLength, StderrLength: &s.StderrLength, OOMKilled: &s.OOMKilled,
	})
	if err != nil {
		// Only a time outside the years 0 to 9999 cannot be marshalled; write
		// the zero time, which DecodeStatus rejects.
		z := time.Time{}
		p, _ = json.Marshal(statusWire{
			Reason: &s.Reason, ExitCode: &s.ExitCode, FinishedAt: &z,
			StdoutLength: &s.StdoutLength, StderrLength: &s.StderrLength, OOMKilled: &s.OOMKilled,
		})
	}
	return p
}

// DecodeStatus parses a status file strictly. It is an error when a field is
// missing or unknown, has the wrong type, when content follows the object, when
// Reason is not one of the five, ExitCode is outside 0..255, either length is
// negative, or FinishedAt is the zero time.
func DecodeStatus(p []byte) (Status, error) {
	dec := json.NewDecoder(bytes.NewReader(p))
	dec.DisallowUnknownFields()
	var w statusWire
	if err := dec.Decode(&w); err != nil {
		return Status{}, fmt.Errorf("wire: status: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Status{}, errors.New("wire: status: trailing content")
	}
	if w.Reason == nil || w.ExitCode == nil || w.FinishedAt == nil ||
		w.StdoutLength == nil || w.StderrLength == nil || w.OOMKilled == nil {
		return Status{}, errors.New("wire: status: missing field")
	}
	switch *w.Reason {
	case reasonExited, reasonTimeout, reasonCancelled, reasonOOM, reasonLost:
	default:
		return Status{}, fmt.Errorf("wire: status: reason %q", *w.Reason)
	}
	if *w.ExitCode < 0 || *w.ExitCode > maxExitCode {
		return Status{}, fmt.Errorf("wire: status: exit code %d", *w.ExitCode)
	}
	if *w.StdoutLength < 0 || *w.StderrLength < 0 {
		return Status{}, errors.New("wire: status: negative stream length")
	}
	if w.FinishedAt.IsZero() {
		return Status{}, errors.New("wire: status: zero finish time")
	}
	return Status{
		Reason: *w.Reason, ExitCode: *w.ExitCode, FinishedAt: *w.FinishedAt,
		StdoutLength: *w.StdoutLength, StderrLength: *w.StderrLength, OOMKilled: *w.OOMKilled,
	}, nil
}

// EncodeBoot returns the boot file's content: the generation as decimal text.
// The format is fixed across versions.
func EncodeBoot(generation int64) []byte {
	return strconv.AppendInt(nil, generation, 10)
}

// DecodeBoot reads a boot file. It accepts only one or more decimal digits that
// fit an int64, with no sign, space or newline; anything else yields ok false,
// which the reader treats as a missing boot file.
func DecodeBoot(p []byte) (generation int64, ok bool) {
	if len(p) == 0 {
		return 0, false
	}
	for _, c := range p {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(string(p), 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// Proc is the content of a command's proc file: the session the command runs in
// and the marker its processes carry in their environment.
//
// The format is two lines, "session=<n>\n" and "marker=<text>\n", with n a
// positive decimal and the marker 1 to 256 printable ASCII characters without
// space. A newer version must keep reading what the versions still in use write.
type Proc struct {
	SessionID int
	Marker    string
}

// EncodeProc returns the proc file's content.
func EncodeProc(p Proc) []byte {
	return []byte("session=" + strconv.Itoa(p.SessionID) + "\nmarker=" + p.Marker + "\n")
}

// DecodeProc parses a proc file strictly: exactly the two lines of EncodeProc,
// a positive session number and a valid marker.
func DecodeProc(p []byte) (Proc, error) {
	lines := bytes.Split(p, []byte("\n"))
	if len(lines) != 3 || len(lines[2]) != 0 {
		return Proc{}, errors.New("wire: proc: not two lines")
	}
	sid, ok := bytes.CutPrefix(lines[0], []byte("session="))
	if !ok {
		return Proc{}, errors.New("wire: proc: no session line")
	}
	marker, ok := bytes.CutPrefix(lines[1], []byte("marker="))
	if !ok {
		return Proc{}, errors.New("wire: proc: no marker line")
	}
	n, ok := DecodeBoot(sid)
	if !ok || n <= 0 || n > int64(^uint(0)>>1) || (len(sid) > 1 && sid[0] == '0') {
		return Proc{}, fmt.Errorf("wire: proc: session %q", sid)
	}
	if len(marker) == 0 || len(marker) > maxMarkerLen {
		return Proc{}, errors.New("wire: proc: marker length")
	}
	for _, c := range marker {
		if c <= ' ' || c > '~' {
			return Proc{}, errors.New("wire: proc: marker character")
		}
	}
	return Proc{SessionID: int(n), Marker: string(marker)}, nil
}
