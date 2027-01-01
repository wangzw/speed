package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
)

const testSandbox = "0198a3c2-7d1e-7a40-9c55-3f2b8a6e1d04"

// opCase drives one operation of calls and names the client method that answers it.
type opCase struct {
	op     operation
	method string
	// sandboxed is false for the operations that are not made for one sandbox.
	sandboxed bool
	run       func(ctx context.Context, c *calls, sandboxID string) error
}

func operationCases() []opCase {
	return []opCase{
		{opImagePull, "ImagePull", true, func(ctx context.Context, c *calls, id string) error {
			return c.PullImage(ctx, id, "image:1", client.ImagePullOptions{})
		}},
		{opImageInspect, "ImageInspect", true, func(ctx context.Context, c *calls, id string) error {
			_, err := c.ImageInspect(ctx, id, "image:1")
			return err
		}},
		{opContainerInspect, "ContainerInspect", true, func(ctx context.Context, c *calls, id string) error {
			_, err := c.ContainerInspect(ctx, id, "name")
			return err
		}},
		{opContainerCreate, "ContainerCreate", true, func(ctx context.Context, c *calls, id string) error {
			_, err := c.ContainerCreate(ctx, id, client.ContainerCreateOptions{Name: "name"})
			return err
		}},
		{opContainerStart, "ContainerStart", true, func(ctx context.Context, c *calls, id string) error {
			return c.ContainerStart(ctx, id, "name")
		}},
		{opContainerStop, "ContainerStop", true, func(ctx context.Context, c *calls, id string) error {
			return c.ContainerStop(ctx, id, "name", client.ContainerStopOptions{})
		}},
		{opContainerRemove, "ContainerRemove", true, func(ctx context.Context, c *calls, id string) error {
			return c.ContainerRemove(ctx, id, "name", client.ContainerRemoveOptions{})
		}},
		{opContainerList, "ContainerList", false, func(ctx context.Context, c *calls, id string) error {
			_, err := c.ContainerList(ctx, id, client.ContainerListOptions{All: true})
			return err
		}},
		{opArchivePut, "CopyToContainer", true, func(ctx context.Context, c *calls, id string) error {
			return c.ArchivePut(ctx, id, "name", client.CopyToContainerOptions{DestinationPath: "/"})
		}},
		{opArchiveGet, "CopyFromContainer", true, func(ctx context.Context, c *calls, id string) error {
			res, err := c.ArchiveGet(ctx, id, "name", "/")
			if err == nil {
				_ = res.Content.Close()
			}
			return err
		}},
		{opArchiveStat, "ContainerStatPath", true, func(ctx context.Context, c *calls, id string) error {
			_, err := c.ArchiveStat(ctx, id, "name", "/")
			return err
		}},
		{opContainerChanges, "ContainerDiff", true, func(ctx context.Context, c *calls, id string) error {
			_, err := c.ContainerChanges(ctx, id, "name")
			return err
		}},
		{opNetworkInspect, "NetworkInspect", true, func(ctx context.Context, c *calls, id string) error {
			_, err := c.NetworkInspect(ctx, id, "net")
			return err
		}},
		{opVolumeInspect, "VolumeInspect", true, func(ctx context.Context, c *calls, id string) error {
			_, err := c.VolumeInspect(ctx, id, "vol")
			return err
		}},
		{opVolumeCreate, "VolumeCreate", true, func(ctx context.Context, c *calls, id string) error {
			_, err := c.VolumeCreate(ctx, id, client.VolumeCreateOptions{Name: "vol"})
			return err
		}},
		{opVolumeRemove, "VolumeRemove", true, func(ctx context.Context, c *calls, id string) error {
			return c.VolumeRemove(ctx, id, "vol", client.VolumeRemoveOptions{})
		}},
		{opVolumeList, "VolumeList", false, func(ctx context.Context, c *calls, id string) error {
			_, err := c.VolumeList(ctx, id, client.VolumeListOptions{})
			return err
		}},
		{opNetworkCreate, "NetworkCreate", false, func(ctx context.Context, c *calls, id string) error {
			_, err := c.NetworkCreate(ctx, id, "net", client.NetworkCreateOptions{})
			return err
		}},
		{opExec, "ExecCreate", true, func(ctx context.Context, c *calls, id string) error {
			_, err := c.Exec(ctx, id, "name", sandbox.ExecRequest{Argv: []string{"/bin/true", "run"}})
			return err
		}},
		{opPing, "Ping", false, func(ctx context.Context, c *calls, _ string) error {
			return c.Ping(ctx)
		}},
	}
}

// designOperations is the closed set of operations the design lists.
var designOperations = []string{
	"image-pull", "container-inspect", "container-create", "container-start", "container-stop",
	"container-remove", "container-list", "archive-put", "archive-get", "archive-stat",
	"container-changes", "image-inspect", "network-inspect", "volume-inspect", "volume-create",
	"volume-remove", "volume-list", "network-create", "exec", "ping",
}

// probeOperations are the operations whose callers accept a not-found answer, listed here by hand
// so that the tests do not read the set from the code they check.
var probeOperations = []operation{
	opImageInspect, opContainerInspect, opNetworkInspect, opVolumeInspect, opArchiveGet,
	opArchiveStat, opContainerStop, opContainerRemove, opVolumeRemove,
}

