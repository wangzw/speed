package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/sandbox"
)

// logPrefix opens the message of every record the backend writes.
const logPrefix = "sandbox.docker: "

// operation names one of the twenty outbound calls of the backend. The set is closed: the
// backend calls no other endpoint of the daemon.
type operation string

const (
	opImagePull        operation = "image-pull"
	opContainerInspect operation = "container-inspect"
	opContainerCreate  operation = "container-create"
	opContainerStart   operation = "container-start"
	opContainerStop    operation = "container-stop"
	opContainerRemove  operation = "container-remove"
	opContainerList    operation = "container-list"
	opArchivePut       operation = "archive-put"
	opArchiveGet       operation = "archive-get"
	opArchiveStat      operation = "archive-stat"
	opContainerChanges operation = "container-changes"
	opImageInspect     operation = "image-inspect"
	opNetworkInspect   operation = "network-inspect"
	opVolumeInspect    operation = "volume-inspect"
	opVolumeCreate     operation = "volume-create"
	opVolumeRemove     operation = "volume-remove"
	opVolumeList       operation = "volume-list"
	opNetworkCreate    operation = "network-create"
	opExec             operation = "exec"
	opPing             operation = "ping"
)

// isProbe reports whether the callers of op accept a not-found answer: op asks whether an object
// exists, or removes one whose absence is the wanted end state. Such an answer is written below
// error level.
func (op operation) isProbe() bool {
	switch op {
	case opImageInspect, opContainerInspect, opNetworkInspect, opVolumeInspect,
		opArchiveGet, opArchiveStat, opContainerStop, opContainerRemove, opVolumeRemove:
		return true
	}
	return false
}

// The values of the "cause" field of a failed call's record. The set is closed. The first group is
// the category the daemon's answer carries, taken from the error's github.com/containerd/errdefs
// category and never from the error text; a record with one of these also carries "http_status"
// when the status was seen. The second group is a failure without an answer: the context ended, the
// connection could not be made or broke, or the error is of no known kind.
const (
	causeInvalidArgument    = "invalid-argument"
	causeNotFound           = "not-found"
	causeConflict           = "conflict"
	causeFailedPrecondition = "failed-precondition"
	causeUnauthenticated    = "unauthenticated"
	causePermissionDenied   = "permission-denied"
	causeResourceExhausted  = "resource-exhausted"
	causeNotImplemented     = "not-implemented"
	causeUnavailable        = "unavailable"
	causeInternal           = "internal"
	causeNotModified        = "not-modified"
	causeUnknown            = "unknown"

	causeCanceled         = "canceled"
	causeDeadlineExceeded = "deadline-exceeded"
	causeConnection       = "connection"
	causeTransport        = "transport"
)

// causeOf classifies a failed call. answered is true for a category the daemon's answer carries,
// and for an error the daemon reported inside an answer stream (a *jsonstream.Error, which has no
// category and is recorded as unknown). The client reports a refused or timed-out dial as one
// connection-failed error without the underlying net error, so that is judged by the client's own
// predicate.
func causeOf(err error) (cause string, answered bool) {
	switch {
	case errdefs.IsCanceled(err):
		return causeCanceled, false
	case errdefs.IsDeadlineExceeded(err):
		return causeDeadlineExceeded, false
	case errdefs.IsInvalidArgument(err):
		return causeInvalidArgument, true
	case errdefs.IsNotFound(err):
		return causeNotFound, true
	case errdefs.IsConflict(err):
		return causeConflict, true
	case errdefs.IsFailedPrecondition(err):
		return causeFailedPrecondition, true
	case errdefs.IsUnauthorized(err):
		return causeUnauthenticated, true
	case errdefs.IsPermissionDenied(err):
		return causePermissionDenied, true
	case errdefs.IsResourceExhausted(err):
		return causeResourceExhausted, true
	case errdefs.IsNotImplemented(err):
		return causeNotImplemented, true
	case errdefs.IsUnavailable(err):
		return causeUnavailable, true
	case errdefs.IsInternal(err):
		return causeInternal, true
	case errdefs.IsNotModified(err):
		return causeNotModified, true
	case errdefs.IsUnknown(err):
		return causeUnknown, true
	}
	if _, ok := errors.AsType[*jsonstream.Error](err); ok {
		return causeUnknown, true
	}
	var netErr net.Error
	switch {
	case client.IsErrConnectionFailed(err):
		return causeConnection, false
	case errors.As(err, &netErr) && netErr.Timeout():
		return causeDeadlineExceeded, false
	case errors.As(err, &netErr), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return causeConnection, false
	}
	return causeTransport, false
}

