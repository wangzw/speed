package manager

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
)

// The longest name, description and given ID of a credential. The name and the
// description count characters, the ID bytes.
const (
	credentialMaxNameLength        = 128
	credentialMaxDescriptionLength = 1024
	credentialMaxIDLength          = 128
)

// credentialSentinels are the sentinels of the root package; an error that
// wraps one of them is passed to the caller as it is.
var credentialSentinels = []error{
	credential.ErrNotFound, credential.ErrInvalidUse, credential.ErrInvalidSpec, credential.ErrNameTaken,
	credential.ErrIDTaken, credential.ErrUnknownKind, credential.ErrNotPermitted, credential.ErrUnavailable,
	credential.ErrInUse,
	credential.ErrQuotaExceeded, credential.ErrAccountChange, credential.ErrUnsupported, credential.ErrPending,
	credential.ErrAuthFailed, credential.ErrUpstream, credential.ErrAddressNotAllowed, credential.ErrUnknownKey,
	credential.ErrRejected, credential.ErrBadParams,
}

// credentialWrapsSentinel reports whether err wraps a sentinel of the root
// package.
func credentialWrapsSentinel(err error) bool {
	return slices.ContainsFunc(credentialSentinels, func(s error) bool { return errors.Is(err, s) })
}

// credentialReadRow reads the credential row of tenant and id in tx, locking
// it where the dialect does when lock is set. A row being deleted is returned
// like any other. A missing row answers an error wrapping
// credential.ErrNotFound.
func (m *manager) credentialReadRow(tx *gorm.DB, tenant, id string, lock bool) (credentialRow, error) {
	query := `SELECT * FROM ` + credentialsTable + ` WHERE tenant_id = ? AND id = ?`
	if lock {
		query += m.stmts.Lock
	}
	var row credentialRow
	result := tx.Raw(query, tenant, id).Scan(&row)
	if result.Error != nil {
		return credentialRow{}, fmt.Errorf("credential %s: reading the row: %w", id, result.Error)
	}
	if result.RowsAffected == 0 {
		return credentialRow{}, fmt.Errorf("%w: credential %s", credential.ErrNotFound, id)
	}
	return row, nil
}

// credentialView is the caller-facing form of row with the reason it cannot
// be handed out now.
func (m *manager) credentialView(ctx context.Context, row credentialRow) credential.Credential {
	return row.view(m.kinds.unavailable(ctx, row))
}

// credentialCheckName answers an error wrapping credential.ErrInvalidSpec
// unless name is one to credentialMaxNameLength characters.
func credentialCheckName(name string) error {
	if name == "" || utf8.RuneCountInString(name) > credentialMaxNameLength {
		return fmt.Errorf("%w: a name is 1 to %d characters", credential.ErrInvalidSpec, credentialMaxNameLength)
	}
	return nil
}

// credentialCheckDescription answers an error wrapping
// credential.ErrInvalidSpec when description is longer than
// credentialMaxDescriptionLength characters.
func credentialCheckDescription(description string) error {
	if utf8.RuneCountInString(description) > credentialMaxDescriptionLength {
		return fmt.Errorf("%w: a description is at most %d characters", credential.ErrInvalidSpec,
			credentialMaxDescriptionLength)
	}
	return nil
}

// credentialValidID reports whether id can be a given credential ID: one
// path element of 1 to credentialMaxIDLength ASCII letters, digits, '-', '_'
// and '.', not starting with a dot.
func credentialValidID(id string) bool {
	if id == "" || len(id) > credentialMaxIDLength || id[0] == '.' {
		return false
	}
	for i := range len(id) {
		c := id[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
		default:
			return false
		}
	}
	return true
}

// credentialCheckOriginal checks fields as the original of a value or signing
// credential of kind owned by owner in tenant. A kind that is not free-form
// takes each of its inputs and may take its optional inputs; a free-form kind
// takes any non-empty set. A signing kind's Signer.Check then judges the
// fields: an error of it that wraps a sentinel is returned as it is, any other
// is wrapped in credential.ErrInvalidSpec. The other refusals wrap
// credential.ErrInvalidSpec. No error carries a field's value.
func (m *manager) credentialCheckOriginal(ctx context.Context, kind credential.Kind, tenant string,
	owner credential.Owner, fields map[string][]byte,
) error {
	if kind.FreeForm {
		if len(fields) == 0 {
			return fmt.Errorf("%w: kind %s needs at least one field", credential.ErrInvalidSpec, kind.Name)
		}
	} else {
		for _, input := range kind.Inputs {
			if _, given := fields[input]; !given {
				return fmt.Errorf("%w: kind %s needs the field %q", credential.ErrInvalidSpec, kind.Name, input)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(fields)) {
			if !slices.Contains(kind.Inputs, name) && !slices.Contains(kind.OptionalInputs, name) {
				return fmt.Errorf("%w: kind %s declares no field %q", credential.ErrInvalidSpec, kind.Name, name)
			}
		}
	}
	if kind.Form != credential.FormSigning || kind.Signer == nil {
		return nil
	}
	err := kind.Signer.Check(ctx, m.kinds.support(ctx, kind.Name, tenant, ""), owner, fields)
	switch {
	case err == nil:
		return nil
	case credentialWrapsSentinel(err):
		return err
	default:
		return fmt.Errorf("%w: kind %s refused the fields: %w", credential.ErrInvalidSpec, kind.Name, err)
	}
}

// credentialEncodeFields encodes fields for the fields column; no fields is
// the empty collection, never the empty string.
func credentialEncodeFields(fields map[string][]byte) (string, error) {
	out := make(map[string][]byte, len(fields))
	maps.Copy(out, fields)
	return encodeObject("fields", out)
}
