package admin

import (
	_ "embed"
	"net/http"

	speedhttp "github.com/vislake/speed/pkg/http"
)

const (
	fragmentTitle   = ModuleName
	fragmentVersion = "1.0.0"

	defaultEndpoint = "api"
)

//go:embed openapi/credential.admin.json
var selfFragment []byte

//go:embed openapi/credential.admin.tenants.json
var tenantFragment []byte

var (
	selfSpec = speedhttp.Spec{
		Endpoint: defaultEndpoint,
		Prefix:   "api",
		Version:  "v1",
		Document: selfFragment,
	}
	tenantSpec = speedhttp.Spec{
		Endpoint: defaultEndpoint,
		Prefix:   "api",
		Version:  "v1",
		Scope:    speedhttp.ScopeTenants,
		Document: tenantFragment,
	}
)

func specOf(g group) speedhttp.Spec {
	if g == tenantGroup {
		return tenantSpec
	}
	return selfSpec
}

const (
	tenantListPath    = "/:tenant/credentials"
	tenantKindsPath   = "/:tenant/credentials/kinds"
	tenantOnePath     = "/:tenant/credentials/:id"
	tenantHoldersPath = "/:tenant/credentials/:id/holders"
	tenantReplacePath = "/:tenant/credentials/:id/secret"
	tenantDisablePath = "/:tenant/credentials/:id/disable"
	tenantEnablePath  = "/:tenant/credentials/:id/enable"

	selfListPath    = "/credentials"
	selfKindsPath   = "/credentials/kinds"
	selfOnePath     = "/credentials/:id"
	selfHoldersPath = "/credentials/:id/holders"
	selfReplacePath = "/credentials/:id/secret"
	selfDisablePath = "/credentials/:id/disable"
	selfEnablePath  = "/credentials/:id/enable"
)

type tenantInput struct {
	Tenant string `path:"tenant" description:"The tenant's name, and the route's policy domain named in the path. The path-tenant layer holds it to the tenant the request resolved to; the platform domain and a name that is not that tenant answer 404 without a body."`
}

type tenantCredentialInput struct {
	Tenant string `path:"tenant" description:"The tenant's name, and the route's policy domain named in the path. The path-tenant layer holds it to the tenant the request resolved to; the platform domain and a name that is not that tenant answer 404 without a body."`
	ID     string `path:"id" description:"The credential's identifier. A credential that does not exist or is not tenant-level answers 404."`
}

type tenantDeleteInput struct {
	Tenant string `path:"tenant" description:"The tenant's name, and the route's policy domain named in the path. The path-tenant layer holds it to the tenant the request resolved to; the platform domain and a name that is not that tenant answer 404 without a body."`
	ID     string `path:"id" description:"The credential's identifier. A credential that does not exist or is not tenant-level answers 404."`
	Force  bool   `query:"force" description:"True deletes the credential even while holders use it. Absent or false refuses with 409 in-use while any holder uses it."`
}

type tenantCreateInput struct {
	_ struct{} `description:"The body of a tenant-level credential's create request."`

	Tenant string `path:"tenant" description:"The tenant's name, and the route's policy domain named in the path. The path-tenant layer holds it to the tenant the request resolved to; the platform domain and a name that is not that tenant answer 404 without a body."`

	Name        string            `json:"name" required:"true" description:"The credential's name, unique among the tenant's credentials. It must not be empty."`
	Description string            `json:"description" description:"The credential's free-text description. Absent means empty."`
	Kind        string            `json:"kind" required:"true" description:"The kind to register, as GET kinds lists it with creatable true."`
	Fields      map[string]string `json:"fields" description:"The credential's original: each field name with its value as a JSON string. A value or signing kind needs at least one; a directory kind takes none."`
}

