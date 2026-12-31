// Package manager implements the credential.manager module: the tables that
// hold credentials, their holders, uses, revocations and authorization
// sessions, and the code that keeps them.
package manager

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"time"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

//go:embed migrations
var migrationRoot embed.FS

// migrations holds the migration files, one subdirectory per dialect.
var migrations = func() fs.FS {
	sub, err := fs.Sub(migrationRoot, "migrations")
	if err != nil {
		panic("credential.manager: the embedded migration tree: " + err.Error())
	}
	return sub
}()

const (
	credentialsTable   = "credential_credentials" //nolint:gosec // G101 reads "cred" in the name; the value is a table name.
	holdersTable       = "credential_holders"
	usesTable          = "credential_uses"
	revocationsTable   = "credential_revocations"
	reclaimsTable      = "credential_reclaims"
	rootsTable         = "credential_roots"
	authSessionsTable  = "credential_auth_sessions"
	rootSingletonValue = 1
)

// The columns below are plain unless noted. Every instant is epoch
// milliseconds and a missing instant is NULL, so it is a pointer here. A lease
// is absent when the holder is empty and the deadline NULL; the two are cleared
// together. A column marked encrypted is sealed by the database capability on
// write and is NOT NULL: its empty string means there is none, while an empty
// collection is encoded as text, so the two stay distinct once decoded.

// credentialRow is one row of credential_credentials. OwnerUser is the empty
// string for a tenant-level credential. Fields, Value and Snapshot are
// encrypted; Fields holds the original of a value or signing credential,
// Value the value its uses share, and Snapshot the files of a directory
// credential.
type credentialRow struct {
	tenant.Model
	ID                  string `gorm:"column:id;primaryKey"`
	OwnerUser           string `gorm:"column:owner_user;not null"`
	Name                string `gorm:"column:name;not null"`
	Kind                string `gorm:"column:kind;not null"`
	Form                string `gorm:"column:form;not null"`
	Provider            string `gorm:"column:provider;not null"`
	Version             int64  `gorm:"column:version;not null"`
	State               string `gorm:"column:state;not null"`
	InvalidReason       string `gorm:"column:invalid_reason;not null"`
	Account             string `gorm:"column:account;not null"`
	ExpiresAt           *int64 `gorm:"column:expires_at"`
	Unattended          bool   `gorm:"column:unattended;not null"`
	Description         string `gorm:"column:description;not null"`
	CreatedBy           string `gorm:"column:created_by;not null"`
	CreatedAt           int64  `gorm:"column:created_at;not null;autoCreateTime:false"`
	UpdatedAt           int64  `gorm:"column:updated_at;not null;autoUpdateTime:false"`
	Disabled            bool   `gorm:"column:disabled;not null"`
	AccountDisabled     bool   `gorm:"column:account_disabled;not null"`
	MembershipSuspended bool   `gorm:"column:membership_suspended;not null"`
	Deleting            bool   `gorm:"column:deleting;not null"`
	Fields              string `gorm:"column:fields;not null;serializer:encrypted"`
	Value               string `gorm:"column:value;not null;serializer:encrypted"`
	ValueIssuedAt       *int64 `gorm:"column:value_issued_at"`
	ValueExpiresAt      *int64 `gorm:"column:value_expires_at"`
	Snapshot            string `gorm:"column:snapshot;not null;serializer:encrypted"`
	ContentDigest       string `gorm:"column:content_digest;not null"`
	ContentChangedAt    *int64 `gorm:"column:content_changed_at"`
	RunUID              *int64 `gorm:"column:run_uid"`
	RunGID              *int64 `gorm:"column:run_gid"`
	LeaseHolder         string `gorm:"column:lease_holder;not null"`
	LeaseUntil          *int64 `gorm:"column:lease_until"`
	RenewedAt           *int64 `gorm:"column:renewed_at"`
	LastError           string `gorm:"column:last_error;not null"`
	Attempts            int64  `gorm:"column:attempts;not null"`
	NextAttemptAt       *int64 `gorm:"column:next_attempt_at"`
	FailureNotified     bool   `gorm:"column:failure_notified;not null"`
	// ExpiryNotified is the deadline an expiring event has already been
	// published for.
	ExpiryNotified *int64 `gorm:"column:expiry_notified"`
}

