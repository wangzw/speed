package token

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/core"
)

func expectPanic(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Error("the call did not panic")
		}
	}()
	f()
}

func noopGrantHandler(context.Context, grant.Request) (grant.Response, error) {
	return grant.Response{}, nil
}

// registeringModule stands for a module that declares the registrar in Requires
// and registers its handler in Init.
type registeringModule struct {
	grantType string
	handler   grant.Handler
}

func (m registeringModule) Init(r grant.Registrar) { r.Handle(m.grantType, m.handler) }

// TestHandlePanicsOutsideTheWindowOnARefusedNameOrADuplicate checks every registration refusal.
func TestHandlePanicsOutsideTheWindowOnARefusedNameOrADuplicate(t *testing.T) {
	t.Run("before the window", func(t *testing.T) {
		r := newRig(t)
		expectPanic(t, func() { r.p.Handle(grant.AuthorizationCode, noopGrantHandler) })
	})

	t.Run("after the seal", func(t *testing.T) {
		r := newRig(t)
		r.p.openGrants()
		r.p.sealGrants()
		expectPanic(t, func() { r.p.Handle(grant.AuthorizationCode, noopGrantHandler) })
	})

	t.Run("a duplicate", func(t *testing.T) {
		r := newRig(t)
		r.p.openGrants()
		r.p.Handle(grant.AuthorizationCode, noopGrantHandler)
		expectPanic(t, func() { r.p.Handle(grant.AuthorizationCode, noopGrantHandler) })
	})

	t.Run("a built-in name", func(t *testing.T) {
		for _, name := range []string{grantClientCredentials, grantRefreshToken} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				r.p.openGrants()
				expectPanic(t, func() { r.p.Handle(name, noopGrantHandler) })
			})
		}
	})

	t.Run("a name outside the constants", func(t *testing.T) {
		for _, name := range []string{"password", "urn:example:other"} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				r.p.openGrants()
				expectPanic(t, func() { r.p.Handle(name, noopGrantHandler) })
			})
		}
	})
}

// TestGrantsPanicsBeforeTheSealAndAnswersTheSortedSetAfter checks the frozen grant list.
func TestGrantsPanicsBeforeTheSealAndAnswersTheSortedSetAfter(t *testing.T) {
	r := newRig(t)
	expectPanic(t, func() { r.p.Grants() })
	r.p.openGrants()
	expectPanic(t, func() { r.p.Grants() })
	r.p.Handle(grant.TokenExchange, noopGrantHandler)
	r.p.Handle(grant.AuthorizationCode, noopGrantHandler)
	r.p.sealGrants()

	want := []string{
		grant.AuthorizationCode,
		grantClientCredentials,
		grantRefreshToken,
		grant.TokenExchange,
	}
	got := r.p.Grants()
	if !slices.Equal(got, want) {
		t.Errorf("Grants() = %q, want %q", got, want)
	}
}

// TestTheModuleOpensTheGrantWindowInMigrateAndSealsItInStart holds the registration window to the module's stages.
func TestTheModuleOpensTheGrantWindowInMigrateAndSealsItInStart(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	m := Module()
	registrar := grant.Registrar(r.p)

	expectPanic(t, func() { registrar.Handle(grant.AuthorizationCode, noopGrantHandler) })
	if err := m.Migrate(ctx, core.New(), r.p); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	registeringModule{grantType: grant.AuthorizationCode, handler: noopGrantHandler}.Init(registrar)
	if err := m.Start(ctx, core.New(), r.p); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { r.p.stop(ctx) })

	expectPanic(t, func() { registrar.Handle(grant.TokenExchange, noopGrantHandler) })
	if got := registrar.Grants(); !slices.Contains(got, grant.AuthorizationCode) {
		t.Errorf("Grants() = %q, want the grant registered in Init", got)
	}
}

// TestTheRegisteredGrantOperationValuesAreClosed pins the two metric values.
func TestTheRegisteredGrantOperationValuesAreClosed(t *testing.T) {
	want := map[string]string{
		grant.AuthorizationCode: "authorization-code",
		grant.TokenExchange:     "token-exchange",
	}
	if !maps.Equal(grantOperationValues, want) {
		t.Errorf("grantOperationValues = %v, want %v", grantOperationValues, want)
	}
}