// callStatus carries the HTTP status of the daemon's latest answer to one call. A call's context
// holds a pointer to its own, which recordStatus finds through the request's context, so
// concurrent calls never share one.
type callStatus struct {
	code atomic.Int64
}

type callStatusKey struct{}

// recordStatus is the response hook the client is built with (client.WithHTTPResponseHook): it
// files the status of an answer under the call whose context made the request. The client reports
// no status of its own, only an errdefs category.
func recordStatus(resp *http.Response) {
	if resp == nil || resp.Request == nil {
		return
	}
	if st, ok := resp.Request.Context().Value(callStatusKey{}).(*callStatus); ok {
		st.code.Store(int64(resp.StatusCode))
	}
}

var _ client.ResponseHook = recordStatus

// calls is the daemon the backend talks to, wrapped so that every call writes one record through
// the module's logger: Info on success, Error on failure, except that a not-found answer to a probe
// (see operation.isProbe) is written at Info and a failure returned after the call's context was
// canceled is written at Debug; a context past its deadline is not canceled. A ping is written at
// Debug whatever its outcome: a caller may ping periodically, and the failure reaches it as the
// error to record as it sees fit. Each method takes the
// sandbox the call belongs to right after the context; "" leaves the sandbox_id field out, as for
// the networks and mount source volumes made at start and for the listings.
//
// A record carries operation, sandbox_id, duration_ms, outcome and, on failure, cause and
// http_status; Exec adds subcommand and exit_code. It carries no environment value, command line,
// standard input, command output, image name, mount source root or credential, and no error text.
// A call whose context ended before it was issued writes no record and is not sent.
//
// Every failure is returned wrapping sandbox.ErrRuntimeUnavailable with the daemon's error kept
// inside, so the caller can still judge by category, for example with errdefs.IsNotFound. The one
// exception is an answer refusing a mount's sub-path, which wraps sandbox.ErrMountNotAllowed
// instead (see wrapDaemonError); the record's cause is the category either way.
type calls struct {
	d      daemon
	logger *slog.Logger
}

func newCalls(d daemon, logger *slog.Logger) *calls {
	if logger == nil {
		logger = log.Default()
	}
	return &calls{d: d, logger: logger}
}

func (c *calls) record(op operation, sandboxID string, started time.Time, st *callStatus, canceled bool, err error, extra ...any) {
	attrs := make([]any, 0, 16+len(extra))
	attrs = append(attrs, "operation", string(op))
	if sandboxID != "" {
		attrs = append(attrs, "sandbox_id", sandboxID)
	}
	attrs = append(attrs, extra...)
	attrs = append(attrs, "duration_ms", time.Since(started).Milliseconds())
	if err == nil {
		attrs = append(attrs, "outcome", "ok")
		level := slog.LevelInfo
		if op == opPing {
			level = slog.LevelDebug
		}
		c.logger.Log(context.Background(), level, logPrefix+"a daemon call succeeded", attrs...)
		return
	}
	cause, answered := causeOf(err)
	attrs = append(attrs, "outcome", "failed", "cause", cause)
	if code := int(st.code.Load()); answered && code >= http.StatusBadRequest {
		attrs = append(attrs, "http_status", code)
	}
	level := slog.LevelError
	switch {
	case canceled, op == opPing:
		level = slog.LevelDebug
	case cause == causeNotFound && op.isProbe():
		level = slog.LevelInfo
	}
	c.logger.Log(context.Background(), level, logPrefix+"a daemon call failed", attrs...)
}

// The three texts of the daemon's answers that refuse the sub-path of a mount source volume. The
// backend reads them in two places: isSubPathRefusal tells a refusal by them, and
// attributeMountRefusal reads the path the first one names to find the mount it is about, the
// mountpoint of the source's volume joined with the sub-path. The daemon words them: an archive call
// answers "cannot access path" with 500 and a start with 404, "path concatenation escapes the base
// directory" comes with 400 from both, and container creation answers "subpath must be a relative
// path within the volume" with 400. Neither the status nor the category tells them from other
// failures of the same kind. ArchiveStat is a HEAD request, whose answer has no body, so a refusal
// it meets carries no text and wraps sandbox.ErrRuntimeUnavailable like any other failure; a
// caller that must tell a refusal apart makes an archive-get first.
const (
	subPathMissingText  = "cannot access path "
	subPathEscapesText  = "path concatenation escapes the base directory"
	subPathRelativeText = "subpath must be a relative path within the volume"
)

