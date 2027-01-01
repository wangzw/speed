package delivery

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/credential"
)

// answerGitGet is a git get call for host at path.
func answerGitGet(path, host string) HelperRequest {
	return HelperRequest{Path: path, Args: []string{"get"}, Stdin: []byte("protocol=https\nhost=" + host + "\n\n")}
}

// answerNoneOf returns the no-credential reply of the convention named name.
func answerNoneOf(t *testing.T, name string) HelperReply {
	t.Helper()
	p, ok := lookupValueProtocol(name)
	if !ok {
		t.Fatalf("no value convention is named %q", name)
	}
	return p.none()
}

// answerLastEntry returns the last answer audit row, failing the case when
// there is none.
func answerLastEntry(t *testing.T, a *fakeAudit) audit.Entry {
	t.Helper()
	rows := answerEntries(a)
	if len(rows) == 0 {
		t.Fatal("no answer audit row was written")
	}
	return rows[len(rows)-1]
}

// TestAnswerFindsHelperByNormalizedPath checks that a request path and a plan
// path that are equal only after cleaning find the helper item.
func TestAnswerFindsHelperByNormalizedPath(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		r.plan(t, answerEnv, false,
			answerHelperItem("/h", protocolPlain, Route{Slots: map[string]string{"value": "first"}}),
			answerHelperItem("/usr/bin/../lib/h", protocolPlain, Route{Slots: map[string]string{"value": "second"}}),
		)
		for _, c := range []struct{ path, want string }{
			{"/a/../h", "first"},
			{"/h/", "first"},
			{"/usr/lib/h", "second"},
		} {
			reply, err := r.td.d.Answer(r.ctx, answerEnv, HelperRequest{Path: c.path})
			if err != nil {
				t.Errorf("Answer(%q): %v", c.path, err)
				continue
			}
			answerExpectReply(t, c.path, reply, HelperReply{Stdout: []byte(c.want)})
		}
	})
}

// TestAnswerUnknownHelperPath checks that a path that is no helper item of the
// plan answers ErrNotFound without calling the core, auditing or counting.
func TestAnswerUnknownHelperPath(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		r.plan(t, answerEnv, false,
			answerHelperItem("/h", protocolPlain, Route{Slots: map[string]string{"value": "${a.f}"}}),
			Item{File: &FileTarget{Path: "/f"}, Value: "${a.f}"},
		)
		for _, p := range []string{"/f", "/x", "", "/h/x"} {
			if _, err := r.td.d.Answer(r.ctx, answerEnv, HelperRequest{Path: p}); !errors.Is(err, ErrNotFound) {
				t.Errorf("Answer(%q) = %v, want ErrNotFound", p, err)
			}
		}
		r.expectQuiet(t, "an unknown helper path")
	})
}

// TestAnswerEnvironmentWithoutPlan checks that an environment without a plan
// row, or with a row that never held a plan, answers ErrNotFound.
func TestAnswerEnvironmentWithoutPlan(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		if _, err := r.td.d.Answer(r.ctx, answerEnv, HelperRequest{Path: "/h"}); !errors.Is(err, ErrNotFound) {
			t.Errorf("no row: Answer = %v, want ErrNotFound", err)
		}
		bare := tablesBarePlanRow(tablesTestTenant, answerEnv.Kind, answerEnv.ID)
		tablesMustCreate(t, r.td.database, "a row that never held a plan", &bare)
		if _, err := r.td.d.Answer(r.ctx, answerEnv, HelperRequest{Path: "/h"}); !errors.Is(err, ErrNotFound) {
			t.Errorf("a row without a plan: Answer = %v, want ErrNotFound", err)
		}
		r.expectQuiet(t, "no plan")
	})
}

// TestAnswerWithoutTenant checks that a context without a tenant answers
// ErrNotFound.
func TestAnswerWithoutTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		r.plan(t, answerEnv, false, answerHelperItem("/h", protocolPlain, Route{Slots: map[string]string{"value": "x"}}))
		if _, err := r.td.d.Answer(t.Context(), answerEnv, HelperRequest{Path: "/h"}); !errors.Is(err, ErrNotFound) {
			t.Errorf("Answer without a tenant = %v, want ErrNotFound", err)
		}
		r.expectQuiet(t, "no tenant")
	})
}

