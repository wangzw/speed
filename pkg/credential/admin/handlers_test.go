package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/credential"
)

var readOps = []string{"Get", "List", "Holders", "Kinds"}

func writeCalls(r *routeRig) []credentialCall {
	var writes []credentialCall
	for _, call := range r.credentials.recorded() {
		if !slices.Contains(readOps, call.op) {
			writes = append(writes, call)
		}
	}
	return writes
}

func writeSpecs() []routeSpec {
	return slices.DeleteFunc(slices.Clone(routeSpecs), func(s routeSpec) bool { return !s.write() })
}

// TestCreateOwnerAndGeneratedID checks that a create gives the core a generated identifier, the group's owner and the effective account, and that the audit row and the answer carry the same identifier.
func TestCreateOwnerAndGeneratedID(t *testing.T) {
	for _, fx := range groupFixtures {
		t.Run(fx.name, func(t *testing.T) {
			r := newRouteRig(t)
			r.prime(fx)
			body := createBody()
			if fx.g == selfGroup {
				body["unattended"] = true
			}
			w := r.call(r.as(), http.MethodPost, fx.base, body)
			if w.Code != http.StatusCreated {
				t.Fatalf("create answered %d %s, want 201", w.Code, w.Body.String())
			}
			creates := writeCalls(r)
			if len(creates) != 1 || creates[0].op != "Create" {
				t.Fatalf("the core was called for %+v, want one Create", creates)
			}
			spec := creates[0].spec
			if _, err := uuid.Parse(spec.ID); err != nil {
				t.Errorf("the identifier %q handed to the core is not a generated UUID: %v", spec.ID, err)
			}
			if spec.Owner != fx.own || spec.CreatedBy != string(memberAccount) {
				t.Errorf("owner %+v and creator %q, want %+v and %q", spec.Owner, spec.CreatedBy, fx.own, memberAccount)
			}
			if spec.Unattended != (fx.g == selfGroup) {
				t.Errorf("unattended = %v, want it carried only in the self-service group", spec.Unattended)
			}
			rows := r.audit.entries()
			if len(rows) != 1 || rows[0].Object != "credential:"+spec.ID || rows[0].Detail[detailRecordID] != spec.ID {
				t.Errorf("audit rows = %+v, want one naming the credential %s", rows, spec.ID)
			}
			var view CredentialAdminCredentialView
			if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || view.ID != spec.ID {
				t.Errorf("the answer carries the id %q (%v), want %s", view.ID, err, spec.ID)
			}

			again := r.call(r.as(), http.MethodPost, fx.base, body)
			if again.Code != http.StatusCreated {
				t.Fatalf("the second create answered %d", again.Code)
			}
			if second := writeCalls(r)[1].spec.ID; second == spec.ID {
				t.Errorf("two creates were given the same identifier %s", second)
			}
		})
	}

	t.Run("an impersonated tenant create records the impersonated account", func(t *testing.T) {
		r := newRouteRig(t)
		r.prime(groupFixtures[0])
		w := r.call(r.as(impersonating()...), http.MethodPost, tenantBase, createBody())
		if w.Code != http.StatusCreated {
			t.Fatalf("create answered %d %s, want 201", w.Code, w.Body.String())
		}
		if got := writeCalls(r)[0].spec.CreatedBy; got != string(memberAccount) {
			t.Errorf("created by %q, want the impersonated account %q", got, memberAccount)
		}
	})
}

// TestAuditBeforeAction checks that the allowed audit row is written before the core is called on every write route.
func TestAuditBeforeAction(t *testing.T) {
	for _, fx := range groupFixtures {
		for _, spec := range writeSpecs() {
			t.Run(fx.name+" "+spec.name, func(t *testing.T) {
				r := newRouteRig(t)
				r.prime(fx)
				seen := -1
				r.credentials.onCall = func(op string) {
					if op == spec.op {
						seen = len(r.audit.entries())
					}
				}
				w := r.call(r.as(), spec.method, fx.base+spec.suffix, spec.body)
				if w.Code != spec.status {
					t.Fatalf("answered %d %s, want %d", w.Code, w.Body.String(), spec.status)
				}
				if seen != 1 {
					t.Errorf("the core saw %d audit rows when %s ran, want the allowed row already written", seen, spec.op)
				}
				if rows := r.audit.entries(); len(rows) != 1 || rows[0].Outcome != audit.OutcomeSuccess {
					t.Errorf("audit rows = %+v, want the one allowed row", rows)
				}
			})
		}
	}
}

