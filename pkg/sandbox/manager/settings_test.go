package manager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/settings"
)

// layeredStore is a settings.Store that answers from per-layer values. A
// tenant layer without a row answers from the global layer, as the real store
// does.
type layeredStore struct {
	mu      sync.Mutex
	values  map[settings.Layer]map[string]any
	failKey string
	err     error
	reads   []settings.Layer
}

// newLayeredStore returns a store whose global layer holds the declared
// defaults.
func newLayeredStore() *layeredStore {
	s := &layeredStore{values: map[settings.Layer]map[string]any{}}
	d := settingDefaults
	for path, value := range map[string]any{
		maxSandboxesPath: d.MaxSandboxes, tenantMaxSandboxesPath: d.TenantMaxSandboxes,
		defaultCPUMillisPath: d.DefaultCPUMillis, defaultMemoryBytesPath: d.DefaultMemoryBytes,
		defaultPIDsPath: d.DefaultPIDs, commandTimeoutPath: d.CommandTimeout,
		cancelGracePath: d.CancelGrace, recordLimitPath: d.RecordLimit, fileLimitPath: d.FileLimit,
		callLimitPath: d.CallLimit, callTimeoutPath: d.CallTimeout,
		execTimeoutPath: d.ExecTimeout, startGracePath: d.StartGrace, leaseDurationPath: d.LeaseDuration,
	} {
		s.put(settings.Global(), path, value)
	}
	return s
}

func (s *layeredStore) put(layer settings.Layer, key string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.values[layer] == nil {
		s.values[layer] = map[string]any{}
	}
	s.values[layer][key] = value
}

func (s *layeredStore) fail(key string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failKey, s.err = key, err
}

func (s *layeredStore) Get(layer settings.Layer, key string, target any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads = append(s.reads, layer)
	if key == s.failKey && s.err != nil {
		return s.err
	}
	value, ok := s.values[layer][key]
	if !ok {
		value, ok = s.values[settings.Global()][key]
	}
	if !ok {
		return settings.ErrUnknownKey
	}
	reflect.ValueOf(target).Elem().Set(reflect.ValueOf(value))
	return nil
}

func (s *layeredStore) Set(context.Context, settings.Write) error { return nil }

func (s *layeredStore) Delete(context.Context, settings.Layer, string, string) error { return nil }

func (s *layeredStore) List(context.Context, settings.Layer) ([]settings.Entry, error) {
	return nil, nil
}

func (s *layeredStore) Declared() []settings.DeclaredItem { return nil }

func (s *layeredStore) WrittenAt(settings.Layer, string) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

func (s *layeredStore) Read(key string, reads ...settings.LayerRead) ([]settings.LayerReadResult, error) {
	results := make([]settings.LayerReadResult, len(reads))
	for _, read := range reads {
		if err := s.Get(read.Layer, key, read.Target); err != nil {
			return nil, err
		}
	}
	return results, nil
}

// lockedBuffer is a log sink that several goroutines may write.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newTunablesLogger() (*slog.Logger, *lockedBuffer) {
	out := &lockedBuffer{}
	return slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug})), out
}

func errorLines(out *lockedBuffer) []string {
	var lines []string
	for line := range strings.SplitSeq(out.String(), "\n") {
		if strings.Contains(line, "level=ERROR") {
			lines = append(lines, line)
		}
	}
	return lines
}

