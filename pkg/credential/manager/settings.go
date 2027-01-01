package manager

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
)

const settingsNamespace = "credential.manager"

const (
	leaseMargin = time.Minute

	minRenewInterval   = 10 * time.Second
	maxRenewInterval   = time.Hour
	minRenewTimeout    = time.Second
	maxRenewTimeout    = 10 * time.Minute
	minRefreshTimeout  = 10 * time.Second
	maxRefreshTimeout  = 30 * time.Minute
	minLeaseDuration   = 10 * time.Second
	maxLeaseDuration   = time.Hour
	minScanInterval    = 10 * time.Second
	maxScanInterval    = time.Hour
	minAuthSessionTTL  = time.Minute
	maxAuthSessionTTL  = time.Hour
	renewBeforeRuleKey = settingsNamespace + ".renew-before.rule"
)

// credentialSettings mounts the thirteen settings; its field values are the
// declared defaults.
type credentialSettings struct {
	RenewBefore          float64       `config:"renew-before"`
	RenewInterval        time.Duration `config:"renew-interval"`
	RenewTimeout         time.Duration `config:"renew-timeout"`
	RefreshTimeout       time.Duration `config:"refresh-timeout"`
	LeaseDuration        time.Duration `config:"lease-duration"`
	UseIdleAfter         time.Duration `config:"use-idle-after"`
	RevokeAttempts       int64         `config:"revoke-attempts"`
	ScanInterval         time.Duration `config:"scan-interval"`
	SnapshotLimit        int64         `config:"snapshot-limit"`
	AuthSessionTTL       time.Duration `config:"auth-session-ttl"`
	ExpiryNotice         time.Duration `config:"expiry-notice"`
	TenantMaxCredentials int64         `config:"tenant-max-credentials"`
	UserMaxCredentials   int64         `config:"user-max-credentials"`
}

var settingDefaults = credentialSettings{
	RenewBefore:          1.0 / 3.0,
	RenewInterval:        time.Minute,
	RenewTimeout:         20 * time.Second,
	RefreshTimeout:       5 * time.Minute,
	LeaseDuration:        10 * time.Minute,
	UseIdleAfter:         24 * time.Hour,
	RevokeAttempts:       10,
	ScanInterval:         5 * time.Minute,
	SnapshotLimit:        1 << 20,
	AuthSessionTTL:       10 * time.Minute,
	ExpiryNotice:         168 * time.Hour,
	TenantMaxCredentials: 0,
	UserMaxCredentials:   0,
}

// settingSpec declares one setting; admits judges every write and every read,
// and domain builds the declared domain around it.
type settingSpec[T any] struct {
	name        string
	fallback    T
	domain      func(admits func(T) bool) settings.Domain
	ruleKey     string
	admits      func(T) bool
	description string
}

func (s settingSpec[T]) path() string { return settingsNamespace + "." + s.name }

func (s settingSpec[T]) item() settings.Item {
	return settings.Item{
		TitleKey:       s.path() + ".title",
		DescriptionKey: s.path() + ".description",
		Description:    s.description,
		RuleKey:        s.ruleKey,
		Domain:         s.domain(s.admits),
	}
}

func settingCause(tenantID, detail string) string {
	if tenantID == "" {
		return detail
	}
	return "tenant " + tenantID + ": " + detail
}

func settingNotNegative[T ~int64](v T) bool { return v >= 0 }

func settingPositive[T ~int64](v T) bool { return v > 0 }

func settingAtLeast(lo int64) func(int64) bool { return func(v int64) bool { return v >= lo } }

func settingDurationBetween(lo, hi time.Duration) func(time.Duration) bool {
	return func(d time.Duration) bool { return d >= lo && d <= hi }
}

func settingTextRule[T any](rule string) func(func(T) bool) settings.Domain {
	return func(admits func(T) bool) settings.Domain { return settings.DomainOf(rule, admits) }
}

