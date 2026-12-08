package resolve

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/slug"
)

type store struct {
	mu sync.Mutex

	accounts   map[authn.AccountID]*record
	identifier map[string]authn.AccountID
	binding    map[string]authn.AccountID
	members    map[string]authn.Membership
	next       int

	created        []authn.CreateAccount
	deleted        []authn.AccountID
	linked         []authn.ExternalLink
	membershipPuts []authn.Membership
	membershipRead int
	discovered     []string
	other          []string

	providers map[string]authn.SSOProvider
	domains   map[string][]authn.SSOProvider

	beforeCreate func(authn.CreateAccount)
	afterCreate  func()
	beforeLink   func(authn.AccountID, authn.ExternalLink)
	failLink     error
	failPut      error
	failCreate   error
	failDiscover error
	failGet      error
	failLookup   error
	failByExt    error
	failExtern   error
	failTenants  error
	failIsMember error
}

type record struct {
	authn.Account
	identifiers []authn.Identifier
	bindings    []authn.ExternalBinding
	// username is registered for uniqueness in store.identifier but is not one
	// of the record's identifiers, so a listing of them keeps its meaning. A
	// seeded account lists its username among its identifiers instead.
	username string
}

func newStore() *store {
	return &store{
		accounts:   map[authn.AccountID]*record{},
		identifier: map[string]authn.AccountID{},
		binding:    map[string]authn.AccountID{},
		members:    map[string]authn.Membership{},
		providers:  map[string]authn.SSOProvider{},
		domains:    map[string][]authn.SSOProvider{},
	}
}

func ikey(kind authn.IdentifierKind, value string) string { return string(kind) + "\x00" + value }
func bkey(provider, subject string) string                { return provider + "\x00" + subject }
func mkey(tenant string, id authn.AccountID) string       { return tenant + "\x00" + string(id) }

func normalize(kind authn.IdentifierKind, value string) (string, error) {
	switch kind {
	case authn.IdentifierEmail:
		v := strings.ToLower(strings.TrimSpace(value))
		if strings.Count(v, "@") != 1 {
			return "", authn.ErrInvalidIdentifier
		}
		return v, nil
	case authn.IdentifierPhone:
		if !strings.HasPrefix(value, "+") {
			return "", authn.ErrInvalidIdentifier
		}
		return value, nil
	}
	return strings.ToLower(value), nil
}

type seed struct {
	id             authn.AccountID
	status         authn.AccountStatus
	kind           authn.AccountKind
	password       bool
	mfaRequired    bool
	email          string
	emailVia       string
	phone          string
	phoneNotSignIn bool
	username       string
	bindings       [][2]string
	tenants        []string
	suspended      []string
}

func (s *store) seed(t *testing.T, sd seed) authn.AccountID {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if sd.kind == "" {
		sd.kind = authn.KindUser
	}
	rec := &record{Account: authn.Account{ID: sd.id, Kind: sd.kind, Status: sd.status, PasswordSet: sd.password, MFARequired: sd.mfaRequired, DisplayName: "seeded"}}
	add := func(kind authn.IdentifierKind, value, via string) {
		if value == "" {
			return
		}
		v, err := normalize(kind, value)
		if err != nil {
			t.Fatalf("seed %s %q: %v", kind, value, err)
		}
		signIn := kind == authn.IdentifierUsername ||
			(kind == authn.IdentifierPhone && !sd.phoneNotSignIn)
		rec.identifiers = append(rec.identifiers, authn.Identifier{
			ID: fmt.Sprintf("i%d", len(rec.identifiers)), Kind: kind, Value: v, VerifiedVia: via, SignIn: signIn,
		})
		s.identifier[ikey(kind, v)] = sd.id
	}
	add(authn.IdentifierEmail, sd.email, sd.emailVia)
	add(authn.IdentifierPhone, sd.phone, authn.VerifiedViaSMSCode)
	add(authn.IdentifierUsername, sd.username, authn.VerifiedViaAdmin)
	for _, b := range sd.bindings {
		rec.bindings = append(rec.bindings, authn.ExternalBinding{ID: fmt.Sprintf("b%d", len(rec.bindings)), Provider: b[0], Subject: b[1]})
		s.binding[bkey(b[0], b[1])] = sd.id
	}
	s.accounts[sd.id] = rec
	for _, tn := range sd.tenants {
		s.members[mkey(tn, sd.id)] = authn.Membership{Account: sd.id, Tenant: tn, Active: true, Source: "admin"}
	}
	for _, tn := range sd.suspended {
		s.members[mkey(tn, sd.id)] = authn.Membership{Account: sd.id, Tenant: tn, Source: "admin"}
	}
	return sd.id
}

