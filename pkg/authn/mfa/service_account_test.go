package mfa

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	"github.com/vislake/speed/pkg/event"
)

type serviceKindAccounts struct {
	*fakeAccounts
	service authn.AccountID
}

func (s serviceKindAccounts) Get(ctx context.Context, id authn.AccountID) (authn.Account, error) {
	if id == s.service {
		return authn.Account{ID: id, Kind: authn.KindService, Status: authn.StatusActive}, nil
	}
	return s.fakeAccounts.Get(ctx, id)
}

// TestFactorWritesRefuseAServiceAccount checks that PATCH and DELETE on a factor answer 403
// account-unavailable to a service-account caller and leave the factor row, sessions and events
// untouched.
func TestFactorWritesRefuseAServiceAccount(t *testing.T) {
	cases := []struct {
		name    string
		kind    authn.FactorKind
		request func(*rig, string) *httptest.ResponseRecorder
		check   func(*testing.T, *rig, string)
	}{
		{
			name: "DELETE /auth/factors/:id",
			kind: authn.FactorTOTP,
			request: func(r *rig, id string) *httptest.ResponseRecorder {
				return r.do(http.MethodDelete, listPath+"/"+id, nil)
			},
			check: func(t *testing.T, r *rig, id string) {
				if status, there := r.status(id); !there || status != authn.FactorActive {
					t.Errorf("the factor row reads status %v (present %v), want it left active", status, there)
				}
				if n := r.p.factors[authn.FactorTOTP].(*fakeFactor).count("remove"); n != 0 {
					t.Errorf("the factor was asked to remove its data %d time(s), want none", n)
				}
			},
		},
		{
			name: "PATCH /auth/factors/:id",
			kind: authn.FactorWebAuthn,
			request: func(r *rig, id string) *httptest.ResponseRecorder {
				return r.doJSON(http.MethodPatch, listPath+"/"+id, map[string]string{"label": "renamed"})
			},
			check: func(t *testing.T, r *rig, id string) {
				if got := r.recordOfID(id).Label; got != "old" {
					t.Errorf("the factor label is %q, want it left old", got)
				}
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := routed(t, c.kind)
			id := r.activeFactor(acct, c.kind, time.Hour)
			if err := r.h.Exec("UPDATE authn_factors SET label = 'old' WHERE id = ?", id).Error; err != nil {
				t.Fatal(err)
			}
			r.p.accounts = serviceKindAccounts{fakeAccounts: r.accounts, service: acct}
			r.mounter.As(multiAt(time.Minute)...)

			w := c.request(r, id)
			if w.Code != http.StatusForbidden {
				t.Fatalf("the request answered %d %s, want 403 account-unavailable", w.Code, w.Body.String())
			}
			if p := problemOf(t, w); p.Type != problemType+mount.CodeAccountUnavailable {
				t.Errorf("the problem type is %q, want %q", p.Type, problemType+mount.CodeAccountUnavailable)
			}
			c.check(t, r, id)
			if got := r.sessions.revocations(); len(got) != 0 {
				t.Errorf("the sessions were revoked as %v, want none", got)
			}
			if got := r.sessions.rotationCalls(); len(got) != 0 {
				t.Errorf("the requesting session was rotated for %v, want none", got)
			}
			r.bus.mu.Lock()
			published := append([]event.Event(nil), r.bus.published...)
			r.bus.mu.Unlock()
			if len(published) != 0 {
				t.Errorf("the refused request published %d event(s), want none", len(published))
			}
		})
	}
}

// TestFactorWritesMapAnAccountReadFailureAndChangeNothing checks that PATCH and DELETE on a factor
// answer the route's existing failure mapping (503 unavailable) when the caller's account cannot be
// read, whether the account is not found or the store is unavailable, and leave the factor row,
// sessions and events untouched.
func TestFactorWritesMapAnAccountReadFailureAndChangeNothing(t *testing.T) {
	cases := []struct {
		name    string
		kind    authn.FactorKind
		active  bool
		request func(*rig, string) *httptest.ResponseRecorder
		check   func(*testing.T, *rig, string)
	}{
		{
			name: "DELETE /auth/factors/:id",
			kind: authn.FactorTOTP,
			request: func(r *rig, id string) *httptest.ResponseRecorder {
				return r.do(http.MethodDelete, listPath+"/"+id, nil)
			},
			check: func(t *testing.T, r *rig, id string) {
				if status, there := r.status(id); !there || status != authn.FactorPending {
					t.Errorf("the factor row reads status %v (present %v), want it left pending", status, there)
				}
				if n := r.p.factors[authn.FactorTOTP].(*fakeFactor).count("remove"); n != 0 {
					t.Errorf("the factor was asked to remove its data %d time(s), want none", n)
				}
			},
		},
		{
			name:   "PATCH /auth/factors/:id",
			kind:   authn.FactorWebAuthn,
			active: true,
			request: func(r *rig, id string) *httptest.ResponseRecorder {
				return r.doJSON(http.MethodPatch, listPath+"/"+id, map[string]string{"label": "renamed"})
			},
			check: func(t *testing.T, r *rig, id string) {
				if got := r.recordOfID(id).Label; got != "old" {
					t.Errorf("the factor label is %q, want it left old", got)
				}
			},
		},
	}
	failures := []struct {
		name string
		err  error
	}{
		{"not found", authn.ErrAccountNotFound},
		{"unavailable", authn.ErrUnavailable},
	}
	for _, c := range cases {
		for _, failure := range failures {
			t.Run(c.name+" / "+failure.name, func(t *testing.T) {
				r := routed(t, c.kind)
				var id string
				if c.active {
					id = r.activeFactor(acct, c.kind, time.Hour)
				} else {
					id = r.insertRow(acct, c.kind, authn.FactorPending, r.clock.read(), nil)
				}
				if err := r.h.Exec("UPDATE authn_factors SET label = 'old' WHERE id = ?", id).Error; err != nil {
					t.Fatal(err)
				}
				r.accounts.getErr = failure.err
				r.mounter.As(append(multiAt(time.Minute), authntest.WithSession(sessionUUID))...)

				w := c.request(r, id)
				if w.Code != http.StatusServiceUnavailable {
					t.Fatalf("the request answered %d %s, want 503 unavailable", w.Code, w.Body.String())
				}
				if p := problemOf(t, w); p.Type != problemType+mount.CodeUnavailable {
					t.Errorf("the problem type is %q, want %q", p.Type, problemType+mount.CodeUnavailable)
				}
				c.check(t, r, id)
				if got := r.sessions.revocations(); len(got) != 0 {
					t.Errorf("the sessions were revoked as %v, want none", got)
				}
				if got := r.sessions.rotationCalls(); len(got) != 0 {
					t.Errorf("the requesting session was rotated for %v, want none", got)
				}
				r.bus.mu.Lock()
				published := append([]event.Event(nil), r.bus.published...)
				r.bus.mu.Unlock()
				if len(published) != 0 {
					t.Errorf("the failed request published %d event(s), want none", len(published))
				}
			})
		}
	}
}
