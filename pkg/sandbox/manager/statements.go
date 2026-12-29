package manager

import (
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/sandbox"
)

// statements is the SQL one dialect needs. Every statement is raw SQL, so it
// bypasses the tenant filter and names the tenant column itself, and every
// instant is epoch milliseconds read from the database's own clock.
type statements struct {
	// Now is the expression for the current instant in epoch milliseconds.
	Now string
	// Lock is appended to a SELECT that locks the rows it reads: " FOR UPDATE"
	// on PostgreSQL, empty on SQLite, whose single writer needs no row lock.
	Lock string
}

func statementsFor(d db.Dialect) (statements, error) {
	switch d {
	case db.Postgres:
		return buildStatements(`CAST(EXTRACT(EPOCH FROM clock_timestamp()) * 1000 AS BIGINT)`, " FOR UPDATE"), nil
	case db.SQLite:
		return buildStatements(`CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)`, ""), nil
	default:
		return statements{}, fmt.Errorf("sandbox.manager: no statements are written for the %q dialect; "+
			"the supported dialects are %s and %s", d, db.Postgres, db.SQLite)
	}
}

func buildStatements(now, lock string) statements {
	return statements{Now: now, Lock: lock}
}

// finishCommands marks the running commands of one sandbox finished with the
// given reason and returns how many rows changed. An empty ids covers every
// running command of the sandbox; otherwise only those ids. A command that is
// no longer running matches no row, so the first of several concurrent sources
// wins and the others change nothing. finished_at is read from the database's
// clock and no other result column is touched. The statement names tenant_id
// itself, so it works under tenant.CrossTenant as well. The caller records
// sandbox.commands.finished after its transaction commits.
func (s statements) finishCommands(tx *gorm.DB, tenantID, sandboxID string, reason sandbox.Reason,
	ids []string,
) (int64, error) {
	query := `UPDATE ` + commandsTable + ` SET state = 'finished', reason = ?, finished_at = ` + s.Now +
		` WHERE tenant_id = ? AND sandbox_id = ? AND state = 'running'`
	args := []any{string(reason), tenantID, sandboxID}
	if len(ids) > 0 {
		query += ` AND id IN (?` + strings.Repeat(`, ?`, len(ids)-1) + `)`
		for _, id := range ids {
			args = append(args, id)
		}
	}
	result := tx.Exec(query, args...)
	if result.Error != nil {
		return 0, fmt.Errorf("sandbox %s: finishing commands: %w", sandboxID, result.Error)
	}
	return result.RowsAffected, nil
}
