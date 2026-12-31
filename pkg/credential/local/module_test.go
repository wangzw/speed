package local

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock"
	hostconfig "github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/quiesce"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

func moduleStandIn(name string, instance any, token core.Token) core.Module {
	return core.Module{
		Name:     name,
		Provides: []core.Provision{{Token: token, Exclusive: true}},
		New:      func(context.Context, *core.Registry) (any, error) { return instance, nil },
	}
}

// moduleStandIns are the stand-ins a module case assembles for the delivery
// layer.
type moduleStandIns struct {
	deliveries *fakeDeliveries
	helpers    *fakeHelpers
}

// driveModule assembles the descriptor with the engine's database, the tenant
// catalog and stand-ins for Deliveries and Helpers, with section as the
// module's configuration, drives it to depth and runs action against the
// registry.
func driveModule(t *testing.T, e engine, section map[string]any, depth core.Stage,
	action func(ctx context.Context, reg *core.Registry, s moduleStandIns) error,
) error {
	t.Helper()
	if section == nil {
		section = map[string]any{}
	}
	body, err := json.Marshal(map[string]any{
		"db": map[string]any{e.section: map[string]any{
			"dsn":            e.locate(t),
			"encryption-key": tablesTestKey,
		}},
		"credential": map[string]any{"local": section},
	})
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	locator := filepath.Join(t.TempDir(), "config.json")
	if err = os.WriteFile(locator, body, 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}
	stands := moduleStandIns{deliveries: &fakeDeliveries{}, helpers: &fakeHelpers{}}
	modules := []core.Module{
		e.module, catalog.Module(), Module(),
		moduleStandIn("stand-in.deliveries", stands.deliveries, (*delivery.Deliveries)(nil)),
		moduleStandIn("stand-in.helpers", stands.helpers, (*delivery.Helpers)(nil)),
	}
	loading := core.New()
	loading.Register(jsonformat.Module())
	loading.Register(filesource.Module())
	loading.Register(core.Module{
		Name: "host",
		Resources: []any{hostconfig.HostIdentity{
			Prefix:         "SPEEDLOCALMODULETEST",
			DefaultLocator: (&url.URL{Scheme: "file", Path: locator}).String(),
		}},
	})
	reg := core.New()
	reg.Register(hostconfig.Module())
	names := make([]string, 0, len(modules))
	for _, m := range modules {
		loading.Register(m)
		reg.Register(m)
		names = append(names, m.Name)
	}
	reg.Supply(loadConfigQuietly(t, loading), hostconfig.ModuleName)
	return reg.Drive(t.Context(), core.Drive{
		Depth:        depth,
		Participants: names,
		Action: func(ctx context.Context, reg *core.Registry) error {
			return action(ctx, reg, stands)
		},
	})
}

func hasRequirement(m core.Module, token core.Token, optional bool) bool {
	for _, r := range m.Requires {
		if reflect.TypeOf(r.Token) == reflect.TypeOf(token) && r.Optional == optional {
			return true
		}
	}
	return false
}

// configReader loads the module's schema against a primary source holding
// section and returns the reader a module would be handed.
func configReader(t *testing.T, section map[string]any) hostconfig.Reader {
	t.Helper()
	body, err := json.Marshal(map[string]any{"credential": map[string]any{"local": section}})
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	locator := filepath.Join(t.TempDir(), "config.json")
	if err = os.WriteFile(locator, body, 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}
	reg := core.New()
	reg.Register(jsonformat.Module())
	reg.Register(filesource.Module())
	reg.Register(core.Module{
		Name: "host",
		Resources: []any{hostconfig.HostIdentity{
			Prefix:         "SPEEDLOCALCONFIGTEST",
			DefaultLocator: (&url.URL{Scheme: "file", Path: locator}).String(),
		}},
	})
	reg.Register(core.Module{Name: ModuleName, Resources: []any{schema()}})
	return loadConfigQuietly(t, reg)
}

