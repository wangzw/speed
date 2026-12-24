package selfservice_test

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
)

type serviceAccountRoute struct {
	name        string
	email       bool
	setup       func(*harness) request
	successCode int
	writes      func(*harness) int
}

func serviceAccountRoutes() []serviceAccountRoute {
	return []serviceAccountRoute{
		{
			name: "PUT /password",
			setup: func(*harness) request {
				return request{method: http.MethodPut, path: "/password", body: newPassword}
			},
			successCode: http.StatusNoContent,
			writes:      func(h *harness) int { return len(h.pw.sets) },
		},
		{
			name: "POST /phone",
			setup: func(*harness) request {
				return request{method: http.MethodPost, path: "/phone", body: `{"phone":"` + phoneNumber + `"}`}
			},
			successCode: http.StatusOK,
			writes:      func(h *harness) int { return len(h.sms.sent) },
		},
		{
			name: "POST /phone/verify",
			setup: func(h *harness) request {
				h.startPhone()
				return request{method: http.MethodPost, path: "/phone/verify", body: `{"code":"123456"}`}
			},
			successCode: http.StatusNoContent,
			writes:      func(h *harness) int { return len(h.admin.added) },
		},
		{
			name: "POST /identifiers",
			setup: func(*harness) request {
				return request{method: http.MethodPost, path: "/identifiers", body: addBody("username", "ada2")}
			},
			successCode: http.StatusOK,
			writes:      func(h *harness) int { return len(h.admin.added) },
		},
		{
			name:  "POST /identifiers/verify",
			email: true,
			setup: func(h *harness) request {
				if w := h.post("/identifiers", addBody("email", "ada@example.com")); w.Code != http.StatusOK || len(h.email.sent) != 1 {
					h.t.Fatalf("the pending email add answered %d %s with %d send(s)", w.Code, w.Body, len(h.email.sent))
				}
				return request{method: http.MethodPost, path: "/identifiers/verify", body: verifyBody(h.email.sent[0].code)}
			},
			successCode: http.StatusOK,
			writes:      func(h *harness) int { return len(h.admin.added) },
		},
		{
			name: "PUT /identifiers/:id",
			setup: func(h *harness) request {
				h.axesAccount()
				return request{method: http.MethodPut, path: "/identifiers/ident-unproved", body: `{"contact":true}`}
			},
			successCode: http.StatusNoContent,
			writes:      func(h *harness) int { return len(h.admin.flags) },
		},
		{
			name: "DELETE /identifiers/:id",
			setup: func(h *harness) request {
				h.richAccount()
				return request{method: http.MethodDelete, path: "/identifiers/ident-2"}
			},
			successCode: http.StatusNoContent,
			writes:      func(h *harness) int { return len(h.admin.removed) },
		},
		{
			name: "DELETE /links/:id",
			setup: func(h *harness) request {
				h.richAccount()
				return request{method: http.MethodDelete, path: "/links/link-1"}
			},
			successCode: http.StatusNoContent,
			writes:      func(h *harness) int { return len(h.admin.unlinked) },
		},
	}
}

func newServiceAccountHarness(t *testing.T, email bool) *harness {
	t.Helper()
	if email {
		return emailHarness(t)
	}
	return newHarness(t)
}

// TestSelfServiceRoutesRefuseAServiceAccount checks that every self-service route answers a
// caller whose account is of kind service with 403 account-unavailable and writes nothing.
func TestSelfServiceRoutesRefuseAServiceAccount(t *testing.T) {
	for _, tc := range serviceAccountRoutes() {
		t.Run(tc.name, func(t *testing.T) {
			h := newServiceAccountHarness(t, tc.email)
			req := tc.setup(h)
			baselineWrites := tc.writes(h)
			baselineAudit := len(h.audit.entries())
			baselineEvents := len(h.bus.published())
			baselineRotated := len(h.sessions.rotated)
			baselineRevoked := len(h.sessions.revoked)
			baselineKeys := len(h.kv.keys())
			h.accounts.account.Kind = authn.KindService
			h.log.reset()

			w := h.do(req)

			if w.Code != http.StatusForbidden {
				t.Errorf("answer = %d %s, want 403 account-unavailable", w.Code, w.Body)
			}
			if got := problemType(t, w); got != "account-unavailable" {
				t.Errorf("problem type = %q, want account-unavailable", got)
			}
			if got := tc.writes(h); got != baselineWrites {
				t.Errorf("the write ran %d time(s), want none", got-baselineWrites)
			}
			if got := h.log.names(); !slices.Equal(got, []string{"accounts.Get"}) {
				t.Errorf("calls = %v, want only the caller's account read", got)
			}
			if got := len(h.audit.entries()); got != baselineAudit {
				t.Errorf("audit rows = %d, want %d", got, baselineAudit)
			}
			if got := len(h.bus.published()); got != baselineEvents {
				t.Errorf("events = %d, want %d", got, baselineEvents)
			}
			if len(h.sessions.rotated) != baselineRotated || len(h.sessions.revoked) != baselineRevoked {
				t.Errorf("sessions were rotated %d or revoked %d time(s), want none",
					len(h.sessions.rotated)-baselineRotated, len(h.sessions.revoked)-baselineRevoked)
			}
			if got := len(h.kv.keys()); got != baselineKeys {
				t.Errorf("the store holds %d key(s), want %d", got, baselineKeys)
			}
		})
	}
}