type tenantReplaceInput struct {
	_ struct{} `description:"The body of a credential's replace request."`

	Tenant string `path:"tenant" description:"The tenant's name, and the route's policy domain named in the path. The path-tenant layer holds it to the tenant the request resolved to; the platform domain and a name that is not that tenant answer 404 without a body."`
	ID     string `path:"id" description:"The credential's identifier. A credential that does not exist or is not tenant-level answers 404."`

	Fields map[string]string `json:"fields" required:"true" description:"The new original: each field name with its value as a JSON string. At least one field is required."`
}

type tenantUpdateInput struct {
	_ struct{} `description:"The body of a tenant-level credential's update request. An absent member is left unchanged."`

	Tenant string `path:"tenant" description:"The tenant's name, and the route's policy domain named in the path. The path-tenant layer holds it to the tenant the request resolved to; the platform domain and a name that is not that tenant answer 404 without a body."`
	ID     string `path:"id" description:"The credential's identifier. A credential that does not exist or is not tenant-level answers 404."`

	Name        *string `json:"name" description:"The new name. Absent leaves it unchanged; it must not be empty."`
	Description *string `json:"description" description:"The new description. Absent leaves it unchanged; an empty string clears it."`
}

type selfCredentialInput struct {
	ID string `path:"id" description:"The credential's identifier. A credential that does not exist or is not the caller's own answers 404."`
}

type selfDeleteInput struct {
	ID    string `path:"id" description:"The credential's identifier. A credential that does not exist or is not the caller's own answers 404."`
	Force bool   `query:"force" description:"True deletes the credential even while holders use it. Absent or false refuses with 409 in-use while any holder uses it."`
}

type selfCreateInput struct {
	_ struct{} `description:"The body of a user's own credential create request."`

	Name        string            `json:"name" required:"true" description:"The credential's name, unique among the caller's own credentials. It must not be empty."`
	Description string            `json:"description" description:"The credential's free-text description. Absent means empty."`
	Kind        string            `json:"kind" required:"true" description:"The kind to register, as GET kinds lists it with creatable true."`
	Fields      map[string]string `json:"fields" description:"The credential's original: each field name with its value as a JSON string. A value or signing kind needs at least one; a directory kind takes none."`
	Unattended  bool              `json:"unattended" description:"Whether the credential may be used while its owner is absent. Absent means false."`
}

type selfReplaceInput struct {
	_ struct{} `description:"The body of a credential's replace request."`

	ID string `path:"id" description:"The credential's identifier. A credential that does not exist or is not the caller's own answers 404."`

	Fields map[string]string `json:"fields" required:"true" description:"The new original: each field name with its value as a JSON string. At least one field is required."`
}

type selfUpdateInput struct {
	_ struct{} `description:"The body of a user's own credential update request. An absent member is left unchanged."`

	ID string `path:"id" description:"The credential's identifier. A credential that does not exist or is not the caller's own answers 404."`

	Name        *string `json:"name" description:"The new name. Absent leaves it unchanged; it must not be empty."`
	Description *string `json:"description" description:"The new description. Absent leaves it unchanged; an empty string clears it."`
	Unattended  *bool   `json:"unattended" description:"Whether the credential may be used while its owner is absent. Absent leaves it unchanged."`
}

type credentialGone = struct{}

func accessFailures(g group, write, named bool, extra ...speedhttp.Response) []speedhttp.Response {
	var forbidden, missing string
	if g == tenantGroup {
		forbidden = "The caller holds no " + string(permissionFor(write)) + " in the tenant's domain"
		missing = "The path tenant is the platform domain or not the tenant the request resolved to (no body)"
	} else {
		forbidden = "The caller is not a user account (user-required)"
		missing = "The caller is not an active member of the tenant (not-found)"
	}
	if write {
		forbidden += ", or has not proved an email address (contact-required)"
		if g == selfGroup {
			forbidden += ", or is impersonating (impersonation-restricted)"
		}
	}
	if named {
		missing += ", or the credential does not exist or lies outside the group's scope (not-found)"
	}
	failures := []speedhttp.Response{
		speedhttp.ProblemResponse(http.StatusUnauthorized, "The request carries no identity"),
		speedhttp.ProblemResponse(http.StatusForbidden, forbidden),
		speedhttp.ProblemResponse(http.StatusNotFound, missing),
	}
	failures = append(failures, extra...)
	return append(failures,
		speedhttp.ProblemResponse(http.StatusNotImplemented, "The assembly lacks a capability the call needs (unsupported)"),
		speedhttp.ProblemResponse(http.StatusBadGateway, "The third party could not be reached or refused (upstream, address-not-allowed)"),
		speedhttp.ProblemResponse(http.StatusServiceUnavailable,
			"A dependency could not answer: the membership, the signup state or the mandatory audit row"),
	)
}

