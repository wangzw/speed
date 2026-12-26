package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

type wireIdentifier struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	Value          string `json:"value"`
	Proven         bool   `json:"proven"`
	SignIn         bool   `json:"sign_in"`
	Contact        bool   `json:"contact"`
	DefaultContact bool   `json:"default_contact"`
}

func identifiersField(t *testing.T, account map[string]json.RawMessage) json.RawMessage {
	t.Helper()
	raw, ok := account["identifiers"]
	if !ok {
		t.Fatal("the account view carries no identifiers member")
	}
	return raw
}

func decodeIdentifiers(t *testing.T, raw json.RawMessage) []wireIdentifier {
	t.Helper()
	var out []wireIdentifier
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decoding the identifiers array %s: %v", raw, err)
	}
	return out
}

func singleAccountView(t *testing.T, r *rig, id authn.AccountID) map[string]json.RawMessage {
	t.Helper()
	rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts/"+string(id), nil, fresh()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("reading the account: status = %d, want 200; body %s", rec.Code, rec.Body.String())
	}
	var envelope struct {
		Account map[string]json.RawMessage `json:"account"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decoding the account envelope: %v", err)
	}
	return envelope.Account
}

func listAccountView(t *testing.T, r *rig, id authn.AccountID) map[string]json.RawMessage {
	t.Helper()
	return listAccountViewQuery(t, r, "", id)
}

func listAccountViewQuery(t *testing.T, r *rig, query string, id authn.AccountID) map[string]json.RawMessage {
	t.Helper()
	rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts"+query, nil, fresh()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("listing accounts: status = %d, want 200; body %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Accounts []map[string]json.RawMessage `json:"accounts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decoding the account list: %v", err)
	}
	for _, a := range list.Accounts {
		var got string
		if err := json.Unmarshal(a["id"], &got); err != nil {
			continue
		}
		if got == string(id) {
			return a
		}
	}
	t.Fatalf("the list carries no view of account %q", id)
	return nil
}

var bothReads = []struct {
	name string
	view func(t *testing.T, r *rig, id authn.AccountID) map[string]json.RawMessage
}{
	{"single", singleAccountView},
	{"list", listAccountView},
}

// TestBothAccountReadsCarryTheLoginIdentifiers checks that the list and single reads both publish an account's login identifiers.
func TestBothAccountReadsCarryTheLoginIdentifiers(t *testing.T) {
	r := newRig(t)
	r.accounts.putIdentifiers(userID,
		authn.Identifier{
			ID: "id-email", Kind: authn.IdentifierEmail, Value: "alice@example.com", VerifiedVia: authn.VerifiedViaEmailCode,
			SignIn: true, Contact: true, DefaultContact: true,
		},
		authn.Identifier{ID: "id-username", Kind: authn.IdentifierUsername, Value: "alice", VerifiedVia: authn.VerifiedViaAdmin, SignIn: true},
	)
	want := []wireIdentifier{
		{ID: "id-username", Kind: "username", Value: "alice", Proven: false, SignIn: true},
		{ID: "id-email", Kind: "email", Value: "alice@example.com", Proven: true, SignIn: true, Contact: true, DefaultContact: true},
	}
	for _, read := range bothReads {
		t.Run(read.name, func(t *testing.T) {
			raw := identifiersField(t, read.view(t, r, userID))
			if got := decodeIdentifiers(t, raw); !reflect.DeepEqual(got, want) {
				t.Errorf("identifiers = %+v, want %+v", got, want)
			}
		})
	}
}

