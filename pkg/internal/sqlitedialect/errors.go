// Copied from glebarez/sqlite v1.11.0, a fork of
// gorm.io/driver/sqlite. MIT license; see LICENSE.
//
// Changes from upstream: package renamed to sqlitedialect; gofumpt folded the
// upstream var (...) block into a single var declaration.

package sqlitedialect

import "errors"

var ErrConstraintsNotImplemented = errors.New("constraints not implemented on sqlite, consider using DisableForeignKeyConstraintWhenMigrating, more details https://github.com/go-gorm/gorm/wiki/GORM-V2-Release-Note-Draft#all-new-migrator")
