package local

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
)

// helperSockLog is a log destination safe for concurrent use.
type helperSockLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *helperSockLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *helperSockLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// helperSockCaptureLog makes c log into the returned destination. Call it
// before the carrier opens a socket.
func helperSockCaptureLog(c *carrier) *helperSockLog {
	out := &helperSockLog{}
	c.logger = slog.New(slog.NewTextHandler(out, nil))
	return out
}

// helperSockSetup builds a carrier configured with a short socket directory.
func helperSockSetup(t *testing.T, e engine) (tc *testCarrier, dir string) {
	t.Helper()
	dir = shortSocketDir(t)
	return newTestCarrier(t, e, testCarrierOptions{socketDir: dir}), dir
}

// helperSockStart opens the helper socket of environment id of the tenant ctx
// carries and removes it when the test ends. It returns the socket's path and
// its remove function.
func helperSockStart(t *testing.T, c *carrier, ctx context.Context, id string) (string, func(context.Context) error) {
	t.Helper()
	key, err := keyOf(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	path, remove, err := c.helperSockOpen(key)
	if err != nil {
		t.Fatalf("opening the helper socket of %s: %v", id, err)
	}
	t.Cleanup(func() {
		removeCtx, cancel := context.WithTimeout(context.Background(), coretest.Scale(10*time.Second))
		defer cancel()
		if removeErr := remove(removeCtx); removeErr != nil {
			t.Errorf("removing the helper socket of %s: %v", id, removeErr)
		}
	})
	return path, remove
}

// helperSockHold holds environment id of the tenant ctx carries open, with the
// helper socket at path.
func helperSockHold(t *testing.T, c *carrier, ctx context.Context, id, path string) {
	t.Helper()
	hold(t, c, ctx, id, t.TempDir(), false)
	key, err := keyOf(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	st := c.envs[key]
	st.helperSocket = path
	c.envs[key] = st
	c.mu.Unlock()
}

// helperSockPayload encodes req as a client writes it.
func helperSockPayload(t *testing.T, req helperwire.Request) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := helperwire.EncodeRequest(&buf, req); err != nil {
		t.Fatalf("encoding the request: %v", err)
	}
	return buf.Bytes()
}

// helperSockRoundTrip writes payload to conn and reads until the server closes
// it, returning everything it wrote.
func helperSockRoundTrip(conn net.Conn, payload []byte) ([]byte, error) {
	if err := conn.SetDeadline(time.Now().Add(coretest.Scale(10 * time.Second))); err != nil {
		return nil, err
	}
	if _, err := conn.Write(payload); err != nil {
		return nil, fmt.Errorf("writing the request: %w", err)
	}
	raw, err := io.ReadAll(conn)
	if err != nil {
		return nil, fmt.Errorf("reading the reply: %w", err)
	}
	return raw, nil
}

// helperSockExchange connects to the socket at path, writes payload and reads
// until the server closes the connection. It is safe to call from a goroutine.
func helperSockExchange(path string, payload []byte) ([]byte, error) {
	conn, err := net.Dial("unix", path)
	if err != nil {
		return nil, fmt.Errorf("connecting to the helper socket: %w", err)
	}
	defer func() { _ = conn.Close() }()
	return helperSockRoundTrip(conn, payload)
}

// helperSockDecode decodes the reply raw holds and fails the case when it
// holds none.
func helperSockDecode(t *testing.T, raw []byte) helperwire.Reply {
	t.Helper()
	if len(raw) == 0 {
		t.Fatal("the connection was closed without a reply")
	}
	reply, err := helperwire.DecodeReply(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decoding the reply: %v", err)
	}
	return reply
}

// helperSockUnreachable reports whether nothing accepts connections at path.
func helperSockUnreachable(path string) bool {
	conn, err := net.Dial("unix", path)
	if err != nil {
		return true
	}
	_ = conn.Close()
	return false
}

// helperSockGone reports whether path no longer exists.
func helperSockGone(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// helperSockSignal closes ch the first time it is called.
func helperSockSignal(ch chan struct{}) func() {
	var once sync.Once
	return func() { once.Do(func() { close(ch) }) }
}

// helperSockAwait waits until ch is closed, failing the case after a scaled
// bound.
func helperSockAwait(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatalf("timed out waiting until %s", what)
	}
}

// helperSockResult is what an exchange running on its own goroutine returned.
type helperSockResult struct {
	raw []byte
	err error
}

// helperSockGo runs an exchange on a goroutine and returns the channel its
// result arrives on.
func helperSockGo(path string, payload []byte) <-chan helperSockResult {
	out := make(chan helperSockResult, 1)
	go func() {
		raw, err := helperSockExchange(path, payload)
		out <- helperSockResult{raw, err}
	}()
	return out
}

// helperSockCollect waits for the result of an exchange started by helperSockGo.
func helperSockCollect(t *testing.T, what string, out <-chan helperSockResult) []byte {
	t.Helper()
	select {
	case res := <-out:
		if res.err != nil {
			t.Fatalf("%s: %v", what, res.err)
		}
		return res.raw
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatalf("timed out waiting for %s", what)
		return nil
	}
}

// TestHelperSocketPerEnvironment checks that each environment gets its own
// socket in socket-dir under a random name short enough to leave the names
// the signing sockets use alone, that a carrier with no socket-dir makes
// none, and that an address over the platform's limit is refused.
func TestHelperSocketPerEnvironment(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc, dir := helperSockSetup(t, e)
		one := tc.database.enter(t, "ten-one")
		two := tc.database.enter(t, "ten-two")
		pattern := regexp.MustCompile(`^[0-9a-f]{16}\.sock$`)
		seen := map[string]bool{}
		for _, c := range []struct {
			ctx context.Context
			id  string
		}{{one, "env-a"}, {one, "env-b"}, {two, "env-a"}} {
			path, _ := helperSockStart(t, tc.carrier, c.ctx, c.id)
			name := filepath.Base(path)
			if filepath.Dir(path) != dir {
				t.Errorf("the socket of %s/%s is at %q, want it in %q", tenantIn(c.ctx), c.id, path, dir)
			}
			if !pattern.MatchString(name) {
				t.Errorf("the socket name %q does not match %s", name, pattern)
			}
			if len(name) > socketNameLen || len(name) == 24 {
				t.Errorf("the socket name %q has %d characters, want at most %d and not the 24 of a signing socket's name",
					name, len(name), socketNameLen)
			}
			if len(path) > maxSocketPath {
				t.Errorf("the socket path %q takes %d bytes, over the limit of %d", path, len(path), maxSocketPath)
			}
			if seen[path] {
				t.Errorf("the socket %q was handed out twice", path)
			}
			seen[path] = true
			info, err := os.Lstat(path)
			if err != nil || info.Mode().Type() != fs.ModeSocket {
				t.Errorf("Lstat(%q) = %v, %v, want a socket", path, info, err)
			}
			dial(t, path)
		}
	})

	t.Run("without socket-dir", func(t *testing.T) {
		c := newCarrier(deps{Config: config{host: testHost}})
		path, remove, err := c.helperSockOpen(envKey{tenant: "ten-one", id: "env"})
		if path != "" || err != nil {
			t.Fatalf("helperSockOpen = %q, %v, want an empty path and no error", path, err)
		}
		if err = remove(t.Context()); err != nil {
			t.Errorf("remove = %v, want nil", err)
		}
	})

	t.Run("address too long", func(t *testing.T) {
		c := newCarrier(deps{Config: config{host: testHost, socketDir: "/" + strings.Repeat("d", maxSocketPath)}})
		path, _, err := c.helperSockOpen(envKey{tenant: "ten-one", id: "env"})
		if err == nil || path != "" {
			t.Fatalf("helperSockOpen = %q, %v, want an error", path, err)
		}
		if !strings.Contains(err.Error(), fmt.Sprint(maxSocketPath)) {
			t.Errorf("the error %q does not name the limit %d", err, maxSocketPath)
		}
	})

	t.Run("directory missing", func(t *testing.T) {
		c := newCarrier(deps{Config: config{host: testHost, socketDir: filepath.Join(shortSocketDir(t), "absent")}})
		if path, _, err := c.helperSockOpen(envKey{tenant: "ten-one", id: "env"}); err == nil {
			t.Errorf("helperSockOpen = %q, nil, want an error", path)
		}
	})
}

