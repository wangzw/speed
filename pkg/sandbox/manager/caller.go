package manager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
	"github.com/vislake/speed/pkg/tenant"
)

// supervisorMemoryLimit bounds how many sandboxes the caller remembers a
// working architecture for; past it some entries are dropped, which only costs
// extra attempts.
const supervisorMemoryLimit = 4096

const replyRejectedMessage = "sandbox.manager: a supervisor reply was rejected"

var (
	// errSupervisorsAbsent means every architecture's supervisor path was
	// missing. It never leaves this file.
	errSupervisorsAbsent = errors.New("sandbox.manager: no supervisor program in the compute instance")
	// errSupervisorCallTimeout is the cause of the exec-timeout deadline.
	errSupervisorCallTimeout = errors.New("sandbox.manager: supervisor call exceeded exec-timeout")
	// errSupervisorCallEnded closes the request pipe once the call is over.
	errSupervisorCallEnded = errors.New("sandbox.manager: the supervisor call has ended")
)

// supervisorExec implements supervisorCaller over Runtime.Exec.
type supervisorExec struct {
	m *manager

	mu sync.Mutex
	// last holds the digest that last answered for each sandbox.
	last map[sandboxRef]string
}

func newSupervisorCaller(m *manager) supervisorCaller {
	return &supervisorExec{m: m, last: make(map[sandboxRef]string)}
}

func (c *supervisorExec) call(ctx context.Context, sb sandboxRow, sc supervisorCall) error {
	sub := wire.Subcommand(sc.Sub)
	if err := checkSupervisorCall(sub, sc.CommandID); err != nil {
		return err
	}
	var timeout time.Duration
	if !sc.Streaming {
		timeout = c.m.tunables.execTimeout(ctx)
	}
	ref := sandboxRef{TenantID: string(sb.TenantID), ID: sb.ID}
	err := c.tryArchitectures(ctx, ref, sub, sc, timeout)
	if !errors.Is(err, errSupervisorsAbsent) {
		return err
	}
	if err = c.placeSupervisor(ctx, ref); err != nil {
		return err
	}
	err = c.tryArchitectures(ctx, ref, sub, sc, timeout)
	if errors.Is(err, errSupervisorsAbsent) {
		return fmt.Errorf("%w: sandbox %s has no supervisor program after placing it", sandbox.ErrSupervisorUnavailable, ref.ID)
	}
	return err
}

// checkSupervisorCall rejects a call that the argument convention cannot
// express, before anything is executed.
func checkSupervisorCall(sub wire.Subcommand, commandID string) error {
	if sub == wire.SubIdle {
		return fmt.Errorf("sandbox.manager: subcommand %q is not callable", sub)
	}
	gotSub, gotID, err := wire.ParseArgs(wire.Args(sub, commandID))
	if err != nil {
		return fmt.Errorf("sandbox.manager: supervisor call %q with command %q: %w", sub, commandID, err)
	}
	if gotSub != sub || gotID != commandID {
		return fmt.Errorf("sandbox.manager: supervisor call %q does not take command %q", sub, commandID)
	}
	return nil
}

// order lists the digests to try: the one that last answered for the sandbox,
// then the rest by architecture name.
func (c *supervisorExec) order(ref sandboxRef) []string {
	archs := make([]string, 0, len(c.m.cfg.SupervisorDigests))
	for arch := range c.m.cfg.SupervisorDigests {
		archs = append(archs, arch)
	}
	slices.Sort(archs)
	digests := make([]string, 0, len(archs))
	for _, arch := range archs {
		digests = append(digests, c.m.cfg.SupervisorDigests[arch])
	}
	c.mu.Lock()
	remembered, ok := c.last[ref]
	c.mu.Unlock()
	if ok {
		if i := slices.Index(digests, remembered); i > 0 {
			digests = slices.Insert(slices.Delete(digests, i, i+1), 0, remembered)
		}
	}
	return digests
}

