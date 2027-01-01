package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/settings"
)

// scriptedStore is a settings.Store whose reads answer what a case set:
// a duration per key, or an error for a key.
type scriptedStore struct {
	settings.Store

	mu       sync.Mutex
	values   map[string]time.Duration
	failures map[string]error
	layers   []settings.Layer
}

func newScriptedStore() *scriptedStore {
	return &scriptedStore{values: map[string]time.Duration{}, failures: map[string]error{}}
}

func (s *scriptedStore) set(key string, value time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = value
	delete(s.failures, key)
}

func (s *scriptedStore) fail(key string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures[key] = err
}

func (s *scriptedStore) Get(layer settings.Layer, key string, target any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.layers = append(s.layers, layer)
	if err := s.failures[key]; err != nil {
		return err
	}
	value, ok := s.values[key]
	if !ok {
		return settings.ErrUnknownKey
	}
	out, ok := target.(*time.Duration)
	if !ok {
		return settings.ErrTypeMismatch
	}
	*out = value
	return nil
}

// lockedLog is a log sink that several goroutines may write.
type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedLog) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedLog) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newLockedLogger() (*slog.Logger, *lockedLog) {
	out := &lockedLog{}
	return slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug})), out
}

// linesAt returns the lines of out written at the level, ERROR, WARN or INFO.
func linesAt(out *lockedLog, level string) []string {
	var lines []string
	for line := range strings.SplitSeq(out.String(), "\n") {
		if strings.Contains(line, "level="+level) {
			lines = append(lines, line)
		}
	}
	return lines
}

type settingCase struct {
	name   string
	path   string
	in     []time.Duration
	out    []time.Duration
	read   func(tun tunables) time.Duration
	def    time.Duration
	admits func(time.Duration) bool
}

func settingCases() []settingCase {
	const ms = time.Millisecond
	ctx := context.Background()
	return []settingCase{
		{
			"converge-interval", convergeIntervalPath,
			[]time.Duration{10 * time.Second, time.Hour, 90 * time.Second},
			[]time.Duration{10*time.Second - ms, time.Hour + ms, 0, -time.Second},
			func(tun tunables) time.Duration { return tun.convergeInterval(ctx) },
			time.Minute, convergeIntervalInDomain,
		},
		{
			"lease-duration", leaseDurationPath,
			[]time.Duration{10 * time.Second, time.Hour, 3 * time.Minute},
			[]time.Duration{10*time.Second - ms, time.Hour + ms, 0},
			func(tun tunables) time.Duration { return tun.leaseDuration(ctx) },
			2 * time.Minute, leaseDurationInDomain,
		},
		{
			"helper-retry", helperRetryPath,
			[]time.Duration{0, ms, 30 * time.Minute, 10 * time.Minute},
			[]time.Duration{-ms, 30*time.Minute + ms},
			func(tun tunables) time.Duration { return tun.helperRetry(ctx) },
			5 * time.Minute, helperRetryInDomain,
		},
		{
			"liveness-interval", livenessIntervalPath,
			[]time.Duration{time.Minute, 24 * time.Hour, time.Hour},
			[]time.Duration{time.Minute - ms, 24*time.Hour + ms, 0},
			func(tun tunables) time.Duration { return tun.livenessInterval(ctx) },
			10 * time.Minute, livenessIntervalInDomain,
		},
		{
			"write-timeout", writeTimeoutPath,
			[]time.Duration{time.Second, 10 * time.Minute, time.Minute},
			[]time.Duration{time.Second - ms, 10*time.Minute + ms, 0},
			func(tun tunables) time.Duration { return tun.writeTimeout(ctx) },
			30 * time.Second, writeTimeoutInDomain,
		},
	}
}

