//go:build integration

// Package sandboxed runs the credential capability's sandbox journeys on the host's Docker daemon,
// with the real sandbox and credential modules, against SQLite and PostgreSQL.
package sandboxed

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/audit/journal"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/gittest"
	"github.com/vislake/speed/pkg/credential/internal/sshtest"
	credmanager "github.com/vislake/speed/pkg/credential/manager"
	credsandbox "github.com/vislake/speed/pkg/credential/sandbox"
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
	sandboxmanager "github.com/vislake/speed/pkg/sandbox/manager"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

const (
	credEncryptionKey     = "credential-journey-tests-root-key-0123456789abcdef"
	credConfigPrefix      = "SPEEDCREDJOURNEY"
	credSupervisorPackage = "github.com/vislake/speed/pkg/sandbox/supervisor"
	credHelperPackage     = "github.com/vislake/speed/pkg/credential/helper"
	// credImageBase is alpine/git pinned by the digest of its index. It declares VOLUME /git, and
	// /git, owned by root, is its working directory, so commands run in sandbox.ScratchDir.
	credImageBase = "alpine/git@sha256:6b1d697616ee661cada7b2eb3e46202087ccb6aa14cdee2b316b3cf0f2930d06"
	// credMountSource is the sandbox.docker mount source rooted at the bed's Root, which is also
	// credential.manager's directory-root.
	credMountSource = "credentials"
	// credReconcileInterval is the smallest positive interval sandbox.manager accepts.
	credReconcileInterval = time.Second
	credPollInterval      = 100 * time.Millisecond
	// credMaxDeployments bounds the deployments alive at once: each brings up two networks, and the
	// daemon's default address pools run out at 31.
	credMaxDeployments = 4
	// credEventsSubscriber is the subscriber name of the bed's event collector.
	credEventsSubscriber = "journey.events"
)

// credSettingFloor holds the lowest values the modules accept for the intervals and leases the
// journeys wait on; every bed starts with them.
var credSettingFloor = map[string]any{
	sandboxmanager.ModuleName + ".lease-duration": 10 * time.Second,
	credmanager.ModuleName + ".renew-interval":    10 * time.Second,
	credmanager.ModuleName + ".scan-interval":     10 * time.Second,
	credmanager.ModuleName + ".lease-duration":    10 * time.Second,
	delivery.ModuleName + ".converge-interval":    10 * time.Second,
	delivery.ModuleName + ".lease-duration":       10 * time.Second,
}

// credCollectedEvents are the event types every bed's collector subscribes to.
var credCollectedEvents = []string{
	credential.EventCredentialChanged,
	credential.EventCredentialInvalidated,
	credential.EventCredentialExpiring,
	credential.EventCredentialWithdrawn,
	credential.EventRenewalFailed,
	credential.EventAccountChanged,
	sandbox.EventStateSuspended,
	sandbox.EventStateResumed,
	sandbox.EventStateDestroyed,
}

// credImageTools maps a path in the test image to the Go package, relative to this directory, built
// once per test process for the daemon's architecture and placed there.
var credImageTools = map[string]string{}

var credDeploymentSlots = make(chan struct{}, credMaxDeployments)

// credEngine is one database the journeys run against.
type credEngine struct {
	name     string
	database func() core.Module
	section  string
	locate   func(t *testing.T) string
}

var credEngines = []credEngine{
	{name: "sqlite", database: sqlite.Module, section: "sqlite", locate: credSQLiteFile},
	{name: "postgres", database: dbpostgres.Module, section: "postgres", locate: pgtest.Acquire},
}

// credSQLiteFile returns a DSN for a SQLite file under the test's temporary directory, so that every
// registry opened on it reads the same database.
func credSQLiteFile(t *testing.T) string {
	path := filepath.Join(t.TempDir(), "credential.db")
	return fmt.Sprintf("%s?_busy_timeout=%d", path, coretest.Scale(30*time.Second).Milliseconds())
}

// forEachCredEngine runs fn as a parallel subtest named after each engine.
func forEachCredEngine(t *testing.T, fn func(t *testing.T, e credEngine)) {
	t.Helper()
	for _, e := range credEngines {
		t.Run(e.name, func(t *testing.T) {
			t.Parallel()
			fn(t, e)
		})
	}
}

// credBuilds holds the programs built once per test process for the daemon's architecture.
var credBuilds struct {
	once       sync.Once
	arch       string
	supervisor []byte
	helper     []byte
	tools      map[string][]byte
}

// credBuildCounts counts credBuildLinux's builds by Go package and credBuildImage's by test.
var credBuildCounts sync.Map

// credBuildCount adds n to the count of key in credBuildCounts and returns the sum.
func credBuildCount(key any, n int64) int64 {
	count, _ := credBuildCounts.LoadOrStore(key, new(atomic.Int64))
	return count.(*atomic.Int64).Add(n)
}

// credBuildLinux builds pkg for arch with dockertest.BuildLinux and counts the build.
func credBuildLinux(t *testing.T, pkg, arch string) []byte {
	t.Helper()
	credBuildCount(pkg, 1)
	return dockertest.BuildLinux(t, pkg, arch)
}

// credBuildImage builds files onto credImageBase with dockertest.BuildImage, counts the build under
// t and returns the image's complete reference.
func credBuildImage(t *testing.T, files map[string][]byte) string {
	t.Helper()
	credBuildCount(t, 1)
	return "docker.io/library/" + dockertest.BuildImage(t, credImageBase, files) + ":latest"
}