// notFoundLevel is the level the record of a not-found answer to op is written at. A ping is
// recorded at debug level whatever its outcome.
func notFoundLevel(op operation) string {
	switch {
	case op == opPing:
		return "DEBUG"
	case slices.Contains(probeOperations, op):
		return "INFO"
	}
	return "ERROR"
}

// okLevel is the level the record of a successful call of op is written at.
func okLevel(op operation) string {
	if op == opPing {
		return "DEBUG"
	}
	return "INFO"
}

func (tc opCase) idFor() string {
	if tc.sandboxed {
		return testSandbox
	}
	return ""
}

func newTestCalls(t *testing.T) (*calls, *fakeDaemon, *logCapture) {
	t.Helper()
	logger, logs := newLogCapture()
	d := newFakeDaemon()
	return newCalls(d, logger), d, logs
}

// TestEachOperationWritesOneRecord covers every operation the design lists and checks that each
// call logs one record, at the level okLevel gives on success and, on a not-found failure, with its
// cause and HTTP status at the level notFoundLevel gives.
func TestEachOperationWritesOneRecord(t *testing.T) {
	cases := operationCases()
	var covered []string
	for _, tc := range cases {
		covered = append(covered, string(tc.op))
	}
	slices.Sort(covered)
	want := slices.Sorted(slices.Values(designOperations))
	if !slices.Equal(covered, want) {
		t.Fatalf("the cases cover %v, the design lists %v", covered, want)
	}

	for _, tc := range cases {
		t.Run(string(tc.op), func(t *testing.T) {
			c, d, logs := newTestCalls(t)
			if tc.op == opArchiveGet {
				d.on("CopyFromContainer", func(fakeCall) (any, error) {
					return archiveAnswer(t, container.PathStat{Name: "x"}, tarEntry{Name: "x", Dir: true, Mode: 0o755}), nil
				})
			}
			if err := tc.run(t.Context(), c, tc.idFor()); err != nil {
				t.Fatalf("a successful call failed: %v", err)
			}
			recs := logs.records(t)
			if len(recs) != 1 {
				t.Fatalf("a successful call wrote %d records, want 1: %s", len(recs), logs.text())
			}
			ok := recs[0]
			if ok["level"] != okLevel(tc.op) || ok["operation"] != string(tc.op) || ok["outcome"] != "ok" {
				t.Errorf("the success record is %v", ok)
			}
			if _, has := ok["duration_ms"]; !has {
				t.Errorf("the success record has no duration_ms: %v", ok)
			}
			for _, absent := range []string{"cause", "http_status"} {
				if _, has := ok[absent]; has {
					t.Errorf("the success record carries %s: %v", absent, ok)
				}
			}
			checkSandboxID(t, tc, ok)

			d.fail(tc.method, fmt.Errorf("daemon refused: %w", errdefs.ErrNotFound))
			d.answerStatus(tc.method, 404)
			if err := tc.run(t.Context(), c, tc.idFor()); err == nil {
				t.Fatal("a failing call succeeded")
			}
			recs = logs.records(t)
			if len(recs) != 2 {
				t.Fatalf("a failed call wrote %d more records, want 1: %s", len(recs)-1, logs.text())
			}
			failed := recs[1]
			if failed["level"] != notFoundLevel(tc.op) || failed["operation"] != string(tc.op) || failed["outcome"] != "failed" ||
				failed["cause"] != "not-found" || failed["http_status"] != float64(404) {
				t.Errorf("the failure record is %v", failed)
			}
			if _, has := failed["duration_ms"]; !has {
				t.Errorf("the failure record has no duration_ms: %v", failed)
			}
			checkSandboxID(t, tc, failed)
		})
	}
}

// TestOnlyAProbeMayAnswerNotFoundBelowError checks that a not-found answer to an operation whose
// callers expect it is logged below error level with the failure's fields, and that the same answer
// to any other operation but a ping, and any other cause of a probe, is still an error.
func TestOnlyAProbeMayAnswerNotFoundBelowError(t *testing.T) {
	cases := operationCases()
	for _, tc := range cases {
		t.Run(string(tc.op)+"/not found", func(t *testing.T) {
			c, d, logs := newTestCalls(t)
			d.fail(tc.method, fmt.Errorf("no such object: %w", errdefs.ErrNotFound))
			d.answerStatus(tc.method, 404)
			if err := tc.run(t.Context(), c, tc.idFor()); err == nil {
				t.Fatal("a failing call succeeded")
			}
			recs := logs.records(t)
			if len(recs) != 1 {
				t.Fatalf("wrote %d records, want 1: %s", len(recs), logs.text())
			}
			rec := recs[0]
			if want := notFoundLevel(tc.op); rec["level"] != want {
				t.Errorf("a not-found answer to %s is logged at %v, want %s: %v", tc.op, rec["level"], want, rec)
			}
			if rec["operation"] != string(tc.op) || rec["outcome"] != "failed" || rec["cause"] != "not-found" ||
				rec["http_status"] != float64(404) {
				t.Errorf("the record is %v", rec)
			}
			if _, has := rec["duration_ms"]; !has {
				t.Errorf("the record has no duration_ms: %v", rec)
			}
			checkSandboxID(t, tc, rec)
		})
	}

	others := []struct {
		name   string
		err    error
		status int
		cause  string
	}{
		{"conflict", fmt.Errorf("busy: %w", errdefs.ErrConflict), 409, "conflict"},
		{"internal", fmt.Errorf("boom: %w", errdefs.ErrInternal), 500, "internal"},
		{"no answer", io.ErrUnexpectedEOF, 0, "connection"},
	}
	for _, tc := range cases {
		if !slices.Contains(probeOperations, tc.op) {
			continue
		}
		for _, other := range others {
			t.Run(string(tc.op)+"/"+other.name, func(t *testing.T) {
				c, d, logs := newTestCalls(t)
				d.fail(tc.method, other.err)
				d.answerStatus(tc.method, other.status)
				if err := tc.run(t.Context(), c, tc.idFor()); err == nil {
					t.Fatal("a failing call succeeded")
				}
				recs := logs.records(t)
				if len(recs) != 1 {
					t.Fatalf("wrote %d records, want 1: %s", len(recs), logs.text())
				}
				if recs[0]["level"] != "ERROR" || recs[0]["cause"] != other.cause {
					t.Errorf("a %s failure of %s is %v", other.name, tc.op, recs[0])
				}
			})
		}
	}
}

