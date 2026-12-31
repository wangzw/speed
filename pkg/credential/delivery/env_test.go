package delivery

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// envValueMarker is a field value of the Env cases that no error and no log
// line may carry.
const envValueMarker = "value-must-not-leak"

// The field values the Env cases give the alias tok.
const (
	envToken = "s3cret-token"
	envUser  = `a b"c`
)

// envFields is what the alias tok yields in most Env cases.
func envFields() credential.Value {
	return credential.Value{Fields: map[string][]byte{"token": []byte(envToken), "user": []byte(envUser)}}
}

// envSeedPlan writes the plan row of applyEnv in applyTenant as Apply leaves
// it: plan_version 1 and the plan without Dirs and User.
func envSeedPlan(t *testing.T, td *testDeliveries, p Plan, withdrawn bool) {
	t.Helper()
	stored := p
	stored.Dirs, stored.User = nil, nil
	encoded, err := encodePlan(stored)
	if err != nil {
		t.Fatalf("encoding the plan: %v", err)
	}
	row := planRow{
		TenantID: applyTenant, Kind: applyEnv.Kind, ID: applyEnv.ID,
		Plan: encoded, PlanVersion: 1, Withdrawn: withdrawn,
	}
	if err = td.database.session(t).Create(&row).Error; err != nil {
		t.Fatalf("seeding the plan row: %v", err)
	}
}

// envDeliveries builds a delivery whose environment has the plan of items
// and whose core gives envFields for the alias tok and the field token for
// the alias free.
func envDeliveries(t *testing.T, e engine, items []Item, opts ...testOption) (*testDeliveries, context.Context) {
	t.Helper()
	td, ctx := applyDeliveries(t, e, opts...)
	td.uses.setAlias(applyTenant, applyEnv, "tok", fakeAlias{Value: envFields()})
	td.uses.setAlias(applyTenant, applyEnv, "free", fakeAlias{
		Value: credential.Value{Fields: map[string][]byte{"anything": []byte("free-value")}},
	})
	envSeedPlan(t, td, withItems(validPlan(), items...), false)
	return td, ctx
}

// envValueCalls counts the Value calls of the alias.
func envValueCalls(td *testDeliveries, alias string) int {
	n := 0
	for _, c := range td.uses.valueCalls.all() {
		if c.Alias == alias {
			n++
		}
	}
	return n
}

// TestEnvRendersAllItems checks that every environment variable of the plan is
// rendered: field references, the three encodings, ${root} and $$, and that a
// withdrawn environment answers the same.
func TestEnvRendersAllItems(t *testing.T) {
	items := []Item{
		envItem("PLAIN", "literal"),
		envItem("TOKEN", "${tok.token}"),
		envItem("B64", "${base64(${tok.token})}"),
		envItem("JSON", `${json(${tok.user})}`),
		envItem("URL", "${url(${tok.user})}"),
		envItem("MIXED", "u=${tok.user};t=${tok.token}"),
		envItem("ROOT", "${root}/bin"),
		envItem("DOLLAR", "cost$$5"),
		fileItem("/home/user/ignored", "${tok.token}"),
	}
	want := map[string]string{
		"PLAIN":  "literal",
		"TOKEN":  envToken,
		"B64":    base64.StdEncoding.EncodeToString([]byte(envToken)),
		"JSON":   `a b\"c`,
		"URL":    "a%20b%22c",
		"MIXED":  "u=" + envUser + ";t=" + envToken,
		"ROOT":   fakeCarrierRoot + "/bin",
		"DOLLAR": "cost$5",
	}
	for _, withdrawn := range []bool{false, true} {
		t.Run(fmt.Sprintf("withdrawn=%v", withdrawn), func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				td, ctx := applyDeliveries(t, e)
				td.uses.setAlias(applyTenant, applyEnv, "tok", fakeAlias{Value: envFields()})
				envSeedPlan(t, td, withItems(validPlan(), items...), withdrawn)

				got, err := td.d.Env(ctx, applyEnv)
				if err != nil {
					t.Fatalf("Env: %v", err)
				}
				if !reflect.DeepEqual(got.Env, want) || len(got.Missing) != 0 {
					t.Errorf("Env = %v, missing %v, want %v and nothing missing", got.Env, got.Missing, want)
				}
				if n := td.carrier.statCalls.count(); n != 1 {
					t.Errorf("Stat was called %d times, want once", n)
				}
				if n := td.leases.acquireCalls.count(); n != 0 {
					t.Errorf("Env took the lease %d times, want never", n)
				}
			})
		})
	}
}

