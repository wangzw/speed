package login

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

type tenantSeam struct {
	platform bool
	tenants  []string
	err      error
}

func (s tenantSeam) RequiresMFA(context.Context, authn.AccountID) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	return len(s.tenants) > 0, nil
}

func (s tenantSeam) TenantsRequiringMFA(context.Context, authn.AccountID) (authn.MFARequiringTenants, error) {
	if s.err != nil {
		return authn.MFARequiringTenants{}, s.err
	}
	return authn.MFARequiringTenants{Platform: s.platform, Tenants: s.tenants}, nil
}

type tenantDescriptions struct {
	descs map[string]authn.TenantDescription
	errs  map[string]error
}

func (d tenantDescriptions) TenantDescriptionOf(_ context.Context, id string) (authn.TenantDescription, error) {
	if err := d.errs[id]; err != nil {
		return authn.TenantDescription{}, err
	}
	return d.descs[id], nil
}

// countingTenantDescriptions answers descriptions and records every read.
type countingTenantDescriptions struct {
	descs map[string]authn.TenantDescription
	asked []string
}

func (d *countingTenantDescriptions) TenantDescriptionOf(_ context.Context, id string) (authn.TenantDescription, error) {
	d.asked = append(d.asked, id)
	return d.descs[id], nil
}

func tenantEnrollmentRig(t *testing.T) *rig {
	t.Helper()
	m := &fakeMethod{name: "password"}
	m.begin = func(authn.Start) (authn.Step, error) {
		return authn.StepPrompt("credentials", nil,
			authn.Field{Name: "identifier", Kind: authn.FieldText, Required: true},
			authn.Field{Name: "password", Kind: authn.FieldPassword, Required: true, Secret: true}), nil
	}
	m.ans = func(authn.FlowState, authn.StepInput) (authn.Step, error) {
		return authn.StepProven(authn.Proof{
			Account: "acct1",
			Methods: []authn.Method{authn.MethodPassword},
		}), nil
	}
	r := newRig(t, m)
	r.allow("acct1")

	steps := 0
	r.mfa.enroll = func(_ authn.FactorKind, _ authn.StepInput) authn.Step {
		steps++
		if steps == 1 {
			return authn.StepPrompt("confirm", nil,
				authn.Field{Name: "code", Kind: authn.FieldCode, Required: true})
		}
		return authn.StepEnrolled(authn.FactorRecord{ID: "f1", Kind: authn.FactorTOTP, Status: authn.FactorActive})
	}
	calls := 0
	r.mfa.require = func() (authn.MFAOutcome, []authn.FactorRecord, error) {
		calls++
		if calls == 1 {
			return authn.MFAEnroll, nil, nil
		}
		return authn.MFAFactor, []authn.FactorRecord{
			{ID: "f1", Kind: authn.FactorTOTP, Status: authn.FactorActive},
		}, nil
	}
	return r
}

func answerStep(t *testing.T, r *rig, cookie string, seq int, step, input string) map[string]any {
	t.Helper()
	body := fmt.Sprintf(`{"seq":%d,"step":%q,"input":%s}`, seq, step, input)
	rec := r.send(http.MethodPost, "/api/v1/auth/flows/answer", body, "Cookie", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("the %s step answered %d: %s", step, rec.Code, rec.Body.String())
	}
	return decode(t, rec.Body.String())
}

func seqOf(t *testing.T, reply map[string]any) int {
	t.Helper()
	seq, ok := reply["seq"].(float64)
	if !ok {
		t.Fatalf("the reply carries no sequence number: %v", reply)
	}
	return int(seq)
}

func stateOf(t *testing.T, reply map[string]any) string {
	t.Helper()
	state, ok := reply["state"].(string)
	if !ok {
		t.Fatalf("the reply carries no state: %v", reply)
	}
	return state
}

func nextKindOf(t *testing.T, reply map[string]any) string {
	t.Helper()
	next, ok := reply["next"].(map[string]any)
	if !ok {
		t.Fatalf("the reply carries no next step: %v", reply)
	}
	kind, ok := next["kind"].(string)
	if !ok {
		t.Fatalf("the next step carries no kind: %v", next)
	}
	return kind
}