func invalidFailure(description string) speedhttp.Response {
	return speedhttp.ProblemResponseOf(http.StatusBadRequest, description, typePrefix+invalidCode)
}

func conflictFailure(description string) speedhttp.Response {
	return speedhttp.ProblemResponse(http.StatusConflict, description)
}

func okWithBody(status int, description string) speedhttp.Response {
	return speedhttp.Response{Status: status, Description: description, Body: &speedhttp.Body{MediaType: "application/json"}}
}

func noContent(description string) speedhttp.Response {
	return speedhttp.Response{Status: http.StatusNoContent, Description: description}
}

func jsonBody(description, name string) *speedhttp.RequestBody {
	return &speedhttp.RequestBody{MediaType: "application/json", Description: description, Required: true, Name: name}
}

func responsesOf(success speedhttp.Response, failures []speedhttp.Response) []speedhttp.Response {
	return append([]speedhttp.Response{success}, failures...)
}

const (
	listSummary    = "List the credentials of the caller's group"
	listText       = "Lists every credential the group owns, one view each. A view carries no secret and no field value. The list is not paginated."
	kindsSummary   = "List the credential kinds and authorization providers"
	kindsText      = "Lists the kinds the enabled modules declare, each with its storage form, whether the create route may register it, whether its fields are free-form, the fields to give at registration and the fields that may also be given, and the names of the authorization providers the configuration declares."
	getSummary     = "Show one credential"
	getText        = "Shows one credential of the group. A view carries no secret and no field value."
	holdersSummary = "List the holders using a credential"
	holdersText    = "Lists the holders currently using the credential, each as a kind and an identifier."
	createSummary  = "Register a credential"
	createText     = "Registers a credential of a kind the create route may write. The credential's identifier is generated here and written to the mandatory audit row before the core is called; if that row cannot be written nothing is registered and the answer is 503. The answer carries the credential's view, never its fields."
	replaceSummary = "Replace a credential's original"
	replaceText    = "Replaces the original of a value or signing credential with the given fields. A mandatory audit row is written before the core is called; if it cannot be written the original is left as it was and the answer is 503. The answer carries the credential's view, never its fields."
	updateSummary  = "Change a credential's name, description or unattended permission"
	updateText     = "Changes the members the body carries and leaves the others as they are. A mandatory audit row is written before the core is called; if it cannot be written nothing changes and the answer is 503."
	disableSummary = "Stop a credential from being handed out"
	disableText    = "Stops the credential from being handed out. It is idempotent. A mandatory audit row is written before the core is called; if it cannot be written nothing changes and the answer is 503."
	enableSummary  = "Allow a disabled credential to be handed out again"
	enableText     = "Undoes a disable. It is idempotent. A mandatory audit row is written before the core is called; if it cannot be written nothing changes and the answer is 503."
	deleteSummary  = "Delete a credential"
	deleteText     = "Deletes the credential. While holders use it the delete is refused with 409 in-use unless force is true. A mandatory audit row, carrying force, is written before the core is called; if it cannot be written nothing is deleted and the answer is 503."
)

func listOperation[In any](id, path string, g group) speedhttp.Operation[In, credentialListBody] {
	return speedhttp.NewOperation[In, credentialListBody](id, http.MethodGet, path, listSummary, listText, nil,
		responsesOf(okWithBody(http.StatusOK, "The group's credentials"), accessFailures(g, false, false)))
}