// TestBothAccountReadsCarryTheIdentifierRowID checks that the single and list reads both publish each identifier's own row id, distinct from its value.
func TestBothAccountReadsCarryTheIdentifierRowID(t *testing.T) {
	r := newRig(t)
	r.accounts.putIdentifiers(userID,
		authn.Identifier{ID: "id-email-1", Kind: authn.IdentifierEmail, Value: "alice@example.com", VerifiedVia: authn.VerifiedViaEmailCode},
	)
	for _, read := range bothReads {
		t.Run(read.name, func(t *testing.T) {
			got := decodeIdentifiers(t, identifiersField(t, read.view(t, r, userID)))
			if len(got) != 1 {
				t.Fatalf("the view carries %d identifiers, want 1", len(got))
			}
			if got[0].ID == "" {
				t.Fatalf("identifier id is empty, want the stored row id %q", "id-email-1")
			}
			if got[0].ID == got[0].Value {
				t.Errorf("identifier id = %q, want the row id distinct from the value", got[0].ID)
			}
			if got[0].ID != "id-email-1" {
				t.Errorf("identifier id = %q, want %q", got[0].ID, "id-email-1")
			}
		})
	}
}

// TestTheIdentifierViewCarriesOnlyTheSevenFields checks that the identifier view publishes only its seven declared fields.
func TestTheIdentifierViewCarriesOnlyTheSevenFields(t *testing.T) {
	r := newRig(t)
	r.accounts.putIdentifiers(userID,
		authn.Identifier{ID: "id-1", Kind: authn.IdentifierEmail, Value: "alice@example.com", VerifiedVia: authn.VerifiedViaEmailCode},
	)
	var elements []map[string]json.RawMessage
	if err := json.Unmarshal(identifiersField(t, singleAccountView(t, r, userID)), &elements); err != nil {
		t.Fatalf("decoding the identifiers array: %v", err)
	}
	if len(elements) != 1 {
		t.Fatalf("the view carries %d identifiers, want 1", len(elements))
	}
	got := make([]string, 0, len(elements[0]))
	for k := range elements[0] {
		got = append(got, k)
	}
	want := map[string]bool{
		"id": true, "kind": true, "value": true, "proven": true,
		"sign_in": true, "contact": true, "default_contact": true,
	}
	for _, k := range got {
		if !want[k] {
			t.Errorf("the identifier view carries %q, which is not one of its seven fields", k)
		}
	}
	if len(got) != len(want) {
		t.Errorf("the identifier view carries %v, want the seven fields id, kind, value, proven, sign_in, contact and default_contact", got)
	}
}

// TestAnAccountWithNoIdentifiersAnswersAnEmptyArray checks that an account with no identifiers publishes an empty array, never null.
func TestAnAccountWithNoIdentifiersAnswersAnEmptyArray(t *testing.T) {
	r := newRig(t)
	for _, read := range bothReads {
		t.Run(read.name, func(t *testing.T) {
			raw := identifiersField(t, read.view(t, r, userID))
			if got := string(bytes.TrimSpace(raw)); got != "[]" {
				t.Errorf("identifiers = %s, want []", got)
			}
		})
	}
}

// TestTheAccountViewOrdersIdentifiersByKindThenValue holds the documented order: username, email and phone, and within one kind by value ascending.
func TestTheAccountViewOrdersIdentifiersByKindThenValue(t *testing.T) {
	r := newRig(t)
	r.accounts.putIdentifiers(userID,
		authn.Identifier{ID: "id-phone", Kind: authn.IdentifierPhone, Value: "+15550000001", VerifiedVia: authn.VerifiedViaSMSCode},
		authn.Identifier{ID: "id-email-b", Kind: authn.IdentifierEmail, Value: "b@example.com", VerifiedVia: authn.VerifiedViaAdmin},
		authn.Identifier{ID: "id-username-zeta", Kind: authn.IdentifierUsername, Value: "zeta", VerifiedVia: authn.VerifiedViaAdmin},
		authn.Identifier{ID: "id-email-a", Kind: authn.IdentifierEmail, Value: "a@example.com", VerifiedVia: authn.VerifiedViaAdmin},
		authn.Identifier{ID: "id-username-alpha", Kind: authn.IdentifierUsername, Value: "alpha", VerifiedVia: authn.VerifiedViaAdmin},
	)
	want := []wireIdentifier{
		{ID: "id-username-alpha", Kind: "username", Value: "alpha"},
		{ID: "id-username-zeta", Kind: "username", Value: "zeta"},
		{ID: "id-email-a", Kind: "email", Value: "a@example.com"},
		{ID: "id-email-b", Kind: "email", Value: "b@example.com"},
		{ID: "id-phone", Kind: "phone", Value: "+15550000001", Proven: true},
	}
	for _, read := range bothReads {
		t.Run(read.name, func(t *testing.T) {
			got := decodeIdentifiers(t, identifiersField(t, read.view(t, r, userID)))
			if !reflect.DeepEqual(got, want) {
				t.Errorf("identifiers = %+v, want %+v", got, want)
			}
		})
	}
}

