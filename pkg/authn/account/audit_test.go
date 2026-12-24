package account

import (
	"context"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

// A password never reaches a statement, so it never reaches a statement-level audit row.
func TestNoPasswordReachesAStatement(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		audit := h.withAudit()
		const password = "correct horse battery"
		rec := h.recordSQL()

		id := h.mustChangeAccount("password-keeper", password)
		if err := h.p.Set(ctx, id, "another good phrase", authn.SetPasswordOptions{}); err != nil {
			t.Fatalf("setting a password: %v", err)
		}

		statements := rec.take()
		rawCredential := false
		for _, statement := range statements {
			if strings.Contains(statement, password) || strings.Contains(statement, "another good phrase") {
				t.Errorf("a statement carries a password in the clear: %s", statement)
			}
			if strings.HasPrefix(statement, "INSERT INTO "+tableCredentials) {
				rawCredential = true
			}
		}
		if !rawCredential {
			t.Error("the credential was not written by a raw statement, so a model-path audit could see it")
		}
		for _, entry := range audit.written() {
			if strings.Contains(entry.Action+entry.Object+entry.Outcome, password) {
				t.Errorf("an audit entry carries a password: %+v", entry)
			}
		}
	})
}
