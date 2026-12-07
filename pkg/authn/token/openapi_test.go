package token

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/routefixture"
	"github.com/vislake/speed/pkg/internal/routecontract"
)

// TestTheDeclaredOperationsAreTheRoutesTheModuleRegisters checks the OpenAPI
// fragment and the registrations name the same operations.
func TestTheDeclaredOperationsAreTheRoutesTheModuleRegisters(t *testing.T) {
	stubs, config := routefixture.Assembly(t, Module())
	stubs = append(stubs, routefixture.Seams(
		(*authn.Accounts)(nil),
		(*authn.Sessions)(nil),
		(*authn.Passwords)(nil),
		(*authn.Throttle)(nil),
	)...)
	routecontract.Check(t, routecontract.Case{
		Module: Module(),
		Stubs:  stubs,
		Config: routecontract.Config(config, routefixture.SigningKey(t)),
	})
}

type fragmentField struct {
	Description string   `json:"description"`
	Enum        []string `json:"enum"`
}

type fragmentSchema struct {
	Properties map[string]fragmentField `json:"properties"`
	Required   []string                 `json:"required"`
}

type tokenFragmentSpec struct {
	Paths map[string]struct {
		Post struct {
			RequestBody struct {
				Content map[string]struct {
					Schema struct {
						Properties map[string]fragmentField `json:"properties"`
					} `json:"schema"`
				} `json:"content"`
			} `json:"requestBody"`
		} `json:"post"`
	} `json:"paths"`
	Components struct {
		Schemas map[string]fragmentSchema `json:"schemas"`
	} `json:"components"`
}

// TestTheTokenFragmentDeclaresTheRegisteredGrants holds the token form fields,
// the grant enum and the reply and error members the registered grants need.
func TestTheTokenFragmentDeclaresTheRegisteredGrants(t *testing.T) {
	var spec tokenFragmentSpec
	if err := json.Unmarshal(tokenFragment, &spec); err != nil {
		t.Fatalf("decoding the fragment: %v", err)
	}

	form := spec.Paths[pathIssuance].Post.RequestBody.Content[formMediaType].Schema.Properties
	var fields []string
	for name := range form {
		fields = append(fields, name)
	}
	slices.Sort(fields)
	wantFields := []string{
		"actor_token", "audience", "client_id", "client_secret", "code", "code_verifier", "grant_type",
		"redirect_uri", "refresh_token", "requested_token_type", "resource", "scope", "subject_token",
		"subject_token_type",
	}
	if !slices.Equal(fields, wantFields) {
		t.Errorf("the token form declares %q, want %q", fields, wantFields)
	}

	grantType := form["grant_type"]
	wantGrants := []string{
		"client_credentials", "refresh_token", "authorization_code", "urn:ietf:params:oauth:grant-type:token-exchange",
	}
	if !slices.Equal(grantType.Enum, wantGrants) {
		t.Errorf("the grant_type enum is %q, want %q", grantType.Enum, wantGrants)
	}
	for _, phrase := range []string{"registered", "unsupported_grant_type"} {
		if !strings.Contains(grantType.Description, phrase) {
			t.Errorf("the grant_type description %q does not mention %q", grantType.Description, phrase)
		}
	}

	reply := spec.Components.Schemas["AuthnTokenResponse"]
	if _, ok := reply.Properties["issued_token_type"]; !ok {
		t.Error("the success reply does not declare issued_token_type")
	}
	if slices.Contains(reply.Required, "issued_token_type") {
		t.Error("issued_token_type is required, which a response without a token exchange cannot carry")
	}

	failure := spec.Components.Schemas["AuthnTokenOAuthError"]
	if !slices.Contains(failure.Properties["error"].Enum, "invalid_target") {
		t.Errorf("the error enum is %q, which does not hold invalid_target", failure.Properties["error"].Enum)
	}
}
