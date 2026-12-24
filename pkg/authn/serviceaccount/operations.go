package serviceaccount

import (
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/vislake/speed/pkg/authn/internal/mount"
	speedhttp "github.com/vislake/speed/pkg/http"
)

const typePrefix = "urn:speed:authn:"

const (
	pathAccountsFragment = "/auth/service-accounts"
	pathAccountFragment  = pathAccountsFragment + "/:id"
	pathStatusFragment   = pathAccountFragment + "/status"
	pathSecretsFragment  = pathAccountFragment + "/secrets"
	pathSecretFragment   = pathSecretsFragment + "/:secret"

	tenantPathAccountsFragment = "/:tenant/service-accounts"
	tenantPathAccountFragment  = tenantPathAccountsFragment + "/:id"
	tenantPathStatusFragment   = tenantPathAccountFragment + "/status"
	tenantPathSecretsFragment  = tenantPathAccountFragment + "/secrets"
	tenantPathSecretFragment   = tenantPathSecretsFragment + "/:secret"
)

// The query inputs of the list routes.
type (
	serviceAccountListInput struct {
		After string `query:"after" description:"The next_cursor of the previous page, or empty for the first page. The cursor is the identifier of the last account on that page, and the page is read by it rather than by an offset."`
		Limit int    `query:"limit" description:"The page size. Absent or 0 takes the default of 100; a value above 1000 is capped at 1000 rather than refused; a negative or non-integer value is 400."`
	}

	tenantServiceAccountListInput struct {
		Tenant string `path:"tenant" description:"The tenant's name. The path-tenant layer resolves it to the internal identifier before the handler runs and holds it to the tenant the request resolved to; a name no tenant carries is a 404."`
		After  string `query:"after" description:"The next_cursor of the previous page, or empty for the first page. The cursor is the identifier of the last account on that page, and the page is read by it rather than by an offset."`
		Limit  int    `query:"limit" description:"The page size. Absent or 0 takes the default of 100; a value above 1000 is capped at 1000 rather than refused; a negative or non-integer value is 400."`
	}
)

// The request bodies and paths of the platform group. Each body type names its
// merged component.
type (
	AuthnServiceAccountCreate struct {
		_           struct{} `description:"A service account to create."`
		DisplayName string   `json:"display_name" required:"true" description:"The account's display name; at most 100 characters and not used for any decision."`
	}

	AuthnServiceAccountPatch struct {
		_           struct{} `description:"A change to a service account's display name."`
		ID          string   `path:"id" description:"The account's identifier: 1 to 64 bytes from [A-Za-z0-9._-], case-sensitive."`
		DisplayName string   `json:"display_name" required:"true" description:"The account's display name; at most 100 characters and not used for any decision."`
	}

	AuthnServiceAccountStatus struct {
		_      struct{} `description:"A service account's new status."`
		ID     string   `path:"id" description:"The account's identifier: 1 to 64 bytes from [A-Za-z0-9._-], case-sensitive."`
		Status string   `json:"status" required:"true" enum:"active,disabled" description:"active or disabled; the account's secrets authenticate by token exchange or direct presentation only while it is active."`
	}

	AuthnServiceAccountSecretCreate struct {
		_         struct{}   `description:"A service secret to issue: its label and, optionally, its expiry."`
		ID        string     `path:"id" description:"The account's identifier: 1 to 64 bytes from [A-Za-z0-9._-], case-sensitive."`
		Label     string     `json:"label" description:"The label for the issuer's own reference; at most 100 bytes."`
		ExpiresAt *time.Time `json:"expires_at" description:"Absent issues a secret with no expiry; when given it must lie after the current instant and within the configured maximum lifetime."`
	}

	serviceAccountIDInput struct {
		ID string `path:"id" description:"The account's identifier: 1 to 64 bytes from [A-Za-z0-9._-], case-sensitive."`
	}

	serviceAccountSecretInput struct {
		ID     string `path:"id" description:"The account's identifier: 1 to 64 bytes from [A-Za-z0-9._-], case-sensitive."`
		Secret string `path:"secret" description:"The service secret's identifier, not the secret value."`
	}
)

