package authorize

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/authn/internal/grant/granttest"
	"github.com/vislake/speed/pkg/authn/internal/mount/mounttest"
	"github.com/vislake/speed/pkg/authn/internal/tokenaddr"
	speedhttp "github.com/vislake/speed/pkg/http"
)

// ginEndpoint serves routes on a gin engine and claims to be one entry point's
// registration surface.
type ginEndpoint struct{ engine *gin.Engine }

func (e ginEndpoint) Route(method, path string, handlers ...gin.HandlerFunc) {
	e.engine.Handle(method, path, handlers...)
}

func (ginEndpoint) Use(speedhttp.Middleware) {}

func (ginEndpoint) Accepting() bool { return true }

type exemption struct{ endpoint, method, path string }

type recordingGate struct{ exempt []exemption }

func (g *recordingGate) Exempt(endpoint, method, path string) {
	g.exempt = append(g.exempt, exemption{endpoint, method, path})
}

func (g *recordingGate) Optional(string, string, string)     {}
func (g *recordingGate) Impersonable(string, string, string) {}

type metadataRig struct {
	product *product
	mounter *mounttest.Mounter
	gate    *recordingGate
}

func newMetadataRig(t *testing.T, mutate func(*product)) *metadataRig {
	t.Helper()
	mounter := mounttest.New(t)
	p := &product{
		addresses: tokenaddr.Addresses{
			PublicURL: "https://app.example.com",
			Issuer:    "https://issuer.example.com",
			Audience:  []string{"https://app.example.com"},
		},
		origin:    "https://app.example.com",
		mounter:   mounter,
		registrar: granttest.New(),
		setting:   newSettingReader(nil, discardLogger()),
		logger:    discardLogger(),
	}
	p.registerCodeGrant()
	if mutate != nil {
		mutate(p)
	}
	gate := &recordingGate{}
	p.registerMetadata(ginEndpoint{engine: mounter.Engine()}, gate)
	return &metadataRig{product: p, mounter: mounter, gate: gate}
}

func (r *metadataRig) get(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	return r.mounter.Do(httptest.NewRequest(http.MethodGet, path, nil))
}

func decodeDocument[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var doc T
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("the answer is not the document: %v\n%s", err, rec.Body.String())
	}
	return doc
}