func (s *store) live() []authn.AccountID {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []authn.AccountID
	for id, r := range s.accounts {
		if r.Status != authn.StatusDeleted {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

func (s *store) boundTo(provider, subject string) (authn.AccountID, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.binding[bkey(provider, subject)]
	return id, ok
}

func (s *store) bindingsOf(id authn.AccountID) []authn.ExternalBinding {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.accounts[id].bindings)
}

func (s *store) identifiersOf(id authn.AccountID) []authn.Identifier {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.accounts[id].identifiers)
}

func (s *store) account(id authn.AccountID) authn.Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accounts[id].Clone()
}

func (s *store) membershipOf(tenant string, id authn.AccountID) (authn.Membership, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.members[mkey(tenant, id)]
	return m, ok
}

func (s *store) writes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.created) + len(s.deleted) + len(s.linked) + len(s.membershipPuts) + len(s.other)
}

type accountsView struct {
	authn.Accounts
	s *store
}

func (v accountsView) Get(_ context.Context, id authn.AccountID) (authn.Account, error) {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	if v.s.failGet != nil {
		return authn.Account{}, v.s.failGet
	}
	r, ok := v.s.accounts[id]
	if !ok || r.Status == authn.StatusDeleted {
		return authn.Account{}, authn.ErrAccountNotFound
	}
	return r.Clone(), nil
}

func (v accountsView) Lookup(_ context.Context, kind authn.IdentifierKind, value string) (authn.AccountID, error) {
	n, err := normalize(kind, value)
	if err != nil {
		return "", err
	}
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	if v.s.failLookup != nil {
		return "", v.s.failLookup
	}
	id, ok := v.s.identifier[ikey(kind, n)]
	if !ok {
		return "", authn.ErrAccountNotFound
	}
	return id, nil
}

func (v accountsView) ByExternal(_ context.Context, provider, subject string) (authn.AccountID, error) {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	if v.s.failByExt != nil {
		return "", v.s.failByExt
	}
	id, ok := v.s.binding[bkey(provider, subject)]
	if !ok {
		return "", authn.ErrAccountNotFound
	}
	return id, nil
}

func (v accountsView) Identifiers(_ context.Context, id authn.AccountID) ([]authn.Identifier, error) {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	r, ok := v.s.accounts[id]
	if !ok || r.Status == authn.StatusDeleted {
		return nil, authn.ErrAccountNotFound
	}
	return slices.Clone(r.identifiers), nil
}

func (v accountsView) Externals(_ context.Context, id authn.AccountID) ([]authn.ExternalBinding, error) {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	if v.s.failExtern != nil {
		return nil, v.s.failExtern
	}
	r, ok := v.s.accounts[id]
	if !ok || r.Status == authn.StatusDeleted {
		return nil, authn.ErrAccountNotFound
	}
	return slices.Clone(r.bindings), nil
}

type adminView struct {
	authn.AccountAdmin
	s *store
}

func (v adminView) Create(_ context.Context, in authn.CreateAccount) (authn.Account, error) {
	if v.s.beforeCreate != nil {
		v.s.beforeCreate(in)
	}
	acct, err := v.create(in)
	if v.s.afterCreate != nil {
		v.s.afterCreate()
	}
	return acct, err
}