// TestEnvPlainTextNeedsNoCore checks that variables that reference no alias
// do not reach the core, and that the environment is still asked for its root.
func TestEnvPlainTextNeedsNoCore(t *testing.T) {
	td, ctx := envDeliveries(t, engines[0], []Item{envItem("A", "one"), envItem("B", "${root}")})
	got, err := td.d.Env(ctx, applyEnv)
	if err != nil {
		t.Fatalf("Env: %v", err)
	}
	if want := map[string]string{"A": "one", "B": fakeCarrierRoot}; !reflect.DeepEqual(got.Env, want) {
		t.Errorf("Env = %v, want %v", got.Env, want)
	}
	if v, s := td.uses.valueCalls.count(), td.uses.snapshotCalls.count(); v != 0 || s != 0 {
		t.Errorf("Value was called %d times and Snapshot %d, want neither", v, s)
	}
	if n := td.carrier.statCalls.count(); n != 1 {
		t.Errorf("Stat was called %d times, want once", n)
	}
}

// TestEnvEmptyValue checks that a variable that renders to the empty string is
// given, with an empty value, and is not missing.
func TestEnvEmptyValue(t *testing.T) {
	td, ctx := envDeliveries(t, engines[0], []Item{envItem("EMPTY", ""), envItem("FROM_FIELD", "${free.empty}")})
	td.uses.setAlias(applyTenant, applyEnv, "free", fakeAlias{
		Value: credential.Value{Fields: map[string][]byte{"empty": nil}},
	})
	got, err := td.d.Env(ctx, applyEnv)
	if err != nil {
		t.Fatalf("Env: %v", err)
	}
	if want := map[string]string{"EMPTY": "", "FROM_FIELD": ""}; !reflect.DeepEqual(got.Env, want) || len(got.Missing) != 0 {
		t.Errorf("Env = %#v, missing %v, want %#v and nothing missing", got.Env, got.Missing, want)
	}
}

// TestEnvMissingValueListed checks that an alias without a value lists only the
// variables that reference it, sorted by name, and that the others are given.
func TestEnvMissingValueListed(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := envDeliveries(t, e, []Item{
			envItem("TOKEN", "${tok.token}"),
			envItem("FREE", "${free.anything}"),
			envItem("BOTH", "${free.anything}-${tok.token}"),
			envItem("ALPHA", "${tok.user}"),
			envItem("PLAIN", "x"),
		})
		td.uses.valueFn = func(ctx context.Context, h credential.Holder, alias string) (credential.Value, error) {
			if alias == "tok" {
				return credential.Value{}, fmt.Errorf("%w: scripted", credential.ErrUpstream)
			}
			a, err := td.uses.entry(ctx, h, alias)
			return a.Value, err
		}
		got, err := td.d.Env(ctx, applyEnv)
		if err != nil {
			t.Fatalf("Env: %v", err)
		}
		wantEnv := map[string]string{"FREE": "free-value", "PLAIN": "x"}
		wantMissing := []MissingEnv{
			{Name: "ALPHA", Reason: "upstream"}, {Name: "BOTH", Reason: "upstream"}, {Name: "TOKEN", Reason: "upstream"},
		}
		if !reflect.DeepEqual(got.Env, wantEnv) || !reflect.DeepEqual(got.Missing, wantMissing) {
			t.Errorf("Env = %v, missing %v, want %v and %v", got.Env, got.Missing, wantEnv, wantMissing)
		}
	})
}

