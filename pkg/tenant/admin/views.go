package admin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/vislake/speed/pkg/authn"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/tenant"
)

// TenantAdminTenant is one tenant as the management routes show it: the name, the
// kind, the platform marker, the organization profile, the owner account and the
// owner's names, the state, the creation time and, while disabled or deleted, who
// disabled it or when it was deleted. It carries no identifier.
type TenantAdminTenant struct {
	_ struct{} `description:"One tenant as the management routes render it: the name, the kind, the platform marker, the organization profile, the owner account and the owner's names, the state, the creation time and who disabled it or when it was deleted."`

	Name             string `json:"name" required:"true" description:"The name the request surface addresses the tenant by, and the one every view and path uses."`
	Kind             string `json:"kind" required:"true" enum:"business,personal" description:"The tenant's kind: business for an ordinary tenant, personal for the single-person space a host derives for an account. A client branches on this value, never on the name."`
	System           bool   `json:"system" required:"true" description:"True for the platform's own tenant, the one carrying the platform domain. A client hides disabling, deletion and ownership transfer on it and does not branch on the name."`
	DisplayName      string `json:"display_name" required:"true" description:"The organization's display name. Empty when its profile names none; a surface falls back to the name then."`
	Description      string `json:"description" required:"true" description:"The organization's description. Empty when its profile names none."`
	ContactEmail     string `json:"contact_email" required:"true" description:"The organization's contact address. Empty when its profile names none. It is the organization's address, not a login identity."`
	Website          string `json:"website" required:"true" description:"The organization's absolute http or https address. Empty when its profile names none."`
	OwnerAccount     string `json:"owner_account" required:"true" description:"The account that owns the organization, from the roster row's owner column. Empty for a tenant that carries no owner, such as the platform's own tenant. This is a platform-domain detail; no member-facing view carries it."`
	OwnerDisplayName string `json:"owner_display_name" required:"true" description:"The owner's display name, read from the account store. It is not the account identifier. Empty when the owner cannot be resolved, and never an identifier."`
	OwnerUsername    string `json:"owner_username" required:"true" description:"The owner's account username, read from the account store: unique and user-facing, and not the account identifier. Empty when the owner cannot be resolved or the account has none, and never an identifier."`
	Status           string `json:"status" required:"true" enum:"active,disabled,deleted" description:"The tenant's state: active is served, disabled is not and may be served again, deleted is a tombstone that is never served again."`
	// CreatedAt is when the roster recorded the registration. Every row carries
	// one, so the field is always present and a surface needs no fallback.
	CreatedAt time.Time `json:"created_at" required:"true" description:"When the tenant was registered, as an RFC 3339 instant in UTC."`
	// DisabledBy is present only while Status is disabled. The field is left
	// out otherwise, so a source never appears on a row whose state it does not
	// describe.
	DisabledBy string `json:"disabled_by,omitempty" enum:"operator,account" description:"Who disabled the tenant: operator through a status change, or account through the account's own state. Present only while the state is disabled."`
	// DeletedAt is present only while Status is deleted, carrying the roster's
	// deletion time in UTC.
	DeletedAt *time.Time `json:"deleted_at,omitempty" description:"When the tenant was written as deleted, as an RFC 3339 instant in UTC. Present only while the state is deleted."`
}

type tenantView = TenantAdminTenant

func tenantViewOf(t tenant.Tenant, kind tenant.Kind) TenantAdminTenant {
	view := TenantAdminTenant{
		Name:         t.Name,
		Kind:         string(kind),
		System:       t.ID == platformTenantID,
		DisplayName:  t.Profile.DisplayName,
		Description:  t.Profile.Description,
		ContactEmail: t.Profile.ContactEmail,
		Website:      t.Profile.Website,
		OwnerAccount: t.OwnerAccount,
		Status:       t.Status.String(),
		CreatedAt:    t.CreatedAt.UTC(),
	}
	if t.Status.String() == tenant.StatusDisabled.String() {
		view.DisabledBy = t.DisabledBy.String()
	}
	if t.Status == tenant.StatusDeleted && t.DeletedAt != nil {
		deleted := t.DeletedAt.UTC()
		view.DeletedAt = &deleted
	}
	return view
}