// TestAnswerUnregisteredCarrierKind checks that an environment of a kind no
// carrier is registered for answers ErrUnsupported.
func TestAnswerUnregisteredCarrierKind(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		env := credential.Holder{Kind: "unregistered", ID: "env-1"}
		r.plan(t, env, false, answerHelperItem("/h", protocolPlain, Route{Slots: map[string]string{"value": "x"}}))
		if _, err := r.td.d.Answer(r.ctx, env, HelperRequest{Path: "/h"}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("Answer for an unregistered kind = %v, want ErrUnsupported", err)
		}
		r.expectQuiet(t, "an unregistered kind")
	})
}

// TestAnswerTenantIsolation checks that the plan of an environment in another
// tenant is not found.
func TestAnswerTenantIsolation(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		other := r.td.enter(t, string(tablesOtherTenant))
		answerWritePlan(t, r.td.database, tablesOtherTenant, answerEnv,
			Plan{Items: []Item{answerHelperItem("/h", protocolPlain, Route{Slots: map[string]string{"value": "x"}})}}, false)
		if _, err := r.td.d.Answer(r.ctx, answerEnv, HelperRequest{Path: "/h"}); !errors.Is(err, ErrNotFound) {
			t.Errorf("Answer from another tenant = %v, want ErrNotFound", err)
		}
		r.expectQuiet(t, "another tenant")
		reply, err := r.td.d.Answer(other, answerEnv, HelperRequest{Path: "/h"})
		if err != nil {
			t.Fatalf("Answer in the owning tenant: %v", err)
		}
		answerExpectReply(t, "the owning tenant", reply, HelperReply{Stdout: []byte("x")})
	})
}

// TestAnswerWithdrawnAnswersNoCredential checks that a withdrawn environment
// answers every value convention with its no-credential reply, without calling
// the core, and audits the answer as no credential.
func TestAnswerWithdrawnAnswersNoCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		answerSnapshotValue(r.td.uses, answerEnv, "a", answerFields("f", "v"))
		r.plan(t, answerEnv, true,
			answerHelperItem("/git", protocolGit, Route{Slots: map[string]string{"password": "${a.f}"}}),
			answerHelperItem("/aws", protocolAWS, Route{Slots: map[string]string{"AccessKeyId": "${a.f}"}}),
			answerHelperItem("/docker", protocolDocker, Route{Slots: map[string]string{"Secret": "${a.f}"}}),
			answerHelperItem("/plain", protocolPlain, Route{Slots: map[string]string{"value": "${a.f}"}}),
		)
		calls := []struct {
			protocol string
			req      HelperRequest
		}{
			{protocolGit, answerGitGet("/git", "github.com")},
			{protocolAWS, HelperRequest{Path: "/aws"}},
			{protocolDocker, HelperRequest{Path: "/docker", Args: []string{"get"}, Stdin: []byte("https://registry.example\n")}},
			{protocolPlain, HelperRequest{Path: "/plain"}},
		}
		for _, c := range calls {
			reply, err := r.td.d.Answer(r.ctx, answerEnv, c.req)
			if err != nil {
				t.Errorf("%s: Answer: %v", c.protocol, err)
				continue
			}
			answerExpectReply(t, c.protocol, reply, answerNoneOf(t, c.protocol))
			got := answerLastEntry(t, r.td.audit)
			if got.Outcome != auditNoCredential || got.Detail[auditProtocolKey] != c.protocol {
				t.Errorf("%s: the audit row is %+v, want no-credential for the convention", c.protocol, got)
			}
			if _, ok := got.Detail[auditAliasesKey]; ok {
				t.Errorf("%s: the audit row of a withdrawn environment names aliases", c.protocol)
			}
		}
		if n := r.td.uses.snapshotCalls.count() + r.td.uses.valueCalls.count(); n != 0 {
			t.Errorf("the core was called %d times for a withdrawn environment", n)
		}
	})
}

