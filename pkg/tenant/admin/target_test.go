package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/tenant"
)

var _ authn.Accounts = (*targetViewAccounts)(nil)

type targetViewAccounts struct {
	accounts       map[authn.AccountID]authn.Account
	identifiers    map[authn.AccountID][]authn.Identifier
	getErr         error
	identifiersErr error
}

func (s *targetViewAccounts) Get(_ context.Context, id authn.AccountID) (authn.Account, error) {
	if s.getErr != nil {
		return authn.Account{}, s.getErr
	}
	account, ok := s.accounts[id]
	if !ok {
		return authn.Account{}, authn.ErrAccountNotFound
	}
	return account, nil
}

func (s *targetViewAccounts) Lookup(context.Context, authn.IdentifierKind, string) (authn.AccountID, error) {
	return "", authn.ErrAccountNotFound
}

func (s *targetViewAccounts) ByExternal(context.Context, string, string) (authn.AccountID, error) {
	return "", authn.ErrAccountNotFound
}

func (s *targetViewAccounts) Identifiers(context.Context, authn.AccountID) ([]authn.Identifier, error) {
	return nil, nil
}

func (s *targetViewAccounts) IdentifiersMany(_ context.Context, ids []authn.AccountID) (map[authn.AccountID][]authn.Identifier, error) {
	if s.identifiersErr != nil {
		return nil, s.identifiersErr
	}
	out := make(map[authn.AccountID][]authn.Identifier, len(ids))
	for _, id := range ids {
		if _, ok := s.accounts[id]; ok {
			out[id] = s.identifiers[id]
		}
	}
	return out, nil
}

func (s *targetViewAccounts) Externals(context.Context, authn.AccountID) ([]authn.ExternalBinding, error) {
	return nil, nil
}

func (s *targetViewAccounts) List(context.Context, authn.AccountQuery) ([]authn.Account, string, error) {
	return nil, "", nil
}

func requestForTarget() tenant.TransferRequest {
	return tenant.TransferRequest{
		ID:          "22222222-2222-2222-2222-222222222222",
		Tenant:      "t_acme",
		From:        "acc-owner",
		To:          authntest.DefaultAccount.String(),
		Status:      tenant.TransferPending,
		RequestedAt: time.Unix(10, 0).UTC(),
		ExpiresAt:   time.Unix(20, 0).UTC(),
	}
}

func targetViewRig(t *testing.T, profile tenant.Profile, accounts authn.Accounts) *rig {
	t.Helper()
	r := newRig(t)
	r.catalog.held = tenant.Tenant{
		ID: "t_acme", Name: "acme", Status: tenant.StatusActive, Profile: profile,
	}
	r.catalog.found = true
	r.p.accounts = accounts
	return r
}

// readTargetRequest reads one request through the listing and the single route
// and returns both answers and the listing's raw body.
func readTargetRequest(t *testing.T, r *rig, request tenant.TransferRequest) (MyTransferView, MyTransferView, string) {
	t.Helper()
	r.target.answer(request, true, []tenant.TransferRequest{request}, nil)
	w := r.do(http.MethodGet, pathMyRequests, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200 (body %s)", w.Code, w.Body.String())
	}
	var list struct {
		Requests []MyTransferView `json:"requests"`
	}
	decode(t, w, &list)
	if len(list.Requests) != 1 {
		t.Fatalf("the list answered %d request(s), want one", len(list.Requests))
	}
	listBody := w.Body.String()

	path := pathMyRequest[:len(pathMyRequest)-len(":request")] + request.ID
	w = r.do(http.MethodGet, path, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("single status = %d, want 200 (body %s)", w.Code, w.Body.String())
	}
	var one struct {
		Request MyTransferView `json:"request"`
	}
	decode(t, w, &one)
	if one.Request != list.Requests[0] {
		t.Errorf("the single read is %+v, want the listing's %+v", one.Request, list.Requests[0])
	}
	return list.Requests[0], one.Request, listBody
}

