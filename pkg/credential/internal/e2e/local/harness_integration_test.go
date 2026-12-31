//go:build integration

// Package local runs the journeys of a backend module that uses a member's credential directly and
// of a tool run on the host through credential.local, with the real credential.manager,
// credential.delivery and credential.local and the host's git, against SQLite and PostgreSQL.
package local

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/gittest"
	"github.com/vislake/speed/pkg/credential/internal/oauthtest"
	credlocal "github.com/vislake/speed/pkg/credential/local"
	"github.com/vislake/speed/pkg/credential/manager"
	dbpostgres "github.com/vislake/speed/pkg/db/postgres"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/memory"
	"github.com/vislake/speed/pkg/event/outbox/relay"
	"github.com/vislake/speed/pkg/internal/pgpool/pgtest"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

const (
	journeyEncryptionKey = "credential-journey-tests-root-key-0123456789abcdef"
	journeyConfigPrefix  = "SPEEDCREDENTIALJOURNEY"
	journeyHelperPackage = "github.com/vislake/speed/pkg/credential/helper"
	// journeyProvider is the name of the fake provider in credential.manager's providers item.
	journeyProvider = "codehost"
	// journeyRedirect is the fake provider's redirect-url; nothing serves it.
	journeyRedirect = "https://speed.invalid/credential/callback"
	// journeyHost is credential.local's host in every registry.
	journeyHost = "journey-host"
	// journeyTenantID is the tenant the journeys run in.
	journeyTenantID = "acme"
	// journeyUserA and journeyUserB stand for two members of the tenant. The assembly has no
	// authn.Memberships, so credential.manager checks no membership.
	journeyUserA = "user-a"
	journeyUserB = "user-b"
	// journeySocketNameLen is the longest name credential.local gives a socket in socket-dir, as
	// pkg/credential/local/AGENTS.md states.
	journeySocketNameLen = 32

	journeyCallTimeout  = 2 * time.Minute
	journeyGitTimeout   = 2 * time.Minute
	journeyStartTimeout = 5 * time.Minute
	journeyBuildTimeout = 5 * time.Minute
)

// journeyEngine is one database the journeys run against.
type journeyEngine struct {
	name     string
	database func() core.Module
	section  string
	locate   func(t *testing.T) string
}

var journeyEngines = []journeyEngine{
	{name: "sqlite", database: sqlite.Module, section: "sqlite", locate: journeySQLiteFile},
	{name: "postgres", database: dbpostgres.Module, section: "postgres", locate: pgtest.Acquire},
}

// journeySQLiteFile returns a DSN for a SQLite file under the test's temporary directory, so that
// every registry opened on it reads the same database.
func journeySQLiteFile(t *testing.T) string {
	path := filepath.Join(t.TempDir(), "credential.db")
	return fmt.Sprintf("%s?_busy_timeout=%d", path, coretest.Scale(30*time.Second).Milliseconds())
}

// forEachJourneyEngine runs fn as a parallel subtest named after each engine.
func forEachJourneyEngine(t *testing.T, fn func(t *testing.T, e journeyEngine)) {
	t.Helper()
	for _, e := range journeyEngines {
		t.Run(e.name, func(t *testing.T) {
			t.Parallel()
			fn(t, e)
		})
	}
}

// journeyBound returns ctx bounded by two minutes, scaled by coretest.Scale, for one call into the
// core, the delivery layer or the carrier; the bound is released when the test ends.
func journeyBound(t *testing.T, ctx context.Context) context.Context {
	t.Helper()
	bounded, cancel := context.WithTimeout(ctx, coretest.Scale(journeyCallTimeout))
	t.Cleanup(cancel)
	return bounded
}

var journeyHelperBuild struct {
	once    sync.Once
	program []byte
}

// journeyHelper returns the helper program built for the host's system and architecture. The
// first caller builds it under its own t; once that build has failed, every caller fails without
// building again.
func journeyHelper(t *testing.T) []byte {
	t.Helper()
	b := &journeyHelperBuild
	// A t.Fatal inside Do still marks the Once done, so a failed build is never retried.
	b.once.Do(func() { b.program = journeyBuild(t, journeyHelperPackage) })
	if len(b.program) == 0 {
		t.Fatal("the helper program was not built: the first case that needed it failed to build it, see that case's output")
	}
	return b.program
}