// The authorization server document names every endpoint, the built-in and
// registered grants, and the current value of the client-metadata setting.
func TestTheAuthorizationServerMetadataNamesEveryEndpoint(t *testing.T) {
	rig := newMetadataRig(t, nil)
	rec := rig.get(t, wellKnownAuthorizationServer)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != metadataCacheControl {
		t.Errorf("Cache-Control = %q, want %q", got, metadataCacheControl)
	}
	doc := decodeDocument[authorizationServerMetadata](t, rec)
	base := mounttest.DefaultBase
	if doc.Issuer != "https://issuer.example.com" {
		t.Errorf("issuer = %q", doc.Issuer)
	}
	for name, got := range map[string]string{
		"authorization_endpoint": doc.AuthorizationEndpoint,
		"token_endpoint":         doc.TokenEndpoint,
		"revocation_endpoint":    doc.RevocationEndpoint,
		"jwks_uri":               doc.JWKSURI,
	} {
		want := "https://app.example.com" + base + map[string]string{
			"authorization_endpoint": authorizePath,
			"token_endpoint":         "/token",
			"revocation_endpoint":    "/token/revoke",
			"jwks_uri":               "/jwks.json",
		}[name]
		if got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if len(doc.ResponseTypesSupported) != 1 || doc.ResponseTypesSupported[0] != "code" {
		t.Errorf("response_types_supported = %v", doc.ResponseTypesSupported)
	}
	wantGrants := []string{"authorization_code", "refresh_token"}
	if len(doc.GrantTypesSupported) != len(wantGrants) {
		t.Fatalf("grant_types_supported = %v, want %v", doc.GrantTypesSupported, wantGrants)
	}
	for i, want := range wantGrants {
		if doc.GrantTypesSupported[i] != want {
			t.Errorf("grant_types_supported[%d] = %q, want %q", i, doc.GrantTypesSupported[i], want)
		}
	}
	if len(doc.CodeChallengeMethodsSupported) != 1 || doc.CodeChallengeMethodsSupported[0] != "S256" {
		t.Errorf("code_challenge_methods_supported = %v", doc.CodeChallengeMethodsSupported)
	}
}

// The document carries exactly the members the design's table names, each with
// its stated value.
func TestTheAuthorizationServerMetadataMembersMatchTheDesign(t *testing.T) {
	rig := newMetadataRig(t, nil)
	rec := rig.get(t, wellKnownAuthorizationServer)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("the answer is not a JSON object: %v\n%s", err, rec.Body.String())
	}
	base := mounttest.DefaultBase
	want := map[string]any{
		"issuer":                 "https://issuer.example.com",
		"authorization_endpoint": "https://app.example.com" + base + authorizePath,
		"token_endpoint":         "https://app.example.com" + base + "/token",
		"revocation_endpoint":    "https://app.example.com" + base + "/token/revoke",
		"jwks_uri":               "https://app.example.com" + base + "/jwks.json",
		"response_types_supported": []any{
			"code",
		},
		"grant_types_supported": []any{
			"authorization_code", "refresh_token",
		},
		"code_challenge_methods_supported": []any{"S256"},
		"token_endpoint_auth_methods_supported": []any{
			"none",
		},
		"authorization_response_iss_parameter_supported": true,
		"client_id_metadata_document_supported":          false,
	}
	for member := range got {
		if _, ok := want[member]; !ok {
			t.Errorf("the document carries the member %q, which the design's table does not name", member)
		}
	}
	for member, value := range want {
		actual, ok := got[member]
		if !ok {
			t.Errorf("the document omits the member %q", member)
			continue
		}
		if !reflect.DeepEqual(actual, value) {
			t.Errorf("%s = %#v, want %#v", member, actual, value)
		}
	}
}

// fixedRegistrar answers a fixed grant list for metadata cases.
type fixedRegistrar struct{ grants []string }

func (r fixedRegistrar) Handle(string, grant.Handler) {
	panic("authorize test: fixed registrar refuses registration")
}

func (r fixedRegistrar) Grants() []string { return slices.Clone(r.grants) }

// The client-secret authentication methods are listed only when the registrar
// holds client_credentials, with none always first.
func TestTheClientSecretAuthMethodsFollowTheClientCredentialsGrant(t *testing.T) {
	cases := []struct {
		name   string
		grants []string
		want   []string
	}{
		{
			name:   "without client_credentials",
			grants: []string{"authorization_code", "refresh_token"},
			want:   []string{"none"},
		},
		{
			name:   "with client_credentials",
			grants: []string{"authorization_code", "client_credentials", "refresh_token"},
			want:   []string{"none", "client_secret_basic", "client_secret_post"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rig := newMetadataRig(t, func(p *product) { p.registrar = fixedRegistrar{grants: c.grants} })
			doc := decodeDocument[authorizationServerMetadata](t, rig.get(t, wellKnownAuthorizationServer))
			if !slices.Equal(doc.GrantTypesSupported, c.grants) {
				t.Errorf("grant_types_supported = %v, want %v", doc.GrantTypesSupported, c.grants)
			}
			if !slices.Equal(doc.TokenEndpointAuthMethodsSupported, c.want) {
				t.Errorf("token_endpoint_auth_methods_supported = %v, want %v", doc.TokenEndpointAuthMethodsSupported, c.want)
			}
		})
	}
}