func settingDurationsBetween(lo, hi time.Duration) func(func(time.Duration) bool) settings.Domain {
	return func(admits func(time.Duration) bool) settings.Domain {
		return settings.DurationsBetween(lo, hi, admits)
	}
}

func settingDurationsAtLeast(lo time.Duration) func(func(time.Duration) bool) settings.Domain {
	return func(admits func(time.Duration) bool) settings.Domain { return settings.DurationsAtLeast(lo, admits) }
}

func settingIntegersAtLeast(lo int64) func(func(int64) bool) settings.Domain {
	return func(admits func(int64) bool) settings.Domain { return settings.IntegersAtLeast(lo, admits) }
}

func settingBytesAtLeast(lo int64) func(func(int64) bool) settings.Domain {
	return func(admits func(int64) bool) settings.Domain { return settings.BytesAtLeast(lo, admits) }
}

var (
	settingRenewBefore = settingSpec[float64]{
		name:     "renew-before",
		fallback: settingDefaults.RenewBefore,
		domain:   settingTextRule[float64]("greater than 0 and less than 1"),
		ruleKey:  renewBeforeRuleKey,
		admits:   func(v float64) bool { return v > 0 && v < 1 },
		description: "the share of a value's lifetime that must remain for a use to be renewed, taken " +
			"when the use gives none; read at every renewal decision",
	}
	settingRenewInterval = settingSpec[time.Duration]{
		name:     "renew-interval",
		fallback: settingDefaults.RenewInterval,
		domain:   settingDurationsBetween(minRenewInterval, maxRenewInterval),
		admits:   settingDurationBetween(minRenewInterval, maxRenewInterval),
		description: "the interval between rounds of the renewal loop; read at the start of the " +
			"next round",
	}
	settingRenewTimeout = settingSpec[time.Duration]{
		name:        "renew-timeout",
		fallback:    settingDefaults.RenewTimeout,
		domain:      settingDurationsBetween(minRenewTimeout, maxRenewTimeout),
		admits:      settingDurationBetween(minRenewTimeout, maxRenewTimeout),
		description: "the time limit of one renewal; read at every renewal",
	}
	settingRefreshTimeout = settingSpec[time.Duration]{
		name:        "refresh-timeout",
		fallback:    settingDefaults.RefreshTimeout,
		domain:      settingDurationsBetween(minRefreshTimeout, maxRefreshTimeout),
		admits:      settingDurationBetween(minRefreshTimeout, maxRefreshTimeout),
		description: "the time limit of one refresh of a directory credential; read at every refresh",
	}
	settingLeaseDuration = settingSpec[time.Duration]{
		name:     "lease-duration",
		fallback: settingDefaults.LeaseDuration,
		domain:   settingDurationsBetween(minLeaseDuration, maxLeaseDuration),
		admits:   settingDurationBetween(minLeaseDuration, maxLeaseDuration),
		description: "the period of the lease taken for a renewal, which is never shorter than the " +
			"renewal's time limit plus one minute; read at every lease",
	}
	settingUseIdleAfter = settingSpec[time.Duration]{
		name:     "use-idle-after",
		fallback: settingDefaults.UseIdleAfter,
		domain:   settingDurationsAtLeast(0),
		admits:   settingNotNegative[time.Duration],
		description: "how long a use may go without a request for its value before it stops being " +
			"renewed in the background, where zero means never; taken when the hold gives none and " +
			"read at the start of the next round",
	}
	settingRevokeAttempts = settingSpec[int64]{
		name:     "revoke-attempts",
		fallback: settingDefaults.RevokeAttempts,
		domain:   settingIntegersAtLeast(1),
		admits:   settingAtLeast(1),
		description: "the most times one value that must be revoked is tried; read after each " +
			"failed attempt",
	}
	settingScanInterval = settingSpec[time.Duration]{
		name:     "scan-interval",
		fallback: settingDefaults.ScanInterval,
		domain:   settingDurationsBetween(minScanInterval, maxScanInterval),
		admits:   settingDurationBetween(minScanInterval, maxScanInterval),
		description: "the interval between rounds of the directory scan and the membership " +
			"reconciliation; read at the start of the next round",
	}
	settingSnapshotLimit = settingSpec[int64]{
		name:        "snapshot-limit",
		fallback:    settingDefaults.SnapshotLimit,
		domain:      settingBytesAtLeast(1),
		admits:      settingPositive[int64],
		description: "the size limit in bytes of one snapshot of a directory; read at every snapshot",
	}
	settingAuthSessionTTL = settingSpec[time.Duration]{
		name:        "auth-session-ttl",
		fallback:    settingDefaults.AuthSessionTTL,
		domain:      settingDurationsBetween(minAuthSessionTTL, maxAuthSessionTTL),
		admits:      settingDurationBetween(minAuthSessionTTL, maxAuthSessionTTL),
		description: "the lifetime of an authorization session; read at every Begin",
	}
	settingExpiryNotice = settingSpec[time.Duration]{
		name:     "expiry-notice",
		fallback: settingDefaults.ExpiryNotice,
		domain:   settingDurationsAtLeast(0),
		admits:   settingNotNegative[time.Duration],
		description: "how long before an original expires the near-expiry event is published, where " +
			"zero means it is never published; read at the start of the next round",
	}
	settingTenantMaxCredentials = settingSpec[int64]{
		name:     "tenant-max-credentials",
		fallback: settingDefaults.TenantMaxCredentials,
		domain:   settingIntegersAtLeast(0),
		admits:   settingNotNegative[int64],
		description: "the most tenant-level credentials one tenant holds, where zero means no limit; " +
			"read at every creation, and a tenant may hold its own value",
	}
	settingUserMaxCredentials = settingSpec[int64]{
		name:     "user-max-credentials",
		fallback: settingDefaults.UserMaxCredentials,
		domain:   settingIntegersAtLeast(0),
		admits:   settingNotNegative[int64],
		description: "the most credentials one user holds in one tenant, where zero means no limit; " +
			"read at every creation",
	}
)

