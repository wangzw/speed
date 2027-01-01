package manager

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"

	"golang.org/x/crypto/ssh/agent"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// signingSentinels are the sentinels of package credential. An error a Signer
// answers that wraps one of them reaches the caller unchanged.
var signingSentinels = []error{
	credential.ErrNotFound, credential.ErrInvalidUse, credential.ErrInvalidSpec, credential.ErrNameTaken,
	credential.ErrIDTaken, credential.ErrUnknownKind, credential.ErrNotPermitted, credential.ErrUnavailable,
	credential.ErrInUse,
	credential.ErrQuotaExceeded, credential.ErrAccountChange, credential.ErrUnsupported, credential.ErrPending,
	credential.ErrAuthFailed, credential.ErrUpstream, credential.ErrAddressNotAllowed, credential.ErrUnknownKey,
	credential.ErrRejected, credential.ErrBadParams,
}

// signingTarget is a holder's alias resolved to the signing credential it
// names.
type signingTarget struct {
	tenant string
	holder credential.Holder
	alias  string
	row    credentialRow
}

// signingCall is what one call of a kind's Signer takes.
type signingCall struct {
	signer  credential.Signer
	support credential.Support
	state   map[string][]byte
}

func (m *manager) Keys(ctx context.Context, h credential.Holder, alias string) ([]credential.PublicKey, error) {
	target, err := m.signingResolve(ctx, h, alias)
	if err != nil {
		return nil, err
	}
	call, err := m.signingPrepare(ctx, target)
	if err != nil {
		return nil, err
	}
	keys, err := call.signer.Keys(ctx, call.support, call.state)
	if err != nil {
		return nil, signingSignerError(target, "list the keys", err)
	}
	return keys, nil
}

func (m *manager) Sign(ctx context.Context, h credential.Holder, alias string, r credential.SignRequest) ([]byte, error) {
	target, err := m.signingResolve(ctx, h, alias)
	if err != nil {
		return nil, err
	}
	signature, err := m.signingSign(ctx, target, r)
	m.signingRecord(ctx, target, r, err)
	return signature, err
}

// signingSign is the part of Sign that runs once the alias has resolved to a
// signing credential: it judges whether the credential can sign now and, when
// it can, signs through the kind's Signer. Sign counts and audits what it
// answers.
func (m *manager) signingSign(ctx context.Context, target signingTarget, r credential.SignRequest) ([]byte, error) {
	call, err := m.signingPrepare(ctx, target)
	if err != nil {
		return nil, err
	}
	signature, err := call.signer.Sign(ctx, call.support, call.state, r)
	if err != nil {
		return nil, signingSignerError(target, "sign", err)
	}
	return signature, nil
}

// signingResolve reads the use of alias by h in the tenant of ctx and the
// credential it names. It answers ErrNotFound without a tenant or without such
// a use, ErrUnavailable with the reason deleted when the credential is gone,
// and ErrInvalidUse when the credential is not a signing one.
func (m *manager) signingResolve(ctx context.Context, h credential.Holder, alias string) (signingTarget, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return signingTarget{}, err
	}
	var use useRow
	err = m.db.WithContext(ctx).
		Select("credential_id", "credential_deleted").
		Where("holder_kind = ? AND holder_id = ? AND alias = ?", h.Kind, h.ID, alias).
		Take(&use).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return signingTarget{}, fmt.Errorf("%w: holder %s/%s has no alias %q", credential.ErrNotFound, h.Kind, h.ID, alias)
	case err != nil:
		return signingTarget{}, fmt.Errorf("credential.manager: reading the use of alias %q: %w", alias, err)
	}
	if use.CredentialDeleted {
		return signingTarget{}, signingUnavailable(alias, credential.ReasonDeleted)
	}
	var row credentialRow
	err = m.db.WithContext(ctx).Where("id = ?", use.CredentialID).Take(&row).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return signingTarget{}, signingUnavailable(alias, credential.ReasonDeleted)
	case err != nil:
		return signingTarget{}, fmt.Errorf("credential.manager: reading the credential of alias %q: %w", alias, err)
	}
	if row.Form != string(credential.FormSigning) {
		return signingTarget{}, fmt.Errorf("%w: alias %q names a %s credential, not a signing one",
			credential.ErrInvalidUse, alias, row.Form)
	}
	return signingTarget{tenant: tenantID, holder: h, alias: alias, row: row}, nil
}