// TestModuleDescriptor checks the module descriptor: its name, required and
// optional capabilities, what it provides and whether exclusively, and the
// resources it ships.
func TestModuleDescriptor(t *testing.T) {
	m := Module()
	if m.Name != ModuleName || ModuleName != "credential.local" || configNamespace != ModuleName {
		t.Errorf("Name = %q, ModuleName = %q, namespace = %q, want credential.local", m.Name, ModuleName, configNamespace)
	}
	if Kind != "local" {
		t.Errorf("Kind = %q, want local", Kind)
	}

	required := map[string]core.Token{
		"Database":   (*db.Database)(nil),
		"Catalog":    (*tenant.Catalog)(nil),
		"Deliveries": (*delivery.Deliveries)(nil),
		"Helpers":    (*delivery.Helpers)(nil),
	}
	optional := map[string]core.Token{
		"Clock":  (*clock.Clock)(nil),
		"Logger": (*log.Logger)(nil),
	}
	if len(m.Requires) != len(required)+len(optional) {
		t.Errorf("requirements = %d entries, want %d", len(m.Requires), len(required)+len(optional))
	}
	for name, token := range required {
		if !hasRequirement(m, token, false) {
			t.Errorf("%s is not a required capability", name)
		}
	}
	for name, token := range optional {
		if !hasRequirement(m, token, true) {
			t.Errorf("%s is not an optional capability", name)
		}
	}

	exclusive := map[string]bool{}
	for _, p := range m.Provides {
		switch p.Token.(type) {
		case *delivery.Carrier:
			exclusive["Carrier"] = p.Exclusive
		case *Locals:
			exclusive["Locals"] = p.Exclusive
		case *quiesce.Quiescer:
			exclusive["Quiescer"] = p.Exclusive
		default:
			t.Errorf("unexpected provision %T", p.Token)
		}
	}
	wantExclusive := map[string]bool{"Carrier": false, "Locals": true, "Quiescer": false}
	if !reflect.DeepEqual(exclusive, wantExclusive) || len(m.Provides) != 3 {
		t.Errorf("provisions (exclusive or not) = %v over %d entries, want %v over 3", exclusive, len(m.Provides), wantExclusive)
	}

	var schemas, migrationSets int
	for _, r := range m.Resources {
		switch v := r.(type) {
		case hostconfig.Schema:
			schemas++
			if v.Namespace != configNamespace {
				t.Errorf("the configuration schema is mounted at %q, want %q", v.Namespace, configNamespace)
			}
			for _, item := range []string{hostItem, socketDirItem, staleAfterItem} {
				if _, ok := v.Items[item]; !ok {
					t.Errorf("the configuration schema does not declare %q", item)
				}
			}
			if len(v.Items) != 3 {
				t.Errorf("the configuration schema declares %d items, want 3", len(v.Items))
			}
		case db.Migrations:
			migrationSets++
		default:
			t.Errorf("unexpected resource %T", r)
		}
	}
	if schemas != 1 || migrationSets != 1 || len(m.Resources) != 2 {
		t.Errorf("Resources = %d entries (%d schemas, %d migration sets), want the schema and the migrations",
			len(m.Resources), schemas, migrationSets)
	}
}

