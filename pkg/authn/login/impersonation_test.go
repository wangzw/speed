package login

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
)

func (r *rig) impersonatedAuthenticated(actor, target authn.AccountID, session authn.SessionID) {
	r.t.Helper()
	now := time.Now()
	r.accounts.byID[actor] = authn.Account{ID: actor, Kind: authn.KindUser, Status: authn.StatusActive}
	r.accounts.byID[target] = authn.Account{ID: target, Kind: authn.KindUser, Status: authn.StatusActive}
	r.imp.grant = authn.ImpersonationGrant{
		ID: "grant-1", Actor: actor, Target: target, Tenant: "tenant-a",
		StartedAt: now, EndsAt: now.Add(30 * time.Minute),
	}
	r.imp.member[target] = true
	r.m.As(
		authntest.WithAccount(target),
		authntest.WithActor(actor),
		authntest.WithSession(session),
		authntest.WithScope("tenant-a"),
		authntest.WithMethods(authn.MethodPassword, authn.MethodTOTP),
		authntest.WithAssurance(authn.AssuranceMulti),
		authntest.WithAuthTime(now),
	)
	r.sessions.status = authn.SessionStatus{
		Active: true, Account: actor, Kind: authn.SessionBrowser,
		Methods:   []authn.Method{authn.MethodPassword, authn.MethodTOTP},
		Assurance: authn.AssuranceMulti, AuthTime: now,
		ImpersonationID: "grant-1",
	}
}

// impersonatedStepUpReady starts a step-up flow while impersonating and answers the offered factor, leaving it ready to complete.
func (r *rig) impersonatedStepUpReady() (cookie string, seq int) {
	r.t.Helper()
	r.impersonatedAuthenticated("acct-admin", "acct-target", "sid-op")
	r.mfa.outcome = authn.MFAFactor
	r.mfa.offered = []authn.FactorRecord{{
		ID: "f1", Kind: authn.FactorTOTP, Status: authn.FactorActive, ActivatedAt: time.Now().Add(-time.Hour),
	}}
	start := r.send(http.MethodPost, "/api/v1/auth/flows/authenticated", `{"purpose":"step-up"}`)
	if start.Code != http.StatusOK {
		r.t.Fatalf("POST flows/authenticated step-up answered %d: %s", start.Code, start.Body.String())
	}
	cookie = flowCookie(r.t, start)
	seq = int(decode(r.t, start.Body.String())["seq"].(float64))
	var last map[string]any
	for range 2 {
		answered := r.send(http.MethodPost, "/api/v1/auth/flows/answer",
			`{"seq":`+itoa(seq)+`,"step":"factor","input":{"factor":"f1"}}`, "Cookie", cookie)
		if answered.Code != http.StatusOK {
			r.t.Fatalf("the factor answer answered %d: %s", answered.Code, answered.Body.String())
		}
		last = decode(r.t, answered.Body.String())
		seq = int(last["seq"].(float64))
	}
	if got := stateOf(r.t, last); got != stateReady {
		r.t.Fatalf("the last factor answer left the step-up at state %q, want %q", got, stateReady)
	}
	return cookie, seq
}