func checkSandboxID(t *testing.T, tc opCase, rec map[string]any) {
	t.Helper()
	got, has := rec["sandbox_id"]
	if tc.sandboxed && got != testSandbox {
		t.Errorf("sandbox_id is %v, want %s: %v", got, testSandbox, rec)
	}
	if !tc.sandboxed && has {
		t.Errorf("an operation that belongs to no sandbox carries sandbox_id: %v", rec)
	}
}

// TestAFailedCallRecordsCategoryAndStatus checks that a failed call records the error category as
// its cause and the HTTP status only when the daemon answered, and that concurrent calls keep their
// own status.
func TestAFailedCallRecordsCategoryAndStatus(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		status     int
		wantCause  string
		wantStatus float64
	}{
		{"not found", fmt.Errorf("no such container: %w", errdefs.ErrNotFound), 404, "not-found", 404},
		{"conflict", fmt.Errorf("not running: %w", errdefs.ErrConflict), 409, "conflict", 409},
		{"invalid argument", fmt.Errorf("bad: %w", errdefs.ErrInvalidArgument), 400, "invalid-argument", 400},
		{"internal", fmt.Errorf("boom: %w", errdefs.ErrInternal), 500, "internal", 500},
		{"unavailable", fmt.Errorf("later: %w", errdefs.ErrUnavailable), 503, "unavailable", 503},
		{"unauthenticated", fmt.Errorf("who: %w", errdefs.ErrUnauthenticated), 401, "unauthenticated", 401},
		{"an answer whose status was not seen", fmt.Errorf("gone: %w", errdefs.ErrNotFound), 0, "not-found", 0},
		{"no answer, the status of an earlier answer is not this call's", io.ErrUnexpectedEOF, 200, "connection", 0},
		{"no answer: the stream broke", io.ErrUnexpectedEOF, 0, "connection", 0},
		{"no answer: deadline", context.DeadlineExceeded, 0, "deadline-exceeded", 0},
		{"no answer: canceled", context.Canceled, 0, "canceled", 0},
		{"no answer: other", errors.New("something else"), 0, "transport", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, d, logs := newTestCalls(t)
			d.fail("ContainerInspect", tc.err)
			d.answerStatus("ContainerInspect", tc.status)
			if _, err := c.ContainerInspect(t.Context(), testSandbox, "name"); err == nil {
				t.Fatal("a failing call succeeded")
			}
			recs := logs.records(t)
			if len(recs) != 1 {
				t.Fatalf("wrote %d records, want 1", len(recs))
			}
			if recs[0]["cause"] != tc.wantCause {
				t.Errorf("cause is %v, want %s", recs[0]["cause"], tc.wantCause)
			}
			got, has := recs[0]["http_status"]
			if tc.wantStatus == 0 && has {
				t.Errorf("http_status is %v, want none", got)
			}
			if tc.wantStatus != 0 && got != tc.wantStatus {
				t.Errorf("http_status is %v, want %v", got, tc.wantStatus)
			}
		})
	}

	t.Run("concurrent calls keep their own status", func(t *testing.T) {
		const n = 16
		c, d, logs := newTestCalls(t)
		var entered sync.WaitGroup
		entered.Add(n)
		release := make(chan struct{})
		go func() { entered.Wait(); close(release) }()
		d.on("ContainerInspect", func(call fakeCall) (any, error) {
			var i int
			if _, err := fmt.Sscanf(call.Args[0].(string), "c%d", &i); err != nil {
				t.Error(err)
			}
			reportStatus(call.Ctx, 400+i)
			entered.Done()
			<-release
			return nil, fmt.Errorf("no: %w", errdefs.ErrInvalidArgument)
		})
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() {
				_, _ = c.ContainerInspect(t.Context(), fmt.Sprintf("sandbox-%d", i), fmt.Sprintf("c%d", i))
			})
		}
		wg.Wait()
		recs := logs.records(t)
		if len(recs) != n {
			t.Fatalf("wrote %d records, want %d", len(recs), n)
		}
		for _, rec := range recs {
			var i int
			if _, err := fmt.Sscanf(rec["sandbox_id"].(string), "sandbox-%d", &i); err != nil {
				t.Fatal(err)
			}
			if rec["http_status"] != float64(400+i) {
				t.Errorf("the call of sandbox-%d recorded status %v, want %d", i, rec["http_status"], 400+i)
			}
		}
	})
}