// TestHelperChannelEncodesUnix checks that the channel of an open environment
// decodes to a unix channel at the helper socket's path.
func TestHelperChannelEncodesUnix(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc, _ := helperSockSetup(t, e)
		ctx := tc.database.enter(t, "ten-one")
		path, _ := helperSockStart(t, tc.carrier, ctx, "env")
		helperSockHold(t, tc.carrier, ctx, "env", path)

		raw, err := tc.HelperChannel(ctx, "env")
		if err != nil {
			t.Fatalf("HelperChannel: %v", err)
		}
		got, err := helperwire.DecodeChannel(raw)
		if err != nil {
			t.Fatalf("decoding the channel %q: %v", raw, err)
		}
		if want := (helperwire.Channel{Kind: "unix", Path: path}); got != want {
			t.Errorf("channel = %+v, want %+v", got, want)
		}
	})
}

// TestHelperChannelStates checks the answers for an environment that is not
// open, that has no record, that is closing, and for a carrier with no
// socket-dir or a call with no tenant.
func TestHelperChannelStates(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc, _ := helperSockSetup(t, e)
		ctx := tc.database.enter(t, "ten-one")
		tc.database.insertEnvironment(t, environmentRow{TenantID: "ten-one", ID: "idle", Root: "/r", Host: testHost, OpenedAt: 1})
		tc.database.insertEnvironment(t, environmentRow{TenantID: "ten-one", ID: "closing", Root: "/r", Host: testHost, OpenedAt: 2})
		hold(t, tc.carrier, ctx, "closing", t.TempDir(), true)

		for _, c := range []struct {
			id   string
			want error
		}{
			{"idle", delivery.ErrNotRunning},
			{"closing", delivery.ErrNotRunning},
			{"absent", delivery.ErrGone},
		} {
			if _, err := tc.HelperChannel(ctx, c.id); !errors.Is(err, c.want) {
				t.Errorf("HelperChannel(%s) = %v, want %v", c.id, err, c.want)
			}
		}

		_, err := tc.HelperChannel(t.Context(), "idle")
		if err == nil {
			t.Error("HelperChannel without a tenant succeeded")
		}
		for _, sentinel := range deliverySentinels {
			if errors.Is(err, sentinel) {
				t.Errorf("HelperChannel without a tenant = %v, which wraps %v", err, sentinel)
			}
		}

		bare := newTestCarrierOn(t, tc.database, testCarrierOptions{})
		hold(t, bare.carrier, ctx, "open", t.TempDir(), false)
		if _, err = bare.HelperChannel(ctx, "open"); !errors.Is(err, delivery.ErrUnsupported) {
			t.Errorf("HelperChannel without socket-dir = %v, want ErrUnsupported", err)
		}
	})
}

