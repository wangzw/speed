//go:build integration

package e2e

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
)

const (
	// journeyInteractivePrompt is the prompt the interactive shell is given through PS1.
	journeyInteractivePrompt = "journey> "
	journeyInteractivePort   = 8080
	// journeyInteractiveCancelGrace is long enough that a Cancel which waited for the shell to be
	// killed is told apart from one that returned at once.
	journeyInteractiveCancelGrace = 30 * time.Second
	// journeyInteractiveCancelBound is the declared bound on a Cancel that does not wait for the
	// command to end.
	journeyInteractiveCancelBound   = 10 * time.Second
	journeyInteractiveSessionsGrace = 5 * time.Second
	journeyInteractiveWebRoot       = "/tmp/www"
	journeyInteractiveWgetWait      = 5 * time.Second
	journeyInteractiveWgetLimit     = 10 * time.Second
)

// journeyInteractiveTerminal follows the output of a pseudo-terminal command from offset 0 while
// the case writes to it.
type journeyInteractiveTerminal struct {
	ID string

	s      sandbox.Sandboxes
	cancel context.CancelFunc
	done   chan struct{}

	mu  sync.Mutex
	buf bytes.Buffer
	err error
}

// journeyInteractiveShell runs the image's sh in a pseudo-terminal of size and starts following
// its output; the test's end stops the reading and waits for it.
func journeyInteractiveShell(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string, size sandbox.TerminalSize) (*journeyInteractiveTerminal, sandbox.Command) {
	t.Helper()
	runCtx, cancelRun := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
	defer cancelRun()
	c, err := s.Run(runCtx, sandboxID, sandbox.CommandSpec{
		Argv: []string{"sh"},
		Env:  map[string]string{"PS1": journeyInteractivePrompt},
		TTY:  &size,
	})
	if err != nil {
		t.Fatalf("running sh in a %dx%d terminal in the sandbox %s: %v", size.Rows, size.Cols, sandboxID, err)
	}
	readCtx, cancel := context.WithCancel(ctx)
	term := &journeyInteractiveTerminal{ID: c.ID, s: s, cancel: cancel, done: make(chan struct{})}
	go term.follow(readCtx)
	t.Cleanup(func() {
		cancel()
		select {
		case <-term.done:
		case <-time.After(coretest.Scale(time.Minute)):
			t.Errorf("the reading of the terminal command %s did not stop within %s", c.ID, coretest.Scale(time.Minute))
		}
	})
	return term, c
}

func (term *journeyInteractiveTerminal) follow(ctx context.Context) {
	defer close(term.done)
	r, err := term.s.Output(ctx, term.ID, sandbox.OutputQuery{Stream: sandbox.Stdout, Follow: true})
	if err != nil {
		term.finish(err)
		return
	}
	defer func() { _ = r.Close() }()
	chunk := make([]byte, 4096)
	for {
		n, readErr := r.Read(chunk)
		term.mu.Lock()
		term.buf.Write(chunk[:n])
		term.mu.Unlock()
		if readErr != nil {
			term.finish(readErr)
			return
		}
	}
}

func (term *journeyInteractiveTerminal) finish(err error) {
	term.mu.Lock()
	term.err = err
	term.mu.Unlock()
}

func (term *journeyInteractiveTerminal) output() string {
	term.mu.Lock()
	defer term.mu.Unlock()
	return term.buf.String()
}