// TestAnIdentifierIsProvenOnlyWhenItsWayProvesOwnership checks that a proof reads proven and an assertion does not.
func TestAnIdentifierIsProvenOnlyWhenItsWayProvesOwnership(t *testing.T) {
	r := newRig(t)
	r.accounts.putIdentifiers(userID,
		authn.Identifier{ID: "id-proved", Kind: authn.IdentifierEmail, Value: "proved@example.com", VerifiedVia: authn.VerifiedViaEmailCode},
		authn.Identifier{ID: "id-asserted", Kind: authn.IdentifierUsername, Value: "asserted", VerifiedVia: authn.VerifiedViaAdmin},
		authn.Identifier{ID: "id-invited", Kind: authn.IdentifierEmail, Value: "invited@example.com", VerifiedVia: authn.VerifiedViaInvite},
		authn.Identifier{ID: "id-self", Kind: authn.IdentifierEmail, Value: "self@example.com", VerifiedVia: authn.VerifiedViaSelf},
		authn.Identifier{ID: "id-phone", Kind: authn.IdentifierPhone, Value: "+15550000002", VerifiedVia: authn.VerifiedViaSMSCode},
	)
	got := decodeIdentifiers(t, identifiersField(t, singleAccountView(t, r, userID)))
	want := []wireIdentifier{
		{ID: "id-asserted", Kind: "username", Value: "asserted", Proven: false},
		{ID: "id-invited", Kind: "email", Value: "invited@example.com", Proven: false},
		{ID: "id-proved", Kind: "email", Value: "proved@example.com", Proven: true},
		{ID: "id-self", Kind: "email", Value: "self@example.com", Proven: false},
		{ID: "id-phone", Kind: "phone", Value: "+15550000002", Proven: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("identifiers = %+v, want %+v", got, want)
	}
}

// TestTheAccountListReadsIdentifiersOncePerPage checks that a page reads identifiers in one batch call, not once per row.
func TestTheAccountListReadsIdentifiersOncePerPage(t *testing.T) {
	r := newRig(t)
	other := authn.AccountID("acct-other")
	r.accounts.put(other, authn.Account{Kind: authn.KindUser, Status: authn.StatusActive})
	for id, value := range map[authn.AccountID]string{
		adminID: "admin@example.com", userID: "user@example.com", other: "other@example.com",
	} {
		r.accounts.putIdentifiers(id, authn.Identifier{Kind: authn.IdentifierEmail, Value: value, VerifiedVia: authn.VerifiedViaEmailCode})
	}
	rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts", nil, fresh()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("listing accounts: status = %d, want 200; body %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Accounts []map[string]json.RawMessage `json:"accounts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decoding the account list: %v", err)
	}
	if len(list.Accounts) != 3 {
		t.Fatalf("the page carries %d accounts, want 3", len(list.Accounts))
	}
	if got := r.accounts.identifierBatchCalls(); got != 1 {
		t.Errorf("the page made %d batch identifier reads, want 1", got)
	}
	if got := r.accounts.identifierSingleCalls(); got != 0 {
		t.Errorf("the page made %d per-account identifier reads, want none", got)
	}
}

// TestEveryListedAccountCarriesTheIdentifiersOfItsSingleRead checks that the batch read answers each row as the single read does.
func TestEveryListedAccountCarriesTheIdentifiersOfItsSingleRead(t *testing.T) {
	r := newRig(t)
	other := authn.AccountID("acct-other")
	r.accounts.put(other, authn.Account{Kind: authn.KindUser, Status: authn.StatusActive})
	r.accounts.putIdentifiers(userID,
		authn.Identifier{ID: "id-user-phone", Kind: authn.IdentifierPhone, Value: "+15550000001", VerifiedVia: authn.VerifiedViaSMSCode},
		authn.Identifier{ID: "id-user-email", Kind: authn.IdentifierEmail, Value: "user@example.com", VerifiedVia: authn.VerifiedViaEmailCode},
		authn.Identifier{ID: "id-user-name", Kind: authn.IdentifierUsername, Value: "user", VerifiedVia: authn.VerifiedViaAdmin},
	)
	r.accounts.putIdentifiers(adminID,
		authn.Identifier{ID: "id-admin-name", Kind: authn.IdentifierUsername, Value: "admin", VerifiedVia: authn.VerifiedViaAdmin},
		authn.Identifier{ID: "id-admin-email", Kind: authn.IdentifierEmail, Value: "admin@example.com", VerifiedVia: authn.VerifiedViaImportUnverified},
	)
	for _, id := range []authn.AccountID{adminID, userID, other} {
		single := decodeIdentifiers(t, identifiersField(t, singleAccountView(t, r, id)))
		listed := decodeIdentifiers(t, identifiersField(t, listAccountView(t, r, id)))
		if !reflect.DeepEqual(listed, single) {
			t.Errorf("%q in the list = %+v, want the single read's %+v", id, listed, single)
		}
	}
}

// TestAFailedIdentifierBatchFailsThePage checks that a failed identifier batch is the page's 503.
func TestAFailedIdentifierBatchFailsThePage(t *testing.T) {
	r := newRig(t)
	r.accounts.failIdentifiers(errors.New("the store is down"))
	rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts", nil, fresh()...)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("listing accounts over a failed identifier read: status = %d, want 503; body %s", rec.Code, rec.Body.String())
	}
}

// TestTheAccountListShowsATombstoneWithNoIdentifiers checks that a tombstone in a page answers with an empty identifier array.
func TestTheAccountListShowsATombstoneWithNoIdentifiers(t *testing.T) {
	r := newRig(t)
	const gone authn.AccountID = "acct-tombstone"
	r.accounts.put(gone, authn.Account{Kind: authn.KindUser, Status: authn.StatusDeleted})
	r.accounts.putIdentifiers(gone, authn.Identifier{Kind: authn.IdentifierEmail, Value: "gone@example.com", VerifiedVia: authn.VerifiedViaAdmin})
	view := listAccountViewQuery(t, r, "?status=deleted", gone)
	if got := string(bytes.TrimSpace(identifiersField(t, view))); got != "[]" {
		t.Errorf("identifiers = %s, want []", got)
	}
	if n := r.accounts.identifiersRead(gone); n != 0 {
		t.Errorf("the identifier read ran %d time(s) for a tombstone, want none", n)
	}
}

// TestTheAccountListShowsARowDeletedMidPageWithoutIdentifiers checks that a row deleted mid-page answers with an empty array, not a failure.
func TestTheAccountListShowsARowDeletedMidPageWithoutIdentifiers(t *testing.T) {
	r := newRig(t)
	r.accounts.putIdentifiers(userID, authn.Identifier{Kind: authn.IdentifierEmail, Value: "alice@example.com"})
	r.accounts.vanish(userID)
	view := listAccountView(t, r, userID)
	if got := string(bytes.TrimSpace(identifiersField(t, view))); got != "[]" {
		t.Errorf("identifiers = %s, want []", got)
	}
	rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts/"+string(userID), nil, fresh()...)
	if rec.Code != http.StatusNotFound {
		t.Errorf("the single read of a gone account: status = %d, want 404; body %s", rec.Code, rec.Body.String())
	}
}
