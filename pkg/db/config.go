package db

import (
	"time"

	"github.com/vislake/speed/pkg/config"
)

// Config is the set of input items every implementation of the database
// capability accepts, mounted under the implementation's own namespace.
type Config struct {
	// DSN is the connection locator, in the form the implementation's own driver reads. It is marked sensitive and an assembly that names this implementation has to set it: Prepare fails the startup naming this key when it does not.
	DSN string `config:"dsn"`
	// MaxOpenConns is the largest number of connections the pool opens. Its
	// default is 25.
	MaxOpenConns int `config:"max-open-conns"`
	// MaxIdleConns is how many idle connections the pool keeps. Its default is 5.
	MaxIdleConns int `config:"max-idle-conns"`
	// ConnMaxLifetime is how long one connection is reused before it is
	// replaced. Its default is 30 minutes.
	ConnMaxLifetime time.Duration `config:"conn-max-lifetime"`
	// EncryptionKey is the root key the field encryption and blind index subkeys derive from; marked sensitive. An absent key is not a startup failure: encryption and decryption fail on the statement that reaches an encrypted field. A present key shorter than 14 bytes, or whitespace only, fails the assembly.
	EncryptionKey string `config:"encryption-key"`
	// EncryptionRetiredKeys are root keys that are no longer written with but
	// still decrypt what they wrote. Marked sensitive.
	EncryptionRetiredKeys []string `config:"encryption-retired-keys"`
}

type lockingConfig struct {
	Config
	// CloseWait bounds the wait for connections in use to come back when the
	// pool closes. Zero closes without waiting.
	CloseWait time.Duration `config:"close-wait"`
	// MigrationLockTimeout bounds the wait for the migration mutex; past it the
	// startup fails with ErrMigrationLockTimeout. It has to be positive.
	MigrationLockTimeout   time.Duration `config:"migration-lock-timeout"`
	SlowStatementThreshold time.Duration `config:"slow-statement-threshold"`
	Exclusive              bool          `config:"exclusive"`
}

// slowStatementConfig is the schema prototype for an implementation that supplies
// neither a migration mutex nor an exclusive hook: every engine declares the
// slow-statement threshold, while migration-lock-timeout and exclusive follow
// what the engine supplies.
type slowStatementConfig struct {
	Config
	// CloseWait bounds the wait for connections in use to come back when the
	// pool closes. Zero closes without waiting.
	CloseWait              time.Duration `config:"close-wait"`
	SlowStatementThreshold time.Duration `config:"slow-statement-threshold"`
}

type exclusiveConfig struct {
	Config
	// CloseWait bounds the wait for connections in use to come back when the
	// pool closes. Zero closes without waiting.
	CloseWait              time.Duration `config:"close-wait"`
	SlowStatementThreshold time.Duration `config:"slow-statement-threshold"`
	Exclusive              bool          `config:"exclusive"`
}

type migrationLockConfig struct {
	Config
	// CloseWait bounds the wait for connections in use to come back when the
	// pool closes. Zero closes without waiting.
	CloseWait              time.Duration `config:"close-wait"`
	MigrationLockTimeout   time.Duration `config:"migration-lock-timeout"`
	SlowStatementThreshold time.Duration `config:"slow-statement-threshold"`
}

const (
	dsnKey                   = "dsn"
	maxOpenConnsKey          = "max-open-conns"
	maxIdleConnsKey          = "max-idle-conns"
	connMaxLifetimeKey       = "conn-max-lifetime"
	encryptionKeyKey         = "encryption-key"
	encryptionRetiredKeysKey = "encryption-retired-keys"
	exclusiveKey             = "exclusive"
	closeWaitKey             = "close-wait"
)

// MigrationLockTimeoutKey names the input item bounding the wait for the migration mutex, relative to an implementation's configuration namespace.
const MigrationLockTimeoutKey = "migration-lock-timeout"

// SlowStatementThresholdKey names the input item bounding how long a statement
// runs before it is written as slow, relative to an implementation's
// configuration namespace. Its default is 200ms; a negative value is refused by
// Prepare, and a value of 0 writes no slow-statement record.
const SlowStatementThresholdKey = "slow-statement-threshold"

