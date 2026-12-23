package postgres_test

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/vislake/speed/pkg/db"
)

// TestMaxBindVariablesMatchesThePostgresProtocolEncoder checks that the limit
// reported for PostgreSQL is the most parameters a Bind message can carry and
// that one more is refused by the pgx protocol encoder.
func TestMaxBindVariablesMatchesThePostgresProtocolEncoder(t *testing.T) {
	limit := db.Postgres.MaxBindVariables()
	if limit <= 0 {
		t.Fatalf("PostgreSQL reports a bind-variable limit of %d, want a positive limit", limit)
	}
	encode := func(parameters int) error {
		bind := pgproto3.Bind{Parameters: make([][]byte, parameters)}
		_, err := bind.Encode(nil)
		return err
	}
	if err := encode(limit); err != nil {
		t.Errorf("encoding a Bind with %d parameters failed: %v", limit, err)
	}
	err := encode(limit + 1)
	if err == nil {
		t.Fatalf("encoding a Bind with %d parameters succeeded, and PostgreSQL's limit is %d", limit+1, limit)
	}
	if !strings.Contains(err.Error(), "too many parameters") {
		t.Errorf("encoding a Bind with %d parameters failed with %v, want the encoder's "+
			"too-many-parameters error", limit+1, err)
	}
}
