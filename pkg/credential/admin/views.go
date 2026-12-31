package admin

import (
	"time"

	"github.com/vislake/speed/pkg/credential"
)

const (
	viewOwnerTenant = "tenant"
	viewOwnerUser   = "user"
)

// CredentialAdminCredentialView is one credential as the credential routes
// show it. It carries no secret and no field value.
type CredentialAdminCredentialView struct {
	_ struct{} `description:"One credential as the credential routes report it. It never carries the credential's fields or any other secret."`

	// ID is the credential's identifier.
	ID string `json:"id" required:"true" description:"The credential's identifier."`
	// Name is the credential's name, unique within its owner.
	Name string `json:"name" required:"true" description:"The credential's name, unique among the credentials of the same owner."`
	// Description is the credential's free-text description.
	Description string `json:"description" required:"true" description:"The credential's free-text description; empty when it has none."`
	// Owner says whether the tenant or one user owns the credential.
	Owner string `json:"owner" required:"true" enum:"tenant,user" description:"Who owns the credential: tenant for a tenant-level credential, user for a credential of one user."`
	// Kind is the credential's kind.
	Kind string `json:"kind" required:"true" description:"The credential's kind, as GET kinds lists it."`
	// Form is how the credential's kind stores and delivers it.
	Form string `json:"form" required:"true" enum:"value,directory,signing" description:"How the kind stores and delivers the credential: value, directory or signing."`
	// Provider is the provider an authorized credential was obtained from.
	Provider *string `json:"provider" required:"true" nullable:"true" description:"The provider an authorized credential was obtained from. Null for a credential that was not."`
	// State says whether the credential holds a usable original.
	State string `json:"state" required:"true" enum:"empty,valid,invalid" description:"Whether the credential holds a usable original: empty, valid or invalid."`
	// InvalidReason is the classified cause when State is invalid.
	InvalidReason *string `json:"invalid_reason" required:"true" nullable:"true" description:"The classified cause when state is invalid. Null otherwise."`
	// Unavailable is why the credential cannot be handed out now.
	Unavailable *string `json:"unavailable" required:"true" nullable:"true" description:"Why the credential cannot be handed out now: disabled, account-disabled, membership-suspended, kind-missing or provider-missing. Null when it can be."`
	// Account is the third-party account the kind could read.
	Account *string `json:"account" required:"true" nullable:"true" description:"The third-party account the kind could read from the credential. Null when it cannot be read."`
	// ExpiresAt is the deadline of the original.
	ExpiresAt *time.Time `json:"expires_at" required:"true" nullable:"true" description:"The deadline of the original, after which neither renewal nor refresh extends it, as an RFC 3339 instant in UTC. Null when it cannot be read."`
	// Unattended says whether the credential may be used while its owner is absent.
	Unattended bool `json:"unattended" required:"true" description:"Whether the credential may be used while its owner is absent. Always true for a tenant-level credential."`
	// Version is the version of the original.
	Version int64 `json:"version" required:"true" description:"The version of the original; every replacement raises it."`
	// CreatedBy is the account that registered the credential.
	CreatedBy *string `json:"created_by" required:"true" nullable:"true" description:"The account that registered the credential. Null when none was recorded."`
	// CreatedAt is when the credential was created.
	CreatedAt time.Time `json:"created_at" required:"true" description:"When the credential was created, as an RFC 3339 instant in UTC."`
	// UpdatedAt is when the credential was last changed.
	UpdatedAt time.Time `json:"updated_at" required:"true" description:"When the credential was last changed, as an RFC 3339 instant in UTC."`
	// RenewedAt is the last successful renewal or refresh.
	RenewedAt *time.Time `json:"renewed_at" required:"true" nullable:"true" description:"When the credential was last renewed or refreshed successfully, as an RFC 3339 instant in UTC. Null when it never was."`
	// LastError is the classified cause of the last failed renewal or refresh.
	LastError *string `json:"last_error" required:"true" nullable:"true" description:"The classified cause of the last failed renewal or refresh. Null when the last attempt succeeded or none was made."`
}

