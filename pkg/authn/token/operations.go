package token

import (
	"net/http"
	"reflect"

	"github.com/vislake/speed/pkg/authn/internal/mount"
	speedhttp "github.com/vislake/speed/pkg/http"
)

// The fragment's info section: the title this module's fragment carries and the
// version of the fragment's shape.
const (
	fragmentTitle   = "authn token"
	fragmentVersion = "1.0.0"
)

// The routes as the fragment writes them: relative to the API root the module's
// Spec declares. The mounter registration resolves the same declaration against
// the capability's base, so the path is written once.
const (
	pathJWKS     = "/auth/jwks.json"
	pathIssuance = "/auth/token"
	pathRevoke   = "/auth/token/revoke"
)

// tokenSpec is the API root this module's fragment and routes hang off; the
// fragment writes the capability's own segment, so a route's declared path begins
// below this root.
var tokenSpec = speedhttp.Spec{
	Endpoint: defaultEndpoint,
	Prefix:   "api",
	Version:  "v1",
	Document: tokenFragment,
}

// The routes as the mounter takes them, derived from the declared paths: package
// variables so a change to a declared path moves the registered route with it.
// The three are a stable closed set a reader outside the module writes down.
var (
	jwksPath   = mountRel(pathJWKS)
	tokenPath  = mountRel(pathIssuance)
	revokePath = mountRel(pathRevoke)
)

// mountRel translates one declared route into the relative path the mounter joins
// to its base; a declared route that does not begin with the capability's mounted
// path panics.
func mountRel(declared string) string {
	rel, err := mount.RelativePath(mount.DefaultBasePath, tokenSpec.ResolvePath(declared))
	if err != nil {
		panic(diagnosticPrefix + ModuleName + ": " + err.Error())
	}
	return rel
}

// formMediaType is the form media type the two POST endpoints read; routes.go
// reduces the body to the keys declared here before binding, preserving the
// endpoint's lenient reading of a form.
const formMediaType = "application/x-www-form-urlencoded"

// AuthnTokenResponse is the success body of POST /auth/token, per RFC 6749
// §5.1. A response that issues only an access token carries no refresh_token,
// and issued_token_type appears only in a token exchange.
type AuthnTokenResponse struct {
	_ struct{} "description:\"The success body of `POST /auth/token`, per RFC 6749 §5.1. A response that issues only an access token carries no `refresh_token`, and `issued_token_type` appears only in a token exchange.\""

	// AccessToken is the issued access token.
	AccessToken string "json:\"access_token\" required:\"true\" description:\"The signed access token: a compact JWT, presented as a `Bearer` credential.\""
	// TokenType is Bearer.
	TokenType string `json:"token_type" required:"true" description:"Always Bearer"`
	// ExpiresIn is the access token lifetime in seconds.
	ExpiresIn int `json:"expires_in" required:"true" description:"The access token's remaining lifetime in whole seconds"`
	// RefreshToken is the issued refresh token, when one is issued.
	RefreshToken string `json:"refresh_token,omitempty" description:"Present only when a refresh token is issued: the refresh_token grant, and a registered grant whose handler returns one"`
	// IssuedType is the type of the issued token of a token exchange.
	IssuedType string `json:"issued_token_type,omitempty" description:"Present only for the token exchange: the type of the issued token, urn:ietf:params:oauth:token-type:access_token"`
}

// AuthnTokenJWKS is the public key set published on GET /auth/jwks.json,
// served as application/jwk-set+json. It holds the public half of every key
// loaded at startup and no private field.
type AuthnTokenJWKS struct {
	_ struct{} "description:\"The public key set published on `GET /auth/jwks.json`, served as `application/jwk-set+json`. It holds the public half of every key loaded at startup and no private field.\""

	// Keys are the published public keys.
	Keys []AuthnTokenJWK `json:"keys" required:"true" description:"Every configured key's public JWK; the set is never empty."`
}