// TestSettingsDeclareFiveItems checks the key set, the declared defaults, the
// namespace and that every item carries a description and a domain rule.
func TestSettingsDeclareFiveItems(t *testing.T) {
	schema := settingsSchema()
	if schema.Namespace != "credential.delivery" || len(schema.Mounts) != 1 || schema.Mounts[0].Path != "" {
		t.Fatalf("the schema is %+v, want one mount at the root of credential.delivery", schema)
	}
	want := []string{"converge-interval", "lease-duration", "helper-retry", "liveness-interval", "write-timeout"}
	if len(schema.Items) != len(want) {
		t.Errorf("the schema declares %d items, want %d", len(schema.Items), len(want))
	}
	bounds := map[string][2]time.Duration{
		"converge-interval": {minConvergeInterval, maxConvergeInterval},
		"lease-duration":    {minLeaseDuration, maxLeaseDuration},
		"helper-retry":      {0, maxHelperRetry},
		"liveness-interval": {minLivenessInterval, maxLivenessInterval},
		"write-timeout":     {minWriteTimeout, maxWriteTimeout},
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
		lo, hi := item.Domain.Bounds()
		if item.Domain.Kind() != settings.RuleDurationsBetween || lo != bounds[name][0] || hi != bounds[name][1] {
			t.Errorf("%s is a %q rule with bounds %v and %v, want durations-between %v and %v",
				name, item.Domain.Kind(), lo, hi, bounds[name][0], bounds[name][1])
		}
		if item.TenantAccess != settings.TenantNone {
			t.Errorf("%s declares a tenant surface, want none", name)
		}
		if item.TitleKey != settingsNamespace+"."+name+".title" ||
			item.DescriptionKey != settingsNamespace+"."+name+".description" {
			t.Errorf("%s has the keys %q and %q", name, item.TitleKey, item.DescriptionKey)
		}
	}
	wantDefaults := deliverySettings{
		ConvergeInterval: time.Minute,
		LeaseDuration:    2 * time.Minute,
		HelperRetry:      5 * time.Minute,
		LivenessInterval: 10 * time.Minute,
		WriteTimeout:     30 * time.Second,
	}
	if settingDefaults != wantDefaults {
		t.Errorf("the declared defaults are %+v, want %+v", settingDefaults, wantDefaults)
	}
	if mounted, ok := schema.Mounts[0].Value.(*deliverySettings); !ok || *mounted != wantDefaults {
		t.Errorf("the mounted value is %+v, want the declared defaults", schema.Mounts[0].Value)
	}
	for _, c := range settingCases() {
		if c.def != c.read(newSettingsTunables(nil, nil)) {
			t.Errorf("%s: the case table's default disagrees with the declared one", c.name)
		}
	}
}

