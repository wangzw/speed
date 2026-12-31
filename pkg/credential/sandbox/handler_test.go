package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
)

// handlerRequest encodes q the way the helper program sends it.
func handlerRequest(t *testing.T, q helperwire.Request) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := helperwire.EncodeRequest(&buf, q); err != nil {
		t.Fatalf("encoding the request: %v", err)
	}
	return buf.Bytes()
}

// handlerReply decodes the bytes HandleCall answered.
func handlerReply(t *testing.T, out []byte) helperwire.Reply {
	t.Helper()
	r, err := helperwire.DecodeReply(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("the reply of %d bytes does not decode", len(out))
	}
	return r
}

// handlerReplyDiff names the fields of got that differ from want. It gives
// sizes and never the bytes: a reply carries the tool's standard output.
func handlerReplyDiff(got, want helperwire.Reply) string {
	var diff []string
	if !reflect.DeepEqual(got.Stdout, want.Stdout) {
		diff = append(diff, fmt.Sprintf("Stdout (%d bytes, want %d)", len(got.Stdout), len(want.Stdout)))
	}
	if got.ExitCode != want.ExitCode {
		diff = append(diff, fmt.Sprintf("ExitCode (%d, want %d)", got.ExitCode, want.ExitCode))
	}
	if got.Retry != want.Retry {
		diff = append(diff, fmt.Sprintf("Retry (%t, want %t)", got.Retry, want.Retry))
	}
	return strings.Join(diff, ", ")
}

// handlerRequestDiff names the fields of got that differ from want. It gives
// sizes and never the bytes: a request carries the helper's standard input.
func handlerRequestDiff(got, want delivery.HelperRequest) string {
	var diff []string
	if got.Path != want.Path {
		diff = append(diff, "Path")
	}
	if !reflect.DeepEqual(got.Args, want.Args) {
		diff = append(diff, fmt.Sprintf("Args (%d entries, want %d)", len(got.Args), len(want.Args)))
	}
	if !reflect.DeepEqual(got.Stdin, want.Stdin) {
		diff = append(diff, fmt.Sprintf("Stdin (%d bytes, want %d)", len(got.Stdin), len(want.Stdin)))
	}
	if !reflect.DeepEqual(got.HostKey, want.HostKey) {
		diff = append(diff, fmt.Sprintf("HostKey (%d bytes, want %d)", len(got.HostKey), len(want.HostKey)))
	}
	return strings.Join(diff, ", ")
}

// TestService checks that the handler serves the service name the helper
// channel carries.
func TestService(t *testing.T) {
	p := newTestProduct(t).p
	if got := p.Service(); got != "credential" {
		t.Errorf("Service = %q, want credential", got)
	}
}

// TestHandleCallAnswers checks one round trip: Answer receives the sandbox as
// the environment, the context's tenant and the four request fields, and its
// reply is encoded back unchanged, an exit code other than zero included.
func TestHandleCallAnswers(t *testing.T) {
	for _, exit := range []int{0, 3} {
		r := newTestProduct(t)
		r.helpers.answerFn = func(context.Context, delivery.Environment, delivery.HelperRequest) (delivery.HelperReply, error) {
			return delivery.HelperReply{Stdout: []byte("reply-out"), ExitCode: exit}, nil
		}
		ctx := withTestTenant(t.Context(), "t1")
		out, err := r.p.HandleCall(ctx, "sb-1", handlerRequest(t, helperwire.Request{
			Path:  "/.speed-scratch/helper",
			Args:  []string{"get", "--host", "example.org"},
			Stdin: []byte("request-in"),
		}))
		if err != nil {
			t.Fatalf("exit %d: HandleCall = %v, want nil", exit, err)
		}
		if diff := handlerReplyDiff(handlerReply(t, out), helperwire.Reply{Stdout: []byte("reply-out"), ExitCode: exit}); diff != "" {
			t.Errorf("exit %d: the reply differs in %s", exit, diff)
		}
		calls := r.helpers.answerCalls.all()
		if len(calls) != 1 {
			t.Fatalf("exit %d: Answer was called %d times, want once", exit, len(calls))
		}
		got := calls[0]
		if got.Env != (delivery.Environment{Kind: "sandbox", ID: "sb-1"}) {
			t.Errorf("exit %d: environment = %+v, want sandbox sb-1", exit, got.Env)
		}
		if got.Tenant != "t1" {
			t.Errorf("exit %d: Answer got tenant %q, want t1", exit, got.Tenant)
		}
		if got.Ctx != ctx {
			t.Errorf("exit %d: Answer did not get the caller's context", exit)
		}
		want := delivery.HelperRequest{
			Path:  "/.speed-scratch/helper",
			Args:  []string{"get", "--host", "example.org"},
			Stdin: []byte("request-in"),
		}
		if diff := handlerRequestDiff(got.Request, want); diff != "" {
			t.Errorf("exit %d: the request Answer got differs in %s", exit, diff)
		}
	}
}