// journeyBuild builds the Go package pkg with CGO_ENABLED=0 for runtime.GOOS and runtime.GOARCH
// and returns the executable's bytes. A failed build fails the test with the build's output.
func journeyBuild(t *testing.T, pkg string) []byte {
	t.Helper()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("the host has no go on PATH, which builds the helper program: %v", err)
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(journeyBuildTimeout))
	defer cancel()
	var output bytes.Buffer
	cmd := exec.CommandContext(ctx, goTool, "build", "-o", filepath.Join(dir, "helper"), pkg)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err = cmd.Run(); err != nil {
		t.Fatalf("building %s for %s/%s: %v\n%s", pkg, runtime.GOOS, runtime.GOARCH, err, output.String())
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("opening the build directory: %v", err)
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile("helper")
	if err != nil {
		t.Fatalf("reading the built executable of %s: %v", pkg, err)
	}
	return data
}

// journeySocketPathLimit is the longest unix socket path the platform takes.
func journeySocketPathLimit() int {
	if runtime.GOOS == "darwin" {
		return 103
	}
	return 107
}

// journeySocketDir makes a directory named cs* directly under TMPDIR for credential.local's
// socket-dir and removes it when the test ends. It fails the test when a socket name of
// journeySocketNameLen characters would not fit after it.
func journeySocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cs")
	if err != nil {
		t.Fatalf("creating the socket directory: %v", err)
	}
	t.Cleanup(func() {
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			t.Errorf("removing the socket directory: %v", removeErr)
		}
	})
	if length := len(dir) + 1 + journeySocketNameLen; length > journeySocketPathLimit() {
		tmp := os.TempDir()
		t.Fatalf("a socket in %q would take %d bytes, over the platform's limit of %d: TMPDIR %q is %d bytes long; "+
			"set TMPDIR to a short directory such as <repository root>/.workflow/tmp/<short name>",
			dir, length, journeySocketPathLimit(), tmp, len(tmp))
	}
	return dir
}

// journeySentinels are the files every bed puts under Outside, by path relative to it.
var journeySentinels = map[string]string{
	"home/app/.gitconfig": "[user]\n\tname = sentinel\n",
	"notes.txt":           "outside the environment root\n",
	"etc/tool.conf":       "sentinel = true\n",
}

// journeyBed is one case's fixture: a database, a directory standing for the host, the helper
// program, a manual clock, a fake provider, a fake code hosting service and an event recorder,
// shared by every registry the case opens on it. WithoutDelivery and Modules may be changed before
// a registry is opened; each opening reads them anew.
type journeyBed struct {
	Engine journeyEngine
	// Dir holds the configuration and log files and the helper program file; it is not under Host,
	// and git never looks for a repository above it.
	Dir string
	// Host stands for the host's file system: Root and Outside are its two subdirectories.
	Host string
	// Root is the LocalSpec.Root of the case's local environments: an existing, empty directory
	// owned by the process.
	Root string
	// Outside holds the journeySentinels, which nothing the journeys do may change.
	Outside string
	// SocketDir is credential.local's socket-dir.
	SocketDir string
	// HelperFile is the helper program file credential.delivery's helper item names for
	// runtime.GOARCH.
	HelperFile string
	DSN        string
	// Clock is the clock of every registry opened on the bed. It starts at the real present and
	// moves forward only when the case advances it, which a case does only while no call is in
	// flight.
	Clock *clocktest.Manual
	// Provider is the fake OAuth provider, named journeyProvider in the configuration. It issues
	// one-hour access tokens, rotates refresh tokens and serves revocation.
	Provider *oauthtest.Provider
	// Hosting is the fake code hosting service. It accepts a password the Provider holds valid and
	// records every password it is shown, in HostingPasswords.
	Hosting *gittest.Server
	// Events records the credential and delivery events of every registry opened on the bed.
	Events *journeyEvents
	// WithoutDelivery leaves credential.delivery and credential.local out of the registries.
	WithoutDelivery bool
	// Modules are added to the registries, for instance a module declaring a credential kind.
	Modules []core.Module
	// ExpectedLogs are the records at WARN or above the case expects. Each registry's log is
	// checked against them when the registry closes or fails to start: a line that is not a JSON
	// record with a level fails the case, as does a record no entry matches and, on a close
	// before the case has failed, an entry that is not Optional and matches no record.
	ExpectedLogs []journeyLogExpect

	opened atomic.Int64

	mu        sync.Mutex
	passwords []string
}