func kindsOperation[In any](id, path string, g group) speedhttp.Operation[In, kindListBody] {
	return speedhttp.NewOperation[In, kindListBody](id, http.MethodGet, path, kindsSummary, kindsText, nil,
		responsesOf(okWithBody(http.StatusOK, "The kinds and providers"), accessFailures(g, false, false)))
}

func getOperation[In any](id, path string, g group) speedhttp.Operation[In, CredentialAdminCredentialView] {
	return speedhttp.NewOperation[In, CredentialAdminCredentialView](id, http.MethodGet, path, getSummary, getText, nil,
		responsesOf(okWithBody(http.StatusOK, "The credential"), accessFailures(g, false, true)))
}

func holdersOperation[In any](id, path string, g group) speedhttp.Operation[In, holderListBody] {
	return speedhttp.NewOperation[In, holderListBody](id, http.MethodGet, path, holdersSummary, holdersText, nil,
		responsesOf(okWithBody(http.StatusOK, "The credential's holders"), accessFailures(g, false, true)))
}

func createOperation[In any](id, path string, g group, name string) speedhttp.Operation[In, CredentialAdminCredentialView] {
	return speedhttp.NewOperation[In, CredentialAdminCredentialView](id, http.MethodPost, path, createSummary, createText,
		jsonBody("The credential to register.", name),
		responsesOf(okWithBody(http.StatusCreated, "The credential was registered"), accessFailures(g, true, false,
			invalidFailure("The body is malformed, the name or kind is empty, the kind is unknown or can only be obtained through an authorization, or the fields do not fit the kind"),
			conflictFailure("The name is taken among the group's credentials (name-taken), or the credential quota is reached (quota-exceeded)"))))
}

func replaceOperation[In any](id, path string, g group, name string) speedhttp.Operation[In, CredentialAdminCredentialView] {
	return speedhttp.NewOperation[In, CredentialAdminCredentialView](id, http.MethodPut, path, replaceSummary, replaceText,
		jsonBody("The new original.", name),
		responsesOf(okWithBody(http.StatusOK, "The original was replaced"), accessFailures(g, true, true,
			invalidFailure("The body is malformed, the kind takes no fields or can only be obtained through an authorization, or the fields do not fit the kind"))))
}

func updateOperation[In any](id, path string, g group, name string) speedhttp.Operation[In, CredentialAdminCredentialView] {
	return speedhttp.NewOperation[In, CredentialAdminCredentialView](id, http.MethodPatch, path, updateSummary, updateText,
		jsonBody("The members to change.", name),
		responsesOf(okWithBody(http.StatusOK, "The credential was changed"), accessFailures(g, true, true,
			invalidFailure("The body is malformed or the new name is empty"),
			conflictFailure("The new name is taken among the group's credentials (name-taken)"))))
}

func disableOperation[In any](id, path string, g group) speedhttp.Operation[In, credentialGone] {
	return speedhttp.NewOperation[In, credentialGone](id, http.MethodPost, path, disableSummary, disableText, nil,
		responsesOf(noContent("The credential is disabled"), accessFailures(g, true, true)))
}

func enableOperation[In any](id, path string, g group) speedhttp.Operation[In, credentialGone] {
	return speedhttp.NewOperation[In, credentialGone](id, http.MethodPost, path, enableSummary, enableText, nil,
		responsesOf(noContent("The credential is enabled"), accessFailures(g, true, true)))
}

func deleteOperation[In any](id, path string, g group) speedhttp.Operation[In, credentialGone] {
	return speedhttp.NewOperation[In, credentialGone](id, http.MethodDelete, path, deleteSummary, deleteText, nil,
		responsesOf(noContent("The credential was deleted"), accessFailures(g, true, true,
			invalidFailure("The force parameter is not a boolean"),
			conflictFailure("Holders still use the credential and force is not true (in-use)"))))
}

