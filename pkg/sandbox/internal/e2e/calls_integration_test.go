//go:build integration

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
)

const (
	// callsExitNoHandler and callsExitNoServer are call's exit codes for a service no handler
	// takes and for a request nothing takes.
	callsExitNoHandler = 68
	callsExitNoServer  = 69

	callsTenant      = "acme"
	callsOtherTenant = "globex"

	// callsRestartLease is the lease-duration of the restart case, long enough that waiting for
	// the closed registry's mark to expire cannot pass for a recovery.
	callsRestartLease = 10 * time.Minute
	// callsRestartWithin is how long after the second registry opens the restart case waits for an
	// answer: thirty reconcile intervals.
	callsRestartWithin = 30 * journeyReconcileInterval
)

// callsDeclaration returns the bed's declaration under key with Calls set.
func callsDeclaration(bed *journeyBed, key string) sandbox.Declaration {
	d := bed.declaration(key)
	d.Calls = true
	return d
}

// callsEcho sends body to the echo service from the sandbox and returns the decoded answer; it
// fails the test unless call exits with 0.
func callsEcho(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string, body []byte) journeyEchoAnswer {
	t.Helper()
	got := journeyCall(t, ctx, s, sandboxID, journeyEchoService, body)
	if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 0 {
		t.Fatalf("call %s in the sandbox %s finished with reason %q and exit code %d, want %q and 0; standard error: %q",
			journeyEchoService, sandboxID, got.Command.Reason, got.Command.ExitCode, sandbox.ReasonExited, got.Stderr)
	}
	return callsDecode(t, got.Stdout)
}

func callsDecode(t *testing.T, stdout string) journeyEchoAnswer {
	t.Helper()
	var answer journeyEchoAnswer
	if err := json.Unmarshal([]byte(stdout), &answer); err != nil {
		t.Fatalf("decoding the answer %q: %v", stdout, err)
	}
	return answer
}

// TestCallsCarrySandboxID checks that a request sent from a sandbox reaches the handler with that
// sandbox's identifier and tenant, whatever the request says.
func TestCallsCarrySandboxID(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		bed.Echo = true
		reg := bed.open(t)
		ctxA := journeyTenant(t, reg, callsTenant)
		ctxB := journeyTenant(t, reg, callsOtherTenant)
		a := journeyCreate(t, ctxA, reg.Sandboxes, callsDeclaration(bed, "calls-a"))
		b := journeyCreate(t, ctxB, reg.Sandboxes, callsDeclaration(bed, "calls-b"))
		if a.ID == b.ID {
			t.Fatalf("the two sandboxes share the identifier %s", a.ID)
		}
		for _, sbx := range []sandbox.Sandbox{a, b} {
			if !sbx.Calls {
				t.Errorf("the sandbox %s reports Calls false, want true", sbx.ID)
			}
		}

		body := []byte(`{"ask":"who sent this"}`)
		if got, want := callsEcho(t, ctxA, reg.Sandboxes, a.ID, body), (journeyEchoAnswer{Request: string(body), SandboxID: a.ID, Tenant: callsTenant}); got != want {
			t.Errorf("the answer in the sandbox %s is %+v, want %+v", a.ID, got, want)
		}
		if got, want := callsEcho(t, ctxB, reg.Sandboxes, b.ID, body), (journeyEchoAnswer{Request: string(body), SandboxID: b.ID, Tenant: callsOtherTenant}); got != want {
			t.Errorf("the answer in the sandbox %s is %+v, want %+v", b.ID, got, want)
		}

		forged := fmt.Appendf(nil, `{"sandbox_id":%q,"tenant":%q}`, b.ID, callsOtherTenant)
		if got, want := callsEcho(t, ctxA, reg.Sandboxes, a.ID, forged), (journeyEchoAnswer{Request: string(forged), SandboxID: a.ID, Tenant: callsTenant}); got != want {
			t.Errorf("a request naming the sandbox %s, sent from %s, was answered with %+v, want %+v", b.ID, a.ID, got, want)
		}

		want := []journeyEchoCall{
			{SandboxID: a.ID, Tenant: callsTenant, Request: body},
			{SandboxID: b.ID, Tenant: callsOtherTenant, Request: body},
			{SandboxID: a.ID, Tenant: callsTenant, Request: forged},
		}
		calls := reg.Echo.Calls()
		if len(calls) != len(want) {
			t.Fatalf("the handler recorded %d calls %+v, want %d", len(calls), calls, len(want))
		}
		for i, c := range calls {
			if c.SandboxID != want[i].SandboxID || c.Tenant != want[i].Tenant || !bytes.Equal(c.Request, want[i].Request) {
				t.Errorf("the handler's call %d is from %s under %q with %q, want from %s under %q with %q",
					i, c.SandboxID, c.Tenant, c.Request, want[i].SandboxID, want[i].Tenant, want[i].Request)
			}
		}
	})
}

