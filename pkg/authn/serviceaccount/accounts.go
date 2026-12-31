package serviceaccount

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/event"
)

var (
	_ authn.ServiceAccounts  = (*product)(nil)
	_ authn.AccountLifecycle = (*product)(nil)
)

func invalid(what string) error {
	return fmt.Errorf("%w: %s", authn.ErrInvalidArgument, what)
}

func displayName(value string) (string, error) {
	if !utf8.ValidString(value) {
		return "", invalid("the display name is not valid text of at most 100 characters")
	}
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > displayNameMax {
		return "", invalid("the display name is blank after trimming or over 100 characters")
	}
	return trimmed, nil
}

// createWithID creates one service account with the given id.
func (p *product) createWithID(ctx context.Context, id authn.AccountID, tenant, name string) (authn.ServiceAccount, error) {
	if tenant == "" {
		return authn.ServiceAccount{}, invalid("a service account needs a tenant")
	}
	clean, err := displayName(name)
	if err != nil {
		return authn.ServiceAccount{}, err
	}
	account, err := p.accountAdmin.Create(ctx, authn.CreateAccount{
		ID:          id,
		Kind:        authn.KindService,
		DisplayName: clean,
		Via:         authn.ReasonAdmin,
		Membership: &authn.Membership{
			Tenant: tenant,
			Active: true,
			Source: authn.ReasonAdmin,
		},
	})
	if err != nil {
		return authn.ServiceAccount{}, err
	}
	return authn.ServiceAccount{Account: account, Tenant: tenant}, nil
}

func (p *product) CreateServiceAccount(ctx context.Context, tenant, name string) (authn.ServiceAccount, error) {
	id, err := newID()
	if err != nil {
		return authn.ServiceAccount{}, unavailableErr("generating a service account identifier", err)
	}
	return p.createWithID(ctx, authn.AccountID(id), tenant, name)
}

func accountNotFound(err error) bool {
	return errors.Is(err, authn.ErrAccountNotFound) || errors.Is(err, authn.ErrInvalidAccountID)
}

func (p *product) requireServiceAccountRow(ctx context.Context, id authn.AccountID) (authn.Account, error) {
	account, err := p.accounts.Get(ctx, id)
	switch {
	case err == nil:
	case accountNotFound(err):
		return authn.Account{}, fmt.Errorf("%w", authn.ErrAccountNotFound)
	default:
		return authn.Account{}, unavailableErr("reading a service account", err)
	}
	if account.Kind != authn.KindService {
		return authn.Account{}, fmt.Errorf("%w", authn.ErrAccountNotFound)
	}
	return account, nil
}

func (p *product) ServiceAccount(ctx context.Context, id authn.AccountID) (authn.ServiceAccount, error) {
	account, err := p.requireServiceAccountRow(ctx, id)
	if err != nil {
		return authn.ServiceAccount{}, err
	}
	tenants, err := p.memberships.Tenants(ctx, id)
	switch {
	case err == nil:
	case accountNotFound(err):
		return authn.ServiceAccount{}, fmt.Errorf("%w", authn.ErrAccountNotFound)
	default:
		return authn.ServiceAccount{}, unavailableErr("reading a service account's memberships", err)
	}
	if len(tenants) != 1 || tenants[0].Tenant == "" {
		p.logger.Error("authn: "+ModuleName+": a service account does not have exactly one membership",
			slog.String("account", id.String()), slog.Int("memberships", len(tenants)))
		return authn.ServiceAccount{}, fmt.Errorf("%w: the service account %s does not have exactly one membership",
			authn.ErrUnavailable, id.String())
	}
	return authn.ServiceAccount{Account: account, Tenant: tenants[0].Tenant}, nil
}