func settingsSchema() settings.Schema {
	return settings.Schema{
		Namespace: settingsNamespace,
		Mounts:    []settings.Mount{{Value: &settingDefaults}},
		Items: map[string]settings.Item{
			settingRenewBefore.name:          settingRenewBefore.item(),
			settingRenewInterval.name:        settingRenewInterval.item(),
			settingRenewTimeout.name:         settingRenewTimeout.item(),
			settingRefreshTimeout.name:       settingRefreshTimeout.item(),
			settingLeaseDuration.name:        settingLeaseDuration.item(),
			settingUseIdleAfter.name:         settingUseIdleAfter.item(),
			settingRevokeAttempts.name:       settingRevokeAttempts.item(),
			settingScanInterval.name:         settingScanInterval.item(),
			settingSnapshotLimit.name:        settingSnapshotLimit.item(),
			settingAuthSessionTTL.name:       settingAuthSessionTTL.item(),
			settingExpiryNotice.name:         settingExpiryNotice.item(),
			settingTenantMaxCredentials.name: settingTenantMaxCredentials.item(),
			settingUserMaxCredentials.name:   settingUserMaxCredentials.item(),
		},
	}
}

// settingsTunables implements tunables over a settings.Store, which may be nil
// when no settings module is assembled.
type settingsTunables struct {
	store  settings.Store
	logger *slog.Logger

	mu       sync.Mutex
	reported map[string]string
}

var _ tunables = (*settingsTunables)(nil)

func newSettingsTunables(store settings.Store, logger *slog.Logger) *settingsTunables {
	if logger == nil {
		logger = slog.Default()
	}
	return &settingsTunables{store: store, logger: logger, reported: make(map[string]string)}
}

func readSetting[T any](t *settingsTunables, spec settingSpec[T]) T {
	return readSettingAt(t, settings.Global(), spec.path(), "", spec)
}

