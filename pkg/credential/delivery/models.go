package delivery

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"

	"github.com/vislake/speed/pkg/tenant"
)

//go:embed migrations
var migrationRoot embed.FS

// migrations holds the migration files, one subdirectory per dialect.
var migrations = func() fs.FS {
	sub, err := fs.Sub(migrationRoot, "migrations")
	if err != nil {
		panic("credential.delivery: the embedded migration tree: " + err.Error())
	}
	return sub
}()

const (
	plansTable      = "credential_delivery_plans"
	deliveriesTable = "credential_deliveries"
)

// The class of a delivery row: what kind of thing the row records in the
// environment.
const (
	classFile   = "file"
	classHelper = "helper"
	classConf   = "conf"
	classSocket = "socket"
)

// The columns below are plain unless noted. Every instant is epoch
// milliseconds and a missing instant is NULL, so it is a pointer here. A lease
// is absent when the holder is empty and the deadline NULL; the two are cleared
// together.

// planRow is one row of credential_delivery_plans, the plan of one environment.
// Plan is encrypted and NOT NULL: its empty string means no plan has been
// written. Dirs is the JSON list of dirRecord, where the empty string means
// none was recorded and "[]" an empty list. RunUID and RunGID are NULL for an
// environment without a run identity. Converged is the change sequence the last
// complete convergence read, NULL when the environment has to converge again.
// ConvergeAt is the earliest expiry among the values the environment uses.
type planRow struct {
	tenant.Model
	Kind         string `gorm:"column:kind;primaryKey"`
	ID           string `gorm:"column:id;primaryKey"`
	Plan         string `gorm:"column:plan;not null;serializer:encrypted"`
	Dirs         string `gorm:"column:dirs;not null"`
	Withdrawn    bool   `gorm:"column:withdrawn;not null"`
	RunUID       *int64 `gorm:"column:run_uid"`
	RunGID       *int64 `gorm:"column:run_gid"`
	LeaseHolder  string `gorm:"column:lease_holder;not null"`
	LeaseUntil   *int64 `gorm:"column:lease_until"`
	PlanVersion  int64  `gorm:"column:plan_version;not null"`
	Converged    *int64 `gorm:"column:converged"`
	ConvergeAt   *int64 `gorm:"column:converge_at"`
	Rewrite      bool   `gorm:"column:rewrite;not null"`
	ConfigDigest string `gorm:"column:config_digest;not null"`
}

func (planRow) TableName() string { return plansTable }

// deliveryRow is one row of credential_deliveries, one thing the layer placed
// in an environment. A signing socket's row carries the Path of the helper item
// it belongs to and the socket's own location in Socket; Socket is empty on
// every other class. Versions is the JSON object from alias to credential
// version, where the empty string means none and "{}" an empty object. An empty
// DesiredDigest means the thing should not exist, an empty WrittenDigest that
// nothing is written.
type deliveryRow struct {
	tenant.Model
	Kind            string `gorm:"column:kind;primaryKey"`
	ID              string `gorm:"column:id;primaryKey"`
	Class           string `gorm:"column:class;primaryKey"`
	Path            string `gorm:"column:path;primaryKey"`
	Socket          string `gorm:"column:socket;not null"`
	DesiredDigest   string `gorm:"column:desired_digest;not null"`
	WrittenDigest   string `gorm:"column:written_digest;not null"`
	Writing         bool   `gorm:"column:writing;not null"`
	Uncertain       bool   `gorm:"column:uncertain;not null"`
	Versions        string `gorm:"column:versions;not null"`
	ExpiresAt       *int64 `gorm:"column:expires_at"`
	Reason          string `gorm:"column:reason;not null"`
	FailureNotified bool   `gorm:"column:failure_notified;not null"`
}

func (deliveryRow) TableName() string { return deliveriesTable }

// dirRecord is one entry of a plan row's Dirs: a directory credential the
// environment mounts.
type dirRecord struct {
	Alias string `json:"alias"`
	// Credential is the identifier of the credential the alias points to.
	Credential string `json:"credential"`
	// Target is where the directory is placed in the environment.
	Target string `json:"target"`
	// Placed is true once the directory is in place.
	Placed bool `json:"placed"`
	// Reason is why the directory could not be placed.
	Reason string `json:"reason"`
	// Deleted is true when the credential the alias points to is gone.
	Deleted bool `json:"deleted"`
	// Notified is true once the failure event for this directory has been
	// published, so it is published once per failure.
	Notified bool `json:"notified"`
}

// encodeDirs encodes the directories of a plan row. A nil list is the empty
// string, meaning none was recorded; an empty list is "[]", so the two decode
// apart.
func encodeDirs(dirs []dirRecord) (string, error) {
	if dirs == nil {
		return "", nil
	}
	return encodeColumnValue("dirs", dirs)
}

// decodeDirs is the inverse of encodeDirs. A column that does not decode is an
// internal error and wraps no sentinel.
func decodeDirs(owner, text string) ([]dirRecord, error) {
	if text == "" {
		return nil, nil
	}
	return decodeColumnValue[[]dirRecord](owner, "dirs", text)
}

// encodeVersions encodes the credential versions a delivery row was written
// from. A nil map is the empty string; an empty map is "{}".
func encodeVersions(versions map[string]int64) (string, error) {
	if versions == nil {
		return "", nil
	}
	return encodeColumnValue("versions", versions)
}

// decodeVersions is the inverse of encodeVersions. A column that does not
// decode is an internal error and wraps no sentinel.
func decodeVersions(owner, text string) (map[string]int64, error) {
	if text == "" {
		return nil, nil
	}
	return decodeColumnValue[map[string]int64](owner, "versions", text)
}

func encodeColumnValue(column string, v any) (string, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("delivery row: encoding column %s: %w", column, err)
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