// TestHelperRequestForwarded checks that a request reaches Helpers.Answer with
// the environment of the socket, the tenant in the context and the request's
// fields as sent, and that the answer is written back as given.
func TestHelperRequestForwarded(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc, _ := helperSockSetup(t, e)
		ctx := tc.database.enter(t, "ten-one")
		tc.helpers.AnswerFunc = func(context.Context, delivery.Environment, delivery.HelperRequest) (delivery.HelperReply, error) {
			return delivery.HelperReply{Stdout: []byte("out\n"), ExitCode: 3}, nil
		}
		path, _ := helperSockStart(t, tc.carrier, ctx, "env")

		sent := helperwire.Request{
			Path:    "/home/app/bin/helper",
			Args:    []string{"get", "--flag"},
			Stdin:   []byte("host=example.com\n"),
			HostKey: []byte("host-key"),
		}
		raw, err := helperSockExchange(path, helperSockPayload(t, sent))
		if err != nil {
			t.Fatal(err)
		}
		if reply := helperSockDecode(t, raw); string(reply.Stdout) != "out\n" || reply.ExitCode != 3 || reply.Retry {
			t.Errorf("reply = %+v, want stdout %q, exit code 3 and no retry", reply, "out\n")
		}
		calls := tc.helpers.Calls()
		if len(calls) != 1 {
			t.Fatalf("Answer was called %d times, want once", len(calls))
		}
		got := calls[0]
		if want := (delivery.Environment{Kind: "local", ID: "env"}); got.Env != want {
			t.Errorf("Answer received the environment %+v, want %+v", got.Env, want)
		}
		if got.Tenant != "ten-one" {
			t.Errorf("Answer received the tenant %q, want ten-one", got.Tenant)
		}
		if r := got.Request; r.Path != sent.Path || !slices.Equal(r.Args, sent.Args) ||
			!bytes.Equal(r.Stdin, sent.Stdin) || !bytes.Equal(r.HostKey, sent.HostKey) {
			t.Errorf("Answer received the request %+v, want %+v", r, sent)
		}
	})
}

