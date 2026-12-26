package selfservice_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn/authntest"
)

func (h *harness) impersonating() {
	h.t.Helper()
	h.as(append(localMulti(time.Second), authntest.WithActor("admin-1"), authntest.WithScope("tenant-a"))...)
}

// TestAnImpersonatingIdentityCannotChangeTheEffectiveAccountsPassword holds that an impersonating identity's password change is refused before anything is written.
func TestAnImpersonatingIdentityCannotChangeTheEffectiveAccountsPassword(t *testing.T) {
	h := newHarness(t)
	h.impersonating()
	w := h.put("/password", newPassword)
	if w.Code != http.StatusForbidden {
		t.Fatalf("PUT /password while impersonating = %d %s, want 403", w.Code, w.Body)
	}
	if got := problemType(t, w); got != "impersonation-restricted" {
		t.Errorf("problem type = %q, want impersonation-restricted", got)
	}
	if len(h.pw.sets) != 0 {
		t.Errorf("Set was called %d time(s), want none", len(h.pw.sets))
	}
}

// TestEverySelfServiceRouteRefusesAnImpersonatingIdentity holds that each of the eight credential-writing routes answers an impersonating identity 403 impersonation-restricted before reading the account and writes nothing.
func TestEverySelfServiceRouteRefusesAnImpersonatingIdentity(t *testing.T) {
	for _, tc := range mutating {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.richAccount()
			h.impersonating()
			h.log.reset()
			w := h.do(tc.req)
			if w.Code != http.StatusForbidden {
				t.Fatalf("answer = %d %s, want 403 impersonation-restricted", w.Code, w.Body)
			}
			if got := problemType(t, w); got != "impersonation-restricted" {
				t.Errorf("problem type = %q, want impersonation-restricted", got)
			}
			if got := h.log.names(); len(got) != 0 {
				t.Errorf("calls = %v, want none before the refusal", got)
			}
			if got := len(h.pw.sets) + len(h.admin.added) + len(h.admin.removed) +
				len(h.admin.unlinked) + len(h.admin.flags) + len(h.admin.defaults); got != 0 {
				t.Errorf("a write ran, want none: sets=%d added=%d removed=%d unlinked=%d flags=%d defaults=%d",
					len(h.pw.sets), len(h.admin.added), len(h.admin.removed),
					len(h.admin.unlinked), len(h.admin.flags), len(h.admin.defaults))
			}
			if len(h.sessions.rotated) != 0 || len(h.sessions.revoked) != 0 {
				t.Errorf("sessions were rotated %d or revoked %d time(s), want none",
					len(h.sessions.rotated), len(h.sessions.revoked))
			}
			if got := len(h.audit.entries()); got != 0 {
				t.Errorf("audit rows = %d, want none", got)
			}
			if got := len(h.bus.published()); got != 0 {
				t.Errorf("events = %d, want none", got)
			}
			if got := len(h.kv.keys()); got != 0 {
				t.Errorf("the store holds %d key(s), want none", got)
			}
		})
	}
}
