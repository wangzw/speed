package authorize

import (
	"net/http"
	"reflect"

	"github.com/vislake/speed/pkg/authn/internal/mount"
	speedhttp "github.com/vislake/speed/pkg/http"
)

const (
	fragmentTitle   = "authn authorize"
	fragmentVersion = "1.0.0"
)

const (
	pathAuthorize = "/auth/authorize"
	pathRequest   = "/auth/authorize/requests/:id"
)

const defaultEndpoint = "account"

// challengeHeader is the header every 401 on this module's routes carries: the
// gateway's challenge when it refuses first, or a handler's own fault.
var challengeHeader = speedhttp.Header{
	Name:        "WWW-Authenticate",
	Description: "The capability's challenge: the Bearer and Cookie schemes, never Basic.",
}

func unauthorized(description string) speedhttp.Response {
	response := speedhttp.ProblemResponse(http.StatusUnauthorized, description)
	response.Headers = []speedhttp.Header{challengeHeader}
	return response
}

// authorizeSpec is the API root this module's fragment and routes hang off; the
// fragment writes the capability's own segment, so a declared path begins below
// this root.
var authorizeSpec = speedhttp.Spec{
	Endpoint: defaultEndpoint,
	Prefix:   "api",
	Version:  "v1",
	Document: authorizeFragment,
}

// authorizePath is the mounted form of the authorize route.
var authorizePath = mountRel(pathAuthorize)

func mountRel(declared string) string {
	rel, err := mount.RelativePath(mount.DefaultBasePath, authorizeSpec.ResolvePath(declared))
	if err != nil {
		panic(diagnosticPrefix + ModuleName + ": " + err.Error())
	}
	return rel
}

// AuthnAuthorizeClient is the client a consent page shows.
type AuthnAuthorizeClient struct {
	_ struct{} `description:"The client an authorization request names, as the consent page shows it."`

	ID            string `json:"id" required:"true" description:"The client identifier the request named."`
	Name          string `json:"name" required:"true" description:"The name the consent page shows."`
	SelfDescribed bool   `json:"self_described" required:"true" description:"Whether the client described itself in a metadata document rather than being registered by the deployment."`
}

// AuthnAuthorizeRequest is the consent page's read of one pending request.
type AuthnAuthorizeRequest struct {
	_ struct{} `description:"A pending authorization request as the consent page reads it."`

	Client       AuthnAuthorizeClient `json:"client" required:"true" description:"The client the request names."`
	RedirectHost string               `json:"redirect_host" required:"true" description:"The host and port of the redirect URI the request will return to."`
	Resource     string               `json:"resource" required:"true" description:"The resource the request named, empty when it named none."`
	Tenants      []string             `json:"tenants" required:"true" description:"The names of the tenants the user is an effective member of, sorted; empty when none or when no resolver is assembled."`
}

// AuthnAuthorizeDecision is the consent page's answer to one pending request.
type AuthnAuthorizeDecision struct {
	_ struct{} `description:"The user's decision on a pending authorization request."`

	Decision string `json:"decision" required:"true" enum:"approve,deny" description:"The decision: approve or deny."`
	Tenant   string `json:"tenant,omitempty" description:"A tenant name to bind the token to; only read with approve."`
}

// AuthnAuthorizeRedirect is the consent page's answer after a decision: the
// complete URL to navigate the browser to.
type AuthnAuthorizeRedirect struct {
	_ struct{} `description:"The URL the consent page navigates the user agent to after a decision."`

	RedirectTo string `json:"redirect_to" required:"true" description:"The client's redirect URI, carrying the code or the error, and the state and iss parameters."`
}

var locationHeader = speedhttp.Header{
	Name:        "Location",
	Description: "The consent page, or the client's redirect URI carrying the outcome.",
}

var authorizeRedirectResponse = speedhttp.Response{
	Status:      http.StatusSeeOther,
	Description: "The user agent is sent to the consent page, or back to the client's redirect URI carrying an error.",
	Headers:     []speedhttp.Header{locationHeader},
}

type authorizeStartInput struct {
	ResponseType        string `query:"response_type" description:"The response type; the module accepts only code."`
	ClientID            string `query:"client_id" description:"The client identifier."`
	RedirectURI         string `query:"redirect_uri" description:"The redirect URI, required; it must be one of the client's."`
	CodeChallenge       string `query:"code_challenge" description:"The PKCE code challenge, 43 base64url characters."`
	CodeChallengeMethod string `query:"code_challenge_method" description:"The PKCE challenge method; the module accepts only S256."`
	State               string `query:"state" description:"An opaque value returned to the client unchanged."`
	Resource            string `query:"resource" description:"The resource the token is for (RFC 8707); it must be an address within the audience."`
	Scope               string `query:"scope" description:"Ignored: the module accepts no scopes."`
}

