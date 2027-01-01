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

	"github.com/vislake/speed/pkg/settings"
)

// tunableStore is a settings.Store that answers from per-layer values. A tenant
// layer without a row answers from the global layer, as the real store does.
type tunableStore struct {
	mu      sync.Mutex
	values  map[settings.Layer]map[string]any
	failKey string
	err     error
	reads   []settings.Layer
}

// newTunableStore returns a store whose global layer holds the declared
// defaults.
func newTunableStore() *tunableStore {
	s := &tunableStore{values: map[settings.Layer]map[string]any{}}
	d := settingDefaults
	for spec, value := range map[string]any{
		settingRenewBefore.path():          d.RenewBefore,
		settingRenewInterval.path():        d.RenewInterval,
		settingRenewTimeout.path():         d.RenewTimeout,
		settingRefreshTimeout.path():       d.RefreshTimeout,
		settingLeaseDuration.path():        d.LeaseDuration,
		settingUseIdleAfter.path():         d.UseIdleAfter,
		settingRevokeAttempts.path():       d.RevokeAttempts,
		settingScanInterval.path():         d.ScanInterval,
		settingSnapshotLimit.path():        d.SnapshotLimit,
		settingAuthSessionTTL.path():       d.AuthSessionTTL,
		settingExpiryNotice.path():         d.ExpiryNotice,
		settingTenantMaxCredentials.path(): d.TenantMaxCredentials,
		settingUserMaxCredentials.path():   d.UserMaxCredentials,
	} {
		s.put(settings.Global(), spec, value)
	}
	return s
}

func (s *tunableStore) put(layer settings.Layer, key string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.values[layer] == nil {
		s.values[layer] = map[string]any{}
	}
	s.values[layer][key] = value
}

func (s *tunableStore) fail(key string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failKey, s.err = key, err
}

func (s *tunableStore) readCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.reads)
}

func (s *tunableStore) Get(layer settings.Layer, key string, target any) error {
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

func (s *tunableStore) Set(context.Context, settings.Write) error { return nil }

func (s *tunableStore) Delete(context.Context, settings.Layer, string, string) error { return nil }

func (s *tunableStore) List(context.Context, settings.Layer) ([]settings.Entry, error) {
	return nil, nil
}

func (s *tunableStore) Declared() []settings.DeclaredItem { return nil }

func (s *tunableStore) WrittenAt(settings.Layer, string) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

func (s *tunableStore) Read(string, ...settings.LayerRead) ([]settings.LayerReadResult, error) {
	return nil, errors.New("tunableStore does not implement Read")
}

// tunableLog is a log sink that several goroutines may write.
type tunableLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *tunableLog) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *tunableLog) lines(level string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for line := range strings.SplitSeq(b.buf.String(), "\n") {
		if strings.Contains(line, "level="+level) {
			out = append(out, line)
		}
	}
	return out
}

func newTunableLogger() (*slog.Logger, *tunableLog) {
	out := &tunableLog{}
	return slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug})), out
}