// TestSettingsDomains checks each domain at its bounds, with values inside and
// outside, including zero for helper-retry.
func TestSettingsDomains(t *testing.T) {
	cases := settingCases()
	if len(cases) != 5 {
		t.Fatalf("the case table holds %d settings, want 5", len(cases))
	}
	for _, c := range cases {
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

// TestTunablesWithoutStoreUseDefaults checks that all five reads answer the
// declared defaults and log nothing when no settings module is assembled.
func TestTunablesWithoutStoreUseDefaults(t *testing.T) {
	logger, out := newLockedLogger()
	tun := newSettingsTunables(nil, logger)
	for _, c := range settingCases() {
		if got := c.read(tun); got != c.def {
			t.Errorf("%s = %s, want the declared default %s", c.name, got, c.def)
		}
	}
	if out.String() != "" {
		t.Errorf("reading the defaults logged %q, want nothing", out.String())
	}
}

// TestTunablesLenientReadsFallBack checks that a read that fails or lies
// outside its domain takes the declared default, logs one Error line for the
// fault however often the setting is read, and logs the same fault again after
// the setting has read well in between.
func TestTunablesLenientReadsFallBack(t *testing.T) {
	boom := errors.New("the store is down")
	for _, c := range settingCases() {
		t.Run(c.name, func(t *testing.T) {
			logger, out := newLockedLogger()
			store := newScriptedStore()
			tun := newSettingsTunables(store, logger)
			good := c.in[0]

			store.fail(c.path, boom)
			for range 3 {
				if got := c.read(tun); got != c.def {
					t.Fatalf("a failing read answered %s, want the default %s", got, c.def)
				}
			}
			lines := linesAt(out, "ERROR")
			if len(lines) != 1 || !strings.Contains(lines[0], "key="+c.path) ||
				!strings.Contains(lines[0], "the store is down") {
				t.Fatalf("a failing read logged %q, want one Error line naming the key and the cause", lines)
			}

			store.set(c.path, good)
			if got := c.read(tun); got != good {
				t.Fatalf("after recovery the read answered %s, want %s", got, good)
			}
			store.set(c.path, c.out[0])
			for range 2 {
				if got := c.read(tun); got != c.def {
					t.Fatalf("an out-of-domain value answered %s, want the default %s", got, c.def)
				}
			}
			if lines = linesAt(out, "ERROR"); len(lines) != 2 || !strings.Contains(lines[1], "outside its domain") {
				t.Fatalf("an out-of-domain value logged %q, want one more Error line", lines)
			}

			store.set(c.path, good)
			c.read(tun)
			store.fail(c.path, boom)
			c.read(tun)
			if lines = linesAt(out, "ERROR"); len(lines) != 3 {
				t.Errorf("the same fault after a good read logged %d lines in all, want 3", len(lines))
			}
			for _, layer := range store.layers {
				if layer != settings.Global() {
					t.Errorf("a setting was read from the layer %v, want the global layer", layer)
				}
			}
		})
	}
}

func catalogKeys(t *testing.T, fsys fs.FS, name string) map[string]string {
	t.Helper()
	body, err := fs.ReadFile(fsys, name)
	if err != nil {
		t.Fatalf("reading %s: %v", name, err)
	}
	var keys map[string]string
	if err = json.Unmarshal(body, &keys); err != nil {
		t.Fatalf("decoding %s: %v", name, err)
	}
	return keys
}

// TestMessageCatalogKeys checks that the two locale files hold the same keys,
// that a non-empty text exists for the title and description of each of the
// five settings and for the two titles of the audit vocabulary, and that
// nothing else is in them.
func TestMessageCatalogKeys(t *testing.T) {
	m := Module()
	catalog := descriptorResource[i18n.Catalog](t, m)
	if catalog.FS == nil || catalog.Pattern != "locales/*.json" {
		t.Fatalf("the catalog is %+v, want a locales/*.json pattern over an embedded filesystem", catalog)
	}
	en := catalogKeys(t, catalog.FS, "locales/en-US.json")
	zh := catalogKeys(t, catalog.FS, "locales/zh-CN.json")
	for key := range en {
		if _, ok := zh[key]; !ok {
			t.Errorf("the key %q is in the English catalog but not the Chinese one", key)
		}
	}
	for key := range zh {
		if _, ok := en[key]; !ok {
			t.Errorf("the key %q is in the Chinese catalog but not the English one", key)
		}
	}

	var want []string
	for name, item := range descriptorResource[settings.Schema](t, m).Items {
		if item.TitleKey != settingsNamespace+"."+name+".title" ||
			item.DescriptionKey != settingsNamespace+"."+name+".description" {
			t.Errorf("%s names the keys %q and %q", name, item.TitleKey, item.DescriptionKey)
		}
		want = append(want, item.TitleKey, item.DescriptionKey)
	}
	vocab := vocabulary()
	for _, a := range vocab.Actions {
		want = append(want, a.TitleKey)
	}
	for _, o := range vocab.Outcomes {
		want = append(want, o.TitleKey)
	}
	if len(want) != 12 || len(en) != 12 {
		t.Errorf("the module names %d keys and the catalog holds %d, want 12 of each", len(want), len(en))
	}
	for _, key := range want {
		if en[key] == "" {
			t.Errorf("the English catalog carries no non-empty entry for %q", key)
		}
		if zh[key] == "" {
			t.Errorf("the Chinese catalog carries no non-empty entry for %q", key)
		}
	}
}
