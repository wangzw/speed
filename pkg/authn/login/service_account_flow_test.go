package login

import (
	"net/http"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/mount"
)

func serviceAccountIdentity(r *rig, id authn.AccountID, session authn.SessionID) {
	r.t.Helper()
	r.loginAsAuthenticated(id, session)
	r.accounts.byID[id] = authn.Account{ID: id, Kind: authn.KindService, Status: authn.StatusActive}
}

// TestTheAuthenticatedFlowRefusesAServiceAccountForPurposesThatWrite checks that a link or enroll
// start by a service-account caller answers 403 account-unavailable without enrolling a factor,
// linking an identity or storing a flow.
func TestTheAuthenticatedFlowRefusesAServiceAccountForPurposesThatWrite(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"enroll", `{"purpose":"enroll","input":{"kind":"totp"}}`},
		{"link", `{"purpose":"link","method":"password"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := &fakeMethod{name: "password"}
			m.begin = func(authn.Start) (authn.Step, error) {
				return authn.StepPrompt("credentials", nil), nil
			}
			r := newRig(t, m)
			serviceAccountIdentity(r, "acct-svc", "sid")

			start := r.send(http.MethodPost, "/api/v1/auth/flows/authenticated", c.body)
			if start.Code != http.StatusForbidden {
				t.Fatalf("POST flows/authenticated answered %d: %s", start.Code, start.Body.String())
			}
			if got := decode(t, start.Body.String())["type"]; got != "urn:speed:authn:account-unavailable" {
				t.Errorf("the refusal carries problem type %v, want urn:speed:authn:account-unavailable", got)
			}
			if len(r.mfa.enrolls) != 0 {
				t.Errorf("MFA.Enroll ran %d time(s), want none", len(r.mfa.enrolls))
			}
			if keys := r.kv.keys(); len(keys) != 0 {
				t.Errorf("the refused start stored %v, want no flow record", keys)
			}
			if len(r.admin.links) != 0 {
				t.Errorf("the refused start linked %d external identities, want none", len(r.admin.links))
			}
			if m.calls != 0 {
				t.Errorf("the method ran %d time(s), want none", m.calls)
			}
		})
	}
}

// TestTheAuthenticatedFlowMapsAnAccountReadFailureAndStartsNothing checks that a link or enroll
// start whose caller account read fails answers through routes.fail: 401 login-failed when the
// account is not found and 503 unavailable when the store is unavailable; the start leaves no flow
// record, factor, external binding or method call behind.
func TestTheAuthenticatedFlowMapsAnAccountReadFailureAndStartsNothing(t *testing.T) {
	purposes := []struct {
		name string
		body string
	}{
		{"enroll", `{"purpose":"enroll","input":{"kind":"totp"}}`},
		{"link", `{"purpose":"link","method":"password"}`},
	}
	failures := []struct {
		name string
		err  error
		code int
		typ  string
	}{
		{"not found", authn.ErrAccountNotFound, http.StatusUnauthorized, "urn:speed:authn:" + mount.CodeLoginFailed},
		{"unavailable", authn.ErrUnavailable, http.StatusServiceUnavailable, "urn:speed:authn:" + mount.CodeUnavailable},
	}
	for _, purpose := range purposes {
		for _, failure := range failures {
			t.Run(purpose.name+" / "+failure.name, func(t *testing.T) {
				m := &fakeMethod{name: "password"}
				m.begin = func(authn.Start) (authn.Step, error) {
					return authn.StepPrompt("credentials", nil), nil
				}
				r := newRig(t, m)
				r.loginAsAuthenticated("acct1", "sid")
				r.accounts.getErr = failure.err

				start := r.send(http.MethodPost, "/api/v1/auth/flows/authenticated", purpose.body)
				if start.Code != failure.code {
					t.Fatalf("POST flows/authenticated answered %d: %s", start.Code, start.Body.String())
				}
				if got := decode(t, start.Body.String())["type"]; got != failure.typ {
					t.Errorf("the answer carries problem type %v, want %s", got, failure.typ)
				}
				if keys := r.kv.keys(); len(keys) != 0 {
					t.Errorf("the failed start stored %v, want no flow record", keys)
				}
				if len(r.mfa.enrolls) != 0 {
					t.Errorf("MFA.Enroll ran %d time(s), want none", len(r.mfa.enrolls))
				}
				if len(r.admin.links) != 0 {
					t.Errorf("the failed start linked %d external identities, want none", len(r.admin.links))
				}
				if m.calls != 0 {
					t.Errorf("the method ran %d time(s), want none", m.calls)
				}
			})
		}
	}
}

// TestTheAuthenticatedFlowStartsEnrollAndLinkForAUserAccount checks that a user-account caller can
// start an enroll or link flow.
func TestTheAuthenticatedFlowStartsEnrollAndLinkForAUserAccount(t *testing.T) {
	for _, c := range []struct {
		name string
		body string
	}{
		{"enroll", `{"purpose":"enroll","input":{"kind":"totp"}}`},
		{"link", `{"purpose":"link","method":"password"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := &fakeMethod{name: "password"}
			m.begin = func(authn.Start) (authn.Step, error) {
				return authn.StepPrompt("credentials", nil), nil
			}
			r := newRig(t, m)
			r.loginAsAuthenticated("acct-user", "sid")
			r.accounts.byID["acct-user"] = authn.Account{ID: "acct-user", Kind: authn.KindUser, Status: authn.StatusActive}

			start := r.send(http.MethodPost, "/api/v1/auth/flows/authenticated", c.body)
			if start.Code != http.StatusOK {
				t.Fatalf("POST flows/authenticated answered %d: %s", start.Code, start.Body.String())
			}
		})
	}
}