var (
	tenantListOperation    = listOperation[tenantInput]("credential.admin.tenant.credentials.list", tenantListPath, tenantGroup)
	tenantKindsOperation   = kindsOperation[tenantInput]("credential.admin.tenant.credentials.kinds", tenantKindsPath, tenantGroup)
	tenantGetOperation     = getOperation[tenantCredentialInput]("credential.admin.tenant.credentials.get", tenantOnePath, tenantGroup)
	tenantHoldersOperation = holdersOperation[tenantCredentialInput]("credential.admin.tenant.credentials.holders", tenantHoldersPath, tenantGroup)
	tenantCreateOperation  = createOperation[tenantCreateInput]("credential.admin.tenant.credentials.create", tenantListPath, tenantGroup, "CredentialAdminTenantCreateRequest")
	tenantReplaceOperation = replaceOperation[tenantReplaceInput]("credential.admin.tenant.credentials.replace", tenantReplacePath, tenantGroup, "CredentialAdminReplaceRequest")
	tenantUpdateOperation  = updateOperation[tenantUpdateInput]("credential.admin.tenant.credentials.update", tenantOnePath, tenantGroup, "CredentialAdminTenantUpdateRequest")
	tenantDisableOperation = disableOperation[tenantCredentialInput]("credential.admin.tenant.credentials.disable", tenantDisablePath, tenantGroup)
	tenantEnableOperation  = enableOperation[tenantCredentialInput]("credential.admin.tenant.credentials.enable", tenantEnablePath, tenantGroup)
	tenantDeleteOperation  = deleteOperation[tenantDeleteInput]("credential.admin.tenant.credentials.delete", tenantOnePath, tenantGroup)

	selfListOperation    = listOperation[struct{}]("credential.admin.self.credentials.list", selfListPath, selfGroup)
	selfKindsOperation   = kindsOperation[struct{}]("credential.admin.self.credentials.kinds", selfKindsPath, selfGroup)
	selfGetOperation     = getOperation[selfCredentialInput]("credential.admin.self.credentials.get", selfOnePath, selfGroup)
	selfHoldersOperation = holdersOperation[selfCredentialInput]("credential.admin.self.credentials.holders", selfHoldersPath, selfGroup)
	selfCreateOperation  = createOperation[selfCreateInput]("credential.admin.self.credentials.create", selfListPath, selfGroup, "CredentialAdminSelfCreateRequest")
	selfReplaceOperation = replaceOperation[selfReplaceInput]("credential.admin.self.credentials.replace", selfReplacePath, selfGroup, "CredentialAdminReplaceRequest")
	selfUpdateOperation  = updateOperation[selfUpdateInput]("credential.admin.self.credentials.update", selfOnePath, selfGroup, "CredentialAdminSelfUpdateRequest")
	selfDisableOperation = disableOperation[selfCredentialInput]("credential.admin.self.credentials.disable", selfDisablePath, selfGroup)
	selfEnableOperation  = enableOperation[selfCredentialInput]("credential.admin.self.credentials.enable", selfEnablePath, selfGroup)
	selfDeleteOperation  = deleteOperation[selfDeleteInput]("credential.admin.self.credentials.delete", selfOnePath, selfGroup)
)

var tenantOperations = speedhttp.Operations{
	tenantListOperation,
	tenantKindsOperation,
	tenantGetOperation,
	tenantHoldersOperation,
	tenantCreateOperation,
	tenantReplaceOperation,
	tenantUpdateOperation,
	tenantDisableOperation,
	tenantEnableOperation,
	tenantDeleteOperation,
	tenantAuthBeginOperation,
	tenantAuthCompleteOperation,
	tenantAuthPollOperation,
	tenantAuthGetOperation,
	tenantAuthCancelOperation,
}

