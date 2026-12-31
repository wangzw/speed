package admin

import (
	"errors"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
)

// TestEndpointsConfig checks that the endpoints item has no default and
// accepts a list of concrete, distinct, non-empty endpoint names only.
func TestEndpointsConfig(t *testing.T) {
	refused := []struct {
		name      string
		endpoints []string
	}{
		{"empty", nil},
		{"an empty name", []string{""}},
		{"the every-endpoint name", []string{allEndpoints}},
		{"a name written twice", []string{"api", "api"}},
		{"the every-endpoint name beside a concrete one", []string{"api", allEndpoints}},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			_, err := moduleConfig{Endpoints: tc.endpoints}.resolve()
			if !errors.Is(err, authn.ErrInvalidConfig) {
				t.Fatalf("resolve(%v) = %v, want authn.ErrInvalidConfig", tc.endpoints, err)
			}
		})
	}

	got, err := moduleConfig{Endpoints: []string{"api", "admin"}}.resolve()
	if err != nil {
		t.Fatalf("resolve = %v, want the list as written", err)
	}
	if len(got.endpoints) != 2 || got.endpoints[0] != "api" || got.endpoints[1] != "admin" {
		t.Fatalf("resolved endpoints = %v, want [api admin]", got.endpoints)
	}

	t.Run("the section decodes through the real reader", func(t *testing.T) {
		reader := authntest.ConfigReader(t, Module(), `{"credential": {"admin": {"endpoints": ["api", "admin"]}}}`)
		got, err := readConfig(reader)
		if err != nil {
			t.Fatalf("readConfig: %v", err)
		}
		if len(got.endpoints) != 2 || got.endpoints[0] != "api" || got.endpoints[1] != "admin" {
			t.Fatalf("the decoded endpoints = %v, want [api admin]", got.endpoints)
		}
	})

	t.Run("an empty list in the source is refused", func(t *testing.T) {
		reader := authntest.ConfigReader(t, Module(), `{"credential": {"admin": {"endpoints": []}}}`)
		if _, err := readConfig(reader); err == nil {
			t.Fatal("readConfig accepted an empty endpoint list")
		}
	})

	t.Run("no section at all is refused", func(t *testing.T) {
		reader := authntest.ConfigReader(t, Module(), `{}`)
		if _, err := readConfig(reader); err == nil {
			t.Fatal("readConfig accepted a source with no endpoints")
		}
	})
}