// isSubPathRefusal reports whether err is an answer of the daemon that carries one of the sub-path
// refusal texts. Failures without an answer are never one.
func isSubPathRefusal(err error) bool {
	if _, answered := causeOf(err); !answered {
		return false
	}
	text := err.Error()
	return strings.Contains(text, subPathMissingText) ||
		strings.Contains(text, subPathEscapesText) ||
		strings.Contains(text, subPathRelativeText)
}

// wrapDaemonError wraps a failed call's error: with sandbox.ErrMountNotAllowed alone when the daemon
// refused a mount's sub-path, otherwise with sandbox.ErrRuntimeUnavailable. The daemon's error stays
// inside either way.
func wrapDaemonError(op operation, err error) error {
	if isSubPathRefusal(err) {
		return fmt.Errorf("%w: %s: %w", sandbox.ErrMountNotAllowed, op, err)
	}
	return fmt.Errorf("%w: %s: %w", sandbox.ErrRuntimeUnavailable, op, err)
}

// call runs one daemon call under a record. A context that has ended is answered with its own
// error before anything is sent or written.
func call[T any](ctx context.Context, c *calls, op operation, sandboxID string, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, fmt.Errorf("%s: %w", op, err)
	}
	st := &callStatus{}
	started := time.Now()
	res, err := fn(context.WithValue(ctx, callStatusKey{}, st))
	c.record(op, sandboxID, started, st, errors.Is(ctx.Err(), context.Canceled), err)
	if err != nil {
		return zero, wrapDaemonError(op, err)
	}
	return res, nil
}

// PullImage pulls ref and returns once the daemon's answer stream has been read to its end; the
// record covers that whole span.
func (c *calls) PullImage(ctx context.Context, sandboxID, ref string, opts client.ImagePullOptions) error {
	_, err := call(ctx, c, opImagePull, sandboxID, func(ctx context.Context) (struct{}, error) {
		resp, err := c.d.ImagePull(ctx, ref, opts)
		if err != nil {
			return struct{}{}, err
		}
		defer func() { _ = resp.Close() }()
		return struct{}{}, resp.Wait(ctx)
	})
	return err
}

func (c *calls) ImageInspect(ctx context.Context, sandboxID, image string) (client.ImageInspectResult, error) {
	return call(ctx, c, opImageInspect, sandboxID, func(ctx context.Context) (client.ImageInspectResult, error) {
		return c.d.ImageInspect(ctx, image)
	})
}

func (c *calls) ContainerInspect(ctx context.Context, sandboxID, name string) (client.ContainerInspectResult, error) {
	return call(ctx, c, opContainerInspect, sandboxID, func(ctx context.Context) (client.ContainerInspectResult, error) {
		return c.d.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
	})
}

func (c *calls) ContainerCreate(ctx context.Context, sandboxID string, opts client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	return call(ctx, c, opContainerCreate, sandboxID, func(ctx context.Context) (client.ContainerCreateResult, error) {
		return c.d.ContainerCreate(ctx, opts)
	})
}

func (c *calls) ContainerStart(ctx context.Context, sandboxID, name string) error {
	_, err := call(ctx, c, opContainerStart, sandboxID, func(ctx context.Context) (client.ContainerStartResult, error) {
		return c.d.ContainerStart(ctx, name, client.ContainerStartOptions{})
	})
	return err
}

func (c *calls) ContainerStop(ctx context.Context, sandboxID, name string, opts client.ContainerStopOptions) error {
	_, err := call(ctx, c, opContainerStop, sandboxID, func(ctx context.Context) (client.ContainerStopResult, error) {
		return c.d.ContainerStop(ctx, name, opts)
	})
	return err
}

func (c *calls) ContainerRemove(ctx context.Context, sandboxID, name string, opts client.ContainerRemoveOptions) error {
	_, err := call(ctx, c, opContainerRemove, sandboxID, func(ctx context.Context) (client.ContainerRemoveResult, error) {
		return c.d.ContainerRemove(ctx, name, opts)
	})
	return err
}

func (c *calls) ContainerList(ctx context.Context, sandboxID string, opts client.ContainerListOptions) (client.ContainerListResult, error) {
	return call(ctx, c, opContainerList, sandboxID, func(ctx context.Context) (client.ContainerListResult, error) {
		return c.d.ContainerList(ctx, opts)
	})
}