// TestSettingsDeclareThirteenItems checks the key set, the declared defaults
// and that no item opens a tenant surface.
func TestSettingsDeclareThirteenItems(t *testing.T) {
	schema := settingsSchema()
	want := []string{
		"renew-before", "renew-interval", "renew-timeout", "refresh-timeout", "lease-duration",
		"use-idle-after", "revoke-attempts", "scan-interval", "snapshot-limit", "auth-session-ttl",
		"expiry-notice", "tenant-max-credentials", "user-max-credentials",
	}
	if len(schema.Items) != len(want) {
		t.Errorf("the schema declares %d items, want %d", len(schema.Items), len(want))
	}
	const ruleKey = "credential.manager.renew-before.rule"
	structured := map[string]struct {
		kind   settings.RuleKind
		lo, hi any
	}{
		"renew-interval":         {settings.RuleDurationsBetween, 10 * time.Second, time.Hour},
		"renew-timeout":          {settings.RuleDurationsBetween, time.Second, 10 * time.Minute},
		"refresh-timeout":        {settings.RuleDurationsBetween, 10 * time.Second, 30 * time.Minute},
		"lease-duration":         {settings.RuleDurationsBetween, 10 * time.Second, time.Hour},
		"scan-interval":          {settings.RuleDurationsBetween, 10 * time.Second, time.Hour},
		"auth-session-ttl":       {settings.RuleDurationsBetween, time.Minute, time.Hour},
		"use-idle-after":         {settings.RuleDurationsAtLeast, time.Duration(0), nil},
		"expiry-notice":          {settings.RuleDurationsAtLeast, time.Duration(0), nil},
		"revoke-attempts":        {settings.RuleIntegersAtLeast, int64(1), nil},
		"tenant-max-credentials": {settings.RuleIntegersAtLeast, int64(0), nil},
		"user-max-credentials":   {settings.RuleIntegersAtLeast, int64(0), nil},
		"snapshot-limit":         {settings.RuleBytesAtLeast, int64(1), nil},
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
		if name == "renew-before" {
			if item.Domain.Kind() != settings.RuleText || item.RuleKey != ruleKey {
				t.Errorf("renew-before is a %q rule with the key %q, want a text rule with %q",
					item.Domain.Kind(), item.RuleKey, ruleKey)
			}
			continue
		}
		wantRule := structured[name]
		lo, hi := item.Domain.Bounds()
		if item.Domain.Kind() != wantRule.kind || lo != wantRule.lo || hi != wantRule.hi || item.RuleKey != "" {
			t.Errorf("%s is a %q rule with bounds %v and %v and the key %q, want %q with %v and %v and no key",
				name, item.Domain.Kind(), lo, hi, item.RuleKey, wantRule.kind, wantRule.lo, wantRule.hi)
		}
	}
	if schema.Namespace != "credential.manager" || len(schema.Mounts) != 1 || schema.Mounts[0].Path != "" {
		t.Fatalf("the schema is %+v, want one mount at the root of credential.manager", schema)
	}
	wantDefaults := credentialSettings{
		RenewBefore: 1.0 / 3.0, RenewInterval: time.Minute, RenewTimeout: 20 * time.Second,
		RefreshTimeout: 5 * time.Minute, LeaseDuration: 10 * time.Minute, UseIdleAfter: 24 * time.Hour,
		RevokeAttempts: 10, ScanInterval: 5 * time.Minute, SnapshotLimit: 1 << 20,
		AuthSessionTTL: 10 * time.Minute, ExpiryNotice: 168 * time.Hour,
	}
	if settingDefaults != wantDefaults {
		t.Errorf("the declared defaults are %+v, want %+v", settingDefaults, wantDefaults)
	}
	if mounted, ok := schema.Mounts[0].Value.(*credentialSettings); !ok || *mounted != wantDefaults {
		t.Errorf("the mounted value is %+v, want the declared defaults", schema.Mounts[0].Value)
	}
}

func checkSettingDomain[T any](t *testing.T, spec settingSpec[T], in, out []T) {
	t.Helper()
	for _, v := range in {
		if !spec.admits(v) {
			t.Errorf("%s refuses %v, want it admitted", spec.name, v)
		}
	}
	for _, v := range out {
		if spec.admits(v) {
			t.Errorf("%s admits %v, want it refused", spec.name, v)
		}
	}
}

// TestSettingsDomains checks each domain at its bounds, one value inside and
// one outside.
func TestSettingsDomains(t *testing.T) {
	const ms = time.Millisecond
	checkSettingDomain(t, settingRenewBefore,
		[]float64{math.SmallestNonzeroFloat64, 0.25, 1.0 / 3.0, math.Nextafter(1, 0)},
		[]float64{0, 1, -0.5, 1.5, math.NaN(), math.Inf(1)})
	checkSettingDomain(t, settingRenewInterval,
		[]time.Duration{10 * time.Second, time.Minute, time.Hour},
		[]time.Duration{10*time.Second - ms, time.Hour + ms, 0})
	checkSettingDomain(t, settingRenewTimeout,
		[]time.Duration{time.Second, 20 * time.Second, 10 * time.Minute},
		[]time.Duration{time.Second - ms, 10*time.Minute + ms, 0})
	checkSettingDomain(t, settingRefreshTimeout,
		[]time.Duration{10 * time.Second, 5 * time.Minute, 30 * time.Minute},
		[]time.Duration{10*time.Second - ms, 30*time.Minute + ms, 0})
	checkSettingDomain(t, settingLeaseDuration,
		[]time.Duration{10 * time.Second, 10 * time.Minute, time.Hour},
		[]time.Duration{10*time.Second - ms, time.Hour + ms, 0})
	checkSettingDomain(t, settingUseIdleAfter,
		[]time.Duration{0, ms, 24 * time.Hour}, []time.Duration{-ms})
	checkSettingDomain(t, settingRevokeAttempts,
		[]int64{1, 10, math.MaxInt64}, []int64{0, -1})
	checkSettingDomain(t, settingScanInterval,
		[]time.Duration{10 * time.Second, 5 * time.Minute, time.Hour},
		[]time.Duration{10*time.Second - ms, time.Hour + ms, 0})
	checkSettingDomain(t, settingSnapshotLimit,
		[]int64{1, 1 << 20, math.MaxInt64}, []int64{0, -1})
	checkSettingDomain(t, settingAuthSessionTTL,
		[]time.Duration{time.Minute, 10 * time.Minute, time.Hour},
		[]time.Duration{time.Minute - ms, time.Hour + ms, 0})
	checkSettingDomain(t, settingExpiryNotice,
		[]time.Duration{0, ms, 168 * time.Hour}, []time.Duration{-ms})
	checkSettingDomain(t, settingTenantMaxCredentials,
		[]int64{0, 1, 500}, []int64{-1})
	checkSettingDomain(t, settingUserMaxCredentials,
		[]int64{0, 1, 500}, []int64{-1})
}