// TestAnswerSSHAgentGoesToAgentAnswerer checks that an ssh-agent item is
// answered by the agent seam with the withdrawn mark as it is, and that Answer
// neither audits nor counts it.
func TestAnswerSSHAgentGoesToAgentAnswerer(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		agent := HelperTarget{
			Path:     "/run/agent",
			Protocol: protocolSSHAgent,
			Socket:   "/run/agent.sock",
			Routes:   []Route{{Slots: map[string]string{"key": "${k.key}"}}},
		}
		withdrawnEnv := credential.Holder{Kind: fakeCarrierKind, ID: "env-2"}
		r.plan(t, answerEnv, false, Item{Helper: &agent})
		r.plan(t, withdrawnEnv, true, Item{Helper: &agent})
		scripted := HelperReply{Stdout: []byte{12}, ExitCode: 0}
		r.td.agent.answerAgentFn = func(context.Context, Environment, HelperTarget, bool, HelperRequest) (HelperReply, error) {
			return scripted, nil
		}
		req := HelperRequest{Path: "/run/../run/agent", Stdin: []byte{11}, HostKey: []byte{1}}
		for _, env := range []Environment{answerEnv, withdrawnEnv} {
			reply, err := r.td.d.Answer(r.ctx, env, req)
			if err != nil {
				t.Fatalf("Answer for %s: %v", env.ID, err)
			}
			answerExpectReply(t, env.ID, reply, scripted)
		}
		got := r.td.agent.answerAgentCalls.all()
		want := []fakeAnswerAgentCall{
			{Env: answerEnv, Helper: agent, Withdrawn: false, Request: req},
			{Env: withdrawnEnv, Helper: agent, Withdrawn: true, Request: req},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("the agent seam got %d calls that differ from the two expected", len(got))
		}
		r.expectQuiet(t, "ssh-agent")
	})
}

// TestAnswerFirstMatchingRoute checks that the first route whose host matches
// or is empty answers, so the order of the routes decides.
func TestAnswerFirstMatchingRoute(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		specific := Route{Host: "https://GitHub.com/org", Slots: map[string]string{"username": "specific"}}
		fallback := Route{Slots: map[string]string{"username": "fallback"}}
		later := Route{Host: "github.com", Slots: map[string]string{"username": "later"}}
		r.plan(t, answerEnv, false,
			answerHelperItem("/specific-first", protocolGit, specific, fallback, later),
			answerHelperItem("/fallback-first", protocolGit, fallback, specific),
		)
		for _, c := range []struct{ path, host, want string }{
			{"/specific-first", "github.com", "username=specific\n"},
			{"/specific-first", "GITHUB.COM", "username=specific\n"},
			{"/specific-first", "gitlab.com", "username=fallback\n"},
			{"/fallback-first", "github.com", "username=fallback\n"},
		} {
			reply, err := r.td.d.Answer(r.ctx, answerEnv, answerGitGet(c.path, c.host))
			if err != nil {
				t.Errorf("%s for %s: %v", c.path, c.host, err)
				continue
			}
			answerExpectReply(t, c.path+" for "+c.host, reply, HelperReply{Stdout: []byte(c.want)})
		}
	})
}

// TestAnswerNoRouteMatches checks that a fetch no route matches answers no
// credential and is audited with the host and without aliases, and that a
// convention without a host matches only a route without one.
func TestAnswerNoRouteMatches(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		r.plan(t, answerEnv, false,
			answerHelperItem("/git", protocolGit, Route{Host: "github.com", Slots: map[string]string{"password": "${a.f}"}}),
			answerHelperItem("/aws", protocolAWS, Route{Host: "github.com", Slots: map[string]string{"AccessKeyId": "x"}}),
		)
		reply, err := r.td.d.Answer(r.ctx, answerEnv, answerGitGet("/git", "GitLab.com"))
		if err != nil {
			t.Fatalf("git: Answer: %v", err)
		}
		answerExpectReply(t, "git", reply, answerNoneOf(t, protocolGit))
		got := answerLastEntry(t, r.td.audit)
		wantDetail := map[string]string{auditPathKey: "/git", auditProtocolKey: protocolGit, auditHostKey: "gitlab.com"}
		if got.Outcome != auditNoCredential || !maps.Equal(got.Detail, wantDetail) {
			t.Errorf("git: the audit row is %+v, want no-credential with %v", got, wantDetail)
		}

		reply, err = r.td.d.Answer(r.ctx, answerEnv, HelperRequest{Path: "/aws"})
		if err != nil {
			t.Fatalf("aws: Answer: %v", err)
		}
		answerExpectReply(t, "aws", reply, answerNoneOf(t, protocolAWS))
		got = answerLastEntry(t, r.td.audit)
		wantDetail = map[string]string{auditPathKey: "/aws", auditProtocolKey: protocolAWS}
		if got.Outcome != auditNoCredential || !maps.Equal(got.Detail, wantDetail) {
			t.Errorf("aws: the audit row is %+v, want no-credential with %v", got, wantDetail)
		}
		if n := r.td.uses.snapshotCalls.count(); n != 0 {
			t.Errorf("Snapshot was called %d times without a matching route", n)
		}
	})
}