func (c *supervisorExec) remember(ref sandboxRef, digest string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.last[ref]; !ok {
		for key := range c.last {
			if len(c.last) < supervisorMemoryLimit {
				break
			}
			delete(c.last, key)
		}
	}
	c.last[ref] = digest
}

func (c *supervisorExec) forget(ref sandboxRef, digest string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last[ref] == digest {
		delete(c.last, ref)
	}
}

// tryArchitectures runs the call against each digest in turn. It answers
// errSupervisorsAbsent when none of them has a supervisor.
func (c *supervisorExec) tryArchitectures(ctx context.Context, ref sandboxRef, sub wire.Subcommand,
	sc supervisorCall, timeout time.Duration,
) error {
	for _, digest := range c.order(ref) {
		voided, err := c.attempt(ctx, ref, sub, sc, digest, timeout)
		if voided {
			c.forget(ref, digest)
			continue
		}
		c.remember(ref, digest)
		return err
	}
	return errSupervisorsAbsent
}

// placeSupervisor takes the lease, places the supervisor programs with
// Runtime.Ensure and writes what Ensure reported back when it hands the lease
// in. An Ensure that succeeds on a row with a pending resume completes it.
func (c *supervisorExec) placeSupervisor(ctx context.Context, ref sandboxRef) error {
	m := c.m
	held, err := m.leases.acquire(ctx, ref, leaseExclusive, "place-supervisor",
		func(_ *gorm.DB, row *sandboxRow) error {
			if row.State != rowStateRunning {
				return fmt.Errorf("%w: sandbox %s is %s, not running", sandbox.ErrStateConflict, ref.ID, row.State)
			}
			return nil
		})
	if err != nil {
		return err
	}
	var ensured sandbox.EnsureResult
	ensureErr := func() error {
		inst, instErr := held.Row().instance(held.Generation(), m.cfg.Supervisors)
		if instErr != nil {
			return instErr
		}
		start := m.clock.Now()
		var runErr error
		ensured, runErr = m.runtime.Ensure(held.Context(), inst)
		m.recordRuntime(held.Context(), "ensure", start, runErr)
		return runtimeErr(held.Context(), runErr)
	}()
	releaseErr := held.Release(ctx, func(tx *gorm.DB, locked *sandboxRow) error {
		if ensureErr != nil {
			return nil
		}
		return m.writeEnsured(tx, locked, ensured)
	})
	if ensureErr != nil {
		return ensureErr
	}
	return releaseErr
}

// supervisorFailure is the failure an attempt settled on first.
type supervisorFailure struct {
	err error
	// cause is the cause attribute of the line to log; empty logs none.
	cause string
	// timedOut marks an exec-timeout, which logs duration_ms instead.
	timedOut bool
	// notRunning logs the cause at Debug instead of Warn: the sandbox was no
	// longer running when the reply ended.
	notRunning bool
}

// supervisorAttempt is the state one Exec attempt shares between its
// goroutines.
type supervisorAttempt struct {
	pw *io.PipeWriter
	// ctx is the attempt's context, the one Send gets.
	ctx  context.Context
	stop context.CancelFunc
	// frameLimit is the largest payload readReply accepts in a frame.
	frameLimit int

	mu         sync.Mutex
	closing    bool
	stopped    bool
	delivered  int
	endSeen    bool
	fail       *supervisorFailure
	writeError error
}

// close ends the request stream: the supervisor reads end of file and a later
// write fails.
func (a *supervisorAttempt) close() {
	a.mu.Lock()
	a.closing = true
	a.mu.Unlock()
	_ = a.pw.Close()
}

// abort ends the call: no more frames are delivered, standard input is closed
// and Exec's context is canceled.
func (a *supervisorAttempt) abort() {
	a.mu.Lock()
	a.stopped = true
	a.mu.Unlock()
	a.close()
	a.stop()
}

// setFailure records f unless an earlier failure stands, and aborts.
func (a *supervisorAttempt) setFailure(f supervisorFailure) {
	a.mu.Lock()
	if a.fail == nil {
		a.fail = &f
	}
	a.mu.Unlock()
	a.abort()
}