func (p *product) TenantServiceAccounts(ctx context.Context, tenant string, q authn.ServiceAccountQuery) ([]authn.ServiceAccount, string, error) {
	if tenant == "" {
		return nil, "", nil
	}
	limit := authn.Page{Limit: q.Limit}.EffectiveLimit()
	page := authn.Page{After: q.Cursor, Limit: limit}
	query := authn.MemberQuery{Page: page, Kind: authn.KindService}
	hasMore := false
	var members []authn.Membership
	if limit < authn.MaxPageLimit {
		query.Limit = limit + 1
		read, err := p.memberships.Members(ctx, tenant, query)
		if err != nil {
			return nil, "", unavailableErr("listing a tenant's service accounts", err)
		}
		if len(read) > limit {
			hasMore = true
			read = read[:limit]
		}
		members = read
	} else {
		query.Limit = limit
		read, err := p.memberships.Members(ctx, tenant, query)
		if err != nil {
			return nil, "", unavailableErr("listing a tenant's service accounts", err)
		}
		members = read
		if len(read) == limit {
			probe := query
			probe.Limit = 1
			probe.After = read[limit-1].Account.String()
			beyond, err := p.memberships.Members(ctx, tenant, probe)
			if err != nil {
				return nil, "", unavailableErr("listing a tenant's service accounts", err)
			}
			hasMore = len(beyond) > 0
		}
	}
	out := make([]authn.ServiceAccount, 0, len(members))
	for _, member := range members {
		account, err := p.accounts.Get(ctx, member.Account)
		switch {
		case err == nil:
		case accountNotFound(err):
			continue
		default:
			return nil, "", unavailableErr("reading a service account", err)
		}
		if account.Kind != authn.KindService {
			continue
		}
		out = append(out, authn.ServiceAccount{Account: account, Tenant: tenant})
	}
	if !hasMore || len(members) == 0 {
		return out, "", nil
	}
	return out, members[len(members)-1].Account.String(), nil
}

func checkSecretLabel(label string) error {
	if len(label) > secretLabelMax {
		return invalid("the label is over 100 bytes")
	}
	return nil
}

func (p *product) secretExpiry(expires *time.Time, now time.Time) (*time.Time, error) {
	if expires != nil && !utc(*expires).After(now) {
		return nil, invalid("the expiry is not after the current instant")
	}
	maxTTL := p.settings.secretMaxTTL()
	if maxTTL > 0 {
		if expires == nil {
			return nil, fmt.Errorf("%w", authn.ErrSecretExpiryRequired)
		}
		if utc(*expires).After(now.Add(maxTTL)) {
			return nil, fmt.Errorf("%w", authn.ErrSecretExpiryTooLong)
		}
	}
	if expires == nil {
		return nil, nil
	}
	value := utc(*expires)
	return &value, nil
}

// prepareSecret mints a secret and its row, after checking the inputs. It writes nothing.
func (p *product) prepareSecret(accountID authn.AccountID, issuer authn.AccountID, label string,
	expires *time.Time,
) (secretRow, string, error) {
	if err := checkSecretLabel(label); err != nil {
		return secretRow{}, "", err
	}
	now := p.at()
	until, err := p.secretExpiry(expires, p.now.Now())
	if err != nil {
		return secretRow{}, "", err
	}
	secretID, err := newID()
	if err != nil {
		return secretRow{}, "", unavailableErr("generating a service secret identifier", err)
	}
	plaintext, digest, err := newSecret()
	if err != nil {
		return secretRow{}, "", unavailableErr("generating a service secret", err)
	}
	row := secretRow{
		ID:         secretID,
		AccountID:  accountID.String(),
		SecretHash: digest,
		Label:      label,
		IssuedBy:   issuer.String(),
		CreatedAt:  now,
		ExpiresAt:  until,
	}
	return row, plaintext, nil
}

func (p *product) insertSecret(ctx context.Context, row secretRow) error {
	if err := p.conn(ctx).Create(&row).Error; err != nil {
		return unavailableErr("storing a service secret", err)
	}
	return nil
}