// TestUnwritableAuditRefusesCreate checks that a write whose audit row cannot be written answers 503 and changes nothing.
func TestUnwritableAuditRefusesCreate(t *testing.T) {
	const cause = "the audit store is down"
	for _, fx := range groupFixtures {
		for _, spec := range writeSpecs() {
			t.Run(fx.name+" "+spec.name, func(t *testing.T) {
				r := newRouteRig(t)
				r.prime(fx)
				r.audit.fail(errors.New(cause))
				w := r.call(r.as(), spec.method, fx.base+spec.suffix, spec.body)
				if w.Code != http.StatusServiceUnavailable {
					t.Fatalf("answered %d %s, want 503", w.Code, w.Body.String())
				}
				if strings.Contains(w.Body.String(), cause) {
					t.Errorf("the answer %q carries the cause", w.Body.String())
				}
				if !strings.Contains(r.logs.String(), cause) {
					t.Errorf("the log %q does not hold the cause", r.logs.String())
				}
				if writes := writeCalls(r); len(writes) != 0 {
					t.Errorf("the core was called for %+v, want no change", writes)
				}
				if got := r.store.created(); len(got) != 0 {
					t.Errorf("the system holds the new credentials %+v, want none", got)
				}
			})
		}
	}
}

// TestRefusedWriteLeavesFailedAuditRow checks that a refused write leaves the allowed row followed by a failed row with the same action id.
func TestRefusedWriteLeavesFailedAuditRow(t *testing.T) {
	for _, fx := range groupFixtures {
		for _, spec := range writeSpecs() {
			t.Run(fx.name+" "+spec.name, func(t *testing.T) {
				r := newRouteRig(t)
				r.prime(fx)
				r.store.refuse[spec.op] = credential.ErrUpstream
				w := r.call(r.as(), spec.method, fx.base+spec.suffix, spec.body)
				if w.Code != http.StatusBadGateway || problemType(t, w) != typePrefix+upstreamCode {
					t.Fatalf("answered %d %s, want the upstream 502", w.Code, w.Body.String())
				}
				rows := r.audit.entries()
				if len(rows) != 2 {
					t.Fatalf("audit rows = %+v, want the allowed row and the failed row", rows)
				}
				allowed, failed := rows[0], rows[1]
				if allowed.Outcome != audit.OutcomeSuccess || failed.Outcome != audit.OutcomeFailed {
					t.Errorf("outcomes = %q then %q, want success then failed", allowed.Outcome, failed.Outcome)
				}
				if allowed.Action != spec.action || failed.Action != spec.action || allowed.Object != failed.Object {
					t.Errorf("rows %+v and %+v, want one action and one object", allowed, failed)
				}
				if id := allowed.Detail[detailActionID]; id == "" || failed.Detail[detailActionID] != id {
					t.Errorf("action ids %q and %q, want the same non-empty id", id, failed.Detail[detailActionID])
				}
			})
		}
	}
}