var selfOperations = speedhttp.Operations{
	selfListOperation,
	selfKindsOperation,
	selfGetOperation,
	selfHoldersOperation,
	selfCreateOperation,
	selfReplaceOperation,
	selfUpdateOperation,
	selfDisableOperation,
	selfEnableOperation,
	selfDeleteOperation,
	selfAuthBeginOperation,
	selfAuthCompleteOperation,
	selfAuthPollOperation,
	selfAuthGetOperation,
	selfAuthCancelOperation,
}

const (
	tenantAuthBeginPath    = "/:tenant/credentials/authorizations"
	tenantAuthCompletePath = "/:tenant/credentials/authorizations/complete"
	tenantAuthOnePath      = "/:tenant/credentials/authorizations/:auth"
	tenantAuthPollPath     = "/:tenant/credentials/authorizations/:auth/poll"

	selfAuthBeginPath    = "/credentials/authorizations"
	selfAuthCompletePath = "/credentials/authorizations/complete"
	selfAuthOnePath      = "/credentials/authorizations/:auth"
	selfAuthPollPath     = "/credentials/authorizations/:auth/poll"
)

type tenantAuthBeginInput struct {
	_ struct{} `description:"The body of a request that starts an authorization for a tenant-level credential."`

	Tenant string `path:"tenant" description:"The tenant's name, and the route's policy domain named in the path. The path-tenant layer holds it to the tenant the request resolved to; the platform domain and a name that is not that tenant answer 404 without a body."`

	Provider    string   `json:"provider" required:"true" description:"The provider to authorize at, as GET kinds lists it in providers."`
	Flow        string   `json:"flow" required:"true" description:"The authorization flow: code or device."`
	Name        string   `json:"name" description:"The new credential's name, unique among the tenant's credentials. Required unless credential is given."`
	Description string   `json:"description" description:"The new credential's free-text description. Absent means empty."`
	Scopes      []string `json:"scopes" description:"The scopes to ask the provider for. Absent means the provider's configured scopes."`
	Credential  string   `json:"credential" description:"The identifier of a tenant-level credential to authorize again. Absent starts an authorization for a new credential."`
}

type selfAuthBeginInput struct {
	_ struct{} `description:"The body of a request that starts an authorization for one of the caller's own credentials."`

	Provider    string   `json:"provider" required:"true" description:"The provider to authorize at, as GET kinds lists it in providers."`
	Flow        string   `json:"flow" required:"true" description:"The authorization flow: code or device."`
	Name        string   `json:"name" description:"The new credential's name, unique among the caller's own credentials. Required unless credential is given."`
	Description string   `json:"description" description:"The new credential's free-text description. Absent means empty."`
	Scopes      []string `json:"scopes" description:"The scopes to ask the provider for. Absent means the provider's configured scopes."`
	Credential  string   `json:"credential" description:"The identifier of one of the caller's own credentials to authorize again. Absent starts an authorization for a new credential."`
}

type tenantAuthCompleteInput struct {
	_ struct{} `description:"The body of a request that completes a code-flow authorization with what the provider's callback brought back."`

	Tenant string `path:"tenant" description:"The tenant's name, and the route's policy domain named in the path. The path-tenant layer holds it to the tenant the request resolved to; the platform domain and a name that is not that tenant answer 404 without a body."`

	State string `json:"state" required:"true" description:"The state the provider's callback brought back. It must not be empty."`
	Code  string `json:"code" description:"The code the provider's callback brought back. Empty or absent when the user refused at the provider, which fails the authorization as denied."`
}

type selfAuthCompleteInput struct {
	_ struct{} `description:"The body of a request that completes a code-flow authorization with what the provider's callback brought back."`

	State string `json:"state" required:"true" description:"The state the provider's callback brought back. It must not be empty."`
	Code  string `json:"code" description:"The code the provider's callback brought back. Empty or absent when the user refused at the provider, which fails the authorization as denied."`
}

type tenantAuthInput struct {
	Tenant string `path:"tenant" description:"The tenant's name, and the route's policy domain named in the path. The path-tenant layer holds it to the tenant the request resolved to; the platform domain and a name that is not that tenant answer 404 without a body."`
	Auth   string `path:"auth" description:"The authorization session's identifier, which is not a secret. A session that does not exist, has expired or was not started for a tenant-level credential answers 404."`
}