// create decides everything in one call — the binding, the address, the phone, the username and
// the membership — and writes all of it or nothing.
func (v adminView) create(in authn.CreateAccount) (authn.Account, error) {
	s := v.s
	s.mu.Lock()
	defer s.mu.Unlock()
	s.created = append(s.created, in.Clone())
	if s.failCreate != nil {
		return authn.Account{}, s.failCreate
	}
	if in.External != nil {
		if s.failLink != nil {
			return authn.Account{}, s.failLink
		}
		if _, taken := s.binding[bkey(in.External.Provider, in.External.Subject)]; taken {
			return authn.Account{}, authn.ErrAccountExists
		}
	}
	type held struct {
		kind   authn.IdentifierKind
		value  string
		via    authn.Verification
		signIn bool
	}
	var identifiers []held
	add := func(kind authn.IdentifierKind, value string, via authn.Verification, signIn bool) error {
		if value == "" {
			return nil
		}
		if !via.Valid() {
			return fmt.Errorf("%w: unverified %s", authn.ErrInvalidArgument, kind)
		}
		n, err := normalize(kind, value)
		if err != nil {
			return err
		}
		if _, taken := s.identifier[ikey(kind, n)]; taken {
			if kind == authn.IdentifierEmail {
				return authn.ErrContactTaken
			}
			return authn.ErrAccountExists
		}
		identifiers = append(identifiers, held{kind: kind, value: n, via: via, signIn: signIn})
		return nil
	}
	if err := add(authn.IdentifierEmail, in.Email, in.EmailVerifiedVia, false); err != nil {
		return authn.Account{}, err
	}
	if err := add(authn.IdentifierPhone, in.Phone, in.PhoneVerifiedVia,
		in.PhoneVerifiedVia.Via == authn.VerifiedViaSMSCode); err != nil {
		return authn.Account{}, err
	}
	usernameVia := in.UsernameVerifiedVia
	if usernameVia == (authn.Verification{}) {
		usernameVia = authn.Verification{Via: authn.VerifiedViaAdmin}
	}
	if err := add(authn.IdentifierUsername, in.Username, usernameVia, true); err != nil {
		return authn.Account{}, err
	}
	if in.Membership != nil && s.failPut != nil {
		return authn.Account{}, s.failPut
	}

	s.next++
	id := authn.AccountID(fmt.Sprintf("acct-%d", s.next))
	rec := &record{Account: authn.Account{
		ID: id, Kind: in.Kind, Status: authn.StatusActive, DisplayName: in.DisplayName,
		Attributes: in.Attributes, MFARequired: in.MFARequired,
		PasswordSet: in.Password != "" || in.PasswordHash != "",
	}}
	for _, h := range identifiers {
		s.identifier[ikey(h.kind, h.value)] = id
		if h.kind == authn.IdentifierUsername {
			rec.username = h.value
			continue
		}
		rec.identifiers = append(rec.identifiers, authn.Identifier{
			ID: fmt.Sprintf("i%d", len(rec.identifiers)), Kind: h.kind, Value: h.value,
			VerifiedVia: h.via.Via, SignIn: h.signIn,
		})
	}
	if in.External != nil {
		s.binding[bkey(in.External.Provider, in.External.Subject)] = id
		rec.bindings = append(rec.bindings, authn.ExternalBinding{
			ID: fmt.Sprintf("b%d", len(rec.bindings)), Provider: in.External.Provider,
			Subject: in.External.Subject, Email: in.External.Email, EmailVerified: in.External.EmailVerified,
		})
	}
	if in.Membership != nil {
		m := *in.Membership
		m.Account = id
		s.members[mkey(m.Tenant, id)] = m
		s.membershipPuts = append(s.membershipPuts, m)
	}
	s.accounts[id] = rec
	return rec.Clone(), nil
}

func (v adminView) LinkExternal(_ context.Context, id authn.AccountID, l authn.ExternalLink) error {
	if v.s.beforeLink != nil {
		v.s.beforeLink(id, l)
	}
	s := v.s
	s.mu.Lock()
	defer s.mu.Unlock()
	s.linked = append(s.linked, l)
	if s.failLink != nil {
		return s.failLink
	}
	r, ok := s.accounts[id]
	if !ok || r.Status == authn.StatusDeleted {
		return authn.ErrAccountNotFound
	}
	k := bkey(l.Provider, l.Subject)
	if owner, taken := s.binding[k]; taken {
		if owner != id {
			return authn.ErrBindingConflict
		}
		for i := range r.bindings {
			if r.bindings[i].Provider == l.Provider && r.bindings[i].Subject == l.Subject {
				r.bindings[i].Email, r.bindings[i].EmailVerified = l.Email, l.EmailVerified
			}
		}
		return nil
	}
	s.binding[k] = id
	r.bindings = append(r.bindings, authn.ExternalBinding{ID: fmt.Sprintf("b%d", len(r.bindings)), Provider: l.Provider, Subject: l.Subject, Email: l.Email, EmailVerified: l.EmailVerified})
	return nil
}