func (p *product) CreateServiceSecret(ctx context.Context, id, issuer authn.AccountID, label string,
	expires *time.Time,
) (string, string, error) {
	if _, err := p.requireServiceAccountRow(ctx, id); err != nil {
		return "", "", err
	}
	row, plaintext, err := p.prepareSecret(id, issuer, label, expires)
	if err != nil {
		return "", "", err
	}
	if err := p.insertSecret(ctx, row); err != nil {
		return "", "", err
	}
	return row.ID, plaintext, nil
}

func (p *product) ListServiceSecrets(ctx context.Context, id authn.AccountID) ([]authn.ServiceSecretInfo, error) {
	if _, err := p.requireServiceAccountRow(ctx, id); err != nil {
		return nil, err
	}
	var rows []secretRow
	if err := p.conn(ctx).Where("account_id = ?", id.String()).Order("created_at, id").Find(&rows).Error; err != nil {
		return nil, unavailableErr("listing a service account's secrets", err)
	}
	out := make([]authn.ServiceSecretInfo, 0, len(rows))
	for _, row := range rows {
		out = append(out, authn.ServiceSecretInfo{
			ID:         row.ID,
			Label:      row.Label,
			IssuedBy:   authn.AccountID(row.IssuedBy),
			CreatedAt:  utc(row.CreatedAt),
			ExpiresAt:  timeOrZero(row.ExpiresAt),
			RevokedAt:  timeOrZero(row.RevokedAt),
			LastUsedAt: timeOrZero(row.LastUsedAt),
		})
	}
	return out, nil
}

func (p *product) RevokeServiceSecret(ctx context.Context, id authn.AccountID, secretID string) error {
	row, found, err := p.secretRowByID(ctx, id, secretID)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w", authn.ErrSecretNotFound)
	}
	if row.RevokedAt == nil {
		res := p.conn(ctx).Exec("UPDATE "+tableSecrets+" SET revoked_at = ? WHERE id = ? AND account_id = ? "+
			"AND revoked_at IS NULL", p.at(), secretID, id.String())
		if res.Error != nil {
			return unavailableErr("revoking a service secret", res.Error)
		}
	}
	if err := p.sessions.RevokeCredential(ctx, secretID, authn.ReasonAdmin); err != nil {
		return fmt.Errorf("%w: %w", authn.ErrCleanupIncomplete, err)
	}
	return nil
}

func (p *product) AccountCreated(context.Context, authn.AccountID) error  { return nil }
func (p *product) AccountDisabled(context.Context, authn.AccountID) error { return nil }
func (p *product) AccountEnabled(context.Context, authn.AccountID) error  { return nil }

func (p *product) AccountDeleted(ctx context.Context, id authn.AccountID) error {
	if err := p.conn(ctx).Exec("DELETE FROM "+tableSecrets+" WHERE account_id = ?", id.String()).Error; err != nil {
		return unavailableErr("deleting an account's service secrets", err)
	}
	return nil
}

func (p *product) onAccountDeleted(ctx context.Context, evt event.Event) error {
	var payload authn.AccountDeleted
	if err := event.DecodePayload(evt.Payload, &payload); err != nil {
		readErr := fmt.Errorf("reading the account.deleted payload: %w", err)
		p.logger.Error("authn: "+ModuleName+": the account.deleted event could not be read",
			slog.String("cause", readErr.Error()))
		return readErr
	}
	if payload.AccountID == "" {
		err := fmt.Errorf("the account.deleted payload names no account")
		p.logger.Error("authn: "+ModuleName+": the account.deleted event could not be read",
			slog.String("cause", err.Error()))
		return err
	}
	if err := p.AccountDeleted(ctx, authn.AccountID(payload.AccountID)); err != nil {
		level := slog.LevelError
		if errors.Is(ctx.Err(), context.Canceled) {
			level = slog.LevelDebug
		}
		p.logger.Log(context.Background(), level, "authn: "+ModuleName+": cleaning up a deleted account's service secrets failed",
			slog.String("account", payload.AccountID), slog.String("cause", err.Error()))
		return err
	}
	return nil
}