// TestHelperTenantFromSocket checks that two environments with one identifier
// in two tenants each answer in their own tenant, whatever the request names.
func TestHelperTenantFromSocket(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc, _ := helperSockSetup(t, e)
		one := tc.database.enter(t, "ten-one")
		two := tc.database.enter(t, "ten-two")
		tc.helpers.AnswerFunc = func(ctx context.Context, _ delivery.Environment, _ delivery.HelperRequest) (delivery.HelperReply, error) {
			return delivery.HelperReply{Stdout: []byte(tenantIn(ctx))}, nil
		}
		pathOne, _ := helperSockStart(t, tc.carrier, one, "env")
		pathTwo, _ := helperSockStart(t, tc.carrier, two, "env")

		for _, c := range []struct{ path, want string }{{pathOne, "ten-one"}, {pathTwo, "ten-two"}, {pathOne, "ten-one"}} {
			// The request names the other tenant and another environment; neither is read.
			req := helperwire.Request{Path: "/p", Args: []string{"tenant=ten-two", "env=other"}, Stdin: []byte("ten-two/other")}
			raw, err := helperSockExchange(c.path, helperSockPayload(t, req))
			if err != nil {
				t.Fatal(err)
			}
			if got := string(helperSockDecode(t, raw).Stdout); got != c.want {
				t.Errorf("the socket %s answered in tenant %q, want %q", filepath.Base(c.path), got, c.want)
			}
		}
		for _, call := range tc.helpers.Calls() {
			if call.Env != (delivery.Environment{Kind: "local", ID: "env"}) {
				t.Errorf("Answer received the environment %+v, want local/env", call.Env)
			}
		}
	})
}

// TestHelperDisabledTenantStillAnswered checks that a disabled tenant's
// environment is handed to Answer as usual.
func TestHelperDisabledTenantStillAnswered(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc, _ := helperSockSetup(t, e)
		off := tc.database.enterDisabled(t, "ten-off")
		tc.helpers.AnswerFunc = func(context.Context, delivery.Environment, delivery.HelperRequest) (delivery.HelperReply, error) {
			return delivery.HelperReply{Stdout: []byte("answered")}, nil
		}
		path, _ := helperSockStart(t, tc.carrier, off, "env")

		raw, err := helperSockExchange(path, helperSockPayload(t, helperwire.Request{Path: "/p"}))
		if err != nil {
			t.Fatal(err)
		}
		if got := string(helperSockDecode(t, raw).Stdout); got != "answered" {
			t.Errorf("the reply carries %q, want %q", got, "answered")
		}
		if calls := tc.helpers.Calls(); len(calls) != 1 || calls[0].Tenant != "ten-off" {
			t.Errorf("Answer calls = %+v, want one in tenant ten-off", calls)
		}
	})
}

// TestHelperAnswerErrorClosesWithoutReply checks that a failing Answer closes
// the connection with no reply and logs a warning naming the environment but
// not the request.
func TestHelperAnswerErrorClosesWithoutReply(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc, _ := helperSockSetup(t, e)
		logged := helperSockCaptureLog(tc.carrier)
		ctx := tc.database.enter(t, "ten-one")
		tc.helpers.AnswerFunc = func(context.Context, delivery.Environment, delivery.HelperRequest) (delivery.HelperReply, error) {
			return delivery.HelperReply{}, errors.New("no plan for this environment")
		}
		path, _ := helperSockStart(t, tc.carrier, ctx, "env-x")

		raw, err := helperSockExchange(path, helperSockPayload(t, helperwire.Request{
			Path: "/p", Args: []string{"arg-marker"}, Stdin: []byte("stdin-marker"),
		}))
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) != 0 {
			t.Errorf("the connection carried the reply %q, want none", raw)
		}
		if calls := tc.helpers.Calls(); len(calls) != 1 {
			t.Errorf("Answer was called %d times, want once", len(calls))
		}
		out := logged.String()
		for _, want := range []string{"level=WARN", "environment_id=env-x", "no plan for this environment"} {
			if !strings.Contains(out, want) {
				t.Errorf("the log %q does not contain %q", out, want)
			}
		}
		for _, secret := range []string{"arg-marker", "stdin-marker"} {
			if strings.Contains(out, secret) {
				t.Errorf("the log %q contains the request's %q", out, secret)
			}
		}
	})
}

