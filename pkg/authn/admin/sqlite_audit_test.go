package admin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/audit/journal"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	"github.com/vislake/speed/pkg/authn/internal/mount/mounttest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/internal/dbtest"
	"github.com/vislake/speed/pkg/log"
)

const (
	fileAccountsTable    = "file_accounts"
	fileMembershipsTable = "file_memberships"
)

var errStepFailed = errors.New("a step of the case failed")

type fileStore struct{ handle *gorm.DB }

func (s *fileStore) seed() error {
	for _, ddl := range []string{
		"CREATE TABLE " + fileAccountsTable + " (id TEXT PRIMARY KEY, username TEXT NOT NULL)",
		"CREATE TABLE " + fileMembershipsTable + " (tenant TEXT NOT NULL, account TEXT NOT NULL, " +
			"active INTEGER NOT NULL, PRIMARY KEY (tenant, account))",
	} {
		if err := s.handle.Exec(ddl).Error; err != nil {
			return err
		}
	}
	return s.handle.Exec("INSERT INTO "+fileAccountsTable+" (id, username) VALUES (?, ?)", string(adminID), "admin").Error
}

func (s *fileStore) count(ctx context.Context, table, where string, args ...any) (int64, error) {
	var n int64
	err := s.handle.WithContext(ctx).Table(table).Where(where, args...).Count(&n).Error
	return n, err
}

func (s *fileStore) inTransaction(ctx context.Context, statement string, args ...any) error {
	return s.handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return tx.Exec(statement, args...).Error
	})
}

type fileAccounts struct {
	authn.Accounts
	store *fileStore
}

func (a fileAccounts) Get(ctx context.Context, id authn.AccountID) (authn.Account, error) {
	n, err := a.store.count(ctx, fileAccountsTable, "id = ?", string(id))
	switch {
	case err != nil:
		return authn.Account{}, err
	case n == 0:
		return authn.Account{}, authn.ErrAccountNotFound
	}
	return authn.Account{ID: id, Kind: authn.KindUser, Status: authn.StatusActive}, nil
}

func (a fileAccounts) Identifiers(ctx context.Context, id authn.AccountID) ([]authn.Identifier, error) {
	if _, err := a.Get(ctx, id); err != nil {
		return nil, err
	}
	return []authn.Identifier{}, nil
}

type fileAccountAdmin struct {
	authn.AccountAdmin
	store *fileStore
}

func (a fileAccountAdmin) Create(ctx context.Context, in authn.CreateAccount) (authn.Account, error) {
	id := authn.AccountID("acct-" + in.Username)
	if err := a.store.inTransaction(ctx, "INSERT INTO "+fileAccountsTable+" (id, username) VALUES (?, ?)",
		string(id), in.Username); err != nil {
		return authn.Account{}, err
	}
	return authn.Account{ID: id, Kind: in.Kind, Status: authn.StatusActive, DisplayName: in.DisplayName}, nil
}

type fileMemberships struct {
	authn.Memberships
	store *fileStore
}

func (m fileMemberships) Put(ctx context.Context, mem authn.Membership) error {
	return m.store.inTransaction(ctx, "INSERT INTO "+fileMembershipsTable+" (tenant, account, active) VALUES (?, ?, ?) "+
		"ON CONFLICT (tenant, account) DO UPDATE SET active = excluded.active",
		mem.Tenant, string(mem.Account), mem.Active)
}

func (m fileMemberships) Remove(ctx context.Context, id authn.AccountID, tenant string) error {
	return m.store.inTransaction(ctx, "DELETE FROM "+fileMembershipsTable+" WHERE tenant = ? AND account = ?",
		tenant, string(id))
}

type bufferedLogger struct{ logs *logBuffer }

func (l bufferedLogger) Named(string) *slog.Logger { return l.logs.logger() }
func (bufferedLogger) Redaction() log.Redaction    { return noRedaction{} }