const (
	defaultMaxOpenConns    = 25
	defaultMaxIdleConns    = 5
	defaultConnMaxLifetime = 30 * time.Minute
	defaultCloseWait       = 5 * time.Second
)

// defaults returns the carrier this implementation's items are declared with, filled with the values an absent key takes. The pool parameters must not land on 0: database/sql reads that as no limit.
func (s Spec) defaults() lockingConfig {
	return lockingConfig{
		Config: Config{
			MaxOpenConns:    defaultMaxOpenConns,
			MaxIdleConns:    defaultMaxIdleConns,
			ConnMaxLifetime: defaultConnMaxLifetime,
		},
		CloseWait:              defaultCloseWait,
		MigrationLockTimeout:   s.DefaultMigrationLockTimeout,
		SlowStatementThreshold: slowStatement,
	}
}

// schema is this implementation's input item declaration, mounted under its own
// namespace. No item takes a command-line argument: a locator and a root key
// must not appear in a process listing.
func (s Spec) schema() config.Schema {
	proto := s.defaults()
	var mount config.Mount
	switch {
	case s.NewMigrationLock != nil && s.Exclusive != nil:
		mount = config.Mount{Value: &proto}
	case s.NewMigrationLock != nil:
		mount = config.Mount{Value: &migrationLockConfig{
			Config:                 proto.Config,
			CloseWait:              proto.CloseWait,
			MigrationLockTimeout:   proto.MigrationLockTimeout,
			SlowStatementThreshold: proto.SlowStatementThreshold,
		}}
	case s.Exclusive != nil:
		mount = config.Mount{Value: &exclusiveConfig{
			Config:                 proto.Config,
			CloseWait:              proto.CloseWait,
			SlowStatementThreshold: proto.SlowStatementThreshold,
			Exclusive:              proto.Exclusive,
		}}
	default:
		mount = config.Mount{Value: &slowStatementConfig{
			Config:                 proto.Config,
			CloseWait:              proto.CloseWait,
			SlowStatementThreshold: proto.SlowStatementThreshold,
		}}
	}
	items := map[string]config.Item{
		dsnKey: {
			Sensitive: true,
			Description: "the locator of the database to connect to, in the form this engine's " +
				"own driver reads; an assembly that names this engine on its command tree has to " +
				"set it",
		},
		maxOpenConnsKey: {
			Description: "the largest number of connections the pool opens",
		},
		maxIdleConnsKey: {
			Description: "how many idle connections the pool keeps open",
		},
		connMaxLifetimeKey: {
			Description: "how long one connection is reused before it is replaced, written with " +
				"a unit, such as 30m",
		},
		encryptionKeyKey: {
			Sensitive: true,
			Description: "the root key the field encryption and blind index subkeys are derived " +
				"from, at least 14 bytes long; without it every encrypted field fails on use rather " +
				"than at startup",
		},
		encryptionRetiredKeysKey: {
			Sensitive: true,
			Description: "root keys that are no longer written with and still decrypt what they " +
				"wrote, given as a list",
		},
		SlowStatementThresholdKey: {
			Description: "how long a statement runs before it is written as slow, a non-negative " +
				"duration written with a unit, such as 200ms; 0s writes no slow-statement record",
		},
		closeWaitKey: {
			Description: "how long Close waits for connections in use to come back before it " +
				"returns, written with a unit, such as 5s; zero returns without waiting",
		},
	}
	if s.NewMigrationLock != nil {
		items[MigrationLockTimeoutKey] = config.Item{
			Description: "how long to wait for another replica to finish applying migrations " +
				"before giving up, a positive duration written with a unit, such as 5m",
		}
	}
	if s.Exclusive != nil {
		items[exclusiveKey] = config.Item{
			Description: "whether this implementation holds a process-exclusive lock on its " +
				"database file for the life of the module, refusing to start while another " +
				"process holds it",
		}
	}
	return config.Schema{
		Namespace: s.ConfigNamespace,
		Mounts:    []config.Mount{mount},
		Items:     items,
	}
}

func (s Spec) read(reader config.Reader) (lockingConfig, error) {
	cfg := s.defaults()
	if err := reader.Decode(s.ConfigNamespace, &cfg); err != nil {
		return lockingConfig{}, err
	}
	return cfg, nil
}