// TestMetadataAdvertisesAClientCredentialsGrantRegisteredOnTheRegistrar checks
// that registering client_credentials, as authn.serviceaccount does, adds both
// the grant and its client-secret authentication methods to the document.
func TestMetadataAdvertisesAClientCredentialsGrantRegisteredOnTheRegistrar(t *testing.T) {
	rig := newMetadataRig(t, func(p *product) {
		p.registrar.Handle(grant.ClientCredentials, func(context.Context, grant.Request) (grant.Response, error) {
			return grant.Response{}, nil
		})
	})
	doc := decodeDocument[authorizationServerMetadata](t, rig.get(t, wellKnownAuthorizationServer))
	wantGrants := []string{"authorization_code", "client_credentials", "refresh_token"}
	if !slices.Equal(doc.GrantTypesSupported, wantGrants) {
		t.Errorf("grant_types_supported = %v, want %v", doc.GrantTypesSupported, wantGrants)
	}
	wantMethods := []string{"none", "client_secret_basic", "client_secret_post"}
	if !slices.Equal(doc.TokenEndpointAuthMethodsSupported, wantMethods) {
		t.Errorf("token_endpoint_auth_methods_supported = %v, want %v", doc.TokenEndpointAuthMethodsSupported, wantMethods)
	}
}

// A grant another module registers appears in the grant list the registrar
// answers.
func TestTheGrantListShowsAnotherModulesGrant(t *testing.T) {
	registrar := granttest.New()
	registrar.Handle(grant.TokenExchange, func(context.Context, grant.Request) (grant.Response, error) {
		return grant.Response{}, nil
	})
	rig := newMetadataRig(t, func(p *product) { p.registrar = registrar })
	doc := decodeDocument[authorizationServerMetadata](t, rig.get(t, wellKnownAuthorizationServer))
	found := false
	for _, grantType := range doc.GrantTypesSupported {
		if grantType == grant.TokenExchange {
			found = true
		}
	}
	if !found {
		t.Errorf("grant_types_supported = %v, want the registered %q", doc.GrantTypesSupported, grant.TokenExchange)
	}
}

// The exemption follows the issuer's path.
func TestTheIssuerPathCarriesTheExemption(t *testing.T) {
	const prefix = "/.well-known/oauth-authorization-server"
	rig := newMetadataRig(t, func(p *product) { p.addresses.Issuer = "https://issuer.example.com/tenant" })
	want := prefix + "/tenant"
	found := false
	for _, e := range rig.gate.exempt {
		if e.path == want && e.method == http.MethodGet {
			found = true
		}
		if e.path == prefix {
			t.Errorf("the bare path was exempted beside the issuer's path")
		}
	}
	if !found {
		t.Errorf("no exemption for %q: %+v", want, rig.gate.exempt)
	}
}

// The document is published under the issuer's path.
func TestTheAuthorizationServerMetadataPathFollowsTheIssuer(t *testing.T) {
	const prefix = "/.well-known/oauth-authorization-server"
	rig := newMetadataRig(t, func(p *product) { p.addresses.Issuer = "https://issuer.example.com/tenant" })
	if rec := rig.get(t, prefix+"/tenant"); rec.Code != http.StatusOK {
		t.Fatalf("status at the issuer's path = %d, want 200", rec.Code)
	}
	if rec := rig.get(t, prefix); rec.Code != http.StatusNotFound {
		t.Errorf("status at the bare path = %d, want 404", rec.Code)
	}
}

// Every metadata route is exempted on the endpoint it is mounted on.
func TestEveryMetadataRouteIsPairedWithItsExemption(t *testing.T) {
	rig := newMetadataRig(t, nil)
	want := map[string]bool{
		wellKnownAuthorizationServer:          true,
		wellKnownProtectedResource:            true,
		wellKnownProtectedResource + "/*path": true,
	}
	if len(rig.gate.exempt) != len(want) {
		t.Fatalf("the gate recorded %d exemptions, want %d: %+v", len(rig.gate.exempt), len(want), rig.gate.exempt)
	}
	for _, e := range rig.gate.exempt {
		if e.endpoint != rig.mounter.Endpoint() || e.method != http.MethodGet || !want[e.path] {
			t.Errorf("the exemption %+v is not a paired metadata route", e)
		}
	}
}