// TestATenantRequirementMakesTheLoginRegisterAndThenProveBothFactors holds that such a login registers, re-proves the password, then records a multi-factor session.
func TestATenantRequirementMakesTheLoginRegisterAndThenProveBothFactors(t *testing.T) {
	r := tenantEnrollmentRig(t)
	r.p.tenantMFA = tenantSeam{tenants: []string{"t-acme"}}
	var second *authn.Pass
	r.mfa.assure = func(_ authn.Proof, s *authn.Pass) authn.MFAResult {
		second = s
		if s == nil {
			return authn.MFAResult{Assurance: authn.AssuranceSingle}
		}
		return authn.MFAResult{Assurance: authn.AssuranceMulti}
	}

	start := r.send(http.MethodPost, "/api/v1/auth/flows", `{"method":"password"}`)
	if start.Code != http.StatusOK {
		t.Fatalf("the start answered %d: %s", start.Code, start.Body.String())
	}
	cookie := flowCookie(t, start)
	started := decode(t, start.Body.String())

	rec := answerStep(t, r, cookie, seqOf(t, started), "answer", `{}`)
	if got := stateOf(t, rec); got != stateEnroll {
		t.Fatalf("the first factor left the flow at %q, want enroll", got)
	}
	if got := nextKindOf(t, rec); got != nextEnroll {
		t.Fatalf("the flow asked for %q after enrolling, want enroll", got)
	}

	rec = answerStep(t, r, cookie, seqOf(t, rec), "enroll", `{"kind":"totp"}`)
	if got := stateOf(t, rec); got != stateEnroll {
		t.Fatalf("the registration's first step left the flow at %q, want enroll", got)
	}

	rec = answerStep(t, r, cookie, seqOf(t, rec), "enroll", `{"code":"123456"}`)
	if got := stateOf(t, rec); got != stateReprove {
		t.Fatalf("completing the registration left the flow at %q, want reprove: the tenant requirement makes the login prove the password again", got)
	}
	if got := nextKindOf(t, rec); got != nextChallenge {
		t.Fatalf("the reprove step asked for %q, want challenge", got)
	}

	rec = answerStep(t, r, cookie, seqOf(t, rec), "answer", `{"identifier":"acct1","password":"secret"}`)
	if got := stateOf(t, rec); got != stateSecond {
		t.Fatalf("proving the password again left the flow at %q, want second", got)
	}
	if got := nextKindOf(t, rec); got != nextFactor {
		t.Fatalf("the re-proof asked for %q, want factor", got)
	}

	rec = answerStep(t, r, cookie, seqOf(t, rec), "factor", `{"factor":"f1"}`)
	if got := stateOf(t, rec); got != stateSecond {
		t.Fatalf("starting the factor's challenge left the flow at %q, want second", got)
	}

	rec = answerStep(t, r, cookie, seqOf(t, rec), "factor", `{"factor":"f1","code":"123456"}`)
	if got := stateOf(t, rec); got != stateReady {
		t.Fatalf("the second factor left the flow at %q, want ready", got)
	}

	done := answerStep(t, r, cookie, seqOf(t, rec), "complete", `{}`)
	if got := stateOf(t, done); got != stateAuthenticated {
		t.Fatalf("the completion answered %q, want authenticated", got)
	}
	if len(r.sessions.created) != 1 {
		t.Fatalf("the completion created %d sessions, want one", len(r.sessions.created))
	}
	if got := r.sessions.created[0].Assurance; got != authn.AssuranceMulti {
		t.Errorf("the session's assurance is %v, want multi: the password and the new factor were both proved", got)
	}
	if second == nil {
		t.Fatal("the completion composed the assurance from no second factor; the newly registered factor was never used")
	}
	if got := second.Methods; len(got) != 1 || got[0] != authn.MethodTOTP {
		t.Errorf("the second factor's methods are %v, want [totp]", got)
	}
}