// credPrograms returns the daemon's architecture with the supervisor, the helper program and the
// tools of credImageTools, which the first caller builds; once that has failed, every caller fails.
func credPrograms(t *testing.T) (arch string, supervisor, helper []byte, tools map[string][]byte) {
	t.Helper()
	b := &credBuilds
	// A t.Fatal inside Do still marks the Once done, so a failed build is never retried.
	b.once.Do(func() {
		built := dockertest.Arch(t)
		b.supervisor = credBuildLinux(t, credSupervisorPackage, built)
		b.helper = credBuildLinux(t, credHelperPackage, built)
		b.tools = make(map[string][]byte, len(credImageTools))
		for path, pkg := range credImageTools {
			b.tools[path] = credBuildLinux(t, pkg, built)
		}
		b.arch = built
	})
	if b.arch == "" {
		t.Fatal("the supervisor, the helper program and the image tools were not built: the first case that needed them failed to build them, see that case's output")
	}
	return b.arch, b.supervisor, b.helper, b.tools
}

// credIdentity returns the test process's uid and gid, the run identity of every sandbox. A process
// running as root fails the test.
func credIdentity(t *testing.T) sandbox.User {
	t.Helper()
	uid, gid := os.Getuid(), os.Getgid()
	if uid == 0 {
		t.Fatal("the journeys must not run as root: the sandboxes run as the test process's uid and gid, " +
			"which own the directory root and must equal the run identity of a directory credential's plan")
	}
	return sandbox.User{UID: uint32(uid), GID: uint32(gid)}
}

// credPasswd returns the test image's /etc/passwd: root and the run identity, whose home is
// sandbox.ScratchDir. ssh refuses to run for a uid without an entry.
func credPasswd(u sandbox.User) []byte {
	return fmt.Appendf(nil, "root:x:0:0:root:/root:/bin/sh\njourney:x:%d:%d:journey:%s:/bin/sh\n",
		u.UID, u.GID, sandbox.ScratchDir)
}

// credBed is one case's fixture: a database, a test image, a deployment name with its two networks,
// the directory root that is also the sandboxes' mount source, and the program files, shared by
// every registry the case opens on it. The exported fields other than the identifiers may be changed
// before a registry is opened; each opening reads them anew.
type credBed struct {
	Engine          credEngine
	Dir             string
	DSN             string
	Deployment      string
	Network         string
	IsolatedNetwork string
	// Root is credential.manager's directory-root and the host directory of the mount source
	// credMountSource.
	Root string
	User sandbox.User
	// Image is the bed's test image in the complete form the sandbox images item requires.
	Image string
	// Settings maps a setting key, <module>.<item>, to the value every registry writes to the global
	// layer when it opens; the value has the item's type. It starts with credSettingFloor.
	Settings map[string]any
	// Providers are the items of credential.manager's providers, as oauthtest's Provider.Entry
	// returns them.
	Providers []map[string]any
	// KindConfig is credential.manager's kinds item. It starts with the image of the kind faketool
	// set to Image.
	KindConfig map[string]map[string]any
	// Kinds are declared as resources of the bed's test module.
	Kinds []credential.Kind
	// Roster is the memberships and accounts the bed's test module delivers to every registry.
	Roster *credRoster
	// Events collects the credential events and the sandbox state events of every registry.
	Events *credEvents

	supervisorArch string
	supervisorFile string
	helperFile     string
	opened         atomic.Int64

	mu       sync.Mutex
	logFiles []string
	expected []credLogExpectation
}

// credLogExpectation accepts a line of a registry log file at level WARN or above whose level,
// module and message equal Level, Module and Msg and which carries each of Attrs as a string
// attribute with that value.
type credLogExpectation struct {
	Level  slog.Level
	Module string
	Msg    string
	Attrs  map[string]string
	// Why says what the case does that writes the line; the accepted line is logged with it.
	Why string
}

func (e credLogExpectation) accepts(level slog.Level, entry map[string]any) bool {
	if level != e.Level || entry[log.ModuleAttrKey] != e.Module || entry[slog.MessageKey] != e.Msg {
		return false
	}
	for key, want := range e.Attrs {
		if got, ok := entry[key].(string); !ok || got != want {
			return false
		}
	}
	return true
}

// credInvalidatedLog accepts credential.manager's warning that the credential became invalid for
// reason.
func credInvalidatedLog(credentialID, reason, why string) credLogExpectation {
	return credLogExpectation{
		Level:  slog.LevelWarn,
		Module: credmanager.ModuleName,
		Msg:    credmanager.ModuleName + ": a credential became invalid",
		Attrs:  map[string]string{"credential_id": credentialID, "reason": reason},
		Why:    why,
	}
}

// newCredBed prepares a bed on e with a fresh database, test image and deployment name. Whatever
// carries the deployment's label is removed from the daemon when the test ends, and the image after
// it.
func newCredBed(t *testing.T, e credEngine) *credBed {
	t.Helper()
	arch, supervisor, helper, tools := credPrograms(t)
	user := credIdentity(t)
	files := map[string][]byte{"/etc/passwd": credPasswd(user)}
	maps.Copy(files, tools)
	// Built before Deployment, so that the deployment's containers are removed before the image.
	image := credBuildImage(t, files)
	dir := t.TempDir()
	credDeploymentSlots <- struct{}{}
	// Registered before Deployment, so the slot is freed only after the deployment's networks are
	// removed.
	t.Cleanup(func() { <-credDeploymentSlots })
	deployment := dockertest.Deployment(t)
	b := &credBed{
		Engine:          e,
		Dir:             dir,
		DSN:             e.locate(t),
		Deployment:      deployment,
		Network:         deployment + "-net",
		IsolatedNetwork: deployment + "-iso",
		Root:            t.TempDir(),
		User:            user,
		Image:           image,
		Settings:        maps.Clone(credSettingFloor),
		KindConfig:      map[string]map[string]any{"faketool": {"image": image}},
		Roster:          newCredRoster(),
		Events:          newCredEvents(),
		supervisorArch:  arch,
		supervisorFile:  filepath.Join(dir, "supervisor-"+arch),
		helperFile:      filepath.Join(dir, "helper-"+arch),
	}
	if err := os.WriteFile(b.supervisorFile, supervisor, 0o600); err != nil {
		t.Fatalf("writing the supervisor file: %v", err)
	}
	if err := os.WriteFile(b.helperFile, helper, 0o600); err != nil {
		t.Fatalf("writing the helper program file: %v", err)
	}
	// Registered before any registry is opened, so it runs after every registry has stopped.
	t.Cleanup(func() { b.checkLogs(t) })
	return b
}