// TestHelperAnswerNotFoundClosesWithoutReply checks that an Answer that reports
// no helper item in the plan, as it does once a plan without the item has been
// applied, closes the connection with no reply like any other Answer error.
func TestHelperAnswerNotFoundClosesWithoutReply(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc, _ := helperSockSetup(t, e)
		helperSockCaptureLog(tc.carrier)
		ctx := tc.database.enter(t, "ten-one")
		tc.helpers.AnswerFunc = func(context.Context, delivery.Environment, delivery.HelperRequest) (delivery.HelperReply, error) {
			return delivery.HelperReply{}, fmt.Errorf("the plan has no such helper: %w", delivery.ErrNotFound)
		}
		path, _ := helperSockStart(t, tc.carrier, ctx, "env-x")

		raw, err := helperSockExchange(path, helperSockPayload(t, helperwire.Request{Path: "/p"}))
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) != 0 {
			t.Errorf("the connection carried the reply %q, want none", raw)
		}
		if calls := tc.helpers.Calls(); len(calls) != 1 {
			t.Errorf("Answer was called %d times, want once", len(calls))
		}
	})
}

// TestHelperFailureUnderACancelledAnswerIsLoggedAtDebug checks that a tenant
// that cannot be entered and an Answer that fails because the socket's answer
// context was cancelled, by a removal that abandons the answers or, past the
// stop check, by Stop, close the connection with no reply and a Debug line,
// while a passed deadline, a failing dependency and a cancellation error under
// a live context are still logged as a Warn.
func TestHelperFailureUnderACancelledAnswerIsLoggedAtDebug(t *testing.T) {
	stages := map[string]string{
		"entering the tenant": "helper socket cannot enter the tenant",
		"answering":           "helper socket answer failed",
	}
	runs := []struct {
		name  string
		level string
		// enterOnly marks a run the answering stage does not log: Stop makes a
		// failed Answer a retry.
		enterOnly bool
		// fail answers the stage's failure under ctx, ending s's context first
		// where the run says so.
		fail func(t *testing.T, s *helperSockServer) func(ctx context.Context) error
	}{
		{"a removal that abandons the answers", "DEBUG", false, func(t *testing.T, s *helperSockServer) func(context.Context) error {
			return func(ctx context.Context) error {
				expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
				defer stop()
				_ = s.abandon(expired)
				return ctx.Err()
			}
		}},
		{"a stop that cancels the answer context", "DEBUG", true, func(t *testing.T, s *helperSockServer) func(context.Context) error {
			return func(ctx context.Context) error {
				if err := s.c.shutdown.stop(context.Background()); err != nil {
					t.Errorf("stop = %v", err)
				}
				return ctx.Err()
			}
		}},
		{"a passed deadline", "WARN", false, func(t *testing.T, s *helperSockServer) func(context.Context) error {
			expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
			t.Cleanup(stop)
			s.ctx = expired
			return func(ctx context.Context) error { return ctx.Err() }
		}},
		{"a failing dependency", "WARN", false, func(*testing.T, *helperSockServer) func(context.Context) error {
			return func(context.Context) error { return errors.New("the dependency is down") }
		}},
		{"a cancellation error under a live context", "WARN", false, func(*testing.T, *helperSockServer) func(context.Context) error {
			return func(context.Context) error { return fmt.Errorf("a call: %w", context.Canceled) }
		}},
	}
	for stage, msg := range stages {
		for _, run := range runs {
			if run.enterOnly && stage != "entering the tenant" {
				continue
			}
			t.Run(stage+"/"+run.name, func(t *testing.T) {
				var logged helperSockLog
				roster := &enterCatalog{enter: func(context.Context) error { return nil }}
				helpers := &fakeHelpers{}
				c := newCarrier(deps{
					Catalog: roster,
					Helpers: helpers,
					Logger:  slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})),
				})
				ctx, cancel := context.WithCancel(c.shutdown.answerContext())
				t.Cleanup(cancel)
				s := &helperSockServer{c: c, key: envKey{tenant: "ten-one", id: "env-x"}, ctx: ctx, cancel: cancel, conns: map[net.Conn]struct{}{}}
				fail := run.fail(t, s)
				if stage == "entering the tenant" {
					roster.enter = fail
				} else {
					helpers.AnswerFunc = func(ctx context.Context, _ delivery.Environment, _ delivery.HelperRequest) (delivery.HelperReply, error) {
						return delivery.HelperReply{}, fail(ctx)
					}
				}
				if reply, ok := s.answer(helperwire.Request{Path: "/p"}); ok || !reflect.DeepEqual(reply, helperwire.Reply{}) {
					t.Errorf("the answer is %+v, %t, want no reply", reply, ok)
				}
				lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
				if len(lines) != 1 || !strings.Contains(lines[0], "level="+run.level) || !strings.Contains(lines[0], msg) {
					t.Errorf("the log is %q, want one %s line saying %q", lines, run.level, msg)
				}
			})
		}
	}
}