// newJourneyBed prepares a bed on e with a fresh database, directories, provider and hosting
// service. The helper program is built first if no case has built it yet.
func newJourneyBed(t *testing.T, e journeyEngine) *journeyBed {
	t.Helper()
	program := journeyHelper(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolving the bed directory: %v", err)
	}
	host := filepath.Join(dir, "host")
	b := &journeyBed{
		Engine:     e,
		Dir:        dir,
		Host:       host,
		Root:       filepath.Join(host, "root"),
		Outside:    filepath.Join(host, "outside"),
		SocketDir:  journeySocketDir(t),
		HelperFile: filepath.Join(dir, "helper-"+runtime.GOARCH),
		DSN:        e.locate(t),
		Clock:      clocktest.New(time.Now()),
		Events:     newJourneyEvents(),
	}
	for _, d := range []string{b.Root, b.Outside} {
		if err = os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("creating %s: %v", d, err)
		}
	}
	for rel, content := range journeySentinels {
		path := filepath.Join(b.Outside, filepath.FromSlash(rel))
		if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("creating the directory of the sentinel %s: %v", rel, err)
		}
		if err = os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("writing the sentinel %s: %v", rel, err)
		}
	}
	if err = os.WriteFile(b.HelperFile, program, 0o600); err != nil {
		t.Fatalf("writing the helper program file: %v", err)
	}
	b.Provider = oauthtest.New(t, journeyCA, oauthtest.Options{AccessTTL: time.Hour, RotateRefresh: true, Revocation: true})
	b.Hosting = gittest.New(t, gittest.Options{Check: b.checkPassword})
	return b
}

func (b *journeyBed) checkPassword(_, password string) bool {
	b.mu.Lock()
	b.passwords = append(b.passwords, password)
	b.mu.Unlock()
	return b.Provider.TokenValid(password)
}

// HostingPasswords returns the passwords the hosting service has been shown, in order. A case
// compares them with tokens and reports only the outcome, never a password.
func (b *journeyBed) HostingPasswords() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.passwords)
}

func (b *journeyBed) document(logFile string) map[string]any {
	cred := map[string]any{
		"manager": map[string]any{"providers": []any{b.Provider.Entry(journeyProvider, journeyRedirect)}},
	}
	if !b.WithoutDelivery {
		cred["delivery"] = map[string]any{"helper": map[string]string{runtime.GOARCH: b.HelperFile}}
		cred["local"] = map[string]any{"host": journeyHost, "socket-dir": b.SocketDir, "stale-after": "0s"}
	}
	return map[string]any{
		"db": map[string]any{b.Engine.section: map[string]any{
			"dsn":            b.DSN,
			"encryption-key": journeyEncryptionKey,
		}},
		"log": map[string]any{"outputs": []any{
			map[string]any{"to": "file", "format": "json", "path": logFile},
		}},
		"credential": cred,
	}
}

// journeyRegistry is one running assembly on a bed: the database, log, tenant roster, event bus,
// transactional outbox, settings, the bed's clock, credential.manager, credential.delivery and
// credential.local, plus the bed's Modules.
type journeyRegistry struct {
	Credentials credential.Credentials
	Uses        credential.Uses
	Authorizer  credential.Authorizer
	// Deliveries and Locals are nil when the bed's WithoutDelivery was set; DeliveriesErr then holds
	// what resolving delivery.Deliveries answered.
	Deliveries    delivery.Deliveries
	DeliveriesErr error
	Locals        credlocal.Locals
	Catalog       tenant.Catalog
	Bus           event.Bus
	// LogFile holds the registry's log output as JSON lines.
	LogFile string

	bed       *journeyBed
	closeOnce sync.Once
	release   chan struct{}
	done      chan error
}

type journeyCapabilities struct {
	credentials   credential.Credentials
	uses          credential.Uses
	authorizer    credential.Authorizer
	deliveries    delivery.Deliveries
	deliveriesErr error
	locals        credlocal.Locals
	catalog       tenant.Catalog
	bus           event.Bus
}

