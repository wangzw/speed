package local

import (
	"embed"
	"io/fs"

	"github.com/vislake/speed/pkg/tenant"
)

//go:embed migrations
var migrationRoot embed.FS

// migrations holds the migration files, one subdirectory per dialect.
var migrations = func() fs.FS {
	sub, err := fs.Sub(migrationRoot, "migrations")
	if err != nil {
		panic("credential.local: the embedded migration tree: " + err.Error())
	}
	return sub
}()

const environmentsTable = "credential_local_environments"

// environmentRow is one row of credential_local_environments, one local
// environment. Root is the resolved root, Host the replica that last opened
// it and OpenedAt the moment of that open in epoch milliseconds.
type environmentRow struct {
	tenant.Model
	ID       string `gorm:"column:id;primaryKey"`
	Root     string `gorm:"column:root;not null"`
	Host     string `gorm:"column:host;not null"`
	OpenedAt int64  `gorm:"column:opened_at;not null"`
}

func (environmentRow) TableName() string { return environmentsTable }
