package demomigrations_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/starters/demo/server/internal/demomigrations"
	"github.com/vislake/speed/starters/demo/server/internal/demotest"
)

var demoBinary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "demomigrations")
	if err != nil {
		fmt.Fprintln(os.Stderr, "creating the build directory failed:", err)
		os.Exit(1)
	}
	demoBinary = filepath.Join(dir, "demo")
	if err := demotest.BuildProgram(demoBinary, raceEnabled); err != nil {
		fmt.Fprintln(os.Stderr, err)
		_ = os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

type commandResult struct {
	stdout string
	stderr string
	err    error
}

func runDemo(t *testing.T, root string, args ...string) commandResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, demoBinary, args...)
	cmd.Dir = root
	cmd.Env = demotest.ChildEnv()
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		err = fmt.Errorf("the demo program was still running after the limit and was killed: %w", ctx.Err())
	}
	return commandResult{stdout: stdout.String(), stderr: stderr.String(), err: err}
}

func demoConfigBody(root, dsn string) string {
	return fmt.Sprintf(`http:
  listeners:
    backend:
      address: "127.0.0.1:0"
      write-timeout: 0s
  cors:
    endpoints:
      api:
        allow-origins:
          - "https://app.demo.test"
ops:
  title: demo
  version: 0.1.0
  description: "The demo assembly's API"
  servers: ["http://localhost:8081"]
observability:
  otel:
    service-name: demo
authn:
  gate:
    mount:
      public-url: "http://localhost:8081"
  token:
    signing-key-file: %q
  mfa:
    totp:
      issuer: demo
    webauthn:
      rp-id: localhost
      rp-name: demo
      origins:
        - "http://localhost:8081"
objectstore:
  fs:
    root: %q
seed:
  accounts:
    - identifier: "operator"
      password: "operator-dev-secret"
      display-name: "Demo Operator"
      platform-admin: true
  tenants:
    - name: demo
      admins:
        - operator
db:
  sqlite:
    dsn: %q
    encryption-key: "dev-only-change-me-0123456789abcdef"
`, filepath.Join(root, "token-signing-key.pem"), filepath.Join(root, "objects"), dsn)
}

func migrateWithDemo(t *testing.T) (root, dsn string) {
	t.Helper()
	root = t.TempDir()
	dsn = filepath.Join(root, "demo.db")
	configPath := filepath.Join(root, "demo.yaml")
	if err := os.WriteFile(configPath, []byte(demoConfigBody(root, dsn)), 0o600); err != nil {
		t.Fatalf("writing the demo configuration: %v", err)
	}
	res := runDemo(t, root, "--config", "file://"+configPath, "sqlite", "migrate")
	if res.err != nil {
		t.Fatalf("running the demo program's migrations: %v\nstdout:\n%s\nstderr:\n%s",
			res.err, res.stdout, res.stderr)
	}
	return root, dsn
}

