//go:build integration

// Package e2e runs the sandbox capability's journeys on the host's Docker daemon with the real
// supervisor and the real sandbox.manager, against SQLite and PostgreSQL.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	dbpostgres "github.com/vislake/speed/pkg/db/postgres"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/memory"
	"github.com/vislake/speed/pkg/event/outbox/relay"
	"github.com/vislake/speed/pkg/internal/dockertest"
	"github.com/vislake/speed/pkg/internal/pgpool/pgtest"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/docker"
	"github.com/vislake/speed/pkg/sandbox/manager"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

const (
	journeyEncryptionKey     = "sandbox-journey-tests-root-key-0123456789abcdef"
	journeyConfigPrefix      = "SPEEDSANDBOXJOURNEY"
	journeySupervisorPackage = "github.com/vislake/speed/pkg/sandbox/supervisor"
	// journeyMountSource is the mount source every bed declares, rooted at its MountRoot.
	journeyMountSource = "work"
	// journeyReconcileInterval is the smallest positive interval sandbox.manager accepts.
	journeyReconcileInterval = time.Second
	journeyPollInterval      = 100 * time.Millisecond
	// journeyImage is dockertest.Image in the complete form the images item requires.
	journeyImage = "docker.io/library/" + dockertest.Image
	// journeyMaxDeployments bounds the deployments alive at once: each brings up two networks, and
	// the daemon's default address pools run out at 31.
	journeyMaxDeployments = 4
	// journeyEchoService is the service name of the bed's call handler.
	journeyEchoService = "echo"
)

var journeyDeploymentSlots = make(chan struct{}, journeyMaxDeployments)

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
	path := filepath.Join(t.TempDir(), "sandbox.db")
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

var journeySupervisorBuild struct {
	once    sync.Once
	arch    string
	program []byte
}

// journeySupervisor returns the daemon's architecture and the supervisor built for it. The first
// caller builds it under its own t; once that build has failed, every caller fails without
// building again.
func journeySupervisor(t *testing.T) (arch string, program []byte) {
	t.Helper()
	b := &journeySupervisorBuild
	// A t.Fatal inside Do still marks the Once done, so a failed build is never retried.
	b.once.Do(func() {
		built := dockertest.Arch(t)
		b.program = dockertest.BuildLinux(t, journeySupervisorPackage, built)
		b.arch = built
	})
	if len(b.program) == 0 {
		t.Fatal("the supervisor was not built: the first case that needed it failed to build it, see that case's output")
	}
	return b.arch, b.program
}

// journeyIdentity is the run identity of the journeys' sandboxes: the test process's own, or
// 1000:1000 when the process runs as root.
func journeyIdentity() sandbox.User {
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid())
	if uid == 0 {
		uid, gid = 1000, 1000
	}
	return sandbox.User{UID: uid, GID: gid}
}

// journeyBed is one case's fixture: a database, a deployment name, the two networks, the mount
// source and the supervisor file, shared by every registry the case opens on it. Images,
// Settings, Outbox, Echo, ReconcileInterval and the event collectors may be changed before a
// registry is opened; each opening reads them anew.
type journeyBed struct {
	Engine          journeyEngine
	Dir             string
	DSN             string
	Deployment      string
	Network         string
	IsolatedNetwork string
	// MountRoot is the host directory of the mount source journeyMountSource, owned by User.
	MountRoot string
	User      sandbox.User
	Images    []string
	// Settings maps sandbox.manager setting items, named without the namespace, to the value
	// every registry writes to the global layer when it opens; the value has the item's type.
	Settings map[string]any
	// Outbox true assembles the transactional outbox, without which sandbox.manager publishes
	// no state event.
	Outbox bool
	// Echo true assembles a fresh journeyEchoHandler in every registry, as journeyRegistry.Echo.
	Echo bool
	// ReconcileInterval is the reconcile-interval every registry is configured with; zero takes
	// journeyReconcileInterval.
	ReconcileInterval time.Duration
	// ExpectedLogs are the records at WARN or above the case expects. Each registry's log is
	// checked against them when the registry closes or fails to start: a line that is not a JSON
	// record with a level fails the case, as does a record no entry matches and, on a close
	// before the case has failed, an entry that is not Optional and matches no record.
	ExpectedLogs []journeyLogExpect

	subscriptions  []journeySubscription
	supervisorArch string
	supervisorFile string
	opened         atomic.Int64

	mu       sync.Mutex
	logFiles []string
}