type selfAuthInput struct {
	Auth string `path:"auth" description:"The authorization session's identifier, which is not a secret. A session that does not exist, has expired or was not started by the caller answers 404."`
}

// authFailures is accessFailures for an authorization route, whose 404 also
// covers the object the route names: missing describes it.
func authFailures(g group, write bool, missing string, extra ...speedhttp.Response) []speedhttp.Response {
	failures := accessFailures(g, write, false, extra...)
	for i := range failures {
		if failures[i].Status == http.StatusNotFound {
			failures[i].Description += ", or " + missing + " (not-found)"
		}
	}
	return failures
}

const (
	missingSession         = "the authorization session does not exist, has expired or lies outside the group's scope"
	authorizationConflicts = "another call is completing the authorization (authorization-busy), or the authorization has failed (authorization-failed, with the classified cause in detail when it is known)"
	obtainingConflicts     = ", the name is taken among the group's credentials (name-taken), the credential quota is reached (quota-exceeded), or the authorization reached another third-party account than the credential holds (account-changed)"

	authBeginSummary    = "Start an authorization at a provider"
	authBeginText       = "Starts an authorization that obtains a credential through the user's consent at a provider, or authorizes an existing credential of the group again. A new credential's identifier is generated here and written to the mandatory audit row before the core is called; if that row cannot be written nothing is started and the answer is 503. The answer carries the session's identifier and deadline, with url and state for the code flow, or user_code, verification_url and interval for the device flow. state and url appear in this answer only."
	authCompleteSummary = "Complete a code-flow authorization"
	authCompleteText    = "Completes a code-flow authorization with the state and code the provider's callback brought back; the host's callback page calls it. The session must have been started in the same group by the same owner, or the answer is 404. An empty code records the user's refusal and fails the session as denied. A mandatory audit row is written before the core is called; if it cannot be written nothing changes and the answer is 503. Completing the same session again answers the same credential."
	authPollSummary     = "Ask the provider once whether a device-flow authorization has completed"
	authPollText        = "Asks the provider once whether the user has completed a device-flow authorization. Every call writes a mandatory audit row before the provider is asked; if it cannot be written the provider is not asked and the answer is 503. An authorization that has not completed yet answers 200 with status pending, the interval to wait before the next poll and the session's deadline, and leaves a failed audit row beside the allowed one."
	authGetSummary      = "Show an authorization's progress"
	authGetText         = "Shows an authorization session's status without asking the provider: the credential once it has completed, the classified cause once it has failed. A completed session answers the same until it expires. state and url are always null here."
	authCancelSummary   = "Cancel an authorization in progress"
	authCancelText      = "Cancels an authorization that has not finished; completing or polling it afterwards answers 404. A mandatory audit row is written before the core is called; if it cannot be written nothing changes and the answer is 503."
)

func authBeginOperation[In any](id, path string, g group, name string) speedhttp.Operation[In, CredentialAdminAuthorizationView] {
	return speedhttp.NewOperation[In, CredentialAdminAuthorizationView](id, http.MethodPost, path, authBeginSummary, authBeginText,
		jsonBody("The authorization to start.", name),
		responsesOf(okWithBody(http.StatusCreated, "The authorization was started"), authFailures(g, true,
			"the credential to authorize again does not exist or lies outside the group's scope",
			invalidFailure("The body is malformed, the provider or flow is empty, the flow is neither code nor device, the name is empty for a new credential, or the provider is not declared"),
			conflictFailure("The core refused the authorization: "+authorizationConflicts+obtainingConflicts))))
}