// TestAnswerUsesSnapshotValues checks that values the snapshot holds, under
// OutcomeValue or OutcomeKeep, answer without calling Value.
func TestAnswerUsesSnapshotValues(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		user := answerFields("user", "U")
		user.ExpiresAt = &answerExpiry
		token := answerFields("token", "T")
		answerSnapshotValue(r.td.uses, answerEnv, "a", user)
		r.td.uses.setAlias(string(tablesTestTenant), answerEnv, "b", fakeAlias{State: credential.UseState{Outcome: credential.OutcomeKeep, Value: token}})
		r.plan(t, answerEnv, false, answerHelperItem("/git", protocolGit,
			Route{Slots: map[string]string{"username": "${a.user}", "password": "${b.token}"}}))
		reply, err := r.td.d.Answer(r.ctx, answerEnv, answerGitGet("/git", "github.com"))
		if err != nil {
			t.Fatalf("Answer: %v", err)
		}
		answerExpectReply(t, "git", reply, HelperReply{Stdout: []byte("username=U\npassword=T\npassword_expiry_utc=1798689600\n")})
		if n := r.td.uses.snapshotCalls.count(); n != 1 {
			t.Errorf("Snapshot was called %d times, want once", n)
		}
		if n := r.td.uses.valueCalls.count(); n != 0 {
			t.Errorf("Value was called %d times although the snapshot held both values", n)
		}
	})
}

// TestAnswerCallsValueWithoutUnexpiredValue checks that Value is called for
// each alias the snapshot holds no value for, that its result answers, and
// that the earliest expiry among the values is written.
func TestAnswerCallsValueWithoutUnexpiredValue(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		later := answerExpiry.Add(time.Hour)
		x, y, z := answerFields("x", "X"), answerFields("y", "Y"), answerFields("z", "Z")
		x.ExpiresAt, y.ExpiresAt = &later, &answerExpiry
		answerFetchValue(r.td.uses, answerEnv, "a", credential.UseState{Outcome: credential.OutcomeNone, Reason: credential.ReasonPending}, x, nil)
		answerFetchValue(r.td.uses, answerEnv, "b", credential.UseState{Outcome: credential.OutcomeKeep}, y, nil)
		answerFetchValue(r.td.uses, answerEnv, "c", credential.UseState{}, z, nil)
		r.td.uses.snapshotFn = func(context.Context, credential.Holder) (credential.Snapshot, error) {
			return credential.Snapshot{Uses: map[string]credential.UseState{
				"a": {Outcome: credential.OutcomeNone, Reason: credential.ReasonPending},
				"b": {Outcome: credential.OutcomeKeep},
			}}, nil
		}
		r.plan(t, answerEnv, false, answerHelperItem("/aws", protocolAWS, Route{Slots: map[string]string{
			"AccessKeyId": "${a.x}", "SecretAccessKey": "${b.y}", "SessionToken": "${c.z}",
		}}))
		reply, err := r.td.d.Answer(r.ctx, answerEnv, HelperRequest{Path: "/aws"})
		if err != nil {
			t.Fatalf("Answer: %v", err)
		}
		answerExpectReply(t, "aws", reply, HelperReply{Stdout: []byte(
			`{"Version":1,"AccessKeyId":"X","SecretAccessKey":"Y","SessionToken":"Z","Expiration":"2026-12-31T04:00:00Z"}` + "\n")})
		var aliases []string
		for _, c := range r.td.uses.valueCalls.all() {
			if c.Holder != answerEnv {
				t.Errorf("Value was called for %s:%s", c.Holder.Kind, c.Holder.ID)
			}
			aliases = append(aliases, c.Alias)
		}
		if !slices.Equal(aliases, []string{"a", "b", "c"}) {
			t.Errorf("Value was called for %v, want a, b and c once each", aliases)
		}
	})
}

