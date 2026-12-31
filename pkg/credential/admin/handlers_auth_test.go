package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/credential"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/pathguard"
)

// TestRoutesRegisterWithoutConflict checks that both groups' fifteen routes mount on one gin engine without a panic, and that the requests whose paths the credential and authorization routes could both claim reach the handler they belong to.
func TestRoutesRegisterWithoutConflict(t *testing.T) {
	for _, fx := range groupFixtures {
		t.Run(fx.name, func(t *testing.T) {
			r := newAuthRig(t)
			r.prime(fx)

			var mounted []string
			for _, info := range r.engine.Routes() {
				mounted = append(mounted, info.Method+" "+info.Path)
			}
			for _, g := range groups {
				set, spec := tenantOperations, tenantSpec
				if g == selfGroup {
					set, spec = selfOperations, selfSpec
				}
				for _, declared := range set {
					d := declared.Descriptor()
					if want := d.Method + " " + spec.ResolvePath(d.Path); !slices.Contains(mounted, want) {
						t.Errorf("the engine does not carry %s", want)
					}
				}
			}
			if len(mounted) != 30 {
				t.Errorf("the engine carries %d routes, want fifteen of each group: %v", len(mounted), mounted)
			}

			r.seed("holders", fx.own, credential.FlowCode)
			r.seed("x", fx.own, credential.FlowDevice)
			cases := []struct {
				method, path string
				body         any
				authorizer   []string
				credentials  []string
			}{
				{http.MethodGet, authBase(fx) + "/holders", nil, []string{"Session"}, nil},
				{http.MethodPost, authBase(fx) + "/complete", map[string]any{"state": "unknown", "code": "c"}, []string{"Complete"}, nil},
				{http.MethodPost, authBase(fx) + "/x/poll", nil, []string{"Session", "Poll"}, []string{"Get"}},
				{http.MethodGet, fx.base + "/kinds", nil, []string{"Providers"}, []string{"Kinds"}},
				{http.MethodGet, fx.base + "/x/holders", nil, nil, []string{"Get", "Holders"}},
			}
			for _, tc := range cases {
				authBefore, credBefore := len(r.auth.recorded()), len(r.credentials.recorded())
				r.call(r.as(), tc.method, tc.path, tc.body)
				auth := r.auth.ops()[authBefore:]
				cred := coreOps(r.credentials.recorded()[credBefore:])
				if !slices.Equal(auth, tc.authorizer) || !slices.Equal(cred, tc.credentials) {
					t.Errorf("%s %s called the authorizer for %v and the credentials for %v, want %v and %v",
						tc.method, tc.path, auth, cred, tc.authorizer, tc.credentials)
				}
			}
			if calls := r.auth.recorded(); calls[0].id != "holders" {
				t.Errorf("GET %s/holders read the session %q, want holders", authBase(fx), calls[0].id)
			}
			if got := r.credentials.recorded(); got[len(got)-2].id != "x" {
				t.Errorf("GET %s/x/holders read the credential %q, want x", fx.base, got[len(got)-2].id)
			}
		})
	}
}

// foreignOwners are the owners of sessions and credentials outside each
// group's scope.
var foreignOwners = map[group][]credential.Owner{
	tenantGroup: {{User: string(memberAccount)}, {User: string(otherAccount)}},
	selfGroup:   {{}, {User: string(otherAccount)}},
}

func wantNull(t *testing.T, body map[string]json.RawMessage, names ...string) {
	t.Helper()
	for _, name := range names {
		raw, ok := body[name]
		if !ok || string(raw) != "null" {
			t.Errorf("the member %s is %s, want null", name, raw)
		}
	}
}

func wantSet(t *testing.T, body map[string]json.RawMessage, names ...string) {
	t.Helper()
	for _, name := range names {
		if raw, ok := body[name]; !ok || string(raw) == "null" {
			t.Errorf("the member %s is %s, want a value", name, raw)
		}
	}
}