// newJourneyBed prepares a bed on e with a fresh database and deployment name. Whatever carries
// the deployment's label is removed from the daemon when the test ends.
func newJourneyBed(t *testing.T, e journeyEngine) *journeyBed {
	t.Helper()
	arch, program := journeySupervisor(t)
	dir := t.TempDir()
	journeyDeploymentSlots <- struct{}{}
	// Registered before Deployment, so the slot is freed only after the deployment's networks are
	// removed.
	t.Cleanup(func() { <-journeyDeploymentSlots })
	deployment := dockertest.Deployment(t)
	b := &journeyBed{
		Engine:          e,
		Dir:             dir,
		DSN:             e.locate(t),
		Deployment:      deployment,
		Network:         deployment + "-net",
		IsolatedNetwork: deployment + "-iso",
		MountRoot:       t.TempDir(),
		User:            journeyIdentity(),
		Images:          []string{journeyImage},
		Settings:        map[string]any{},
		supervisorArch:  arch,
		supervisorFile:  filepath.Join(dir, "supervisor-"+arch),
	}
	if os.Getuid() == 0 {
		if err := os.Chown(b.MountRoot, int(b.User.UID), int(b.User.GID)); err != nil {
			t.Fatalf("handing the mount source to %d:%d: %v", b.User.UID, b.User.GID, err)
		}
	}
	if err := os.WriteFile(b.supervisorFile, program, 0o600); err != nil {
		t.Fatalf("writing the supervisor file: %v", err)
	}
	return b
}

// declaration returns a declaration of journeyImage running as the bed's identity under the
// idempotency key.
func (b *journeyBed) declaration(key string) sandbox.Declaration {
	return sandbox.Declaration{IdempotencyKey: key, Image: journeyImage, User: b.User}
}

// LogFiles returns the log files of the registries opened so far, in the order they opened.
func (b *journeyBed) LogFiles() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.logFiles...)
}

func (b *journeyBed) reconcileInterval() time.Duration {
	if b.ReconcileInterval == 0 {
		return journeyReconcileInterval
	}
	return b.ReconcileInterval
}

func (b *journeyBed) document(logFile string) map[string]any {
	return map[string]any{
		"db": map[string]any{b.Engine.section: map[string]any{
			"dsn":            b.DSN,
			"encryption-key": journeyEncryptionKey,
		}},
		"log": map[string]any{"outputs": []any{
			map[string]any{"to": "file", "format": "json", "path": logFile},
		}},
		"sandbox": map[string]any{
			"manager": map[string]any{
				"images":             b.Images,
				"reconcile-interval": b.reconcileInterval().String(),
				"supervisor":         map[string]string{b.supervisorArch: b.supervisorFile},
			},
			"docker": map[string]any{
				"host":             os.Getenv("DOCKER_HOST"),
				"deployment":       b.Deployment,
				"mount-sources":    map[string]string{journeyMountSource: b.MountRoot},
				"network":          b.Network,
				"isolated-network": b.IsolatedNetwork,
				"isolation":        true,
				"pull":             "missing",
			},
		},
	}
}

// journeyDockerModule returns the sandbox.docker descriptor, which its package registers with the
// process registry and exports no constructor for.
func journeyDockerModule(t *testing.T) core.Module {
	t.Helper()
	m, ok := core.ProcessRegistry.Lookup(docker.ModuleName)
	if !ok {
		t.Fatalf("the process registry holds no %s module", docker.ModuleName)
	}
	return m
}

