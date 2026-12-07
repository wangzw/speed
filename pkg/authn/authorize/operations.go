package authorize

import (
	"net/http"

	"github.com/vislake/speed/pkg/authn/internal/mount"
	speedhttp "github.com/vislake/speed/pkg/http"
)

const (
	fragmentTitle   = "authn authorize"
	fragmentVersion = "1.0.0"
)

const (
	pathAuthorize = "/auth/authorize"
)

const defaultEndpoint = "account"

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

var operations = speedhttp.Operations{
	authorizeStartOperation,
}