// TestAuditDetailIsClosedSet checks that the audit rows of the writes carry only the closed set of detail keys and no field value.
func TestAuditDetailIsClosedSet(t *testing.T) {
	allowed := []string{detailActionID, detailRecordID, detailKind, detailOwner, detailForce}
	for _, fx := range groupFixtures {
		for _, spec := range writeSpecs() {
			t.Run(fx.name+" "+spec.name, func(t *testing.T) {
				r := newRouteRig(t)
				r.prime(fx)
				if w := r.call(r.as(), spec.method, fx.base+spec.suffix, spec.body); w.Code != spec.status {
					t.Fatalf("answered %d %s, want %d", w.Code, w.Body.String(), spec.status)
				}
				rows := r.audit.entries()
				if len(rows) != 1 {
					t.Fatalf("audit rows = %+v, want one", rows)
				}
				detail := rows[0].Detail
				for key, value := range detail {
					if !slices.Contains(allowed, key) {
						t.Errorf("the detail carries the key %q", key)
					}
					if strings.Contains(value, secretMarker) {
						t.Errorf("the detail %q holds a field value", key)
					}
				}
				wantOwner := ownerTenant
				if fx.g == selfGroup {
					wantOwner = ownerUser
				}
				if detail[detailOwner] != wantOwner || detail[detailKind] != "static" || detail[detailRecordID] == "" {
					t.Errorf("detail = %v, want owner %s, kind static and the credential id", detail, wantOwner)
				}
				if _, forced := detail[detailForce]; forced != (spec.action == actionDelete) {
					t.Errorf("detail = %v, want force exactly on a delete", detail)
				}
			})
		}
	}
}

// TestNoSecretInResponsesLogsOrAudit checks that a field value reaches the core and appears in no answer, log line or audit row.
func TestNoSecretInResponsesLogsOrAudit(t *testing.T) {
	for _, fx := range groupFixtures {
		t.Run(fx.name, func(t *testing.T) {
			r := newRouteRig(t)
			r.prime(fx)
			var answers []string
			do := func(spec routeSpec, wantStatus int) {
				w := r.call(r.as(), spec.method, fx.base+spec.suffix, spec.body)
				if w.Code != wantStatus {
					t.Fatalf("%s answered %d %s, want %d", spec.name, w.Code, w.Body.String(), wantStatus)
				}
				answers = append(answers, w.Body.String())
			}
			for _, spec := range routeSpecs {
				do(spec, spec.status)
			}
			r.store.refuse["Create"] = credential.ErrInvalidSpec
			do(routeSpecs[4], http.StatusBadRequest)

			fieldsGiven := 0
			for _, call := range writeCalls(r) {
				if string(call.spec.Fields["token"]) == secretMarker || string(call.fields["token"]) == secretMarker {
					fieldsGiven++
				}
			}
			if fieldsGiven != 3 {
				t.Fatalf("the core was given the field value %d times, want 3: two creates and a replace", fieldsGiven)
			}
			seen := append(answers, r.logs.String(), fmt.Sprintf("%+v", r.audit.entries()))
			for i, text := range seen {
				if strings.Contains(text, secretMarker) {
					t.Errorf("the field value appears in output %d: %q", i, text)
				}
			}
		})
	}
}

// TestDeleteForce checks that deleting a credential in use is refused with in-use unless force is true.
func TestDeleteForce(t *testing.T) {
	for _, fx := range groupFixtures {
		t.Run(fx.name, func(t *testing.T) {
			r := newRouteRig(t)
			r.prime(fx)
			r.store.inUse = true

			w := r.call(r.as(), http.MethodDelete, fx.base+"/c1", nil)
			if w.Code != http.StatusConflict || problemType(t, w) != typePrefix+inUseCode {
				t.Fatalf("an unforced delete answered %d %s, want the in-use 409", w.Code, w.Body.String())
			}
			rows := r.audit.entries()
			if len(rows) != 2 || rows[0].Detail[detailForce] != "false" || rows[1].Outcome != audit.OutcomeFailed {
				t.Errorf("audit rows = %+v, want an allowed row with force false and a failed row", rows)
			}

			w = r.call(r.as(), http.MethodDelete, fx.base+"/c1?force=true", nil)
			if w.Code != http.StatusNoContent {
				t.Fatalf("a forced delete answered %d %s, want 204", w.Code, w.Body.String())
			}
			deletes := writeCalls(r)
			if last := deletes[len(deletes)-1]; last.op != "Delete" || !last.opts.Force || last.id != "c1" {
				t.Errorf("the last call = %+v, want a forced Delete of c1", last)
			}
			rows = r.audit.entries()
			if len(rows) != 3 || rows[2].Detail[detailForce] != "true" || rows[2].Outcome != audit.OutcomeSuccess {
				t.Errorf("audit rows = %+v, want a third row with force true", rows)
			}
		})
	}
}