// TestCallsAfterRestart checks that a sandbox whose compute instance outlives a restart of the
// business process gets its requests answered again by the new registry.
func TestCallsAfterRestart(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		bed.Echo = true
		bed.Settings["lease-duration"] = callsRestartLease
		reg1 := bed.open(t)
		ctx := journeyTenant(t, reg1, callsTenant)
		sbx := journeyCreate(t, ctx, reg1.Sandboxes, callsDeclaration(bed, "calls-restart"))

		body := []byte(`{"ask":"across the restart"}`)
		want := journeyEchoAnswer{Request: string(body), SandboxID: sbx.ID, Tenant: callsTenant}
		if got := callsEcho(t, ctx, reg1.Sandboxes, sbx.ID, body); got != want {
			t.Errorf("the answer before the restart is %+v, want %+v", got, want)
		}
		const marker, token = "/tmp/calls-restart-marker", "written before the restart"
		if got := journeyRun(t, ctx, reg1.Sandboxes, sbx.ID, "sh", "-c", "echo '"+token+"' > "+marker); got.Command.ExitCode != 0 {
			t.Fatalf("writing the marker finished with exit code %d; standard error: %q", got.Command.ExitCode, got.Stderr)
		}

		closing := time.Now()
		reg1.Close(t)
		reg2 := bed.open(t)
		ctx = journeyTenant(t, reg2, callsTenant)

		// A registry that left its mark behind would take it again only once it expired, at least
		// three quarters of a lease after the close because the holder renews every quarter.
		opened := time.Now()
		bound := coretest.DeclaredAgainst(t, 0, callsRestartWithin, closing.Add(callsRestartLease*3/4).Sub(opened))
		var answered journeyResult
		for attempt := 1; ; attempt++ {
			got := journeyCall(t, ctx, reg2.Sandboxes, sbx.ID, journeyEchoService, body)
			if got.Command.Reason != sandbox.ReasonExited {
				t.Fatalf("call attempt %d after the restart finished with reason %q, want %q; standard error: %q",
					attempt, got.Command.Reason, sandbox.ReasonExited, got.Stderr)
			}
			if got.Command.ExitCode == 0 {
				answered = got
				break
			}
			if got.Command.ExitCode != callsExitNoServer {
				t.Fatalf("call attempt %d after the restart exited with %d, want 0 or %d; standard error: %q",
					attempt, got.Command.ExitCode, callsExitNoServer, got.Stderr)
			}
			if took := time.Since(opened); took > bound {
				t.Fatalf("no request was answered within %s of the restart (%d attempts); the last exited with %d: %q",
					took, attempt, got.Command.ExitCode, got.Stderr)
			}
			time.Sleep(journeyPollInterval)
		}
		if took := time.Since(opened); took > bound {
			t.Errorf("the first answer after the restart came %s after the registry opened, over %s", took, bound)
		}
		if got := callsDecode(t, answered.Stdout); got != want {
			t.Errorf("the answer after the restart is %+v, want %+v", got, want)
		}

		if got := journeyReadFile(t, ctx, reg2.Sandboxes, sbx.ID, marker); got != token+"\n" {
			t.Errorf("the marker reads %q after the restart, want %q: the compute instance was rebuilt", got, token+"\n")
		}
		if o, ok := journeyObserved(t, reg2.Runtime)[sbx.ID]; !ok || !o.Running {
			t.Errorf("the runtime reports the sandbox %s as present %t, running %t after the restart, want a running instance", sbx.ID, ok, o.Running)
		}
		if calls := reg1.Echo.Calls(); len(calls) != 1 {
			t.Errorf("the first registry's handler recorded %d calls, want only the one before the restart", len(calls))
		}
		calls := reg2.Echo.Calls()
		if len(calls) == 0 {
			t.Fatal("the second registry's handler recorded no call")
		}
		for i, c := range calls {
			if c.SandboxID != sbx.ID || c.Tenant != callsTenant || !bytes.Equal(c.Request, body) {
				t.Errorf("the second registry's call %d is from %s under %q with %q, want from %s under %q with %q",
					i, c.SandboxID, c.Tenant, c.Request, sbx.ID, callsTenant, body)
			}
		}
	})
}