// ExpectLog accepts the lines e matches in the registry log files the bed reads back when the test
// ends. Safe for concurrent use.
func (b *credBed) ExpectLog(e credLogExpectation) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.expected = append(b.expected, e)
}

// checkLogs reads back every registry log file of the bed and fails the test for one it cannot
// read. It logs each line at WARN or above an expectation accepts, with its Why, and fails the test
// after logging each other such line and each line that is not a JSON object with a level.
func (b *credBed) checkLogs(t *testing.T) {
	t.Helper()
	b.mu.Lock()
	expected := slices.Clone(b.expected)
	b.mu.Unlock()
	unexpected := 0
	for _, file := range b.LogFiles() {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Errorf("reading the log file %s: %v", file, err)
			continue
		}
		name := filepath.Base(file)
		for line := range strings.SplitSeq(string(data), "\n") {
			if line == "" {
				continue
			}
			level, entry, err := credLogLine(line)
			if err != nil {
				t.Logf("%s: unreadable line (%v): %s", name, err, line)
				unexpected++
				continue
			}
			if level < slog.LevelWarn {
				continue
			}
			if i := slices.IndexFunc(expected, func(e credLogExpectation) bool { return e.accepts(level, entry) }); i >= 0 {
				t.Logf("%s: expected level=%s (%s): %s", name, level, expected[i].Why, line)
				continue
			}
			t.Logf("%s: unexpected level=%s: %s", name, level, line)
			unexpected++
		}
	}
	if unexpected > 0 {
		t.Errorf("registry log lines that are unreadable, or at level WARN or above and not expected by the case, logged above: %d", unexpected)
	}
}

// credLogLine decodes a line of a registry log file and its level.
func credLogLine(line string) (slog.Level, map[string]any, error) {
	var entry map[string]any
	if err := json.Unmarshal([]byte(line), &entry); err != nil {
		return 0, nil, err
	}
	text, ok := entry[slog.LevelKey].(string)
	if !ok {
		return 0, nil, fmt.Errorf("the %q attribute is %T, want a string", slog.LevelKey, entry[slog.LevelKey])
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(text)); err != nil {
		return 0, nil, err
	}
	return level, entry, nil
}

// declaration returns a declaration of the bed's image running as the bed's identity under the
// idempotency key.
func (b *credBed) declaration(key string) sandbox.Declaration {
	return sandbox.Declaration{IdempotencyKey: key, Image: b.Image, User: b.User}
}

// PlanUser returns the bed's run identity in the form a plan with directories carries.
func (b *credBed) PlanUser() *credential.User {
	return &credential.User{UID: int(b.User.UID), GID: int(b.User.GID)}
}

// LogFiles returns the log files of the registries opened so far, in the order they opened.
func (b *credBed) LogFiles() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.logFiles)
}

func (b *credBed) document(logFile string) map[string]any {
	providers := make([]any, 0, len(b.Providers))
	for _, p := range b.Providers {
		providers = append(providers, p)
	}
	return map[string]any{
		"db": map[string]any{b.Engine.section: map[string]any{
			"dsn":            b.DSN,
			"encryption-key": credEncryptionKey,
		}},
		"log": map[string]any{"outputs": []any{
			map[string]any{"to": "file", "format": "json", "path": logFile},
		}},
		"sandbox": map[string]any{
			"manager": map[string]any{
				"images":             []string{b.Image},
				"reconcile-interval": credReconcileInterval.String(),
				"supervisor":         map[string]string{b.supervisorArch: b.supervisorFile},
			},
			"docker": map[string]any{
				"host":             os.Getenv("DOCKER_HOST"),
				"deployment":       b.Deployment,
				"mount-sources":    map[string]string{credMountSource: b.Root},
				"network":          b.Network,
				"isolated-network": b.IsolatedNetwork,
				"isolation":        true,
				"pull":             "missing",
			},
		},
		"credential": map[string]any{
			"manager": map[string]any{
				"directory-root": b.Root,
				"providers":      providers,
				"kinds":          b.KindConfig,
			},
			"delivery": map[string]any{
				"helper": map[string]string{b.supervisorArch: b.helperFile},
			},
			"sandbox": map[string]any{
				"mount-source": credMountSource,
			},
		},
	}
}

// credDockerModule returns the sandbox.docker descriptor, which its package registers with the
// process registry and exports no constructor for.
func credDockerModule(t *testing.T) core.Module {
	t.Helper()
	m, ok := core.ProcessRegistry.Lookup(docker.ModuleName)
	if !ok {
		t.Fatalf("the process registry holds no %s module", docker.ModuleName)
	}
	return m
}

// credRegistry is one running assembly on a bed: the database, log, tenant roster, event bus,
// outbox, settings, audit journal, the sandbox modules, the credential modules credential.manager,
// credential.delivery and credential.sandbox, and the bed's test module and event collector.
type credRegistry struct {
	Sandboxes   sandbox.Sandboxes
	Catalog     tenant.Catalog
	Credentials credential.Credentials
	Uses        credential.Uses
	Authorizer  credential.Authorizer
	Deliveries  delivery.Deliveries
	Bus         event.Bus
	Journal     journal.Reader
	// MembershipLifecycles are every authn.MembershipLifecycle the assembly delivers.
	MembershipLifecycles []authn.MembershipLifecycle
	// Gateway is the IPv4 gateway address of the bed's network: a host listener bound to it is what
	// the sandboxes reach, while the host's loopback address is not reachable from them.
	Gateway string
	// LogFile holds the registry's log output as JSON lines.
	LogFile string

	engine    string
	closeOnce sync.Once
	release   chan struct{}
	done      chan error
}