// TestSettingsDeclareFourteenItems checks the key set and the declared defaults.
func TestSettingsDeclareFourteenItems(t *testing.T) {
	schema := settingsSchema()
	want := []string{
		"max-sandboxes", "tenant-max-sandboxes", "default-cpu-millis", "default-memory-bytes",
		"default-pids", "command-timeout", "cancel-grace", "record-limit", "file-limit",
		"call-limit", "call-timeout", "exec-timeout", "start-grace", "lease-duration",
	}
	if len(schema.Items) != len(want) {
		t.Errorf("the schema declares %d items, want %d", len(schema.Items), len(want))
	}
	for _, name := range want {
		item, ok := schema.Items[name]
		if !ok {
			t.Errorf("the schema declares no item %q", name)
			continue
		}
		if item.Description == "" || item.Domain.Rule() == "" {
			t.Errorf("%s declares no description or no domain rule", name)
		}
		if item.TenantAccess != settings.TenantNone {
			t.Errorf("%s declares a tenant surface, want none", name)
		}
		wantRuleKey := ""
		if name == "default-pids" {
			wantRuleKey = "sandbox.manager.default-pids.rule"
		}
		if item.RuleKey != wantRuleKey {
			t.Errorf("%s has rule key %q, want %q", name, item.RuleKey, wantRuleKey)
		}
	}
	if minDefaultPIDs != 16 {
		t.Errorf("minDefaultPIDs is %d, want 16, the number the default-pids rule text names", minDefaultPIDs)
	}
	if schema.Namespace != "sandbox.manager" || len(schema.Mounts) != 1 || schema.Mounts[0].Path != "" {
		t.Fatalf("the schema is %+v, want one mount at the root of sandbox.manager", schema)
	}
	wantDefaults := sandboxSettings{
		DefaultPIDs: 1024, CancelGrace: 10 * time.Second, RecordLimit: 1 << 30, FileLimit: 16 << 20,
		CallLimit: 1 << 20, CallTimeout: 30 * time.Second, ExecTimeout: 30 * time.Second,
		StartGrace: time.Minute, LeaseDuration: 2 * time.Minute,
	}
	if settingDefaults != wantDefaults {
		t.Errorf("the declared defaults are %+v, want %+v", settingDefaults, wantDefaults)
	}
	if mounted, ok := schema.Mounts[0].Value.(*sandboxSettings); !ok || *mounted != wantDefaults {
		t.Errorf("the mounted value is %+v, want the declared defaults", schema.Mounts[0].Value)
	}
}

// TestSettingsDeclareStructuredRules checks the kind and bounds each item's
// domain declares; default-pids keeps a text rule.
func TestSettingsDeclareStructuredRules(t *testing.T) {
	type rule struct {
		kind   settings.RuleKind
		lo, hi any
	}
	const sec = time.Second
	want := map[string]rule{
		"max-sandboxes":        {settings.RuleIntegersAtLeast, int64(0), nil},
		"tenant-max-sandboxes": {settings.RuleIntegersAtLeast, int64(0), nil},
		"default-cpu-millis":   {settings.RuleIntegersAtLeast, int64(0), nil},
		"default-memory-bytes": {settings.RuleIntegersAtLeast, int64(0), nil},
		"default-pids":         {settings.RuleText, nil, nil},
		"command-timeout":      {settings.RuleDurationsAtLeast, time.Duration(0), nil},
		"cancel-grace":         {settings.RuleDurationsBetween, sec, 5 * time.Minute},
		"record-limit":         {settings.RuleBytesAtLeast, int64(16 << 20), nil},
		"file-limit":           {settings.RuleBytesAtLeast, int64(1), nil},
		"call-limit":           {settings.RuleBytesAtLeast, int64(1), nil},
		"call-timeout":         {settings.RuleDurationsBetween, sec, 10 * time.Minute},
		"exec-timeout":         {settings.RuleDurationsBetween, sec, 10 * time.Minute},
		"start-grace":          {settings.RuleDurationsBetween, 10 * sec, time.Hour},
		"lease-duration":       {settings.RuleDurationsBetween, 10 * sec, time.Hour},
	}
	items := settingsSchema().Items
	for name, w := range want {
		item, ok := items[name]
		if !ok {
			t.Errorf("the schema declares no item %q", name)
			continue
		}
		if got := item.Domain.Kind(); got != w.kind {
			t.Errorf("%s has rule kind %q, want %q", name, got, w.kind)
		}
		if lo, hi := item.Domain.Bounds(); lo != w.lo || hi != w.hi {
			t.Errorf("%s has bounds (%v, %v), want (%v, %v)", name, lo, hi, w.lo, w.hi)
		}
	}
}