// TestEnvMissingReasons checks the reason each way of not giving a value is
// listed under.
func TestEnvMissingReasons(t *testing.T) {
	cases := []struct {
		name      string
		valueErr  error
		snapshot  credential.Snapshot
		snapErr   error
		want      string
		snapshots int
	}{
		{name: "upstream", valueErr: credential.ErrUpstream, want: "upstream"},
		{name: "bad params", valueErr: credential.ErrBadParams, want: "bad-params"},
		{name: "unknown to the core", valueErr: credential.ErrNotFound, want: "pending"},
		{
			name: "unavailable with a reason", valueErr: credential.ErrUnavailable, want: "deleted", snapshots: 1,
			snapshot: credential.Snapshot{Uses: map[string]credential.UseState{
				"tok": {Outcome: credential.OutcomeNone, Reason: credential.ReasonDeleted},
			}},
		},
		{
			name: "unavailable without a reason", valueErr: credential.ErrUnavailable, want: "pending", snapshots: 1,
			snapshot: credential.Snapshot{Uses: map[string]credential.UseState{"tok": {Outcome: credential.OutcomeNone}}},
		},
		{
			name: "unavailable and not in the snapshot", valueErr: credential.ErrUnavailable, want: "pending", snapshots: 1,
		},
		{
			name: "unavailable and the core does not know the environment", valueErr: credential.ErrUnavailable,
			snapErr: credential.ErrNotFound, want: "pending", snapshots: 1,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			td, ctx := envDeliveries(t, engines[0], []Item{envItem("A", "${tok.token}"), envItem("B", "${tok.user}")})
			td.uses.valueFn = func(context.Context, credential.Holder, string) (credential.Value, error) {
				return credential.Value{}, fmt.Errorf("%w: scripted", c.valueErr)
			}
			td.uses.snapshotFn = func(context.Context, credential.Holder) (credential.Snapshot, error) {
				return c.snapshot, c.snapErr
			}
			got, err := td.d.Env(ctx, applyEnv)
			if err != nil {
				t.Fatalf("Env: %v", err)
			}
			want := []MissingEnv{{Name: "A", Reason: c.want}, {Name: "B", Reason: c.want}}
			if len(got.Env) != 0 || !reflect.DeepEqual(got.Missing, want) {
				t.Errorf("Env = %v, missing %v, want nothing given and %v", got.Env, got.Missing, want)
			}
			if n := td.uses.snapshotCalls.count(); n != c.snapshots {
				t.Errorf("Snapshot was called %d times, want %d", n, c.snapshots)
			}
		})
	}

	t.Run("the snapshot is read after every value", func(t *testing.T) {
		td, ctx := envDeliveries(t, engines[0], []Item{envItem("A", "${free.anything}"), envItem("B", "${tok.token}")})
		td.uses.valueFn = func(_ context.Context, _ credential.Holder, alias string) (credential.Value, error) {
			if alias == "free" {
				return credential.Value{}, fmt.Errorf("%w: scripted", credential.ErrUnavailable)
			}
			return envFields(), nil
		}
		var valuesBefore []int
		td.uses.snapshotFn = func(context.Context, credential.Holder) (credential.Snapshot, error) {
			valuesBefore = append(valuesBefore, td.uses.valueCalls.count())
			return credential.Snapshot{}, nil
		}
		got, err := td.d.Env(ctx, applyEnv)
		if err != nil {
			t.Fatalf("Env: %v", err)
		}
		if want := []MissingEnv{{Name: "A", Reason: "pending"}}; !reflect.DeepEqual(got.Missing, want) {
			t.Errorf("missing = %v, want %v", got.Missing, want)
		}
		if !reflect.DeepEqual(valuesBefore, []int{2}) {
			t.Errorf("Snapshot was read after %v Value calls, want once after both", valuesBefore)
		}
	})
}

// TestEnvAliasFetchedOnce checks that an alias many variables reference is
// asked of the core once.
func TestEnvAliasFetchedOnce(t *testing.T) {
	td, ctx := envDeliveries(t, engines[0], []Item{
		envItem("A", "${tok.token}"),
		envItem("B", "${tok.user}"),
		envItem("C", "${base64(${tok.token})}-${free.anything}"),
	})
	if _, err := td.d.Env(ctx, applyEnv); err != nil {
		t.Fatalf("Env: %v", err)
	}
	if tok, free := envValueCalls(td, "tok"), envValueCalls(td, "free"); tok != 1 || free != 1 {
		t.Errorf("Value was called %d times for tok and %d for free, want once each", tok, free)
	}
}