// The request bodies and paths of the tenant group. A body carries the same
// fields and descriptions as its platform counterpart so that both groups name
// one merged component.
type (
	tenantAuthnServiceAccountCreate struct {
		_           struct{} `description:"A service account to create."`
		Tenant      string   `path:"tenant" description:"The tenant's name. The path-tenant layer resolves it to the internal identifier before the handler runs and holds it to the tenant the request resolved to; a name no tenant carries is a 404."`
		DisplayName string   `json:"display_name" required:"true" description:"The account's display name; at most 100 characters and not used for any decision."`
	}

	tenantAuthnServiceAccountPatch struct {
		_           struct{} `description:"A change to a service account's display name."`
		Tenant      string   `path:"tenant" description:"The tenant's name. The path-tenant layer resolves it to the internal identifier before the handler runs and holds it to the tenant the request resolved to; a name no tenant carries is a 404."`
		ID          string   `path:"id" description:"The account's identifier: 1 to 64 bytes from [A-Za-z0-9._-], case-sensitive."`
		DisplayName string   `json:"display_name" required:"true" description:"The account's display name; at most 100 characters and not used for any decision."`
	}

	tenantAuthnServiceAccountStatus struct {
		_      struct{} `description:"A service account's new status."`
		Tenant string   `path:"tenant" description:"The tenant's name. The path-tenant layer resolves it to the internal identifier before the handler runs and holds it to the tenant the request resolved to; a name no tenant carries is a 404."`
		ID     string   `path:"id" description:"The account's identifier: 1 to 64 bytes from [A-Za-z0-9._-], case-sensitive."`
		Status string   `json:"status" required:"true" enum:"active,disabled" description:"active or disabled; the account's secrets authenticate by token exchange or direct presentation only while it is active."`
	}

	tenantAuthnServiceAccountSecretCreate struct {
		_         struct{}   `description:"A service secret to issue: its label and, optionally, its expiry."`
		Tenant    string     `path:"tenant" description:"The tenant's name. The path-tenant layer resolves it to the internal identifier before the handler runs and holds it to the tenant the request resolved to; a name no tenant carries is a 404."`
		ID        string     `path:"id" description:"The account's identifier: 1 to 64 bytes from [A-Za-z0-9._-], case-sensitive."`
		Label     string     `json:"label" description:"The label for the issuer's own reference; at most 100 bytes."`
		ExpiresAt *time.Time `json:"expires_at" description:"Absent issues a secret with no expiry; when given it must lie after the current instant and within the configured maximum lifetime."`
	}

	tenantServiceAccountIDInput struct {
		Tenant string `path:"tenant" description:"The tenant's name. The path-tenant layer resolves it to the internal identifier before the handler runs and holds it to the tenant the request resolved to; a name no tenant carries is a 404."`
		ID     string `path:"id" description:"The account's identifier: 1 to 64 bytes from [A-Za-z0-9._-], case-sensitive."`
	}

	tenantServiceAccountSecretInput struct {
		Tenant string `path:"tenant" description:"The tenant's name. The path-tenant layer resolves it to the internal identifier before the handler runs and holds it to the tenant the request resolved to; a name no tenant carries is a 404."`
		ID     string `path:"id" description:"The account's identifier: 1 to 64 bytes from [A-Za-z0-9._-], case-sensitive."`
		Secret string `path:"secret" description:"The service secret's identifier, not the secret value."`
	}
)

var (
	accountType      = reflect.TypeOf(AuthnServiceAccount{})
	accountPageType  = reflect.TypeOf(AuthnServiceAccountPage{})
	secretListType   = reflect.TypeOf(AuthnServiceAccountSecretList{})
	secretIssuedType = reflect.TypeOf(AuthnServiceAccountSecretIssued{})
)

var challengeHeader = speedhttp.Header{
	Name:        "WWW-Authenticate",
	Description: "The capability's challenge: the Bearer and Cookie schemes, never Basic.",
}

func unauthorized(description string) speedhttp.Response {
	response := speedhttp.ProblemResponse(http.StatusUnauthorized, description)
	response.Headers = []speedhttp.Header{challengeHeader}
	return response
}