// TestAnImpersonatingIdentityCannotStartAnEnrollOrLinkFlow holds that the signed-in start refuses link and enroll while impersonating without writing a flow record, and still accepts step-up.
func TestAnImpersonatingIdentityCannotStartAnEnrollOrLinkFlow(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"enroll", `{"purpose":"enroll","input":{"kind":"totp"}}`},
		{"link", `{"purpose":"link","method":"password","return_to":"/account/callback"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, &fakeMethod{name: "password"})
			r.impersonatedAuthenticated("acct-admin", "acct-target", "sid-op")

			start := r.send(http.MethodPost, "/api/v1/auth/flows/authenticated", tc.body)
			if start.Code != http.StatusForbidden {
				t.Fatalf("POST flows/authenticated %s while impersonating = %d: %s", tc.name, start.Code, start.Body.String())
			}
			if got := decode(t, start.Body.String())["type"]; got != "urn:speed:authn:impersonation-restricted" {
				t.Errorf("the refusal type = %v, want urn:speed:authn:impersonation-restricted", got)
			}
			if len(r.mfa.enrolls) != 0 {
				t.Errorf("MFA.Enroll ran %d time(s), want none", len(r.mfa.enrolls))
			}
			for _, c := range start.Result().Cookies() {
				if strings.Contains(c.Name, "authn-flow") {
					t.Errorf("the refusal set the flow cookie %q", c.Name)
				}
			}
			if got := r.kv.keys(); len(got) != 0 {
				t.Errorf("the store holds %v, want no flow record", got)
			}
			if got := r.verification.readCount(); got != 0 {
				t.Errorf("the signup state was read %d time(s), want none", got)
			}
		})
	}
	t.Run("step-up", func(t *testing.T) {
		r := newRig(t, &fakeMethod{name: "password"})
		r.impersonatedAuthenticated("acct-admin", "acct-target", "sid-op")
		r.mfa.outcome = authn.MFAFactor
		r.mfa.offered = []authn.FactorRecord{{
			ID: "f1", Kind: authn.FactorTOTP, Status: authn.FactorActive, ActivatedAt: time.Now().Add(-time.Hour),
		}}
		start := r.send(http.MethodPost, "/api/v1/auth/flows/authenticated", `{"purpose":"step-up"}`)
		if start.Code != http.StatusOK {
			t.Fatalf("POST flows/authenticated step-up while impersonating = %d: %s", start.Code, start.Body.String())
		}
	})
}

// TestAnImpersonatedStepUpAsksTheTargetsRequirementOfTheOperatorsFactors holds that the target's policy decides the requirement and the operator's factors are offered.
func TestAnImpersonatedStepUpAsksTheTargetsRequirementOfTheOperatorsFactors(t *testing.T) {
	r := newRig(t, &fakeMethod{name: "password"})
	r.impersonatedAuthenticated("acct-admin", "acct-target", "sid-op")
	r.mfa.outcome = authn.MFAFactor
	r.mfa.offered = []authn.FactorRecord{{
		ID: "f1", Kind: authn.FactorTOTP, Status: authn.FactorActive, ActivatedAt: time.Now().Add(-time.Hour),
	}}

	start := r.send(http.MethodPost, "/api/v1/auth/flows/authenticated", `{"purpose":"step-up"}`)
	if start.Code != http.StatusOK {
		t.Fatalf("POST flows/authenticated answered %d: %s", start.Code, start.Body.String())
	}
	want := requireCall{proof: "acct-admin", requirement: "acct-target"}
	if len(r.mfa.required) != 1 || r.mfa.required[0] != want {
		t.Errorf("MFA.Require was asked %+v, want the operator proving under the effective account's policy", r.mfa.required)
	}
}

// TestAnImpersonatedStepUpFromTheFirstFactorProvesTheOperatorsAccount holds that the method proves the operator while the flow's effective account stays the target.
func TestAnImpersonatedStepUpFromTheFirstFactorProvesTheOperatorsAccount(t *testing.T) {
	m := &fakeMethod{name: "password"}
	r := newRig(t, m)
	r.impersonatedAuthenticated("acct-admin", "acct-target", "sid-op")
	r.allowWithPassword("acct-admin")
	var proved authn.AccountID
	m.begin = func(s authn.Start) (authn.Step, error) {
		proved = s.Account
		return authn.StepPrompt("password", nil, authn.Field{Name: "password", Kind: authn.FieldPassword, Required: true}), nil
	}
	m.ans = func(authn.FlowState, authn.StepInput) (authn.Step, error) {
		return authn.StepProven(authn.Proof{Account: "acct-admin", Methods: []authn.Method{authn.MethodPassword}}), nil
	}

	start := r.send(http.MethodPost, "/api/v1/auth/flows/authenticated",
		`{"purpose":"step-up","method":"password"}`)
	if start.Code != http.StatusOK {
		t.Fatalf("POST flows/authenticated answered %d: %s", start.Code, start.Body.String())
	}
	if proved != "acct-admin" {
		t.Errorf("the first method was asked to prove %q, want the operator acct-admin", proved)
	}
	cookie := flowCookie(t, start)
	seq := int(decode(t, start.Body.String())["seq"].(float64))

	answered := r.send(http.MethodPost, "/api/v1/auth/flows/answer",
		`{"seq":`+itoa(seq)+`,"step":"answer","input":{"password":"secret"}}`, "Cookie", cookie)
	if answered.Code != http.StatusOK {
		t.Fatalf("the first-factor answer answered %d: %s", answered.Code, answered.Body.String())
	}
	seq = int(decode(t, answered.Body.String())["seq"].(float64))

	done := r.send(http.MethodPost, "/api/v1/auth/flows/answer",
		`{"seq":`+itoa(seq)+`,"step":"complete"}`, "Cookie", cookie)
	if done.Code != http.StatusOK {
		t.Fatalf("the step-up completion answered %d: %s", done.Code, done.Body.String())
	}
	if len(r.sessions.elevatedFor) != 1 || r.sessions.elevatedFor[0] != "sid-op" {
		t.Errorf("the step-up elevated %v, want the operator's session sid-op", r.sessions.elevatedFor)
	}
}

// TestAnImpersonatedStepUpCannotCompleteAfterTheRecordLapses holds the completion review against the record itself.
func TestAnImpersonatedStepUpCannotCompleteAfterTheRecordLapses(t *testing.T) {
	cases := []struct {
		name   string
		lapsed func(*rig)
	}{
		{"expired", func(r *rig) {
			r.imp.now = func() time.Time { return time.Now().Add(31 * time.Minute) }
		}},
		{"the initiator was disabled", func(r *rig) {
			r.accounts.byID["acct-admin"] = authn.Account{ID: "acct-admin", Kind: authn.KindUser, Status: authn.StatusDisabled}
		}},
		{"the target was disabled", func(r *rig) {
			r.accounts.byID["acct-target"] = authn.Account{ID: "acct-target", Kind: authn.KindUser, Status: authn.StatusDisabled}
		}},
		{"the membership was removed", func(r *rig) {
			delete(r.imp.member, "acct-target")
		}},
		{"explicitly ended, the marker is cleared", func(r *rig) {
			r.sessions.status.ImpersonationID = ""
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, &fakeMethod{name: "password"})
			cookie, seq := r.impersonatedStepUpReady()

			c.lapsed(r)
			done := r.send(http.MethodPost, "/api/v1/auth/flows/answer",
				`{"seq":`+itoa(seq)+`,"step":"complete"}`, "Cookie", cookie)
			if done.Code != http.StatusUnauthorized {
				t.Fatalf("the completion after the record lapsed answered %d: %s, want 401 flow-invalid",
					done.Code, done.Body.String())
			}
			if got := decode(t, done.Body.String())["type"]; got != "urn:speed:authn:flow-invalid" {
				t.Errorf("the completion answered type %v, want urn:speed:authn:flow-invalid", got)
			}
			if len(r.sessions.elevatedFor) != 0 {
				t.Errorf("a completion under a lapsed record elevated %v, want none", r.sessions.elevatedFor)
			}
		})
	}
}

// TestAnOwnFlowCompletesOnASessionWithAStaleImpersonationMarker holds that a lapsed record's leftover marker does not refuse the account's own flow.
func TestAnOwnFlowCompletesOnASessionWithAStaleImpersonationMarker(t *testing.T) {
	r := newRig(t, &fakeMethod{name: "password"})
	r.loginAsAuthenticated("acct1", "sid")
	r.sessions.status.ImpersonationID = "grant-stale"

	start := r.send(http.MethodPost, "/api/v1/auth/flows/authenticated",
		`{"purpose":"enroll","input":{"kind":"totp"}}`)
	if start.Code != http.StatusOK {
		t.Fatalf("POST flows/authenticated answered %d: %s", start.Code, start.Body.String())
	}
	cookie := flowCookie(t, start)
	seq := int(decode(t, start.Body.String())["seq"].(float64))

	done := r.send(http.MethodPost, "/api/v1/auth/flows/answer",
		`{"seq":`+itoa(seq)+`,"step":"complete"}`, "Cookie", cookie)
	if done.Code != http.StatusOK {
		t.Fatalf("the completion on the account's own session answered %d: %s, want 200",
			done.Code, done.Body.String())
	}
	if r.sessions.revokedAccount != "acct1" || r.sessions.except != "sid" {
		t.Errorf("the completion revoked %q except %q, want the account's own sessions except its session",
			r.sessions.revokedAccount, r.sessions.except)
	}
}

// TestAnOwnEnrollmentKeepsItsAuditShape holds that the account's own registration keeps the anonymous context and adds no impersonation detail.
func TestAnOwnEnrollmentKeepsItsAuditShape(t *testing.T) {
	r := newRig(t, &fakeMethod{name: "password"})
	r.loginAsAuthenticated("acct1", "sid")
	r.mfa.enroll = func(authn.FactorKind, authn.StepInput) authn.Step {
		if len(r.mfa.enrolls) == 1 {
			return authn.StepPrompt("code", nil, authn.Field{Name: "code", Kind: authn.FieldCode, Required: true})
		}
		return authn.StepEnrolled(authn.FactorRecord{ID: "f1", Kind: authn.FactorTOTP, Status: authn.FactorActive})
	}

	start := r.send(http.MethodPost, "/api/v1/auth/flows/authenticated",
		`{"purpose":"enroll","input":{"kind":"totp"}}`)
	if start.Code != http.StatusOK {
		t.Fatalf("POST flows/authenticated answered %d: %s", start.Code, start.Body.String())
	}
	cookie := flowCookie(t, start)
	seq := int(decode(t, start.Body.String())["seq"].(float64))
	done := r.send(http.MethodPost, "/api/v1/auth/flows/answer",
		`{"seq":`+itoa(seq)+`,"step":"enroll","input":{"code":"123456"}}`, "Cookie", cookie)
	if done.Code != http.StatusOK {
		t.Fatalf("the completing enrollment step answered %d: %s", done.Code, done.Body.String())
	}

	if len(r.mfa.enrollFound) != 2 {
		t.Fatalf("MFA.Enroll ran %d times, want the prompt and the completing step", len(r.mfa.enrollFound))
	}
	if r.mfa.enrollFound[1] {
		t.Errorf("the completing step ran under the identity %q, want the anonymous context its audit row has always used",
			r.mfa.enrollIDs[1].Key())
	}
}

// TestAnImpersonatedStepUpIsRefusedWithoutTheImpersonationCapability holds that the completion is refused when the record cannot be confirmed.
func TestAnImpersonatedStepUpIsRefusedWithoutTheImpersonationCapability(t *testing.T) {
	r := newRig(t, &fakeMethod{name: "password"})
	cookie, seq := r.impersonatedStepUpReady()

	r.p.impersonation = nil
	done := r.send(http.MethodPost, "/api/v1/auth/flows/answer",
		`{"seq":`+itoa(seq)+`,"step":"complete"}`, "Cookie", cookie)
	if done.Code != http.StatusUnauthorized {
		t.Fatalf("the completion with no impersonation capability answered %d: %s, want 401 flow-invalid",
			done.Code, done.Body.String())
	}
	if len(r.sessions.elevatedFor) != 0 {
		t.Errorf("a completion with no impersonation capability elevated %v, want none", r.sessions.elevatedFor)
	}
}

// TestAnImpersonatedStepUpIsRefusedWhenTheRecordCannotBeRead holds that an unreadable record answers 503 and the terminal action does not run.
func TestAnImpersonatedStepUpIsRefusedWhenTheRecordCannotBeRead(t *testing.T) {
	r := newRig(t, &fakeMethod{name: "password"})
	cookie, seq := r.impersonatedStepUpReady()

	r.imp.err = errors.New("login test: the record store is down")
	done := r.send(http.MethodPost, "/api/v1/auth/flows/answer",
		`{"seq":`+itoa(seq)+`,"step":"complete"}`, "Cookie", cookie)
	if done.Code != http.StatusServiceUnavailable {
		t.Fatalf("the completion with an unreadable record answered %d: %s, want 503",
			done.Code, done.Body.String())
	}
	if len(r.sessions.elevatedFor) != 0 {
		t.Errorf("a completion with an unreadable record elevated %v, want none", r.sessions.elevatedFor)
	}
}

// TestAnImpersonatedStepUpIsRefusedWhenTheRecordBindsAnotherPair holds that a record whose actor or target changed refuses the completion.
func TestAnImpersonatedStepUpIsRefusedWhenTheRecordBindsAnotherPair(t *testing.T) {
	cases := []struct {
		name string
		flip func(*authn.ImpersonationGrant)
	}{
		{"the record's actor is another account", func(g *authn.ImpersonationGrant) { g.Actor = "acct-other" }},
		{"the record's target is another account", func(g *authn.ImpersonationGrant) { g.Target = "acct-other" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, &fakeMethod{name: "password"})
			cookie, seq := r.impersonatedStepUpReady()

			r.accounts.byID["acct-other"] = authn.Account{ID: "acct-other", Kind: authn.KindUser, Status: authn.StatusActive}
			r.imp.member["acct-other"] = true
			tc.flip(&r.imp.grant)

			done := r.send(http.MethodPost, "/api/v1/auth/flows/answer",
				`{"seq":`+itoa(seq)+`,"step":"complete"}`, "Cookie", cookie)
			if done.Code != http.StatusUnauthorized {
				t.Fatalf("the completion under a record binding another pair answered %d: %s, want 401 flow-invalid",
					done.Code, done.Body.String())
			}
			if got := decode(t, done.Body.String())["type"]; got != "urn:speed:authn:flow-invalid" {
				t.Errorf("the completion answered type %v, want urn:speed:authn:flow-invalid", got)
			}
			if len(r.sessions.elevatedFor) != 0 {
				t.Errorf("a completion under a record binding another pair elevated %v, want none", r.sessions.elevatedFor)
			}
		})
	}
}

// TestAnImpersonatedStepUpCannotCompleteUnderADifferentRecord holds that a session no longer naming the flow's record cannot carry it.
func TestAnImpersonatedStepUpCannotCompleteUnderADifferentRecord(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*authn.SessionStatus)
	}{
		{"the impersonation ended", func(s *authn.SessionStatus) { s.ImpersonationID = "" }},
		{"another record began", func(s *authn.SessionStatus) { s.ImpersonationID = "grant-2" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, &fakeMethod{name: "password"})
			cookie, seq := r.impersonatedStepUpReady()

			tc.change(&r.sessions.status)
			done := r.send(http.MethodPost, "/api/v1/auth/flows/answer",
				`{"seq":`+itoa(seq)+`,"step":"complete"}`, "Cookie", cookie)
			if done.Code != http.StatusUnauthorized {
				t.Fatalf("the completion answered %d: %s, want 401 flow-invalid", done.Code, done.Body.String())
			}
			if len(r.sessions.elevatedFor) != 0 {
				t.Errorf("a completion under a different record elevated %v, want none", r.sessions.elevatedFor)
			}
		})
	}
}