// TestAnswerAliasUnavailableIsNoCredential checks that each sentinel of the
// core, from Value or from Snapshot, answers no credential and is audited as
// unavailable.
func TestAnswerAliasUnavailableIsNoCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		r.plan(t, answerEnv, false, answerHelperItem("/plain", protocolPlain, Route{Slots: map[string]string{"value": "${a.f}"}}))
		check := func(name string) {
			t.Helper()
			reply, err := r.td.d.Answer(r.ctx, answerEnv, HelperRequest{Path: "/plain"})
			if err != nil {
				t.Errorf("%s: Answer: %v", name, err)
				return
			}
			answerExpectReply(t, name, reply, answerNoneOf(t, protocolPlain))
			got := answerLastEntry(t, r.td.audit)
			if got.Outcome != audit.OutcomeFailed || got.Detail[auditAliasesKey] != "a" {
				t.Errorf("%s: the audit row is %+v, want failed naming alias a", name, got)
			}
		}
		for _, sentinel := range answerAliasErrors {
			answerFetchValue(r.td.uses, answerEnv, "a", credential.UseState{Outcome: credential.OutcomeNone},
				credential.Value{}, fmt.Errorf("%w: alias a", sentinel))
			check("Value answering " + sentinel.Error())
		}
		r.td.uses.snapshotFn = func(context.Context, credential.Holder) (credential.Snapshot, error) {
			return credential.Snapshot{}, fmt.Errorf("%w: the holder", credential.ErrNotFound)
		}
		check("Snapshot answering ErrNotFound")
		if got, want := answerRequestCounts(t, r.reader), map[string]int64{"plain/failed": 6}; !maps.Equal(got, want) {
			t.Errorf("counted %v, want %v", got, want)
		}
	})
}

// TestAnswerOtherErrorsReturned checks that an error of the core that is not
// one of its sentinels fails Answer and is audited as unavailable.
func TestAnswerOtherErrorsReturned(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		r.plan(t, answerEnv, false, answerHelperItem("/plain", protocolPlain, Route{Slots: map[string]string{"value": "${a.f}"}}))
		check := func(name string, want error) {
			t.Helper()
			reply, err := r.td.d.Answer(r.ctx, answerEnv, HelperRequest{Path: "/plain"})
			if !errors.Is(err, want) || errors.Is(err, ErrNotFound) {
				t.Errorf("%s: Answer = %v, want an error wrapping %v alone", name, err, want)
			}
			if len(reply.Stdout) != 0 || reply.ExitCode != 0 {
				t.Errorf("%s: Answer returned a reply together with its error", name)
			}
			if got := answerLastEntry(t, r.td.audit); got.Outcome != audit.OutcomeFailed || got.Detail[auditAliasesKey] != "a" {
				t.Errorf("%s: the audit row is %+v, want failed naming alias a", name, got)
			}
		}
		answerFetchValue(r.td.uses, answerEnv, "a", credential.UseState{Outcome: credential.OutcomeNone}, credential.Value{}, errAnswerBackend)
		check("Value failing", errAnswerBackend)
		answerFetchValue(r.td.uses, answerEnv, "a", credential.UseState{Outcome: credential.OutcomeNone}, credential.Value{}, context.Canceled)
		check("Value ending with the context", context.Canceled)
		r.td.uses.snapshotFn = func(context.Context, credential.Holder) (credential.Snapshot, error) {
			return credential.Snapshot{}, errAnswerBackend
		}
		check("Snapshot failing", errAnswerBackend)
		if got, want := answerRequestCounts(t, r.reader), map[string]int64{"plain/failed": 3}; !maps.Equal(got, want) {
			t.Errorf("counted %v, want %v", got, want)
		}
	})
}

// TestAnswerMissingFieldIsNoCredential checks that a value without the field a
// slot names, and git content with a line break or a NUL, answer no
// credential and are audited as unavailable.
func TestAnswerMissingFieldIsNoCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		r.plan(t, answerEnv, false,
			answerHelperItem("/plain", protocolPlain, Route{Slots: map[string]string{"value": "${a.missing}"}}),
			answerHelperItem("/git", protocolGit, Route{Slots: map[string]string{"username": "u", "password": "${a.f}"}}),
		)
		cases := []struct {
			name, protocol, content string
			req                     HelperRequest
		}{
			{"a missing field", protocolPlain, "v", HelperRequest{Path: "/plain"}},
			{"a line break", protocolGit, "v\nhost=other", answerGitGet("/git", "github.com")},
			{"a NUL", protocolGit, "v\x00w", answerGitGet("/git", "github.com")},
		}
		for _, c := range cases {
			answerSnapshotValue(r.td.uses, answerEnv, "a", answerFields("f", c.content))
			reply, err := r.td.d.Answer(r.ctx, answerEnv, c.req)
			if err != nil {
				t.Errorf("%s: Answer: %v", c.name, err)
				continue
			}
			answerExpectReply(t, c.name, reply, answerNoneOf(t, c.protocol))
			if got := answerLastEntry(t, r.td.audit); got.Outcome != audit.OutcomeFailed {
				t.Errorf("%s: the audit outcome is %q, want failed", c.name, got.Outcome)
			}
		}
	})
}