// signingPrepare judges whether the credential of target can sign now and
// gathers what its Signer takes. It answers ErrUnavailable, with the reason in
// the text, when the tenant is deleted or disabled, the credential is being
// deleted or the registry reports it unavailable.
func (m *manager) signingPrepare(ctx context.Context, target signingTarget) (signingCall, error) {
	if _, err := m.catalog.Enter(ctx, tenant.ID(target.tenant)); err != nil {
		switch {
		case errors.Is(err, tenant.ErrTenantDeleted):
			return signingCall{}, signingUnavailable(target.alias, credential.ReasonDeleted)
		case errors.Is(err, tenant.ErrTenantDisabled):
			return signingCall{}, signingUnavailable(target.alias, credential.ReasonTenantDisabled)
		default:
			return signingCall{}, fmt.Errorf("credential.manager: entering tenant %q: %w", target.tenant, err)
		}
	}
	if target.row.Deleting {
		return signingCall{}, signingUnavailable(target.alias, credential.ReasonDeleted)
	}
	if u := m.kinds.unavailable(ctx, target.row); u != "" {
		return signingCall{}, signingUnavailable(target.alias, credential.Reason(u))
	}
	kind, ok := m.kinds.lookup(target.row.Kind)
	if !ok || kind.Signer == nil {
		return signingCall{}, fmt.Errorf("credential.manager: credential %s is a signing credential, but kind %q has no signer",
			target.row.ID, target.row.Kind)
	}
	state, err := decodeObject[[]byte](target.row.ID, "fields", target.row.Fields)
	if err != nil {
		return signingCall{}, err
	}
	return signingCall{
		signer:  kind.Signer,
		support: m.kinds.support(ctx, target.row.Kind, target.tenant, target.row.Provider),
		state:   state,
	}, nil
}

func signingUnavailable(alias string, reason credential.Reason) error {
	return fmt.Errorf("%w: alias %q cannot sign: %s", credential.ErrUnavailable, alias, reason)
}

// signingSignerError returns err when it wraps a sentinel and otherwise an
// internal error that wraps nothing.
func signingSignerError(target signingTarget, action string, err error) error {
	if slices.ContainsFunc(signingSentinels, func(s error) bool { return errors.Is(err, s) }) {
		return err
	}
	return fmt.Errorf("credential.manager: kind %q could not %s for credential %s: %s",
		target.row.Kind, action, target.row.ID, err.Error())
}

// signingCheckFlags answers nil for the signature flags of the SSH agent
// protocol a built-in signing kind accepts: none, SSH_AGENT_RSA_SHA2_256 and
// SSH_AGENT_RSA_SHA2_512. Any other value, a combination of the two included,
// answers an error that wraps no sentinel.
func signingCheckFlags(flags uint32) error {
	switch agent.SignatureFlags(flags) {
	case 0, agent.SignatureFlagRsaSha256, agent.SignatureFlagRsaSha512:
		return nil
	}
	return fmt.Errorf("credential.manager: signature flags %#x are not supported", flags)
}

// signingFingerprint returns the fingerprint of a public key in the SSH wire
// format: "SHA256:" and the unpadded standard base64 of the SHA-256 digest of
// blob. It parses nothing, so bytes that are not a key have a fingerprint too;
// for a key it equals ssh.FingerprintSHA256.
func signingFingerprint(blob []byte) string {
	sum := sha256.Sum256(blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}