func openDatabase(t *testing.T, dsn string) *gorm.DB {
	t.Helper()
	handle, err := gorm.Open(sqlite.Dialector(dsn), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		t.Fatalf("opening the migrated database: %v", err)
	}
	pool, err := handle.DB()
	if err != nil {
		t.Fatalf("reaching the migrated database's pool: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	return handle
}

func recordKeys(records []db.MigrationRecord) []string {
	out := make([]string, 0, len(records))
	for _, record := range records {
		out = append(out, record.Module+"/"+record.File)
	}
	slices.Sort(out)
	return out
}

func plannedKeys(planned []db.PlannedMigration) []string {
	out := make([]string, 0, len(planned))
	for _, migration := range planned {
		out = append(out, migration.Module+"/"+migration.File)
	}
	slices.Sort(out)
	return out
}

// TestDeclareMatchesWhatTheDemoProgramApplied checks that Declare's declarations equal the demo program's records.
func TestDeclareMatchesWhatTheDemoProgramApplied(t *testing.T) {
	_, dsn := migrateWithDemo(t)
	handle := openDatabase(t, dsn)
	records, err := db.AppliedMigrations(t.Context(), handle)
	if err != nil {
		t.Fatalf("reading the demo's applied migrations: %v", err)
	}
	want := recordKeys(records)
	if len(want) == 0 {
		t.Fatal("the demo program recorded no migrations, so the comparison would hold vacuously")
	}

	reg := core.New()
	demomigrations.Declare(reg)
	assertAddedModulesDeclareMigrations(t, reg, nil)
	planned, err := db.DeclaredMigrations(reg, db.SQLite)
	if err != nil {
		t.Fatalf("db.DeclaredMigrations: %v", err)
	}
	got := plannedKeys(planned)
	if slices.Equal(got, want) {
		return
	}
	var missing, extra []string
	for _, key := range want {
		if !slices.Contains(got, key) {
			missing = append(missing, key)
		}
	}
	for _, key := range got {
		if !slices.Contains(want, key) {
			extra = append(extra, key)
		}
	}
	t.Errorf("the declarations Declare registers do not equal the demo program's migrations:\n"+
		"missing from Declare: %v\nnot written by the demo: %v", missing, extra)
}

// TestAModuleTheRegistryAlreadyHoldsIsLeftAsItIs checks that Declare keeps a held module's descriptor.
func TestAModuleTheRegistryAlreadyHoldsIsLeftAsItIs(t *testing.T) {
	const accountModule = "authn.account"
	reg := core.New()
	reg.Register(core.Module{Name: accountModule})
	demomigrations.Declare(reg)
	assertAddedModulesDeclareMigrations(t, reg, []string{accountModule})
	held, found := reg.Lookup(accountModule)
	if !found {
		t.Fatalf("the registry no longer holds %q", accountModule)
	}
	if len(held.Resources) != 0 {
		t.Errorf("Declare replaced the module %q the registry already held: %+v",
			accountModule, held.Resources)
	}
}

// assertAddedModulesDeclareMigrations checks that every module beyond before carries db.Migrations.
func assertAddedModulesDeclareMigrations(t *testing.T, reg *core.Registry, before []string) {
	t.Helper()
	declaring := make(map[string]bool)
	for _, resource := range core.Resources[db.Migrations](reg) {
		declaring[resource.Module] = true
	}
	for _, module := range reg.Modules() {
		if slices.Contains(before, module.Name) {
			continue
		}
		if !declaring[module.Name] {
			t.Errorf("Declare added module %q, which declares no migrations", module.Name)
		}
	}
}

// TestAGhostRecordOfNoDemoModuleIsStillReported checks that a record no demo module declares is still reported.
func TestAGhostRecordOfNoDemoModuleIsStillReported(t *testing.T) {
	root, dsn := migrateWithDemo(t)
	handle := openDatabase(t, dsn)
	const ghostModule, ghostFile = "ghost.module", "0001_create_ghosts.sql"
	if err := handle.Exec(
		`INSERT INTO db_migrations (module, file, applied_at) VALUES (?, ?, ?)`,
		ghostModule, ghostFile, time.Now().UTC(),
	).Error; err != nil {
		t.Fatalf("inserting the ghost migration record: %v", err)
	}

	logPath := filepath.Join(root, "narrow-log.json")
	body := fmt.Sprintf(
		`{"db":{"sqlite":{"dsn":%q,"encryption-key":"dev-only-change-me-0123456789abcdef"}},`+
			`"log":{"outputs":[{"to":"file","format":"json","path":%q}]}}`,
		dsn, logPath)
	reader := authntest.ConfigReaderAll(t, body, sqlite.Module(), log.Module())
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(sqlite.Module())
	reg.Register(log.Module())
	demomigrations.Declare(reg)
	reg.Supply(reader, config.ModuleName)

	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageMigrate,
		Participants: []string{sqlite.ModuleName, log.ModuleName},
		Action:       func(context.Context, *core.Registry) error { return nil },
	})
	if err != nil {
		t.Fatalf("driving the narrow assembly: %v", err)
	}

	records := readLogRecords(t, logPath)
	var unknown []logRecord
	for _, record := range records {
		if record.Msg == "unknown migrations" {
			unknown = append(unknown, record)
		}
	}
	if len(unknown) != 1 {
		t.Fatalf("the narrow assembly logged %d \"unknown migrations\" records, want 1: %+v",
			len(unknown), records)
	}
	want := []string{ghostModule + "/" + ghostFile}
	if unknown[0].Count != 1 || !slices.Equal(unknown[0].Migrations, want) {
		t.Errorf("the \"unknown migrations\" record reports count %d and %v, want count 1 and %v",
			unknown[0].Count, unknown[0].Migrations, want)
	}
}

type logRecord struct {
	Level      string   `json:"level"`
	Msg        string   `json:"msg"`
	Count      int      `json:"count"`
	Migrations []string `json:"migrations"`
}

func readLogRecords(t *testing.T, path string) []logRecord {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the narrow assembly's log: %v", err)
	}
	var records []logRecord
	scanner := bufio.NewScanner(strings.NewReader(string(raw)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var record logRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decoding the log line %q: %v", line, err)
		}
		records = append(records, record)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("reading the narrow assembly's log: %v", err)
	}
	return records
}