// TestACallTheContextEndedBeforeWritesNoRecord checks that a call whose context has already ended
// returns the context's error without reaching the daemon or writing a record.
func TestACallTheContextEndedBeforeWritesNoRecord(t *testing.T) {
	for _, tc := range operationCases() {
		t.Run(string(tc.op), func(t *testing.T) {
			c, d, logs := newTestCalls(t)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			err := tc.run(ctx, c, tc.idFor())
			if !errors.Is(err, context.Canceled) {
				t.Errorf("the call returned %v, want the context's error", err)
			}
			if got := logs.text(); got != "" {
				t.Errorf("a record was written: %s", got)
			}
			if n := d.total(); n != 0 {
				t.Errorf("%d calls reached the daemon", n)
			}
		})
	}
}

// TestAFailureAfterTheContextWasCanceledIsRecordedAtDebug checks that a call whose context is
// canceled while the daemon holds it records its failure at debug level, judged by the context and
// not by the error, while a failure under a live context or after its deadline passed stays at
// error level, or at info for a probe's not-found answer.
func TestAFailureAfterTheContextWasCanceledIsRecordedAtDebug(t *testing.T) {
	notFound := func(context.Context) error { return fmt.Errorf("no such container: %w", errdefs.ErrNotFound) }
	caseOf := func(op operation) opCase {
		cases := operationCases()
		return cases[slices.IndexFunc(cases, func(tc opCase) bool { return tc.op == op })]
	}
	inFlight := func(t *testing.T, tc opCase, answer func(ctx context.Context) error) map[string]any {
		t.Helper()
		c, d, logs := newTestCalls(t)
		d.on(tc.method, func(call fakeCall) (any, error) {
			<-call.Ctx.Done()
			return nil, answer(call.Ctx)
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- tc.run(ctx, c, tc.idFor()) }()
		eventually(t, coretest.Scale(5*time.Second), "the call to reach the daemon", func() bool { return len(d.received(tc.method)) == 1 })
		cancel()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("a call whose context ended succeeded")
			}
		case <-time.After(coretest.Scale(5 * time.Second)):
			t.Fatal("the call did not return after its context ended")
		}
		recs := logs.records(t)
		if len(recs) != 1 {
			t.Fatalf("wrote %d records, want 1: %s", len(recs), logs.text())
		}
		return recs[0]
	}

	for _, tc := range operationCases() {
		t.Run(string(tc.op)+"/canceled", func(t *testing.T) {
			rec := inFlight(t, tc, func(ctx context.Context) error { return ctx.Err() })
			if rec["level"] != "DEBUG" || rec["operation"] != string(tc.op) || rec["outcome"] != "failed" || rec["cause"] != "canceled" {
				t.Errorf("the record is %v", rec)
			}
			if _, has := rec["duration_ms"]; !has {
				t.Errorf("the record has no duration_ms: %v", rec)
			}
			checkSandboxID(t, tc, rec)
		})
	}

	t.Run("a broken stream after the context was canceled", func(t *testing.T) {
		rec := inFlight(t, caseOf(opContainerList), func(context.Context) error { return io.ErrUnexpectedEOF })
		if rec["level"] != "DEBUG" || rec["outcome"] != "failed" || rec["cause"] != "connection" {
			t.Errorf("the record is %v", rec)
		}
	})

	t.Run("a probe's not-found answer after the context was canceled", func(t *testing.T) {
		rec := inFlight(t, caseOf(opContainerInspect), notFound)
		if rec["level"] != "DEBUG" || rec["outcome"] != "failed" || rec["cause"] != "not-found" {
			t.Errorf("the record is %v", rec)
		}
	})

	expired := []struct {
		name   string
		op     operation
		answer func(ctx context.Context) error
		level  string
		cause  string
	}{
		{"a deadline that passes in flight", opContainerList, context.Context.Err, "ERROR", "deadline-exceeded"},
		{"a probe's not-found answer after the deadline passed", opContainerInspect, notFound, "INFO", "not-found"},
	}
	for _, ec := range expired {
		t.Run(ec.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tc := caseOf(ec.op)
				c, d, logs := newTestCalls(t)
				d.on(tc.method, func(call fakeCall) (any, error) {
					<-call.Ctx.Done()
					return nil, ec.answer(call.Ctx)
				})
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				if err := tc.run(ctx, c, tc.idFor()); err == nil {
					t.Fatal("a call whose deadline passed succeeded")
				}
				recs := logs.records(t)
				if len(recs) != 1 || recs[0]["level"] != ec.level || recs[0]["outcome"] != "failed" || recs[0]["cause"] != ec.cause {
					t.Errorf("records are %v", recs)
				}
			})
		})
	}

	live := []struct {
		name  string
		op    operation
		err   error
		level string
		cause string
	}{
		{"the context's error under a live context", opContainerList, context.Canceled, "ERROR", "canceled"},
		{"an ordinary failure", opContainerList, fmt.Errorf("boom: %w", errdefs.ErrInternal), "ERROR", "internal"},
		{"a probe's not-found answer", opContainerInspect, fmt.Errorf("no such container: %w", errdefs.ErrNotFound), "INFO", "not-found"},
	}
	for _, lc := range live {
		t.Run(lc.name, func(t *testing.T) {
			tc := caseOf(lc.op)
			c, d, logs := newTestCalls(t)
			d.fail(tc.method, lc.err)
			if err := tc.run(t.Context(), c, tc.idFor()); err == nil {
				t.Fatal("a failing call succeeded")
			}
			recs := logs.records(t)
			if len(recs) != 1 || recs[0]["level"] != lc.level || recs[0]["outcome"] != "failed" || recs[0]["cause"] != lc.cause {
				t.Errorf("records are %v", recs)
			}
		})
	}
}