// TestAuthorizationRoutes checks the success path of each authorization route in both groups, and which members each flow's begin answer carries.
func TestAuthorizationRoutes(t *testing.T) {
	for _, fx := range groupFixtures {
		t.Run(fx.name, func(t *testing.T) {
			r := newAuthRig(t)

			w := r.call(r.as(), http.MethodPost, authBase(fx), beginRequestBody(credential.FlowCode))
			if w.Code != http.StatusCreated {
				t.Fatalf("a code begin answered %d %s, want 201", w.Code, w.Body.String())
			}
			code := answerMembers(t, w)
			wantSet(t, code, "id", "status", "flow", "expires_at", "url", "state")
			wantNull(t, code, "user_code", "verification_url", "interval", "credential", "reason")
			codeView := decodeAuthView(t, w)
			if codeView.Status != "pending" || textOf(codeView.URL) != urlMarker || !strings.HasPrefix(textOf(codeView.State), stateMarker) {
				t.Errorf("the code begin answered %s, want pending with the url and state", w.Body.String())
			}

			w = r.call(r.as(), http.MethodPost, authBase(fx), beginRequestBody(credential.FlowDevice))
			if w.Code != http.StatusCreated {
				t.Fatalf("a device begin answered %d %s, want 201", w.Code, w.Body.String())
			}
			device := answerMembers(t, w)
			wantSet(t, device, "id", "status", "flow", "expires_at", "user_code", "verification_url", "interval")
			wantNull(t, device, "url", "state", "credential", "reason")
			deviceView := decodeAuthView(t, w)
			if textOf(deviceView.UserCode) != userCodeMarker || textOf(deviceView.VerificationURL) != verifyAddress ||
				deviceView.Interval == nil || *deviceView.Interval != 5 {
				t.Errorf("the device begin answered %s, want the user code, the address and an interval of 5", w.Body.String())
			}

			w = r.call(r.as(), http.MethodPost, authBase(fx)+"/complete", map[string]any{"state": *codeView.State, "code": codeMarker})
			if w.Code != http.StatusOK {
				t.Fatalf("complete answered %d %s, want 200", w.Code, w.Body.String())
			}
			completed := answerMembers(t, w)
			wantSet(t, completed, "status", "credential")
			wantNull(t, completed, "id", "flow", "expires_at", "url", "state", "user_code", "verification_url", "interval", "reason")
			if view := decodeAuthView(t, w); view.Status != "completed" || view.Credential.ID != r.auth.recorded()[0].request.NewID {
				t.Errorf("complete answered %s, want completed with the credential begun", w.Body.String())
			}

			w = r.call(r.as(), http.MethodPost, authBase(fx)+"/"+*deviceView.ID+"/poll", nil)
			if w.Code != http.StatusOK {
				t.Fatalf("poll answered %d %s, want 200", w.Code, w.Body.String())
			}
			if view := decodeAuthView(t, w); view.Status != "completed" || view.Credential == nil || view.Credential.ID != obtainedID {
				t.Errorf("poll answered %s, want completed with the credential", w.Body.String())
			}

			w = r.call(r.as(), http.MethodGet, authBase(fx)+"/"+*deviceView.ID, nil)
			if w.Code != http.StatusOK {
				t.Fatalf("show answered %d %s, want 200", w.Code, w.Body.String())
			}
			if view := decodeAuthView(t, w); view.Status != "completed" || view.Credential == nil {
				t.Errorf("show answered %s, want the completed session with its credential", w.Body.String())
			}

			pending := r.seed("to-cancel", fx.own, credential.FlowDevice)
			w = r.call(r.as(), http.MethodDelete, authBase(fx)+"/"+pending, nil)
			if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
				t.Fatalf("cancel answered %d %q, want 204 without a body", w.Code, w.Body.String())
			}
		})
	}
}

// TestBeginOwnerAndGeneratedID checks what a begin hands the core in each group, that the audit row names the identifier the core is given, and that a re-authorization names the existing credential instead.
func TestBeginOwnerAndGeneratedID(t *testing.T) {
	for _, fx := range groupFixtures {
		t.Run(fx.name, func(t *testing.T) {
			r := newAuthRig(t)
			r.begin(fx, credential.FlowCode)
			req := r.auth.recorded()[0].request
			if _, err := uuid.Parse(req.NewID); err != nil {
				t.Errorf("the new credential's identifier %q is not a generated UUID: %v", req.NewID, err)
			}
			if req.Owner != fx.own || req.CreatedBy != string(memberAccount) || req.Credential != "" {
				t.Errorf("owner %+v, creator %q and credential %q, want %+v, %q and none",
					req.Owner, req.CreatedBy, req.Credential, fx.own, memberAccount)
			}
			if req.Unattended != (fx.g == tenantGroup) {
				t.Errorf("unattended = %v, want true only in the tenant group", req.Unattended)
			}
			if req.Provider != "github" || req.Flow != credential.FlowCode || req.Name != "github token" ||
				!slices.Equal(req.Scopes, []string{"repo"}) {
				t.Errorf("the request %+v does not carry the body", req)
			}
			rows := r.audit.entries()
			if len(rows) != 1 || rows[0].Action != actionAuthBegin || rows[0].Object != "credential:"+req.NewID ||
				rows[0].Detail[detailRecordID] != req.NewID || rows[0].Detail[detailProvider] != "github" ||
				rows[0].Detail[detailFlow] != "code" || rows[0].Detail[detailOwner] != ownerClass(fx.own) {
				t.Errorf("audit rows = %+v, want one begin row naming %s", rows, req.NewID)
			}

			r.begin(fx, credential.FlowCode)
			if second := r.auth.recorded()[1].request.NewID; second == req.NewID {
				t.Errorf("two begins were given the same identifier %s", second)
			}

			r.prime(fx)
			w := r.call(r.as(), http.MethodPost, authBase(fx), map[string]any{"provider": "github", "flow": "device", "credential": "c1"})
			if w.Code != http.StatusCreated {
				t.Fatalf("a re-authorization answered %d %s, want 201", w.Code, w.Body.String())
			}
			calls := r.auth.recorded()
			again := calls[len(calls)-1].request
			if again.NewID != "" || again.Credential != "c1" {
				t.Errorf("the re-authorization carries NewID %q and Credential %q, want none and c1", again.NewID, again.Credential)
			}
			rows = r.audit.entries()
			if last := rows[len(rows)-1]; last.Detail[detailRecordID] != "c1" || last.Object != "credential:c1" {
				t.Errorf("the re-authorization's audit row is %+v, want it to name c1", last)
			}
		})
	}
}