// journeyRegistry is one running assembly on a bed: the database, log, tenant roster, event bus,
// settings, sandbox.manager and sandbox.docker modules, plus what the bed turns on.
type journeyRegistry struct {
	Sandboxes sandbox.Sandboxes
	Runtime   sandbox.Runtime
	Catalog   tenant.Catalog
	Bus       event.Bus
	// Echo is the registry's own call handler; nil unless the bed's Echo is set.
	Echo *journeyEchoHandler
	// LogFile holds the registry's log output as JSON lines.
	LogFile string

	bed       *journeyBed
	closeOnce sync.Once
	release   chan struct{}
	done      chan error
}

type journeyCapabilities struct {
	sandboxes sandbox.Sandboxes
	runtime   sandbox.Runtime
	catalog   tenant.Catalog
	bus       event.Bus
}

// open starts a registry on the bed, writes the bed's settings through it and returns it once
// every module has started. Close stops it; the test's end closes it too.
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
	b.mu.Lock()
	b.logFiles = append(b.logFiles, logFile)
	b.mu.Unlock()
	values := maps.Clone(b.Settings)

	modules := []core.Module{
		b.Engine.database(),
		log.Module(),
		catalog.Module(),
		memory.Module(),
		settings.Module(),
		manager.Module(),
		journeyDockerModule(t),
	}
	if b.Outbox {
		modules = append(modules, relay.Module())
	}
	var echo *journeyEchoHandler
	if b.Echo {
		echo = &journeyEchoHandler{}
		modules = append(modules, journeyEchoModule(echo))
	}
	if len(b.subscriptions) > 0 {
		modules = append(modules, journeySubscriberModule(slices.Clone(b.subscriptions)))
	}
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
	names := make([]string, 0, len(modules))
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

	r := &journeyRegistry{
		Echo:    echo,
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
			Action: func(ctx context.Context, reg *core.Registry) error {
				caps, resolveErr := journeyResolve(ctx, reg, values)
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

	timer := time.NewTimer(coretest.Scale(5 * time.Minute))
	defer timer.Stop()
	select {
	case caps := <-delivered:
		r.Sandboxes, r.Runtime, r.Catalog, r.Bus = caps.sandboxes, caps.runtime, caps.catalog, caps.bus
		return r
	case driveErr := <-r.done:
		r.closeOnce.Do(func() { journeyCheckLog(t, logFile, b.ExpectedLogs, false) })
		if driveErr == nil {
			driveErr = errors.New("the drive ended without delivering the capabilities")
		}
		t.Fatalf("starting the %s registry: %v", b.Engine.name, driveErr)
	case <-timer.C:
		t.Fatalf("the %s registry did not start within %s", b.Engine.name, coretest.Scale(5*time.Minute))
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
		db + "dsn": 0, db + "encryption-key": 0, db + "encryption-retired-keys": 0, "sandbox.docker.registries": 0,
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

func journeyResolve(ctx context.Context, reg *core.Registry, values map[string]any) (journeyCapabilities, error) {
	store, err := core.Resolve[settings.Store](reg)
	if err != nil {
		return journeyCapabilities{}, err
	}
	for name, value := range values {
		if err = store.Set(ctx, settings.Write{
			Layer: settings.Global(), Key: manager.ModuleName + "." + name, Value: value, Actor: "journey",
		}); err != nil {
			return journeyCapabilities{}, fmt.Errorf("writing the setting %s: %w", name, err)
		}
	}
	var caps journeyCapabilities
	if caps.sandboxes, err = core.Resolve[sandbox.Sandboxes](reg); err != nil {
		return journeyCapabilities{}, err
	}
	if caps.runtime, err = core.Resolve[sandbox.Runtime](reg); err != nil {
		return journeyCapabilities{}, err
	}
	if caps.catalog, err = core.Resolve[tenant.Catalog](reg); err != nil {
		return journeyCapabilities{}, err
	}
	if caps.bus, err = core.Resolve[event.Bus](reg); err != nil {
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
		select {
		case err := <-r.done:
			if err != nil {
				t.Errorf("stopping the %s registry: %v", r.bed.Engine.name, err)
			}
		case <-time.After(coretest.Scale(5 * time.Minute)):
			t.Errorf("the %s registry did not stop within %s", r.bed.Engine.name, coretest.Scale(5*time.Minute))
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
	err := r.Catalog.Create(t.Context(), tenant.Tenant{ID: tenant.ID(id), Name: name, Status: tenant.StatusActive})
	if err != nil && !errors.Is(err, tenant.ErrTenantExists) {
		t.Fatalf("registering the tenant %q: %v", id, err)
	}
	ctx, err := r.Catalog.Enter(t.Context(), tenant.ID(id))
	if err != nil {
		t.Fatalf("entering the tenant %q: %v", id, err)
	}
	return ctx
}

// journeyCreate creates a sandbox from d and fails the test unless it is running.
func journeyCreate(t *testing.T, ctx context.Context, s sandbox.Sandboxes, d sandbox.Declaration) sandbox.Sandbox {
	t.Helper()
	createCtx, cancel := context.WithTimeout(ctx, coretest.Scale(5*time.Minute))
	defer cancel()
	sbx, err := s.Create(createCtx, d)
	if err != nil {
		t.Fatalf("creating the sandbox %q: %v", d.IdempotencyKey, err)
	}
	if sbx.State != sandbox.StateRunning {
		t.Fatalf("the created sandbox %q is %s, want %s", d.IdempotencyKey, sbx.State, sandbox.StateRunning)
	}
	return sbx
}

// journeyGet returns the sandbox's current state.
func journeyGet(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string) sandbox.Sandbox {
	t.Helper()
	getCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
	defer cancel()
	sbx, err := s.Get(getCtx, sandboxID)
	if err != nil {
		t.Fatalf("querying the sandbox %s: %v", sandboxID, err)
	}
	return sbx
}

// journeyCommand returns the command's current state.
func journeyCommand(t *testing.T, ctx context.Context, s sandbox.Sandboxes, commandID string) sandbox.Command {
	t.Helper()
	queryCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
	defer cancel()
	c, err := s.Command(queryCtx, commandID)
	if err != nil {
		t.Fatalf("querying the command %s: %v", commandID, err)
	}
	return c
}

// journeyWaitCommand polls the command until it has finished and returns it; it fails the test
// when the command is still running after within, scaled by coretest.Scale.
func journeyWaitCommand(t *testing.T, ctx context.Context, s sandbox.Sandboxes, commandID string, within time.Duration) sandbox.Command {
	t.Helper()
	bound := coretest.Scale(within)
	deadline := time.Now().Add(bound)
	for {
		c := journeyCommand(t, ctx, s, commandID)
		if c.State == sandbox.CommandFinished {
			return c
		}
		if time.Now().After(deadline) {
			t.Fatalf("the command %s %q is still %s after %s", commandID, c.Argv, c.State, bound)
		}
		time.Sleep(journeyPollInterval)
	}
}

// journeyReadOutput follows one stream of the command from offset 0 until the command has finished
// and its output is read, and returns it; it fails the test when that takes longer than within,
// scaled by coretest.Scale.
func journeyReadOutput(t *testing.T, ctx context.Context, s sandbox.Sandboxes, commandID string, stream sandbox.Stream, within time.Duration) string {
	t.Helper()
	readCtx, cancel := context.WithTimeout(ctx, coretest.Scale(within))
	defer cancel()
	r, err := s.Output(readCtx, commandID, sandbox.OutputQuery{Stream: stream, Follow: true})
	if err != nil {
		t.Fatalf("opening the %s of the command %s: %v", stream, commandID, err)
	}
	defer func() { _ = r.Close() }()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("reading the %s of the command %s (%d bytes read): %v", stream, commandID, len(data), err)
	}
	return string(data)
}

// journeyResult is what a short command left: its two streams and its finished record.
type journeyResult struct {
	Stdout  string
	Stderr  string
	Command sandbox.Command
}

// journeyRun runs argv in the sandbox, reads both streams to the end and returns them with the
// finished command. The whole run is bounded by two minutes, scaled by coretest.Scale.
func journeyRun(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string, argv ...string) journeyResult {
	t.Helper()
	runCtx, cancel := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
	defer cancel()
	c, err := s.Run(runCtx, sandboxID, sandbox.CommandSpec{Argv: argv})
	if err != nil {
		t.Fatalf("running %q in the sandbox %s: %v", argv, sandboxID, err)
	}
	stdout := journeyReadOutput(t, ctx, s, c.ID, sandbox.Stdout, 2*time.Minute)
	stderr := journeyReadOutput(t, ctx, s, c.ID, sandbox.Stderr, time.Minute)
	return journeyResult{
		Stdout:  stdout,
		Stderr:  stderr,
		Command: journeyWaitCommand(t, ctx, s, c.ID, time.Minute),
	}
}

// journeyReadFile returns the content of the file at path in the sandbox.
func journeyReadFile(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID, path string) string {
	t.Helper()
	readCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
	defer cancel()
	r, err := s.ReadFile(readCtx, sandboxID, path)
	if err != nil {
		t.Fatalf("opening %s in the sandbox %s: %v", path, sandboxID, err)
	}
	defer func() { _ = r.Close() }()
	var buf bytes.Buffer
	if _, err = io.Copy(&buf, r); err != nil {
		t.Fatalf("reading %s in the sandbox %s: %v", path, sandboxID, err)
	}
	return buf.String()
}

// journeyObserved returns the compute instances the runtime reports, by sandbox identifier.
func journeyObserved(t *testing.T, rt sandbox.Runtime) map[string]sandbox.Observed {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(time.Minute))
	defer cancel()
	observed, err := rt.Observe(ctx)
	if err != nil {
		t.Fatalf("observing the runtime: %v", err)
	}
	out := make(map[string]sandbox.Observed, len(observed))
	for _, o := range observed {
		out[o.SandboxID] = o
	}
	return out
}

// journeyEchoHandler is the sandbox.CallHandler of journeyEchoService: it answers every request
// with a JSON-encoded journeyEchoAnswer and records the call. Safe for concurrent use.
type journeyEchoHandler struct {
	mu    sync.Mutex
	calls []journeyEchoCall
}

// journeyEchoCall is one call the echo handler took.
type journeyEchoCall struct {
	SandboxID string
	// Tenant is the tenant HandleCall's context carried; empty when it carried none.
	Tenant  string
	Request []byte
}

// journeyEchoAnswer is the echo handler's answer. Request is the request body as a JSON string, so
// bytes that are not UTF-8 come back replaced.
type journeyEchoAnswer struct {
	Request   string `json:"request"`
	SandboxID string `json:"sandbox_id"`
	Tenant    string `json:"tenant"`
}

func (*journeyEchoHandler) Service() string { return journeyEchoService }

func (h *journeyEchoHandler) HandleCall(ctx context.Context, sandboxID string, request []byte) ([]byte, error) {
	id, _ := tenant.FromContext(ctx)
	h.mu.Lock()
	h.calls = append(h.calls, journeyEchoCall{SandboxID: sandboxID, Tenant: string(id), Request: bytes.Clone(request)})
	h.mu.Unlock()
	return json.Marshal(journeyEchoAnswer{Request: string(request), SandboxID: sandboxID, Tenant: string(id)})
}

// Calls returns the calls taken so far, in the order they arrived.
func (h *journeyEchoHandler) Calls() []journeyEchoCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.calls)
}

func journeyEchoModule(h *journeyEchoHandler) core.Module {
	return core.Module{
		Name:     "journey.echo",
		Provides: []core.Provision{{Token: (*sandbox.CallHandler)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return h, nil },
	}
}

// journeySubscription is a subscriber every registry opened on a bed registers in its Init; the
// bus refuses a subscription made after the start stage.
type journeySubscription struct {
	eventType string
	name      string
	handler   func(caps journeyCapabilities) event.Handler
}

// journeySubscriberModule subscribes subs on the registry's bus, each handler built on the
// registry's sandboxes and tenant roster.
func journeySubscriberModule(subs []journeySubscription) core.Module {
	return core.Module{
		Name: "journey.subscribers",
		Requires: []core.Requirement{
			{Token: (*event.Bus)(nil)},
			{Token: (*sandbox.Sandboxes)(nil)},
			{Token: (*tenant.Catalog)(nil)},
		},
		New: func(context.Context, *core.Registry) (any, error) { return subs, nil },
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			var caps journeyCapabilities
			var err error
			if caps.bus, err = core.Resolve[event.Bus](reg); err != nil {
				return err
			}
			if caps.sandboxes, err = core.Resolve[sandbox.Sandboxes](reg); err != nil {
				return err
			}
			if caps.catalog, err = core.Resolve[tenant.Catalog](reg); err != nil {
				return err
			}
			for _, s := range subs {
				caps.bus.Subscribe(s.eventType, s.name, s.handler(caps))
			}
			return nil
		},
	}
}

// journeyEventLook is a case's look at a sandbox at the moment one of its state events first
// arrives. ctx belongs to the event's tenant and is bounded by the outbox's publish bound of one
// minute; s is the receiving registry's.
type journeyEventLook func(ctx context.Context, s sandbox.Sandboxes, evt journeyStateEvent) string

// journeyLookState is a journeyEventLook that reports the sandbox's state through Get, or Get's
// error prefixed with "error: ".
func journeyLookState(ctx context.Context, s sandbox.Sandboxes, evt journeyStateEvent) string {
	sbx, err := s.Get(ctx, evt.Changed.SandboxID)
	if err != nil {
		return "error: " + err.Error()
	}
	return string(sbx.State)
}

// journeyStateEvent is one distinct state event a collector received.
type journeyStateEvent struct {
	ID       string
	Type     string
	TenantID string
	Changed  sandbox.StateChanged
	// Look is what the collector's look reported on the first delivery; empty without a look.
	Look string
	// Err is why the payload could not be decoded or the tenant could not be entered.
	Err error
}

// journeyStateEvents collects the three state events of every registry opened on its bed, one entry
// per event identifier however often the event is delivered, in the order they first arrived.
// Safe for concurrent use.
type journeyStateEvents struct {
	look journeyEventLook

	mu     sync.Mutex
	seen   map[string]bool
	events []journeyStateEvent
	next   int
	// arrived is closed and replaced on every new entry.
	arrived chan struct{}
}

// CollectStateEvents subscribes a collector, under name, to the three state event types in every
// registry opened on the bed from now on, and returns it. look, when not nil, runs once per
// distinct event before it is recorded. Events reach it only when the bed's Outbox is set.
func (b *journeyBed) CollectStateEvents(name string, look journeyEventLook) *journeyStateEvents {
	c := &journeyStateEvents{look: look, seen: map[string]bool{}, arrived: make(chan struct{})}
	for _, eventType := range []string{sandbox.EventStateSuspended, sandbox.EventStateResumed, sandbox.EventStateDestroyed} {
		b.subscriptions = append(b.subscriptions, journeySubscription{eventType: eventType, name: name, handler: c.handler})
	}
	return c
}

func (c *journeyStateEvents) handler(caps journeyCapabilities) event.Handler {
	return func(ctx context.Context, evt event.Event) error {
		c.mu.Lock()
		if c.seen[evt.ID] {
			c.mu.Unlock()
			return nil
		}
		c.seen[evt.ID] = true
		c.mu.Unlock()

		got := journeyStateEvent{ID: evt.ID, Type: evt.Type, TenantID: evt.TenantID}
		if err := event.DecodePayload(evt.Payload, &got.Changed); err != nil {
			got.Err = fmt.Errorf("decoding the payload: %w", err)
		} else if c.look != nil {
			lookCtx, err := caps.catalog.Enter(ctx, tenant.ID(evt.TenantID))
			if err != nil {
				got.Err = fmt.Errorf("entering the tenant %q: %w", evt.TenantID, err)
			} else {
				got.Look = c.look(lookCtx, caps.sandboxes, got)
			}
		}

		c.mu.Lock()
		c.events = append(c.events, got)
		close(c.arrived)
		c.arrived = make(chan struct{})
		c.mu.Unlock()
		return nil
	}
}

// All returns every distinct event received so far, taken or not.
func (c *journeyStateEvents) All() []journeyStateEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.events)
}