// TestTunablesWithoutStoreUseDefaults checks that all thirteen reads answer the
// declared defaults, and log nothing, when no settings module is assembled.
func TestTunablesWithoutStoreUseDefaults(t *testing.T) {
	logger, out := newTunableLogger()
	tun := newSettingsTunables(nil, logger)
	ctx := t.Context()

	for _, c := range []struct {
		name      string
		got, want any
	}{
		{"renewBefore", tun.renewBefore(ctx), 1.0 / 3.0},
		{"renewInterval", tun.renewInterval(ctx), time.Minute},
		{"renewTimeout", tun.renewTimeout(ctx), 20 * time.Second},
		{"refreshTimeout", tun.refreshTimeout(ctx), 5 * time.Minute},
		{"leaseDuration", tun.leaseDuration(ctx, 0), 10 * time.Minute},
		{"useIdleAfter", tun.useIdleAfter(ctx), 24 * time.Hour},
		{"revokeAttempts", tun.revokeAttempts(ctx), 10},
		{"scanInterval", tun.scanInterval(ctx), 5 * time.Minute},
		{"snapshotLimit", tun.snapshotLimit(ctx), int64(1 << 20)},
		{"authSessionTTL", tun.authSessionTTL(ctx), 10 * time.Minute},
		{"expiryNotice", tun.expiryNotice(ctx), 168 * time.Hour},
		{"tenantMaxCredentials", tun.tenantMaxCredentials(ctx, "acme"), 0},
		{"userMaxCredentials", tun.userMaxCredentials(ctx), 0},
	} {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
	if got := tun.tenantMaxCredentials(ctx, "a b"); got != 0 {
		t.Errorf("tenantMaxCredentials for an invalid identifier = %d, want 0", got)
	}
	if lines := out.lines("WARN"); len(lines) != 0 {
		t.Errorf("reading the defaults logged %v, want nothing", lines)
	}
}

// TestTunablesFallBackAndWarnOnce checks that a failing or out-of-domain read
// takes the declared default and logs one Warn line per fault, and logs the
// same fault again after a recovery.
func TestTunablesFallBackAndWarnOnce(t *testing.T) {
	boom := errors.New("the store is down")
	ctx := context.Background()
	reads := []struct {
		name    string
		path    string
		bad     any
		set     any
		call    func(tun *settingsTunables) any
		want    any
		wantSet any
	}{
		{
			"renewBefore", settingRenewBefore.path(), 1.0, 0.5,
			func(tun *settingsTunables) any { return tun.renewBefore(ctx) },
			settingDefaults.RenewBefore, 0.5,
		},
		{
			"renewInterval", settingRenewInterval.path(), 5 * time.Second, 2 * time.Minute,
			func(tun *settingsTunables) any { return tun.renewInterval(ctx) },
			settingDefaults.RenewInterval, 2 * time.Minute,
		},
		{
			"renewTimeout", settingRenewTimeout.path(), 11 * time.Minute, 30 * time.Second,
			func(tun *settingsTunables) any { return tun.renewTimeout(ctx) },
			settingDefaults.RenewTimeout, 30 * time.Second,
		},
		{
			"refreshTimeout", settingRefreshTimeout.path(), time.Second, 10 * time.Minute,
			func(tun *settingsTunables) any { return tun.refreshTimeout(ctx) },
			settingDefaults.RefreshTimeout, 10 * time.Minute,
		},
		{
			"leaseDuration", settingLeaseDuration.path(), 2 * time.Hour, 5 * time.Minute,
			func(tun *settingsTunables) any { return tun.leaseDuration(ctx, 0) },
			settingDefaults.LeaseDuration, 5 * time.Minute,
		},
		{
			"useIdleAfter", settingUseIdleAfter.path(), -time.Second, time.Hour,
			func(tun *settingsTunables) any { return tun.useIdleAfter(ctx) },
			settingDefaults.UseIdleAfter, time.Hour,
		},
		{
			"revokeAttempts", settingRevokeAttempts.path(), int64(0), int64(3),
			func(tun *settingsTunables) any { return tun.revokeAttempts(ctx) },
			int(settingDefaults.RevokeAttempts), 3,
		},
		{
			"scanInterval", settingScanInterval.path(), 2 * time.Hour, time.Minute,
			func(tun *settingsTunables) any { return tun.scanInterval(ctx) },
			settingDefaults.ScanInterval, time.Minute,
		},
		{
			"snapshotLimit", settingSnapshotLimit.path(), int64(0), int64(4 << 20),
			func(tun *settingsTunables) any { return tun.snapshotLimit(ctx) },
			settingDefaults.SnapshotLimit, int64(4 << 20),
		},
		{
			"authSessionTTL", settingAuthSessionTTL.path(), 30 * time.Second, 30 * time.Minute,
			func(tun *settingsTunables) any { return tun.authSessionTTL(ctx) },
			settingDefaults.AuthSessionTTL, 30 * time.Minute,
		},
		{
			"expiryNotice", settingExpiryNotice.path(), -time.Hour, 24 * time.Hour,
			func(tun *settingsTunables) any { return tun.expiryNotice(ctx) },
			settingDefaults.ExpiryNotice, 24 * time.Hour,
		},
		{
			"userMaxCredentials", settingUserMaxCredentials.path(), int64(-1), int64(20),
			func(tun *settingsTunables) any { return tun.userMaxCredentials(ctx) },
			int(settingDefaults.UserMaxCredentials), 20,
		},
	}
	for _, c := range reads {
		t.Run(c.name, func(t *testing.T) {
			logger, out := newTunableLogger()
			store := newTunableStore()
			tun := newSettingsTunables(store, logger)

			store.put(settings.Global(), c.path, c.set)
			if got := c.call(tun); got != c.wantSet {
				t.Fatalf("a set value answered %v, want %v", got, c.wantSet)
			}
			if lines := out.lines("WARN"); len(lines) != 0 {
				t.Fatalf("a good read logged %v, want nothing", lines)
			}

			store.fail(c.path, boom)
			for range 3 {
				if got := c.call(tun); got != c.want {
					t.Fatalf("a failing read answered %v, want the default %v", got, c.want)
				}
			}
			lines := out.lines("WARN")
			if len(lines) != 1 {
				t.Fatalf("three failing reads logged %d Warn lines, want 1: %v", len(lines), lines)
			}
			for _, field := range []string{"key=" + c.path, "cause=\"the store is down\""} {
				if !strings.Contains(lines[0], field) {
					t.Errorf("the Warn line %q lacks %s", lines[0], field)
				}
			}

			store.fail("", nil)
			if got := c.call(tun); got != c.wantSet {
				t.Errorf("a recovered read answered %v, want %v", got, c.wantSet)
			}
			if got := len(out.lines("WARN")); got != 1 {
				t.Errorf("a recovered read logged again: %d Warn lines, want 1", got)
			}

			store.fail(c.path, boom)
			for range 2 {
				if got := c.call(tun); got != c.want {
					t.Fatalf("a failing read after a recovery answered %v, want the default %v", got, c.want)
				}
			}
			if got := len(out.lines("WARN")); got != 2 {
				t.Errorf("the same fault after a recovery gave %d Warn lines in all, want 2", got)
			}

			store.fail("", nil)
			store.put(settings.Global(), c.path, c.bad)
			for range 2 {
				if got := c.call(tun); got != c.want {
					t.Fatalf("an out-of-domain value answered %v, want the default %v", got, c.want)
				}
			}
			lines = out.lines("WARN")
			if len(lines) != 3 {
				t.Fatalf("an out-of-domain value gave %d Warn lines in all, want 3: %v", len(lines), lines)
			}
			if !strings.Contains(lines[2], "cause="+fmt.Sprint(c.bad)) {
				t.Errorf("the Warn line %q does not carry the value %v", lines[2], c.bad)
			}
			if got := len(out.lines("ERROR")); got != 0 {
				t.Errorf("a read logged %d Error lines, want none", got)
			}
		})
	}
}

// TestTunablesLeaseDuration checks that the lease is the larger of the setting
// and the time limit plus one minute.
func TestTunablesLeaseDuration(t *testing.T) {
	logger, _ := newTunableLogger()
	store := newTunableStore()
	tun := newSettingsTunables(store, logger)
	ctx := t.Context()
	lease := settingLeaseDuration.path()

	store.put(settings.Global(), lease, 30*time.Minute)
	if got := tun.leaseDuration(ctx, 5*time.Minute); got != 30*time.Minute {
		t.Errorf("a setting above the limit plus a minute gave %s, want the setting 30m0s", got)
	}
	store.put(settings.Global(), lease, 10*time.Minute)
	if got := tun.leaseDuration(ctx, 20*time.Minute); got != 21*time.Minute {
		t.Errorf("a setting below the limit plus a minute gave %s, want 21m0s", got)
	}
	if got := tun.leaseDuration(ctx, 9*time.Minute); got != 10*time.Minute {
		t.Errorf("a setting equal to the limit plus a minute gave %s, want 10m0s", got)
	}
	if got := newSettingsTunables(nil, logger).leaseDuration(ctx, 30*time.Minute); got != 31*time.Minute {
		t.Errorf("without a store a limit above the default gave %s, want 31m0s", got)
	}
}

// TestTunablesTenantLayer checks that the tenant limit reads the tenant layer,
// falls back to the global row, and never panics on an identifier the tenant
// layer cannot name.
func TestTunablesTenantLayer(t *testing.T) {
	logger, out := newTunableLogger()
	store := newTunableStore()
	path := settingTenantMaxCredentials.path()
	store.put(settings.Global(), path, int64(5))
	store.put(settings.ForTenant("acme"), path, int64(9))
	tun := newSettingsTunables(store, logger)
	ctx := t.Context()

	if got := tun.tenantMaxCredentials(ctx, "acme"); got != 9 {
		t.Errorf("a tenant with a row got %d, want 9", got)
	}
	if got := tun.tenantMaxCredentials(ctx, "other"); got != 5 {
		t.Errorf("a tenant without a row got %d, want the global 5", got)
	}
	if got := store.reads[0]; got != settings.ForTenant("acme") {
		t.Errorf("the first read used layer %v, want the tenant layer", got)
	}
	if got := tun.userMaxCredentials(ctx); got != 0 {
		t.Errorf("the user limit got %d, want 0", got)
	}
	if got := store.reads[len(store.reads)-1]; got != settings.Global() {
		t.Errorf("the user limit read layer %v, want the global layer", got)
	}

	before := store.readCount()
	for _, id := range []string{"", "a b", "a\nb", "\t"} {
		for range 2 {
			if got := tun.tenantMaxCredentials(ctx, id); got != 0 {
				t.Errorf("the identifier %q got %d, want the default 0", id, got)
			}
		}
	}
	if store.readCount() != before {
		t.Error("an invalid identifier reached the store")
	}
	lines := out.lines("WARN")
	if len(lines) != 4 {
		t.Fatalf("four invalid identifiers read twice each logged %d Warn lines, want 4: %v", len(lines), lines)
	}
	if !strings.Contains(lines[1], "key="+path) || !strings.Contains(lines[1], "cause=") {
		t.Errorf("the Warn line %q lacks the key or the cause", lines[1])
	}

	store.put(settings.ForTenant("acme"), path, int64(-2))
	for range 2 {
		if got := tun.tenantMaxCredentials(ctx, "acme"); got != 0 {
			t.Errorf("an out-of-domain tenant value got %d, want the default 0", got)
		}
	}
	if got := len(out.lines("WARN")); got != 5 {
		t.Errorf("an out-of-domain tenant value gave %d Warn lines in all, want 5", got)
	}
	store.put(settings.ForTenant("acme"), path, int64(7))
	if got := tun.tenantMaxCredentials(ctx, "acme"); got != 7 {
		t.Errorf("a recovered tenant value got %d, want 7", got)
	}
	store.put(settings.ForTenant("acme"), path, int64(-2))
	tun.tenantMaxCredentials(ctx, "acme")
	if got := len(out.lines("WARN")); got != 6 {
		t.Errorf("the same tenant fault after a recovery gave %d Warn lines in all, want 6", got)
	}
}
