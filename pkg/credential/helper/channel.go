package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"time"

	"github.com/vislake/speed/pkg/credential/internal/helperwire"
)

const (
	channelCall = "call"
	channelUnix = "unix"
)

const (
	// exitCallUnreachable is the exit code a call program uses to say it could not reach the
	// platform.
	exitCallUnreachable = 69
	// defaultRetryPause is how long the modes wait between two attempts to reach the platform.
	defaultRetryPause = time.Second
	// callWaitDelay bounds how long a call program's pipes are drained after it exits or its
	// context ends.
	callWaitDelay = 5 * time.Second
)

// errUnreachable is wrapped by every failure the helper treats as the channel being down.
var errUnreachable = errors.New("the channel to the platform is unreachable")

// exchange sends q through ch and reads the reply back. A call program that exits 69, a call
// program that cannot be started, a unix socket that cannot be connected and a reply with Retry
// set give an error wrapping errUnreachable. Every other failure gives an error that does not,
// and an ended ctx gives an error wrapping ctx.Err().
func exchange(ctx context.Context, ch helperwire.Channel, q helperwire.Request) (helperwire.Reply, error) {
	if err := ctx.Err(); err != nil {
		return helperwire.Reply{}, err
	}
	var (
		p   helperwire.Reply
		err error
	)
	switch ch.Kind {
	case channelCall:
		p, err = exchangeCall(ctx, ch, q)
	case channelUnix:
		p, err = exchangeUnix(ctx, ch, q)
	default:
		return helperwire.Reply{}, fmt.Errorf("unsupported channel kind %q", ch.Kind)
	}
	if err != nil {
		return helperwire.Reply{}, err
	}
	if p.Retry {
		return helperwire.Reply{}, fmt.Errorf("%w: the carrier is stopping", errUnreachable)
	}
	return p, nil
}

// exchangeCall runs the call program with q on its standard input and decodes its standard
// output as the reply.
func exchangeCall(ctx context.Context, ch helperwire.Channel, q helperwire.Request) (helperwire.Reply, error) {
	var in bytes.Buffer
	if err := helperwire.EncodeRequest(&in, q); err != nil {
		return helperwire.Reply{}, fmt.Errorf("encode request: %w", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := &cappedBuffer{limit: helperwire.MaxReply, overflow: cancel}
	cmd := exec.CommandContext(runCtx, ch.Path, ch.Service) //nolint:gosec // G204: the program is the one the conf file names.
	cmd.Stdin = &in
	cmd.Stdout = out
	cmd.WaitDelay = callWaitDelay

	if err := cmd.Start(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return helperwire.Reply{}, ctxErr
		}
		return helperwire.Reply{}, fmt.Errorf("%w: start %s: %w", errUnreachable, ch.Path, err)
	}
	err := cmd.Wait()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return helperwire.Reply{}, ctxErr
	}
	if out.exceeded {
		return helperwire.Reply{}, fmt.Errorf("call %s: %w: reply exceeds %d bytes", ch.Path, helperwire.ErrMalformed, helperwire.MaxReply)
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == exitCallUnreachable {
			return helperwire.Reply{}, fmt.Errorf("%w: call %s: %w", errUnreachable, ch.Path, err)
		}
		return helperwire.Reply{}, fmt.Errorf("call %s: %w", ch.Path, err)
	}
	p, err := helperwire.DecodeReply(bytes.NewReader(out.Bytes()))
	if err != nil {
		return helperwire.Reply{}, fmt.Errorf("call %s: decode reply: %w", ch.Path, err)
	}
	return p, nil
}

// exchangeUnix connects to the socket, writes q and decodes what the peer writes back as the
// reply.
func exchangeUnix(ctx context.Context, ch helperwire.Channel, q helperwire.Request) (helperwire.Reply, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", ch.Path)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return helperwire.Reply{}, ctxErr
		}
		return helperwire.Reply{}, fmt.Errorf("%w: %w", errUnreachable, err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	p, err := roundTrip(conn, q)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return helperwire.Reply{}, ctxErr
		}
		return helperwire.Reply{}, fmt.Errorf("socket %s: %w", ch.Path, err)
	}
	return p, nil
}

// roundTrip writes q to conn and reads one reply from it.
func roundTrip(conn net.Conn, q helperwire.Request) (helperwire.Reply, error) {
	if err := helperwire.EncodeRequest(conn, q); err != nil {
		return helperwire.Reply{}, err
	}
	return helperwire.DecodeReply(conn)
}

// retryUnreachable calls attempt until the error it returns does not wrap errUnreachable, or
// until limit has passed since the first call, waiting pause between two calls. A limit of 0
// calls attempt once. When the limit passes it returns the last attempt's error. When ctx ends
// first it stops and returns an error wrapping only ctx.Err(): the last attempt's error appears in
// the text but is not wrapped, so the result does not wrap errUnreachable.
func retryUnreachable(ctx context.Context, limit, pause time.Duration, attempt func(context.Context) (helperwire.Reply, error)) (helperwire.Reply, error) {
	start := time.Now()
	for {
		p, err := attempt(ctx)
		if err == nil || !errors.Is(err, errUnreachable) {
			return p, err
		}
		left := limit - time.Since(start)
		if left <= 0 {
			return helperwire.Reply{}, err
		}
		timer := time.NewTimer(min(pause, left))
		select {
		case <-ctx.Done():
			timer.Stop()
			return helperwire.Reply{}, fmt.Errorf("retry stopped: %w: last attempt: %s", ctx.Err(), err.Error())
		case <-timer.C:
		}
	}
}

// cappedBuffer collects at most limit bytes. The first write past the limit sets exceeded, calls
// overflow and drops the excess.
type cappedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
	overflow func()
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := c.limit - c.buf.Len(); len(p) > room {
		if !c.exceeded {
			c.exceeded = true
			c.overflow()
		}
		c.buf.Write(p[:room])
		return len(p), nil
	}
	return c.buf.Write(p)
}

func (c *cappedBuffer) Bytes() []byte { return c.buf.Bytes() }