// TestSettingsDomains checks each domain at its bounds, one value inside and
// one outside.
func TestSettingsDomains(t *testing.T) {
	type bound[T any] struct {
		name   string
		admits func(T) bool
		in     []T
		out    []T
	}
	ints := []bound[int64]{
		{"max-sandboxes", countInDomain, []int64{0, 1}, []int64{-1}},
		{"tenant-max-sandboxes", countInDomain, []int64{0, 7}, []int64{-1}},
		{"default-cpu-millis", countInDomain, []int64{0, 500}, []int64{-1}},
		{"default-memory-bytes", countInDomain, []int64{0, 1 << 30}, []int64{-1}},
		{"default-pids", pidsInDomain, []int64{0, 16, 1024}, []int64{-1, 1, 15}},
		{"record-limit", recordLimitInDomain, []int64{16 << 20, 1 << 30}, []int64{0, 16<<20 - 1}},
		{"file-limit", fileLimitInDomain, []int64{1, 16 << 20}, []int64{0, -1}},
		{"call-limit", callLimitInDomain, []int64{1, 1 << 20, math.MaxInt64}, []int64{0, -1}},
	}
	for _, c := range ints {
		for _, v := range c.in {
			if !c.admits(v) {
				t.Errorf("%s refuses %d, want it admitted", c.name, v)
			}
		}
		for _, v := range c.out {
			if c.admits(v) {
				t.Errorf("%s admits %d, want it refused", c.name, v)
			}
		}
	}
	const ms = time.Millisecond
	durations := []bound[time.Duration]{
		{"command-timeout", timeoutInDomain, []time.Duration{0, ms}, []time.Duration{-ms}},
		{
			"cancel-grace", cancelGraceInDomain,
			[]time.Duration{time.Second, 5 * time.Minute},
			[]time.Duration{time.Second - ms, 5*time.Minute + ms},
		},
		{
			"call-timeout", callTimeoutInDomain,
			[]time.Duration{time.Second, 10 * time.Minute, 30 * time.Second},
			[]time.Duration{0, time.Second - ms, 10*time.Minute + ms},
		},
		{
			"exec-timeout", execTimeoutInDomain,
			[]time.Duration{time.Second, 10 * time.Minute},
			[]time.Duration{time.Second - ms, 10*time.Minute + ms},
		},
		{
			"start-grace", startGraceInDomain,
			[]time.Duration{10 * time.Second, time.Hour},
			[]time.Duration{10*time.Second - ms, time.Hour + ms},
		},
		{
			"lease-duration", leaseDurationInDomain,
			[]time.Duration{10 * time.Second, time.Hour},
			[]time.Duration{10*time.Second - ms, time.Hour + ms},
		},
	}
	for _, c := range durations {
		for _, v := range c.in {
			if !c.admits(v) {
				t.Errorf("%s refuses %s, want it admitted", c.name, v)
			}
		}
		for _, v := range c.out {
			if c.admits(v) {
				t.Errorf("%s admits %s, want it refused", c.name, v)
			}
		}
	}
}