// waitFor waits until want appears in the output at or after from and returns the offset just past
// it; it fails the test when the reading ends first or want has not appeared within, scaled by
// coretest.Scale.
func (term *journeyInteractiveTerminal) waitFor(t *testing.T, from int, want string, within time.Duration) int {
	t.Helper()
	bound := coretest.Scale(within)
	deadline := time.Now().Add(bound)
	for {
		ended := false
		select {
		case <-term.done:
			ended = true
		default:
		}
		got := term.output()
		if i := strings.Index(got[from:], want); i >= 0 {
			return from + i + len(want)
		}
		if ended {
			term.mu.Lock()
			err := term.err
			term.mu.Unlock()
			t.Fatalf("the reading of the terminal command %s ended (%v) before %q appeared; output %q", term.ID, err, want, got)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%q did not appear in the terminal command %s within %s; output %q", want, term.ID, bound, got)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// send writes text to the terminal.
func (term *journeyInteractiveTerminal) send(t *testing.T, ctx context.Context, text string) {
	t.Helper()
	writeCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
	defer cancel()
	n, err := term.s.WriteInput(writeCtx, term.ID, strings.NewReader(text), false)
	if err != nil {
		t.Fatalf("writing %q to the terminal command %s: %v", text, term.ID, err)
	}
	if n != int64(len(text)) {
		t.Fatalf("writing %q to the terminal command %s wrote %d bytes, want %d", text, term.ID, n, len(text))
	}
}

// ended waits for the reading to end and returns the error it ended with; it fails the test when
// the reading goes on longer than within, scaled by coretest.Scale.
func (term *journeyInteractiveTerminal) ended(t *testing.T, within time.Duration) error {
	t.Helper()
	select {
	case <-term.done:
	case <-time.After(coretest.Scale(within)):
		t.Fatalf("the reading of the terminal command %s did not end within %s; output %q", term.ID, coretest.Scale(within), term.output())
	}
	term.mu.Lock()
	defer term.mu.Unlock()
	return term.err
}

// journeyInteractiveAddress returns the host:port at which the sandbox's TCP port is published,
// failing the test when it is not.
func journeyInteractiveAddress(t *testing.T, sbx sandbox.Sandbox, port uint16) string {
	t.Helper()
	for _, p := range sbx.Published {
		if p.Port == port && (p.Protocol == sandbox.TCP || p.Protocol == "") {
			if p.Host == "" || p.HostPort == 0 {
				t.Fatalf("the sandbox %s publishes the port %d at %q, which is not an address", sbx.ID, port, net.JoinHostPort(p.Host, strconv.Itoa(int(p.HostPort))))
			}
			return net.JoinHostPort(p.Host, strconv.Itoa(int(p.HostPort)))
		}
	}
	t.Fatalf("the sandbox %s publishes no address for the TCP port %d: %+v", sbx.ID, port, sbx.Published)
	return ""
}

// journeyInteractiveFetch sends one HTTP request to addr and returns what came back.
func journeyInteractiveFetch(addr string) (string, error) {
	conn, err := net.DialTimeout("tcp", addr, coretest.Scale(5*time.Second))
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()
	if err = conn.SetDeadline(time.Now().Add(coretest.Scale(10 * time.Second))); err != nil {
		return "", err
	}
	if _, err = io.WriteString(conn, "GET / HTTP/1.0\r\nHost: journey\r\n\r\n"); err != nil {
		return "", err
	}
	body, err := io.ReadAll(conn)
	return string(body), err
}

// journeyInteractiveReachable waits until the service at addr answers with marker; it fails the
// test when it has not within, scaled by coretest.Scale.
func journeyInteractiveReachable(t *testing.T, addr, marker string, within time.Duration) {
	t.Helper()
	bound := coretest.Scale(within)
	deadline := time.Now().Add(bound)
	for {
		body, err := journeyInteractiveFetch(addr)
		if strings.Contains(body, marker) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the service at %s did not answer with %q within %s; last answer %q (%v)", addr, marker, bound, body, err)
		}
		time.Sleep(journeyPollInterval)
	}
}

// journeyInteractiveUnreachable fails the test when the service at addr answers with marker.
func journeyInteractiveUnreachable(t *testing.T, addr, marker string) {
	t.Helper()
	if body, err := journeyInteractiveFetch(addr); strings.Contains(body, marker) {
		t.Errorf("the service at %s still answers with %q (%v)", addr, marker, err)
	}
}

// journeyInteractiveServeLine returns the shell lines that write marker into the web root and
// start a web server on port in the background, prefixed by launcher when it is not empty.
func journeyInteractiveServeLine(marker string, port int, launcher string) string {
	serve := fmt.Sprintf("httpd -f -p %d -h %s", port, journeyInteractiveWebRoot)
	if launcher != "" {
		serve = launcher + " " + serve + " </dev/null >/tmp/httpd.log 2>&1"
	}
	return fmt.Sprintf("mkdir -p %s && echo %s >%s/index.html\n%s &\n",
		journeyInteractiveWebRoot, marker, journeyInteractiveWebRoot, serve)
}

// journeyInteractiveServe runs a command that serves marker on port until it is ended.
func journeyInteractiveServe(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID, marker string, port int) sandbox.Command {
	t.Helper()
	runCtx, cancel := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
	defer cancel()
	script := fmt.Sprintf(`mkdir -p %[1]s && echo "$1" >%[1]s/index.html && exec httpd -f -p %[2]d -h %[1]s`,
		journeyInteractiveWebRoot, port)
	c, err := s.Run(runCtx, sandboxID, sandbox.CommandSpec{Argv: []string{"sh", "-c", script, "sh", marker}})
	if err != nil {
		t.Fatalf("starting the web server in the sandbox %s: %v", sandboxID, err)
	}
	return c
}

// journeyInteractiveWget fetches url from inside the sandbox; wget gives up on the network after
// journeyInteractiveWgetWait and is killed after journeyInteractiveWgetLimit, both scaled by
// coretest.Scale.
func journeyInteractiveWget(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID, url string) journeyResult {
	t.Helper()
	limit, wait := journeyInteractiveSeconds(journeyInteractiveWgetLimit), journeyInteractiveSeconds(journeyInteractiveWgetWait)
	return journeyRun(t, ctx, s, sandboxID, "timeout", limit, "wget", "-q", "-O", "-", "-T", wait, url)
}

// journeyInteractiveSeconds returns d scaled by coretest.Scale in whole seconds, rounded up.
func journeyInteractiveSeconds(d time.Duration) string {
	return strconv.FormatInt(int64((coretest.Scale(d)+time.Second-1)/time.Second), 10)
}

// journeyInteractiveNoServer fails the test when a web server process is left in the sandbox.
func journeyInteractiveNoServer(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string) journeyResult {
	t.Helper()
	got := journeyRun(t, ctx, s, sandboxID, "pidof", "httpd")
	if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode == 0 || strings.TrimSpace(got.Stdout) != "" {
		t.Errorf("pidof httpd in the sandbox %s finished with reason %q, exit code %d and output %q, want no web server process",
			sandboxID, got.Command.Reason, got.Command.ExitCode, got.Stdout)
	}
	return got
}

// journeyInteractiveCancel cancels the command and returns how long the call took.
func journeyInteractiveCancel(t *testing.T, ctx context.Context, s sandbox.Sandboxes, commandID string) time.Duration {
	t.Helper()
	cancelCtx, cancel := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
	defer cancel()
	start := time.Now()
	if err := s.Cancel(cancelCtx, commandID); err != nil {
		t.Fatalf("cancelling the command %s: %v", commandID, err)
	}
	return time.Since(start)
}

// journeyInteractiveDestroy destroys the sandbox.
func journeyInteractiveDestroy(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string) {
	t.Helper()
	destroyCtx, cancel := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
	defer cancel()
	if err := s.Destroy(destroyCtx, sandboxID); err != nil {
		t.Fatalf("destroying the sandbox %s: %v", sandboxID, err)
	}
}

// TestJourneyInteractiveProgram walks the interactive program journey on a real daemon: a shell in
// a pseudo-terminal driven through input, resizing and output, a service reached at its published
// port, a piped command, a timed-out command and a cancelled shell, with the refusals of its
// alternative paths.
func TestJourneyInteractiveProgram(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		bed.Settings["cancel-grace"] = journeyInteractiveCancelGrace
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		s := reg.Sandboxes
		var commandIDs []string

		d := bed.declaration("interactive")
		d.Ports = []sandbox.Port{{Port: journeyInteractivePort}}
		sbx := journeyCreate(t, ctx, s, d)
		marker := "journey-service-" + sbx.ID

		size := sandbox.TerminalSize{Rows: 40, Cols: 120}
		term, shell := journeyInteractiveShell(t, ctx, s, sbx.ID, size)
		commandIDs = append(commandIDs, shell.ID)
		if shell.State != sandbox.CommandRunning {
			t.Errorf("the shell is %s right after Run, want %s", shell.State, sandbox.CommandRunning)
		}
		if shell.TTY == nil || *shell.TTY != size {
			t.Errorf("the shell's terminal is %+v, want %+v", shell.TTY, size)
		}
		at := term.waitFor(t, 0, journeyInteractivePrompt, time.Minute)

		term.send(t, ctx, "stty size\n")
		at = term.waitFor(t, at, "40 120", time.Minute)
		at = term.waitFor(t, at, journeyInteractivePrompt, time.Minute)

		resizeCtx, cancelResize := context.WithTimeout(ctx, coretest.Scale(time.Minute))
		defer cancelResize()
		if err := s.Resize(resizeCtx, shell.ID, sandbox.TerminalSize{Rows: 50, Cols: 100}); err != nil {
			t.Fatalf("resizing the shell's terminal: %v", err)
		}
		term.send(t, ctx, "stty size\n")
		at = term.waitFor(t, at, "50 100", time.Minute)
		at = term.waitFor(t, at, journeyInteractivePrompt, time.Minute)

		term.send(t, ctx, "printf 'journey-%s\\n' stderr >&2\n")
		term.waitFor(t, at, "journey-stderr", time.Minute)

		term.send(t, ctx, journeyInteractiveServeLine(marker, journeyInteractivePort, ""))
		addr := journeyInteractiveAddress(t, journeyGet(t, ctx, s, sbx.ID), journeyInteractivePort)
		journeyInteractiveReachable(t, addr, marker, time.Minute)

		term.send(t, ctx, fmt.Sprintf("httpd -f -p 9090 -h %s &\n", journeyInteractiveWebRoot))
		inside := journeyInteractiveWget(t, ctx, s, sbx.ID, "http://127.0.0.1:9090/")
		commandIDs = append(commandIDs, inside.Command.ID)
		for deadline := time.Now().Add(coretest.Scale(time.Minute)); !strings.Contains(inside.Stdout, marker); {
			if time.Now().After(deadline) {
				t.Fatalf("the service on 9090 did not answer inside the sandbox: %q, %q", inside.Stdout, inside.Stderr)
			}
			time.Sleep(journeyPollInterval)
			inside = journeyInteractiveWget(t, ctx, s, sbx.ID, "http://127.0.0.1:9090/")
			commandIDs = append(commandIDs, inside.Command.ID)
		}
		for _, p := range journeyGet(t, ctx, s, sbx.ID).Published {
			if p.Port != journeyInteractivePort {
				t.Errorf("the sandbox publishes the undeclared port %d at %s:%d", p.Port, p.Host, p.HostPort)
			}
		}

		pipedCtx, cancelPiped := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
		defer cancelPiped()
		piped, err := s.Run(pipedCtx, sbx.ID, sandbox.CommandSpec{Argv: []string{"cat"}, Stdin: true})
		if err != nil {
			t.Fatalf("running cat with standard input: %v", err)
		}
		commandIDs = append(commandIDs, piped.ID)
		const partOne, partTwo = "journey-part-one\n", "journey-part-two\n"
		if _, err = s.WriteInput(pipedCtx, piped.ID, strings.NewReader(partOne), false); err != nil {
			t.Fatalf("writing the first part to cat: %v", err)
		}
		if err = s.Resize(pipedCtx, piped.ID, sandbox.TerminalSize{Rows: 50, Cols: 100}); !errors.Is(err, sandbox.ErrStateConflict) {
			t.Errorf("resizing cat, which has no terminal, answered %v, want %v", err, sandbox.ErrStateConflict)
		}
		if _, err = s.WriteInput(pipedCtx, piped.ID, strings.NewReader(partTwo), true); err != nil {
			t.Fatalf("writing the second part to cat and closing its standard input: %v", err)
		}
		if _, err = s.WriteInput(pipedCtx, piped.ID, strings.NewReader("late\n"), false); !errors.Is(err, sandbox.ErrStateConflict) {
			t.Errorf("writing to cat after its standard input was closed answered %v, want %v", err, sandbox.ErrStateConflict)
		}
		if got := journeyReadOutput(t, ctx, s, piped.ID, sandbox.Stdout, time.Minute); got != partOne+partTwo {
			t.Errorf("cat wrote %q, want %q", got, partOne+partTwo)
		}
		if c := journeyWaitCommand(t, ctx, s, piped.ID, time.Minute); c.Reason != sandbox.ReasonExited || c.ExitCode != 0 {
			t.Errorf("cat finished with reason %q and exit code %d, want %q and 0", c.Reason, c.ExitCode, sandbox.ReasonExited)
		}

		bare := journeyRun(t, ctx, s, sbx.ID, "cat")
		commandIDs = append(commandIDs, bare.Command.ID)
		if bare.Command.Reason != sandbox.ReasonExited || bare.Command.ExitCode != 0 || bare.Stdout != "" {
			t.Errorf("cat without standard input finished with reason %q, exit code %d and output %q, want %q, 0 and none",
				bare.Command.Reason, bare.Command.ExitCode, bare.Stdout, sandbox.ReasonExited)
		}
		lateCtx, cancelLate := context.WithTimeout(ctx, coretest.Scale(time.Minute))
		defer cancelLate()
		if _, err = s.WriteInput(lateCtx, bare.Command.ID, strings.NewReader("late\n"), false); !errors.Is(err, sandbox.ErrStateConflict) {
			t.Errorf("writing to a finished command answered %v, want %v", err, sandbox.ErrStateConflict)
		}

		const timeout = 5 * time.Second
		timedCtx, cancelTimed := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
		defer cancelTimed()
		timed, err := s.Run(timedCtx, sbx.ID, sandbox.CommandSpec{
			Argv:    []string{"sh", "-c", `trap 'echo journey-cleanup; exit 3' TERM; while :; do sleep 1; done`},
			Timeout: coretest.Scale(timeout),
		})
		if err != nil {
			t.Fatalf("running the command with a timeout: %v", err)
		}
		commandIDs = append(commandIDs, timed.ID)
		if _, err = s.WriteInput(timedCtx, timed.ID, strings.NewReader("ignored\n"), false); !errors.Is(err, sandbox.ErrStateConflict) {
			t.Errorf("writing to a command with neither standard input nor a terminal answered %v, want %v", err, sandbox.ErrStateConflict)
		}
		if c := journeyCommand(t, ctx, s, timed.ID); c.State != sandbox.CommandRunning {
			t.Errorf("the command with a timeout is %s (reason %q) after the refused write, want %s", c.State, c.Reason, sandbox.CommandRunning)
		}
		if c := journeyWaitCommand(t, ctx, s, timed.ID, timeout+journeyInteractiveCancelGrace+time.Minute); c.Reason != sandbox.ReasonTimeout {
			t.Errorf("the command with a timeout finished with reason %q, want %q", c.Reason, sandbox.ReasonTimeout)
		}
		if got := journeyReadOutput(t, ctx, s, timed.ID, sandbox.Stdout, time.Minute); !strings.Contains(got, "journey-cleanup") {
			t.Errorf("the command with a timeout wrote %q, want the cleanup it writes on the request to end", got)
		}

		if c := journeyCommand(t, ctx, s, shell.ID); c.State != sandbox.CommandRunning {
			t.Fatalf("the shell is %s before it is cancelled, want %s", c.State, sandbox.CommandRunning)
		}
		took := journeyInteractiveCancel(t, ctx, s, shell.ID)
		if bound := coretest.DeclaredAgainst(t, 0, journeyInteractiveCancelBound, journeyInteractiveCancelGrace); took > bound {
			t.Errorf("Cancel took %s, beyond %s: it waited for the shell to end", took, bound)
		}
		if c := journeyCommand(t, ctx, s, shell.ID); c.State != sandbox.CommandRunning {
			t.Errorf("the interactive shell is %s right after Cancel, want it %s until the grace has passed", c.State, sandbox.CommandRunning)
		}
		if c := journeyWaitCommand(t, ctx, s, shell.ID, journeyInteractiveCancelGrace+time.Minute); c.Reason != sandbox.ReasonCancelled {
			t.Errorf("the cancelled shell finished with reason %q, want %q", c.Reason, sandbox.ReasonCancelled)
		}
		if err = term.ended(t, time.Minute); !errors.Is(err, io.EOF) {
			t.Errorf("the reading of the shell ended with %v, want %v", err, io.EOF)
		}
		if got := journeyReadOutput(t, ctx, s, shell.ID, sandbox.Stderr, time.Minute); got != "" {
			t.Errorf("the terminal command has a separate standard error %q, want none", got)
		}
		commandIDs = append(commandIDs, journeyInteractiveNoServer(t, ctx, s, sbx.ID).Command.ID)

		journeyInteractiveUnreachable(t, addr, marker)

		eofTerm, eofShell := journeyInteractiveShell(t, ctx, s, sbx.ID, size)
		commandIDs = append(commandIDs, eofShell.ID)
		eofTerm.waitFor(t, 0, journeyInteractivePrompt, time.Minute)
		eofCtx, cancelEOF := context.WithTimeout(ctx, coretest.Scale(time.Minute))
		defer cancelEOF()
		if _, err = s.WriteInput(eofCtx, eofShell.ID, nil, true); !errors.Is(err, sandbox.ErrInvalidRequest) {
			t.Errorf("closing the input of a terminal command answered %v, want %v", err, sandbox.ErrInvalidRequest)
		}
		eofTerm.send(t, ctx, "\x04")
		if c := journeyWaitCommand(t, ctx, s, eofShell.ID, time.Minute); c.Reason != sandbox.ReasonExited || c.ExitCode != 0 {
			t.Errorf("the shell given the end-of-file character finished with reason %q and exit code %d, want %q and 0",
				c.Reason, c.ExitCode, sandbox.ReasonExited)
		}
		if err = eofTerm.ended(t, time.Minute); !errors.Is(err, io.EOF) {
			t.Errorf("the reading of the shell given the end-of-file character ended with %v, want %v", err, io.EOF)
		}

		journeyInteractiveDestroy(t, ctx, s, sbx.ID)
		goneCtx, cancelGone := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
		defer cancelGone()
		if _, err = s.Get(goneCtx, sbx.ID); !errors.Is(err, sandbox.ErrSandboxNotFound) {
			t.Errorf("querying the destroyed sandbox answered %v, want %v", err, sandbox.ErrSandboxNotFound)
		}
		for _, id := range commandIDs {
			if _, err = s.Command(goneCtx, id); !errors.Is(err, sandbox.ErrCommandNotFound) {
				t.Errorf("querying the command %s of the destroyed sandbox answered %v, want %v", id, err, sandbox.ErrCommandNotFound)
			}
		}
	})
}