// TestAnEnrollmentWithoutATenantRequirementCompletesSingle holds that without a tenant requirement the login completes as a single factor once the registration lands.
func TestAnEnrollmentWithoutATenantRequirementCompletesSingle(t *testing.T) {
	r := tenantEnrollmentRig(t)
	r.p.tenantMFA = tenantSeam{}
	var second *authn.Pass
	r.mfa.assure = func(_ authn.Proof, s *authn.Pass) authn.MFAResult {
		second = s
		return authn.MFAResult{Assurance: authn.AssuranceSingle}
	}

	start := r.send(http.MethodPost, "/api/v1/auth/flows", `{"method":"password"}`)
	if start.Code != http.StatusOK {
		t.Fatalf("the start answered %d: %s", start.Code, start.Body.String())
	}
	cookie := flowCookie(t, start)
	rec := answerStep(t, r, cookie, seqOf(t, decode(t, start.Body.String())), "answer", `{}`)
	rec = answerStep(t, r, cookie, seqOf(t, rec), "enroll", `{"kind":"totp"}`)
	rec = answerStep(t, r, cookie, seqOf(t, rec), "enroll", `{"code":"123456"}`)
	if got := stateOf(t, rec); got != stateReady {
		t.Fatalf("the registration left the flow at %q, want ready: no tenant requires a factor", got)
	}
	if got := nextKindOf(t, rec); got != nextComplete {
		t.Fatalf("the flow asked for %q, want complete", got)
	}
	done := answerStep(t, r, cookie, seqOf(t, rec), "complete", `{}`)
	if got := stateOf(t, done); got != stateAuthenticated {
		t.Fatalf("the completion answered %q, want authenticated", got)
	}
	if second != nil {
		t.Errorf("the completion composed the assurance from %+v, want no second factor", second)
	}
}

// TestATenantRequirementThatCannotBeReadRefusesTheLogin holds that a failed seam read never lets the login through as single-factor.
func TestATenantRequirementThatCannotBeReadRefusesTheLogin(t *testing.T) {
	r := tenantEnrollmentRig(t)
	r.p.tenantMFA = tenantSeam{err: errors.New("settings unavailable")}

	start := r.send(http.MethodPost, "/api/v1/auth/flows", `{"method":"password"}`)
	if start.Code != http.StatusOK {
		t.Fatalf("the start answered %d: %s", start.Code, start.Body.String())
	}
	cookie := flowCookie(t, start)
	body := fmt.Sprintf(`{"seq":%d,"step":"answer","input":{}}`, seqOf(t, decode(t, start.Body.String())))
	rec := r.send(http.MethodPost, "/api/v1/auth/flows/answer", body, "Cookie", cookie)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("a requirement that cannot be read answered %d, want 503: %s", rec.Code, rec.Body.String())
	}
	if len(r.sessions.created) != 0 {
		t.Errorf("the login created %d sessions on a requirement it could not establish, want none", len(r.sessions.created))
	}
}

// answerToEnrollment answers the first factor and returns the reply that stops at
// the enrollment step.
func answerToEnrollment(t *testing.T, r *rig) (string, map[string]any) {
	t.Helper()
	start := r.send(http.MethodPost, "/api/v1/auth/flows", `{"method":"password"}`)
	if start.Code != http.StatusOK {
		t.Fatalf("the start answered %d: %s", start.Code, start.Body.String())
	}
	cookie := flowCookie(t, start)
	rec := answerStep(t, r, cookie, seqOf(t, decode(t, start.Body.String())), "answer", `{}`)
	if got := stateOf(t, rec); got != stateEnroll {
		t.Fatalf("the first factor left the flow at %q, want enroll", got)
	}
	return cookie, rec
}

func nextStep(t *testing.T, reply map[string]any) map[string]any {
	t.Helper()
	next, ok := reply["next"].(map[string]any)
	if !ok {
		t.Fatalf("the reply carries no next step: %v", reply)
	}
	return next
}