// TestHelperMalformedRequestClosed checks that a request that cannot be
// decoded, and one for a tenant that cannot be entered, close the connection
// with no reply and never reach Answer.
func TestHelperMalformedRequestClosed(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc, _ := helperSockSetup(t, e)
		helperSockCaptureLog(tc.carrier)
		ctx := tc.database.enter(t, "ten-one")
		path, _ := helperSockStart(t, tc.carrier, ctx, "env")

		for name, payload := range map[string][]byte{
			"not json":     []byte("not json"),
			"wrong type":   []byte(`{"path": 5}`),
			"missing path": []byte(`{"args": ["a"]}`),
		} {
			raw, err := helperSockExchange(path, payload)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if len(raw) != 0 {
				t.Errorf("%s: the connection carried the reply %q, want none", name, raw)
			}
		}

		unknown, _, err := tc.helperSockOpen(envKey{tenant: "ten-unregistered", id: "env"})
		if err != nil {
			t.Fatalf("opening the helper socket of an unregistered tenant: %v", err)
		}
		raw, err := helperSockExchange(unknown, helperSockPayload(t, helperwire.Request{Path: "/p"}))
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) != 0 {
			t.Errorf("an unregistered tenant's connection carried the reply %q, want none", raw)
		}
		if calls := tc.helpers.Calls(); len(calls) != 0 {
			t.Errorf("Answer received %d calls, want none", len(calls))
		}
	})
}

// TestHelperRetryWhileStopping checks that once the carrier is stopping, a
// request read afterwards and an Answer that fails answer Retry, that Stop
// waits for the call in flight, and that afterwards nothing connects, the file
// is gone and no new socket can be opened.
func TestHelperRetryWhileStopping(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc, dir := helperSockSetup(t, e)
		helperSockCaptureLog(tc.carrier)
		ctx := tc.database.enter(t, "ten-one")
		answering := make(chan struct{})
		signal := helperSockSignal(answering)
		release := make(chan struct{})
		tc.helpers.AnswerFunc = func(context.Context, delivery.Environment, delivery.HelperRequest) (delivery.HelperReply, error) {
			signal()
			<-release
			return delivery.HelperReply{}, errors.New("the platform is shutting down")
		}
		path, _ := helperSockStart(t, tc.carrier, ctx, "env")

		inFlight := helperSockGo(path, helperSockPayload(t, helperwire.Request{Path: "/p"}))
		helperSockAwait(t, "Answer is running", answering)
		idle, err := net.Dial("unix", path)
		if err != nil {
			t.Fatalf("connecting: %v", err)
		}
		t.Cleanup(func() { _ = idle.Close() })
		waitUntil(t, "both connections are tracked", func() bool {
			tc.shutdown.mu.Lock()
			defer tc.shutdown.mu.Unlock()
			return len(tc.shutdown.conns) == 2
		})

		stopCtx, cancel := context.WithTimeout(context.Background(), coretest.Scale(30*time.Second))
		defer cancel()
		stopped := make(chan error, 1)
		go func() { stopped <- tc.stop(stopCtx) }()
		waitUntil(t, "the stop has begun", tc.shutdown.stopping)

		raw, err := helperSockRoundTrip(idle, helperSockPayload(t, helperwire.Request{Path: "/late"}))
		if err != nil {
			t.Fatal(err)
		}
		if reply := helperSockDecode(t, raw); !reply.Retry {
			t.Errorf("a request read while stopping got %+v, want Retry", reply)
		}
		select {
		case err = <-stopped:
			t.Fatalf("Stop returned %v while a call was in flight", err)
		default:
		}

		close(release)
		if reply := helperSockDecode(t, helperSockCollect(t, "the call in flight", inFlight)); !reply.Retry {
			t.Errorf("an Answer that failed while stopping got %+v, want Retry", reply)
		}
		select {
		case err = <-stopped:
			if err != nil {
				t.Errorf("Stop = %v, want nil", err)
			}
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Fatal("Stop did not return after the call ended")
		}
		if calls := tc.helpers.Calls(); len(calls) != 1 {
			t.Errorf("Answer was called %d times, want once: the late request must not reach it", len(calls))
		}
		if !helperSockUnreachable(path) {
			t.Error("the helper socket is reachable after Stop")
		}
		if !helperSockGone(path) {
			t.Error("the helper socket file is still there after Stop")
		}
		key := envKey{tenant: "ten-one", id: "other"}
		if opened, _, openErr := tc.helperSockOpen(key); !errors.Is(openErr, errStopped) {
			t.Errorf("helperSockOpen after Stop = %q, %v, want errStopped", opened, openErr)
		}
		if entries, readErr := os.ReadDir(dir); readErr != nil || len(entries) != 0 {
			t.Errorf("the socket directory holds %v after Stop (%v), want it empty", entries, readErr)
		}
	})
}