// AuthnTokenJWK is one public JSON Web Key. The published keys carry kty, kid,
// alg and use; the remaining members depend on the key type: an EC key carries
// crv, x and y, an RSA key carries n and e.
type AuthnTokenJWK struct {
	_ struct{} "additionalProperties:\"true\" description:\"One public JSON Web Key. The published keys carry `kty`, `kid`, `alg` and `use`; the remaining members depend on the key type: an EC key carries `crv`, `x` and `y`, an RSA key carries `n` and `e`.\""

	// Kty is the key type.
	Kty string `json:"kty" required:"true" description:"The key type, for example EC or RSA"`
	// Use is the key use, sig.
	Use string `json:"use" description:"The key use, signature"`
	// Kid is the key identifier, the RFC 7638 thumbprint.
	Kid string `json:"kid" required:"true" description:"The RFC 7638 thumbprint of the public key"`
	// Alg is the key algorithm.
	Alg string `json:"alg" description:"The signature algorithm the key signs and verifies with"`
	// Crv is the elliptic curve, for an EC key.
	Crv string "json:\"crv\" description:\"The curve of an EC key; only P-256 is supported, so this is `P-256`.\""
	// X is the EC x coordinate.
	X string `json:"x" description:"The x coordinate of an EC public key, base64url-encoded without padding."`
	// Y is the EC y coordinate.
	Y string `json:"y" description:"The y coordinate of an EC public key, base64url-encoded without padding."`
	// N is the RSA modulus.
	N string `json:"n" description:"The modulus of an RSA public key, at least 2048 bits, base64url-encoded without padding."`
	// E is the RSA public exponent.
	E string `json:"e" description:"The public exponent of an RSA public key, base64url-encoded without padding."`
}

// AuthnTokenOAuthError is the failure body of RFC 6749 §5.2, which the token
// and revocation endpoints answer in place of the entry point's problem+json.
// Its only member is error; no error_description accompanies it.
type AuthnTokenOAuthError struct {
	_ struct{} "description:\"The failure body of RFC 6749 §5.2, which the token and revocation endpoints answer in place of the entry point's problem+json. Its only member is `error`; no `error_description` accompanies it.\""

	// Error is the RFC 6749 error code.
	Error string "json:\"error\" required:\"true\" enum:\"invalid_request,invalid_client,invalid_grant,invalid_target,unsupported_grant_type,temporarily_unavailable\" description:\"The machine-readable failure code, one of `invalid_request`, `invalid_client`, `invalid_grant`, `invalid_target`, `unsupported_grant_type` and `temporarily_unavailable`.\""
}

// tokenIssueInput is the declared form of POST /auth/token: every field is
// optional to the binder because the endpoint answers a missing one in its own
// RFC 6749 §5.2 shape; a Basic credential is read from the header, not the form.
type tokenIssueInput struct {
	GrantType     string "form:\"grant_type\" enum:\"client_credentials,refresh_token,authorization_code,urn:ietf:params:oauth:grant-type:token-exchange\" description:\"The grant to perform: `refresh_token`, the one built-in grant, or a registered grant: `client_credentials` when `authn.serviceaccount` registers it, `authorization_code` and `urn:ietf:params:oauth:grant-type:token-exchange`. Required; a grant no module registers answers `unsupported_grant_type`.\""
	RefreshToken  string "form:\"refresh_token\" description:\"The refresh token to rotate, read only for the `refresh_token` grant, where a missing value answers `invalid_request`. The response carries the rotated replacement.\""
	ClientID      string "form:\"client_id\" description:\"The client identifier, read together with `client_secret` only when the request has no usable `Authorization: Basic` header; the `client_credentials` handler uses it as the service account identifier and the `authorization_code` grant reads it as the client the code was issued to.\""
	ClientSecret  string "form:\"client_secret\" description:\"The client secret, read together with `client_id`; the registration of `client_credentials` reads it as the service account secret.\""
	Code          string "form:\"code\" description:\"The authorization code to redeem, read only for the `authorization_code` grant.\""
	RedirectURI   string "form:\"redirect_uri\" description:\"The redirect URI of the authorization request, checked against the code record.\""
	CodeVerifier  string "form:\"code_verifier\" description:\"The PKCE code verifier (RFC 7636) whose transform must equal the challenge recorded with the code.\""
	Resource      string "form:\"resource\" description:\"The resource the token is for (RFC 8707); a registered grant answers `invalid_target` when it is not an address within the audience.\""
	SubjectToken  string "form:\"subject_token\" description:\"The identity token to exchange, read only for the token-exchange grant.\""
	SubjectType   string "form:\"subject_token_type\" description:\"The type of `subject_token`: `urn:ietf:params:oauth:token-type:jwt` or `urn:ietf:params:oauth:token-type:id_token`.\""
	RequestedType string "form:\"requested_token_type\" description:\"The requested result type; when given it must be `urn:ietf:params:oauth:token-type:access_token`.\""
	Audience      string "form:\"audience\" description:\"The audience the exchange asks for; a registered grant answers `invalid_target` when it is not an address within the audience.\""
	ActorToken    string "form:\"actor_token\" description:\"Not supported: the token-exchange grant answers `invalid_request` when it is given.\""
	Scope         string "form:\"scope\" description:\"Ignored: the module accepts no scopes.\""
}