// TestRecordsCarryNoImageRootOrCredential checks that failure records never contain the image
// reference, the mount source root or a registry credential, even when the daemon's error text
// does.
func TestRecordsCarryNoImageRootOrCredential(t *testing.T) {
	const (
		image      = "registry.invalid/secret-team/secret-image:42"
		root       = "/srv/secret-root/projects"
		credential = "hunter2-credential"
	)
	leaky := func(what string) error {
		return fmt.Errorf("%s failed for %s with %s under %s: %w", what, image, credential, root, errdefs.ErrNotFound)
	}
	c, d, logs := newTestCalls(t)
	ctx := t.Context()
	pull := client.ImagePullOptions{RegistryAuth: credential}
	create := client.ContainerCreateOptions{
		Image:      image,
		Config:     &container.Config{Image: image, Env: []string{"API_KEY=" + credential}},
		HostConfig: &container.HostConfig{Binds: []string{root + ":/work"}},
	}
	volume := client.VolumeCreateOptions{DriverOpts: map[string]string{"device": root}}

	for range 2 {
		_ = c.PullImage(ctx, testSandbox, image, pull)
		_, _ = c.ImageInspect(ctx, testSandbox, image)
		_, _ = c.ContainerCreate(ctx, testSandbox, create)
		_, _ = c.VolumeCreate(ctx, testSandbox, volume)
		_, _ = c.VolumeInspect(ctx, testSandbox, root)
		d.fail("ImagePull", leaky("pull"))
		d.fail("ImageInspect", leaky("inspect"))
		d.fail("ContainerCreate", leaky("create"))
		d.fail("VolumeCreate", leaky("volume"))
		d.fail("VolumeInspect", leaky("volume"))
	}
	d.on("ImagePull", func(fakeCall) (any, error) { return &fakePull{err: leaky("stream")}, nil })
	_ = c.PullImage(ctx, testSandbox, image, pull)

	if n := len(logs.records(t)); n != 11 {
		t.Fatalf("wrote %d records, want 11", n)
	}
	for _, secret := range []string{image, "secret-image", "secret-team", root, "secret-root", credential, "failed for"} {
		if strings.Contains(logs.text(), secret) {
			t.Errorf("the records contain %q:\n%s", secret, logs.text())
		}
	}
}