// TestTunablesWithoutStoreUseDefaults checks that all twelve reads answer the
// declared defaults when no settings module is assembled.
func TestTunablesWithoutStoreUseDefaults(t *testing.T) {
	logger, out := newTunablesLogger()
	tun := newSettingsTunables(nil, logger)
	ctx := t.Context()

	if v, err := tun.maxSandboxes(ctx); err != nil || v != 0 {
		t.Errorf("maxSandboxes = %d, %v, want 0", v, err)
	}
	if v, err := tun.tenantMaxSandboxes(ctx, "acme"); err != nil || v != 0 {
		t.Errorf("tenantMaxSandboxes = %d, %v, want 0", v, err)
	}
	wantLimits := sandbox.Limits{PIDs: 1024}
	if v, err := tun.defaultLimits(ctx); err != nil || v != wantLimits {
		t.Errorf("defaultLimits = %+v, %v, want %+v", v, err, wantLimits)
	}
	if v, err := tun.commandTimeout(ctx); err != nil || v != 0 {
		t.Errorf("commandTimeout = %s, %v, want 0", v, err)
	}
	if v := tun.cancelGrace(ctx); v != 10*time.Second {
		t.Errorf("cancelGrace = %s, want 10s", v)
	}
	if v := tun.recordLimit(ctx); v != 1<<30 {
		t.Errorf("recordLimit = %d, want 1 GiB", v)
	}
	if v := tun.fileLimit(ctx); v != 16<<20 {
		t.Errorf("fileLimit = %d, want 16 MiB", v)
	}
	if v := tun.callLimit(ctx); v != 1<<20 {
		t.Errorf("callLimit = %d, want 1 MiB", v)
	}
	if v := tun.callTimeout(ctx); v != 30*time.Second {
		t.Errorf("callTimeout = %s, want 30s", v)
	}
	if v := tun.execTimeout(ctx); v != 30*time.Second {
		t.Errorf("execTimeout = %s, want 30s", v)
	}
	if v := tun.startGrace(ctx); v != time.Minute {
		t.Errorf("startGrace = %s, want 1m", v)
	}
	if v := tun.leaseDuration(ctx); v != 2*time.Minute {
		t.Errorf("leaseDuration = %s, want 2m", v)
	}
	if lines := errorLines(out); len(lines) != 0 {
		t.Errorf("reading the defaults logged %v, want nothing", lines)
	}
}

// TestTunablesStrictReadsFailClosed checks the four reads that answer errors.
func TestTunablesStrictReadsFailClosed(t *testing.T) {
	boom := errors.New("the store is down")
	g := settings.Global()
	reads := []struct {
		name string
		keys []string
		bad  any
		call func(tun *settingsTunables, ctx context.Context) (any, error)
		want any
		set  map[string]any
	}{
		{
			name: "maxSandboxes", keys: []string{maxSandboxesPath}, bad: int64(-1),
			call: func(tun *settingsTunables, ctx context.Context) (any, error) { return tun.maxSandboxes(ctx) },
			set:  map[string]any{maxSandboxesPath: int64(25)}, want: int64(25),
		},
		{
			name: "tenantMaxSandboxes", keys: []string{tenantMaxSandboxesPath}, bad: int64(-1),
			call: func(tun *settingsTunables, ctx context.Context) (any, error) {
				return tun.tenantMaxSandboxes(ctx, "acme")
			},
			set: map[string]any{tenantMaxSandboxesPath: int64(7)}, want: int64(7),
		},
		{
			name: "commandTimeout", keys: []string{commandTimeoutPath}, bad: -time.Second,
			call: func(tun *settingsTunables, ctx context.Context) (any, error) { return tun.commandTimeout(ctx) },
			set:  map[string]any{commandTimeoutPath: 3 * time.Minute}, want: 3 * time.Minute,
		},
		{
			name: "defaultLimits cpu", keys: []string{defaultCPUMillisPath}, bad: int64(-1),
			call: func(tun *settingsTunables, ctx context.Context) (any, error) { return tun.defaultLimits(ctx) },
			set: map[string]any{
				defaultCPUMillisPath: int64(1500), defaultMemoryBytesPath: int64(1 << 28), defaultPIDsPath: int64(64),
			},
			want: sandbox.Limits{CPUMillis: 1500, MemoryBytes: 1 << 28, PIDs: 64},
		},
		{
			name: "defaultLimits memory", keys: []string{defaultMemoryBytesPath}, bad: int64(-1),
			call: func(tun *settingsTunables, ctx context.Context) (any, error) { return tun.defaultLimits(ctx) },
		},
		{
			name: "defaultLimits pids", keys: []string{defaultPIDsPath}, bad: int64(8),
			call: func(tun *settingsTunables, ctx context.Context) (any, error) { return tun.defaultLimits(ctx) },
		},
	}
	for _, c := range reads {
		t.Run(c.name, func(t *testing.T) {
			logger, out := newTunablesLogger()
			key := c.keys[0]

			failing := newLayeredStore()
			failing.fail(key, boom)
			if _, err := c.call(newSettingsTunables(failing, logger), t.Context()); !errors.Is(err, boom) {
				t.Errorf("a failing read answered %v, want the read error", err)
			}

			outside := newLayeredStore()
			outside.put(g, key, c.bad)
			if _, err := c.call(newSettingsTunables(outside, logger), t.Context()); err == nil ||
				!strings.Contains(err.Error(), key) {
				t.Errorf("an out-of-domain value answered %v, want an error naming %s", err, key)
			}

			if c.set != nil {
				good := newLayeredStore()
				for k, v := range c.set {
					good.put(g, k, v)
				}
				got, err := c.call(newSettingsTunables(good, logger), t.Context())
				if err != nil || got != c.want {
					t.Errorf("a set value answered %v, %v, want %v", got, err, c.want)
				}
			}

			done, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := c.call(newSettingsTunables(newLayeredStore(), logger), done); !errors.Is(err, context.Canceled) {
				t.Errorf("an ended context answered %v, want context.Canceled", err)
			}
			if lines := errorLines(out); len(lines) != 0 {
				t.Errorf("a strict read logged %v, want nothing", lines)
			}
		})
	}
}