// TestAnswerRendersRootAndSocket checks that ${root} asks the carrier for the
// root only when a slot holds it, that ${socket(…)} asks for the address of
// the ssh-agent item it names, and that a failure of either fails Answer.
func TestAnswerRendersRootAndSocket(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		agent := HelperTarget{Path: "/run/agent", Protocol: protocolSSHAgent, Socket: "/run/agent.sock"}
		r.plan(t, answerEnv, false,
			Item{Helper: &agent},
			answerHelperItem("/root", protocolPlain, Route{Slots: map[string]string{"value": "${root}/cfg"}}),
			answerHelperItem("/text", protocolPlain, Route{Slots: map[string]string{"value": "text"}}),
			answerHelperItem("/socket", protocolPlain, Route{Slots: map[string]string{"value": "${socket(/run/x/../agent)}"}}),
			answerHelperItem("/stray", protocolPlain, Route{Slots: map[string]string{"value": "${socket(/root)}"}}),
		)
		carrier := r.td.carrier
		answer := func(path string) (HelperReply, error) {
			return r.td.d.Answer(r.ctx, answerEnv, HelperRequest{Path: path})
		}

		reply, err := answer("/root")
		if err != nil {
			t.Fatalf("/root: %v", err)
		}
		answerExpectReply(t, "/root", reply, HelperReply{Stdout: []byte(fakeCarrierRoot + "/cfg")})
		if _, err = answer("/text"); err != nil {
			t.Fatalf("/text: %v", err)
		}
		if got := carrier.statCalls.all(); !slices.Equal(got, []string{answerEnv.ID}) {
			t.Errorf("Stat was called for %v, want once for the slot with ${root}", got)
		}

		reply, err = answer("/socket")
		if err != nil {
			t.Fatalf("/socket: %v", err)
		}
		answerExpectReply(t, "/socket", reply, HelperReply{Stdout: []byte(fakeCarrierAddress)})
		if got := carrier.socketAddressCalls.all(); !reflect.DeepEqual(got, []fakeSocketCall{{ID: answerEnv.ID, Helper: agent}}) {
			t.Errorf("SocketAddress calls = %+v, want one for the ssh-agent item", got)
		}
		if _, err = answer("/stray"); err == nil {
			t.Error("a socket naming an item that is not ssh-agent answered without an error")
		}

		carrier.statFn = func(context.Context, string) (CarrierInfo, error) { return CarrierInfo{}, errAnswerBackend }
		carrier.socketAddressFn = func(context.Context, string, HelperTarget) (string, error) { return "", errAnswerBackend }
		for _, path := range []string{"/root", "/socket"} {
			if _, err = answer(path); !errors.Is(err, errAnswerBackend) {
				t.Errorf("%s with a failing carrier = %v, want its error", path, err)
			}
			if got := answerLastEntry(t, r.td.audit); got.Outcome != audit.OutcomeFailed {
				t.Errorf("%s with a failing carrier: the audit outcome is %q, want failed", path, got.Outcome)
			}
		}
	})
}

// TestAnswerPlainTextSkipsCore checks that slots without references answer
// without calling the core and are audited as given without aliases.
func TestAnswerPlainTextSkipsCore(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		r.plan(t, answerEnv, false,
			answerHelperItem("/plain", protocolPlain, Route{Slots: map[string]string{"value": "literal"}}),
			answerHelperItem("/git", protocolGit, Route{Slots: map[string]string{"username": "bot", "password": "static"}}),
		)
		reply, err := r.td.d.Answer(r.ctx, answerEnv, HelperRequest{Path: "/plain"})
		if err != nil {
			t.Fatalf("plain: %v", err)
		}
		answerExpectReply(t, "plain", reply, HelperReply{Stdout: []byte("literal")})
		reply, err = r.td.d.Answer(r.ctx, answerEnv, answerGitGet("/git", "github.com"))
		if err != nil {
			t.Fatalf("git: %v", err)
		}
		answerExpectReply(t, "git", reply, HelperReply{Stdout: []byte("username=bot\npassword=static\n")})
		if n := r.td.uses.snapshotCalls.count() + r.td.uses.valueCalls.count(); n != 0 {
			t.Errorf("the core was called %d times for slots without references", n)
		}
		for _, got := range answerEntries(r.td.audit) {
			if _, ok := got.Detail[auditAliasesKey]; got.Outcome != audit.OutcomeSuccess || ok {
				t.Errorf("the audit row is %+v, want success without aliases", got)
			}
		}
	})
}

