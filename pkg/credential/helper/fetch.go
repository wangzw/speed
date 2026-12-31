package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/vislake/speed/pkg/credential/internal/helperwire"
)

// fetchExchange sends q through ch and reads the reply back, as exchange does.
type fetchExchange func(ctx context.Context, ch helperwire.Channel, q helperwire.Request) (helperwire.Reply, error)

// fetchMain is the default mode: one call for a credential. It sends the conf file's path, args
// and standard input (none when the conf file sets no_stdin) through the conf file's channel,
// retries an unreachable channel for the conf file's retry_for and rereads the conf file before
// every retry. It writes the reply's standard output to inv.Stdout and returns the reply's exit
// code. When the channel stays unreachable it returns exitUnreachable, and on every other failure,
// an ended ctx included, exitFailure; either way it writes one line to inv.Stderr and nothing to
// inv.Stdout.
func fetchMain(ctx context.Context, args []string, inv invocation) int {
	return fetchWith(ctx, args, inv, defaultRetryPause, exchange)
}

// fetchWith is fetchMain with the pause between two attempts and the round trip given.
func fetchWith(ctx context.Context, args []string, inv invocation, pause time.Duration, send fetchExchange) int {
	conf, err := fetchReadConf(inv.ConfPath)
	if err != nil {
		complain(inv.Stderr, "credential helper: %v\n", err)
		return exitFailure
	}
	limit, err := time.ParseDuration(conf.RetryFor)
	if err != nil {
		complain(inv.Stderr, "credential helper: conf %s: retry_for: %v\n", inv.ConfPath, err)
		return exitFailure
	}
	q := helperwire.Request{Path: conf.Path, Args: args}
	if !conf.NoStdin {
		if q.Stdin, err = fetchReadStdin(inv.Stdin); err != nil {
			complain(inv.Stderr, "credential helper: %v\n", err)
			return exitFailure
		}
	}

	ch := conf.Channel
	retrying := false
	p, err := retryUnreachable(ctx, limit, pause, func(ctx context.Context) (helperwire.Reply, error) {
		if retrying {
			c, readErr := fetchReadConf(inv.ConfPath)
			if readErr != nil {
				return helperwire.Reply{}, readErr
			}
			ch = c.Channel
		}
		retrying = true
		return send(ctx, ch, q)
	})
	switch {
	case errors.Is(err, errUnreachable):
		complain(inv.Stderr, "credential helper: cannot reach the platform: %v\n", err)
		return exitUnreachable
	case err != nil:
		complain(inv.Stderr, "credential helper: %v\n", err)
		return exitFailure
	}
	if _, err := inv.Stdout.Write(p.Stdout); err != nil {
		complain(inv.Stderr, "credential helper: write standard output: %v\n", err)
		return exitFailure
	}
	return p.ExitCode
}

// fetchReadConf reads and checks the conf file at path. Its errors never wrap errUnreachable, so a
// conf file that cannot be read stops the retries.
func fetchReadConf(path string) (helperwire.Conf, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the path is the conf file beside the helper's own executable.
	if err != nil {
		return helperwire.Conf{}, fmt.Errorf("read conf: %w", err)
	}
	defer func() { _ = f.Close() }()
	c, err := helperwire.ReadConf(f)
	if err != nil {
		return helperwire.Conf{}, fmt.Errorf("read conf %s: %w", path, err)
	}
	return c, nil
}

// fetchReadStdin reads r to its end, failing when it holds more than helperwire.MaxRequest bytes.
func fetchReadStdin(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, helperwire.MaxRequest+1))
	if err != nil {
		return nil, fmt.Errorf("read standard input: %w", err)
	}
	if len(b) > helperwire.MaxRequest {
		return nil, fmt.Errorf("standard input exceeds %d bytes", helperwire.MaxRequest)
	}
	return b, nil
}
