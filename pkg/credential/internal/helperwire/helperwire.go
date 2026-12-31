// Package helperwire defines the messages the credential helper program
// exchanges with its conf file and with the carriers it calls. Decoding
// ignores unknown fields so versions of the program and the platform can be
// upgraded independently.
package helperwire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// ErrMalformed is wrapped by every error that reports a message that cannot
// be decoded, parsed or encoded, including one that exceeds its size limit.
// Errors from the underlying reader or writer do not wrap it.
var ErrMalformed = errors.New("helperwire: malformed message")

// MaxRequest and MaxReply bound the encoded size of a Request and a Reply.
const MaxRequest, MaxReply = 1 << 20, 1 << 20

const maxConf = 64 << 10

const (
	kindCall = "call"
	kindUnix = "unix"
)

// Conf is the content of a helper's conf file. Path, Channel and RetryFor are
// required.
type Conf struct {
	Path     string  `json:"path"`               // Path of the helper item in the plan.
	Channel  Channel `json:"channel"`            // Channel the carrier gave for reaching the platform.
	RetryFor string  `json:"retry_for"`          // time.Duration text; how long to retry an unreachable platform, "0s" for never.
	Socket   string  `json:"socket,omitempty"`   // Path serve listens on, for the ssh-agent convention.
	NoStdin  bool    `json:"no_stdin,omitempty"` // When true the helper does not read standard input and Request.Stdin is empty.
}

// Channel names how the helper reaches the platform. Kind is "call" or
// "unix". Path is required; Service is required for "call".
type Channel struct {
	Kind    string `json:"kind"`              // "call" or "unix".
	Path    string `json:"path"`              // call: the program to run; unix: the socket path.
	Service string `json:"service,omitempty"` // call: the service name.
}

// Request is what the helper sends through a channel. Path is required.
type Request struct {
	Path    string   `json:"path"`
	Args    []string `json:"args"`
	Stdin   []byte   `json:"stdin"`
	HostKey []byte   `json:"host_key,omitempty"` // Server host public key recorded by serve.
}

// Reply is the answer to a Request. ExitCode is required, so an exit code of
// 0 is distinguishable from an absent one.
type Reply struct {
	Stdout   []byte `json:"stdout"`
	ExitCode int    `json:"exit_code"`
	Retry    bool   `json:"retry,omitempty"` // The carrier is stopping; the helper treats the channel as unreachable.
}

// ReadConf reads one Conf object from r and ignores anything after the object.
// It reads up to one byte beyond 64 KiB, which tells an object over the limit
// from one that ends at it. A missing required field, a retry_for that
// time.ParseDuration cannot parse or that is negative, an unknown channel
// kind or an object over the limit gives an error wrapping ErrMalformed.
func ReadConf(r io.Reader) (Conf, error) {
	var c Conf
	if err := decodeObject(r, maxConf, "conf", &c); err != nil {
		return Conf{}, err
	}
	if err := c.validate(); err != nil {
		return Conf{}, err
	}
	return c, nil
}

// WriteConf writes c as one JSON object followed by a newline. It fails with
// an error wrapping ErrMalformed for a Conf that ReadConf would reject.
func WriteConf(w io.Writer, c Conf) error {
	if err := c.validate(); err != nil {
		return err
	}
	b, err := encodeLimited(c, maxConf, "conf")
	if err != nil {
		return err
	}
	return writeAll(w, append(b, '\n'), "conf")
}

// EncodeChannel returns the JSON form of c, which DecodeChannel reads back.
// It fails with an error wrapping ErrMalformed for an invalid Channel.
func EncodeChannel(c Channel) ([]byte, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	return encodeLimited(c, maxConf, "channel")
}

// DecodeChannel decodes one Channel object from b and ignores anything after
// it. A missing required field or an unknown kind gives an error wrapping
// ErrMalformed.
func DecodeChannel(b []byte) (Channel, error) {
	var c Channel
	if err := decodeObject(bytes.NewReader(b), maxConf, "channel", &c); err != nil {
		return Channel{}, err
	}
	if err := c.validate(); err != nil {
		return Channel{}, err
	}
	return c, nil
}

// EncodeRequest writes q as one JSON object of at most MaxRequest bytes.
// Absent Args and Stdin are written as an empty list and an empty string. It
// fails with an error wrapping ErrMalformed for an empty Path or an object
// over the limit, and writes nothing in that case.
func EncodeRequest(w io.Writer, q Request) error {
	if q.Path == "" {
		return missing("request path")
	}
	if q.Args == nil {
		q.Args = []string{}
	}
	if q.Stdin == nil {
		q.Stdin = []byte{}
	}
	b, err := encodeLimited(q, MaxRequest, "request")
	if err != nil {
		return err
	}
	return writeAll(w, b, "request")
}