// TestAnswerAuditsFetchCallsOnly checks that store, erase, list and unknown
// actions are answered under their convention without calling the core,
// auditing or counting.
func TestAnswerAuditsFetchCallsOnly(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		r.plan(t, answerEnv, false,
			answerHelperItem("/git", protocolGit, Route{Slots: map[string]string{"password": "${a.f}"}}),
			answerHelperItem("/docker", protocolDocker, Route{Slots: map[string]string{"Secret": "${a.f}"}}),
		)
		stdin := []byte("protocol=https\nhost=github.com\nusername=u\npassword=p\n\n")
		cases := []struct {
			name string
			req  HelperRequest
			want HelperReply
		}{
			{"git store", HelperRequest{Path: "/git", Args: []string{"store"}, Stdin: stdin}, HelperReply{}},
			{"git erase", HelperRequest{Path: "/git", Args: []string{"erase"}, Stdin: stdin}, HelperReply{}},
			{"git unknown", HelperRequest{Path: "/git", Args: []string{"capability"}}, HelperReply{}},
			{"git without arguments", HelperRequest{Path: "/git"}, HelperReply{}},
			{"docker store", HelperRequest{Path: "/docker", Args: []string{"store"}, Stdin: []byte(`{"ServerURL":"r"}`)}, HelperReply{}},
			{"docker erase", HelperRequest{Path: "/docker", Args: []string{"erase"}, Stdin: []byte("r")}, HelperReply{}},
			{"docker list", HelperRequest{Path: "/docker", Args: []string{"list"}}, HelperReply{Stdout: []byte("{}\n")}},
			{"docker unknown", HelperRequest{Path: "/docker", Args: []string{"version"}}, HelperReply{ExitCode: 1}},
			{"docker without arguments", HelperRequest{Path: "/docker"}, HelperReply{ExitCode: 1}},
		}
		for _, c := range cases {
			reply, err := r.td.d.Answer(r.ctx, answerEnv, c.req)
			if err != nil {
				t.Errorf("%s: Answer: %v", c.name, err)
				continue
			}
			answerExpectReply(t, c.name, reply, c.want)
		}
		r.expectQuiet(t, "calls that are not fetches")
	})
}

// TestAnswerAuditRecord checks the audit row of a fetch: the plan's path, the
// convention, the aliases sorted, the normalized host, and no value.
func TestAnswerAuditRecord(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		const user, token = "answer-user-content", "answer-token-content"
		answerSnapshotValue(r.td.uses, answerEnv, "b", answerFields("user", user))
		answerSnapshotValue(r.td.uses, answerEnv, "a", answerFields("token", token))
		r.plan(t, answerEnv, false, answerHelperItem("/usr/local/bin/git-helper", protocolGit,
			Route{Host: "GitHub.com:8443", Slots: map[string]string{"username": "${b.user}", "password": "${a.token}"}}))
		if _, err := r.td.d.Answer(r.ctx, answerEnv, answerGitGet("/usr/local/bin/../bin/git-helper", "GITHUB.com:8443")); err != nil {
			t.Fatalf("Answer: %v", err)
		}
		rows := answerEntries(r.td.audit)
		if len(rows) != 1 {
			t.Fatalf("%d answer audit rows were written, want one", len(rows))
		}
		got := rows[0]
		want := audit.Entry{
			Action:  auditHelperAnswered,
			Object:  answerEnv.Kind + ":" + answerEnv.ID,
			Outcome: audit.OutcomeSuccess,
			Detail: map[string]string{
				auditPathKey:     "/usr/local/bin/git-helper",
				auditProtocolKey: protocolGit,
				auditAliasesKey:  "a,b",
				auditHostKey:     "github.com:8443",
			},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("the audit row is %+v, want %+v", got, want)
		}
		for key, v := range got.Detail {
			if strings.Contains(v, user) || strings.Contains(v, token) {
				t.Errorf("the audit detail %s carries a value", key)
			}
		}
	})
}