func problemResponse(status int, code, description string) speedhttp.Response {
	first, rest := description, ""
	if i := strings.Index(description, "; "); i >= 0 {
		first, rest = description[:i], description[i:]
	}
	return speedhttp.ProblemResponseOf(status, first+" ("+typePrefix+code+")"+rest, typePrefix+code)
}

func jsonResponse(status int, description string, structure reflect.Type) speedhttp.Response {
	return speedhttp.Response{
		Status:      status,
		Description: description,
		Body:        &speedhttp.Body{MediaType: "application/json", Structure: structure},
	}
}

func notFound(description string) speedhttp.Response {
	return speedhttp.Response{Status: http.StatusNotFound, Description: description}
}

func unavailable() speedhttp.Response {
	return problemResponse(http.StatusServiceUnavailable, mount.CodeUnavailable, "A dependency could not answer")
}

func unsupportedMediaType() speedhttp.Response {
	return problemResponse(http.StatusUnsupportedMediaType, mount.CodeUnsupportedMediaType, "The request body is not application/json")
}

func readFailures(notFoundDescription string) []speedhttp.Response {
	failures := []speedhttp.Response{
		problemResponse(http.StatusBadRequest, mount.CodeBadRequest, "The path or page query could not be read"),
		unauthorized("No usable credential"),
		problemResponse(http.StatusForbidden, mount.CodeForbidden, "The caller may not read service accounts"),
	}
	if notFoundDescription != "" {
		failures = append(failures, notFound(notFoundDescription))
	}
	return append(failures, unavailable())
}

func createFailures(forbiddenDescription string) []speedhttp.Response {
	return []speedhttp.Response{
		problemResponse(http.StatusBadRequest, mount.CodeBadRequest, "The body could not be read, or the display name is blank after trimming or over 100 characters"),
		unauthorized("No usable credential"),
		problemResponse(http.StatusForbidden, mount.CodeForbidden, forbiddenDescription+"; the caller has not proved an email address ("+typePrefix+mount.CodeContactRequired+")"),
		problemResponse(http.StatusConflict, mount.CodeConflict, "An account with the generated identifier already exists"),
		unsupportedMediaType(),
		unavailable(),
	}
}

func patchFailures(forbiddenDescription string) []speedhttp.Response {
	return []speedhttp.Response{
		problemResponse(http.StatusBadRequest, mount.CodeBadRequest, "The body could not be read, or the display name is blank after trimming or over 100 characters"),
		unauthorized("No usable credential"),
		problemResponse(http.StatusForbidden, mount.CodeForbidden, forbiddenDescription+"; the caller has not proved an email address ("+typePrefix+mount.CodeContactRequired+")"),
		notFound("No such service account"),
		unsupportedMediaType(),
		unavailable(),
	}
}

func deleteFailures(forbiddenDescription string) []speedhttp.Response {
	return []speedhttp.Response{
		problemResponse(http.StatusBadRequest, mount.CodeBadRequest, "The account identifier is invalid"),
		unauthorized("No usable credential, or a step-up is required"),
		problemResponse(http.StatusForbidden, mount.CodeForbidden, forbiddenDescription+"; the caller has not proved an email address ("+typePrefix+mount.CodeContactRequired+")"),
		notFound("No such service account"),
		unavailable(),
	}
}

func statusFailures(forbiddenDescription string) []speedhttp.Response {
	return []speedhttp.Response{
		problemResponse(http.StatusBadRequest, mount.CodeBadRequest, "The body could not be read, or names no known status"),
		unauthorized("No usable credential, or a step-up is required"),
		problemResponse(http.StatusForbidden, mount.CodeForbidden, forbiddenDescription+"; the caller has not proved an email address ("+typePrefix+mount.CodeContactRequired+")"),
		notFound("No such service account"),
		unsupportedMediaType(),
		unavailable(),
	}
}

