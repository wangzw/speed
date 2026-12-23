package postgres

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// TestBusyRecognizesPostgresLockRefusals holds the predicate to PostgreSQL's lock-wait SQLSTATEs
// on the driver's own error type, including a wrapped driver error.
func TestBusyRecognizesPostgresLockRefusals(t *testing.T) {
	cases := []struct {
		name string
		code string
		want bool
	}{
		{"lock_not_available", lockNotAvailable, true},
		{"deadlock_detected", deadlockDetected, true},
		{"query_canceled", "57014", false},
		{"unique_violation", uniqueViolation, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := &pgconn.PgError{Severity: "ERROR", Code: c.code, Message: "refused by the engine"}
			if got := busy(err); got != c.want {
				t.Errorf("busy(%v) for SQLSTATE %s is %t, want %t", err, c.code, got, c.want)
			}
			wrapped := fmt.Errorf("wrapped: %w", err)
			if got := busy(wrapped); got != c.want {
				t.Errorf("busy did not see the wrapped driver error %v as %t", wrapped, c.want)
			}
		})
	}
	if busy(errors.New("lock timeout")) {
		t.Error("busy matched an error without the driver's type")
	}
}