// TestSelfServiceRoutesChangeAUserAccount checks that the same eight routes answer their success
// status and write once for a user account.
func TestSelfServiceRoutesChangeAUserAccount(t *testing.T) {
	for _, tc := range serviceAccountRoutes() {
		t.Run(tc.name, func(t *testing.T) {
			h := newServiceAccountHarness(t, tc.email)
			req := tc.setup(h)
			baselineWrites := tc.writes(h)
			h.log.reset()

			w := h.do(req)

			if w.Code != tc.successCode {
				t.Fatalf("answer = %d %s, want %d", w.Code, w.Body, tc.successCode)
			}
			if got := tc.writes(h) - baselineWrites; got != 1 {
				t.Errorf("the write ran %d time(s), want once", got)
			}
		})
	}
}

// TestAServiceAccountCallerWithNoIdentityGets401 checks that a request with no identity is refused
// 401 before any account is read, not 403 account-unavailable.
func TestAServiceAccountCallerWithNoIdentityGets401(t *testing.T) {
	for _, tc := range serviceAccountRoutes() {
		t.Run(tc.name, func(t *testing.T) {
			h := newServiceAccountHarness(t, tc.email)
			req := tc.setup(h)
			h.accounts.account.Kind = authn.KindService
			h.m.AsAnonymous()
			h.log.reset()

			w := h.do(req)

			if w.Code != http.StatusUnauthorized {
				t.Errorf("answer = %d %s, want 401", w.Code, w.Body)
			}
			if got := problemType(t, w); got == "account-unavailable" {
				t.Error("a request with no identity was refused as an unavailable account")
			}
			if calls := h.log.all(); len(calls) != 0 {
				t.Errorf("calls = %v, want none", calls)
			}
		})
	}
}

// TestAServiceAccountCallerWithNoSessionGets401 checks that an identity with no session is refused
// 401 before any account is read, not 403 account-unavailable.
func TestAServiceAccountCallerWithNoSessionGets401(t *testing.T) {
	for _, tc := range serviceAccountRoutes() {
		t.Run(tc.name, func(t *testing.T) {
			h := newServiceAccountHarness(t, tc.email)
			req := tc.setup(h)
			h.accounts.account.Kind = authn.KindService
			h.m.As(authntest.WithAccount(account), authntest.WithAuthTime(now.Add(-time.Minute)))
			h.log.reset()

			w := h.do(req)

			if w.Code != http.StatusUnauthorized {
				t.Errorf("answer = %d %s, want 401", w.Code, w.Body)
			}
			if got := problemType(t, w); got == "account-unavailable" {
				t.Error("an identity with no session was refused as an unavailable account")
			}
			if calls := h.log.all(); len(calls) != 0 {
				t.Errorf("calls = %v, want none", calls)
			}
		})
	}
}

// TestACallerAccountReadFailureIsMappedAndStopsTheRoute checks that a failed read of the caller's
// account is mapped through routes.fail and the route stops there.
func TestACallerAccountReadFailureIsMappedAndStopsTheRoute(t *testing.T) {
	for _, tc := range serviceAccountRoutes() {
		for _, c := range []struct {
			name string
			err  error
			code int
			kind string
		}{
			{"not found", authn.ErrAccountNotFound, http.StatusUnauthorized, ""},
			{"unavailable", authn.ErrUnavailable, http.StatusServiceUnavailable, "unavailable"},
		} {
			t.Run(tc.name+" / "+c.name, func(t *testing.T) {
				h := newServiceAccountHarness(t, tc.email)
				req := tc.setup(h)
				baselineWrites := tc.writes(h)
				h.accounts.getErr = c.err
				h.log.reset()

				w := h.do(req)

				if w.Code != c.code || problemType(t, w) != c.kind {
					t.Errorf("answer = %d %s, want %d %q", w.Code, w.Body, c.code, c.kind)
				}
				if got := h.log.names(); !slices.Equal(got, []string{"accounts.Get"}) {
					t.Errorf("calls = %v, want only the caller's account read", got)
				}
				if got := tc.writes(h); got != baselineWrites {
					t.Errorf("the write ran %d time(s), want none", got-baselineWrites)
				}
				if got := len(h.audit.entries()); got != 0 {
					t.Errorf("audit rows = %d, want none", got)
				}
				if got := len(h.bus.published()); got != 0 {
					t.Errorf("events = %d, want none", got)
				}
			})
		}
	}
}