// TestEnvMissingField checks that a value without the referenced field lists
// the variable as missing-field and does not fail the others.
func TestEnvMissingField(t *testing.T) {
	td, ctx := envDeliveries(t, engines[0], []Item{
		envItem("NOFIELD", "x${tok.nothing}"),
		envItem("OK", "${tok.token}"),
	})
	got, err := td.d.Env(ctx, applyEnv)
	if err != nil {
		t.Fatalf("Env: %v", err)
	}
	wantMissing := []MissingEnv{{Name: "NOFIELD", Reason: "missing-field"}}
	if !reflect.DeepEqual(got.Missing, wantMissing) || !reflect.DeepEqual(got.Env, map[string]string{"OK": envToken}) {
		t.Errorf("Env = %v, missing %v, want OK given and %v", got.Env, got.Missing, wantMissing)
	}
}

// TestEnvSocketAddress checks that ${socket(path)} renders as the address the
// carrier gives for the ssh-agent helper item at the cleaned path.
func TestEnvSocketAddress(t *testing.T) {
	td, ctx := envDeliveries(t, engines[0], []Item{
		envItem("SSH_AUTH_SOCK", "${socket("+planAgentPath+")}"),
		envItem("CLEANED", "unix:${socket(/usr/local/bin/../bin/agent-helper)}"),
		agentHelper(planAgentPath, planSocket, "${ssh.key}"),
		routedHelper(planHelperPath, protocolGit, map[string]string{"username": "${tok.user}"}),
	})
	got, err := td.d.Env(ctx, applyEnv)
	if err != nil {
		t.Fatalf("Env: %v", err)
	}
	want := map[string]string{"SSH_AUTH_SOCK": fakeCarrierAddress, "CLEANED": "unix:" + fakeCarrierAddress}
	if !reflect.DeepEqual(got.Env, want) {
		t.Errorf("Env = %v, want %v", got.Env, want)
	}
	for i, c := range td.carrier.socketAddressCalls.all() {
		if c.ID != applyEnv.ID || c.Helper.Path != planAgentPath || c.Helper.Socket != planSocket {
			t.Errorf("SocketAddress call %d = %+v, want the ssh-agent helper item of %s", i, c, applyEnv.ID)
		}
	}
	if n := td.carrier.socketAddressCalls.count(); n == 0 {
		t.Error("SocketAddress was not called")
	}
}

// TestEnvSocketUnsupported checks that a carrier that has no socket address
// makes Env fail with the carrier's error.
func TestEnvSocketUnsupported(t *testing.T) {
	td, ctx := envDeliveries(t, engines[0], []Item{
		envItem("OK", "${tok.token}"),
		envItem("SSH_AUTH_SOCK", "${socket("+planAgentPath+")}"),
		agentHelper(planAgentPath, planSocket, "${ssh.key}"),
	})
	td.carrier.socketAddressFn = func(context.Context, string, HelperTarget) (string, error) {
		return "", fmt.Errorf("%w: no socket directory", ErrUnsupported)
	}
	got, err := td.d.Env(ctx, applyEnv)
	if !errors.Is(err, ErrUnsupported) {
		t.Errorf("Env: err = %v, want ErrUnsupported", err)
	}
	if got.Env != nil || got.Missing != nil {
		t.Errorf("Env returned %+v with its error, want nothing", got)
	}
}