// TestTunablesLenientReadsFallBack checks the eight reads that take the declared
// default, log one Error line per fault and log the same fault again after a
// recovery.
func TestTunablesLenientReadsFallBack(t *testing.T) {
	boom := errors.New("the store is down")
	g := settings.Global()
	reads := []struct {
		name string
		path string
		bad  any
		good any
		call func(tun *settingsTunables) any
		want any
		set  any
	}{
		{
			"cancelGrace", cancelGracePath, 6 * time.Minute, 20 * time.Second,
			func(tun *settingsTunables) any { return tun.cancelGrace(context.Background()) },
			settingDefaults.CancelGrace, 20 * time.Second,
		},
		{
			"recordLimit", recordLimitPath, int64(1), int64(32 << 20),
			func(tun *settingsTunables) any { return tun.recordLimit(context.Background()) },
			settingDefaults.RecordLimit, int64(32 << 20),
		},
		{
			"fileLimit", fileLimitPath, int64(0), int64(1 << 20),
			func(tun *settingsTunables) any { return tun.fileLimit(context.Background()) },
			settingDefaults.FileLimit, int64(1 << 20),
		},
		{
			"callLimit", callLimitPath, int64(0), int64(1 << 22),
			func(tun *settingsTunables) any { return tun.callLimit(context.Background()) },
			settingDefaults.CallLimit, int64(1 << 22),
		},
		{
			"callTimeout", callTimeoutPath, 11 * time.Minute, 5 * time.Second,
			func(tun *settingsTunables) any { return tun.callTimeout(context.Background()) },
			settingDefaults.CallTimeout, 5 * time.Second,
		},
		{
			"execTimeout", execTimeoutPath, 11 * time.Minute, 5 * time.Second,
			func(tun *settingsTunables) any { return tun.execTimeout(context.Background()) },
			settingDefaults.ExecTimeout, 5 * time.Second,
		},
		{
			"startGrace", startGracePath, time.Second, 5 * time.Minute,
			func(tun *settingsTunables) any { return tun.startGrace(context.Background()) },
			settingDefaults.StartGrace, 5 * time.Minute,
		},
		{
			"leaseDuration", leaseDurationPath, 2 * time.Hour, 5 * time.Minute,
			func(tun *settingsTunables) any { return tun.leaseDuration(context.Background()) },
			settingDefaults.LeaseDuration, 5 * time.Minute,
		},
	}
	for _, c := range reads {
		t.Run(c.name, func(t *testing.T) {
			logger, out := newTunablesLogger()
			store := newLayeredStore()
			tun := newSettingsTunables(store, logger)

			store.fail(c.path, boom)
			for range 3 {
				if got := c.call(tun); got != c.want {
					t.Fatalf("a failing read answered %v, want the default %v", got, c.want)
				}
			}
			lines := errorLines(out)
			if len(lines) != 1 {
				t.Fatalf("three failing reads logged %d Error lines, want 1: %v", len(lines), lines)
			}
			for _, field := range []string{"key=" + c.path, "cause=\"the store is down\""} {
				if !strings.Contains(lines[0], field) {
					t.Errorf("the Error line %q lacks %s", lines[0], field)
				}
			}

			store.fail("", nil)
			store.put(g, c.path, c.set)
			if got := c.call(tun); got != c.set {
				t.Errorf("a set value answered %v, want %v", got, c.set)
			}
			if got := len(errorLines(out)); got != 1 {
				t.Errorf("a recovered read logged again: %d Error lines, want 1", got)
			}

			store.fail(c.path, boom)
			for range 2 {
				if got := c.call(tun); got != c.want {
					t.Fatalf("a failing read after a recovery answered %v, want the default %v", got, c.want)
				}
			}
			if got := len(errorLines(out)); got != 2 {
				t.Errorf("the same fault after a recovery gave %d Error lines in all, want 2", got)
			}

			store.fail("", nil)
			store.put(g, c.path, c.bad)
			for range 2 {
				if got := c.call(tun); got != c.want {
					t.Fatalf("an out-of-domain value answered %v, want the default %v", got, c.want)
				}
			}
			lines = errorLines(out)
			if len(lines) != 3 {
				t.Fatalf("an out-of-domain value gave %d Error lines in all, want 3: %v", len(lines), lines)
			}
			if !strings.Contains(lines[2], "cause="+fmt.Sprint(c.bad)) {
				t.Errorf("the Error line %q does not carry the value %v", lines[2], c.bad)
			}
		})
	}
}

