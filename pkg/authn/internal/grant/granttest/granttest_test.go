package granttest_test

import (
	"context"
	"slices"
	"testing"

	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/authn/internal/grant/granttest"
)

// TestNewAnswersTheBuiltInGrants checks that a fresh Registrar answers the one built-in grant only.
func TestNewAnswersTheBuiltInGrants(t *testing.T) {
	got := granttest.New().Grants()
	want := []string{"refresh_token"}
	if !slices.Equal(got, want) {
		t.Errorf("Grants() = %q, want %q", got, want)
	}
}

// TestHandleRecordsTheHandler checks that Handler returns what Handle recorded.
func TestHandleRecordsTheHandler(t *testing.T) {
	r := granttest.New()
	r.Handle(grant.AuthorizationCode, func(context.Context, grant.Request) (grant.Response, error) {
		return grant.Response{IssuedType: "urn:example:issued"}, nil
	})
	h, ok := r.Handler(grant.AuthorizationCode)
	if !ok || h == nil {
		t.Fatalf("Handler(%q) = %v, %v, want the recorded handler", grant.AuthorizationCode, h, ok)
	}
	resp, err := h(context.Background(), grant.Request{})
	if err != nil {
		t.Fatalf("calling the recorded handler: %v", err)
	}
	if resp.IssuedType != "urn:example:issued" {
		t.Errorf("the recorded handler answered %q, want the response it returns", resp.IssuedType)
	}
}

// TestGrantsAscendWithTheBuiltInsAndTheRegisteredOnes checks the full ascending set.
func TestGrantsAscendWithTheBuiltInsAndTheRegisteredOnes(t *testing.T) {
	r := granttest.New()
	r.Handle(grant.AuthorizationCode, func(context.Context, grant.Request) (grant.Response, error) {
		return grant.Response{}, nil
	})
	r.Handle(grant.TokenExchange, func(context.Context, grant.Request) (grant.Response, error) {
		return grant.Response{}, nil
	})
	r.Handle(grant.ClientCredentials, func(context.Context, grant.Request) (grant.Response, error) {
		return grant.Response{}, nil
	})
	got := r.Grants()
	want := []string{
		"authorization_code",
		"client_credentials",
		"refresh_token",
		"urn:ietf:params:oauth:grant-type:token-exchange",
	}
	if !slices.Equal(got, want) {
		t.Errorf("Grants() = %q, want %q", got, want)
	}
}

// TestHandlerWithoutARegistrationAnswersFalse checks the missing-handler answer.
func TestHandlerWithoutARegistrationAnswersFalse(t *testing.T) {
	if h, ok := granttest.New().Handler(grant.AuthorizationCode); ok || h != nil {
		t.Errorf("Handler on an empty Registrar = %v, %v, want a nil handler and false", h, ok)
	}
}

// TestHandlePanicsOnADuplicate checks that a type cannot be registered twice.
func TestHandlePanicsOnADuplicate(t *testing.T) {
	r := granttest.New()
	h := func(context.Context, grant.Request) (grant.Response, error) { return grant.Response{}, nil }
	r.Handle(grant.AuthorizationCode, h)
	expectPanic(t, func() { r.Handle(grant.AuthorizationCode, h) })
}

// TestHandlePanicsOnABuiltInName checks that a built-in grant cannot be replaced.
func TestHandlePanicsOnABuiltInName(t *testing.T) {
	for _, name := range []string{"refresh_token"} {
		t.Run(name, func(t *testing.T) {
			r := granttest.New()
			expectPanic(t, func() {
				r.Handle(name, func(context.Context, grant.Request) (grant.Response, error) {
					return grant.Response{}, nil
				})
			})
		})
	}
}

// TestHandlePanicsOnANameOutsideTheConstants checks the closed set of grant types.
func TestHandlePanicsOnANameOutsideTheConstants(t *testing.T) {
	expectPanic(t, func() {
		granttest.New().Handle("password", func(context.Context, grant.Request) (grant.Response, error) {
			return grant.Response{}, nil
		})
	})
}

// TestGrantsDoesNotSealTheTable checks that a test registrar still accepts a
// handler after its grant list has been read.
func TestGrantsDoesNotSealTheTable(t *testing.T) {
	r := granttest.New()
	_ = r.Grants()
	r.Handle(grant.AuthorizationCode, func(context.Context, grant.Request) (grant.Response, error) {
		return grant.Response{}, nil
	})
	if _, ok := r.Handler(grant.AuthorizationCode); !ok {
		t.Error("Handle after Grants() did not record the handler, want the table still open")
	}
}

func expectPanic(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Error("the call did not panic")
		}
	}()
	f()
}