// TestJourneyInteractiveProgramSessions checks that a service started in a session of its own
// outlives the cancelled shell until the sandbox is destroyed, and that a forced suspension ends
// the shell and its service while the resumed sandbox serves a restarted one at its new address.
func TestJourneyInteractiveProgramSessions(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		bed.Settings["cancel-grace"] = journeyInteractiveSessionsGrace
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		s := reg.Sandboxes
		size := sandbox.TerminalSize{Rows: 40, Cols: 120}

		d := bed.declaration("sessions-setsid")
		d.Ports = []sandbox.Port{{Port: journeyInteractivePort}}
		detached := journeyCreate(t, ctx, s, d)
		detachedMarker := "journey-detached-" + detached.ID
		term, shell := journeyInteractiveShell(t, ctx, s, detached.ID, size)
		term.waitFor(t, 0, journeyInteractivePrompt, time.Minute)
		term.send(t, ctx, journeyInteractiveServeLine(detachedMarker, journeyInteractivePort, "setsid"))
		addr := journeyInteractiveAddress(t, journeyGet(t, ctx, s, detached.ID), journeyInteractivePort)
		journeyInteractiveReachable(t, addr, detachedMarker, time.Minute)
		journeyInteractiveCancel(t, ctx, s, shell.ID)
		if c := journeyWaitCommand(t, ctx, s, shell.ID, journeyInteractiveSessionsGrace+time.Minute); c.Reason != sandbox.ReasonCancelled {
			t.Errorf("the cancelled shell finished with reason %q, want %q", c.Reason, sandbox.ReasonCancelled)
		}
		journeyInteractiveReachable(t, addr, detachedMarker, time.Minute)
		url := fmt.Sprintf("http://127.0.0.1:%d/", journeyInteractivePort)
		if got := journeyInteractiveWget(t, ctx, s, detached.ID, url); !strings.Contains(got.Stdout, detachedMarker) {
			t.Errorf("a later command reached %q at the detached service, want %q (%q)", got.Stdout, detachedMarker, got.Stderr)
		}
		journeyInteractiveDestroy(t, ctx, s, detached.ID)
		journeyInteractiveUnreachable(t, addr, detachedMarker)

		d = bed.declaration("sessions-forced")
		d.Ports = []sandbox.Port{{Port: journeyInteractivePort}}
		d.Env = map[string]string{"JOURNEY_SETTING": "kept"}
		d.Labels = map[string]string{"journey": "interactive"}
		forced := journeyCreate(t, ctx, s, d)
		forcedMarker := "journey-forced-" + forced.ID
		term, shell = journeyInteractiveShell(t, ctx, s, forced.ID, size)
		// The forced suspension judges the running shell lost, a Warn in the log table of
		// docs/design/modules/design-sandbox.md.
		bed.ExpectedLogs = []journeyLogExpect{{
			Message: "sandbox.manager: a command was judged lost",
			Fields:  map[string]any{"sandbox_id": forced.ID, "command_id": shell.ID, "cause": "forced-suspend"},
		}}
		term.waitFor(t, 0, journeyInteractivePrompt, time.Minute)
		term.send(t, ctx, journeyInteractiveServeLine(forcedMarker, journeyInteractivePort, ""))
		before := journeyGet(t, ctx, s, forced.ID)
		journeyInteractiveReachable(t, journeyInteractiveAddress(t, before, journeyInteractivePort), forcedMarker, time.Minute)

		suspendCtx, cancelSuspend := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
		defer cancelSuspend()
		if err := s.Suspend(suspendCtx, forced.ID, sandbox.SuspendOptions{Force: true}); err != nil {
			t.Fatalf("suspending the sandbox with force: %v", err)
		}
		if got := journeyGet(t, ctx, s, forced.ID); got.State != sandbox.StateSuspended ||
			got.SuspendReason != sandbox.SuspendForced || len(got.Published) != 0 {
			t.Errorf("the force-suspended sandbox is %s for %q with addresses %+v, want %s for %q with none",
				got.State, got.SuspendReason, got.Published, sandbox.StateSuspended, sandbox.SuspendForced)
		}
		if c := journeyWaitCommand(t, ctx, s, shell.ID, time.Minute); c.Reason != sandbox.ReasonLost {
			t.Errorf("the shell of the force-suspended sandbox finished with reason %q, want %q", c.Reason, sandbox.ReasonLost)
		}

		resumeCtx, cancelResume := context.WithTimeout(ctx, coretest.Scale(5*time.Minute))
		defer cancelResume()
		if err := s.Resume(resumeCtx, forced.ID); err != nil {
			t.Fatalf("resuming the sandbox: %v", err)
		}
		after := journeyGet(t, ctx, s, forced.ID)
		if after.State != sandbox.StateRunning {
			t.Fatalf("the resumed sandbox is %s, want %s", after.State, sandbox.StateRunning)
		}
		if after.Image != before.Image || after.User != before.User || after.Limits != before.Limits ||
			after.Isolated != before.Isolated || !slices.Equal(after.Mounts, before.Mounts) ||
			!slices.Equal(after.Ports, before.Ports) || !maps.Equal(after.Labels, before.Labels) {
			t.Errorf("the resumed sandbox declares %+v, want what it declared before %+v", after, before)
		}
		if got := journeyRun(t, ctx, s, forced.ID, "sh", "-c", `echo "$JOURNEY_SETTING"`); strings.TrimSpace(got.Stdout) != "kept" {
			t.Errorf("a command in the resumed sandbox reads JOURNEY_SETTING as %q, want %q", got.Stdout, "kept")
		}
		journeyInteractiveNoServer(t, ctx, s, forced.ID)
		resumedAddr := journeyInteractiveAddress(t, after, journeyInteractivePort)
		journeyInteractiveUnreachable(t, resumedAddr, forcedMarker)
		restartedMarker := "journey-restarted-" + forced.ID
		journeyInteractiveServe(t, ctx, s, forced.ID, restartedMarker, journeyInteractivePort)
		journeyInteractiveReachable(t, resumedAddr, restartedMarker, time.Minute)
		journeyInteractiveDestroy(t, ctx, s, forced.ID)
	})
}