// TestManagementWritesLandWithTheirAuditOnASingleWriterDatabase checks that management writes over
// a SQLite file database, whose one writer the capabilities and the audit journal share, succeed and
// leave their mandatory audit rows.
func TestManagementWritesLandWithTheirAuditOnASingleWriterDatabase(t *testing.T) {
	const (
		username = "carol"
		account  = authn.AccountID("acct-" + username)
	)
	store := &fileStore{}
	logs := &logBuffer{}
	r := &rig{t: t, mounter: mounttest.New(t)}

	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(authntest.ConfigReaderAll(t, `{}`, journal.Module(), Module()), config.ModuleName)
	var names []string
	for _, m := range []core.Module{
		sqlite.Module(),
		journal.Module(),
		Module(),
		standIn("stand-in.logger", bufferedLogger{logs: logs}, (*log.Logger)(nil)),
		standIn("stand-in.mounter", r.mounter, (*mount.Mounter)(nil)),
		standIn("stand-in.accounts", fileAccounts{store: store}, (*authn.Accounts)(nil)),
		standIn("stand-in.account-admin", fileAccountAdmin{store: store}, (*authn.AccountAdmin)(nil)),
		standIn("stand-in.memberships", fileMemberships{store: store}, (*authn.Memberships)(nil)),
		standIn("stand-in.signup-state", &fakeSignupVerification{}, (*authn.SignupVerification)(nil)),
		standIn("stand-in.decider", &fakeDecider{allow: true}, (*authn.Decider)(nil)),
	} {
		reg.Register(m)
		names = append(names, m.Name)
	}
	reg.Supply(dbtest.SQLite(t, filepath.Join(t.TempDir(), "admin.db"), nil), sqlite.ModuleName)

	member := "/api/v1/tenants/" + tenantA + "/members/" + string(account)
	steps := []struct {
		name, method, path string
		body               any
		status             int
		action, object     string
		table, where       string
		args               []any
		rows               int64
	}{
		{
			name: "account create", method: http.MethodPost, path: "/api/v1/system/auth/accounts",
			body: map[string]any{"kind": "user", "username": username}, status: http.StatusCreated,
			action: actionAccountCreate,
			table:  fileAccountsTable, where: "id = ?", args: []any{string(account)}, rows: 1,
		},
		{
			name: "member put", method: http.MethodPut, path: member,
			body: map[string]any{"active": true}, status: http.StatusNoContent,
			action: actionMembershipSet, object: audit.AccountObject(string(account)),
			table: fileMembershipsTable, where: "tenant = ? AND account = ? AND active = 1",
			args: []any{tenantA, string(account)}, rows: 1,
		},
		{
			name: "member remove", method: http.MethodDelete, path: member,
			status: http.StatusNoContent,
			action: actionMembershipRemove, object: audit.AccountObject(string(account)),
			table: fileMembershipsTable, where: "tenant = ? AND account = ?",
			args: []any{tenantA, string(account)}, rows: 0,
		},
	}

	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageStart,
		Participants: names,
		Action: func(ctx context.Context, reg *core.Registry) error {
			database, err := core.Resolve[db.Database](reg)
			if err != nil {
				t.Errorf("resolving the database capability: %v", err)
				return errStepFailed
			}
			auditRows, err := core.Resolve[journal.Reader](reg)
			if err != nil {
				t.Errorf("resolving the audit reader: %v", err)
				return errStepFailed
			}
			store.handle = database.DB()
			if err := store.seed(); err != nil {
				t.Errorf("seeding the stand-in tables: %v", err)
				return errStepFailed
			}

			for _, step := range steps {
				rec := r.do(step.method, step.path, step.body, fresh()...)
				if rec.Code != step.status {
					t.Errorf("%s: status = %d, want %d; body %s\nlogs:\n%s",
						step.name, rec.Code, step.status, rec.Body.String(), logs.String())
					return errStepFailed
				}
				if n, err := store.count(ctx, step.table, step.where, step.args...); err != nil || n != step.rows {
					t.Errorf("%s: %s holds %d rows where %s %v (read error %v), want %d",
						step.name, step.table, n, step.where, step.args, err, step.rows)
				}
				got, _, err := auditRows.Query(ctx, journal.Query{Actions: []string{step.action}})
				if err != nil {
					t.Errorf("%s: reading the audit rows: %v", step.name, err)
					return errStepFailed
				}
				if len(got) != 1 || got[0].Source != string(audit.SourceSeam) ||
					got[0].Outcome != audit.OutcomeSuccess || got[0].Object != step.object {
					t.Errorf("%s: the audit rows for %s are %+v, want one %s row from the seam on %q",
						step.name, step.action, got, audit.OutcomeSuccess, step.object)
				}
			}
			return nil
		},
	})
	if err != nil && !errors.Is(err, errStepFailed) {
		t.Fatalf("the drive failed: %v\nlogs:\n%s", err, logs.String())
	}
}