func secretListFailures() []speedhttp.Response {
	return []speedhttp.Response{
		problemResponse(http.StatusBadRequest, mount.CodeBadRequest, "The account identifier is invalid"),
		unauthorized("No usable credential"),
		problemResponse(http.StatusForbidden, mount.CodeForbidden, "The caller may not read service secrets"),
		notFound("No such service account"),
		unavailable(),
	}
}

func secretIssueFailures(forbiddenDescription string) []speedhttp.Response {
	return []speedhttp.Response{
		problemResponse(http.StatusBadRequest, mount.CodeBadRequest,
			"The body could not be read, the label is over 100 bytes or expires_at is not after the current instant; "+
				"a maximum lifetime is configured and no expiry was given ("+typePrefix+mount.CodeSecretExpiryRequired+"); "+
				"the expiry lies beyond the maximum lifetime ("+typePrefix+mount.CodeSecretExpiryTooLong+")"),
		unauthorized("No usable credential, or a step-up is required"),
		problemResponse(http.StatusForbidden, mount.CodeForbidden,
			forbiddenDescription+"; the caller has not proved an email address ("+typePrefix+mount.CodeContactRequired+"); "+
				"the caller is impersonating ("+typePrefix+mount.CodeImpersonationRestricted+"); "+
				"the issuer does not cover the target's permissions or no policy is assembled ("+typePrefix+mount.CodeSecretEscalation+")"),
		notFound("No such service account"),
		unsupportedMediaType(),
		unavailable(),
	}
}

func secretRevokeFailures(forbiddenDescription string) []speedhttp.Response {
	return []speedhttp.Response{
		problemResponse(http.StatusBadRequest, mount.CodeBadRequest, "The account or secret identifier is invalid"),
		unauthorized("No usable credential, or a step-up is required"),
		problemResponse(http.StatusForbidden, mount.CodeForbidden,
			forbiddenDescription+"; the caller has not proved an email address ("+typePrefix+mount.CodeContactRequired+"); "+
				"the caller is impersonating ("+typePrefix+mount.CodeImpersonationRestricted+")"),
		notFound("No such service account or secret"),
		unavailable(),
	}
}

// Platform-group operations: the routes under /api/v1/system/auth.

var platformAccountListOperation = speedhttp.NewOperation[serviceAccountListInput, AuthnServiceAccountPage](
	"authn.serviceaccount.accounts.list",
	http.MethodGet,
	pathAccountsFragment,
	"List the system tenant's service accounts, one page at a time",
	"Lists one page of the system tenant's service accounts in ascending account-identifier order, disabled accounts "+
		"included and tombstones excluded. The cursor is the account identifier of the last entry on the previous page. "+
		"Requires account.read in the platform domain.",
	nil,
	append(readFailures(""), jsonResponse(http.StatusOK, "The page of service accounts and the next cursor", accountPageType)),
)

var platformAccountCreateOperation = speedhttp.NewOperation[AuthnServiceAccountCreate, AuthnServiceAccount](
	"authn.serviceaccount.accounts.create",
	http.MethodPost,
	pathAccountsFragment,
	"Create a service account in the system tenant",
	"Creates an enabled service account in the system tenant and writes its membership in the same transaction. The "+
		"mandatory audit row lands before the account is created. Requires client.manage in the platform domain; a "+
		"blank display name is 400 bad-request.",
	&speedhttp.RequestBody{
		MediaType:   "application/json",
		Description: "The service account to create: its display name.",
		Required:    true,
		Name:        "AuthnServiceAccountCreate",
	},
	append(createFailures("The caller may not create service accounts"), jsonResponse(http.StatusCreated, "The created service account", accountType)),
)

var platformAccountGetOperation = speedhttp.NewReplyOperation[serviceAccountIDInput](
	"authn.serviceaccount.accounts.get",
	http.MethodGet,
	pathAccountFragment,
	"Read one of the system tenant's service accounts",
	"Reads one service account of the system tenant by its identifier. An account that does not exist, is deleted, "+
		"is not a service account or belongs to another tenant is an empty 404. Requires account.read in the platform domain.",
	nil,
	append(readFailures("No such service account"), jsonResponse(http.StatusOK, "The service account", accountType)),
)