// ownerNamesOf resolves the display name and username of every owner account in
// the list, returning one map per field keyed by the row's owner_account value.
// Unparseable and static subjects resolve to empty strings; an account the
// store does not hold resolves to empty strings; any other read failure is a
// 503 logged once.
func (p *product) ownerNamesOf(ctx context.Context, owners []string) (map[string]string, map[string]string, error) {
	displayNames := map[string]string{}
	usernames := map[string]string{}
	if p.accounts == nil {
		return displayNames, usernames, nil
	}
	ids := make([]authn.AccountID, 0, len(owners))
	byID := make(map[authn.AccountID][]string, len(owners))
	for _, owner := range owners {
		if owner == "" {
			continue
		}
		id, err := authn.ParseAccountID(owner)
		if err != nil || id.IsStatic() {
			continue
		}
		if _, seen := byID[id]; !seen {
			ids = append(ids, id)
		}
		byID[id] = append(byID[id], owner)
	}
	if len(ids) == 0 {
		return displayNames, usernames, nil
	}
	identifiers, err := p.accounts.IdentifiersMany(ctx, ids)
	if err != nil {
		p.logger.Error(ModuleName+": the owners' identifiers could not be read, so the usernames are unresolved",
			slog.String("cause", err.Error()))
		return nil, nil, speedhttp.Fault{Status: http.StatusServiceUnavailable}
	}
	for _, id := range ids {
		username := ""
		for _, identifier := range identifiers[id] {
			if identifier.Kind == authn.IdentifierUsername {
				username = identifier.Value
				break
			}
		}
		account, err := p.accounts.Get(ctx, id)
		if err != nil {
			if errors.Is(err, authn.ErrAccountNotFound) {
				continue
			}
			p.logger.Error(ModuleName+": an owner's account could not be read, so the owner is unresolved",
				slog.String("cause", err.Error()))
			return nil, nil, speedhttp.Fault{Status: http.StatusServiceUnavailable}
		}
		for _, owner := range byID[id] {
			displayNames[owner] = account.DisplayName
			usernames[owner] = username
		}
	}
	return displayNames, usernames, nil
}

func (p *product) ownerNames(ctx context.Context, owner string) (string, string, error) {
	displayNames, usernames, err := p.ownerNamesOf(ctx, []string{owner})
	if err != nil {
		return "", "", err
	}
	return displayNames[owner], usernames[owner], nil
}

func (p *product) tenantViewWithOwner(ctx context.Context, t tenant.Tenant, kind tenant.Kind) (tenantView, error) {
	view := tenantViewOf(t, kind)
	displayName, username, err := p.ownerNames(ctx, t.OwnerAccount)
	if err != nil {
		return tenantView{}, err
	}
	view.OwnerDisplayName = displayName
	view.OwnerUsername = username
	return view, nil
}

// tenantViewAfterWrite builds the view of a tenant whose write already landed:
// a failed owner-name read leaves the two names empty and the failure is logged
// rather than answering 503.
func (p *product) tenantViewAfterWrite(ctx context.Context, t tenant.Tenant, kind tenant.Kind) tenantView {
	view := tenantViewOf(t, kind)
	displayName, username, err := p.ownerNames(ctx, t.OwnerAccount)
	if err != nil {
		return view
	}
	view.OwnerDisplayName = displayName
	view.OwnerUsername = username
	return view
}

// TenantTransferView is one owner-transfer request as the requester's
// surfaces show it; the target is named by display name and username, never
// by identifier.
type TenantTransferView struct {
	_ struct{} `description:"One pending or finished owner-transfer request on the organization's own surface."`

	ID                string    `json:"id" required:"true" description:"The request identifier the target and the canonical paths address."`
	TargetDisplayName string    `json:"target_display_name" required:"true" description:"The target account's display name. Empty when the account store does not resolve it."`
	TargetUsername    string    `json:"target_username" required:"true" description:"The target account's username. Empty when the account store does not resolve it."`
	RequestedAt       time.Time `json:"requested_at" required:"true" description:"When the request was made, as an RFC 3339 instant in UTC."`
	ExpiresAt         time.Time `json:"expires_at" required:"true" description:"When the confirmation window closes, as an RFC 3339 instant in UTC."`
	Status            string    `json:"status" required:"true" enum:"pending,confirmed,declined,cancelled,expired" description:"The request's state. Only pending requests can be cancelled or confirmed."`
}

