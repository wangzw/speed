//go:build integration

package local

import (
	"context"
	"crypto/rand"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	credlocal "github.com/vislake/speed/pkg/credential/local"
)

const (
	// perHolderKind is the credential kind perHolderModule declares.
	perHolderKind = "journey-per-holder"
	// perHolderRoot is the kind's only input, the root credential the issuer signs tokens with.
	perHolderRoot = "root"
	// perHolderToken is the kind's only output.
	perHolderToken = "token"
	// perHolderScope is the use parameter that narrows a token to one repository.
	perHolderScope = "repository"
	perHolderAlias = "repo"
	// perHolderFile is where the local environment receives the token, as a path in the
	// environment.
	perHolderFile = "/home/app/.config/journey/token"

	perHolderRevokeWithin  = time.Minute
	perHolderDeliverWithin = time.Minute
)

// perHolderIssuer stands for the third party behind perHolderKind: it issues tokens and answers
// whether a token is still valid and which repositories it may reach. Safe for concurrent use.
type perHolderIssuer struct {
	mu     sync.Mutex
	tokens map[string]*perHolderGrant
}

// perHolderGrant is what the issuer knows of one token; an empty scope reaches every repository.
type perHolderGrant struct {
	scope   string
	revoked bool
}

func newPerHolderIssuer() *perHolderIssuer {
	return &perHolderIssuer{tokens: map[string]*perHolderGrant{}}
}

func (i *perHolderIssuer) issue(scope string) string {
	token := "jt-" + rand.Text()
	i.mu.Lock()
	defer i.mu.Unlock()
	i.tokens[token] = &perHolderGrant{scope: scope}
	return token
}

func (i *perHolderIssuer) revoke(token string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if g, ok := i.tokens[token]; ok {
		g.revoked = true
	}
}

// Valid reports whether the issuer issued token and has not revoked it.
func (i *perHolderIssuer) Valid(token string) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	g, ok := i.tokens[token]
	return ok && !g.revoked
}

// Allows reports whether token is valid and may reach repository.
func (i *perHolderIssuer) Allows(token, repository string) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	g, ok := i.tokens[token]
	return ok && !g.revoked && (g.scope == "" || g.scope == repository)
}

// perHolderRenewer issues every holder's alias a token of its own from the issuer, valid for one
// hour on the manager's clock and narrowed to the use's perHolderScope parameter when it has one.
type perHolderRenewer struct{ issuer *perHolderIssuer }

func (r perHolderRenewer) Renew(_ context.Context, s credential.Support, state map[string][]byte,
	params map[string]string,
) (credential.Renewed, error) {
	if len(state[perHolderRoot]) == 0 {
		return credential.Renewed{}, fmt.Errorf("the journey issuer was given no root credential: %w", credential.ErrRejected)
	}
	now := s.Now()
	return credential.Renewed{
		Fields:    map[string][]byte{perHolderToken: []byte(r.issuer.issue(params[perHolderScope]))},
		IssuedAt:  now,
		ExpiresAt: now.Add(time.Hour),
	}, nil
}

// Revoke revokes the token in fields.
func (r perHolderRenewer) Revoke(_ context.Context, _ credential.Support, _, fields map[string][]byte) error {
	r.issuer.revoke(string(fields[perHolderToken]))
	return nil
}

// Discard revokes every token the issuer issued that state or value holds.
func (r perHolderRenewer) Discard(_ context.Context, _ credential.Support, state, value map[string][]byte) error {
	for _, fields := range []map[string][]byte{state, value} {
		for _, v := range fields {
			r.issuer.revoke(string(v))
		}
	}
	return nil
}

func (perHolderRenewer) PerHolder() bool { return true }

// perHolderModule declares perHolderKind, whose values issuer issues.
func perHolderModule(issuer *perHolderIssuer) core.Module {
	return core.Module{
		Name: "journey.perholder",
		Resources: []any{credential.Kind{
			Name:    perHolderKind,
			Form:    credential.FormValue,
			Inputs:  []string{perHolderRoot},
			Outputs: []string{perHolderToken},
			Renewer: perHolderRenewer{issuer: issuer},
		}},
	}
}