var platformAccountPatchOperation = speedhttp.NewReplyOperation[AuthnServiceAccountPatch](
	"authn.serviceaccount.accounts.patch",
	http.MethodPatch,
	pathAccountFragment,
	"Change a service account's display name",
	"Changes only the display name of one service account of the system tenant; a blank display name is 400 bad-request "+
		"and leaves the stored name unchanged. Requires client.manage in the platform domain; the mandatory audit row "+
		"lands before the write.",
	&speedhttp.RequestBody{
		MediaType:   "application/json",
		Description: "The display name to write.",
		Required:    true,
		Name:        "AuthnServiceAccountPatch",
	},
	append(patchFailures("The caller may not change a service account"), jsonResponse(http.StatusOK, "The updated service account", accountType)),
)

var platformAccountDeleteOperation = speedhttp.NewReplyOperation[serviceAccountIDInput](
	"authn.serviceaccount.accounts.delete",
	http.MethodDelete,
	pathAccountFragment,
	"Delete a service account of the system tenant",
	"Deletes one service account of the system tenant through the account store. Requires client.manage, a fresh local "+
		"multi-factor authentication and a mandatory audit row written before the action.",
	nil,
	append(deleteFailures("The caller may not delete a service account"), speedhttp.Response{Status: http.StatusNoContent, Description: "The service account was deleted"}),
)

var platformAccountStatusOperation = speedhttp.NewReplyOperation[AuthnServiceAccountStatus](
	"authn.serviceaccount.accounts.status",
	http.MethodPost,
	pathStatusFragment,
	"Change a service account's status",
	"Enables or disables one service account of the system tenant; status is active or disabled. Requires client.manage "+
		"and a fresh local multi-factor authentication; the mandatory audit row lands before the write.",
	&speedhttp.RequestBody{
		MediaType:   "application/json",
		Description: "The status to set. Only active and disabled are accepted.",
		Required:    true,
		Name:        "AuthnServiceAccountStatus",
	},
	append(statusFailures("The caller may not change the service account's status"), jsonResponse(http.StatusOK, "The service account at its new status", accountType)),
)

var platformSecretListOperation = speedhttp.NewReplyOperation[serviceAccountIDInput](
	"authn.serviceaccount.accounts.secrets.list",
	http.MethodGet,
	pathSecretsFragment,
	"List a service account's secrets",
	"Lists the service secrets of one service account of the system tenant. The secret value itself is "+
		"never returned; issued_by_name and issued_by_username are absent when the secret has no issuer. Requires "+
		"account.read in the platform domain.",
	nil,
	append(secretListFailures(), jsonResponse(http.StatusOK, "The account's service secrets", secretListType)),
)

var platformSecretCreateOperation = speedhttp.NewReplyOperation[AuthnServiceAccountSecretCreate](
	"authn.serviceaccount.accounts.secrets.create",
	http.MethodPost,
	pathSecretsFragment,
	"Issue a service secret for a service account",
	"Issues a service secret for one service account of the system tenant. The plaintext is returned in this answer only. "+
		"Requires client.manage, a fresh local multi-factor authentication, and that the issuer's permissions cover the "+
		"target's; a missing policy refuses issuance. The mandatory audit row lands before the secret is issued.",
	&speedhttp.RequestBody{
		MediaType:   "application/json",
		Description: "The secret to issue: an optional label and an optional expiry.",
		Required:    true,
		Name:        "AuthnServiceAccountSecretCreate",
	},
	append(secretIssueFailures("The caller may not issue a secret"), jsonResponse(http.StatusCreated, "The issued secret and its one-time value", secretIssuedType)),
)

var platformSecretRevokeOperation = speedhttp.NewReplyOperation[serviceAccountSecretInput](
	"authn.serviceaccount.accounts.secrets.revoke",
	http.MethodDelete,
	pathSecretFragment,
	"Revoke a service account's secret",
	"Revokes the service secret named by its identifier, not by the secret value, and revokes the secret's sessions. "+
		"Requires client.manage, a fresh local multi-factor authentication and a mandatory audit row written before the action.",
	nil,
	append(secretRevokeFailures("The caller may not revoke a secret"), speedhttp.Response{Status: http.StatusNoContent, Description: "The secret was revoked"}),
)