// open starts a registry on the bed and returns it once every module has started. Close stops it;
// the test's end closes it too.
func (b *journeyBed) open(t *testing.T) *journeyRegistry {
	t.Helper()
	n := b.opened.Add(1)
	logFile := filepath.Join(b.Dir, fmt.Sprintf("log-%d.json", n))
	locator := filepath.Join(b.Dir, fmt.Sprintf("config-%d.json", n))
	body, err := json.Marshal(b.document(logFile))
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	if err = os.WriteFile(locator, body, 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}

	withDelivery := !b.WithoutDelivery
	modules := []core.Module{
		b.Engine.database(),
		log.Module(),
		catalog.Module(),
		memory.Module(),
		relay.Module(),
		settings.Module(),
		manager.Module(),
	}
	if withDelivery {
		modules = append(modules, delivery.Module(), credlocal.Module())
	}
	modules = append(modules, journeyEventModule(b.Events))
	modules = append(modules, b.Modules...)

	loading := core.New()
	loading.Register(jsonformat.Module())
	loading.Register(filesource.Module())
	loading.Register(core.Module{
		Name: "host",
		Resources: []any{config.HostIdentity{
			Prefix:         journeyConfigPrefix,
			DefaultLocator: (&url.URL{Scheme: "file", Path: locator}).String(),
		}},
	})
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(clock.Module())
	names := []string{clock.ModuleName}
	for _, m := range modules {
		loading.Register(m)
		reg.Register(m)
		names = append(names, m.Name)
	}
	var notices strings.Builder
	reader, err := config.LoadWith(t.Context(), loading, nil, config.LoadOptions{Stderr: &notices})
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}
	b.checkConfigNotices(t, notices.String())
	reg.Supply(reader, config.ModuleName)
	reg.Supply(b.Clock, clock.ModuleName)

	r := &journeyRegistry{
		LogFile: logFile,
		bed:     b,
		release: make(chan struct{}),
		done:    make(chan error, 1),
	}
	delivered := make(chan journeyCapabilities, 1)
	go func() {
		r.done <- reg.Drive(context.Background(), core.Drive{
			Depth:        core.StageStart,
			Participants: names,
			Action: func(_ context.Context, reg *core.Registry) error {
				caps, resolveErr := journeyResolve(reg, withDelivery)
				if resolveErr != nil {
					return resolveErr
				}
				delivered <- caps
				<-r.release
				return nil
			},
		})
	}()
	t.Cleanup(func() { r.Close(t) })

	bound := coretest.Scale(journeyStartTimeout)
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case caps := <-delivered:
		r.Credentials, r.Uses, r.Authorizer = caps.credentials, caps.uses, caps.authorizer
		r.Deliveries, r.DeliveriesErr, r.Locals = caps.deliveries, caps.deliveriesErr, caps.locals
		r.Catalog, r.Bus = caps.catalog, caps.bus
		return r
	case driveErr := <-r.done:
		r.closeOnce.Do(func() { journeyCheckLog(t, logFile, b.ExpectedLogs, false) })
		if driveErr == nil {
			driveErr = errors.New("the drive ended without delivering the capabilities")
		}
		t.Fatalf("starting the %s registry: %v", b.Engine.name, driveErr)
	case <-timer.C:
		t.Fatalf("the %s registry did not start within %s", b.Engine.name, bound)
	}
	return nil
}

// checkConfigNotices fails the test unless the loader reported where each of the bed's sensitive
// items takes its value from exactly once and printed nothing else.
func (b *journeyBed) checkConfigNotices(t *testing.T, notices string) {
	t.Helper()
	const prefix = `config: sensitive item "`
	const suffix = `" takes its value from `
	db := "db." + b.Engine.section + "."
	reported := map[string]int{
		db + "dsn": 0, db + "encryption-key": 0, db + "encryption-retired-keys": 0, manager.ModuleName + ".providers": 0,
	}
	for line := range strings.SplitSeq(strings.TrimSpace(notices), "\n") {
		if line == "" {
			continue
		}
		rest, hasPrefix := strings.CutPrefix(line, prefix)
		path, _, hasSuffix := strings.Cut(rest, suffix)
		if _, known := reported[path]; !hasPrefix || !hasSuffix || !known {
			t.Errorf("the configuration loader reported %q", line)
			continue
		}
		reported[path]++
	}
	for path, n := range reported {
		if n != 1 {
			t.Errorf("the configuration loader reported the source of %s %d times, want once", path, n)
		}
	}
}