// TestTheTargetTransferViewNamesTheOrganizationAndTheRequestOwner holds both
// target read routes to the organization's display name and the from account's
// display name and username, and no identifier.
func TestTheTargetTransferViewNamesTheOrganizationAndTheRequestOwner(t *testing.T) {
	from := authn.AccountID("acc-owner")
	named := func() *targetViewAccounts {
		return &targetViewAccounts{
			accounts: map[authn.AccountID]authn.Account{
				from: {ID: from, Kind: authn.KindUser, DisplayName: "林同事"},
			},
			identifiers: map[authn.AccountID][]authn.Identifier{
				from: {{Kind: authn.IdentifierUsername, Value: "g3colleague"}},
			},
		}
	}

	t.Run("display names and username", func(t *testing.T) {
		r := targetViewRig(t, tenant.Profile{DisplayName: "G2 工作室"}, named())
		got, _, raw := readTargetRequest(t, r, requestForTarget())
		want := MyTransferView{
			ID: requestForTarget().ID, Tenant: "acme", TenantDisplayName: "G2 工作室",
			FromDisplayName: "林同事", FromUsername: "g3colleague",
			RequestedAt: requestForTarget().RequestedAt, ExpiresAt: requestForTarget().ExpiresAt,
			Status: "pending",
		}
		if got != want {
			t.Errorf("the view is %+v, want %+v", got, want)
		}
		for _, identifier := range []string{string(from), "t_acme"} {
			if strings.Contains(raw, identifier) {
				t.Errorf("the answer carries the identifier %q: %s", identifier, raw)
			}
		}
	})

	t.Run("the organization names no display name", func(t *testing.T) {
		r := targetViewRig(t, tenant.Profile{}, named())
		got, _, _ := readTargetRequest(t, r, requestForTarget())
		if got.Tenant != "acme" || got.TenantDisplayName != "" {
			t.Errorf("the view names tenant %q display %q, want acme with an empty display name",
				got.Tenant, got.TenantDisplayName)
		}
		if got.FromDisplayName != "林同事" || got.FromUsername != "g3colleague" {
			t.Errorf("the view names the from account %q/%q, want its display name and username",
				got.FromDisplayName, got.FromUsername)
		}
	})

	t.Run("the from account names no display name or username", func(t *testing.T) {
		accounts := &targetViewAccounts{accounts: map[authn.AccountID]authn.Account{
			from: {ID: from, Kind: authn.KindUser},
		}}
		r := targetViewRig(t, tenant.Profile{DisplayName: "G2 工作室"}, accounts)
		got, _, _ := readTargetRequest(t, r, requestForTarget())
		if got.FromDisplayName != "" || got.FromUsername != "" {
			t.Errorf("the view names the from account %q/%q, want both empty",
				got.FromDisplayName, got.FromUsername)
		}
		if got.TenantDisplayName != "G2 工作室" {
			t.Errorf("the organization's display name is %q, want %q", got.TenantDisplayName, "G2 工作室")
		}
	})

	t.Run("the from account is absent", func(t *testing.T) {
		r := targetViewRig(t, tenant.Profile{DisplayName: "G2 工作室"},
			&targetViewAccounts{accounts: map[authn.AccountID]authn.Account{}})
		got, _, _ := readTargetRequest(t, r, requestForTarget())
		if got.FromDisplayName != "" || got.FromUsername != "" {
			t.Errorf("the view names the absent from account %q/%q, want both empty",
				got.FromDisplayName, got.FromUsername)
		}
	})

	t.Run("the from account is a static subject", func(t *testing.T) {
		request := requestForTarget()
		request.From = "static.owner"
		accounts := named()
		static := authn.AccountID(request.From)
		accounts.accounts[static] = authn.Account{ID: static, Kind: authn.KindUser, DisplayName: "静态成员"}
		accounts.identifiers[static] = []authn.Identifier{{Kind: authn.IdentifierUsername, Value: "staticuser"}}
		r := targetViewRig(t, tenant.Profile{DisplayName: "G2 工作室"}, accounts)
		got, _, _ := readTargetRequest(t, r, request)
		if got.FromDisplayName != "" || got.FromUsername != "" {
			t.Errorf("the view names the static from account %q/%q, want both empty",
				got.FromDisplayName, got.FromUsername)
		}
	})

	t.Run("no account store", func(t *testing.T) {
		r := targetViewRig(t, tenant.Profile{}, nil)
		got, _, _ := readTargetRequest(t, r, requestForTarget())
		if got.FromDisplayName != "" || got.FromUsername != "" {
			t.Errorf("the view names the from account %q/%q with no account store, want both empty",
				got.FromDisplayName, got.FromUsername)
		}
	})
}

