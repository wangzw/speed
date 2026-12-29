package manager

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// supervisorSession is what a scripted supervisor sees of one Exec.
type supervisorSession struct {
	Digest    string
	Sub       wire.Subcommand
	CommandID string
	In        io.Reader
	Out       io.Writer
}

// fakeSupervisor stands in for the supervisor program inside a compute
// instance. It hangs on a fakeRuntime's Exec, recognises the digest path and
// the wire arguments, and runs handle for the digests that are present.
type fakeSupervisor struct {
	mu sync.Mutex
	// present says which digests have a program in the instance.
	present map[string]bool
	// garbage is written to Stdout by an absent program, as a backend writes
	// its own error text there.
	garbage string
	// handle answers one call; the default answers ok to a header-only request.
	handle func(ctx context.Context, s *supervisorSession) error

	attempts []string
	argvs    [][]string
	requests [][]wire.Frame
}

func newFakeSupervisor(present ...string) *fakeSupervisor {
	f := &fakeSupervisor{present: map[string]bool{}}
	for _, d := range present {
		f.present[d] = true
	}
	return f
}

func (f *fakeSupervisor) setPresent(digest string, here bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.present[digest] = here
}

// tried lists the digests the calls ran against, in order.
func (f *fakeSupervisor) tried() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.attempts...)
}

func (f *fakeSupervisor) argvOf(i int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.argvs[i]
}

// requestsSeen lists the request frames each answered call read.
func (f *fakeSupervisor) requestsSeen() [][]wire.Frame {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]wire.Frame(nil), f.requests...)
}

// exec is the fakeRuntime's execFn.
func (f *fakeSupervisor) exec(ctx context.Context, _ string, req sandbox.ExecRequest) (int, error) {
	prefix := sandbox.SupervisorDir + "/"
	digest := strings.TrimSuffix(strings.TrimPrefix(req.Argv[0], prefix), "/supervisor")
	sub, id, err := wire.ParseArgs(req.Argv[1:])
	if err != nil {
		return 0, fmt.Errorf("fake supervisor: %w", err)
	}
	f.mu.Lock()
	f.attempts = append(f.attempts, digest)
	f.argvs = append(f.argvs, append([]string(nil), req.Argv...))
	here, handle, garbage := f.present[digest], f.handle, f.garbage
	f.mu.Unlock()
	if !here {
		failure := fmt.Errorf("%w: %s is not in the instance", sandbox.ErrSupervisorUnavailable, req.Argv[0])
		if closer, ok := req.Stdin.(interface{ CloseWithError(error) error }); ok {
			_ = closer.CloseWithError(failure)
		}
		if garbage != "" {
			_, _ = io.WriteString(req.Stdout, garbage)
		}
		return 127, failure
	}
	if handle == nil {
		handle = f.answerOK
	}
	return 0, handle(ctx, &supervisorSession{Digest: digest, Sub: sub, CommandID: id, In: req.Stdin, Out: req.Stdout})
}

// readRequest reads the request frames up to and including the end frame.
func readRequest(s *supervisorSession) ([]wire.Frame, error) {
	var frames []wire.Frame
	for {
		f, err := wire.ReadFrame(s.In, wire.MaxHeaderPayload)
		if err != nil {
			return frames, err
		}
		frames = append(frames, f)
		if f.Kind == wire.KindEnd {
			return frames, nil
		}
	}
}

// writeSimpleReply writes a header frame carrying code and the end frame.
func writeSimpleReply(w io.Writer, code wire.Code) error {
	payload, err := wire.EncodeMessage(wire.SimpleResponse{Code: code})
	if err != nil {
		return err
	}
	if err = wire.WriteFrame(w, wire.Frame{Kind: wire.KindHeader, Payload: payload}); err != nil {
		return err
	}
	return wire.WriteFrame(w, wire.Frame{Kind: wire.KindEnd})
}

// answerOK reads the whole request, records it, answers ok and then waits for
// end of input, as the real supervisor does.
func (f *fakeSupervisor) answerOK(_ context.Context, s *supervisorSession) error {
	frames, err := readRequest(s)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.requests = append(f.requests, frames)
	f.mu.Unlock()
	if err = writeSimpleReply(s.Out, wire.CodeOK); err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, s.In)
	return err
}

// rawFrame is a frame header and payload written byte by byte, so a frame the
// wire package refuses to write can still be sent.
func rawFrame(kind byte, declared uint32, payload []byte) []byte {
	out := make([]byte, 5, 5+len(payload))
	out[0] = kind
	binary.BigEndian.PutUint32(out[1:], declared)
	return append(out, payload...)
}