func journeyResolve(reg *core.Registry, withDelivery bool) (journeyCapabilities, error) {
	var caps journeyCapabilities
	var err error
	if caps.credentials, err = core.Resolve[credential.Credentials](reg); err != nil {
		return journeyCapabilities{}, err
	}
	if caps.uses, err = core.Resolve[credential.Uses](reg); err != nil {
		return journeyCapabilities{}, err
	}
	if caps.authorizer, err = core.Resolve[credential.Authorizer](reg); err != nil {
		return journeyCapabilities{}, err
	}
	if caps.catalog, err = core.Resolve[tenant.Catalog](reg); err != nil {
		return journeyCapabilities{}, err
	}
	if caps.bus, err = core.Resolve[event.Bus](reg); err != nil {
		return journeyCapabilities{}, err
	}
	caps.deliveries, caps.deliveriesErr = core.Resolve[delivery.Deliveries](reg)
	if !withDelivery {
		return caps, nil
	}
	if caps.deliveriesErr != nil {
		return journeyCapabilities{}, caps.deliveriesErr
	}
	if caps.locals, err = core.Resolve[credlocal.Locals](reg); err != nil {
		return journeyCapabilities{}, err
	}
	return caps, nil
}

// Close stops the registry, running every module's Stop and Close, waits for it and checks its log
// with journeyCheckLog against the bed's ExpectedLogs, requiring the entries that are not Optional
// unless the test has failed by then; a failure to stop fails the test. It is safe to call more
// than once.
func (r *journeyRegistry) Close(t *testing.T) {
	t.Helper()
	r.closeOnce.Do(func() {
		close(r.release)
		bound := coretest.Scale(journeyStartTimeout)
		select {
		case err := <-r.done:
			if err != nil {
				t.Errorf("stopping the %s registry: %v", r.bed.Engine.name, err)
			}
		case <-time.After(bound):
			t.Errorf("the %s registry did not stop within %s", r.bed.Engine.name, bound)
		}
		journeyCheckLog(t, r.LogFile, r.bed.ExpectedLogs, !t.Failed())
	})
}

// journeyLogExpect is a log record at WARN or above that a case expects: one whose msg is Message
// and that carries every field of Fields with an equal value once both are encoded as JSON.
type journeyLogExpect struct {
	Message string
	Fields  map[string]any
	// Optional marks a record that timing decides whether the case causes, any number of times.
	Optional bool
}

func (e journeyLogExpect) matches(record map[string]any) bool {
	if record[slog.MessageKey] != e.Message {
		return false
	}
	for key, value := range e.Fields {
		encoded, err := json.Marshal(value)
		var want any
		if err != nil || json.Unmarshal(encoded, &want) != nil || !reflect.DeepEqual(record[key], want) {
			return false
		}
	}
	return true
}

// journeyCheckLog reads the JSON log file and fails the test, quoting the line, for each line that
// is not a record with a level and for each record at WARN or above that no entry of expected
// matches; it logs each record at WARN or above that an entry matches. With requireAll it also
// fails the test for each entry that is not Optional and matches no record of the file.
func journeyCheckLog(t *testing.T, file string, expected []journeyLogExpect, requireAll bool) {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Errorf("reading the log %s: %v", file, err)
		return
	}
	matched := make([]bool, len(expected))
	for raw := range strings.Lines(string(data)) {
		line := strings.TrimSuffix(raw, "\n")
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) != nil {
			t.Errorf("the log %s holds a line that is not a JSON record: %s", file, line)
			continue
		}
		var level slog.Level
		if text, ok := record[slog.LevelKey].(string); !ok || level.UnmarshalText([]byte(text)) != nil {
			t.Errorf("the log %s holds a record without a level: %s", file, line)
			continue
		}
		if level < slog.LevelWarn {
			continue
		}
		hit := false
		for i, e := range expected {
			if e.matches(record) {
				matched[i], hit = true, true
			}
		}
		if hit {
			t.Logf("the log %s holds a record at %s the case expects: %s", file, level, line)
		} else {
			t.Errorf("the log %s holds a record at %s the case does not expect: %s", file, level, line)
		}
	}
	for i, e := range expected {
		if requireAll && !e.Optional && !matched[i] {
			t.Errorf("the log %s holds no record the case expects: %q with %v", file, e.Message, e.Fields)
		}
	}
}