// TestAnEnrollmentNamesTheOrganizationsWhoseRequirementCalledIt holds that the
// enrollment step names an organization by its display name.
func TestAnEnrollmentNamesTheOrganizationsWhoseRequirementCalledIt(t *testing.T) {
	r := tenantEnrollmentRig(t)
	r.p.tenantMFA = tenantSeam{tenants: []string{"t-acme"}}
	r.p.tenantDescs = tenantDescriptions{descs: map[string]authn.TenantDescription{
		"t-acme": {Name: "acme", DisplayName: "艾克米"},
	}}

	_, rec := answerToEnrollment(t, r)
	next := nextStep(t, rec)
	got := next["organizations"]
	want := []any{map[string]any{"name": "acme", "display_name": "艾克米"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("next.organizations = %#v, want %#v", got, want)
	}
	if got, present := next["required_by_platform"]; present {
		t.Errorf("next.required_by_platform = %#v, want the member omitted when only tenant settings require multi-factor", got)
	}
}

// TestAnEnrollmentUnderThePlatformFloorMarksThePlatformWithoutNamingOrganizations
// holds that a platform-layer requirement is marked as the platform's, names no
// organization and reads no tenant description.
func TestAnEnrollmentUnderThePlatformFloorMarksThePlatformWithoutNamingOrganizations(t *testing.T) {
	r := tenantEnrollmentRig(t)
	r.p.tenantMFA = tenantSeam{platform: true, tenants: []string{"t-m678a", "t-acme", "t-system"}}
	descs := &countingTenantDescriptions{descs: map[string]authn.TenantDescription{
		"t-m678a":  {Name: "m678a"},
		"t-acme":   {Name: "acme", DisplayName: "艾克米"},
		"t-system": {Name: "system", DisplayName: "平台", System: true},
	}}
	r.p.tenantDescs = descs

	_, rec := answerToEnrollment(t, r)
	next := nextStep(t, rec)
	if got, ok := next["required_by_platform"].(bool); !ok || !got {
		t.Errorf("next.required_by_platform = %#v, want true under the platform floor", next["required_by_platform"])
	}
	if got, present := next["organizations"]; present {
		t.Errorf("next.organizations = %#v, want the member omitted under the platform floor", got)
	}
	if len(descs.asked) != 0 {
		t.Errorf("the description resolver was asked %v, want no read under the platform floor", descs.asked)
	}
}

// TestReadingTheFlowCarriesThePlatformMarkOnTheEnrollmentStep holds that the
// current-flow read returns the same platform mark as the answer.
func TestReadingTheFlowCarriesThePlatformMarkOnTheEnrollmentStep(t *testing.T) {
	r := tenantEnrollmentRig(t)
	r.p.tenantMFA = tenantSeam{platform: true, tenants: []string{"t-m678a", "t-acme"}}
	cookie, _ := answerToEnrollment(t, r)

	current := r.send(http.MethodGet, "/api/v1/auth/flows/current", "", "Cookie", cookie)
	if current.Code != http.StatusOK {
		t.Fatalf("GET flows/current answered %d: %s", current.Code, current.Body.String())
	}
	rec := decode(t, current.Body.String())
	next := nextStep(t, rec)
	if got, ok := next["required_by_platform"].(bool); !ok || !got {
		t.Errorf("next.required_by_platform = %#v, want true in the current-flow read", next["required_by_platform"])
	}
	if got, present := next["organizations"]; present {
		t.Errorf("next.organizations = %#v, want the member omitted under the platform floor", got)
	}
}

// TestAnEnrollmentWithoutATenantDescriptionResolverNamesNoOrganization holds
// that the login still stops at enrollment when the description seam is absent.
func TestAnEnrollmentWithoutATenantDescriptionResolverNamesNoOrganization(t *testing.T) {
	r := tenantEnrollmentRig(t)
	r.p.tenantMFA = tenantSeam{tenants: []string{"t-acme"}}

	_, rec := answerToEnrollment(t, r)
	if got, present := nextStep(t, rec)["organizations"]; present {
		t.Errorf("next.organizations = %#v, want the member omitted when no description resolver is assembled", got)
	}
}

// TestAnEnrollmentSkipsATenantWhoseDescriptionCannotBeRead holds that one
// unreadable description leaves that tenant out, logs a Warn and still stops at
// enrollment.
func TestAnEnrollmentSkipsATenantWhoseDescriptionCannotBeRead(t *testing.T) {
	r := tenantEnrollmentRig(t)
	var logs strings.Builder
	r.p.logger = slog.New(slog.NewTextHandler(&logs, nil))
	r.p.tenantMFA = tenantSeam{tenants: []string{"t-bad", "t-acme"}}
	r.p.tenantDescs = tenantDescriptions{
		descs: map[string]authn.TenantDescription{
			"t-acme": {Name: "acme", DisplayName: "艾克米"},
		},
		errs: map[string]error{"t-bad": errors.New("roster unavailable")},
	}

	_, rec := answerToEnrollment(t, r)
	got := nextStep(t, rec)["organizations"]
	want := []any{map[string]any{"name": "acme", "display_name": "艾克米"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("next.organizations = %#v, want %#v", got, want)
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "t-bad") {
		t.Errorf("the description read failure logged %q, want a Warn naming the tenant", logs.String())
	}
}

// TestAnEnrollmentNotCausedByATenantNamesNoOrganization holds that an
// account-level or deployment-level enrollment carries no organizations.
func TestAnEnrollmentNotCausedByATenantNamesNoOrganization(t *testing.T) {
	r := tenantEnrollmentRig(t)
	r.p.tenantMFA = tenantSeam{}
	r.p.tenantDescs = tenantDescriptions{}

	_, rec := answerToEnrollment(t, r)
	if got, present := nextStep(t, rec)["organizations"]; present {
		t.Errorf("next.organizations = %#v, want the member omitted when no tenant requires multi-factor", got)
	}
}

// TestTheReprovedPasswordMustProveTheSameAccount holds that a proof of another account at reprove is refused, so no factor is enabled for an unproved account.
func TestTheReprovedPasswordMustProveTheSameAccount(t *testing.T) {
	r := tenantEnrollmentRig(t)
	r.p.tenantMFA = tenantSeam{tenants: []string{"t-acme"}}
	r.allow("acct2")
	answers := 0
	r.p.methods["password"].(*fakeMethod).ans = func(authn.FlowState, authn.StepInput) (authn.Step, error) {
		answers++
		id := authn.AccountID("acct1")
		if answers > 1 {
			id = "acct2"
		}
		return authn.StepProven(authn.Proof{Account: id, Methods: []authn.Method{authn.MethodPassword}}), nil
	}

	start := r.send(http.MethodPost, "/api/v1/auth/flows", `{"method":"password"}`)
	if start.Code != http.StatusOK {
		t.Fatalf("the start answered %d: %s", start.Code, start.Body.String())
	}
	cookie := flowCookie(t, start)
	rec := answerStep(t, r, cookie, seqOf(t, decode(t, start.Body.String())), "answer", `{}`)
	rec = answerStep(t, r, cookie, seqOf(t, rec), "enroll", `{"kind":"totp"}`)
	rec = answerStep(t, r, cookie, seqOf(t, rec), "enroll", `{"code":"123456"}`)
	if got := stateOf(t, rec); got != stateReprove {
		t.Fatalf("the registration left the flow at %q, want reprove", got)
	}

	body := fmt.Sprintf(`{"seq":%d,"step":"answer","input":{"identifier":"acct2","password":"other"}}`, seqOf(t, rec))
	refused := r.send(http.MethodPost, "/api/v1/auth/flows/answer", body, "Cookie", cookie)
	if refused.Code != http.StatusUnauthorized {
		t.Fatalf("a reproof of another account answered %d, want 401: %s", refused.Code, refused.Body.String())
	}
	if len(r.sessions.created) != 0 {
		t.Errorf("the login created %d sessions after a reproof of another account, want none", len(r.sessions.created))
	}
}