// readSettingAt takes the declared default when the read fails or the value is
// outside the domain. faultKey tells one fault site from another; a non-empty
// tenantID is named in the cause.
func readSettingAt[T any](t *settingsTunables, layer settings.Layer, faultKey, tenantID string,
	spec settingSpec[T],
) T {
	if t.store == nil {
		return spec.fallback
	}
	v, err := settings.Get[T](t.store, layer, spec.path())
	switch {
	case err != nil:
		t.report(faultKey, spec.path(), "the setting cannot be read, so its declared default is used",
			settingCause(tenantID, err.Error()))
		return spec.fallback
	case !spec.admits(v):
		t.report(faultKey, spec.path(),
			"the setting holds a value outside its domain, so its declared default is used",
			settingCause(tenantID, fmt.Sprint(v)))
		return spec.fallback
	}
	t.report(faultKey, spec.path(), "", "")
	return v
}

// report writes one Warn line per distinct fault of a setting and forgets the
// fault once the setting reads well again.
func (t *settingsTunables) report(faultKey, key, problem, cause string) {
	t.mu.Lock()
	last, reported := t.reported[faultKey]
	switch {
	case problem == "":
		delete(t.reported, faultKey)
	case !reported || last != cause:
		t.reported[faultKey] = cause
	default:
		problem = ""
	}
	t.mu.Unlock()
	if problem != "" {
		t.logger.Warn(settingsNamespace+": "+problem, slog.String("key", key), slog.String("cause", cause))
	}
}

func (t *settingsTunables) renewBefore(context.Context) float64 {
	return readSetting(t, settingRenewBefore)
}

func (t *settingsTunables) renewInterval(context.Context) time.Duration {
	return readSetting(t, settingRenewInterval)
}

func (t *settingsTunables) renewTimeout(context.Context) time.Duration {
	return readSetting(t, settingRenewTimeout)
}

func (t *settingsTunables) refreshTimeout(context.Context) time.Duration {
	return readSetting(t, settingRefreshTimeout)
}

func (t *settingsTunables) leaseDuration(_ context.Context, timeout time.Duration) time.Duration {
	return max(readSetting(t, settingLeaseDuration), timeout+leaseMargin)
}

func (t *settingsTunables) useIdleAfter(context.Context) time.Duration {
	return readSetting(t, settingUseIdleAfter)
}

func (t *settingsTunables) revokeAttempts(context.Context) int {
	return int(readSetting(t, settingRevokeAttempts))
}

func (t *settingsTunables) scanInterval(context.Context) time.Duration {
	return readSetting(t, settingScanInterval)
}

func (t *settingsTunables) snapshotLimit(context.Context) int64 {
	return readSetting(t, settingSnapshotLimit)
}

func (t *settingsTunables) authSessionTTL(context.Context) time.Duration {
	return readSetting(t, settingAuthSessionTTL)
}

func (t *settingsTunables) expiryNotice(context.Context) time.Duration {
	return readSetting(t, settingExpiryNotice)
}

func (t *settingsTunables) userMaxCredentials(context.Context) int {
	return int(readSetting(t, settingUserMaxCredentials))
}

// tenantMaxCredentials judges the identifier first, because settings.ForTenant
// panics on one outside the tenant domain.
func (t *settingsTunables) tenantMaxCredentials(_ context.Context, tenantID string) int {
	spec := settingTenantMaxCredentials
	if !tenant.IsIdentifier(tenantID) {
		if t.store == nil {
			return int(spec.fallback)
		}
		t.report(spec.path()+"#identifier", spec.path(),
			"the tenant is not a tenant identifier, so the setting has no layer to read and its "+
				"declared default is used",
			fmt.Sprintf("%q is not a tenant identifier", tenantID))
		return int(spec.fallback)
	}
	return int(readSettingAt(t, settings.ForTenant(tenantID), spec.path()+"@"+tenantID, tenantID, spec))
}