// TestHelperSocketRemoval checks that removing a socket deletes its file and
// stops accepting, waits for a call in flight, gives up with the context and
// cancels that call, and can be repeated.
func TestHelperSocketRemoval(t *testing.T) {
	t.Run("deletes the file and repeats", func(t *testing.T) {
		forEachEngine(t, func(t *testing.T, e engine) {
			tc, _ := helperSockSetup(t, e)
			ctx := tc.database.enter(t, "ten-one")
			path, remove := helperSockStart(t, tc.carrier, ctx, "env")
			dial(t, path)
			for i := range 2 {
				if err := remove(t.Context()); err != nil {
					t.Fatalf("remove #%d = %v, want nil", i+1, err)
				}
				if !helperSockGone(path) {
					t.Errorf("the socket file is still there after remove #%d", i+1)
				}
				if !helperSockUnreachable(path) {
					t.Errorf("the socket is reachable after remove #%d", i+1)
				}
			}
			tc.shutdown.mu.Lock()
			registered := len(tc.shutdown.listeners)
			tc.shutdown.mu.Unlock()
			if registered != 0 {
				t.Errorf("%d listeners are still registered with the stop framework after remove", registered)
			}
		})
	})

	t.Run("waits for a call in flight", func(t *testing.T) {
		forEachEngine(t, func(t *testing.T, e engine) {
			tc, _ := helperSockSetup(t, e)
			ctx := tc.database.enter(t, "ten-one")
			answering := make(chan struct{})
			signal := helperSockSignal(answering)
			release := make(chan struct{})
			tc.helpers.AnswerFunc = func(context.Context, delivery.Environment, delivery.HelperRequest) (delivery.HelperReply, error) {
				signal()
				<-release
				return delivery.HelperReply{Stdout: []byte("late")}, nil
			}
			path, remove := helperSockStart(t, tc.carrier, ctx, "env")
			inFlight := helperSockGo(path, helperSockPayload(t, helperwire.Request{Path: "/p"}))
			helperSockAwait(t, "Answer is running", answering)

			removed := make(chan error, 1)
			go func() { removed <- remove(context.Background()) }()
			waitUntil(t, "the listener is closed", func() bool { return helperSockUnreachable(path) })
			select {
			case err := <-removed:
				t.Fatalf("remove returned %v while a call was in flight", err)
			default:
			}
			close(release)
			select {
			case err := <-removed:
				if err != nil {
					t.Errorf("remove = %v, want nil", err)
				}
			case <-time.After(coretest.Scale(10 * time.Second)):
				t.Fatal("remove did not return after the call ended")
			}
			if got := string(helperSockDecode(t, helperSockCollect(t, "the call in flight", inFlight)).Stdout); got != "late" {
				t.Errorf("the call in flight got %q, want %q", got, "late")
			}
			if !helperSockGone(path) {
				t.Error("the socket file is still there after remove")
			}
		})
	})

	t.Run("gives up with the context", func(t *testing.T) {
		forEachEngine(t, func(t *testing.T, e engine) {
			tc, _ := helperSockSetup(t, e)
			helperSockCaptureLog(tc.carrier)
			ctx := tc.database.enter(t, "ten-one")
			answering := make(chan struct{})
			signal := helperSockSignal(answering)
			answered := make(chan error, 1)
			tc.helpers.AnswerFunc = func(ctx context.Context, _ delivery.Environment, _ delivery.HelperRequest) (delivery.HelperReply, error) {
				signal()
				<-ctx.Done()
				answered <- ctx.Err()
				return delivery.HelperReply{}, ctx.Err()
			}
			path, remove := helperSockStart(t, tc.carrier, ctx, "env")
			inFlight := helperSockGo(path, helperSockPayload(t, helperwire.Request{Path: "/p"}))
			helperSockAwait(t, "Answer is running", answering)

			ended, cancel := context.WithCancel(t.Context())
			cancel()
			if err := remove(ended); !errors.Is(err, context.Canceled) {
				t.Errorf("remove with an ended context = %v, want context.Canceled", err)
			}
			select {
			case err := <-answered:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("the call in flight saw %v, want its context canceled", err)
				}
			case <-time.After(coretest.Scale(10 * time.Second)):
				t.Fatal("the call in flight was not canceled")
			}
			if raw := helperSockCollect(t, "the call in flight", inFlight); len(raw) != 0 {
				t.Errorf("the abandoned connection carried the reply %q, want none", raw)
			}
			if !helperSockGone(path) {
				t.Error("the socket file is still there after remove gave up")
			}
			if err := tc.shutdown.stop(t.Context()); err != nil {
				t.Errorf("Stop after an abandoned removal = %v, want nil", err)
			}
		})
	})
}