// Write is the writer Send gets: it notes the first failure so that a Send
// error can be told from a write the pipe rejected.
func (a *supervisorAttempt) Write(p []byte) (int, error) {
	n, err := a.pw.Write(p)
	if err != nil {
		a.mu.Lock()
		if a.writeError == nil {
			a.writeError = err
		}
		a.mu.Unlock()
	}
	return n, err
}

// sendFailed handles what Send returned. An error that is the pipe's own
// refusal to take a write, or the end of the attempt's context, is not Send's
// failure.
func (a *supervisorAttempt) sendFailed(err error) {
	a.mu.Lock()
	refused := a.writeError != nil && errors.Is(err, a.writeError)
	a.mu.Unlock()
	if ctxErr := a.ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
		refused = true
	}
	if !refused {
		a.setFailure(supervisorFailure{err: err})
	}
}

// readReply reads the reply frames from r and hands them to recv one at a time
// until the end frame, an error or an abort; it then drains r.
func (a *supervisorAttempt) readReply(r io.Reader, recv func(frame) error) {
	defer func() { _, _ = io.Copy(io.Discard, r) }()
	for {
		f, err := wire.ReadFrame(r, a.frameLimit)
		if err == nil && (f.Kind == wire.KindData || f.Kind == wire.KindAck) && len(f.Payload) > wire.MaxDataPayload {
			err = fmt.Errorf("%w: %d bytes in a %q frame", wire.ErrOversize, len(f.Payload), byte(f.Kind))
		}
		if err != nil {
			switch {
			case errors.Is(err, wire.ErrOversize):
				a.readFailed("oversize", err)
			case errors.Is(err, wire.ErrMalformed):
				a.readFailed("malformed", err)
			}
			return
		}
		a.mu.Lock()
		if a.stopped {
			a.mu.Unlock()
			return
		}
		a.delivered++
		a.mu.Unlock()
		if err = recv(frame{Kind: byte(f.Kind), Payload: f.Payload}); err != nil {
			a.setFailure(supervisorFailure{err: err})
			return
		}
		if f.Kind == wire.KindEnd {
			a.mu.Lock()
			a.endSeen = true
			a.mu.Unlock()
			a.close()
			return
		}
	}
}

func (a *supervisorAttempt) readFailed(cause string, err error) {
	a.setFailure(supervisorFailure{
		err:   fmt.Errorf("%w: supervisor reply: %w", sandbox.ErrRuntimeUnavailable, err),
		cause: cause,
	})
}