// The owner-side view names the target by display name and username.
func TestTheOwnerSideTransferViewNamesTheTarget(t *testing.T) {
	to := authntest.DefaultAccount
	r := targetViewRig(t, tenant.Profile{}, &targetViewAccounts{
		accounts:    map[authn.AccountID]authn.Account{to: {ID: to, Kind: authn.KindUser, DisplayName: "周成员"}},
		identifiers: map[authn.AccountID][]authn.Identifier{to: {{Kind: authn.IdentifierUsername, Value: "zhoumember"}}},
	})
	r.organization.pending = tenant.TransferRequest{
		ID: "22222222-2222-2222-2222-222222222222", To: to.String(),
		Status: tenant.TransferPending, RequestedAt: time.Unix(10, 0), ExpiresAt: time.Unix(20, 0),
	}
	r.organization.pendingFound = true

	w := r.do(http.MethodGet, pathTenants+"/t_acme/owner/requests/pending", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
	}
	var got struct {
		Request *TenantTransferView `json:"request"`
	}
	decode(t, w, &got)
	if got.Request == nil || got.Request.TargetDisplayName != "周成员" || got.Request.TargetUsername != "zhoumember" {
		t.Errorf("the answer is %+v, want the target's display name and username", got.Request)
	}
}

// A failed account or roster read on the target's view answers 503.
func TestAFailedAccountOrRosterReadOnTheTargetViewIs503(t *testing.T) {
	cases := map[string]func(r *rig){
		"the account read fails": func(r *rig) {
			r.p.accounts = &targetViewAccounts{getErr: errors.New("the account store is down")}
		},
		"the identifier read fails": func(r *rig) {
			r.p.accounts = &targetViewAccounts{
				accounts:       map[authn.AccountID]authn.Account{"acc-owner": {ID: "acc-owner", DisplayName: "林同事"}},
				identifiersErr: errors.New("the account store is down"),
			}
		},
		"the roster read fails": func(r *rig) {
			r.catalog.getErr = errors.New("the roster is down")
		},
	}
	for name, breakRead := range cases {
		t.Run(name, func(t *testing.T) {
			r := targetViewRig(t, tenant.Profile{DisplayName: "G2 工作室"}, nil)
			r.target.answer(requestForTarget(), true, []tenant.TransferRequest{requestForTarget()}, nil)
			breakRead(r)

			if w := r.do(http.MethodGet, pathMyRequests, nil); w.Code != http.StatusServiceUnavailable {
				t.Errorf("list status = %d, want 503 (body %s)", w.Code, w.Body.String())
			}
			path := pathMyRequest[:len(pathMyRequest)-len(":request")] + requestForTarget().ID
			if w := r.do(http.MethodGet, path, nil); w.Code != http.StatusServiceUnavailable {
				t.Errorf("single status = %d, want 503 (body %s)", w.Code, w.Body.String())
			}
		})
	}
}

// The listing answers every pending request addressed to the caller, with the
// organization's name and no account identifier.
func TestTheTargetListsItsOwnPendingRequests(t *testing.T) {
	r := newRig(t)
	r.catalog.held = tenant.Tenant{ID: "t_acme", Name: "acme", Status: tenant.StatusActive}
	r.catalog.found = true
	r.target.answer(requestForTarget(), true, []tenant.TransferRequest{requestForTarget()}, nil)

	w := r.do(http.MethodGet, pathMyRequests, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
	}
	var got struct {
		Requests []MyTransferView `json:"requests"`
	}
	decode(t, w, &got)
	if len(got.Requests) != 1 || got.Requests[0].ID != requestForTarget().ID ||
		got.Requests[0].Tenant != "acme" {
		t.Errorf("the answer is %+v, want the pending request naming acme", got.Requests)
	}
	if asked := r.guard.askedFor(); len(asked) != 0 {
		t.Errorf("the guard was asked for %v, want no permission decision", asked)
	}
}