// Next takes the earliest event not taken yet, waiting for one for at most within, scaled by
// coretest.Scale. It fails the test when none arrives or the event carries an Err.
func (c *journeyStateEvents) Next(t *testing.T, within time.Duration) journeyStateEvent {
	t.Helper()
	return c.take(t, "", within)
}

// NextOfType takes events until one of eventType, waiting for it for at most within, scaled by
// coretest.Scale; the events of other types it passes are taken too. It fails the test when none
// arrives or the event carries an Err.
func (c *journeyStateEvents) NextOfType(t *testing.T, eventType string, within time.Duration) journeyStateEvent {
	t.Helper()
	return c.take(t, eventType, within)
}

func (c *journeyStateEvents) take(t *testing.T, eventType string, within time.Duration) journeyStateEvent {
	t.Helper()
	bound := coretest.Scale(within)
	timer := time.NewTimer(bound)
	defer timer.Stop()
	for {
		c.mu.Lock()
		for c.next < len(c.events) {
			got := c.events[c.next]
			c.next++
			if eventType == "" || got.Type == eventType {
				c.mu.Unlock()
				if got.Err != nil {
					t.Fatalf("the state event %s %s: %v", got.Type, got.ID, got.Err)
				}
				return got
			}
		}
		arrived := c.arrived
		c.mu.Unlock()
		select {
		case <-arrived:
		case <-timer.C:
			want := "state event"
			if eventType != "" {
				want = eventType + " event"
			}
			t.Fatalf("no further %s arrived within %s; received so far: %+v", want, bound, c.All())
		}
	}
}