// TestEnvNoPlan checks that an environment without a plan, one whose row never
// held a plan and a context without a tenant answer ErrNotFound.
func TestEnvNoPlan(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		if _, err := td.d.Env(ctx, applyEnv); !errors.Is(err, ErrNotFound) {
			t.Errorf("Env without a row: err = %v, want ErrNotFound", err)
		}
		if err := td.d.insertPlanRow(ctx, applyTenant, applyEnv); err != nil {
			t.Fatalf("inserting the empty plan row: %v", err)
		}
		if _, err := td.d.Env(ctx, applyEnv); !errors.Is(err, ErrNotFound) {
			t.Errorf("Env with a row that never held a plan: err = %v, want ErrNotFound", err)
		}
		if _, err := td.d.Env(t.Context(), applyEnv); !errors.Is(err, ErrNotFound) {
			t.Errorf("Env without a tenant: err = %v, want ErrNotFound", err)
		}
		if _, err := td.d.Env(ctx, Environment{Kind: "nowhere", ID: applyEnv.ID}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("Env of an unregistered kind with no plan: err = %v, want ErrUnsupported", err)
		}
		if n := td.carrier.statCalls.count() + td.uses.valueCalls.count(); n != 0 {
			t.Errorf("the refused calls reached the carrier or the core %d times, want never", n)
		}
	})
}

// TestEnvEnvironmentGone checks that an environment the carrier reports gone
// answers ErrNotFound, another failure of Stat is wrapped, and an unregistered
// kind answers ErrUnsupported; none of them reaches the core.
func TestEnvEnvironmentGone(t *testing.T) {
	td, ctx := envDeliveries(t, engines[0], []Item{envItem("A", "${tok.token}")})
	td.carrier.statFn = func(context.Context, string) (CarrierInfo, error) {
		return CarrierInfo{}, fmt.Errorf("%w: scripted", ErrGone)
	}
	if _, err := td.d.Env(ctx, applyEnv); !errors.Is(err, ErrNotFound) {
		t.Errorf("Env of a gone environment: err = %v, want ErrNotFound", err)
	}
	td.carrier.statFn = func(context.Context, string) (CarrierInfo, error) { return CarrierInfo{}, errFake }
	if _, err := td.d.Env(ctx, applyEnv); !errors.Is(err, errFake) || errors.Is(err, ErrNotFound) {
		t.Errorf("Env when Stat fails: err = %v, want the failure wrapped and not ErrNotFound", err)
	}
	if n := td.uses.valueCalls.count(); n != 0 {
		t.Errorf("Value was called %d times for an environment that cannot be asked, want never", n)
	}

	nowhere := Environment{Kind: "nowhere", ID: applyEnv.ID}
	row, _ := applyRow(t, td, applyEnv)
	row.Kind = nowhere.Kind
	if err := td.database.session(t).Create(&row).Error; err != nil {
		t.Fatalf("seeding a plan of another kind: %v", err)
	}
	if _, err := td.d.Env(ctx, nowhere); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Env of an unregistered kind: err = %v, want ErrUnsupported", err)
	}
}

// TestEnvWithoutEnvItemsSkipsStat checks that a plan without environment
// variables answers an empty result without reaching the carrier or the core.
func TestEnvWithoutEnvItemsSkipsStat(t *testing.T) {
	td, ctx := envDeliveries(t, engines[0], []Item{
		fileItem("/home/user/a", "${tok.token}"),
		routedHelper(planHelperPath, protocolGit, map[string]string{"username": "${tok.user}"}),
	})
	td.carrier.statFn = func(context.Context, string) (CarrierInfo, error) { return CarrierInfo{}, errFake }
	got, err := td.d.Env(ctx, applyEnv)
	if err != nil {
		t.Fatalf("Env: %v", err)
	}
	if len(got.Env) != 0 || len(got.Missing) != 0 {
		t.Errorf("Env = %+v, want an empty result", got)
	}
	if s, v, n := td.carrier.statCalls.count(), td.uses.valueCalls.count(), td.uses.snapshotCalls.count(); s+v+n != 0 {
		t.Errorf("Stat, Value and Snapshot were called %d, %d and %d times, want never", s, v, n)
	}

	other := Environment{Kind: "nowhere", ID: applyEnv.ID}
	stored, err := encodePlan(withItems(Plan{}, fileItem("/home/user/a", "${tok.token}")))
	if err != nil {
		t.Fatalf("encoding the plan: %v", err)
	}
	if err = td.database.session(t).Create(&planRow{
		TenantID: applyTenant, Kind: other.Kind, ID: other.ID, Plan: stored, PlanVersion: 1,
	}).Error; err != nil {
		t.Fatalf("seeding the plan row of an unregistered kind: %v", err)
	}
	if _, err = td.d.Env(ctx, other); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Env of an unregistered kind whose plan has no variable: err = %v, want ErrUnsupported", err)
	}
}