// perHolderCase is one engine's fixture for the per-holder cases: a running registry that declares
// perHolderKind, its issuer, a context in journeyTenantID and a tenant-owned credential of the kind.
type perHolderCase struct {
	bed    *journeyBed
	issuer *perHolderIssuer
	reg    *journeyRegistry
	ctx    context.Context
	cred   credential.Credential
}

func newPerHolderCase(t *testing.T, e journeyEngine) perHolderCase {
	t.Helper()
	c := perHolderCase{bed: newJourneyBed(t, e), issuer: newPerHolderIssuer()}
	c.bed.Modules = []core.Module{perHolderModule(c.issuer)}
	c.reg = c.bed.open(t)
	c.ctx = journeyTenant(t, c.reg, journeyTenantID)
	var err error
	c.cred, err = c.reg.Credentials.Create(journeyBound(t, c.ctx), credential.Spec{
		Name: "per-holder", Kind: perHolderKind, CreatedBy: journeyUserA,
		Fields: map[string][]byte{perHolderRoot: []byte("journey-root-credential")},
	})
	if err != nil {
		t.Fatalf("creating the tenant's %s credential: %v", perHolderKind, err)
	}
	return c
}

// hold registers h's use of the case's credential under perHolderAlias with params.
func (c perHolderCase) hold(t *testing.T, h credential.Holder, params map[string]string) {
	t.Helper()
	uses := map[string]credential.Use{perHolderAlias: {Credential: c.cred.ID, Params: params}}
	if err := c.reg.Uses.Hold(journeyBound(t, c.ctx), h, credential.HoldOptions{}, uses); err != nil {
		t.Fatalf("holding the credential for %s/%s: %v", h.Kind, h.ID, err)
	}
}

// token takes h's value of perHolderAlias and returns its token. It fails the test unless the
// value holds exactly the kind's output field.
func (c perHolderCase) token(t *testing.T, h credential.Holder) string {
	t.Helper()
	v, err := c.reg.Uses.Value(journeyBound(t, c.ctx), h, perHolderAlias)
	if err != nil {
		t.Fatalf("taking the value of %s/%s: %v", h.Kind, h.ID, err)
	}
	if fields := slices.Sorted(maps.Keys(v.Fields)); !slices.Equal(fields, []string{perHolderToken}) {
		t.Fatalf("the value of %s/%s holds the fields %q, want only %q", h.Kind, h.ID, fields, perHolderToken)
	}
	return string(v.Fields[perHolderToken])
}

// holders returns the holders of the case's credential.
func (c perHolderCase) holders(t *testing.T) []credential.Holder {
	t.Helper()
	got, err := c.reg.Credentials.Holders(journeyBound(t, c.ctx), c.cred.ID)
	if err != nil {
		t.Fatalf("listing the holders of the credential: %v", err)
	}
	return got
}