// TestReauthorizationChecksScope checks that a re-authorization naming a credential outside the group's scope, or one that does not exist, is the not-found 404 before any audit row or call to the authorizer.
func TestReauthorizationChecksScope(t *testing.T) {
	for _, fx := range groupFixtures {
		cases := map[string]func(r *authRig){}
		for _, owner := range foreignOwners[fx.g] {
			cases[fmt.Sprintf("owned by %+v", owner)] = func(r *authRig) {
				r.credentials.result = credential.Credential{ID: "c1", Owner: owner}
			}
		}
		cases["that does not exist"] = func(r *authRig) { r.store.refuse["Get"] = credential.ErrNotFound }
		for name, arrange := range cases {
			t.Run(fx.name+" a credential "+name, func(t *testing.T) {
				r := newAuthRig(t)
				arrange(r)
				w := r.call(r.as(), http.MethodPost, authBase(fx), map[string]any{"provider": "github", "flow": "code", "credential": "c1"})
				if w.Code != http.StatusNotFound || problemType(t, w) != typeNotFound {
					t.Fatalf("answered %d %s, want the not-found 404", w.Code, w.Body.String())
				}
				if rows := r.audit.entries(); len(rows) != 0 {
					t.Errorf("audit rows = %+v, want none", rows)
				}
				if ops := r.auth.ops(); len(ops) != 0 {
					t.Errorf("the authorizer was called for %v, want never", ops)
				}
			})
		}
	}
}

// TestCompleteChecksOwner checks that a completion hands the core the group's owner, refuses an empty state before the core, answers 404 for a session of another owner or group, and answers a repeated completion the same.
func TestCompleteChecksOwner(t *testing.T) {
	for _, fx := range groupFixtures {
		t.Run(fx.name, func(t *testing.T) {
			r := newAuthRig(t)
			begun := r.begin(fx, credential.FlowCode)
			body := map[string]any{"state": *begun.State, "code": codeMarker}
			first := r.call(r.as(), http.MethodPost, authBase(fx)+"/complete", body)
			if first.Code != http.StatusOK {
				t.Fatalf("complete answered %d %s, want 200", first.Code, first.Body.String())
			}
			calls := r.auth.recorded()
			if last := calls[len(calls)-1]; last.op != "Complete" || last.owner != fx.own || last.state != *begun.State || last.code != codeMarker {
				t.Errorf("the core was called %+v, want Complete with the owner %+v and the callback", last, fx.own)
			}
			second := r.call(r.as(), http.MethodPost, authBase(fx)+"/complete", body)
			if second.Code != http.StatusOK || second.Body.String() != first.Body.String() {
				t.Errorf("a repeated completion answered %d %s, want the same %s", second.Code, second.Body.String(), first.Body.String())
			}
			rows := r.audit.entries()
			if last := rows[len(rows)-1]; last.Action != actionAuthComplete || last.Object != "" || len(last.Detail) != 2 ||
				last.Detail[detailOwner] != ownerClass(fx.own) {
				t.Errorf("the completion's audit row is %+v, want one with the owner alone", last)
			}

			for name, bad := range map[string]any{
				"an empty state":   map[string]any{"state": "", "code": codeMarker},
				"a blank state":    map[string]any{"state": "  ", "code": codeMarker},
				"no state":         map[string]any{"code": codeMarker},
				"a stray member":   map[string]any{"state": "s", "code": "c", "error": "access_denied"},
				"a malformed body": `{"state":`,
			} {
				before := r.auth.called("Complete")
				rowsBefore := len(r.audit.entries())
				w := r.call(r.as(), http.MethodPost, authBase(fx)+"/complete", bad)
				if w.Code != http.StatusBadRequest || problemType(t, w) != typePrefix+invalidCode {
					t.Errorf("%s answered %d %s, want the invalid 400", name, w.Code, w.Body.String())
				}
				if r.auth.called("Complete") != before || len(r.audit.entries()) != rowsBefore {
					t.Errorf("%s reached the core or the audit", name)
				}
			}

			w := r.call(r.as(), http.MethodPost, authBase(fx)+"/complete", map[string]any{"state": "unknown", "code": codeMarker})
			if w.Code != http.StatusNotFound || problemType(t, w) != typeNotFound {
				t.Errorf("an unknown state answered %d %s, want the not-found 404", w.Code, w.Body.String())
			}
		})
	}

	t.Run("a session begun in one group does not complete in the other", func(t *testing.T) {
		for i, fx := range groupFixtures {
			other := groupFixtures[1-i]
			r := newAuthRig(t)
			begun := r.begin(fx, credential.FlowCode)
			w := r.call(r.as(), http.MethodPost, authBase(other)+"/complete", map[string]any{"state": *begun.State, "code": codeMarker})
			if w.Code != http.StatusNotFound || problemType(t, w) != typeNotFound {
				t.Errorf("begun in %s, completed in %s: answered %d %s, want the not-found 404", fx.name, other.name, w.Code, w.Body.String())
			}
		}
	})

	t.Run("another member does not complete a member's session", func(t *testing.T) {
		r := newAuthRig(t)
		begun := r.begin(groupFixtures[1], credential.FlowCode)
		w := r.call(r.as(authntest.WithAccount(otherAccount)), http.MethodPost, selfBase+"/authorizations/complete",
			map[string]any{"state": *begun.State, "code": codeMarker})
		if w.Code != http.StatusNotFound || problemType(t, w) != typeNotFound {
			t.Errorf("answered %d %s, want the not-found 404", w.Code, w.Body.String())
		}
	})
}