var authorizeStartOperation = speedhttp.NewReplyOperation[authorizeStartInput](
	"authn.authorize.start",
	http.MethodGet,
	pathAuthorize,
	"Start an authorization request",
	"The authorization endpoint. The client and its redirect URI are resolved first: an unknown client "+
		"lands the user agent on the consent page with `#authn_error=client-unknown`, and a redirect URI "+
		"that is not the client's lands there with `#authn_error=redirect-uri-mismatch`. Neither redirect "+
		"is followed because the redirect URI is not yet verified. Once both hold, a response_type other "+
		"than `code`, a missing PKCE S256 challenge, or a `resource` outside the audience is answered by a "+
		"303 to the client's redirect URI carrying `error`, `state` when the request gave one, and `iss`. "+
		"A `resource` longer than 1024 bytes is refused with `invalid_target` as well. "+
		"A successful request writes a pending request for ten minutes and answers a 303 to the consent "+
		"page with `?request=<id>`. A consent page setting that cannot be read or is outside its domain "+
		"answers a problem document instead.",
	nil,
	[]speedhttp.Response{
		authorizeRedirectResponse,
		speedhttp.ProblemResponse(http.StatusServiceUnavailable,
			"The consent page setting is unusable, so the user agent cannot be landed on it"),
	},
	speedhttp.Public(),
)

type requestInput struct {
	ID string `path:"id" description:"The pending request's identifier, as the authorize endpoint issued it."`
}

var authorizeReadRequestOperation = speedhttp.NewReplyOperation[requestInput](
	"authn.authorize.readRequest",
	http.MethodGet,
	pathRequest,
	"Read a pending authorization request",
	"The consent page's read of a pending request. The caller must be a browser session: a token or "+
		"service identity is answered 403 `browser-session-required`, and the gateway answers an "+
		"impersonating identity 401 because the route is not impersonable. A request that is missing, "+
		"expired or already decided is answered 404 `authorize-request-invalid`. The answer names the "+
		"client, the redirect URI's host, the resource the request named, and the names of the tenants "+
		"the user is an effective member of, sorted; a tenant the resolver cannot name is left out, and an "+
		"assembly with no resolver lists none.",
	nil,
	[]speedhttp.Response{
		{
			Status:      http.StatusOK,
			Description: "The pending request as the consent page shows it",
			Body:        &speedhttp.Body{MediaType: "application/json", Structure: reflect.TypeFor[AuthnAuthorizeRequest]()},
		},
		unauthorized("No usable credential, or the caller is impersonating"),
		speedhttp.ProblemResponseOf(http.StatusForbidden,
			"The caller is not a browser session", typePrefix+mount.CodeBrowserSessionRequired),
		speedhttp.ProblemResponseOf(http.StatusNotFound,
			"The request is missing, expired or decided", typePrefix+mount.CodeAuthorizeRequestInvalid),
		speedhttp.ProblemResponse(http.StatusServiceUnavailable, "A dependency could not answer"),
	},
)

type decideInput struct {
	ID       string `path:"id" description:"The pending request's identifier, as the authorize endpoint issued it."`
	Decision string `json:"decision" required:"true" enum:"approve,deny" description:"The decision: approve or deny."`
	Tenant   string `json:"tenant,omitempty" description:"A tenant name to bind the token to; only read with approve."`
}

var decideRequest = &speedhttp.RequestBody{
	MediaType:   "application/json",
	Description: "The user's decision: approve or deny, and optionally a tenant name to bind the token to.",
	Required:    true,
	Name:        "AuthnAuthorizeDecision",
}

var authorizeDecideOperation = speedhttp.NewReplyOperation[decideInput](
	"authn.authorize.decide",
	http.MethodPost,
	pathRequest,
	"Decide a pending authorization request",
	"The consent page's answer to a pending request. The caller must be a browser session: a token or "+
		"service identity is answered 403 `browser-session-required`, and the gateway answers an "+
		"impersonating identity 401 because the route is not impersonable; the route keeps the cross-origin "+
		"check. A request that is missing, expired or already decided is answered 404 "+
		"`authorize-request-invalid`; concurrent decisions take it once. An approval writes the "+
		"authorization code record and answers the client's redirect URI with `code`; deny answers it with "+
		"`error=access_denied`. Both carry the request's `state` and the issuer. A tenant name that does not "+
		"resolve, a missing directory and a non-membership are one 400 `authorize-tenant-invalid` and leave "+
		"the request in place.",
	decideRequest,
	[]speedhttp.Response{
		{
			Status:      http.StatusOK,
			Description: "The client's redirect URI with the outcome",
			Body:        &speedhttp.Body{MediaType: "application/json", Structure: reflect.TypeFor[AuthnAuthorizeRedirect]()},
		},
		unauthorized("No usable credential, or the caller is impersonating"),
		speedhttp.ProblemResponseOf(http.StatusBadRequest,
			"The body is malformed or the decision is not approve or deny, or the tenant name does not "+
				"resolve, no directory is assembled, or the account is not a member",
			typePrefix+mount.CodeBadRequest),
		speedhttp.ProblemResponseOf(http.StatusForbidden,
			"The caller is not a browser session", typePrefix+mount.CodeBrowserSessionRequired),
		speedhttp.ProblemResponseOf(http.StatusNotFound,
			"The request is missing, expired or decided", typePrefix+mount.CodeAuthorizeRequestInvalid),
		speedhttp.ProblemResponse(http.StatusServiceUnavailable, "A dependency could not answer"),
	},
)

var operations = speedhttp.Operations{
	authorizeStartOperation,
	authorizeReadRequestOperation,
	authorizeDecideOperation,
}