func (v adminView) LinkExternalForMember(ctx context.Context, id authn.AccountID, tenant string, l authn.ExternalLink) error {
	v.s.mu.Lock()
	m, ok := v.s.members[mkey(tenant, id)]
	v.s.mu.Unlock()
	if !ok || !m.Active {
		return fmt.Errorf("resolve-test: %w", authn.ErrNotProvisioned)
	}
	return v.LinkExternal(ctx, id, l)
}

func (v adminView) Delete(ctx context.Context, id authn.AccountID, reason string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s := v.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if !authn.ValidPayloadReasonClass(reason) {
		return authn.ErrInvalidArgument
	}
	s.deleted = append(s.deleted, id)
	r, ok := s.accounts[id]
	if !ok {
		return authn.ErrAccountNotFound
	}
	for _, i := range r.identifiers {
		delete(s.identifier, ikey(i.Kind, i.Value))
	}
	if r.username != "" {
		delete(s.identifier, ikey(authn.IdentifierUsername, r.username))
	}
	for _, b := range r.bindings {
		delete(s.binding, bkey(b.Provider, b.Subject))
	}
	for k, m := range s.members {
		if m.Account == id {
			delete(s.members, k)
		}
	}
	r.identifiers, r.bindings = nil, nil
	r.Status = authn.StatusDeleted
	return nil
}

type membershipsView struct {
	authn.Memberships
	s *store
}

func (v membershipsView) IsMember(_ context.Context, id authn.AccountID, tenant string) (bool, error) {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	v.s.membershipRead++
	if v.s.failIsMember != nil {
		return false, v.s.failIsMember
	}
	m, ok := v.s.members[mkey(tenant, id)]
	return ok && m.Active, nil
}

func (v membershipsView) Tenants(_ context.Context, id authn.AccountID) ([]authn.Membership, error) {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	v.s.membershipRead++
	if v.s.failTenants != nil {
		return nil, v.s.failTenants
	}
	var out []authn.Membership
	for _, m := range v.s.members {
		if m.Account == id {
			out = append(out, m)
		}
	}
	return out, nil
}

func (v membershipsView) Put(_ context.Context, m authn.Membership) error {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	v.s.membershipPuts = append(v.s.membershipPuts, m)
	if v.s.failPut != nil {
		return v.s.failPut
	}
	if r, ok := v.s.accounts[m.Account]; !ok || r.Status == authn.StatusDeleted {
		return authn.ErrAccountNotFound
	}
	v.s.members[mkey(m.Tenant, m.Account)] = m
	return nil
}

type ssoView struct {
	authn.SSOProviders
	s *store
}

func (v ssoView) Get(_ context.Context, id string) (authn.SSOProvider, error) {
	p, ok := v.s.providers[id]
	if !ok {
		return authn.SSOProvider{}, fmt.Errorf("no provider %q", id)
	}
	return p, nil
}

func (v ssoView) Discover(_ context.Context, domain string) ([]authn.SSOProvider, error) {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	v.s.discovered = append(v.s.discovered, domain)
	if v.s.failDiscover != nil {
		return nil, v.s.failDiscover
	}
	return slices.Clone(v.s.domains[domain]), nil
}

type provisionerFunc func(ctx context.Context, p authn.CreateAccount, via string) (authn.CreateAccount, error)

func (f provisionerFunc) Provision(ctx context.Context, p authn.CreateAccount, via string) (authn.CreateAccount, error) {
	return f(ctx, p, via)
}

type rendezvous struct {
	mu   sync.Mutex
	n    int
	left int
	ch   chan struct{}
}

func newRendezvous(n int) *rendezvous { return &rendezvous{n: n, left: n, ch: make(chan struct{})} }