// TestCompleteWithEmptyCodeIsDenial checks that an empty or absent code still reaches the core, and that the failure answers authorization-failed with denied in the detail; a failure with a code carries no cause.
func TestCompleteWithEmptyCodeIsDenial(t *testing.T) {
	for _, fx := range groupFixtures {
		for name, body := range map[string]func(state string) map[string]any{
			"an empty code": func(state string) map[string]any { return map[string]any{"state": state, "code": ""} },
			"no code":       func(state string) map[string]any { return map[string]any{"state": state} },
		} {
			t.Run(fx.name+" "+name, func(t *testing.T) {
				r := newAuthRig(t)
				begun := r.begin(fx, credential.FlowCode)
				w := r.call(r.as(), http.MethodPost, authBase(fx)+"/complete", body(*begun.State))
				if w.Code != http.StatusConflict || problemType(t, w) != typePrefix+authorizationFailedCode {
					t.Fatalf("answered %d %s, want the authorization-failed 409", w.Code, w.Body.String())
				}
				if got := problemDetail(t, w); got != "denied" {
					t.Errorf("the detail is %q, want denied", got)
				}
				calls := r.auth.recorded()
				if last := calls[len(calls)-1]; last.op != "Complete" || last.code != "" {
					t.Errorf("the core was called %+v, want Complete with an empty code", last)
				}
				rows := r.audit.entries()
				if len(rows) != 3 || rows[2].Outcome != audit.OutcomeFailed || rows[2].Detail[detailActionID] != rows[1].Detail[detailActionID] {
					t.Errorf("audit rows = %+v, want the begin row, then the allowed and failed completion rows", rows)
				}
			})
		}
	}

	t.Run("a failure with a code names no cause", func(t *testing.T) {
		r := newAuthRig(t)
		begun := r.begin(groupFixtures[0], credential.FlowCode)
		r.auth.failWith("Complete", fmt.Errorf("%w: rejected", credential.ErrAuthFailed))
		w := r.call(r.as(), http.MethodPost, tenantBase+"/authorizations/complete", map[string]any{"state": *begun.State, "code": codeMarker})
		if w.Code != http.StatusConflict || problemType(t, w) != typePrefix+authorizationFailedCode || problemDetail(t, w) != "" {
			t.Errorf("answered %d %s, want the authorization-failed 409 without a detail", w.Code, w.Body.String())
		}
	})
}

// TestPollAuditsEachCall checks that every poll writes its allowed row before the provider is asked, that polling a completed session answers the same credential, and that the self-service group refuses a poll while impersonating.
func TestPollAuditsEachCall(t *testing.T) {
	for _, fx := range groupFixtures {
		t.Run(fx.name, func(t *testing.T) {
			r := newAuthRig(t)
			id := r.seed("dev-1", fx.own, credential.FlowDevice)
			var seen []int
			r.auth.onCall = func(op string) {
				if op == "Poll" {
					seen = append(seen, len(r.audit.entries()))
				}
			}
			r.auth.failWith("Poll", credential.ErrPending)
			for range 2 {
				if w := r.call(r.as(), http.MethodPost, authBase(fx)+"/"+id+"/poll", nil); w.Code != http.StatusOK {
					t.Fatalf("a pending poll answered %d %s, want 200", w.Code, w.Body.String())
				}
			}
			r.auth.failWith("Poll", nil)
			first := r.call(r.as(), http.MethodPost, authBase(fx)+"/"+id+"/poll", nil)
			again := r.call(r.as(), http.MethodPost, authBase(fx)+"/"+id+"/poll", nil)
			if first.Code != http.StatusOK || again.Code != http.StatusOK {
				t.Fatalf("polls answered %d and %d, want 200", first.Code, again.Code)
			}
			if !slices.Equal(seen, []int{1, 3, 5, 6}) {
				t.Errorf("the provider was asked with %v audit rows written, want 1, 3, 5 and 6: an allowed row before each poll", seen)
			}
			if view := decodeAuthView(t, first); view.Credential == nil || view.Status != "completed" ||
				first.Body.String() != again.Body.String() {
				t.Errorf("the completed polls answered %s and %s, want the same credential", first.Body.String(), again.Body.String())
			}
			for _, row := range r.audit.entries() {
				if row.Action != actionAuthComplete || row.Object != "authorization:"+id || row.Detail[detailSessionID] != id ||
					row.Detail[detailFlow] != "device" || row.Detail[detailOwner] != ownerClass(fx.own) {
					t.Errorf("the poll row %+v does not name the session", row)
				}
			}
		})
	}

	t.Run("the self-service group refuses a poll while impersonating", func(t *testing.T) {
		r := newAuthRig(t)
		id := r.seed("dev-1", groupFixtures[1].own, credential.FlowDevice)
		w := r.call(r.as(impersonating()...), http.MethodPost, selfBase+"/authorizations/"+id+"/poll", nil)
		if w.Code != http.StatusForbidden || problemType(t, w) != authn.ImpersonationRestrictedProblemType {
			t.Fatalf("answered %d %s, want the impersonation-restricted 403", w.Code, w.Body.String())
		}
		if ops := r.auth.ops(); len(ops) != 0 {
			t.Errorf("the authorizer was called for %v, want never", ops)
		}
	})
}