// CredentialAdminKindView is one credential kind as GET kinds lists it.
type CredentialAdminKindView struct {
	_ struct{} `description:"One credential kind an enabled module declares."`

	// Name is the kind's name.
	Name string `json:"name" required:"true" description:"The kind's name, the value a create request names in kind."`
	// Form is how the kind stores and delivers its credentials.
	Form string `json:"form" required:"true" enum:"value,directory,signing" description:"How the kind stores and delivers its credentials: value, directory or signing."`
	// Creatable says whether a create request may register the kind.
	Creatable bool `json:"creatable" required:"true" description:"Whether the create route may register this kind. False for a kind that can only be obtained through an authorization."`
	// FreeForm says whether the kind's registered fields are arbitrary.
	FreeForm bool `json:"free_form" required:"true" description:"Whether the fields registered for this kind are arbitrary, so that a client lets the user name any field."`
	// Inputs are the fields to give at registration.
	Inputs []string `json:"inputs" required:"true" description:"The fields to give at registration when free_form is false. Empty otherwise."`
	// OptionalInputs are the fields that may also be given at registration.
	OptionalInputs []string `json:"optional_inputs" required:"true" description:"The fields that may also be given at registration, for example a key's passphrase."`
}

// CredentialAdminHolderView is one holder using a credential.
type CredentialAdminHolderView struct {
	_ struct{} `description:"One holder that is using a credential."`

	// Kind is the holder's kind.
	Kind string `json:"kind" required:"true" description:"The holder's kind, chosen by the consumer that registered it."`
	// ID is the holder's identifier within its kind.
	ID string `json:"id" required:"true" description:"The holder's identifier, unique within its kind."`
}

type (
	credentialListBody = struct {
		_ struct{} `description:"The credentials of the caller's group."`

		Credentials []CredentialAdminCredentialView `json:"credentials" required:"true" description:"The credentials the caller's group may see, one view each."`
	}

	holderListBody = struct {
		_ struct{} `description:"The holders using a credential."`

		Holders []CredentialAdminHolderView `json:"holders" required:"true" description:"The holders currently using the credential."`
	}

	kindListBody = struct {
		_ struct{} `description:"The credential kinds and authorization providers this assembly offers."`

		Kinds     []CredentialAdminKindView `json:"kinds" required:"true" description:"The kinds the enabled modules declare."`
		Providers []string                  `json:"providers" required:"true" description:"The names of the authorization providers the configuration declares."`
	}
)

func credentialViewOf(c credential.Credential) CredentialAdminCredentialView {
	view := CredentialAdminCredentialView{
		ID:            c.ID,
		Name:          c.Name,
		Description:   c.Description,
		Owner:         viewOwnerTenant,
		Kind:          c.Kind,
		Form:          string(c.Form),
		Provider:      nullableText(c.Provider),
		State:         string(c.State),
		InvalidReason: nullableText(c.InvalidReason),
		Unavailable:   nullableText(string(c.Unavailable)),
		Account:       nullableText(c.Account),
		ExpiresAt:     utcOrNull(c.ExpiresAt),
		Unattended:    true,
		Version:       c.Version,
		CreatedBy:     nullableText(c.CreatedBy),
		CreatedAt:     c.CreatedAt.UTC(),
		UpdatedAt:     c.UpdatedAt.UTC(),
		RenewedAt:     utcOrNull(c.RenewedAt),
		LastError:     nullableText(c.LastError),
	}
	if c.Owner.User != "" {
		view.Owner = viewOwnerUser
		view.Unattended = c.Unattended
	}
	return view
}

func credentialListOf(credentials []credential.Credential) credentialListBody {
	views := make([]CredentialAdminCredentialView, len(credentials))
	for i, c := range credentials {
		views[i] = credentialViewOf(c)
	}
	return credentialListBody{Credentials: views}
}

func holderListOf(holders []credential.Holder) holderListBody {
	views := make([]CredentialAdminHolderView, len(holders))
	for i, h := range holders {
		views[i] = CredentialAdminHolderView{Kind: h.Kind, ID: h.ID}
	}
	return holderListBody{Holders: views}
}

func kindListOf(kinds []credential.KindInfo, providers []string) kindListBody {
	views := make([]CredentialAdminKindView, len(kinds))
	for i, k := range kinds {
		views[i] = CredentialAdminKindView{
			Name:           k.Name,
			Form:           string(k.Form),
			Creatable:      !k.Auth,
			FreeForm:       k.FreeForm,
			Inputs:         nonNil(k.Inputs),
			OptionalInputs: nonNil(k.OptionalInputs),
		}
	}
	return kindListBody{Kinds: views, Providers: nonNil(providers)}
}

func nullableText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func utcOrNull(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	utc := t.UTC()
	return &utc
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