// journeyTenant registers the tenant id through the registry's roster unless it is registered
// already, and returns a context that belongs to it.
func journeyTenant(t *testing.T, r *journeyRegistry, id string) context.Context {
	t.Helper()
	name := id
	if !tenant.IsName(name) {
		name = "tenant-" + id
	}
	err := r.Catalog.Create(journeyBound(t, t.Context()), tenant.Tenant{ID: tenant.ID(id), Name: name, Status: tenant.StatusActive})
	if err != nil && !errors.Is(err, tenant.ErrTenantExists) {
		t.Fatalf("registering the tenant %q: %v", id, err)
	}
	ctx, err := r.Catalog.Enter(t.Context(), tenant.ID(id))
	if err != nil {
		t.Fatalf("entering the tenant %q: %v", id, err)
	}
	return ctx
}

// journeyGrant is one authorization through the fake provider's code flow.
type journeyGrant struct {
	Owner credential.Owner
	Name  string
	// Account is the account the user consents as at the provider.
	Account    string
	Unattended bool
	// Credential, when set, reauthorizes that credential instead of creating one.
	Credential string
}

// Authorize runs g through Authorizer.Begin, the fake provider's consent to the returned address
// and Authorizer.Complete, in ctx's tenant, and returns the credential Complete answers. A failure
// of any step fails the test.
func (r *journeyRegistry) Authorize(t *testing.T, ctx context.Context, g journeyGrant) credential.Credential {
	t.Helper()
	session, err := r.Authorizer.Begin(journeyBound(t, ctx), credential.AuthRequest{
		Provider:   journeyProvider,
		Flow:       credential.FlowCode,
		Name:       g.Name,
		CreatedBy:  g.Owner.User,
		Owner:      g.Owner,
		Unattended: g.Unattended,
		Credential: g.Credential,
	})
	if err != nil {
		t.Fatalf("beginning the authorization %q: %v", g.Name, err)
	}
	code := r.bed.Provider.ConsentURL(session.URL, g.Account)
	cred, err := r.Authorizer.Complete(journeyBound(t, ctx), g.Owner, session.State, code)
	if err != nil {
		t.Fatalf("completing the authorization %q (session %s): %v", g.Name, session.ID, err)
	}
	return cred
}

// journeyGitDropped reports whether a git command's environment leaves out the variable key, one
// through which the host's git configuration, credential helpers, proxies, certificate stores or
// home would reach git.
func journeyGitDropped(key string) bool {
	return strings.HasPrefix(key, "GIT_") || strings.HasPrefix(key, "SSL_CERT") ||
		strings.HasSuffix(key, "_proxy") || strings.HasSuffix(key, "_PROXY") ||
		key == "HOME" || key == "XDG_CONFIG_HOME"
}

// journeyGitEnv returns environ without the variables journeyGitDropped names, plus HOME=home,
// GIT_CONFIG_NOSYSTEM=1, GIT_TERMINAL_PROMPT=0 and GIT_CEILING_DIRECTORIES=ceiling. It sets no
// GIT_CONFIG_GLOBAL, so git reads the .gitconfig in home.
func journeyGitEnv(environ []string, home, ceiling string) []string {
	env := slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return journeyGitDropped(key)
	})
	return append(env,
		"HOME="+home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CEILING_DIRECTORIES="+ceiling,
	)
}

// GitHome is the HOME of every git command the bed runs: /home/app of the local environment
// rooted at Root.
func (b *journeyBed) GitHome() string {
	return filepath.Join(b.Root, "home", "app")
}

// GitEnv returns the environment of every git command the bed runs: the process environment
// through journeyGitEnv, with GitHome as HOME and the parent of Dir as the ceiling, so that git
// never reads the repository a TMPDIR inside a checkout lies in.
func (b *journeyBed) GitEnv() []string {
	return journeyGitEnv(os.Environ(), b.GitHome(), b.gitCeiling())
}

// gitCeiling is the parent of Dir: git ignores a ceiling that is the directory it starts in, and
// stops before entering one that lies above it.
func (b *journeyBed) gitCeiling() string {
	return filepath.Dir(b.Dir)
}

// journeyGitResult is how one git command ended.
type journeyGitResult struct {
	// Output is the command's standard output and standard error, interleaved.
	Output string
	// Err is nil when git exited with 0, and otherwise says how it ended.
	Err error
}