// TestPollPendingIs200 checks that a poll the provider has not completed answers 200 pending with the interval and deadline of a fresh read, leaves a failed row beside its allowed row, and answers pending alone when that read fails.
func TestPollPendingIs200(t *testing.T) {
	for _, fx := range groupFixtures {
		t.Run(fx.name, func(t *testing.T) {
			r := newAuthRig(t)
			id := r.seed("dev-1", fx.own, credential.FlowDevice)
			r.auth.failWith("Poll", credential.ErrPending)
			w := r.call(r.as(), http.MethodPost, authBase(fx)+"/"+id+"/poll", nil)
			if w.Code != http.StatusOK {
				t.Fatalf("answered %d %s, want 200", w.Code, w.Body.String())
			}
			body := answerMembers(t, w)
			wantSet(t, body, "id", "expires_at", "interval")
			wantNull(t, body, "credential", "reason", "state", "url")
			if view := decodeAuthView(t, w); view.Status != "pending" || *view.Interval != 5 {
				t.Errorf("answered %s, want pending with an interval of 5", w.Body.String())
			}
			if ops := r.auth.ops(); !slices.Equal(ops, []string{"Session", "Poll", "Session"}) {
				t.Errorf("the authorizer was called for %v, want the scope read, the poll and the fresh read", ops)
			}
			rows := r.audit.entries()
			if len(rows) != 2 || rows[0].Outcome != audit.OutcomeSuccess || rows[1].Outcome != audit.OutcomeFailed ||
				rows[0].Detail[detailActionID] == "" || rows[1].Detail[detailActionID] != rows[0].Detail[detailActionID] {
				t.Errorf("audit rows = %+v, want an allowed and a failed row with one action id", rows)
			}

			r.auth.onCall = func(op string) {
				if op == "Poll" {
					r.auth.failWith("Session", errors.New("the session store is down"))
				}
			}
			w = r.call(r.as(), http.MethodPost, authBase(fx)+"/"+id+"/poll", nil)
			if w.Code != http.StatusOK {
				t.Fatalf("answered %d %s, want 200", w.Code, w.Body.String())
			}
			bare := answerMembers(t, w)
			wantNull(t, bare, "id", "flow", "expires_at", "interval", "credential", "reason")
			if view := decodeAuthView(t, w); view.Status != "pending" {
				t.Errorf("answered %s, want pending", w.Body.String())
			}
		})
	}
}

// TestPollFailureCarriesReason checks that a poll of a failed session answers authorization-failed with the session's classified cause, and no cause when it is outside the classified set.
func TestPollFailureCarriesReason(t *testing.T) {
	for _, fx := range groupFixtures {
		for reason, want := range map[string]string{"rejected": "rejected", "expired": "expired", "provider-said-no": ""} {
			t.Run(fx.name+" "+reason, func(t *testing.T) {
				r := newAuthRig(t)
				r.auth.put(credential.AuthSession{
					ID: "dev-1", Owner: fx.own, Flow: credential.FlowDevice, Status: credential.AuthFailed,
					Reason: reason, ExpiresAt: time.Now().Add(time.Hour),
				})
				r.auth.failWith("Poll", fmt.Errorf("%w: %s", credential.ErrAuthFailed, reason))
				w := r.call(r.as(), http.MethodPost, authBase(fx)+"/dev-1/poll", nil)
				if w.Code != http.StatusConflict || problemType(t, w) != typePrefix+authorizationFailedCode {
					t.Fatalf("answered %d %s, want the authorization-failed 409", w.Code, w.Body.String())
				}
				if got := problemDetail(t, w); got != want {
					t.Errorf("the detail is %q, want %q", got, want)
				}
				if rows := r.audit.entries(); len(rows) != 2 || rows[1].Outcome != audit.OutcomeFailed {
					t.Errorf("audit rows = %+v, want the allowed and the failed row", rows)
				}
			})
		}
	}
}

// sessionRoute is one route that names a session in its path.
type sessionRoute struct {
	name, method, suffix, op string
}

var sessionRoutes = []sessionRoute{
	{"poll", http.MethodPost, "/poll", "Poll"},
	{"show", http.MethodGet, "", ""},
	{"cancel", http.MethodDelete, "", "Cancel"},
}

// TestSessionScopeAndExpiry checks that a session outside the group's scope, an expired one and one that does not exist answer the not-found 404 on each route that names a session, before any audit row and without asking the provider.
func TestSessionScopeAndExpiry(t *testing.T) {
	for _, fx := range groupFixtures {
		sessions := map[string]*credential.AuthSession{"that does not exist": nil}
		for _, owner := range foreignOwners[fx.g] {
			sessions[fmt.Sprintf("owned by %+v", owner)] = &credential.AuthSession{
				ID: "s1", Owner: owner, Flow: credential.FlowDevice, Status: credential.AuthPending,
				ExpiresAt: time.Now().Add(time.Hour),
			}
		}
		sessions["that has expired"] = &credential.AuthSession{
			ID: "s1", Owner: fx.own, Flow: credential.FlowDevice, Status: credential.AuthPending,
			ExpiresAt: time.Now().Add(-time.Minute),
		}
		for name, s := range sessions {
			for _, route := range sessionRoutes {
				t.Run(fx.name+" "+route.name+" a session "+name, func(t *testing.T) {
					r := newAuthRig(t)
					if s != nil {
						r.auth.put(*s)
					}
					w := r.call(r.as(), route.method, authBase(fx)+"/s1"+route.suffix, nil)
					if w.Code != http.StatusNotFound || problemType(t, w) != typeNotFound {
						t.Fatalf("answered %d %s, want the not-found 404", w.Code, w.Body.String())
					}
					if ops := r.auth.ops(); !slices.Equal(ops, []string{"Session"}) {
						t.Errorf("the authorizer was called for %v, want the session read alone", ops)
					}
					if rows := r.audit.entries(); len(rows) != 0 {
						t.Errorf("audit rows = %+v, want none", rows)
					}
				})
			}
		}
	}
}