// TestAnExecWritesOneRecordWithSubcommandAndExitCode checks that an exec writes one record carrying
// only the supervisor subcommand and the exit code, and that its streams reach the caller, standard
// input is closed once sent, and an ended context closes only the input while the read finishes.
func TestAnExecWritesOneRecordWithSubcommandAndExitCode(t *testing.T) {
	argv := []string{"/.speed-sandbox/ab12/supervisor", "run", "--token=argv-secret", "/work/dir"}
	request := func(stdin string, stdout, stderr io.Writer) sandbox.ExecRequest {
		var in io.Reader
		if stdin != "" {
			in = strings.NewReader(stdin)
		}
		return sandbox.ExecRequest{Argv: argv, Stdin: in, Stdout: stdout, Stderr: stderr}
	}

	t.Run("an exit code and the streams", func(t *testing.T) {
		c, d, logs := newTestCalls(t)
		stream := slices.Concat(muxFrame(1, "out-"), muxFrame(2, "err-secret"), muxFrame(1, "secret"))
		conn := newFakeConn(stream)
		d.on("ExecAttach", func(fakeCall) (any, error) { return conn, nil })
		inspected := 0
		d.on("ExecInspect", func(fakeCall) (any, error) {
			inspected++
			return client.ExecInspectResult{Running: inspected == 1, ExitCode: 3, PID: 77}, nil
		})
		var stdout, stderr bytes.Buffer
		res, err := c.Exec(t.Context(), testSandbox, "name", request("stdin-secret", &stdout, &stderr))
		if err != nil {
			t.Fatal(err)
		}
		if res.ExitCode != 3 || res.PID != 77 {
			t.Errorf("result is %+v", res)
		}
		if stdout.String() != "out-secret" || stderr.String() != "err-secret" {
			t.Errorf("stdout %q stderr %q", stdout.String(), stderr.String())
		}
		eventually(t, coretest.Scale(5*time.Second), "the standard input to be closed", func() bool {
			select {
			case <-conn.writeClosed:
				return true
			default:
				return false
			}
		})
		if got := conn.written(); got != "stdin-secret" {
			t.Errorf("the exec's standard input got %q", got)
		}
		create := d.received("ExecCreate")
		if len(create) != 1 {
			t.Fatalf("%d exec creations", len(create))
		}
		opts := create[0].Args[1].(client.ExecCreateOptions)
		if opts.WorkingDir != "/" || !slices.Equal(opts.Cmd, argv) || !opts.AttachStdin || !opts.AttachStdout || !opts.AttachStderr {
			t.Errorf("the exec was created with %+v", opts)
		}
		if n := len(d.received("ExecInspect")); n != 2 {
			t.Errorf("a running process was inspected %d times, want a second look after it ended", n)
		}

		recs := logs.records(t)
		if len(recs) != 1 {
			t.Fatalf("an exec wrote %d records: %s", len(recs), logs.text())
		}
		rec := recs[0]
		if rec["operation"] != "exec" || rec["subcommand"] != "run" || rec["exit_code"] != float64(3) ||
			rec["outcome"] != "ok" || rec["sandbox_id"] != testSandbox {
			t.Errorf("the record is %v", rec)
		}
		for _, secret := range []string{"argv-secret", "stdin-secret", "out-secret", "err-secret", "/work/dir", "/.speed-sandbox"} {
			if strings.Contains(logs.text(), secret) {
				t.Errorf("the record contains %q: %s", secret, logs.text())
			}
		}
	})

	t.Run("a process that did not start", func(t *testing.T) {
		c, d, logs := newTestCalls(t)
		d.on("ExecInspect", func(fakeCall) (any, error) { return client.ExecInspectResult{ExitCode: 127}, nil })
		res, err := c.Exec(t.Context(), testSandbox, "name", request("", nil, nil))
		if err != nil {
			t.Fatal(err)
		}
		if res.PID != 0 || res.ExitCode != 127 {
			t.Errorf("result is %+v", res)
		}
		recs := logs.records(t)
		if len(recs) != 1 || recs[0]["exit_code"] != float64(127) || recs[0]["subcommand"] != "run" {
			t.Errorf("records are %v", recs)
		}
	})

	t.Run("no standard input is closed at once", func(t *testing.T) {
		c, d, _ := newTestCalls(t)
		conn := newFakeConn(nil)
		d.on("ExecAttach", func(fakeCall) (any, error) { return conn, nil })
		if _, err := c.Exec(t.Context(), testSandbox, "name", request("", nil, nil)); err != nil {
			t.Fatal(err)
		}
		eventually(t, coretest.Scale(5*time.Second), "the standard input to be closed", func() bool {
			select {
			case <-conn.writeClosed:
				return true
			default:
				return false
			}
		})
	})

	t.Run("a context that ends closes the input only and the read goes on to the end of the stream", func(t *testing.T) {
		c, d, logs := newTestCalls(t)
		gate := make(chan struct{})
		conn := newFakeConn(nil)
		conn.out = gatedStream{gate: gate, data: bytes.NewReader(muxFrame(1, "after"))}
		d.on("ExecAttach", func(fakeCall) (any, error) { return conn, nil })
		var inspectErr error
		d.on("ExecInspect", func(call fakeCall) (any, error) {
			inspectErr = call.Ctx.Err()
			return client.ExecInspectResult{ExitCode: 4, PID: 9}, nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		type outcome struct {
			res execResult
			err error
		}
		done := make(chan outcome, 1)
		var stdout bytes.Buffer
		go func() {
			res, err := c.Exec(ctx, testSandbox, "name", sandbox.ExecRequest{Argv: argv, Stdin: neverEnding(t), Stdout: &stdout})
			done <- outcome{res, err}
		}()
		eventually(t, coretest.Scale(5*time.Second), "the exec to attach", func() bool { return len(d.received("ExecAttach")) == 1 })
		if isClosed(conn.writeClosed) {
			t.Fatal("the write end was closed before the context ended")
		}
		cancel()
		eventually(t, coretest.Scale(5*time.Second), "the write end to be closed", func() bool { return isClosed(conn.writeClosed) })
		if isClosed(conn.closed) {
			t.Error("the connection was closed when the context ended")
		}
		close(gate)
		select {
		case out := <-done:
			if out.err != nil || out.res.ExitCode != 4 || out.res.PID != 9 {
				t.Errorf("Exec returned %+v, %v, want the exit code after the context ended", out.res, out.err)
			}
		case <-time.After(coretest.Scale(5 * time.Second)):
			t.Fatal("Exec did not return")
		}
		if stdout.String() != "after" {
			t.Errorf("the output is %q, want it read to the end of the stream", stdout.String())
		}
		if inspects := d.received("ExecInspect"); len(inspects) != 1 || inspectErr != nil {
			t.Errorf("%d inspections, the context of one had ended with %v", len(inspects), inspectErr)
		}
		recs := logs.records(t)
		if len(recs) != 1 || recs[0]["outcome"] != "ok" || recs[0]["exit_code"] != float64(4) {
			t.Errorf("records are %v", recs)
		}
	})

	t.Run("a failed creation is one failed record", func(t *testing.T) {
		c, d, logs := newTestCalls(t)
		d.fail("ExecCreate", fmt.Errorf("not running: %w", errdefs.ErrConflict))
		_, err := c.Exec(t.Context(), testSandbox, "name", request("", nil, nil))
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || !errdefs.IsConflict(err) {
			t.Errorf("Exec returned %v", err)
		}
		recs := logs.records(t)
		if len(recs) != 1 || recs[0]["cause"] != "conflict" || recs[0]["subcommand"] != "run" {
			t.Errorf("records are %v", recs)
		}
		if _, has := recs[0]["exit_code"]; has {
			t.Errorf("a failed exec carries an exit code: %v", recs[0])
		}
	})
}

// TestDaemonFailuresWrapRuntimeUnavailable checks that every operation's daemon failure, answered
// or not, and a failed pull stream wrap ErrRuntimeUnavailable together with the daemon's own error
// and no other sandbox error.
func TestDaemonFailuresWrapRuntimeUnavailable(t *testing.T) {
	plain := errors.New("the connection broke")
	for _, tc := range operationCases() {
		t.Run(string(tc.op), func(t *testing.T) {
			c, d, _ := newTestCalls(t)

			d.fail(tc.method, fmt.Errorf("daemon refused: %w", errdefs.ErrNotFound))
			err := tc.run(t.Context(), c, tc.idFor())
			if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Errorf("an answered failure does not wrap ErrRuntimeUnavailable: %v", err)
			}
			if !errdefs.IsNotFound(err) {
				t.Errorf("the category was lost: %v", err)
			}

			d.fail(tc.method, plain)
			err = tc.run(t.Context(), c, tc.idFor())
			if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || !errors.Is(err, plain) {
				t.Errorf("a transport failure does not wrap ErrRuntimeUnavailable and its cause: %v", err)
			}
			for _, other := range []error{sandbox.ErrImageUnusable, sandbox.ErrMountNotAllowed, sandbox.ErrSupervisorUnavailable} {
				if errors.Is(err, other) {
					t.Errorf("the failure also wraps %v", other)
				}
			}
		})
	}

	t.Run("a pull whose stream carries an error of its own", func(t *testing.T) {
		c, d, logs := newTestCalls(t)
		d.on("ImagePull", func(fakeCall) (any, error) {
			return &fakePull{err: &jsonstream.Error{Message: "no matching manifest for linux/amd64 in the manifest list entries"}}, nil
		})
		err := c.PullImage(t.Context(), testSandbox, "image:1", client.ImagePullOptions{})
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Errorf("PullImage returned %v", err)
		}
		if _, answered := causeOf(err); !answered {
			t.Errorf("an error the daemon reported in the stream is taken for no answer: %v", err)
		}
		recs := logs.records(t)
		if len(recs) != 1 || recs[0]["cause"] != "unknown" {
			t.Fatalf("records are %v", recs)
		}
		if _, has := recs[0]["http_status"]; has {
			t.Errorf("the record carries a status: %v", recs[0])
		}
	})

	t.Run("a pull whose stream fails", func(t *testing.T) {
		c, d, logs := newTestCalls(t)
		d.on("ImagePull", func(fakeCall) (any, error) {
			return &fakePull{err: fmt.Errorf("denied: %w", errdefs.ErrPermissionDenied)}, nil
		})
		err := c.PullImage(t.Context(), testSandbox, "image:1", client.ImagePullOptions{})
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || !errdefs.IsPermissionDenied(err) {
			t.Errorf("PullImage returned %v", err)
		}
		recs := logs.records(t)
		if len(recs) != 1 || recs[0]["cause"] != "permission-denied" {
			t.Errorf("records are %v", recs)
		}
	})
}