// TestKindsListsOptionalInputs checks that the kinds route lists each kind with its optional inputs and the providers, and needs no permission in the self-service group.
func TestKindsListsOptionalInputs(t *testing.T) {
	for _, fx := range groupFixtures {
		t.Run(fx.name, func(t *testing.T) {
			r := newRouteRig(t)
			r.prime(fx)
			r.credentials.kinds = []credential.KindInfo{
				{Name: "ssh-key", Form: credential.FormSigning, Inputs: []string{"private_key"}, OptionalInputs: []string{"passphrase"}},
				{Name: "oauth-github", Form: credential.FormValue, Auth: true},
			}
			w := r.call(r.as(), http.MethodGet, fx.base+"/kinds", nil)
			if w.Code != http.StatusOK {
				t.Fatalf("answered %d %s, want 200", w.Code, w.Body.String())
			}
			const want = `{"kinds":[` +
				`{"name":"ssh-key","form":"signing","creatable":true,"free_form":false,"inputs":["private_key"],"optional_inputs":["passphrase"]},` +
				`{"name":"oauth-github","form":"value","creatable":false,"free_form":false,"inputs":[],"optional_inputs":[]}` +
				`],"providers":["github"]}`
			if got := strings.TrimSpace(w.Body.String()); got != want {
				t.Errorf("kinds answer =\n%s\nwant\n%s", got, want)
			}
			asked, _ := r.guard.decisions()
			if fx.g == selfGroup && len(asked) != 0 {
				t.Errorf("the self-service kinds route asked the guard for %v, want no permission", asked)
			}
			if fx.g == tenantGroup && !slices.Equal(asked, []authz.Permission{PermissionRead}) {
				t.Errorf("the tenant kinds route asked for %v, want credential.read", asked)
			}
		})
	}
}

// TestBadRequestIsInvalidBeforeAudit checks that a refused request is a 400 of the invalid class that writes no audit row and changes nothing.
func TestBadRequestIsInvalidBeforeAudit(t *testing.T) {
	cases := []struct {
		name   string
		method string
		suffix string
		body   any
		only   group
	}{
		{"a malformed body", http.MethodPost, "", `{"name":`, 0},
		{"an unknown member", http.MethodPost, "", map[string]any{"name": "n", "kind": "static", "fields": map[string]string{"a": "b"}, "bogus": 1}, 0},
		{"a field of the wrong shape", http.MethodPost, "", `{"name":"n","kind":"static","fields":{"a":1}}`, 0},
		{"an empty name", http.MethodPost, "", map[string]any{"name": " ", "kind": "static", "fields": map[string]string{"a": "b"}}, 0},
		{"an unknown kind", http.MethodPost, "", map[string]any{"name": "n", "kind": "nope", "fields": map[string]string{"a": "b"}}, 0},
		{"a kind that takes fields given none", http.MethodPost, "", map[string]any{"name": "n", "kind": "static"}, 0},
		{"an unattended member in the tenant group", http.MethodPost, "", map[string]any{"name": "n", "kind": "static", "fields": map[string]string{"a": "b"}, "unattended": true}, tenantGroup},
		{"a replace without fields", http.MethodPut, "/c1/secret", map[string]any{"fields": map[string]string{}}, 0},
		{"an update with a blank name", http.MethodPatch, "/c1", map[string]any{"name": ""}, 0},
		{"an unattended member in a tenant update", http.MethodPatch, "/c1", map[string]any{"unattended": true}, tenantGroup},
		{"a force that is not a boolean", http.MethodDelete, "/c1?force=maybe", nil, 0},
	}
	for _, fx := range groupFixtures {
		for _, tc := range cases {
			if tc.only != 0 && tc.only != fx.g {
				continue
			}
			t.Run(fx.name+" "+tc.name, func(t *testing.T) {
				r := newRouteRig(t)
				r.prime(fx)
				w := r.call(r.as(), tc.method, fx.base+tc.suffix, tc.body)
				if w.Code != http.StatusBadRequest || problemType(t, w) != typePrefix+invalidCode {
					t.Fatalf("answered %d %s, want the invalid 400", w.Code, w.Body.String())
				}
				if rows := r.audit.entries(); len(rows) != 0 {
					t.Errorf("audit rows = %+v, want none", rows)
				}
				if writes := writeCalls(r); len(writes) != 0 {
					t.Errorf("the core was called for %+v, want no change", writes)
				}
			})
		}
	}
}