// TestViewDoesNotAskTheProvider checks that showing a session reads it without polling or auditing, carries a failed session's cause and a completed session's credential, and answers a completed session the same again.
func TestViewDoesNotAskTheProvider(t *testing.T) {
	for _, fx := range groupFixtures {
		t.Run(fx.name, func(t *testing.T) {
			r := newAuthRig(t)
			id := r.seed("dev-1", fx.own, credential.FlowDevice)
			w := r.call(r.as(), http.MethodGet, authBase(fx)+"/"+id, nil)
			if w.Code != http.StatusOK {
				t.Fatalf("answered %d %s, want 200", w.Code, w.Body.String())
			}
			pending := answerMembers(t, w)
			wantNull(t, pending, "state", "url", "credential", "reason")
			wantSet(t, pending, "user_code", "interval")

			r.auth.put(credential.AuthSession{
				ID: "failed-1", Owner: fx.own, Flow: credential.FlowCode, Status: credential.AuthFailed,
				Reason: "denied", ExpiresAt: time.Now().Add(time.Hour),
			})
			w = r.call(r.as(), http.MethodGet, authBase(fx)+"/failed-1", nil)
			if view := decodeAuthView(t, w); w.Code != http.StatusOK || view.Status != "failed" || textOf(view.Reason) != "denied" {
				t.Errorf("a failed session answered %d %s, want failed with the reason denied", w.Code, w.Body.String())
			}

			r.auth.put(credential.AuthSession{
				ID: "done-1", Owner: fx.own, Flow: credential.FlowCode, Status: credential.AuthCompleted,
				Credential: obtainedID, ExpiresAt: time.Now().Add(time.Hour),
			})
			first := r.call(r.as(), http.MethodGet, authBase(fx)+"/done-1", nil)
			again := r.call(r.as(), http.MethodGet, authBase(fx)+"/done-1", nil)
			if view := decodeAuthView(t, first); view.Credential == nil || view.Credential.ID != obtainedID ||
				first.Body.String() != again.Body.String() {
				t.Errorf("a completed session answered %s and then %s, want the same credential twice", first.Body.String(), again.Body.String())
			}
			r.store.refuse["Get"] = credential.ErrNotFound
			gone := r.call(r.as(), http.MethodGet, authBase(fx)+"/done-1", nil)
			wantNull(t, answerMembers(t, gone), "credential")

			for _, op := range r.auth.ops() {
				if op != "Session" {
					t.Errorf("showing a session called the authorizer for %s, want Session alone", op)
				}
			}
			if rows := r.audit.entries(); len(rows) != 0 {
				t.Errorf("showing a session wrote the audit rows %+v", rows)
			}
		})
	}
}

// TestCancelBusyIs409 checks that a cancel writes its allowed row before the core, answers authorization-busy while another call completes the session, and that a cancelled session no longer completes or polls.
func TestCancelBusyIs409(t *testing.T) {
	for _, fx := range groupFixtures {
		t.Run(fx.name, func(t *testing.T) {
			r := newAuthRig(t)
			id := r.seed("dev-1", fx.own, credential.FlowDevice)
			seen := -1
			r.auth.onCall = func(op string) {
				if op == "Cancel" {
					seen = len(r.audit.entries())
				}
			}
			r.auth.failWith("Cancel", credential.ErrPending)
			w := r.call(r.as(), http.MethodDelete, authBase(fx)+"/"+id, nil)
			if w.Code != http.StatusConflict || problemType(t, w) != typePrefix+authorizationBusyCode {
				t.Fatalf("answered %d %s, want the authorization-busy 409", w.Code, w.Body.String())
			}
			if seen != 1 {
				t.Errorf("the core saw %d audit rows when Cancel ran, want the allowed row already written", seen)
			}
			rows := r.audit.entries()
			if len(rows) != 2 || rows[0].Action != actionAuthCancel || rows[1].Outcome != audit.OutcomeFailed ||
				rows[1].Detail[detailActionID] != rows[0].Detail[detailActionID] || rows[0].Detail[detailSessionID] != id {
				t.Errorf("audit rows = %+v, want an allowed and a failed cancel row for %s", rows, id)
			}

			r.auth.failWith("Cancel", nil)
			begun := r.begin(fx, credential.FlowCode)
			if w = r.call(r.as(), http.MethodDelete, authBase(fx)+"/"+*begun.ID, nil); w.Code != http.StatusNoContent {
				t.Fatalf("cancel answered %d %s, want 204", w.Code, w.Body.String())
			}
			w = r.call(r.as(), http.MethodPost, authBase(fx)+"/complete", map[string]any{"state": *begun.State, "code": codeMarker})
			if w.Code != http.StatusNotFound || problemType(t, w) != typeNotFound {
				t.Errorf("completing a cancelled session answered %d %s, want the not-found 404", w.Code, w.Body.String())
			}
			w = r.call(r.as(), http.MethodPost, authBase(fx)+"/"+*begun.ID+"/poll", nil)
			if w.Code != http.StatusNotFound || problemType(t, w) != typeNotFound {
				t.Errorf("polling a cancelled session answered %d %s, want the not-found 404", w.Code, w.Body.String())
			}
		})
	}
}

// authWrite is one authorization write route, arranged against a rig.
type authWrite struct {
	name   string
	op     string
	action string
	call   func(r *authRig, fx groupFixture) (method, path string, body any)
}

var authWrites = []authWrite{
	{"begin", "Begin", actionAuthBegin, func(_ *authRig, fx groupFixture) (string, string, any) {
		return http.MethodPost, authBase(fx), beginRequestBody(credential.FlowCode)
	}},
	{"complete", "Complete", actionAuthComplete, func(r *authRig, fx groupFixture) (string, string, any) {
		r.seed("code-1", fx.own, credential.FlowCode)
		r.auth.withState("code-1", stateMarker)
		return http.MethodPost, authBase(fx) + "/complete", map[string]any{"state": stateMarker, "code": codeMarker}
	}},
	{"poll", "Poll", actionAuthComplete, func(r *authRig, fx groupFixture) (string, string, any) {
		return http.MethodPost, authBase(fx) + "/" + r.seed("dev-1", fx.own, credential.FlowDevice) + "/poll", nil
	}},
	{"cancel", "Cancel", actionAuthCancel, func(r *authRig, fx groupFixture) (string, string, any) {
		return http.MethodDelete, authBase(fx) + "/" + r.seed("dev-1", fx.own, credential.FlowDevice), nil
	}},
}