// revokeInput is the declaration's input for POST /auth/token/revoke: its only
// read field is the token.
type revokeInput struct {
	Token string `form:"token" description:"The token to revoke: a refresh token, an access token, or any unrecognised string. The response does not reveal which kind it was or whether it existed."`
}

// tokenRequest and revokeRequest publish the media type and the closed field set
// a client may send. Neither is required: an absent or unreadable body is answered
// by the endpoint in its own RFC 6749 §5.2 / RFC 7009 shape.
var (
	tokenRequest = &speedhttp.RequestBody{
		MediaType:   formMediaType,
		Description: "The grant request as a form. `grant_type` is required and selects which of the remaining fields are read.",
	}
	revokeRequest = &speedhttp.RequestBody{
		MediaType:   formMediaType,
		Description: "The revocation request as a form; `token` names the token to revoke.",
	}
)

var challengeHeader = speedhttp.Header{
	Name:        "WWW-Authenticate",
	Description: "The Basic challenge of the client-authentication failure.",
}

// oauthErrorResponse is one RFC 6749 §5.2 answer: a JSON object whose only member
// is error. Its structure is the declaration's, so the entry point checks the body.
func oauthErrorResponse(status int, description string) speedhttp.Response {
	return speedhttp.Response{
		Status:      status,
		Description: description,
		Body: &speedhttp.Body{
			MediaType: "application/json",
			Structure: reflect.TypeFor[AuthnTokenOAuthError](),
		},
	}
}

// invalidClientResponse is the 401 of a client that did not authenticate: the
// RFC 6749 §5.2 body plus the Basic challenge. The handler writes the challenge's
// value.
var invalidClientResponse = func() speedhttp.Response {
	response := oauthErrorResponse(http.StatusUnauthorized, "invalid_client, in the RFC 6749 §5.2 body")
	response.Headers = []speedhttp.Header{challengeHeader}
	return response
}()

var jwksOperation = speedhttp.NewReplyOperation[struct{}](
	"authn.token.jwks",
	http.MethodGet,
	pathJWKS,
	"The public keys that verify the issued tokens",
	"The public halves of the keys loaded at startup, each with its RFC 7638 thumbprint as `kid`, its "+
		"algorithm and `use` of `sig`; no private field is included. The body is fixed for the life of "+
		"the process and holds no secret, so this is the one authn response with a public cache: "+
		"`Cache-Control: public, max-age=300`, the window a key rotation waits out before switching the "+
		"signing key.",
	nil,
	[]speedhttp.Response{
		{
			Status:      http.StatusOK,
			Description: "The JWK set of the startup key set",
			Headers: []speedhttp.Header{{
				Name:        "Cache-Control",
				Description: "The one public cache of the capability: the body holds no secret.",
				Value:       jwksCacheControl,
			}},
			Body: &speedhttp.Body{
				MediaType: jwksContentType,
				Structure: reflect.TypeFor[AuthnTokenJWKS](),
			},
		},
		speedhttp.ProblemResponse(http.StatusServiceUnavailable, "The key set could not be written"),
	},
	speedhttp.Public(),
)