// One request addressed to the caller is read in its state; another account's
// request is a bare 404.
func TestTheTargetReadsOneRequest(t *testing.T) {
	r := newRig(t)
	r.catalog.held = tenant.Tenant{ID: "t_acme", Name: "acme", Status: tenant.StatusActive}
	r.catalog.found = true
	r.target.answer(requestForTarget(), true, nil, nil)

	path := pathMyRequest[:len(pathMyRequest)-len(":request")] + requestForTarget().ID
	w := r.do(http.MethodGet, path, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
	}

	r.target.fail(tenant.ErrTransferNotTarget)
	w = r.do(http.MethodGet, path, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("another account's request answered %d, want 404 (body %s)", w.Code, w.Body.String())
	}
}

// A path identifier the operation's declaration does not answer 400 for is
// answered with the declared bare 404, as an absent one is, and writes no
// ERROR record.
func TestAMalformedIdentifierInATransferPathIsNotFound(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
	}{
		{"read one request", http.MethodGet, pathMyRequest[:len(pathMyRequest)-len(":request")] + "not-a-uuid"},
		{"confirm", http.MethodPost, pathMyConfirm[:len(pathMyConfirm)-len(":request/confirm")] + "not-a-uuid/confirm"},
		{"decline", http.MethodPost, pathMyDecline[:len(pathMyDecline)-len(":request/decline")] + "not-a-uuid/decline"},
		{"pending request of a tenant", http.MethodGet, pathTenants + "/%20/owner/requests/pending"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.catalog.held = tenant.Tenant{ID: "t_acme", Name: "acme", Status: tenant.StatusActive}
			r.catalog.found = true
			r.target.answer(requestForTarget(), true, nil, nil)

			w := r.do(tc.method, tc.path, nil)
			if w.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404 (body %s)", w.Code, w.Body.String())
			}
			if w.Body.Len() != 0 {
				t.Errorf("body = %s, want the bare 404", w.Body.String())
			}
			if calls := r.target.recorded(); len(calls) != 0 {
				t.Errorf("the target surface was called %+v, want no call", calls)
			}
			if rows := r.audit.entries(); len(rows) != 0 {
				t.Errorf("audit rows = %+v, want none", rows)
			}
			if strings.Contains(r.logs.String(), "level=ERROR") {
				t.Errorf("the log carries an ERROR record: %s", r.logs.String())
			}
		})
	}
}

// Confirmation calls the target surface with the caller's identity, lands the
// audit row naming the target surface, and answers 204.
func TestTheTargetConfirmsThroughTheOwnershipTarget(t *testing.T) {
	r := newRig(t)
	r.catalog.held = tenant.Tenant{ID: "t_acme", Name: "acme", Status: tenant.StatusActive}
	r.catalog.found = true
	r.target.answer(requestForTarget(), true, nil, nil)

	path := pathMyConfirm[:len(pathMyConfirm)-len(":request/confirm")] + requestForTarget().ID + "/confirm"
	w := r.do(http.MethodPost, path, nil)
	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204 (body %s)", w.Code, w.Body.String())
	}
	calls := r.target.recorded()
	if len(calls) != 1 || calls[0].op != "ConfirmTransfer" ||
		calls[0].request != requestForTarget().ID || calls[0].owner != authntest.DefaultAccount.String() {
		t.Fatalf("the target surface was called %+v, want one confirmation by the caller", calls)
	}
	rows := r.audit.entries()
	if len(rows) != 1 || rows[0].Action != actionTenantOwnerTransfer ||
		rows[0].Detail[detailSurface] != surfaceTarget {
		t.Errorf("audit rows = %+v, want one %q naming the target surface", rows, actionTenantOwnerTransfer)
	}
}