func (c *calls) ContainerChanges(ctx context.Context, sandboxID, name string) (client.ContainerDiffResult, error) {
	return call(ctx, c, opContainerChanges, sandboxID, func(ctx context.Context) (client.ContainerDiffResult, error) {
		return c.d.ContainerDiff(ctx, name, client.ContainerDiffOptions{})
	})
}

func (c *calls) ArchivePut(ctx context.Context, sandboxID, name string, opts client.CopyToContainerOptions) error {
	_, err := call(ctx, c, opArchivePut, sandboxID, func(ctx context.Context) (client.CopyToContainerResult, error) {
		return c.d.CopyToContainer(ctx, name, opts)
	})
	return err
}

// ArchiveGet returns the archive stream of a path. The record covers the call, not the caller's
// reading of the stream, which the caller closes.
func (c *calls) ArchiveGet(ctx context.Context, sandboxID, name, path string) (client.CopyFromContainerResult, error) {
	return call(ctx, c, opArchiveGet, sandboxID, func(ctx context.Context) (client.CopyFromContainerResult, error) {
		return c.d.CopyFromContainer(ctx, name, client.CopyFromContainerOptions{SourcePath: path})
	})
}

func (c *calls) ArchiveStat(ctx context.Context, sandboxID, name, path string) (client.ContainerStatPathResult, error) {
	return call(ctx, c, opArchiveStat, sandboxID, func(ctx context.Context) (client.ContainerStatPathResult, error) {
		return c.d.ContainerStatPath(ctx, name, client.ContainerStatPathOptions{Path: path})
	})
}

func (c *calls) NetworkInspect(ctx context.Context, sandboxID, name string) (client.NetworkInspectResult, error) {
	return call(ctx, c, opNetworkInspect, sandboxID, func(ctx context.Context) (client.NetworkInspectResult, error) {
		return c.d.NetworkInspect(ctx, name, client.NetworkInspectOptions{})
	})
}

func (c *calls) NetworkCreate(ctx context.Context, sandboxID, name string, opts client.NetworkCreateOptions) (client.NetworkCreateResult, error) {
	return call(ctx, c, opNetworkCreate, sandboxID, func(ctx context.Context) (client.NetworkCreateResult, error) {
		return c.d.NetworkCreate(ctx, name, opts)
	})
}

func (c *calls) VolumeInspect(ctx context.Context, sandboxID, name string) (client.VolumeInspectResult, error) {
	return call(ctx, c, opVolumeInspect, sandboxID, func(ctx context.Context) (client.VolumeInspectResult, error) {
		return c.d.VolumeInspect(ctx, name, client.VolumeInspectOptions{})
	})
}

func (c *calls) VolumeCreate(ctx context.Context, sandboxID string, opts client.VolumeCreateOptions) (client.VolumeCreateResult, error) {
	return call(ctx, c, opVolumeCreate, sandboxID, func(ctx context.Context) (client.VolumeCreateResult, error) {
		return c.d.VolumeCreate(ctx, opts)
	})
}

func (c *calls) VolumeRemove(ctx context.Context, sandboxID, name string, opts client.VolumeRemoveOptions) error {
	_, err := call(ctx, c, opVolumeRemove, sandboxID, func(ctx context.Context) (client.VolumeRemoveResult, error) {
		return c.d.VolumeRemove(ctx, name, opts)
	})
	return err
}

func (c *calls) VolumeList(ctx context.Context, sandboxID string, opts client.VolumeListOptions) (client.VolumeListResult, error) {
	return call(ctx, c, opVolumeList, sandboxID, func(ctx context.Context) (client.VolumeListResult, error) {
		return c.d.VolumeList(ctx, opts)
	})
}

// Ping makes one probe of the daemon's /_ping endpoint under one record, without version
// negotiation, so the client's state does not change. The client sends a HEAD request and, when it
// does not get a 200, a GET, so at most two HTTP requests; a status outside 200 to 399 is an error.
func (c *calls) Ping(ctx context.Context) error {
	_, err := call(ctx, c, opPing, "", func(ctx context.Context) (client.PingResult, error) {
		return c.d.Ping(ctx, client.PingOptions{})
	})
	return err
}

// execResult is what an exec left behind. PID is zero when the process did not start; ExitCode is
// then 127 for a file that is not in the container, and the bytes that reached Stdout are the
// daemon's error text, not command output.
type execResult struct {
	ExitCode int
	PID      int
}