// DecodeRequest reads one Request object from r and ignores anything after
// the object. It reads up to one byte beyond MaxRequest, which tells an object
// over the limit from one that ends at it. A missing or empty path or an
// object over the limit gives an error wrapping ErrMalformed. Absent or empty
// Args, Stdin and HostKey decode as nil.
func DecodeRequest(r io.Reader) (Request, error) {
	var q Request
	if err := decodeObject(r, MaxRequest, "request", &q); err != nil {
		return Request{}, err
	}
	if q.Path == "" {
		return Request{}, missing("request path")
	}
	if len(q.Args) == 0 {
		q.Args = nil
	}
	if len(q.Stdin) == 0 {
		q.Stdin = nil
	}
	if len(q.HostKey) == 0 {
		q.HostKey = nil
	}
	return q, nil
}

// EncodeReply writes p as one JSON object of at most MaxReply bytes, always
// including exit_code and writing an absent Stdout as an empty string. It
// fails with an error wrapping ErrMalformed for an object over the limit, and
// writes nothing in that case.
func EncodeReply(w io.Writer, p Reply) error {
	if p.Stdout == nil {
		p.Stdout = []byte{}
	}
	b, err := encodeLimited(p, MaxReply, "reply")
	if err != nil {
		return err
	}
	return writeAll(w, b, "reply")
}

// DecodeReply reads one Reply object from r and ignores anything after the
// object. It reads up to one byte beyond MaxReply, which tells an object over
// the limit from one that ends at it. A missing exit_code or an object over
// the limit gives an error wrapping ErrMalformed. An absent or empty Stdout
// decodes as nil.
func DecodeReply(r io.Reader) (Reply, error) {
	var f struct {
		Stdout   []byte `json:"stdout"`
		ExitCode *int   `json:"exit_code"`
		Retry    bool   `json:"retry"`
	}
	if err := decodeObject(r, MaxReply, "reply", &f); err != nil {
		return Reply{}, err
	}
	if f.ExitCode == nil {
		return Reply{}, missing("reply exit_code")
	}
	p := Reply{Stdout: f.Stdout, ExitCode: *f.ExitCode, Retry: f.Retry}
	if len(p.Stdout) == 0 {
		p.Stdout = nil
	}
	return p, nil
}

func (c Conf) validate() error {
	if c.Path == "" {
		return missing("conf path")
	}
	if err := c.Channel.validate(); err != nil {
		return err
	}
	if c.RetryFor == "" {
		return missing("conf retry_for")
	}
	d, err := time.ParseDuration(c.RetryFor)
	if err != nil {
		return fmt.Errorf("%w: conf retry_for: %w", ErrMalformed, err)
	}
	if d < 0 {
		return fmt.Errorf("%w: conf retry_for %q is negative", ErrMalformed, c.RetryFor)
	}
	return nil
}

func (c Channel) validate() error {
	switch c.Kind {
	case "":
		return missing("channel kind")
	case kindCall, kindUnix:
	default:
		return fmt.Errorf("%w: unknown channel kind %q", ErrMalformed, c.Kind)
	}
	if c.Path == "" {
		return missing("channel path")
	}
	if c.Kind == kindCall && c.Service == "" {
		return missing("channel service")
	}
	return nil
}

func missing(what string) error {
	return fmt.Errorf("%w: %s is required", ErrMalformed, what)
}

// decodeObject reads one JSON object into dst, consuming at most limit bytes
// of the object and one byte more to tell an object over the limit from a
// truncated one.
func decodeObject(r io.Reader, limit int, what string, dst any) error {
	cr := &capReader{r: r, left: int64(limit) + 1}
	dec := json.NewDecoder(cr)
	if err := dec.Decode(dst); err != nil {
		switch {
		case cr.err != nil:
			return fmt.Errorf("helperwire: read %s: %w", what, cr.err)
		case cr.read > int64(limit) && errors.Is(err, io.ErrUnexpectedEOF):
			return tooLarge(what, limit)
		default:
			return fmt.Errorf("%w: decode %s: %w", ErrMalformed, what, err)
		}
	}
	if dec.InputOffset() > int64(limit) {
		return tooLarge(what, limit)
	}
	return nil
}

func tooLarge(what string, limit int) error {
	return fmt.Errorf("%w: %s exceeds %d bytes", ErrMalformed, what, limit)
}

func encodeLimited(v any, limit int, what string) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("%w: encode %s: %w", ErrMalformed, what, err)
	}
	if len(b) > limit {
		return nil, tooLarge(what, limit)
	}
	return b, nil
}

func writeAll(w io.Writer, b []byte, what string) error {
	if _, err := w.Write(b); err != nil {
		return fmt.Errorf("helperwire: write %s: %w", what, err)
	}
	return nil
}

// capReader passes through at most left bytes and records how many were read
// and the first error that was not io.EOF.
type capReader struct {
	r    io.Reader
	err  error
	left int64
	read int64
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	c.read += int64(n)
	if err != nil && !errors.Is(err, io.EOF) && c.err == nil {
		c.err = err
	}
	return n, err
}