// TestModuleToleratesMissingOptionals checks that the module assembles with
// neither optional capability, falls back to the real clock and the default
// logger, and that one carrier answers for Carrier, Locals and Quiescer.
func TestModuleToleratesMissingOptionals(t *testing.T) {
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatalf("reading the host name: %v", err)
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		err := driveModule(t, e, nil, core.StageInit, func(_ context.Context, reg *core.Registry, s moduleStandIns) error {
			carriers := core.ResolveAll[delivery.Carrier](reg)
			if len(carriers) != 1 {
				t.Fatalf("Carriers = %d, want 1", len(carriers))
			}
			c, ok := carriers[0].(*carrier)
			if !ok {
				t.Fatalf("the Carrier is %T, want *carrier", carriers[0])
			}
			if c.Kind() != Kind {
				t.Errorf("Kind() = %q, want %q", c.Kind(), Kind)
			}
			locals, err := core.Resolve[Locals](reg)
			if err != nil || locals != Locals(c) {
				t.Errorf("Locals = %v, %v, want the carrier", locals, err)
			}
			quiescer, err := core.Resolve[quiesce.Quiescer](reg)
			if err != nil || quiescer != quiesce.Quiescer(c) || !quiescer.Quiescent() {
				t.Errorf("Quiescer = %v, %v, want the carrier, quiescent", quiescer, err)
			}
			if c.clock != clock.Real() {
				t.Errorf("clock = %v, want the real clock", c.clock)
			}
			if c.logger != log.Default() {
				t.Error("logger is not the default logger with no logging module assembled")
			}
			if c.deliveries != delivery.Deliveries(s.deliveries) || c.helpers != delivery.Helpers(s.helpers) {
				t.Error("the carrier does not hold the delivered Deliveries and Helpers")
			}
			if c.catalog == nil || c.db == nil {
				t.Error("the carrier does not hold the tenant catalog and the database")
			}
			if c.cfg != (config{host: hostname}) {
				t.Errorf("cfg = %+v, want the host name and nothing else", c.cfg)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("assembling the module: %v", err)
		}
	})
}

// TestConfigDefaults checks that an empty section takes the host name, no
// socket directory and no stale closing, and that set values are read as
// given, the socket directory cleaned.
func TestConfigDefaults(t *testing.T) {
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatalf("reading the host name: %v", err)
	}
	cfg, err := readConfig(configReader(t, map[string]any{}))
	if err != nil {
		t.Fatalf("readConfig of an empty section: %v", err)
	}
	if cfg != (config{host: hostname}) {
		t.Errorf("cfg = %+v, want host %q and nothing else", cfg, hostname)
	}

	cfg, err = readConfig(configReader(t, map[string]any{
		"host":        "replica-7",
		"socket-dir":  "/run//speed/",
		"stale-after": "90m",
	}))
	if err != nil {
		t.Fatalf("readConfig: %v", err)
	}
	want := config{host: "replica-7", socketDir: "/run/speed", staleAfter: 90 * time.Minute}
	if cfg != want {
		t.Errorf("cfg = %+v, want %+v", cfg, want)
	}
}

// TestConfigRejects checks that a relative socket directory and a negative
// stale-after each make readConfig fail with an error naming the key.
func TestConfigRejects(t *testing.T) {
	cases := []struct {
		name    string
		section map[string]any
		want    []string
	}{
		{"relative socket-dir", map[string]any{"socket-dir": "run/speed"}, []string{socketDirKey, "absolute"}},
		{"negative stale-after", map[string]any{"stale-after": "-1s"}, []string{staleAfterKey, "negative"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readConfig(configReader(t, tc.section))
			if err == nil {
				t.Fatal("readConfig accepted the configuration")
			}
			for _, part := range tc.want {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not name %q", err, part)
				}
			}
			if !strings.HasPrefix(err.Error(), ModuleName+": ") {
				t.Errorf("error %q does not start with %q", err, ModuleName+": ")
			}
		})
	}
}