// execInspectTimeout bounds the inspection of an exec after its stream has ended, including the
// wait for a process that has closed its output but not yet exited. The inspection does not use
// the caller's context, which may already have ended.
const execInspectTimeout = 10 * time.Second

// execPollInterval is how often a finished stream's exec is inspected while it still reports
// running.
const execPollInterval = 20 * time.Millisecond

// Exec runs req.Argv in the running container name, attached: it creates the exec with working
// directory "/" and the container's own user, connects standard input, output and error to req's
// ends, reads the output to its end and inspects the exec for its result, as one call under one
// record. The record carries the subcommand, which is Argv[1], and the exit code once the
// process has ended; the command line is not recorded.
//
// Standard input is always attached: req.Stdin is copied into it and its write end is closed
// when req.Stdin ends, at once when it is nil, and when ctx ends, so a process reading standard
// input sees the end of it. Exec does not wait for the copy of req.Stdin, which may never see its
// end; it stays behind until that reader returns, so the caller does not reuse it. A nil Stdout or
// Stderr discards.
//
// The daemon client stops looking at ctx once the connection is attached, and the process is not
// ended when ctx ends. Exec therefore keeps reading until the process closes its output, then
// inspects the exec under a context derived from ctx without its cancellation and bounded by
// execInspectTimeout, and returns the exit code even when ctx has ended. What the stream held for
// a process that did not start (PID zero) is the daemon's error text, not command output.
//
// No other time limit applies, so a call whose stream stays open stays open. The daemon ends the
// stream when the container is stopped or removed, and the inspection that follows finds either the
// exit code or no exec at all; the latter is an error, returned at once without waiting out
// execInspectTimeout.
func (c *calls) Exec(ctx context.Context, sandboxID, name string, req sandbox.ExecRequest) (execResult, error) {
	if err := ctx.Err(); err != nil {
		return execResult{}, fmt.Errorf("%s: %w", opExec, err)
	}
	st := &callStatus{}
	started := time.Now()
	res, err := c.runExec(context.WithValue(ctx, callStatusKey{}, st), name, req)
	var extra []any
	if len(req.Argv) > 1 {
		extra = append(extra, "subcommand", req.Argv[1])
	}
	if err == nil {
		extra = append(extra, "exit_code", res.ExitCode)
	}
	c.record(opExec, sandboxID, started, st, errors.Is(ctx.Err(), context.Canceled), err, extra...)
	if err != nil {
		return execResult{}, wrapDaemonError(opExec, err)
	}
	return res, nil
}

func (c *calls) runExec(ctx context.Context, name string, req sandbox.ExecRequest) (execResult, error) {
	created, err := c.d.ExecCreate(ctx, name, client.ExecCreateOptions{
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		WorkingDir:   "/",
		Cmd:          req.Argv,
	})
	if err != nil {
		return execResult{}, err
	}
	attached, err := c.d.ExecAttach(ctx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return execResult{}, err
	}
	defer attached.Close()
	stop := context.AfterFunc(ctx, func() { _ = attached.CloseWrite() })
	defer stop()

	go func() {
		if req.Stdin != nil {
			_, _ = io.Copy(attached.Conn, req.Stdin)
		}
		_ = attached.CloseWrite()
	}()

	stdout, stderr := req.Stdout, req.Stderr
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	var copyErr error
	if mediaType, relevant := attached.MediaType(); relevant && mediaType == rawStreamMediaType {
		_, copyErr = io.Copy(stdout, attached.Reader)
	} else {
		_, copyErr = stdcopy.StdCopy(stdout, stderr, attached.Reader)
	}
	if copyErr != nil {
		return execResult{}, copyErr
	}

	inspectCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), execInspectTimeout)
	defer cancel()
	for {
		info, err := c.d.ExecInspect(inspectCtx, created.ID, client.ExecInspectOptions{})
		if err != nil {
			return execResult{}, err
		}
		if !info.Running {
			return execResult{ExitCode: info.ExitCode, PID: info.PID}, nil
		}
		timer := time.NewTimer(execPollInterval)
		select {
		case <-inspectCtx.Done():
			timer.Stop()
			return execResult{}, inspectCtx.Err()
		case <-timer.C:
		}
	}
}

// rawStreamMediaType is the media type of an attached stream that is not multiplexed, which is
// what a terminal gets.
const rawStreamMediaType = "application/vnd.docker.raw-stream"