// Tenant-group operations: the routes under /api/v1/tenants/:tenant.

var tenantAccountListOperation = speedhttp.NewOperation[tenantServiceAccountListInput, AuthnServiceAccountPage](
	"authn.serviceaccount.tenant.accounts.list",
	http.MethodGet,
	tenantPathAccountsFragment,
	"List a tenant's service accounts, one page at a time",
	"Lists one page of the path tenant's service accounts in ascending account-identifier order, disabled accounts "+
		"included and tombstones excluded. A path tenant equal to the system tenant is 404. Requires tenant.client.manage "+
		"in the path tenant's domain.",
	nil,
	append(readFailures("No such tenant"), jsonResponse(http.StatusOK, "The page of service accounts and the next cursor", accountPageType)),
)

var tenantAccountCreateOperation = speedhttp.NewOperation[tenantAuthnServiceAccountCreate, AuthnServiceAccount](
	"authn.serviceaccount.tenant.accounts.create",
	http.MethodPost,
	tenantPathAccountsFragment,
	"Create a service account in a tenant",
	"Creates an enabled service account in the path tenant and writes its membership in the same transaction. A path "+
		"tenant equal to the system tenant is 404. The mandatory audit row lands before the account is created. Requires "+
		"tenant.client.manage in the path tenant's domain; a blank display name is 400 bad-request.",
	&speedhttp.RequestBody{
		MediaType:   "application/json",
		Description: "The service account to create: its display name.",
		Required:    true,
		Name:        "AuthnServiceAccountCreate",
	},
	append(createFailures("The caller may not create service accounts in this tenant"), notFound("No such tenant"), jsonResponse(http.StatusCreated, "The created service account", accountType)),
)

var tenantAccountGetOperation = speedhttp.NewReplyOperation[tenantServiceAccountIDInput](
	"authn.serviceaccount.tenant.accounts.get",
	http.MethodGet,
	tenantPathAccountFragment,
	"Read one of a tenant's service accounts",
	"Reads one service account of the path tenant by its identifier. An account that does not exist, is deleted, is "+
		"not a service account or belongs to another tenant is an empty 404. A path tenant equal to the system tenant is "+
		"404. Requires tenant.client.manage in the path tenant's domain.",
	nil,
	append(readFailures("No such service account"), jsonResponse(http.StatusOK, "The service account", accountType)),
)

var tenantAccountPatchOperation = speedhttp.NewReplyOperation[tenantAuthnServiceAccountPatch](
	"authn.serviceaccount.tenant.accounts.patch",
	http.MethodPatch,
	tenantPathAccountFragment,
	"Change a service account's display name in a tenant",
	"Changes only the display name of one service account of the path tenant; a blank display name is 400 bad-request "+
		"and leaves the stored name unchanged. A path tenant equal to the system tenant is 404. Requires "+
		"tenant.client.manage in the path tenant's domain; the mandatory audit row lands before the write.",
	&speedhttp.RequestBody{
		MediaType:   "application/json",
		Description: "The display name to write.",
		Required:    true,
		Name:        "AuthnServiceAccountPatch",
	},
	append(patchFailures("The caller may not change a service account in this tenant"), jsonResponse(http.StatusOK, "The updated service account", accountType)),
)

var tenantAccountDeleteOperation = speedhttp.NewReplyOperation[tenantServiceAccountIDInput](
	"authn.serviceaccount.tenant.accounts.delete",
	http.MethodDelete,
	tenantPathAccountFragment,
	"Delete a service account of a tenant",
	"Deletes one service account of the path tenant through the account store. A path tenant equal to the system tenant "+
		"is 404. Requires tenant.client.manage, a fresh local multi-factor authentication and a mandatory audit row "+
		"written before the action.",
	nil,
	append(deleteFailures("The caller may not delete a service account in this tenant"), speedhttp.Response{Status: http.StatusNoContent, Description: "The service account was deleted"}),
)