func (credentialRow) TableName() string { return credentialsTable }

// holderRow is one row of credential_holders. IdleAfter is stored as the
// holder declared it: 0 takes the setting's default and -1 is never. RunUID and
// RunGID are NULL for a holder that declared no run identity.
type holderRow struct {
	tenant.Model
	Kind       string `gorm:"column:kind;primaryKey"`
	ID         string `gorm:"column:id;primaryKey"`
	Sequence   int64  `gorm:"column:sequence;not null"`
	OnBehalfOf string `gorm:"column:on_behalf_of;not null"`
	IdleAfter  int64  `gorm:"column:idle_after;not null"`
	RunUID     *int64 `gorm:"column:run_uid"`
	RunGID     *int64 `gorm:"column:run_gid"`
}

func (holderRow) TableName() string { return holdersTable }

// useRow is one row of credential_uses, one alias of one holder. Params and
// Value are encrypted: Params is the use's params and Value the value issued
// to this holder alone.
type useRow struct {
	tenant.Model
	HolderKind        string  `gorm:"column:holder_kind;primaryKey"`
	HolderID          string  `gorm:"column:holder_id;primaryKey"`
	Alias             string  `gorm:"column:alias;primaryKey"`
	CredentialID      string  `gorm:"column:credential_id;not null"`
	CredentialDeleted bool    `gorm:"column:credential_deleted;not null"`
	Version           int64   `gorm:"column:version;not null"`
	Params            string  `gorm:"column:params;not null;serializer:encrypted"`
	ParamsDigest      string  `gorm:"column:params_digest;not null"`
	RenewBefore       float64 `gorm:"column:renew_before;not null"`
	HandedOut         bool    `gorm:"column:handed_out;not null"`
	RequestedAt       *int64  `gorm:"column:requested_at"`
	RenewedAt         *int64  `gorm:"column:renewed_at"`
	Value             string  `gorm:"column:value;not null;serializer:encrypted"`
	ValueIssuedAt     *int64  `gorm:"column:value_issued_at"`
	ValueExpiresAt    *int64  `gorm:"column:value_expires_at"`
	LeaseHolder       string  `gorm:"column:lease_holder;not null"`
	LeaseUntil        *int64  `gorm:"column:lease_until"`
	Attempts          int64   `gorm:"column:attempts;not null"`
	NextAttemptAt     *int64  `gorm:"column:next_attempt_at"`
	LastError         string  `gorm:"column:last_error;not null"`
	FailureNotified   bool    `gorm:"column:failure_notified;not null"`
}

func (useRow) TableName() string { return usesTable }

// revocationRow is one row of credential_revocations: a value to revoke or to
// wait out. The holder columns are empty for a value shared by all uses of a
// credential. State, the original's state the revocation needs, and Value are
// encrypted.
type revocationRow struct {
	tenant.Model
	ID             string `gorm:"column:id;primaryKey"`
	CredentialID   string `gorm:"column:credential_id;not null"`
	HolderKind     string `gorm:"column:holder_kind;not null"`
	HolderID       string `gorm:"column:holder_id;not null"`
	Alias          string `gorm:"column:alias;not null"`
	Kind           string `gorm:"column:kind;not null"`
	State          string `gorm:"column:state;not null;serializer:encrypted"`
	Value          string `gorm:"column:value;not null;serializer:encrypted"`
	ValueExpiresAt *int64 `gorm:"column:value_expires_at"`
	MustRevoke     bool   `gorm:"column:must_revoke;not null"`
	Attempts       int64  `gorm:"column:attempts;not null"`
	NextAttemptAt  *int64 `gorm:"column:next_attempt_at"`
}