// TestHandleCallPassesHostKey checks that the host key reaches Answer when the
// request carries one and is nil when it does not.
func TestHandleCallPassesHostKey(t *testing.T) {
	r := newTestProduct(t)
	ctx := withTestTenant(t.Context(), "t1")
	if _, err := r.p.HandleCall(ctx, "sb-1", handlerRequest(t, helperwire.Request{Path: "/h", HostKey: []byte("host-key")})); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.HandleCall(ctx, "sb-1", handlerRequest(t, helperwire.Request{Path: "/h"})); err != nil {
		t.Fatal(err)
	}
	calls := r.helpers.answerCalls.all()
	if len(calls) != 2 {
		t.Fatalf("Answer was called %d times, want twice", len(calls))
	}
	if string(calls[0].Request.HostKey) != "host-key" {
		t.Errorf("the host key Answer got differs from the request's (%d bytes, want %d)", len(calls[0].Request.HostKey), len("host-key"))
	}
	if calls[1].Request.HostKey != nil {
		t.Errorf("Answer got a host key of %d bytes though the request had none, want nil", len(calls[1].Request.HostKey))
	}
}

// TestHandleCallTakesEnvironmentFromSandbox checks that a request naming
// another environment, kind, sandbox or tenant does not change what Answer is
// asked for.
func TestHandleCallTakesEnvironmentFromSandbox(t *testing.T) {
	r := newTestProduct(t)
	body, err := json.Marshal(map[string]any{
		"path":        "/h",
		"args":        []string{"get"},
		"stdin":       []byte("in"),
		"kind":        "local",
		"id":          "other-sandbox",
		"sandbox_id":  "other-sandbox",
		"sandbox":     "other-sandbox",
		"tenant":      "t2",
		"tenant_id":   "t2",
		"environment": map[string]string{"kind": "local", "id": "other-sandbox"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.HandleCall(withTestTenant(t.Context(), "t1"), "sb-1", body); err != nil {
		t.Fatalf("HandleCall = %v, want nil", err)
	}
	calls := r.helpers.answerCalls.all()
	if len(calls) != 1 {
		t.Fatalf("Answer was called %d times, want once", len(calls))
	}
	if calls[0].Env != (delivery.Environment{Kind: "sandbox", ID: "sb-1"}) || calls[0].Tenant != "t1" {
		t.Errorf("Answer got environment %+v in tenant %q, want sandbox sb-1 in t1", calls[0].Env, calls[0].Tenant)
	}
	if diff := handlerRequestDiff(calls[0].Request, delivery.HelperRequest{Path: "/h", Args: []string{"get"}, Stdin: []byte("in")}); diff != "" {
		t.Errorf("the request Answer got differs in %s", diff)
	}
}

// TestHandleCallRejectsMalformedRequest checks that a body that is not a
// request, has no path or exceeds helperwire.MaxRequest is refused with an
// error that quotes none of the body, without calling Answer. The JSON syntax
// error of a body names the first byte it cannot parse, so the cases with such
// a byte also check that the error leaves the parser's cause out.
func TestHandleCallRejectsMalformedRequest(t *testing.T) {
	const marker = "leak-marker-7f3a"
	cases := []struct {
		name string
		body []byte
		// leaks are what the error must not contain besides marker.
		leaks []string
	}{
		{"empty", nil, nil},
		{"not JSON", []byte(marker), nil},
		{"truncated", []byte(`{"path": "/h", "stdin": "` + marker), nil},
		{"wrong type", []byte(`{"path": 7, "args": "` + marker + `"}`), nil},
		{"no path", []byte(`{"args": ["` + marker + `"]}`), nil},
		{"empty path", []byte(`{"path": "", "stdin": "` + marker + `"}`), nil},
		{"over the limit", []byte(`{"path": "/h", "args": ["` + marker + strings.Repeat("a", helperwire.MaxRequest) + `"]}`), nil},
		{"unparsable byte first", []byte("@" + marker), []string{"'@'", "invalid character"}},
		{"unparsable byte inside", []byte(`{"path": "/h", "stdin": %` + marker + `}`), []string{"'%'", "invalid character"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newTestProduct(t)
			out, err := r.p.HandleCall(withTestTenant(t.Context(), "t1"), "sb-1", c.body)
			if err == nil {
				t.Fatalf("HandleCall answered %d bytes and no error, want an error", len(out))
			}
			if out != nil {
				t.Errorf("HandleCall answered %d bytes with its error, want nothing", len(out))
			}
			if !errors.Is(err, helperwire.ErrMalformed) {
				t.Error("the error does not wrap helperwire.ErrMalformed")
			}
			if !strings.Contains(err.Error(), `"sb-1"`) {
				t.Error("the error does not name the sandbox")
			}
			for _, leak := range append([]string{marker}, c.leaks...) {
				if strings.Contains(err.Error(), leak) {
					t.Errorf("the error contains %q, which comes from the request", leak)
				}
				if strings.Contains(r.logs.String(), leak) {
					t.Errorf("the logs contain %q, which comes from the request", leak)
				}
			}
			if n := r.helpers.answerCalls.count(); n != 0 {
				t.Errorf("Answer was called %d times, want none", n)
			}
		})
	}
}

// TestHandleCallAnswerError checks that an error from Answer comes back as an
// error that still wraps it, names the sandbox and quotes nothing of the
// request.
func TestHandleCallAnswerError(t *testing.T) {
	r := newTestProduct(t)
	r.helpers.answerFn = func(context.Context, delivery.Environment, delivery.HelperRequest) (delivery.HelperReply, error) {
		return delivery.HelperReply{Stdout: []byte("reply-marker"), ExitCode: 4}, errScripted
	}
	out, err := r.p.HandleCall(withTestTenant(t.Context(), "t1"), "sb-1",
		handlerRequest(t, helperwire.Request{Path: "/h", Stdin: []byte("stdin-marker")}))
	if !errors.Is(err, errScripted) {
		t.Fatal("HandleCall did not answer an error wrapping the scripted one")
	}
	if out != nil {
		t.Errorf("HandleCall answered %d bytes with its error, want nothing", len(out))
	}
	if !strings.Contains(err.Error(), `"sb-1"`) {
		t.Error("the error does not name the sandbox")
	}
	for _, leak := range []string{"stdin-marker", "reply-marker"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("the error contains %q, which comes from the request or the reply", leak)
		}
	}
	if n := r.helpers.answerCalls.count(); n != 1 {
		t.Errorf("Answer was called %d times, want once", n)
	}
}

// TestHandleCallReplyTooLarge checks that a reply that does not fit
// helperwire.MaxReply is an error, not a truncated reply.
func TestHandleCallReplyTooLarge(t *testing.T) {
	r := newTestProduct(t)
	r.helpers.answerFn = func(context.Context, delivery.Environment, delivery.HelperRequest) (delivery.HelperReply, error) {
		return delivery.HelperReply{Stdout: bytes.Repeat([]byte("x"), helperwire.MaxReply)}, nil
	}
	out, err := r.p.HandleCall(withTestTenant(t.Context(), "t1"), "sb-1", handlerRequest(t, helperwire.Request{Path: "/h"}))
	if err == nil {
		t.Fatalf("HandleCall answered %d bytes, want an error", len(out))
	}
	if out != nil {
		t.Errorf("HandleCall answered %d bytes with its error, want nothing", len(out))
	}
	if !errors.Is(err, helperwire.ErrMalformed) {
		t.Error("the error does not wrap helperwire.ErrMalformed")
	}
	if strings.Contains(err.Error(), "xxxx") {
		t.Error("the error quotes the tool's output")
	}
}

// TestHandleCallWhileStopping checks that a stopping product answers every
// request, a malformed one included, with a retry reply and does not call
// Answer, and that requests running while the product starts to stop are free
// of races and all answer a retry once the stop is seen.
func TestHandleCallWhileStopping(t *testing.T) {
	t.Run("stopping", func(t *testing.T) {
		r := newTestProduct(t)
		r.p.stopping.Store(true)
		ctx := withTestTenant(t.Context(), "t1")
		for name, body := range map[string][]byte{
			"valid":     handlerRequest(t, helperwire.Request{Path: "/h"}),
			"malformed": []byte("not a request"),
		} {
			out, err := r.p.HandleCall(ctx, "sb-1", body)
			if err != nil {
				t.Fatalf("%s: HandleCall = %v, want nil", name, err)
			}
			if diff := handlerReplyDiff(handlerReply(t, out), helperwire.Reply{Retry: true}); diff != "" {
				t.Errorf("%s: the reply differs from a plain retry in %s", name, diff)
			}
		}
		if n := r.helpers.answerCalls.count(); n != 0 {
			t.Errorf("Answer was called %d times while stopping, want none", n)
		}
	})

	t.Run("concurrent", func(t *testing.T) {
		r := newTestProduct(t)
		const workers, answeredBeforeStop = 8, 4
		var answered atomic.Int64
		reached := make(chan struct{})
		var once sync.Once
		r.helpers.answerFn = func(context.Context, delivery.Environment, delivery.HelperRequest) (delivery.HelperReply, error) {
			if answered.Add(1) >= answeredBeforeStop {
				once.Do(func() { close(reached) })
			}
			return delivery.HelperReply{Stdout: []byte("ok")}, nil
		}
		ctx := withTestTenant(t.Context(), "t1")
		body := handlerRequest(t, helperwire.Request{Path: "/h"})

		var wg sync.WaitGroup
		wg.Go(func() {
			<-reached
			r.p.stopping.Store(true)
		})
		for range workers {
			wg.Go(func() {
				for {
					out, err := r.p.HandleCall(ctx, "sb-1", body)
					if err != nil {
						t.Errorf("HandleCall = %v, want nil", err)
						return
					}
					reply, decodeErr := helperwire.DecodeReply(bytes.NewReader(out))
					if decodeErr != nil {
						t.Errorf("the reply of %d bytes does not decode", len(out))
						return
					}
					if reply.Retry {
						return
					}
				}
			})
		}
		wg.Wait()

		settled := r.helpers.answerCalls.count()
		out, err := r.p.HandleCall(ctx, "sb-1", body)
		if err != nil {
			t.Error("HandleCall after the stop answered an error, want a retry reply")
		} else if !handlerReply(t, out).Retry {
			t.Errorf("HandleCall after the stop answered %d bytes that are not a retry reply", len(out))
		}
		if got := r.helpers.answerCalls.count(); got != settled {
			t.Errorf("Answer was called %d times after the stop, want none", got-settled)
		}
	})
}