// TestEnvInternalErrorsPropagate checks that an error of Value that classifies
// as no reason, and an error of Snapshot, make Env fail with it.
func TestEnvInternalErrorsPropagate(t *testing.T) {
	cases := []struct {
		name      string
		valueErr  error
		snapErr   error
		wantCalls int
	}{
		{name: "Value", valueErr: errFake},
		{name: "Value, a core sentinel with no reason", valueErr: credential.ErrInvalidUse},
		{name: "Snapshot", valueErr: credential.ErrUnavailable, snapErr: errFake, wantCalls: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			td, ctx := envDeliveries(t, engines[0], []Item{envItem("A", "${tok.token}")})
			td.uses.valueFn = func(context.Context, credential.Holder, string) (credential.Value, error) {
				return credential.Value{}, c.valueErr
			}
			td.uses.snapshotFn = func(context.Context, credential.Holder) (credential.Snapshot, error) {
				return credential.Snapshot{}, c.snapErr
			}
			got, err := td.d.Env(ctx, applyEnv)
			want := c.snapErr
			if want == nil {
				want = c.valueErr
			}
			if !errors.Is(err, want) {
				t.Errorf("Env: err = %v, want %v", err, want)
			}
			if got.Env != nil || got.Missing != nil {
				t.Errorf("Env returned %+v with its error, want nothing", got)
			}
			if n := td.uses.snapshotCalls.count(); n != c.wantCalls {
				t.Errorf("Snapshot was called %d times, want %d", n, c.wantCalls)
			}
		})
	}
}

// TestEnvErrorsCarryNoValues checks that no failure of Env carries a field
// value, text of the plan or the parameters of a use, in its text or in the
// log.
func TestEnvErrorsCarryNoValues(t *testing.T) {
	logger, logs := newLockedLogger()
	td, ctx := envDeliveries(t, engines[0], []Item{
		envItem("A", marked("${tok.token}")),
		envItem("SSH_AUTH_SOCK", marked("${socket("+planAgentPath+")}")),
		agentHelper(planAgentPath, planSocket, "${ssh.key}"),
	}, withLogger(logger))
	td.uses.setAlias(applyTenant, applyEnv, "tok", fakeAlias{
		Value: credential.Value{Fields: map[string][]byte{"token": []byte(envValueMarker)}},
	})

	var failures []error
	collect := func(what string) {
		_, err := td.d.Env(ctx, applyEnv)
		if err == nil {
			t.Errorf("%s did not fail Env", what)
			return
		}
		failures = append(failures, err)
	}

	td.carrier.socketAddressFn = func(context.Context, string, HelperTarget) (string, error) { return "", errFake }
	collect("a failing SocketAddress")

	td.carrier.statFn = func(context.Context, string) (CarrierInfo, error) { return CarrierInfo{}, errFake }
	collect("a failing Stat")
	td.carrier.statFn = nil

	td.uses.valueFn = func(context.Context, credential.Holder, string) (credential.Value, error) {
		return credential.Value{}, errFake
	}
	collect("a failing Value")

	td.uses.valueFn = func(context.Context, credential.Holder, string) (credential.Value, error) {
		return credential.Value{}, credential.ErrUnavailable
	}
	td.uses.snapshotFn = func(context.Context, credential.Holder) (credential.Snapshot, error) {
		return credential.Snapshot{}, errFake
	}
	collect("a failing Snapshot")

	for i, failure := range failures {
		for _, marker := range []string{envValueMarker, planTextMarker, planParamsMarker} {
			if strings.Contains(failure.Error(), marker) {
				t.Errorf("failure %d carries %q: %v", i, marker, failure)
			}
		}
	}
	for _, marker := range []string{envValueMarker, planTextMarker, planParamsMarker} {
		if strings.Contains(logs.String(), marker) {
			t.Errorf("the log carries %q: %s", marker, logs.String())
		}
	}
	if lines := linesAt(logs, "ERROR"); len(lines) != 0 {
		t.Errorf("Env logged errors: %v", lines)
	}
}
