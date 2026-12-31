package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/credential"
	speedhttp "github.com/vislake/speed/pkg/http"
)

var _ credential.Authorizer = (*scriptedAuthorizer)(nil)

const (
	stateMarker    = "st4te-marker-0815"
	urlMarker      = "https://provider.example/authorize?marker=url-marker-2718"
	userCodeMarker = "us3r-code-1618"
	codeMarker     = "c0de-marker-3141"
	verifyAddress  = "https://provider.example/device"
	pollInterval   = 5 * time.Second
	obtainedID     = "obtained-1"
)

// scriptedSession is a session the scripted authorizer keeps: the session as
// Session reads it, the state and url only Begin returns, and the credential
// it obtains.
type scriptedSession struct {
	session credential.AuthSession
	state   string
	url     string
	target  string
}

// scriptedAuthorizer keeps sessions the way the core does as far as the
// routes can tell: Complete finds a session by its state and holds it to the
// owner, a cancelled session is gone, and a completed one answers the same
// credential again. refuse makes an operation answer an error instead.
type scriptedAuthorizer struct {
	mu       sync.Mutex
	calls    []authorizerCall
	sessions map[string]*scriptedSession
	refuse   map[string]error
	onCall   func(op string)
	seq      int
}

func newScriptedAuthorizer() *scriptedAuthorizer {
	return &scriptedAuthorizer{sessions: map[string]*scriptedSession{}, refuse: map[string]error{}}
}

func (a *scriptedAuthorizer) note(call authorizerCall) error {
	a.mu.Lock()
	a.calls = append(a.calls, call)
	err, hook := a.refuse[call.op], a.onCall
	a.mu.Unlock()
	if hook != nil {
		hook(call.op)
	}
	return err
}

func (a *scriptedAuthorizer) recorded() []authorizerCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]authorizerCall(nil), a.calls...)
}

// ops lists the operations called, in order.
func (a *scriptedAuthorizer) ops() []string {
	calls := a.recorded()
	ops := make([]string, len(calls))
	for i, call := range calls {
		ops[i] = call.op
	}
	return ops
}

func (a *scriptedAuthorizer) called(op string) int {
	n := 0
	for _, call := range a.recorded() {
		if call.op == op {
			n++
		}
	}
	return n
}

func (a *scriptedAuthorizer) failWith(op string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.refuse[op] = err
}

// put keeps s as a session that Session reads; it obtains obtainedID when it
// completes.
func (a *scriptedAuthorizer) put(s credential.AuthSession) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessions[s.ID] = &scriptedSession{session: s, target: obtainedID}
}

// withState gives the kept session id the state a callback brings back.
func (a *scriptedAuthorizer) withState(id, state string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessions[id].state = state
}