// TestSubPathRefusalsMapToMountNotAllowed checks that the daemon's refusals of a volume sub-path
// map to ErrMountNotAllowed whatever the status and operation, while other failures and unanswered
// calls stay ErrRuntimeUnavailable.
func TestSubPathRefusalsMapToMountNotAllowed(t *testing.T) {
	texts := []string{
		"Error response from daemon: cannot access path /v/_data/missing: lstat /v/_data/missing: no such file or directory",
		"Error response from daemon: path concatenation escapes the base directory, base: /v/_data, subpath: inlink-abs",
		"Error response from daemon: invalid mount config for type \"volume\": subpath must be a relative path within the volume",
	}
	answers := []struct {
		category error
		status   int
		cause    string
	}{
		{errdefs.ErrInternal, 500, "internal"},
		{errdefs.ErrNotFound, 404, "not-found"},
		{errdefs.ErrInvalidArgument, 400, "invalid-argument"},
	}
	for _, tc := range operationCases() {
		t.Run(string(tc.op), func(t *testing.T) {
			refusals := texts
			switch tc.op {
			case opArchiveStat:
				refusals = nil // a HEAD request: its failures carry no text
			case opPing:
				refusals = nil // the ping endpoint lays no mount
			}
			for _, text := range refusals {
				for _, a := range answers {
					c, d, logs := newTestCalls(t)
					d.fail(tc.method, fmt.Errorf("%s: %w", text, a.category))
					d.answerStatus(tc.method, a.status)
					err := tc.run(t.Context(), c, tc.idFor())
					if !errors.Is(err, sandbox.ErrMountNotAllowed) {
						t.Errorf("%q with status %d does not wrap ErrMountNotAllowed: %v", text, a.status, err)
					}
					if errors.Is(err, sandbox.ErrRuntimeUnavailable) {
						t.Errorf("%q with status %d also wraps ErrRuntimeUnavailable", text, a.status)
					}
					if !errors.Is(err, a.category) {
						t.Errorf("the daemon's error was lost: %v", err)
					}
					recs := logs.records(t)
					if len(recs) != 1 || recs[0]["cause"] != a.cause || recs[0]["http_status"] != float64(a.status) {
						t.Errorf("records are %v", recs)
					}
					if strings.Contains(logs.text(), "cannot access path") || strings.Contains(logs.text(), "escapes the base") ||
						strings.Contains(logs.text(), "subpath must be") {
						t.Errorf("a record carries the error text: %s", logs.text())
					}
				}
			}

			c, d, _ := newTestCalls(t)
			d.fail(tc.method, fmt.Errorf("Error response from daemon: OCI runtime create failed: exec: \"x\": %w", errdefs.ErrInvalidArgument))
			d.answerStatus(tc.method, 400)
			err := tc.run(t.Context(), c, tc.idFor())
			if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || errors.Is(err, sandbox.ErrMountNotAllowed) {
				t.Errorf("a failure without the texts is %v", err)
			}

			c, d, _ = newTestCalls(t)
			d.fail(tc.method, errors.New("transport: cannot access path /x"))
			err = tc.run(t.Context(), c, tc.idFor())
			if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || errors.Is(err, sandbox.ErrMountNotAllowed) {
				t.Errorf("a failure without an answer is %v", err)
			}
		})
	}
}