// perHolderUntil waits for cond to hold for at most within, scaled by coretest.Scale, and fails
// the test naming what did not happen.
func perHolderUntil(t *testing.T, within time.Duration, what string, cond func() bool) {
	t.Helper()
	bound := coretest.Scale(within)
	deadline := time.Now().Add(bound)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen within %s", what, bound)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestPerHolderFullChain checks that a kind issuing per holder gives each holder its own token
// without the root credential, narrows a token to the repository its use names, revokes only the
// released holder's token and revokes every remaining token when the credential is disabled.
func TestPerHolderFullChain(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		c := newPerHolderCase(t, e)
		holderA := credential.Holder{Kind: "journey-service", ID: "a"}
		holderB := credential.Holder{Kind: "journey-service", ID: "b"}
		holderC := credential.Holder{Kind: "journey-service", ID: "c"}

		c.hold(t, holderA, nil)
		c.hold(t, holderB, nil)
		tokenA, tokenB := c.token(t, holderA), c.token(t, holderB)
		if tokenA == tokenB {
			t.Fatal("holders A and B were given the same token")
		}
		if !c.issuer.Valid(tokenA) || !c.issuer.Valid(tokenB) {
			t.Fatalf("the issuer holds A's token valid %t and B's %t, want both valid",
				c.issuer.Valid(tokenA), c.issuer.Valid(tokenB))
		}

		c.hold(t, holderC, map[string]string{perHolderScope: "repo-alpha"})
		tokenC := c.token(t, holderC)
		if !c.issuer.Allows(tokenC, "repo-alpha") || c.issuer.Allows(tokenC, "repo-beta") {
			t.Fatalf("C's token reaches repo-alpha %t and repo-beta %t, want only repo-alpha",
				c.issuer.Allows(tokenC, "repo-alpha"), c.issuer.Allows(tokenC, "repo-beta"))
		}

		if err := c.reg.Uses.Release(journeyBound(t, c.ctx), holderA); err != nil {
			t.Fatalf("releasing holder A: %v", err)
		}
		perHolderUntil(t, perHolderRevokeWithin, "revoking A's token after its release", func() bool {
			return !c.issuer.Valid(tokenA)
		})
		if !c.issuer.Valid(tokenB) || !c.issuer.Valid(tokenC) {
			t.Errorf("after A's release the issuer holds B's token valid %t and C's %t, want both valid",
				c.issuer.Valid(tokenB), c.issuer.Valid(tokenC))
		}
		if got := c.holders(t); slices.Contains(got, holderA) || !slices.Contains(got, holderB) || !slices.Contains(got, holderC) {
			t.Errorf("after A's release the credential's holders are %v, want B and C without A", got)
		}

		if err := c.reg.Credentials.Disable(journeyBound(t, c.ctx), c.cred.ID); err != nil {
			t.Fatalf("disabling the credential: %v", err)
		}
		perHolderUntil(t, perHolderRevokeWithin, "revoking B's and C's tokens after the credential was disabled", func() bool {
			return !c.issuer.Valid(tokenB) && !c.issuer.Valid(tokenC)
		})
	})
}

// TestPerHolderLocalCloseRevokes checks that a token issued for a local environment and delivered
// into it as a file is revoked, and the environment no longer holds the credential, once the
// environment is closed.
func TestPerHolderLocalCloseRevokes(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		c := newPerHolderCase(t, e)
		const id = "per-holder-run"
		env := delivery.Environment{Kind: credlocal.Kind, ID: id}
		if err := c.reg.Locals.Open(journeyBound(t, c.ctx), id, credlocal.LocalSpec{Root: c.bed.Root}); err != nil {
			t.Fatalf("opening the local environment: %v", err)
		}
		plan := delivery.Plan{
			Use: map[string]credential.Use{perHolderAlias: {Credential: c.cred.ID}},
			Items: []delivery.Item{{
				File:  &delivery.FileTarget{Path: perHolderFile},
				Value: "${" + perHolderAlias + "." + perHolderToken + "}",
			}},
		}
		if err := c.reg.Deliveries.Apply(journeyBound(t, c.ctx), env, plan); err != nil {
			t.Fatalf("applying the plan to the local environment: %v", err)
		}

		file := filepath.Join(c.bed.Root, filepath.FromSlash(perHolderFile))
		var token string
		perHolderUntil(t, perHolderDeliverWithin, "writing the token file into the local environment", func() bool {
			data, err := os.ReadFile(file)
			token = string(data)
			return err == nil && token != ""
		})
		if !c.issuer.Valid(token) {
			t.Fatalf("the token file holds %d bytes, which the issuer does not know as a valid token", len(token))
		}
		if got := c.holders(t); !slices.Contains(got, env) {
			t.Fatalf("the credential's holders are %v, want the local environment among them", got)
		}

		if err := c.reg.Locals.Close(journeyBound(t, c.ctx), id); err != nil {
			t.Fatalf("closing the local environment: %v", err)
		}
		perHolderUntil(t, perHolderRevokeWithin, "revoking the environment's token after it was closed", func() bool {
			return !c.issuer.Valid(token)
		})
		if got := c.holders(t); slices.Contains(got, env) {
			t.Errorf("after the close the credential's holders are %v, want no local environment", got)
		}
	})
}