var tenantAccountStatusOperation = speedhttp.NewReplyOperation[tenantAuthnServiceAccountStatus](
	"authn.serviceaccount.tenant.accounts.status",
	http.MethodPost,
	tenantPathStatusFragment,
	"Change a service account's status in a tenant",
	"Enables or disables one service account of the path tenant; status is active or disabled. A path tenant equal to "+
		"the system tenant is 404. Requires tenant.client.manage and a fresh local multi-factor authentication; the "+
		"mandatory audit row lands before the write.",
	&speedhttp.RequestBody{
		MediaType:   "application/json",
		Description: "The status to set. Only active and disabled are accepted.",
		Required:    true,
		Name:        "AuthnServiceAccountStatus",
	},
	append(statusFailures("The caller may not change the service account's status in this tenant"), jsonResponse(http.StatusOK, "The service account at its new status", accountType)),
)

var tenantSecretListOperation = speedhttp.NewReplyOperation[tenantServiceAccountIDInput](
	"authn.serviceaccount.tenant.accounts.secrets.list",
	http.MethodGet,
	tenantPathSecretsFragment,
	"List a service account's secrets in a tenant",
	"Lists the service secrets of one service account of the path tenant. The secret value itself is "+
		"never returned; issued_by_name and issued_by_username are absent when the secret has no issuer. A path tenant "+
		"equal to the system tenant is 404. Requires tenant.client.manage in the path tenant's domain.",
	nil,
	append(secretListFailures(), jsonResponse(http.StatusOK, "The account's service secrets", secretListType)),
)

var tenantSecretCreateOperation = speedhttp.NewReplyOperation[tenantAuthnServiceAccountSecretCreate](
	"authn.serviceaccount.tenant.accounts.secrets.create",
	http.MethodPost,
	tenantPathSecretsFragment,
	"Issue a service secret for a service account in a tenant",
	"Issues a service secret for one service account of the path tenant. The plaintext is returned in this answer only. "+
		"A path tenant equal to the system tenant is 404. Requires tenant.client.manage, a fresh local multi-factor "+
		"authentication, and that the issuer's permissions cover the target's; a missing policy refuses issuance. The "+
		"mandatory audit row lands before the secret is issued.",
	&speedhttp.RequestBody{
		MediaType:   "application/json",
		Description: "The secret to issue: an optional label and an optional expiry.",
		Required:    true,
		Name:        "AuthnServiceAccountSecretCreate",
	},
	append(secretIssueFailures("The caller may not issue a secret in this tenant"), jsonResponse(http.StatusCreated, "The issued secret and its one-time value", secretIssuedType)),
)

var tenantSecretRevokeOperation = speedhttp.NewReplyOperation[tenantServiceAccountSecretInput](
	"authn.serviceaccount.tenant.accounts.secrets.revoke",
	http.MethodDelete,
	tenantPathSecretFragment,
	"Revoke a service account's secret in a tenant",
	"Revokes the service secret named by its identifier, not by the secret value, and revokes the secret's sessions. A "+
		"path tenant equal to the system tenant is 404. Requires tenant.client.manage, a fresh local multi-factor "+
		"authentication and a mandatory audit row written before the action.",
	nil,
	append(secretRevokeFailures("The caller may not revoke a secret in this tenant"), speedhttp.Response{Status: http.StatusNoContent, Description: "The secret was revoked"}),
)

var platformOperations = speedhttp.Operations{
	platformAccountListOperation,
	platformAccountCreateOperation,
	platformAccountGetOperation,
	platformAccountPatchOperation,
	platformAccountDeleteOperation,
	platformAccountStatusOperation,
	platformSecretListOperation,
	platformSecretCreateOperation,
	platformSecretRevokeOperation,
}

var tenantOperations = speedhttp.Operations{
	tenantAccountListOperation,
	tenantAccountCreateOperation,
	tenantAccountGetOperation,
	tenantAccountPatchOperation,
	tenantAccountDeleteOperation,
	tenantAccountStatusOperation,
	tenantSecretListOperation,
	tenantSecretCreateOperation,
	tenantSecretRevokeOperation,
}