// TestMappedSentinelsAnswerTheirMappingOnEveryRoute checks that every mapped sentinel a route's core call can answer reaches the client with the status and problem type of the mapping table, not as the 500 a status the route does not declare would become.
func TestMappedSentinelsAnswerTheirMappingOnEveryRoute(t *testing.T) {
	gone := []error{credential.ErrNotFound, credential.ErrNotPermitted, credential.ErrUnavailable}
	invalid := []error{credential.ErrInvalidUse, credential.ErrInvalidSpec, credential.ErrUnknownKind, credential.ErrUnknownKey}
	elsewhere := []error{
		credential.ErrAddressNotAllowed, credential.ErrUpstream, credential.ErrRejected, credential.ErrBadParams,
		credential.ErrUnsupported,
	}
	receives := map[string][]error{
		"list":    elsewhere,
		"kinds":   elsewhere,
		"get":     slices.Concat(gone, elsewhere),
		"holders": slices.Concat(gone, elsewhere),
		"create":  slices.Concat(invalid, []error{credential.ErrNameTaken, credential.ErrIDTaken, credential.ErrQuotaExceeded}, elsewhere),
		"replace": slices.Concat(gone, invalid, elsewhere),
		"update":  slices.Concat(gone, invalid, []error{credential.ErrNameTaken}, elsewhere),
		"disable": slices.Concat(gone, elsewhere),
		"enable":  slices.Concat(gone, elsewhere),
		"delete":  slices.Concat(gone, []error{credential.ErrInUse}, elsewhere),
	}
	authorizationOnly := []error{credential.ErrAccountChange, credential.ErrPending, credential.ErrAuthFailed}
	mapped := func(sentinel error) (failureRow, bool) {
		for _, row := range failureTable {
			if errors.Is(sentinel, row.sentinel) {
				return row, true
			}
		}
		return failureRow{}, false
	}

	covered := slices.Clone(authorizationOnly)
	for _, spec := range routeSpecs {
		sentinels, ok := receives[spec.name]
		if !ok {
			t.Errorf("the route %s has no sentinels listed", spec.name)
		}
		covered = append(covered, sentinels...)
		for _, sentinel := range sentinels {
			want, ok := mapped(sentinel)
			if !ok {
				t.Errorf("%v is not in the mapping table", sentinel)
				continue
			}
			for _, fx := range groupFixtures {
				t.Run(fmt.Sprintf("%s %s %v", fx.name, spec.name, sentinel), func(t *testing.T) {
					r := newRouteRig(t)
					r.prime(fx)
					r.store.refuse[spec.op] = sentinel
					w := r.call(r.as(), spec.method, fx.base+spec.suffix, spec.body)
					if w.Code == http.StatusInternalServerError {
						t.Fatalf("answered 500 %s, want %d %s", w.Body.String(), want.status, want.typ)
					}
					if w.Code != want.status || problemType(t, w) != want.typ {
						t.Errorf("answered %d %s, want %d %s", w.Code, w.Body.String(), want.status, want.typ)
					}
				})
			}
		}
	}
	for _, row := range failureTable {
		if !slices.Contains(covered, row.sentinel) {
			t.Errorf("no route sends %v, and it is not listed as reaching only the authorization routes", row.sentinel)
		}
	}
}