// journeyCall runs sandbox.CallPath for service in the sandbox with body on its standard input,
// and returns its two streams and its finished record, whose ExitCode is call's. The whole run is
// bounded by two minutes, scaled by coretest.Scale.
func journeyCall(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID, service string, body []byte) journeyResult {
	t.Helper()
	runCtx, cancel := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
	defer cancel()
	argv := []string{sandbox.CallPath, service}
	c, err := s.Run(runCtx, sandboxID, sandbox.CommandSpec{Argv: argv, Stdin: true})
	if err != nil {
		t.Fatalf("running %q in the sandbox %s: %v", argv, sandboxID, err)
	}
	if _, err = s.WriteInput(runCtx, c.ID, bytes.NewReader(body), true); err != nil {
		t.Fatalf("writing the request to the command %s %q: %v", c.ID, argv, err)
	}
	stdout := journeyReadOutput(t, ctx, s, c.ID, sandbox.Stdout, 2*time.Minute)
	stderr := journeyReadOutput(t, ctx, s, c.ID, sandbox.Stderr, time.Minute)
	return journeyResult{
		Stdout:  stdout,
		Stderr:  stderr,
		Command: journeyWaitCommand(t, ctx, s, c.ID, time.Minute),
	}
}

// TestHarnessRunsACommand checks that the harness runs a command and reads a file in a sandbox on
// the real daemon, and that destroying the sandbox removes its compute instance.
func TestHarnessRunsACommand(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		const content = "written on the host\n"
		if err := os.WriteFile(filepath.Join(bed.MountRoot, "hello.txt"), []byte(content), 0o644); err != nil {
			t.Fatalf("writing the file in the mount source: %v", err)
		}
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")

		d := bed.declaration("harness")
		d.Mounts = []sandbox.Mount{{Source: journeyMountSource, Target: "/work"}}
		sbx := journeyCreate(t, ctx, reg.Sandboxes, d)

		got := journeyRun(t, ctx, reg.Sandboxes, sbx.ID, "true")
		if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 0 {
			t.Errorf("true finished with reason %q and exit code %d, want %q and 0",
				got.Command.Reason, got.Command.ExitCode, sandbox.ReasonExited)
		}
		if read := journeyReadFile(t, ctx, reg.Sandboxes, sbx.ID, "/work/hello.txt"); read != content {
			t.Errorf("reading the mounted file gave %q, want %q", read, content)
		}

		if _, ok := journeyObserved(t, reg.Runtime)[sbx.ID]; !ok {
			t.Fatalf("the runtime does not report the sandbox %s before it is destroyed", sbx.ID)
		}
		destroyCtx, cancelDestroy := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
		defer cancelDestroy()
		if err := reg.Sandboxes.Destroy(destroyCtx, sbx.ID); err != nil {
			t.Fatalf("destroying the sandbox: %v", err)
		}
		if o, ok := journeyObserved(t, reg.Runtime)[sbx.ID]; ok {
			t.Errorf("the runtime still reports the destroyed sandbox %s (running %t)", sbx.ID, o.Running)
		}
		if strings.TrimSpace(got.Stderr) != "" {
			t.Errorf("true wrote to standard error: %q", got.Stderr)
		}
	})
}