func (revocationRow) TableName() string { return revocationsTable }

// reclaimRow is one row of credential_reclaims: a deleted directory credential
// whose directory is still on disk.
type reclaimRow struct {
	tenant.Model
	CredentialID string `gorm:"column:credential_id;primaryKey"`
	RecordedAt   int64  `gorm:"column:recorded_at;not null"`
}

func (reclaimRow) TableName() string { return reclaimsTable }

// rootRow is the one row of credential_roots, the marker of the directory
// root. It is not tenant scoped. Singleton is always rootSingletonValue, the
// only value the table accepts, so the table holds at most one row.
type rootRow struct {
	Singleton     int64  `gorm:"column:singleton;primaryKey;autoIncrement:false"`
	Marker        string `gorm:"column:marker;not null"`
	MarkerWritten bool   `gorm:"column:marker_written;not null"`
}

func (rootRow) TableName() string { return rootsTable }

// newRootRow builds the root row for a freshly generated marker, whose file
// has not been written yet.
func newRootRow(marker string) rootRow {
	return rootRow{Singleton: rootSingletonValue, Marker: marker}
}

// authSessionRow is one row of credential_auth_sessions. StateDigest is the
// digest of the callback state, never the state, and nil for a device flow.
// Verifier, DeviceCode and UserCode are encrypted. The authorization address
// carries the state and is not stored. PollInterval is milliseconds.
type authSessionRow struct {
	tenant.Model
	ID               string  `gorm:"column:id;primaryKey"`
	StateDigest      *string `gorm:"column:state_digest"`
	Provider         string  `gorm:"column:provider;not null"`
	Flow             string  `gorm:"column:flow;not null"`
	OwnerUser        string  `gorm:"column:owner_user;not null"`
	Name             string  `gorm:"column:name;not null"`
	Description      string  `gorm:"column:description;not null"`
	CreatedBy        string  `gorm:"column:created_by;not null"`
	Scopes           string  `gorm:"column:scopes;not null"`
	Unattended       bool    `gorm:"column:unattended;not null"`
	NewID            string  `gorm:"column:new_id;not null"`
	TargetCredential string  `gorm:"column:target_credential;not null"`
	Verifier         string  `gorm:"column:verifier;not null;serializer:encrypted"`
	DeviceCode       string  `gorm:"column:device_code;not null;serializer:encrypted"`
	UserCode         string  `gorm:"column:user_code;not null;serializer:encrypted"`
	VerificationURL  string  `gorm:"column:verification_url;not null"`
	Status           string  `gorm:"column:status;not null"`
	CredentialID     string  `gorm:"column:credential_id;not null"`
	Reason           string  `gorm:"column:reason;not null"`
	PollInterval     int64   `gorm:"column:poll_interval;not null"`
	LastPolledAt     *int64  `gorm:"column:last_polled_at"`
	ClaimHolder      string  `gorm:"column:claim_holder;not null"`
	ClaimUntil       *int64  `gorm:"column:claim_until"`
	ExpiresAt        int64   `gorm:"column:expires_at;not null"`
}

func (authSessionRow) TableName() string { return authSessionsTable }

// view is the caller-facing form of a credential row. It reads no encrypted
// column, so the result carries no secret. Unavailable is taken as given: the
// row alone does not decide it. InvalidReason is shown only for an invalid
// credential, so a stale reason never reaches a caller.
func (r credentialRow) view(u credential.Unavailable) credential.Credential {
	out := credential.Credential{
		ID:          r.ID,
		Name:        r.Name,
		Description: r.Description,
		Owner:       credential.Owner{User: r.OwnerUser},
		Kind:        r.Kind,
		Form:        credential.Form(r.Form),
		Provider:    r.Provider,
		Version:     r.Version,
		State:       credential.State(r.State),
		Unattended:  r.Unattended,
		Account:     r.Account,
		ExpiresAt:   instantOf(r.ExpiresAt),
		CreatedBy:   r.CreatedBy,
		CreatedAt:   time.UnixMilli(r.CreatedAt).UTC(),
		UpdatedAt:   time.UnixMilli(r.UpdatedAt).UTC(),
		RenewedAt:   instantOf(r.RenewedAt),
		LastError:   r.LastError,
		Unavailable: u,
	}
	if r.State == string(credential.StateInvalid) {
		out.InvalidReason = r.InvalidReason
	}
	return out
}