// TestCallsUnknownService checks that a request for a service no handler takes fails with its own
// exit code and a cause, while the echo service still answers.
func TestCallsUnknownService(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		bed.Echo = true
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, callsTenant)
		sbx := journeyCreate(t, ctx, reg.Sandboxes, callsDeclaration(bed, "calls-unknown"))

		body := []byte(`{"ask":"anyone there"}`)
		const unknown = "journey-nobody"
		got := journeyCall(t, ctx, reg.Sandboxes, sbx.ID, unknown, body)
		if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != callsExitNoHandler {
			t.Errorf("call %s finished with reason %q and exit code %d, want %q and %d; standard error: %q",
				unknown, got.Command.Reason, got.Command.ExitCode, sandbox.ReasonExited, callsExitNoHandler, got.Stderr)
		}
		if strings.TrimSpace(got.Stderr) == "" {
			t.Errorf("call %s wrote no cause to standard error", unknown)
		}
		if got.Stdout != "" {
			t.Errorf("call %s wrote %q to standard output, want nothing", unknown, got.Stdout)
		}

		if answer, want := callsEcho(t, ctx, reg.Sandboxes, sbx.ID, body), (journeyEchoAnswer{Request: string(body), SandboxID: sbx.ID, Tenant: callsTenant}); answer != want {
			t.Errorf("the echo answer is %+v, want %+v", answer, want)
		}
		if calls := reg.Echo.Calls(); len(calls) != 1 || calls[0].SandboxID != sbx.ID || !bytes.Equal(calls[0].Request, body) {
			t.Errorf("the handler recorded %+v, want only the echo call from %s", calls, sbx.ID)
		}
	})
}

// TestCallsUndeclared checks that a request from a sandbox that does not declare Calls fails with
// the exit code for nothing taking it, even for a service a handler takes.
func TestCallsUndeclared(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		bed.Echo = true
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, callsTenant)
		sbx := journeyCreate(t, ctx, reg.Sandboxes, bed.declaration("calls-undeclared"))
		if sbx.Calls {
			t.Errorf("the sandbox %s reports Calls true, want false", sbx.ID)
		}

		got := journeyCall(t, ctx, reg.Sandboxes, sbx.ID, journeyEchoService, []byte(`{"ask":"may I"}`))
		if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != callsExitNoServer {
			t.Errorf("call %s finished with reason %q and exit code %d, want %q and %d; standard error: %q",
				journeyEchoService, got.Command.Reason, got.Command.ExitCode, sandbox.ReasonExited, callsExitNoServer, got.Stderr)
		}
		if strings.TrimSpace(got.Stderr) == "" {
			t.Error("call wrote no cause to standard error")
		}
		if got.Stdout != "" {
			t.Errorf("call wrote %q to standard output, want nothing", got.Stdout)
		}
		if calls := reg.Echo.Calls(); len(calls) != 0 {
			t.Errorf("the handler recorded %+v, want no call", calls)
		}
	})
}