// TestTheRuntimeRecordsThroughItsLogger checks that the runtime sends its daemon calls through the
// logger it was built with and names containers after its deployment.
func TestTheRuntimeRecordsThroughItsLogger(t *testing.T) {
	logger, logs := newLogCapture()
	d := newFakeDaemon()
	rt := newDockerRuntime(d, "prod", logger)
	if rt.deployment != "prod" || rt.logger != logger {
		t.Fatalf("the runtime holds deployment %q and logger %v", rt.deployment, rt.logger)
	}
	if _, err := rt.calls.ContainerInspect(t.Context(), testSandbox, containerName(rt.deployment, testSandbox)); err != nil {
		t.Fatal(err)
	}
	if recs := logs.records(t); len(recs) != 1 || recs[0]["operation"] != "container-inspect" {
		t.Errorf("records are %v", recs)
	}
	if got := d.received("ContainerInspect"); len(got) != 1 || got[0].Args[0] != "speed-prod-"+testSandbox {
		t.Errorf("the daemon received %v", got)
	}
}

// TestAnUnreachableDaemonRecordsConnection checks that a refused daemon connection is recorded with
// the cause connection and no HTTP status, and wraps ErrRuntimeUnavailable.
func TestAnUnreachableDaemonRecordsConnection(t *testing.T) {
	refuse := func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Net: "unix", Err: syscall.ECONNREFUSED}
	}
	cli, err := client.New(client.WithHost("tcp://127.0.0.1:1"), client.WithDialContext(refuse))
	if err != nil {
		t.Fatal(err)
	}
	logger, logs := newLogCapture()
	c := newCalls(cli, logger)
	_, err = c.ContainerInspect(t.Context(), testSandbox, "name")
	if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
		t.Fatalf("ContainerInspect returned %v", err)
	}
	recs := logs.records(t)
	if len(recs) != 1 || recs[0]["cause"] != "connection" {
		t.Fatalf("records are %v", recs)
	}
	if _, has := recs[0]["http_status"]; has {
		t.Errorf("a failure without an answer carries a status: %v", recs[0])
	}
}

// TestAPingIsRecordedAtDebug checks that a ping writes its one record at debug level whether it
// succeeds, the daemon refuses it or the daemon cannot be reached, since a caller may ping
// periodically, and that a failed ping wraps ErrRuntimeUnavailable.
func TestAPingIsRecordedAtDebug(t *testing.T) {
	refuse := func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Net: "unix", Err: syscall.ECONNREFUSED}
	}
	unreachable, err := client.New(client.WithHost("tcp://127.0.0.1:1"), client.WithDialContext(refuse))
	if err != nil {
		t.Fatal(err)
	}
	refusing := newFakeDaemon()
	refusing.fail("Ping", fmt.Errorf("the daemon is shutting down: %w", errdefs.ErrUnavailable))
	for _, tc := range []struct {
		name, outcome, cause string
		d                    daemon
	}{
		{"a success", "ok", "", newFakeDaemon()},
		{"a refusal", "failed", "unavailable", refusing},
		{"an unreachable daemon", "failed", "connection", unreachable},
	} {
		logger, logs := newLogCapture()
		err := newCalls(tc.d, logger).Ping(t.Context())
		if (err != nil) != (tc.outcome == "failed") || (err != nil && !errors.Is(err, sandbox.ErrRuntimeUnavailable)) {
			t.Errorf("%s: Ping = %v", tc.name, err)
		}
		recs := logs.records(t)
		if len(recs) != 1 || recs[0]["level"] != "DEBUG" || recs[0]["operation"] != "ping" || recs[0]["outcome"] != tc.outcome ||
			(tc.cause != "" && recs[0]["cause"] != tc.cause) {
			t.Errorf("%s: the records are %v", tc.name, recs)
		}
	}
}
