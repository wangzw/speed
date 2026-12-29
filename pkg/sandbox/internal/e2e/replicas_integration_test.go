//go:build integration

package e2e

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
)

// journeyReplicaCreate is one creation of a replica race: the registry it went to and what it
// answered.
type journeyReplicaCreate struct {
	replica string
	sandbox sandbox.Sandbox
	err     error
}

// journeyReplicaTarget is one registry of a replica race with a context that belongs to the
// race's tenant there.
type journeyReplicaTarget struct {
	name string
	ctx  context.Context
	reg  *journeyRegistry
	d    sandbox.Declaration
}

// journeyReplicasCreateAtOnce starts one creation per target together and returns their answers
// in the targets' order once all of them have returned.
func journeyReplicasCreateAtOnce(t *testing.T, targets []journeyReplicaTarget) []journeyReplicaCreate {
	t.Helper()
	out := make([]journeyReplicaCreate, len(targets))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(target.ctx, coretest.Scale(5*time.Minute))
			defer cancel()
			<-start
			sbx, err := target.reg.Sandboxes.Create(ctx, target.d)
			out[i] = journeyReplicaCreate{replica: target.name, sandbox: sbx, err: err}
		})
	}
	close(start)
	wg.Wait()
	return out
}

// journeyReplicasRetryWhileBusy repeats a creation that answered ErrSandboxBusy until it answers
// something else, and fails the test when it is still busy after two minutes, scaled by
// coretest.Scale.
func journeyReplicasRetryWhileBusy(t *testing.T, target journeyReplicaTarget) sandbox.Sandbox {
	t.Helper()
	bound := coretest.Scale(2 * time.Minute)
	deadline := time.Now().Add(bound)
	for {
		ctx, cancel := context.WithTimeout(target.ctx, coretest.Scale(5*time.Minute))
		sbx, err := target.reg.Sandboxes.Create(ctx, target.d)
		cancel()
		switch {
		case err == nil:
			return sbx
		case !errors.Is(err, sandbox.ErrSandboxBusy):
			t.Fatalf("retrying the creation on %s: %v", target.name, err)
		case time.Now().After(deadline):
			t.Fatalf("the creation on %s still answers busy after %s: %v", target.name, bound, err)
		}
		time.Sleep(journeyPollInterval)
	}
}

// journeyReplicasList returns the tenant's sandboxes that carry the labels.
func journeyReplicasList(t *testing.T, ctx context.Context, s sandbox.Sandboxes, labels map[string]string) []sandbox.Sandbox {
	t.Helper()
	listCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
	defer cancel()
	got, err := s.List(listCtx, sandbox.ListQuery{Labels: labels})
	if err != nil {
		t.Fatalf("listing the sandboxes labelled %v: %v", labels, err)
	}
	return got
}