// TestHarnessEchoHandlerAnswers checks that the bed's echo handler answers a request sent through
// sandbox.CallPath from a sandbox that declares Calls.
func TestHarnessEchoHandlerAnswers(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		bed.Echo = true
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")

		d := bed.declaration("echo")
		d.Calls = true
		sbx := journeyCreate(t, ctx, reg.Sandboxes, d)

		body := []byte(`{"ask":"harness"}`)
		got := journeyCall(t, ctx, reg.Sandboxes, sbx.ID, journeyEchoService, body)
		if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 0 {
			t.Fatalf("call finished with reason %q and exit code %d, want %q and 0; standard error: %q",
				got.Command.Reason, got.Command.ExitCode, sandbox.ReasonExited, got.Stderr)
		}
		var answer journeyEchoAnswer
		if err := json.Unmarshal([]byte(got.Stdout), &answer); err != nil {
			t.Fatalf("decoding the answer %q: %v", got.Stdout, err)
		}
		want := journeyEchoAnswer{Request: string(body), SandboxID: sbx.ID, Tenant: "acme"}
		if answer != want {
			t.Errorf("the answer is %+v, want %+v", answer, want)
		}
		calls := reg.Echo.Calls()
		if len(calls) != 1 || calls[0].SandboxID != sbx.ID || calls[0].Tenant != "acme" || !bytes.Equal(calls[0].Request, body) {
			t.Errorf("the handler recorded %+v, want one call from %s under acme with %q", calls, sbx.ID, body)
		}
	})
}