// RunGit runs the host's git with args in dir, which must lie under Dir, with GitEnv and a bound
// of two minutes, scaled by coretest.Scale. It fails the test when git is not on PATH, dir is not
// under Dir or git did not finish within the bound; any exit is returned.
func (b *journeyBed) RunGit(t *testing.T, dir string, args ...string) journeyGitResult {
	t.Helper()
	if rel, err := filepath.Rel(b.Dir, dir); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Fatalf("git would run in %s, which is not under the bed directory %s", dir, b.Dir)
	}
	gitTool, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("the host has no git on PATH, which this test runs: %v", err)
	}
	bound := coretest.Scale(journeyGitTimeout)
	ctx, cancel := context.WithTimeout(t.Context(), bound)
	defer cancel()
	cmd := exec.CommandContext(ctx, gitTool, args...)
	cmd.Dir = dir
	cmd.Env = b.GitEnv()
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("git %s did not finish within %s; output:\n%s", strings.Join(args, " "), bound, out)
	}
	return journeyGitResult{Output: string(out), Err: err}
}

// Git runs git as RunGit does and returns its output. It fails the test, with the output, unless
// git exits with 0.
func (b *journeyBed) Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	res := b.RunGit(t, dir, args...)
	if res.Err != nil {
		t.Fatalf("git %s in %s: %v; output:\n%s", strings.Join(args, " "), dir, res.Err, res.Output)
	}
	return res.Output
}

// journeyEventTypes are the event types journeyEvents records: the six credential events and the
// delivery failure.
var journeyEventTypes = []string{
	credential.EventCredentialChanged,
	credential.EventCredentialInvalidated,
	credential.EventCredentialExpiring,
	credential.EventCredentialWithdrawn,
	credential.EventRenewalFailed,
	credential.EventAccountChanged,
	delivery.EventDeliveryFailed,
}

// journeyEvent is one distinct event journeyEvents received.
type journeyEvent struct {
	ID       string
	Type     string
	TenantID string
	// Payload is the payload as it arrived; journeyPayload decodes it.
	Payload any
}

// journeyEvents records the journeyEventTypes of every registry opened on its bed, one entry per
// event identifier however often the event is delivered, in the order they first arrived. Safe for
// concurrent use.
type journeyEvents struct {
	mu     sync.Mutex
	seen   map[string]bool
	events []journeyEvent
	// arrived is closed and replaced on every new entry.
	arrived chan struct{}
}

func newJourneyEvents() *journeyEvents {
	return &journeyEvents{seen: map[string]bool{}, arrived: make(chan struct{})}
}

func (e *journeyEvents) record(_ context.Context, evt event.Event) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.seen[evt.ID] {
		return nil
	}
	e.seen[evt.ID] = true
	e.events = append(e.events, journeyEvent{ID: evt.ID, Type: evt.Type, TenantID: evt.TenantID, Payload: evt.Payload})
	close(e.arrived)
	e.arrived = make(chan struct{})
	return nil
}

// All returns every distinct event received so far.
func (e *journeyEvents) All() []journeyEvent {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.events)
}

// Count returns how many of the events received so far are of eventType and accepted by match; a
// nil match accepts every event.
func (e *journeyEvents) Count(eventType string, match func(journeyEvent) bool) int {
	n := 0
	for _, got := range e.All() {
		if got.Type == eventType && (match == nil || match(got)) {
			n++
		}
	}
	return n
}

// Wait returns the earliest event of eventType that match accepts, waiting for one for at most
// within, scaled by coretest.Scale; a nil match accepts every event. It fails the test, listing
// the events received, when none arrives.
func (e *journeyEvents) Wait(t *testing.T, eventType string, within time.Duration, match func(journeyEvent) bool) journeyEvent {
	t.Helper()
	bound := coretest.Scale(within)
	timer := time.NewTimer(bound)
	defer timer.Stop()
	for {
		e.mu.Lock()
		received := slices.Clone(e.events)
		arrived := e.arrived
		e.mu.Unlock()
		for _, got := range received {
			if got.Type == eventType && (match == nil || match(got)) {
				return got
			}
		}
		select {
		case <-arrived:
		case <-timer.C:
			seen := make([]string, 0, len(received))
			for _, got := range received {
				seen = append(seen, got.Type+" "+got.ID+" tenant "+got.TenantID)
			}
			t.Fatalf("no matching %s event arrived within %s; received: %q", eventType, bound, seen)
		}
	}
}