// TestReplicasShareSandboxesAndQuota checks that two registries on one database and one daemon
// serve the same sandboxes and commands, hold the tenant limit together and let one idempotency
// key create one sandbox.
func TestReplicasShareSandboxesAndQuota(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		bed.Settings["tenant-max-sandboxes"] = int64(2)
		a := bed.open(t)
		tenants := []string{"share", "quota", "keys"}
		for _, id := range tenants {
			journeyTenant(t, a, id)
		}
		// The second registry reads the roster when it starts, so it knows the tenants above.
		b := bed.open(t)
		ctxA := map[string]context.Context{}
		ctxB := map[string]context.Context{}
		for _, id := range tenants {
			ctxA[id] = journeyTenant(t, a, id)
			ctxB[id] = journeyTenant(t, b, id)
		}

		t.Run("sandbox-served-by-either", func(t *testing.T) {
			createCtx, cancel := context.WithTimeout(ctxA["share"], coretest.Scale(5*time.Minute))
			defer cancel()
			sbx, err := a.Sandboxes.Create(createCtx, bed.declaration("shared"))
			if err != nil {
				t.Fatalf("creating the sandbox on the first registry: %v", err)
			}

			const said = "run by the second registry"
			got := journeyRun(t, ctxB["share"], b.Sandboxes, sbx.ID, "sh", "-c", "echo '"+said+"'; exit 3")
			if strings.TrimSpace(got.Stdout) != said {
				t.Errorf("the second registry read %q from the command, want %q", got.Stdout, said+"\n")
			}
			if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 3 {
				t.Errorf("on the second registry the command finished with reason %q and exit code %d, want %q and 3",
					got.Command.Reason, got.Command.ExitCode, sandbox.ReasonExited)
			}
			seen := journeyWaitCommand(t, ctxA["share"], a.Sandboxes, got.Command.ID, time.Minute)
			if seen.SandboxID != sbx.ID || seen.Reason != sandbox.ReasonExited || seen.ExitCode != 3 {
				t.Errorf("the first registry sees the command in sandbox %s with reason %q and exit code %d, "+
					"want sandbox %s with %q and 3", seen.SandboxID, seen.Reason, seen.ExitCode, sbx.ID, sandbox.ReasonExited)
			}

			destroyCtx, cancelDestroy := context.WithTimeout(ctxB["share"], coretest.Scale(2*time.Minute))
			defer cancelDestroy()
			if err = b.Sandboxes.Destroy(destroyCtx, sbx.ID); err != nil {
				t.Fatalf("destroying the sandbox on the second registry: %v", err)
			}
			if _, err = a.Sandboxes.Get(ctxA["share"], sbx.ID); !errors.Is(err, sandbox.ErrSandboxNotFound) {
				t.Errorf("the first registry's Get of the destroyed sandbox answered %v, want ErrSandboxNotFound", err)
			}
			if _, err = a.Sandboxes.Command(ctxA["share"], got.Command.ID); !errors.Is(err, sandbox.ErrCommandNotFound) {
				t.Errorf("the first registry's Command of the destroyed sandbox's command answered %v, want ErrCommandNotFound", err)
			}
			if o, ok := journeyObserved(t, a.Runtime)[sbx.ID]; ok {
				t.Errorf("the runtime still reports the destroyed sandbox %s (running %t)", sbx.ID, o.Running)
			}
		})

		t.Run("tenant-limit-across-replicas", func(t *testing.T) {
			labels := map[string]string{"race": "quota"}
			var targets []journeyReplicaTarget
			for i, replica := range []string{"first", "second", "first"} {
				d := bed.declaration("")
				d.Labels = labels
				ctx, reg := ctxA["quota"], a
				if replica == "second" {
					ctx, reg = ctxB["quota"], b
				}
				name := fmt.Sprintf("%s registry (creation %d)", replica, i+1)
				targets = append(targets, journeyReplicaTarget{name: name, ctx: ctx, reg: reg, d: d})
			}
			created, refused := 0, 0
			for _, c := range journeyReplicasCreateAtOnce(t, targets) {
				switch {
				case c.err == nil:
					created++
				case errors.Is(c.err, sandbox.ErrQuotaExceeded):
					refused++
				default:
					t.Errorf("the creation on the %s answered %v, want success or ErrQuotaExceeded", c.replica, c.err)
				}
			}
			if created != 2 || refused != 1 {
				t.Errorf("of three creations under a tenant limit of 2, %d succeeded and %d answered ErrQuotaExceeded, want 2 and 1",
					created, refused)
			}
			for _, view := range []struct {
				name string
				ctx  context.Context
				reg  *journeyRegistry
			}{{"first", ctxA["quota"], a}, {"second", ctxB["quota"], b}} {
				if got := journeyReplicasList(t, view.ctx, view.reg.Sandboxes, labels); len(got) != 2 {
					t.Errorf("the %s registry lists %d sandboxes of the tenant, want 2", view.name, len(got))
				}
			}
		})

		t.Run("one-key-one-sandbox", func(t *testing.T) {
			labels := map[string]string{"race": "keys"}
			d := bed.declaration("same-key")
			d.Labels = labels
			targets := []journeyReplicaTarget{
				{name: "first registry", ctx: ctxA["keys"], reg: a, d: d},
				{name: "second registry", ctx: ctxB["keys"], reg: b, d: d},
			}
			ids := map[string]bool{}
			busy := 0
			for i, c := range journeyReplicasCreateAtOnce(t, targets) {
				switch {
				case c.err == nil:
					ids[c.sandbox.ID] = true
				case errors.Is(c.err, sandbox.ErrSandboxBusy):
					busy++
					ids[journeyReplicasRetryWhileBusy(t, targets[i]).ID] = true
				default:
					t.Fatalf("the creation on the %s answered %v, want success or ErrSandboxBusy", c.replica, c.err)
				}
			}
			if busy == 0 {
				t.Errorf("neither creation with the same key answered ErrSandboxBusy, so the two did not overlap")
			}
			if len(ids) != 1 {
				t.Errorf("the creations with one key gave the sandboxes %v, want one", ids)
			}
			listed := journeyReplicasList(t, ctxA["keys"], a.Sandboxes, labels)
			if len(listed) != 1 || !ids[listed[0].ID] {
				got := make([]string, 0, len(listed))
				for _, s := range listed {
					got = append(got, s.ID)
				}
				t.Errorf("the tenant lists the sandboxes %v under the race's labels, want only the one the creations gave (%v)", got, ids)
			}
		})
	})
}