// view is the caller-facing form of an authorization session. State and URL
// stay empty: the table keeps neither the state nor the address that carries
// it, so only Begin hands them out.
func (r authSessionRow) view() credential.AuthSession {
	return credential.AuthSession{
		ID:              r.ID,
		Owner:           credential.Owner{User: r.OwnerUser},
		Flow:            credential.Flow(r.Flow),
		Status:          credential.AuthStatus(r.Status),
		Credential:      r.CredentialID,
		UserCode:        r.UserCode,
		VerificationURL: r.VerificationURL,
		Interval:        time.Duration(r.PollInterval) * time.Millisecond,
		ExpiresAt:       time.UnixMilli(r.ExpiresAt).UTC(),
		Reason:          r.Reason,
	}
}

func instantOf(ms *int64) *time.Time {
	if ms == nil {
		return nil
	}
	at := time.UnixMilli(*ms).UTC()
	return &at
}

// snapshotFile is one file of a directory credential's snapshot.
type snapshotFile struct {
	// Path is relative to the credential's directory.
	Path    string `json:"path"`
	Mode    uint32 `json:"mode"`
	Content []byte `json:"content"`
}

// encodeObject encodes a map column as a JSON object. A nil map is the empty
// string, meaning there is none; an empty map is "{}", so the two decode apart.
// Byte values are base64 text, as encoding/json writes them.
func encodeObject[V any](column string, m map[string]V) (string, error) {
	if m == nil {
		return "", nil
	}
	return encodeColumnValue(column, m)
}

// decodeObject is the inverse of encodeObject. A column that does not decode is
// an internal error and wraps no sentinel.
func decodeObject[V any](owner, column, text string) (map[string]V, error) {
	if text == "" {
		return nil, nil
	}
	return decodeColumnValue[map[string]V](owner, column, text)
}

// encodeSnapshot encodes the files of a snapshot as a JSON list. A nil list is
// the empty string, meaning there is no snapshot; an empty list is "[]", the
// snapshot of an empty directory.
func encodeSnapshot(files []snapshotFile) (string, error) {
	if files == nil {
		return "", nil
	}
	return encodeColumnValue("snapshot", files)
}

// decodeSnapshot is the inverse of encodeSnapshot.
func decodeSnapshot(owner, text string) ([]snapshotFile, error) {
	if text == "" {
		return nil, nil
	}
	return decodeColumnValue[[]snapshotFile](owner, "snapshot", text)
}

// encodeScopes encodes the scopes of an authorization as a JSON list; nil and
// empty are both "[]".
func encodeScopes(scopes []string) (string, error) {
	if len(scopes) == 0 {
		return "[]", nil
	}
	return encodeColumnValue("scopes", scopes)
}

// decodeScopes is the inverse of encodeScopes; an empty list decodes to nil.
func decodeScopes(owner, text string) ([]string, error) {
	scopes, err := decodeColumnValue[[]string](owner, "scopes", text)
	if len(scopes) == 0 {
		return nil, err
	}
	return scopes, err
}

func encodeColumnValue(column string, v any) (string, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("credential row: encoding column %s: %w", column, err)
	}
	return string(body), nil
}

func decodeColumnValue[T any](owner, column, text string) (T, error) {
	var out T
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		var zero T
		return zero, fmt.Errorf("row %s: column %s does not decode: %w", owner, column, err)
	}
	return out, nil
}