// The protected-resource document answers the derived resource when it is within
// the audience.
func TestTheProtectedResourceMetadataAnswersWithinTheAudience(t *testing.T) {
	rig := newMetadataRig(t, nil)
	for path, want := range map[string]string{
		wellKnownProtectedResource:              "https://app.example.com",
		wellKnownProtectedResource + "/mcp":     "https://app.example.com/mcp",
		wellKnownProtectedResource + "/svc/mcp": "https://app.example.com/svc/mcp",
	} {
		rec := rig.get(t, path)
		if rec.Code != http.StatusOK {
			t.Errorf("status at %s = %d, want 200", path, rec.Code)
			continue
		}
		if got := rec.Header().Get("Cache-Control"); got != metadataCacheControl {
			t.Errorf("Cache-Control at %s = %q", path, got)
		}
		doc := decodeDocument[protectedResourceMetadata](t, rec)
		if doc.Resource != want {
			t.Errorf("resource at %s = %q, want %q", path, doc.Resource, want)
		}
		if len(doc.AuthorizationServers) != 1 || doc.AuthorizationServers[0] != "https://issuer.example.com" {
			t.Errorf("authorization_servers = %v", doc.AuthorizationServers)
		}
		if len(doc.BearerMethodsSupported) != 1 || doc.BearerMethodsSupported[0] != "header" {
			t.Errorf("bearer_methods_supported = %v", doc.BearerMethodsSupported)
		}
	}
}

// An address outside the audience is not this module's resource, so the answer
// is 404; that covers another origin and a path outside a narrower audience.
func TestTheProtectedResourceMetadataAnswers404OutsideTheAudience(t *testing.T) {
	rig := newMetadataRig(t, func(p *product) {
		p.addresses.Audience = []string{"https://api.example.com"}
	})
	if rec := rig.get(t, wellKnownProtectedResource); rec.Code != http.StatusNotFound {
		t.Errorf("status at another origin = %d, want 404", rec.Code)
	}

	rig = newMetadataRig(t, func(p *product) {
		p.addresses.Audience = []string{"https://app.example.com/svc"}
	})
	for _, path := range []string{
		wellKnownProtectedResource + "/other",
		wellKnownProtectedResource + "/svc/../other",
		wellKnownProtectedResource + "/svcx",
	} {
		if rec := rig.get(t, path); rec.Code != http.StatusNotFound {
			t.Errorf("status at %s = %d, want 404", path, rec.Code)
		}
	}
	if rec := rig.get(t, wellKnownProtectedResource+"/svc/mcp"); rec.Code != http.StatusOK {
		t.Errorf("status at a path within the audience = %d, want 200", rec.Code)
	}
}

// An audience naming the origin with or without a trailing slash answers the
// origin at the bare well-known path.
func TestTheProtectedResourceMetadataAnswersTheOriginForAnOriginAudience(t *testing.T) {
	for _, audience := range []string{"https://app.example.com", "https://app.example.com/"} {
		rig := newMetadataRig(t, func(p *product) {
			p.addresses.Audience = []string{audience}
		})
		rec := rig.get(t, wellKnownProtectedResource)
		if rec.Code != http.StatusOK {
			t.Errorf("audience %q: status at the bare path = %d, want 200", audience, rec.Code)
			continue
		}
		doc := decodeDocument[protectedResourceMetadata](t, rec)
		if doc.Resource != "https://app.example.com" {
			t.Errorf("audience %q: resource = %q, want the origin", audience, doc.Resource)
		}
	}
}

// The client-metadata setting is read on every request, so a flip is visible on
// the next one.
func TestTheClientMetadataSettingFlipsOnTheNextRequest(t *testing.T) {
	values := map[string]any{ConfigNamespace + "." + clientMetadataKey: false}
	store := stubSettings{values: values}
	rig := newMetadataRig(t, func(p *product) {
		p.setting = newSettingReader(store, discardLogger())
	})
	if doc := decodeDocument[authorizationServerMetadata](t, rig.get(t, wellKnownAuthorizationServer)); doc.ClientIDMetadataDocumentSupported {
		t.Fatal("client_id_metadata_document_supported = true with the setting off")
	}
	values[ConfigNamespace+"."+clientMetadataKey] = true
	if doc := decodeDocument[authorizationServerMetadata](t, rig.get(t, wellKnownAuthorizationServer)); !doc.ClientIDMetadataDocumentSupported {
		t.Fatal("client_id_metadata_document_supported = false with the setting on")
	}
}

var _ authn.Gate = (*recordingGate)(nil)