// TestJourneyInteractiveProgramIsolation checks that isolated sandboxes cannot reach each other or a
// sandbox that is not isolated while their published ports stay reachable from outside, and that
// sandboxes that are not isolated reach each other.
func TestJourneyInteractiveProgramIsolation(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		s := reg.Sandboxes

		type peer struct {
			sbx    sandbox.Sandbox
			marker string
			ip     string
		}
		start := func(key string, isolated bool) *peer {
			d := bed.declaration(key)
			d.Ports = []sandbox.Port{{Port: journeyInteractivePort}}
			d.Isolated = isolated
			sbx := journeyCreate(t, ctx, s, d)
			if sbx.Isolated != isolated {
				t.Fatalf("the sandbox %q reports isolated %t, want %t", key, sbx.Isolated, isolated)
			}
			p := &peer{sbx: sbx, marker: "journey-" + key + "-" + sbx.ID}
			journeyInteractiveServe(t, ctx, s, sbx.ID, p.marker, journeyInteractivePort)
			journeyInteractiveReachable(t, journeyInteractiveAddress(t, sbx, journeyInteractivePort), p.marker, time.Minute)
			got := journeyRun(t, ctx, s, sbx.ID, "hostname", "-i")
			fields := strings.Fields(got.Stdout)
			if got.Command.ExitCode != 0 || len(fields) == 0 || net.ParseIP(fields[0]) == nil || net.ParseIP(fields[0]).IsLoopback() {
				t.Fatalf("hostname -i in the sandbox %q gave %q (exit code %d, %q), want its address that is not a loopback one",
					key, got.Stdout, got.Command.ExitCode, got.Stderr)
			}
			p.ip = fields[0]
			return p
		}
		isolatedA, isolatedB := start("isolated-a", true), start("isolated-b", true)
		openC, openD := start("open-c", false), start("open-d", false)

		reach := func(from, to *peer) bool {
			url := "http://" + net.JoinHostPort(to.ip, strconv.Itoa(journeyInteractivePort)) + "/"
			return strings.Contains(journeyInteractiveWget(t, ctx, s, from.sbx.ID, url).Stdout, to.marker)
		}
		for _, pair := range []struct {
			name     string
			from, to *peer
			want     bool
		}{
			{"open-c to open-d", openC, openD, true},
			{"open-d to open-c", openD, openC, true},
			{"isolated-a to isolated-b", isolatedA, isolatedB, false},
			{"isolated-b to isolated-a", isolatedB, isolatedA, false},
			{"isolated-a to open-c", isolatedA, openC, false},
			{"open-c to isolated-a", openC, isolatedA, false},
		} {
			if got := reach(pair.from, pair.to); got != pair.want {
				t.Errorf("%s at its container address: reached %t, want %t", pair.name, got, pair.want)
			}
		}
		for _, p := range []*peer{isolatedA, isolatedB, openC, openD} {
			journeyInteractiveDestroy(t, ctx, s, p.sbx.ID)
		}
	})
}