// TestHelperConcurrentRequests checks that many connections on two sockets
// each get their own answer, in their own tenant.
func TestHelperConcurrentRequests(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc, _ := helperSockSetup(t, e)
		one := tc.database.enter(t, "ten-one")
		two := tc.database.enter(t, "ten-two")
		tc.helpers.AnswerFunc = func(ctx context.Context, _ delivery.Environment, r delivery.HelperRequest) (delivery.HelperReply, error) {
			time.Sleep(time.Millisecond)
			return delivery.HelperReply{Stdout: append([]byte(tenantIn(ctx)+"|"), r.Stdin...), ExitCode: len(r.Args)}, nil
		}
		sockets := map[string]string{}
		sockets["ten-one"], _ = helperSockStart(t, tc.carrier, one, "env")
		sockets["ten-two"], _ = helperSockStart(t, tc.carrier, two, "env")

		const perSocket = 16
		type outcome struct {
			tenant string
			n      int
			res    helperSockResult
		}
		outcomes := make(chan outcome, 2*perSocket)
		for tenantName, path := range sockets {
			for n := range perSocket {
				payload := helperSockPayload(t, helperwire.Request{
					Path:  "/p",
					Args:  make([]string, n),
					Stdin: fmt.Appendf(nil, "%s-%d", tenantName, n),
				})
				go func() {
					raw, err := helperSockExchange(path, payload)
					outcomes <- outcome{tenantName, n, helperSockResult{raw, err}}
				}()
			}
		}
		for range 2 * perSocket {
			select {
			case o := <-outcomes:
				if o.res.err != nil {
					t.Errorf("request %s-%d: %v", o.tenant, o.n, o.res.err)
					continue
				}
				reply, err := helperwire.DecodeReply(bytes.NewReader(o.res.raw))
				if err != nil {
					t.Errorf("request %s-%d: decoding the reply: %v", o.tenant, o.n, err)
					continue
				}
				if want := fmt.Sprintf("%s|%s-%d", o.tenant, o.tenant, o.n); string(reply.Stdout) != want || reply.ExitCode != o.n {
					t.Errorf("request %s-%d got %q and exit code %d, want %q and %d",
						o.tenant, o.n, reply.Stdout, reply.ExitCode, want, o.n)
				}
			case <-time.After(coretest.Scale(20 * time.Second)):
				t.Fatal("timed out waiting for the concurrent requests")
			}
		}
		if calls := tc.helpers.Calls(); len(calls) != 2*perSocket {
			t.Errorf("Answer was called %d times, want %d", len(calls), 2*perSocket)
		}
	})
}