// attempt makes one Exec against the supervisor of digest. voided is true when
// the path holds no supervisor and the reply, if any, is no answer.
func (c *supervisorExec) attempt(ctx context.Context, ref sandboxRef, sub wire.Subcommand, sc supervisorCall,
	digest string, timeout time.Duration,
) (voided bool, err error) {
	m := c.m
	start := m.clock.Now()
	if sc.Sub != string(wire.SubInput) && sc.Sub != string(wire.SubOutput) && !sc.Serve {
		defer func() { m.recordRuntime(ctx, "exec", start, err) }()
	}

	innerCtx, stop := context.WithCancel(ctx)
	defer stop()
	execCtx := innerCtx
	if timeout > 0 {
		var cancelTimeout context.CancelFunc
		execCtx, cancelTimeout = clock.WithTimeoutCause(innerCtx, m.clock, timeout, errSupervisorCallTimeout)
		defer cancelTimeout()
	}

	pr, pw := io.Pipe()
	or, ow := io.Pipe()
	a := &supervisorAttempt{pw: pw, ctx: innerCtx, stop: stop, frameLimit: wire.MaxHeaderPayload}
	if sc.FrameLimit > 0 {
		a.frameLimit = sc.FrameLimit
	}

	var wg sync.WaitGroup
	wg.Go(func() {
		if sendErr := sc.Send(innerCtx, a); sendErr != nil {
			a.sendFailed(sendErr)
		}
	})
	wg.Go(func() { a.readReply(or, sc.Recv) })
	if timeout > 0 {
		wg.Go(func() {
			<-execCtx.Done()
			if errors.Is(context.Cause(execCtx), errSupervisorCallTimeout) {
				a.mu.Lock()
				seen := a.endSeen
				a.mu.Unlock()
				if !seen {
					a.setFailure(supervisorFailure{
						err:      fmt.Errorf("%w: supervisor %s call exceeded exec-timeout", sandbox.ErrRuntimeUnavailable, sub),
						timedOut: true,
					})
				}
			}
		})
	}

	_, execErr := m.runtime.Exec(execCtx, ref.ID, sandbox.ExecRequest{
		Argv:   append([]string{sandbox.SupervisorPath(digest)}, wire.Args(sub, sc.CommandID)...),
		Stdin:  pr,
		Stdout: ow,
		Stderr: io.Discard,
	})
	_ = pr.CloseWithError(errSupervisorCallEnded)
	_ = ow.Close()
	// Ends Send's context, so a Send waiting on anything but a write returns.
	stop()
	wg.Wait()
	_ = pw.Close()

	a.mu.Lock()
	delivered, endSeen, fail := a.delivered, a.endSeen, a.fail
	a.mu.Unlock()

	switch {
	case execErr != nil && errors.Is(execErr, sandbox.ErrSupervisorUnavailable) && delivered == 0:
		return true, execErr
	case execErr != nil && delivered == 0 && fail != nil && fail.cause != "":
		// The bytes that failed to read are the backend's text about the failed Exec, not a reply.
		return false, runtimeErr(ctx, execErr)
	case fail != nil:
		c.logFailure(ctx, ref.ID, sub, fail, m.clock.Now().Sub(start))
		return false, fail.err
	case endSeen:
		return false, nil
	case ctx.Err() != nil:
		if execErr != nil {
			return false, runtimeErr(ctx, execErr)
		}
		return false, fmt.Errorf("sandbox.manager: supervisor %s call: %w", sub, ctx.Err())
	case execErr != nil:
		return false, runtimeErr(ctx, execErr)
	case sc.Serve:
		return false, nil
	}
	fail = &supervisorFailure{
		err:        fmt.Errorf("%w: supervisor %s reply ended without an end frame", sandbox.ErrRuntimeUnavailable, sub),
		cause:      "truncated",
		notRunning: !c.stillRunning(ctx, ref),
	}
	c.logFailure(ctx, ref.ID, sub, fail, 0)
	return false, fail.err
}

// stillRunning rereads whether the sandbox's row is running; a failed read
// answers true. Suspend and Destroy commit the row before they stop the compute
// instance, so a reply they cut finds the row no longer running.
func (c *supervisorExec) stillRunning(ctx context.Context, ref sandboxRef) bool {
	readCtx, cancel := c.m.cleanupContext(ctx)
	defer cancel()
	var states []string
	err := c.m.db.WithContext(tenant.CrossTenant(readCtx)).Model(&sandboxRow{}).
		Where("tenant_id = ? AND id = ?", ref.TenantID, ref.ID).Pluck("state", &states).Error
	return err != nil || (len(states) > 0 && states[0] == rowStateRunning)
}

// logFailure writes the line for a failure that has one, at Warn unless
// notRunning. It carries identifiers and a cause only, never request or reply
// content.
func (c *supervisorExec) logFailure(ctx context.Context, sandboxID string, sub wire.Subcommand,
	f *supervisorFailure, elapsed time.Duration,
) {
	switch {
	case f.timedOut:
		c.m.logger.WarnContext(ctx, "sandbox supervisor call exceeded exec-timeout",
			"sandbox_id", sandboxID, "subcommand", string(sub), "duration_ms", elapsed.Milliseconds())
	case f.cause != "":
		level := slog.LevelWarn
		if f.notRunning {
			level = slog.LevelDebug
		}
		c.m.logger.Log(ctx, level, replyRejectedMessage,
			"sandbox_id", sandboxID, "subcommand", string(sub), "cause", f.cause)
	}
}