func (r *rendezvous) wait() {
	r.mu.Lock()
	r.left--
	if r.left == 0 {
		close(r.ch)
	}
	r.mu.Unlock()
	<-r.ch
}

const (
	tenantAcme = "acme"
	idpAcme    = "okta-1"
	idpOther   = "okta-2"
	tenantElse = "else"
)

type env struct {
	t  *testing.T
	s  *store
	r  *Resolver
	cf Config
}

type option func(*Config, *store)

func withSignup(v Signup) option { return func(c *Config, _ *store) { c.Signup = v } }
func withoutSSO() option         { return func(c *Config, _ *store) { c.SSO = nil } }
func withProvisioner(p provisionerFunc) option {
	return func(c *Config, _ *store) { c.Provisioner = p }
}

func withProvider(provisioning string, merge bool) option {
	return func(_ *Config, s *store) {
		p := authn.SSOProvider{
			ID: idpAcme, Tenant: tenantAcme, Protocol: authn.SSOProtocolOIDC, Enabled: true,
			Provisioning: provisioning, MergeExisting: merge,
		}
		if provisioning == authn.ProvisioningJIT {
			p.UsernameStrategy = authn.UsernameStrategyUserConfirm
		}
		s.providers[idpAcme] = p
		s.domains["acme.com"] = []authn.SSOProvider{p}
	}
}

func withClaimProvider(claim string) option {
	return func(_ *Config, s *store) {
		p := authn.SSOProvider{
			ID: idpAcme, Tenant: tenantAcme, Protocol: authn.SSOProtocolOIDC, Enabled: true,
			Provisioning: authn.ProvisioningJIT, UsernameStrategy: authn.UsernameStrategyClaim, UsernameClaim: claim,
		}
		s.providers[idpAcme] = p
		s.domains["acme.com"] = []authn.SSOProvider{p}
	}
}

func newEnv(t *testing.T, opts ...option) *env {
	t.Helper()
	s := newStore()
	cfg := Config{
		Accounts:          accountsView{s: s},
		Admin:             adminView{s: s},
		Memberships:       membershipsView{s: s},
		SSO:               ssoView{s: s},
		NormalizeUsername: slug.Normalize,
	}
	for _, o := range opts {
		o(&cfg, s)
	}
	r, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return &env{t: t, s: s, r: r, cf: cfg}
}

const testUsername = "ann"

const testPassword = "correct horse battery staple"

func passwordOf(p Pending) string {
	if p.Source == SourceSocial || p.Source == SourcePhone {
		return testPassword
	}
	return ""
}

func (e *env) resolve(p authn.Proof) (Result, error) {
	e.t.Helper()
	return e.resolveAs(testUsername, p)
}

func (e *env) resolveAs(username string, p authn.Proof) (Result, error) {
	e.t.Helper()
	res, err := e.pending(p)
	if err != nil || res.Pending == nil {
		return res, err
	}
	return e.r.Create(context.Background(), *res.Pending, username, passwordOf(*res.Pending), "")
}

func (e *env) pending(p authn.Proof) (Result, error) {
	e.t.Helper()
	return e.r.Resolve(context.Background(), Request{Proof: p, Purpose: authn.PurposeLogin})
}

func social(provider, subject, email string, verified bool) authn.Proof {
	return authn.Proof{External: &authn.External{Provider: provider, Subject: subject, Email: email, EmailVerified: verified, DisplayName: "Ann"}}
}

func enterprise(subject, email string) authn.Proof {
	return authn.Proof{
		Provider: idpAcme,
		External: &authn.External{Provider: "oidc:" + idpAcme, Subject: subject, Email: email, Tenant: tenantAcme, DisplayName: "Ann"},
	}
}

func enterpriseWithUsername(subject, email, preferredUsername string) authn.Proof {
	p := enterprise(subject, email)
	p.External.PreferredUsername = preferredUsername
	return p
}

func phone(value string) authn.Proof {
	return authn.Proof{Identifier: &authn.Identifier{Kind: authn.IdentifierPhone, Value: value, VerifiedVia: authn.VerifiedViaSMSCode}}
}