// journeyPayload decodes the payload of e into T with event.DecodePayload, failing the test when
// it does not decode.
func journeyPayload[T any](t *testing.T, e journeyEvent) T {
	t.Helper()
	var payload T
	if err := event.DecodePayload(e.Payload, &payload); err != nil {
		t.Fatalf("decoding the payload of the %s event %s: %v", e.Type, e.ID, err)
	}
	return payload
}

// journeyEventModule subscribes e to the journeyEventTypes on the registry's bus in its Init; the
// bus refuses a subscription made after the start stage.
func journeyEventModule(e *journeyEvents) core.Module {
	return core.Module{
		Name:     "journey.events",
		Requires: []core.Requirement{{Token: (*event.Bus)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return e, nil },
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			bus, err := core.Resolve[event.Bus](reg)
			if err != nil {
				return err
			}
			for _, eventType := range journeyEventTypes {
				bus.Subscribe(eventType, "journey.events", e.record)
			}
			return nil
		},
	}
}

// journeyEntry is what a tree snapshot records of one entry.
type journeyEntry struct {
	// Mode holds the entry's type and permission bits.
	Mode    fs.FileMode
	Size    int64
	ModTime time.Time
	// Digest is the SHA-256 of a regular file's content or of a symbolic link's target, empty for
	// any other entry.
	Digest string
}

// journeyTree maps the slash-separated path of every entry below a root to what was recorded of it.
type journeyTree map[string]journeyEntry

// journeySnapshot records every entry below root without following symbolic links, leaving out
// the subtree at exclude, a slash-separated path relative to root; an empty exclude leaves out
// nothing. A failure to read an entry fails the test.
func journeySnapshot(t *testing.T, root, exclude string) journeyTree {
	t.Helper()
	tree := journeyTree{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if exclude != "" && rel == exclude {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		entry := journeyEntry{Mode: info.Mode(), Size: info.Size(), ModTime: info.ModTime()}
		switch {
		case info.Mode().IsRegular():
			content, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			sum := sha256.Sum256(content)
			entry.Digest = hex.EncodeToString(sum[:])
		case info.Mode()&fs.ModeSymlink != 0:
			target, linkErr := os.Readlink(path)
			if linkErr != nil {
				return linkErr
			}
			sum := sha256.Sum256([]byte(target))
			entry.Digest = hex.EncodeToString(sum[:])
		}
		tree[rel] = entry
		return nil
	})
	if err != nil {
		t.Fatalf("taking a snapshot of %s: %v", root, err)
	}
	return tree
}

// journeyTreeDiff lists, sorted by path, one line for every path added, removed or changed from
// before to after, naming what changed; it is empty when the two are the same.
func journeyTreeDiff(before, after journeyTree) []string {
	var diff []string
	for path, was := range before {
		now, ok := after[path]
		switch {
		case !ok:
			diff = append(diff, path+": removed")
		case was.Mode != now.Mode:
			diff = append(diff, fmt.Sprintf("%s: mode %s, was %s", path, now.Mode, was.Mode))
		case was.Size != now.Size || was.Digest != now.Digest:
			diff = append(diff, fmt.Sprintf("%s: content changed (%d bytes, was %d)", path, now.Size, was.Size))
		case !was.ModTime.Equal(now.ModTime):
			diff = append(diff, fmt.Sprintf("%s: modified at %s, was %s", path, now.ModTime.Format(time.RFC3339Nano), was.ModTime.Format(time.RFC3339Nano)))
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			diff = append(diff, path+": added")
		}
	}
	slices.Sort(diff)
	return diff
}

// journeyFileOwner reads the uid that owns a file from its FileInfo; owner_unix_integration_test.go
// sets it, and it stays nil on a platform without file owners.
var journeyFileOwner func(fs.FileInfo) (uint32, bool)

// journeyOwner returns the uid that owns path, not following a final symbolic link. It fails the
// test when path cannot be read or the platform has no file owners.
func journeyOwner(t *testing.T, path string) uint32 {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	if journeyFileOwner == nil {
		t.Fatalf("%s/%s has no file owners to read", runtime.GOOS, runtime.GOARCH)
	}
	uid, ok := journeyFileOwner(info)
	if !ok {
		t.Fatalf("the file information of %s carries no owner", path)
	}
	return uid
}