// The handler builds the RFC 6749 §5.2 failures and the 401 challenge; the
// simple form writes problem documents.
var tokenOperation = speedhttp.NewReplyOperation[tokenIssueInput](
	"authn.token.issue",
	http.MethodPost,
	pathIssuance,
	"Exchange a client credential, a refresh token, an authorization code or a subject token for an access token",
	"The RFC 6749 token endpoint. The body is `application/x-www-form-urlencoded` and is capped at 8 "+
		"KiB; a body that is not a form, is over the limit, or omits `grant_type` answers "+
		"`invalid_request`, and a `grant_type` that is neither the built-in `refresh_token` nor a grant a "+
		"module registered (`client_credentials`, `authorization_code`, `urn:ietf:params:oauth:grant-type:token-exchange`) "+
		"answers `unsupported_grant_type`. Client authentication is read from `Authorization: Basic` first "+
		"and from the `client_id` and `client_secret` form fields only when no usable Basic header is "+
		"present; each registered grant receives it and decides whether to require it. A success carries `Cache-Control: no-store` and "+
		"`Pragma: no-cache`; failures carry the RFC 6749 §5.2 body whose only member is `error`, with "+
		"no `error_description`, and are never problem+json.",
	tokenRequest,
	[]speedhttp.Response{
		{
			Status:      http.StatusOK,
			Description: "The access token, a refresh token when one is issued, and the issued token type of a token exchange",
			Headers: []speedhttp.Header{{
				Name:        "Pragma",
				Description: "RFC 6749 §5.1 asks for no-cache, for a client that only understands the older header.",
				Value:       "no-cache",
			}},
			Body: &speedhttp.Body{
				MediaType: "application/json",
				Structure: reflect.TypeFor[AuthnTokenResponse](),
			},
		},
		oauthErrorResponse(http.StatusBadRequest,
			"invalid_request / unsupported_grant_type / invalid_grant / invalid_target"),
		invalidClientResponse,
		oauthErrorResponse(http.StatusServiceUnavailable, "temporarily_unavailable"),
	},
	speedhttp.Public(),
)

// The handler builds the RFC 6749 §5.2 failure; the simple form writes problem
// documents.
var revokeOperation = speedhttp.NewReplyOperation[revokeInput](
	"authn.token.revoke",
	http.MethodPost,
	pathRevoke,
	"Revoke a refresh token",
	"The RFC 7009 revocation endpoint. The body is `application/x-www-form-urlencoded`, capped at 8 "+
		"KiB, and its only read field is `token`. The answer is 200 with an empty body whatever the "+
		"token's state — valid, invalid, unknown, or a body that cannot be read — so a presenter "+
		"cannot use the endpoint to probe whether a token exists. A refresh token revokes the session "+
		"it belongs to, an ordinary access token whose signature holds revokes its `sid`'s session, an "+
		"impersonation token ends its record and leaves the administrator's session alone, and a "+
		"service access token is a no-op. Only a dependency that cannot answer gives 503 "+
		"`temporarily_unavailable`, in the RFC 6749 §5.2 body, rather than reporting a revocation that "+
		"did not happen.",
	revokeRequest,
	[]speedhttp.Response{
		{
			Status:      http.StatusOK,
			Description: "Answered whatever the token's state, with an empty body",
		},
		oauthErrorResponse(http.StatusServiceUnavailable,
			"temporarily_unavailable — the token store could not answer"),
	},
	speedhttp.Public(),
)

var operations = speedhttp.Operations{
	jwksOperation,
	tokenOperation,
	revokeOperation,
}