// TestAuthorizationAuditOrder checks that an authorization write whose allowed row cannot be written answers 503 without calling the core, that a refusal by the core leaves a failed row with the same action id, and that the detail stays in the closed set without a secret.
func TestAuthorizationAuditOrder(t *testing.T) {
	closed := []string{detailActionID, detailRecordID, detailSessionID, detailOwner, detailProvider, detailFlow}
	for _, fx := range groupFixtures {
		for _, route := range authWrites {
			t.Run(fx.name+" "+route.name+" with the audit down", func(t *testing.T) {
				r := newAuthRig(t)
				method, path, body := route.call(r, fx)
				r.audit.fail(errors.New("the audit store is down"))
				w := r.call(r.as(), method, path, body)
				if w.Code != http.StatusServiceUnavailable {
					t.Fatalf("answered %d %s, want 503", w.Code, w.Body.String())
				}
				if n := r.auth.called(route.op); n != 0 {
					t.Errorf("the core was called for %s %d time(s), want never", route.op, n)
				}
			})
			t.Run(fx.name+" "+route.name+" refused by the core", func(t *testing.T) {
				r := newAuthRig(t)
				method, path, body := route.call(r, fx)
				r.auth.failWith(route.op, credential.ErrUpstream)
				w := r.call(r.as(), method, path, body)
				if w.Code != http.StatusBadGateway || problemType(t, w) != typePrefix+upstreamCode {
					t.Fatalf("answered %d %s, want the upstream 502", w.Code, w.Body.String())
				}
				rows := r.audit.entries()
				if len(rows) != 2 || rows[0].Outcome != audit.OutcomeSuccess || rows[1].Outcome != audit.OutcomeFailed ||
					rows[0].Action != route.action || rows[1].Action != route.action || rows[0].Object != rows[1].Object ||
					rows[0].Detail[detailActionID] == "" || rows[1].Detail[detailActionID] != rows[0].Detail[detailActionID] {
					t.Fatalf("audit rows = %+v, want an allowed and a failed %s row with one action id", rows, route.action)
				}
				for key, value := range rows[0].Detail {
					if !slices.Contains(closed, key) {
						t.Errorf("the detail carries the key %s outside the closed set", key)
					}
					for _, secret := range []string{stateMarker, codeMarker, userCodeMarker} {
						if strings.Contains(value, secret) {
							t.Errorf("the detail %s carries a secret: %q", key, value)
						}
					}
				}
			})
		}
	}
}

// TestNoSecretInAuthorizationResponsesLogsOrAudit checks that the state and url appear only in the begin answer, that the code appears in no answer, and that none of them nor the user code reaches a log line or an audit row.
func TestNoSecretInAuthorizationResponsesLogsOrAudit(t *testing.T) {
	const urlSign = "url-marker-2718"
	for _, fx := range groupFixtures {
		t.Run(fx.name, func(t *testing.T) {
			r := newAuthRig(t)
			beginAnswer := r.call(r.as(), http.MethodPost, authBase(fx), beginRequestBody(credential.FlowCode))
			if !strings.Contains(beginAnswer.Body.String(), stateMarker) || !strings.Contains(beginAnswer.Body.String(), urlSign) {
				t.Fatalf("the begin answer %s carries no state or url", beginAnswer.Body.String())
			}
			begun := decodeAuthView(t, beginAnswer)
			device := r.begin(fx, credential.FlowDevice)

			var answers []string
			for _, req := range []struct {
				method, path string
				body         any
			}{
				{http.MethodGet, authBase(fx) + "/" + *begun.ID, nil},
				{http.MethodPost, authBase(fx) + "/complete", map[string]any{"state": *begun.State, "code": codeMarker}},
				{http.MethodPost, authBase(fx) + "/complete", map[string]any{"state": *begun.State, "code": codeMarker}},
				{http.MethodGet, authBase(fx) + "/" + *begun.ID, nil},
				{http.MethodPost, authBase(fx) + "/complete", map[string]any{"state": stateMarker + "-unknown", "code": ""}},
				{http.MethodPost, authBase(fx) + "/" + *device.ID + "/poll", nil},
				{http.MethodGet, authBase(fx) + "/" + *device.ID, nil},
				{http.MethodDelete, authBase(fx) + "/" + *device.ID, nil},
			} {
				answers = append(answers, r.call(r.as(), req.method, req.path, req.body).Body.String())
			}

			for i, text := range answers {
				for _, secret := range []string{stateMarker, urlSign, codeMarker} {
					if strings.Contains(text, secret) {
						t.Errorf("answer %d carries %q: %s", i, secret, text)
					}
				}
			}
			kept := fmt.Sprintf("%+v", r.audit.entries())
			for _, secret := range []string{stateMarker, urlSign, codeMarker, userCodeMarker} {
				if strings.Contains(kept, secret) {
					t.Errorf("the audit rows carry %q: %s", secret, kept)
				}
			}
			for _, secret := range []string{stateMarker, urlSign, codeMarker, userCodeMarker} {
				if strings.Contains(r.logs.String(), secret) {
					t.Errorf("the log carries %q: %s", secret, r.logs.String())
				}
			}
		})
	}
}