// TestHarnessReceivesStateEvents checks that a collector on a bed with the outbox receives the
// sandbox's suspension and destruction events with their tenant and payload.
func TestHarnessReceivesStateEvents(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		bed.Outbox = true
		events := bed.CollectStateEvents("harness", journeyLookState)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		sbx := journeyCreate(t, ctx, reg.Sandboxes, bed.declaration("events"))

		suspendCtx, cancelSuspend := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
		defer cancelSuspend()
		if err := reg.Sandboxes.Suspend(suspendCtx, sbx.ID, sandbox.SuspendOptions{}); err != nil {
			t.Fatalf("suspending the sandbox: %v", err)
		}
		got := events.Next(t, time.Minute)
		want := sandbox.StateChanged{SandboxID: sbx.ID, Reason: sandbox.SuspendRequested}
		if got.Type != sandbox.EventStateSuspended || got.TenantID != "acme" || got.Changed != want {
			t.Errorf("the first state event is %+v, want %s under acme with %+v", got, sandbox.EventStateSuspended, want)
		}
		if got.Look != string(sandbox.StateSuspended) {
			t.Errorf("the sandbox looked %q when the suspension event arrived, want %q", got.Look, sandbox.StateSuspended)
		}

		destroyCtx, cancelDestroy := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
		defer cancelDestroy()
		if err := reg.Sandboxes.Destroy(destroyCtx, sbx.ID); err != nil {
			t.Fatalf("destroying the sandbox: %v", err)
		}
		got = events.NextOfType(t, sandbox.EventStateDestroyed, time.Minute)
		if got.TenantID != "acme" || got.Changed != (sandbox.StateChanged{SandboxID: sbx.ID}) {
			t.Errorf("the destruction event is %+v, want one under acme for %s with no reason", got, sbx.ID)
		}
	})
}