// TestTenantMaxSandboxesReadsTenantLayer checks that the tenant limit reads the
// tenant layer, falls back to the global row, and never panics on an
// identifier the tenant layer cannot name.
func TestTenantMaxSandboxesReadsTenantLayer(t *testing.T) {
	logger, _ := newTunablesLogger()
	store := newLayeredStore()
	store.put(settings.Global(), tenantMaxSandboxesPath, int64(5))
	store.put(settings.ForTenant("acme"), tenantMaxSandboxesPath, int64(9))
	tun := newSettingsTunables(store, logger)

	if v, err := tun.tenantMaxSandboxes(t.Context(), "acme"); err != nil || v != 9 {
		t.Errorf("a tenant with a row got %d, %v, want 9", v, err)
	}
	if v, err := tun.tenantMaxSandboxes(t.Context(), "other"); err != nil || v != 5 {
		t.Errorf("a tenant without a row got %d, %v, want the global 5", v, err)
	}
	if got := store.reads[0]; got != settings.ForTenant("acme") {
		t.Errorf("the first read used layer %v, want the tenant layer", got)
	}

	before := len(store.reads)
	for _, id := range []string{"", "a b", "a\nb", "\t"} {
		if _, err := tun.tenantMaxSandboxes(t.Context(), id); err == nil {
			t.Errorf("the identifier %q was accepted, want an error", id)
		}
	}
	if len(store.reads) != before {
		t.Error("an invalid identifier reached the store")
	}

	store.put(settings.ForTenant("acme"), tenantMaxSandboxesPath, int64(-2))
	if _, err := tun.tenantMaxSandboxes(t.Context(), "acme"); err == nil {
		t.Error("an out-of-domain tenant value was accepted, want an error")
	}
}

// TestDefaultLimitsFillsOnlyThreeFields checks the fields defaultLimits leaves
// at their zero value.
func TestDefaultLimitsFillsOnlyThreeFields(t *testing.T) {
	logger, _ := newTunablesLogger()
	store := newLayeredStore()
	g := settings.Global()
	store.put(g, defaultCPUMillisPath, int64(2000))
	store.put(g, defaultMemoryBytesPath, int64(1<<31))
	store.put(g, defaultPIDsPath, int64(128))
	got, err := newSettingsTunables(store, logger).defaultLimits(t.Context())
	if err != nil {
		t.Fatalf("defaultLimits: %v", err)
	}
	want := sandbox.Limits{CPUMillis: 2000, MemoryBytes: 1 << 31, PIDs: 128}
	if got != want {
		t.Errorf("defaultLimits = %+v, want %+v", got, want)
	}
}