type credCapabilities struct {
	sandboxes   sandbox.Sandboxes
	catalog     tenant.Catalog
	credentials credential.Credentials
	uses        credential.Uses
	authorizer  credential.Authorizer
	deliveries  delivery.Deliveries
	bus         event.Bus
	journal     journal.Reader
	lifecycles  []authn.MembershipLifecycle
}

// open starts a registry on the bed, writes the bed's settings through it and returns it once every
// module has started. Close stops it; the test's end closes it too.
func (b *credBed) open(t *testing.T) *credRegistry {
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
		relay.Module(),
		settings.Module(),
		journal.Module(),
		sandboxmanager.Module(),
		credDockerModule(t),
		credmanager.Module(),
		delivery.Module(),
		credsandbox.Module(),
		credTestModule(b.Roster, slices.Clone(b.Kinds)),
		credEventsModule(b.Events),
	}
	loading := core.New()
	loading.Register(jsonformat.Module())
	loading.Register(filesource.Module())
	loading.Register(core.Module{
		Name: "host",
		Resources: []any{config.HostIdentity{
			Prefix:         credConfigPrefix,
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

	r := &credRegistry{
		LogFile: logFile,
		engine:  b.Engine.name,
		release: make(chan struct{}),
		done:    make(chan error, 1),
	}
	delivered := make(chan credCapabilities, 1)
	go func() {
		r.done <- reg.Drive(context.Background(), core.Drive{
			Depth:        core.StageStart,
			Participants: names,
			Action: func(ctx context.Context, reg *core.Registry) error {
				caps, resolveErr := credResolve(ctx, reg, values)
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
		r.Sandboxes, r.Catalog, r.Credentials, r.Uses = caps.sandboxes, caps.catalog, caps.credentials, caps.uses
		r.Authorizer, r.Deliveries, r.Bus, r.Journal = caps.authorizer, caps.deliveries, caps.bus, caps.journal
		r.MembershipLifecycles = caps.lifecycles
		r.Gateway = b.gateway(t)
		return r
	case driveErr := <-r.done:
		r.closeOnce.Do(func() {})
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
func (b *credBed) checkConfigNotices(t *testing.T, notices string) {
	t.Helper()
	const prefix = `config: sensitive item "`
	const suffix = `" takes its value from `
	db := "db." + b.Engine.section + "."
	reported := map[string]int{
		db + "dsn": 0, db + "encryption-key": 0, db + "encryption-retired-keys": 0,
		"sandbox.docker.registries": 0, credmanager.ModuleName + ".providers": 0,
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

// gateway returns the IPv4 gateway address of the bed's network.
func (b *credBed) gateway(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(time.Minute))
	defer cancel()
	res, err := dockertest.Client(t).NetworkInspect(ctx, b.Network, client.NetworkInspectOptions{})
	if err != nil {
		t.Fatalf("inspecting the network %s: %v", b.Network, err)
	}
	for _, c := range res.Network.IPAM.Config {
		if c.Gateway.Is4() {
			return c.Gateway.String()
		}
	}
	t.Fatalf("the network %s has no IPv4 gateway in %+v", b.Network, res.Network.IPAM.Config)
	return ""
}

func credResolve(ctx context.Context, reg *core.Registry, values map[string]any) (credCapabilities, error) {
	store, err := core.Resolve[settings.Store](reg)
	if err != nil {
		return credCapabilities{}, err
	}
	for _, key := range slices.Sorted(maps.Keys(values)) {
		if err = store.Set(ctx, settings.Write{
			Layer: settings.Global(), Key: key, Value: values[key], Actor: "journey",
		}); err != nil {
			return credCapabilities{}, fmt.Errorf("writing the setting %s: %w", key, err)
		}
	}
	var caps credCapabilities
	if caps.sandboxes, err = core.Resolve[sandbox.Sandboxes](reg); err != nil {
		return credCapabilities{}, err
	}
	if caps.catalog, err = core.Resolve[tenant.Catalog](reg); err != nil {
		return credCapabilities{}, err
	}
	if caps.credentials, err = core.Resolve[credential.Credentials](reg); err != nil {
		return credCapabilities{}, err
	}
	if caps.uses, err = core.Resolve[credential.Uses](reg); err != nil {
		return credCapabilities{}, err
	}
	if caps.authorizer, err = core.Resolve[credential.Authorizer](reg); err != nil {
		return credCapabilities{}, err
	}
	if caps.deliveries, err = core.Resolve[delivery.Deliveries](reg); err != nil {
		return credCapabilities{}, err
	}
	if caps.bus, err = core.Resolve[event.Bus](reg); err != nil {
		return credCapabilities{}, err
	}
	if caps.journal, err = core.Resolve[journal.Reader](reg); err != nil {
		return credCapabilities{}, err
	}
	caps.lifecycles = core.ResolveAll[authn.MembershipLifecycle](reg)
	return caps, nil
}

// Close stops the registry, running every module's Stop and Close, and waits for it; a failure to
// stop fails the test. It is safe to call more than once.
func (r *credRegistry) Close(t *testing.T) {
	t.Helper()
	r.closeOnce.Do(func() {
		close(r.release)
		select {
		case err := <-r.done:
			if err != nil {
				t.Errorf("stopping the %s registry: %v", r.engine, err)
			}
		case <-time.After(coretest.Scale(5 * time.Minute)):
			t.Errorf("the %s registry did not stop within %s", r.engine, coretest.Scale(5*time.Minute))
		}
	})
}

// ListenAddr returns the gateway address with port 0, for a host listener the sandboxes reach.
func (r *credRegistry) ListenAddr() string {
	return net.JoinHostPort(r.Gateway, "0")
}

// credTestModule delivers roster as authn.Memberships and authn.Accounts and declares kinds.
func credTestModule(roster *credRoster, kinds []credential.Kind) core.Module {
	resources := make([]any, 0, len(kinds))
	for _, k := range kinds {
		resources = append(resources, k)
	}
	return core.Module{
		Name: "journey.directory",
		Provides: []core.Provision{
			{Token: (*authn.Memberships)(nil), Exclusive: true},
			{Token: (*authn.Accounts)(nil), Exclusive: true},
		},
		Resources: resources,
		New:       func(context.Context, *core.Registry) (any, error) { return roster, nil },
	}
}

// credEventsModule subscribes c to every type of credCollectedEvents on the registry's bus. The bus
// refuses a subscription made after the start stage, so it subscribes in Init.
func credEventsModule(c *credEvents) core.Module {
	return core.Module{
		Name:     "journey.events",
		Requires: []core.Requirement{{Token: (*event.Bus)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return c, nil },
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			bus, err := core.Resolve[event.Bus](reg)
			if err != nil {
				return err
			}
			for _, eventType := range credCollectedEvents {
				bus.Subscribe(eventType, credEventsSubscriber, c.handle)
			}
			return nil
		},
	}
}

// credEvents collects the events of every registry opened on its bed, one entry per event
// identifier, in the order they first arrived. Safe for concurrent use.
type credEvents struct {
	mu     sync.Mutex
	seen   map[string]bool
	events []event.Event
	// arrived is closed and replaced on every new entry.
	arrived chan struct{}
}

func newCredEvents() *credEvents {
	return &credEvents{seen: map[string]bool{}, arrived: make(chan struct{})}
}

func (c *credEvents) handle(_ context.Context, evt event.Event) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen[evt.ID] {
		return nil
	}
	c.seen[evt.ID] = true
	c.events = append(c.events, evt)
	close(c.arrived)
	c.arrived = make(chan struct{})
	return nil
}

// All returns every distinct event received so far.
func (c *credEvents) All() []event.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.events)
}

// OfType returns the distinct events of eventType received so far, in arrival order.
func (c *credEvents) OfType(eventType string) []event.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []event.Event
	for _, evt := range c.events {
		if evt.Type == eventType {
			out = append(out, evt)
		}
	}
	return out
}

// WaitFor returns the earliest event of eventType, received or still to come, that match accepts,
// a nil match accepting any; it fails the test if none arrives within the bound, scaled.
func (c *credEvents) WaitFor(t *testing.T, eventType string, within time.Duration, match func(event.Event) bool) event.Event {
	t.Helper()
	bound := coretest.Scale(within)
	timer := time.NewTimer(bound)
	defer timer.Stop()
	for {
		c.mu.Lock()
		for _, evt := range c.events {
			if evt.Type == eventType && (match == nil || match(evt)) {
				c.mu.Unlock()
				return evt
			}
		}
		arrived := c.arrived
		c.mu.Unlock()
		select {
		case <-arrived:
		case <-timer.C:
			t.Fatalf("no matching %s event arrived within %s; received so far: %+v", eventType, bound, c.All())
		}
	}
}

// credRoster is the bed's directory of memberships and accounts. Every account it names exists;
// Put records an active account for a member it has not seen. The listing and lookup methods the
// credential modules do not call answer errCredRosterUnsupported. Safe for concurrent use.
type credRoster struct {
	mu       sync.Mutex
	members  map[credMemberKey]authn.Membership
	accounts map[authn.AccountID]authn.AccountStatus
}

type credMemberKey struct {
	tenant  string
	account authn.AccountID
}

var errCredRosterUnsupported = errors.New("the journey roster does not implement this method")

func newCredRoster() *credRoster {
	return &credRoster{members: map[credMemberKey]authn.Membership{}, accounts: map[authn.AccountID]authn.AccountStatus{}}
}

// SetAccountStatus records the account with status.
func (r *credRoster) SetAccountStatus(id authn.AccountID, status authn.AccountStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.accounts[id] = status
}

func (r *credRoster) IsMember(_ context.Context, id authn.AccountID, tenantID string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.members[credMemberKey{tenantID, id}].Active, nil
}

func (r *credRoster) Membership(_ context.Context, tenantID string, id authn.AccountID) (authn.Membership, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.members[credMemberKey{tenantID, id}]
	return m, ok, nil
}

func (r *credRoster) Tenants(_ context.Context, id authn.AccountID) ([]authn.Membership, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []authn.Membership
	for key, m := range r.members {
		if key.account == id {
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b authn.Membership) int { return strings.Compare(a.Tenant, b.Tenant) })
	return out, nil
}

func (*credRoster) Members(context.Context, string, authn.MemberQuery) ([]authn.Membership, error) {
	return nil, errCredRosterUnsupported
}

// Put records m and, when its account is not recorded yet, an active account.
func (r *credRoster) Put(_ context.Context, m authn.Membership) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.members[credMemberKey{m.Tenant, m.Account}] = m
	if _, ok := r.accounts[m.Account]; !ok {
		r.accounts[m.Account] = authn.StatusActive
	}
	return nil
}

func (r *credRoster) PutJoining(ctx context.Context, m authn.Membership, wasActive bool) (bool, error) {
	r.mu.Lock()
	held, ok := r.members[credMemberKey{m.Tenant, m.Account}]
	r.mu.Unlock()
	m.Active = !ok || (held.Active && wasActive)
	return m.Active, r.Put(ctx, m)
}

// Remove deletes the membership; the account stays.
func (r *credRoster) Remove(_ context.Context, id authn.AccountID, tenantID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.members, credMemberKey{tenantID, id})
	return nil
}

func (r *credRoster) Get(_ context.Context, id authn.AccountID) (authn.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	status, ok := r.accounts[id]
	if !ok {
		return authn.Account{}, authn.ErrAccountNotFound
	}
	return authn.Account{ID: id, Kind: authn.KindUser, Status: status, DisplayName: string(id)}, nil
}

func (*credRoster) Lookup(context.Context, authn.IdentifierKind, string) (authn.AccountID, error) {
	return "", errCredRosterUnsupported
}

func (*credRoster) ByExternal(context.Context, string, string) (authn.AccountID, error) {
	return "", errCredRosterUnsupported
}

func (*credRoster) Identifiers(context.Context, authn.AccountID) ([]authn.Identifier, error) {
	return nil, errCredRosterUnsupported
}

func (*credRoster) IdentifiersMany(context.Context, []authn.AccountID) (map[authn.AccountID][]authn.Identifier, error) {
	return nil, errCredRosterUnsupported
}

func (*credRoster) Externals(context.Context, authn.AccountID) ([]authn.ExternalBinding, error) {
	return nil, errCredRosterUnsupported
}

func (*credRoster) List(context.Context, authn.AccountQuery) ([]authn.Account, string, error) {
	return nil, "", errCredRosterUnsupported
}

// credTenant registers the tenant id unless it exists and returns a context that belongs to it.
func credTenant(t *testing.T, r *credRegistry, id string) context.Context {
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

// credEnvOf returns the delivery environment that names the sandbox.
func credEnvOf(sandboxID string) delivery.Environment {
	return delivery.Environment{Kind: credsandbox.Kind, ID: sandboxID}
}

// credCreate creates a sandbox from d and fails the test unless it is running.
func credCreate(t *testing.T, ctx context.Context, s sandbox.Sandboxes, d sandbox.Declaration) sandbox.Sandbox {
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

// credCreateWithPlan prepares p, creates the sandbox from d with the calls and the mounts Prepare
// asks for, and applies p to it; any failure fails the test.
func credCreateWithPlan(t *testing.T, ctx context.Context, r *credRegistry, d sandbox.Declaration, p delivery.Plan) sandbox.Sandbox {
	t.Helper()
	callCtx, cancel := context.WithTimeout(ctx, coretest.Scale(5*time.Minute))
	defer cancel()
	prepared, err := r.Deliveries.Prepare(callCtx, credsandbox.Kind, p)
	if err != nil {
		t.Fatalf("preparing the plan of the sandbox %q: %v", d.IdempotencyKey, err)
	}
	if prepared.Helper {
		d.Calls = true
	}
	for _, dir := range prepared.Dirs {
		m, ok := dir.Declaration.(sandbox.Mount)
		if !ok {
			t.Fatalf("Prepare declared %T for the directory %s, want a sandbox.Mount", dir.Declaration, dir.Alias)
		}
		d.Mounts = append(d.Mounts, m)
	}
	sbx := credCreate(t, ctx, r.Sandboxes, d)
	if err = r.Deliveries.Apply(callCtx, credEnvOf(sbx.ID), p); err != nil {
		t.Fatalf("applying the plan to the sandbox %s: %v", sbx.ID, err)
	}
	return sbx
}

// credWaitDelivered polls the sandbox's plan status until the item match accepts is delivered and
// returns its status; it fails the test past the bound, scaled, or when no item is accepted.
func credWaitDelivered(t *testing.T, ctx context.Context, d delivery.Deliveries, sandboxID string, within time.Duration, match func(delivery.Item) bool) delivery.ItemStatus {
	t.Helper()
	bound := coretest.Scale(within)
	deadline := time.Now().Add(bound)
	for {
		statusCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
		status, err := d.Status(statusCtx, credEnvOf(sandboxID))
		cancel()
		if err != nil {
			t.Fatalf("reading the plan status of the sandbox %s: %v", sandboxID, err)
		}
		var found *delivery.ItemStatus
		for i := range status.Items {
			if match(status.Items[i].Item) {
				found = &status.Items[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("no item of the plan of the sandbox %s is the one waited for: %+v", sandboxID, status.Items)
		}
		if found.Delivered {
			return *found
		}
		if time.Now().After(deadline) {
			t.Fatalf("the item %+v of the sandbox %s is not delivered after %s (reason %q)", found.Item, sandboxID, bound, found.Reason)
		}
		time.Sleep(credPollInterval)
	}
}

// credCommand is a command to run in a sandbox.
type credCommand struct {
	Argv []string
	// Env is added to the command's environment over HOME, which is sandbox.ScratchDir.
	Env map[string]string
	// Dir empty takes sandbox.ScratchDir.
	Dir string
	// Stdin opens the command's standard input. Input, when not nil, is written to it and the input
	// is closed; otherwise it stays open for the caller to write through WriteInput.
	Stdin bool
	Input []byte
	// TTY runs the command in an 80x24 pseudo-terminal, whose output is recorded as Stdout.
	TTY bool
	// Timeout zero takes the command-timeout setting.
	Timeout time.Duration
}

// credResult is what a command left: its two streams and its finished record.
type credResult struct {
	Stdout  string
	Stderr  string
	Command sandbox.Command
}

// credStart starts c in the sandbox, writes c's Input when it gives one and returns the command.
func credStart(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string, c credCommand) sandbox.Command {
	t.Helper()
	spec := sandbox.CommandSpec{
		Argv:    c.Argv,
		Dir:     c.Dir,
		Env:     map[string]string{"HOME": sandbox.ScratchDir},
		Stdin:   c.Stdin,
		Timeout: c.Timeout,
	}
	if spec.Dir == "" {
		spec.Dir = sandbox.ScratchDir
	}
	maps.Copy(spec.Env, c.Env)
	if c.TTY {
		spec.TTY = &sandbox.TerminalSize{Rows: 24, Cols: 80}
	}
	runCtx, cancel := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
	defer cancel()
	cmd, err := s.Run(runCtx, sandboxID, spec)
	if err != nil {
		t.Fatalf("running %q in the sandbox %s: %v", c.Argv, sandboxID, err)
	}
	if c.Stdin && c.Input != nil {
		if _, err = s.WriteInput(runCtx, cmd.ID, bytes.NewReader(c.Input), true); err != nil {
			t.Fatalf("writing the input of the command %s %q: %v", cmd.ID, c.Argv, err)
		}
	}
	return cmd
}

// credFinish reads both streams of the command and waits for it to finish, and returns what it
// left; it fails the test when that takes longer than within, scaled by coretest.Scale.
func credFinish(t *testing.T, ctx context.Context, s sandbox.Sandboxes, commandID string, within time.Duration) credResult {
	t.Helper()
	stdout := credReadOutput(t, ctx, s, commandID, sandbox.Stdout, within)
	stderr := credReadOutput(t, ctx, s, commandID, sandbox.Stderr, within)
	return credResult{Stdout: stdout, Stderr: stderr, Command: credWaitCommand(t, ctx, s, commandID, within)}
}

// credRun runs c in the sandbox and returns what it left, within two minutes, scaled.
func credRun(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string, c credCommand) credResult {
	t.Helper()
	cmd := credStart(t, ctx, s, sandboxID, c)
	return credFinish(t, ctx, s, cmd.ID, 2*time.Minute)
}

// credReadOutput follows one stream of the command from offset 0 to its end and returns it; it fails
// the test when that takes longer than within, scaled by coretest.Scale.
func credReadOutput(t *testing.T, ctx context.Context, s sandbox.Sandboxes, commandID string, stream sandbox.Stream, within time.Duration) string {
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

// credWaitCommand returns the command once it has finished, failing past the bound, scaled.
func credWaitCommand(t *testing.T, ctx context.Context, s sandbox.Sandboxes, commandID string, within time.Duration) sandbox.Command {
	t.Helper()
	bound := coretest.Scale(within)
	deadline := time.Now().Add(bound)
	for {
		queryCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
		c, err := s.Command(queryCtx, commandID)
		cancel()
		if err != nil {
			t.Fatalf("querying the command %s: %v", commandID, err)
		}
		if c.State == sandbox.CommandFinished {
			return c
		}
		if time.Now().After(deadline) {
			t.Fatalf("the command %s %q is still %s after %s", commandID, c.Argv, c.State, bound)
		}
		time.Sleep(credPollInterval)
	}
}

// credGet returns the sandbox's current state.
func credGet(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string) sandbox.Sandbox {
	t.Helper()
	getCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
	defer cancel()
	sbx, err := s.Get(getCtx, sandboxID)
	if err != nil {
		t.Fatalf("querying the sandbox %s: %v", sandboxID, err)
	}
	return sbx
}

// credReadFile returns the content of the file at path in the sandbox.
func credReadFile(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID, path string) string {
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

// credAuditRows returns the audit rows of ctx's tenant with the action and the object, newest first.
func credAuditRows(t *testing.T, ctx context.Context, j journal.Reader, action, object string) []journal.Row {
	t.Helper()
	var out []journal.Row
	q := journal.Query{Actions: []string{action}, Limit: 200}
	for {
		queryCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
		rows, next, err := j.Query(queryCtx, q)
		cancel()
		if err != nil {
			t.Fatalf("reading the audit rows of %s: %v", action, err)
		}
		for _, row := range rows {
			if row.Object == object {
				out = append(out, row)
			}
		}
		if next == "" {
			return out
		}
		q.After = next
	}
}

// credReachable runs c, which must exit non-zero, and reports whether its standard error has marker.
func credReachable(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string, c credCommand, marker string) (bool, credResult) {
	t.Helper()
	got := credRun(t, ctx, s, sandboxID, c)
	if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode == 0 {
		t.Fatalf("%q finished with reason %q and exit code %d, want a non-zero exit; standard error: %q",
			c.Argv, got.Command.Reason, got.Command.ExitCode, got.Stderr)
	}
	return strings.Contains(got.Stderr, marker), got
}

// TestHarnessReachesHostServices checks that a sandbox on a bed reaches a git hosting service and an
// SSH server bound to the network's gateway address, and does not reach the same services through
// the loopback address.
func TestHarnessReachesHostServices(t *testing.T) {
	t.Parallel()
	forEachCredEngine(t, func(t *testing.T, e credEngine) {
		bed := newCredBed(t, e)
		reg := bed.open(t)
		ctx := credTenant(t, reg, "acme")
		git := gittest.New(t, gittest.Options{Addr: reg.ListenAddr(), Check: func(string, string) bool { return false }})
		ssh := sshtest.New(t, sshtest.Options{Addr: reg.ListenAddr()})
		gitURL, err := url.Parse(git.URL)
		if err != nil {
			t.Fatalf("parsing the git service's address: %v", err)
		}
		_, gitPort, err := net.SplitHostPort(gitURL.Host)
		if err != nil {
			t.Fatalf("splitting the git service's address: %v", err)
		}
		_, sshPort, err := net.SplitHostPort(ssh.Addr)
		if err != nil {
			t.Fatalf("splitting the SSH server's address: %v", err)
		}
		sbx := credCreate(t, ctx, reg.Sandboxes, bed.declaration("reach"))

		lsRemote := func(host string) credCommand {
			return credCommand{
				Argv: []string{"git", "ls-remote", "http://" + net.JoinHostPort(host, gitPort) + "/probe.git"},
				Env:  map[string]string{"GIT_TERMINAL_PROMPT": "0"},
			}
		}
		sshProbe := func(host string) credCommand {
			return credCommand{Argv: []string{
				"ssh", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null",
				"-o", "ConnectTimeout=10", "-p", sshPort, "probe@" + host, "true",
			}}
		}
		// git asks for a user name only after the service has answered 401, and ssh reports the
		// refused public key only after the handshake.
		const gitAnswered, sshAnswered = "terminal prompts disabled", "Permission denied (publickey)"
		if ok, got := credReachable(t, ctx, reg.Sandboxes, sbx.ID, lsRemote(reg.Gateway), gitAnswered); !ok {
			t.Errorf("git did not reach the git service at the gateway %s; standard error: %q", reg.Gateway, got.Stderr)
		}
		if ok, got := credReachable(t, ctx, reg.Sandboxes, sbx.ID, sshProbe(reg.Gateway), sshAnswered); !ok {
			t.Errorf("ssh did not reach the SSH server at the gateway %s; standard error: %q", reg.Gateway, got.Stderr)
		}
		if ok, got := credReachable(t, ctx, reg.Sandboxes, sbx.ID, lsRemote("127.0.0.1"), gitAnswered); ok || !credRefused(got.Stderr) {
			t.Errorf("git through the loopback address was not refused; standard error: %q", got.Stderr)
		}
		if ok, got := credReachable(t, ctx, reg.Sandboxes, sbx.ID, sshProbe("127.0.0.1"), sshAnswered); ok || !credRefused(got.Stderr) {
			t.Errorf("ssh through the loopback address was not refused; standard error: %q", got.Stderr)
		}
	})
}

// credRefused reports whether a client's standard error says the connection could not be made, in
// the wording of ssh or of curl behind git.
func credRefused(stderr string) bool {
	return strings.Contains(stderr, "Connection refused") || strings.Contains(stderr, "Failed to connect to")
}

// TestHarnessReopensOnTheSameBed checks that a registry opened after the first one closed finds the
// sandbox the first created with a plan, runs a command in it as the bed's identity and answers its
// helper program, and that the bed built neither the helper program nor its test image again.
func TestHarnessReopensOnTheSameBed(t *testing.T) {
	t.Parallel()
	forEachCredEngine(t, func(t *testing.T, e credEngine) {
		bed := newCredBed(t, e)
		first := bed.open(t)
		firstCtx := credTenant(t, first, "acme")
		const host = "probe.example"
		value := "probe-" + rand.Text()
		created, err := first.Credentials.Create(firstCtx, credential.Spec{
			Name: "probe", Kind: "static", Fields: map[string][]byte{"token": []byte(value)},
		})
		if err != nil {
			t.Fatalf("registering the static credential: %v", err)
		}
		tokenFile := sandbox.ScratchDir + "/probe/token"
		helperPath := sandbox.ScratchDir + "/bin/git-credential-probe"
		sbx := credCreateWithPlan(t, firstCtx, first, bed.declaration("reopen"), delivery.Plan{
			Use: map[string]credential.Use{"probe": {Credential: created.ID}},
			Items: []delivery.Item{
				{File: &delivery.FileTarget{Path: tokenFile, Mode: 0o600}, Value: "${probe.token}"},
				{Helper: &delivery.HelperTarget{Path: helperPath, Protocol: "git-credential", Routes: []delivery.Route{
					{Host: host, Slots: map[string]string{"username": "probe", "password": "${probe.token}"}},
				}}},
			},
		})
		credWaitDelivered(t, firstCtx, first.Deliveries, sbx.ID, time.Minute, func(i delivery.Item) bool { return i.File != nil })
		credWaitDelivered(t, firstCtx, first.Deliveries, sbx.ID, time.Minute, func(i delivery.Item) bool { return i.Helper != nil })
		first.Close(t)

		second := bed.open(t)
		ctx := credTenant(t, second, "acme")
		if got := credGet(t, ctx, second.Sandboxes, sbx.ID); got.State != sandbox.StateRunning {
			t.Errorf("the reopened registry finds the sandbox %s %s, want %s", sbx.ID, got.State, sandbox.StateRunning)
		}
		got := credRun(t, ctx, second.Sandboxes, sbx.ID, credCommand{Argv: []string{"id", "-u"}})
		if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 0 {
			t.Fatalf("id -u finished with reason %q and exit code %d, want %q and 0; standard error: %q",
				got.Command.Reason, got.Command.ExitCode, sandbox.ReasonExited, got.Stderr)
		}
		if want := fmt.Sprint(bed.User.UID); strings.TrimSpace(got.Stdout) != want {
			t.Errorf("id -u printed %q, want %s", got.Stdout, want)
		}
		if read := credReadFile(t, ctx, second.Sandboxes, sbx.ID, tokenFile); read != value {
			t.Errorf("the delivered file %s (%d bytes) does not hold the registered value", tokenFile, len(read))
		}
		answer := credRun(t, ctx, second.Sandboxes, sbx.ID, credCommand{
			Argv:  []string{helperPath, "get"},
			Stdin: true,
			Input: []byte("protocol=http\nhost=" + host + "\n\n"),
		})
		if answer.Command.Reason != sandbox.ReasonExited || answer.Command.ExitCode != 0 {
			t.Fatalf("the helper program finished with reason %q and exit code %d, want %q and 0; standard error: %q",
				answer.Command.Reason, answer.Command.ExitCode, sandbox.ReasonExited, answer.Stderr)
		}
		if !strings.Contains(answer.Stdout, "password="+value+"\n") {
			t.Errorf("the helper program's answer (%d bytes) does not carry the registered value", len(answer.Stdout))
		}
		rows := credAuditRows(t, ctx, second.Journal, "credential.delivery.helper.answered", credsandbox.Kind+":"+sbx.ID)
		if len(rows) != 1 || rows[0].Outcome != "success" {
			t.Errorf("the helper's answer left %d audit rows for the sandbox, want one with outcome success: %+v", len(rows), rows)
		}
		if n := credBuildCount(credHelperPackage, 0); n != 1 {
			t.Errorf("the helper program was built %d times, want once", n)
		}
		if n := credBuildCount(t, 0); n != 1 {
			t.Errorf("the bed's test image was built %d times, want once", n)
		}
	})
}