// TestAuthorizationAccessControl samples the shared access pipeline on the authorization routes: impersonation, an unverified writer, the tenant group's permissions, the self-service group's silence towards the guard and the platform domain.
func TestAuthorizationAccessControl(t *testing.T) {
	t.Run("the self-service group refuses an impersonated write and lets the read through", func(t *testing.T) {
		r := newAuthRig(t)
		w := r.call(r.as(impersonating()...), http.MethodPost, selfBase+"/authorizations", beginRequestBody(credential.FlowCode))
		if w.Code != http.StatusForbidden || problemType(t, w) != authn.ImpersonationRestrictedProblemType {
			t.Errorf("an impersonated begin answered %d %s, want the impersonation-restricted 403", w.Code, w.Body.String())
		}
		id := r.seed("dev-1", groupFixtures[1].own, credential.FlowDevice)
		if w := r.call(r.as(impersonating()...), http.MethodGet, selfBase+"/authorizations/"+id, nil); w.Code != http.StatusOK {
			t.Errorf("an impersonated read answered %d %s, want 200", w.Code, w.Body.String())
		}
	})

	t.Run("an unverified writer is contact-required", func(t *testing.T) {
		for _, fx := range groupFixtures {
			r := newAuthRig(t)
			r.verification.answer(authn.SignupPending, nil)
			w := r.call(r.as(), http.MethodPost, authBase(fx), beginRequestBody(credential.FlowCode))
			if w.Code != http.StatusForbidden || problemType(t, w) != authn.ContactRequiredProblemType {
				t.Errorf("%s answered %d %s, want the contact-required 403", fx.name, w.Code, w.Body.String())
			}
			if ops := r.auth.ops(); len(ops) != 0 {
				t.Errorf("%s called the authorizer for %v", fx.name, ops)
			}
		}
	})

	t.Run("the tenant group asks read for a read and manage for a write", func(t *testing.T) {
		for _, tc := range []struct {
			method, suffix string
			want           authz.Permission
		}{
			{http.MethodGet, "", PermissionRead},
			{http.MethodPost, "/poll", PermissionManage},
			{http.MethodDelete, "", PermissionManage},
		} {
			r := newAuthRig(t)
			id := r.seed("dev-1", credential.Owner{}, credential.FlowDevice)
			r.call(r.as(), tc.method, tenantBase+"/authorizations/"+id+tc.suffix, nil)
			asked, domains := r.guard.decisions()
			if !slices.Equal(asked, []authz.Permission{tc.want}) || !slices.Equal(domains, []authz.Domain{rigTenant}) {
				t.Errorf("%s %s asked %v in %v, want %s in %s", tc.method, tc.suffix, asked, domains, tc.want, rigTenant)
			}
		}
	})

	t.Run("the self-service group never asks the guard", func(t *testing.T) {
		r := newAuthRig(t)
		fx := groupFixtures[1]
		begun := r.begin(fx, credential.FlowCode)
		id := r.seed("dev-1", fx.own, credential.FlowDevice)
		r.call(r.as(), http.MethodPost, authBase(fx)+"/complete", map[string]any{"state": *begun.State, "code": codeMarker})
		r.call(r.as(), http.MethodPost, authBase(fx)+"/"+id+"/poll", nil)
		r.call(r.as(), http.MethodGet, authBase(fx)+"/"+id, nil)
		r.call(r.as(), http.MethodDelete, authBase(fx)+"/"+id, nil)
		if asked, _ := r.guard.decisions(); len(asked) != 0 {
			t.Errorf("the guard was asked %v, want never", asked)
		}
	})

	t.Run("the platform domain in the path is a bare 404", func(t *testing.T) {
		roster := namedRoster{byName: map[string]tenant.Tenant{
			rigTenant:  {ID: rigTenant, Name: rigTenant},
			"platform": {ID: tenant.ID(authz.PlatformDomain), Name: "platform"},
		}}
		platform := enterTenant(t, tenant.ID(authz.PlatformDomain))
		r := newAuthRigGuarded(t, pathguard.NewTenantAdmin(roster))
		w := r.call(authntest.Context(t, platform), http.MethodPost, "/api/v1/tenants/platform/credentials/authorizations",
			beginRequestBody(credential.FlowCode))
		if w.Code != http.StatusNotFound || problemType(t, w) == typeNotFound {
			t.Fatalf("answered %d %s, want the bare 404 of the tenant guard", w.Code, w.Body.String())
		}
		if ops, rows := r.auth.ops(), r.audit.entries(); len(ops) != 0 || len(rows) != 0 {
			t.Errorf("the authorizer saw %v and the audit %+v, want neither", ops, rows)
		}
	})
}

// TestNoAuthorizationOperationExportedAsTool checks that each group declares the five authorization operations and none of them exports an MCP tool.
func TestNoAuthorizationOperationExportedAsTool(t *testing.T) {
	for _, set := range []speedhttp.Operations{tenantOperations, selfOperations} {
		var authorizations int
		for _, declared := range set {
			d := declared.Descriptor()
			if strings.Contains(d.ID, ".authorizations.") {
				authorizations++
			}
			if d.Tool != nil {
				t.Errorf("the operation %s exports the tool %+v", d.ID, d.Tool)
			}
		}
		if authorizations != 5 || len(set) != 15 {
			t.Errorf("an operation set holds %d operations, %d of them authorizations, want 15 and 5", len(set), authorizations)
		}
	}
}