// TestSocketDirLengthChecked checks that a socket directory after which a
// socket name just fits the platform's limit is accepted, one byte longer is
// refused naming the key, the length and the limit, and that the module's
// Prepare fails on it.
func TestSocketDirLengthChecked(t *testing.T) {
	fits := "/" + strings.Repeat("d", maxSocketPath-1-socketNameLen-1)
	if len(fits)+1+socketNameLen != maxSocketPath {
		t.Fatalf("the fitting directory is %d bytes, want %d", len(fits), maxSocketPath-1-socketNameLen)
	}
	cfg, err := readConfig(configReader(t, map[string]any{"socket-dir": fits}))
	if err != nil || cfg.socketDir != fits {
		t.Errorf("readConfig of a directory at the limit = %+v, %v, want it accepted", cfg, err)
	}

	over := fits + "d"
	_, err = readConfig(configReader(t, map[string]any{"socket-dir": over}))
	if err == nil {
		t.Fatal("readConfig accepted a directory one byte over the limit")
	}
	for _, part := range []string{socketDirKey, strconv.Itoa(maxSocketPath + 1), strconv.Itoa(maxSocketPath)} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not name %q", err, part)
		}
	}

	forEachEngine(t, func(t *testing.T, e engine) {
		err := driveModule(t, e, map[string]any{"socket-dir": over}, core.StageInit,
			func(context.Context, *core.Registry, moduleStandIns) error {
				t.Error("the action ran although the socket directory is too long")
				return nil
			})
		if err == nil || !strings.Contains(err.Error(), socketDirKey) {
			t.Errorf("assembling with a long socket directory = %v, want an error naming %s", err, socketDirKey)
		}
	})
}

// TestStartPreparesSocketDir checks that the module's Start creates a missing
// socket directory with mode 0700, accepts an existing directory that meets
// the requirements, and creates nothing when none is configured.
func TestStartPreparesSocketDir(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		dir := filepath.Join(shortSocketDir(t), "s")
		started := func(_ context.Context, _ *core.Registry, _ moduleStandIns) error {
			info, err := os.Lstat(dir)
			if err != nil {
				t.Fatalf("the socket directory after Start: %v", err)
			}
			if !info.IsDir() || info.Mode().Perm() != 0o700 {
				t.Errorf("the socket directory has mode %v, want a directory with 0700", info.Mode())
			}
			return nil
		}
		if err := driveModule(t, e, map[string]any{"socket-dir": dir}, core.StageStart, started); err != nil {
			t.Fatalf("starting with a missing socket directory: %v", err)
		}
		if err := driveModule(t, e, map[string]any{"socket-dir": dir}, core.StageStart, started); err != nil {
			t.Fatalf("starting with the socket directory in place: %v", err)
		}
	})

	t.Run("not configured", func(t *testing.T) {
		parent := shortSocketDir(t)
		c := newCarrier(deps{Config: config{host: testHost}})
		if err := c.start(t.Context()); err != nil {
			t.Fatalf("start without a socket directory: %v", err)
		}
		entries, err := os.ReadDir(parent)
		if err != nil || len(entries) != 0 {
			t.Errorf("the temporary directory holds %d entries (%v) after start, want none", len(entries), err)
		}
	})
}

// TestStartRefusesLooseSocketDir checks that start fails, stating the
// requirement, on a socket directory whose group or others hold permission
// bits, that is a symbolic link, that is not a directory, or whose parent is
// missing.
func TestStartRefusesLooseSocketDir(t *testing.T) {
	parent := shortSocketDir(t)
	mkdir := func(name string, mode fs.FileMode) string {
		path := filepath.Join(parent, name)
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	good := mkdir("good", 0o700)
	link := filepath.Join(parent, "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(parent, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		dir  string
		want string
	}{
		{"group bits", mkdir("group", 0o750), "mode 0750"},
		{"other bits", mkdir("other", 0o701), "mode 0701"},
		{"symbolic link", link, "symbolic link"},
		{"not a directory", file, "not a directory"},
		{"missing parent", filepath.Join(parent, "absent", "s"), "parent must exist"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newCarrier(deps{Config: config{host: testHost, socketDir: tc.dir}})
			err := c.start(t.Context())
			if err == nil {
				t.Fatal("start accepted the socket directory")
			}
			for _, part := range []string{socketDirKey, tc.want} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not name %q", err, part)
				}
			}
			if tc.name != "missing parent" && !strings.Contains(err.Error(), "no group or other permission bits") {
				t.Errorf("error %q does not state the requirement", err)
			}
		})
	}
	if err := newCarrier(deps{Config: config{host: testHost, socketDir: good}}).start(t.Context()); err != nil {
		t.Errorf("start refused a directory that meets the requirements: %v", err)
	}
}