// TestAnswerRecordsHelperRequests checks that each fetch is counted once under
// its convention with the outcome of its audit row, and nothing else is.
func TestAnswerRecordsHelperRequests(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newAnswerRig(t, e)
		answerSnapshotValue(r.td.uses, answerEnv, "a", answerFields("f", "v"))
		r.plan(t, answerEnv, false,
			answerHelperItem("/git", protocolGit, Route{Host: "github.com", Slots: map[string]string{"password": "${a.f}"}}),
			answerHelperItem("/given", protocolPlain, Route{Slots: map[string]string{"value": "${a.f}"}}),
			answerHelperItem("/failed", protocolPlain, Route{Slots: map[string]string{"value": "${a.missing}"}}),
			answerHelperItem("/docker", protocolDocker, Route{Slots: map[string]string{"Secret": "${a.f}"}}),
			Item{Helper: &HelperTarget{Path: "/agent", Protocol: protocolSSHAgent, Socket: "/agent.sock"}},
		)
		for _, req := range []HelperRequest{
			answerGitGet("/git", "github.com"),
			answerGitGet("/git", "gitlab.com"),
			{Path: "/failed"},
			{Path: "/given"},
			{Path: "/given"},
			{Path: "/docker", Args: []string{"list"}},
			{Path: "/agent", Stdin: []byte{11}},
		} {
			if _, err := r.td.d.Answer(r.ctx, answerEnv, req); err != nil {
				t.Fatalf("Answer(%s): %v", req.Path, err)
			}
		}
		want := map[string]int64{
			"git-credential/success":       1,
			"git-credential/no-credential": 1,
			"plain/failed":                 1,
			"plain/success":                2,
		}
		if got := answerRequestCounts(t, r.reader); !maps.Equal(got, want) {
			t.Errorf("counted %v, want %v", got, want)
		}
		var outcomes []string
		for _, row := range answerEntries(r.td.audit) {
			outcomes = append(outcomes, row.Outcome)
		}
		wantOutcomes := []string{audit.OutcomeSuccess, auditNoCredential, audit.OutcomeFailed, audit.OutcomeSuccess, audit.OutcomeSuccess}
		if !slices.Equal(outcomes, wantOutcomes) {
			t.Errorf("the audit outcomes are %v, want %v", outcomes, wantOutcomes)
		}
	})
}

// TestAnswerAfterApplyDropsTheHelperItem checks that once an Apply has replaced
// a plan with one that no longer holds a helper item, Answer for that item's
// path answers ErrNotFound with the zero reply, for the value conventions and
// for ssh-agent alike, without asking the core, auditing or counting.
func TestAnswerAfterApplyDropsTheHelperItem(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		reader, meter := readerFor(t)
		td, ctx := applyDeliveries(t, e, withMeter(meter))
		mustApply(t, td, ctx, validPlan())
		_, held, _ := applyStored(t, td, applyEnv)
		if len(held.Items) != len(validPlan().Items) {
			t.Fatalf("the first plan holds %d items, want %d", len(held.Items), len(validPlan().Items))
		}

		mustApply(t, td, ctx, withItems(validPlan(), envItem("TOKEN", marked("${tok.token}"))))
		_, kept, _ := applyStored(t, td, applyEnv)
		if len(kept.Items) != 1 {
			t.Fatalf("the second plan holds %d items, want 1", len(kept.Items))
		}

		reads := td.uses.snapshotCalls.count() + td.uses.valueCalls.count()
		for _, path := range []string{planHelperPath, planAgentPath} {
			reply, err := td.d.Answer(ctx, applyEnv, HelperRequest{Path: path, Args: []string{"get"}})
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("Answer(%q) = %v, want ErrNotFound", path, err)
			}
			if !reflect.DeepEqual(reply, HelperReply{}) {
				t.Errorf("Answer(%q) replied %d bytes with exit %d, want the zero reply", path, len(reply.Stdout), reply.ExitCode)
			}
		}
		if n := td.uses.snapshotCalls.count() + td.uses.valueCalls.count(); n != reads {
			t.Errorf("the core was called %d more times", n-reads)
		}
		if rows := answerEntries(td.audit); len(rows) != 0 {
			t.Errorf("%d answer audit rows were written", len(rows))
		}
		if got := answerRequestCounts(t, reader); len(got) != 0 {
			t.Errorf("helper requests were counted: %v", got)
		}
	})
}
