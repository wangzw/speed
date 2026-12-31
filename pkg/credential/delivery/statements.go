package delivery

import (
	"fmt"

	"github.com/vislake/speed/pkg/db"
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
		return statements{
			Now:  `CAST(EXTRACT(EPOCH FROM clock_timestamp()) * 1000 AS BIGINT)`,
			Lock: " FOR UPDATE",
		}, nil
	case db.SQLite:
		return statements{
			Now: `CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)`,
		}, nil
	default:
		return statements{}, fmt.Errorf("credential.delivery: no statements are written for the %q dialect; "+
			"the supported dialects are %s and %s", d, db.Postgres, db.SQLite)
	}
}