// MyTransferView is one owner-transfer request as the target's account-level
// surface shows it. It names the organization by its name and display name and
// the account the request is from by display name and username; it carries no
// account or tenant identifier.
type MyTransferView struct {
	_ struct{} `description:"One owner-transfer request addressed to the caller."`

	ID                string    `json:"id" required:"true" description:"The request identifier."`
	Tenant            string    `json:"tenant" required:"true" description:"The organization whose ownership the request is about, by its name."`
	TenantDisplayName string    `json:"tenant_display_name" required:"true" description:"The organization's display name. Empty when its profile names none; a surface falls back to the name then."`
	FromDisplayName   string    `json:"from_display_name" required:"true" description:"The display name of the account the request is from: the organization's owner when the request was made. Empty when the account store does not resolve it."`
	FromUsername      string    `json:"from_username" required:"true" description:"The username of the account the request is from. Empty when the account store does not resolve it."`
	RequestedAt       time.Time `json:"requested_at" required:"true" description:"When the request was made, as an RFC 3339 instant in UTC."`
	ExpiresAt         time.Time `json:"expires_at" required:"true" description:"When the confirmation window closes, as an RFC 3339 instant in UTC."`
	Status            string    `json:"status" required:"true" enum:"pending,confirmed,declined,cancelled,expired" description:"The request's state. Only pending requests can be confirmed or declined."`
}

// accountNamesOf reads one account's display name and username for a transfer
// view. An empty, unparsable or static identifier, an unassembled account
// store and an account the store does not hold leave both names empty; a
// failed read answers 503.
func (p *product) accountNamesOf(ctx context.Context, account string) (displayName, username string, err error) {
	if p.accounts == nil || account == "" {
		return "", "", nil
	}
	id, err := authn.ParseAccountID(account)
	if err != nil || id.IsStatic() {
		return "", "", nil
	}
	held, err := p.accounts.Get(ctx, id)
	if err != nil {
		if errors.Is(err, authn.ErrAccountNotFound) {
			return "", "", nil
		}
		p.logger.Error(ModuleName+": an account on an owner-transfer request could not be read, so its names are unresolved",
			slog.String("cause", err.Error()))
		return "", "", speedhttp.Fault{Status: http.StatusServiceUnavailable}
	}
	identifiers, err := p.accounts.IdentifiersMany(ctx, []authn.AccountID{id})
	if err != nil {
		p.logger.Error(ModuleName+": an account's identifiers on an owner-transfer request could not be read, so the username is unresolved",
			slog.String("cause", err.Error()))
		return "", "", speedhttp.Fault{Status: http.StatusServiceUnavailable}
	}
	for _, identifier := range identifiers[id] {
		if identifier.Kind == authn.IdentifierUsername {
			username = identifier.Value
			break
		}
	}
	return held.DisplayName, username, nil
}

func (p *product) transferViewOf(ctx context.Context, request tenant.TransferRequest) (TenantTransferView, error) {
	displayName, username, err := p.accountNamesOf(ctx, request.To)
	if err != nil {
		return TenantTransferView{}, err
	}
	return TenantTransferView{
		ID:                request.ID,
		TargetDisplayName: displayName,
		TargetUsername:    username,
		RequestedAt:       request.RequestedAt.UTC(),
		ExpiresAt:         request.ExpiresAt.UTC(),
		Status:            string(request.Status),
	}, nil
}

func (p *product) myTransferViewOf(ctx context.Context, request tenant.TransferRequest) (MyTransferView, error) {
	name, err := p.nameOf(ctx, request.Tenant)
	if err != nil {
		return MyTransferView{}, err
	}
	displayName, err := p.organizationDisplayNameOf(ctx, request.Tenant)
	if err != nil {
		return MyTransferView{}, err
	}
	fromDisplayName, fromUsername, err := p.accountNamesOf(ctx, request.From)
	if err != nil {
		return MyTransferView{}, err
	}
	return MyTransferView{
		ID:                request.ID,
		Tenant:            name,
		TenantDisplayName: displayName,
		FromDisplayName:   fromDisplayName,
		FromUsername:      fromUsername,
		RequestedAt:       request.RequestedAt.UTC(),
		ExpiresAt:         request.ExpiresAt.UTC(),
		Status:            string(request.Status),
	}, nil
}

// organizationDisplayNameOf reads the organization profile's display name. A
// row the roster does not hold leaves it empty; a failed read answers 503.
func (p *product) organizationDisplayNameOf(ctx context.Context, id tenant.ID) (string, error) {
	held, found, err := p.catalog.Get(ctx, id)
	if err != nil {
		p.logger.Error(ModuleName+": the organization on an owner-transfer request could not be read, so its display name is unresolved",
			slog.String("cause", err.Error()))
		return "", speedhttp.Fault{Status: http.StatusServiceUnavailable}
	}
	if !found {
		return "", nil
	}
	return held.Profile.DisplayName, nil
}