// Confirmation by an account whose registration is unverified is refused before
// the target surface is reached; declining is not gated.
func TestConfirmIsRegistrationGatedAndDeclineIsNot(t *testing.T) {
	confirmPath := pathMyConfirm[:len(pathMyConfirm)-len(":request/confirm")] + requestForTarget().ID + "/confirm"
	declinePath := pathMyDecline[:len(pathMyDecline)-len(":request/decline")] + requestForTarget().ID + "/decline"

	t.Run("confirm is refused", func(t *testing.T) {
		r := newRig(t)
		r.catalog.held = tenant.Tenant{ID: "t_acme", Name: "acme", Status: tenant.StatusActive}
		r.catalog.found = true
		r.target.answer(requestForTarget(), true, nil, nil)
		r.signup.answer(authn.SignupPending, nil)

		w := r.do(http.MethodPost, confirmPath, nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403 (body %s)", w.Code, w.Body.String())
		}
		if calls := r.target.recorded(); len(calls) != 0 {
			t.Errorf("the target surface was called %+v, want no call", calls)
		}
	})

	t.Run("decline is not gated", func(t *testing.T) {
		r := newRig(t)
		r.catalog.held = tenant.Tenant{ID: "t_acme", Name: "acme", Status: tenant.StatusActive}
		r.catalog.found = true
		r.target.answer(requestForTarget(), true, nil, nil)
		r.signup.answer(authn.SignupPending, nil)

		w := r.do(http.MethodPost, declinePath, nil)
		if w.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204 (body %s)", w.Code, w.Body.String())
		}
		calls := r.target.recorded()
		if len(calls) != 1 || calls[0].op != "DeclineTransfer" {
			t.Fatalf("the target surface was called %+v, want one decline", calls)
		}
	})
}

// A confirmation whose target account is a service account is a 409 with the
// owner-not-user type.
func TestATargetConfirmationOfAServiceAccountIsRefused(t *testing.T) {
	r := newRig(t)
	r.catalog.held = tenant.Tenant{ID: "t_acme", Name: "acme", Status: tenant.StatusActive}
	r.catalog.found = true
	r.target.answer(requestForTarget(), true, nil, nil)
	r.target.failAction(fmt.Errorf("confirming the transfer: %w", tenant.ErrOwnerNotUser))

	path := pathMyConfirm[:len(pathMyConfirm)-len(":request/confirm")] + requestForTarget().ID + "/confirm"
	w := r.do(http.MethodPost, path, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (body %s)", w.Code, w.Body.String())
	}
	if got := problemOf(t, w); got.Type != typePrefix+ownerNotUserCode {
		t.Errorf("problem type = %q, want %q", got.Type, typePrefix+ownerNotUserCode)
	}
	rows := r.audit.entries()
	if len(rows) != 2 || rows[0].Outcome != outcomeSuccess || rows[1].Outcome != outcomeFailed {
		t.Errorf("audit rows = %+v, want a success row and a linked failed row", rows)
	}
}

// A confirmation the target surface refuses is a 409 with the capability's
// conflict type, and the failed row is linked to the mandatory one.
func TestATargetConfirmationRefusalIsAConflict(t *testing.T) {
	r := newRig(t)
	r.catalog.held = tenant.Tenant{ID: "t_acme", Name: "acme", Status: tenant.StatusActive}
	r.catalog.found = true
	r.target.answer(requestForTarget(), true, nil, nil)
	r.target.failAction(tenant.ErrOwnerChanged)

	path := pathMyConfirm[:len(pathMyConfirm)-len(":request/confirm")] + requestForTarget().ID + "/confirm"
	w := r.do(http.MethodPost, path, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (body %s)", w.Code, w.Body.String())
	}
	if got := problemOf(t, w).Type; got != typePrefix+conflictCode {
		t.Errorf("problem type = %q, want %q", got, typePrefix+conflictCode)
	}
	rows := r.audit.entries()
	if len(rows) != 2 || rows[0].Outcome != outcomeSuccess || rows[1].Outcome != outcomeFailed {
		t.Errorf("audit rows = %+v, want a success row and a linked failed row", rows)
	}
}