func (a *scriptedAuthorizer) Begin(_ context.Context, r credential.AuthRequest) (credential.AuthSession, error) {
	if err := a.note(authorizerCall{op: "Begin", request: r}); err != nil {
		return credential.AuthSession{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seq++
	kept := &scriptedSession{
		session: credential.AuthSession{
			ID:        fmt.Sprintf("auth-%d", a.seq),
			Owner:     r.Owner,
			Flow:      r.Flow,
			Status:    credential.AuthPending,
			ExpiresAt: time.Now().Add(time.Hour),
		},
		target: r.NewID,
	}
	if r.Credential != "" {
		kept.target = r.Credential
	}
	if r.Flow == credential.FlowCode {
		kept.state = fmt.Sprintf("%s-%d", stateMarker, a.seq)
		kept.url = urlMarker
	} else {
		kept.session.UserCode = userCodeMarker
		kept.session.VerificationURL = verifyAddress
		kept.session.Interval = pollInterval
	}
	a.sessions[kept.session.ID] = kept
	answer := kept.session
	answer.State, answer.URL = kept.state, kept.url
	return answer, nil
}

func (a *scriptedAuthorizer) obtained(kept *scriptedSession) credential.Credential {
	return credential.Credential{
		ID: kept.target, Name: "obtained", Owner: kept.session.Owner, Kind: "oauth-github",
		Form: credential.FormValue, Provider: "github", State: credential.StateValid,
	}
}

func (a *scriptedAuthorizer) Complete(_ context.Context, owner credential.Owner, state, code string) (credential.Credential, error) {
	if err := a.note(authorizerCall{op: "Complete", owner: owner, state: state, code: code}); err != nil {
		return credential.Credential{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var kept *scriptedSession
	for _, s := range a.sessions {
		if s.state != "" && s.state == state {
			kept = s
		}
	}
	if kept == nil || kept.session.Owner != owner {
		return credential.Credential{}, credential.ErrNotFound
	}
	switch {
	case kept.session.Status == credential.AuthCompleted:
		return a.obtained(kept), nil
	case kept.session.Status == credential.AuthFailed:
		return credential.Credential{}, fmt.Errorf("%w: %s", credential.ErrAuthFailed, kept.session.Reason)
	case code == "":
		kept.session.Status, kept.session.Reason = credential.AuthFailed, reasonDenied
		return credential.Credential{}, fmt.Errorf("%w: %s", credential.ErrAuthFailed, reasonDenied)
	}
	kept.session.Status, kept.session.Credential = credential.AuthCompleted, kept.target
	return a.obtained(kept), nil
}

func (a *scriptedAuthorizer) Poll(_ context.Context, id string) (credential.AuthSession, error) {
	if err := a.note(authorizerCall{op: "Poll", id: id}); err != nil {
		return credential.AuthSession{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	kept, ok := a.sessions[id]
	if !ok {
		return credential.AuthSession{}, credential.ErrNotFound
	}
	kept.session.Status, kept.session.Credential = credential.AuthCompleted, kept.target
	return kept.session, nil
}

func (a *scriptedAuthorizer) Session(_ context.Context, id string) (credential.AuthSession, error) {
	if err := a.note(authorizerCall{op: "Session", id: id}); err != nil {
		return credential.AuthSession{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	kept, ok := a.sessions[id]
	if !ok {
		return credential.AuthSession{}, credential.ErrNotFound
	}
	return kept.session, nil
}

func (a *scriptedAuthorizer) Cancel(_ context.Context, id string) error {
	if err := a.note(authorizerCall{op: "Cancel", id: id}); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.sessions[id]; !ok {
		return credential.ErrNotFound
	}
	delete(a.sessions, id)
	return nil
}

func (a *scriptedAuthorizer) Providers(context.Context) ([]string, error) {
	if err := a.note(authorizerCall{op: "Providers"}); err != nil {
		return nil, err
	}
	return []string{"github"}, nil
}

// authRig is a route rig whose authorizer keeps sessions. Both groups are
// mounted on one gin engine, and a panic while mounting fails the test.
type authRig struct {
	*routeRig
	auth *scriptedAuthorizer
}

func newAuthRig(t *testing.T) *authRig {
	t.Helper()
	return newAuthRigGuarded(t, stubRouteGuard{})
}

func newAuthRigGuarded(t *testing.T, routeGuard speedhttp.TenantAdminRouteGuard) *authRig {
	t.Helper()
	r := &routeRig{accessRig: newAccessRig(t)}
	r.store = &rigCredentials{stubCredentials: r.credentials, refuse: map[string]error{}}
	r.p.credentials = r.store
	r.p.routeGuard = routeGuard
	auth := newScriptedAuthorizer()
	r.p.authorizer = auth
	gin.SetMode(gin.TestMode)
	r.engine = gin.New()
	func() {
		defer func() {
			if v := recover(); v != nil {
				t.Fatalf("mounting both groups on one gin engine panicked: %v", v)
			}
		}()
		if err := r.p.mount(ginRouter{endpoint: ginEndpoint{engine: r.engine}}); err != nil {
			t.Fatalf("mounting the routes: %v", err)
		}
	}()
	r.credentials.result = credential.Credential{
		ID: obtainedID, Name: "obtained", Kind: "oauth-github", Form: credential.FormValue,
		Provider: "github", State: credential.StateValid,
	}
	return &authRig{routeRig: r, auth: auth}
}

func authBase(fx groupFixture) string { return fx.base + "/authorizations" }

// seed keeps a pending session of flow owned by owner and returns its
// identifier.
func (r *authRig) seed(id string, owner credential.Owner, flow credential.Flow) string {
	s := credential.AuthSession{
		ID: id, Owner: owner, Flow: flow, Status: credential.AuthPending,
		ExpiresAt: time.Now().Add(time.Hour),
	}
	if flow == credential.FlowDevice {
		s.UserCode, s.VerificationURL, s.Interval = userCodeMarker, verifyAddress, pollInterval
	}
	r.auth.put(s)
	return id
}

func beginRequestBody(flow credential.Flow) map[string]any {
	return map[string]any{"provider": "github", "flow": string(flow), "name": "github token", "scopes": []string{"repo"}}
}

// begin starts an authorization of flow in fx's group and returns the answer.
func (r *authRig) begin(fx groupFixture, flow credential.Flow) CredentialAdminAuthorizationView {
	r.t.Helper()
	w := r.call(r.as(), http.MethodPost, authBase(fx), beginRequestBody(flow))
	if w.Code != http.StatusCreated {
		r.t.Fatalf("begin answered %d %s, want 201", w.Code, w.Body.String())
	}
	return decodeAuthView(r.t, w)
}

func decodeAuthView(t *testing.T, w *httptest.ResponseRecorder) CredentialAdminAuthorizationView {
	t.Helper()
	var view CredentialAdminAuthorizationView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatalf("the answer %q is not an authorization view: %v", w.Body.String(), err)
	}
	return view
}

// answerMembers decodes a JSON object answer into its raw members.
func answerMembers(t *testing.T, w *httptest.ResponseRecorder) map[string]json.RawMessage {
	t.Helper()
	var body map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("the answer %q is not a JSON object: %v", w.Body.String(), err)
	}
	return body
}

func problemDetail(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decoding the problem %q: %v", w.Body.String(), err)
	}
	return body.Detail
}

func textOf(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