func authCompleteOperation[In any](id, path string, g group) speedhttp.Operation[In, CredentialAdminAuthorizationView] {
	return speedhttp.NewOperation[In, CredentialAdminAuthorizationView](id, http.MethodPost, path, authCompleteSummary, authCompleteText,
		jsonBody("What the provider's callback brought back.", "CredentialAdminAuthorizationCompleteRequest"),
		responsesOf(okWithBody(http.StatusOK, "The authorization has completed; only status and credential carry values"),
			authFailures(g, true, "the state matches no session the group's owner started",
				invalidFailure("The body is malformed or the state is empty"),
				conflictFailure("The core refused the completion: "+authorizationConflicts+obtainingConflicts))))
}

func authPollOperation[In any](id, path string, g group) speedhttp.Operation[In, CredentialAdminAuthorizationView] {
	return speedhttp.NewOperation[In, CredentialAdminAuthorizationView](id, http.MethodPost, path, authPollSummary, authPollText, nil,
		responsesOf(okWithBody(http.StatusOK, "The authorization has completed (status completed, with the credential), or has not completed yet (status pending, with interval)"),
			authFailures(g, true, missingSession,
				invalidFailure("The session identifier is malformed"),
				conflictFailure("The core refused the poll: "+authorizationConflicts+obtainingConflicts))))
}

func authGetOperation[In any](id, path string, g group) speedhttp.Operation[In, CredentialAdminAuthorizationView] {
	return speedhttp.NewOperation[In, CredentialAdminAuthorizationView](id, http.MethodGet, path, authGetSummary, authGetText, nil,
		responsesOf(okWithBody(http.StatusOK, "The authorization session"),
			authFailures(g, false, missingSession,
				invalidFailure("The session identifier is malformed"),
				conflictFailure("The core refused the read: "+authorizationConflicts))))
}

func authCancelOperation[In any](id, path string, g group) speedhttp.Operation[In, credentialGone] {
	return speedhttp.NewOperation[In, credentialGone](id, http.MethodDelete, path, authCancelSummary, authCancelText, nil,
		responsesOf(noContent("The authorization was cancelled"),
			authFailures(g, true, missingSession,
				invalidFailure("The session identifier is malformed"),
				conflictFailure("The core refused the cancellation: "+authorizationConflicts))))
}

var (
	tenantAuthBeginOperation    = authBeginOperation[tenantAuthBeginInput]("credential.admin.tenant.authorizations.begin", tenantAuthBeginPath, tenantGroup, "CredentialAdminTenantAuthorizationBeginRequest")
	tenantAuthCompleteOperation = authCompleteOperation[tenantAuthCompleteInput]("credential.admin.tenant.authorizations.complete", tenantAuthCompletePath, tenantGroup)
	tenantAuthPollOperation     = authPollOperation[tenantAuthInput]("credential.admin.tenant.authorizations.poll", tenantAuthPollPath, tenantGroup)
	tenantAuthGetOperation      = authGetOperation[tenantAuthInput]("credential.admin.tenant.authorizations.get", tenantAuthOnePath, tenantGroup)
	tenantAuthCancelOperation   = authCancelOperation[tenantAuthInput]("credential.admin.tenant.authorizations.cancel", tenantAuthOnePath, tenantGroup)

	selfAuthBeginOperation    = authBeginOperation[selfAuthBeginInput]("credential.admin.self.authorizations.begin", selfAuthBeginPath, selfGroup, "CredentialAdminSelfAuthorizationBeginRequest")
	selfAuthCompleteOperation = authCompleteOperation[selfAuthCompleteInput]("credential.admin.self.authorizations.complete", selfAuthCompletePath, selfGroup)
	selfAuthPollOperation     = authPollOperation[selfAuthInput]("credential.admin.self.authorizations.poll", selfAuthPollPath, selfGroup)
	selfAuthGetOperation      = authGetOperation[selfAuthInput]("credential.admin.self.authorizations.get", selfAuthOnePath, selfGroup)
	selfAuthCancelOperation   = authCancelOperation[selfAuthInput]("credential.admin.self.authorizations.cancel", selfAuthOnePath, selfGroup)
)
