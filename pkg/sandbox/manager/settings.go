package manager

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
)

const settingsNamespace = "sandbox.manager"

const (
	maxSandboxesPath       = settingsNamespace + ".max-sandboxes"
	tenantMaxSandboxesPath = settingsNamespace + ".tenant-max-sandboxes"
	defaultCPUMillisPath   = settingsNamespace + ".default-cpu-millis"
	defaultMemoryBytesPath = settingsNamespace + ".default-memory-bytes"
	defaultPIDsPath        = settingsNamespace + ".default-pids"
	commandTimeoutPath     = settingsNamespace + ".command-timeout"
	cancelGracePath        = settingsNamespace + ".cancel-grace"
	recordLimitPath        = settingsNamespace + ".record-limit"
	fileLimitPath          = settingsNamespace + ".file-limit"
	callLimitPath          = settingsNamespace + ".call-limit"
	callTimeoutPath        = settingsNamespace + ".call-timeout"
	execTimeoutPath        = settingsNamespace + ".exec-timeout"
	startGracePath         = settingsNamespace + ".start-grace"
	leaseDurationPath      = settingsNamespace + ".lease-duration"
)

const (
	minDefaultPIDs = 16
	minRecordLimit = 16 << 20

	minCancelGrace   = time.Second
	maxCancelGrace   = 5 * time.Minute
	minCallTimeout   = time.Second
	maxCallTimeout   = 10 * time.Minute
	minExecTimeout   = time.Second
	maxExecTimeout   = 10 * time.Minute
	minStartGrace    = 10 * time.Second
	maxStartGrace    = time.Hour
	minLeaseDuration = 10 * time.Second
	maxLeaseDuration = time.Hour
)

// sandboxSettings mounts the fourteen settings; its field values are the
// declared defaults.
type sandboxSettings struct {
	MaxSandboxes       int64         `config:"max-sandboxes"`
	TenantMaxSandboxes int64         `config:"tenant-max-sandboxes"`
	DefaultCPUMillis   int64         `config:"default-cpu-millis"`
	DefaultMemoryBytes int64         `config:"default-memory-bytes"`
	DefaultPIDs        int64         `config:"default-pids"`
	CommandTimeout     time.Duration `config:"command-timeout"`
	CancelGrace        time.Duration `config:"cancel-grace"`
	RecordLimit        int64         `config:"record-limit"`
	FileLimit          int64         `config:"file-limit"`
	CallLimit          int64         `config:"call-limit"`
	CallTimeout        time.Duration `config:"call-timeout"`
	ExecTimeout        time.Duration `config:"exec-timeout"`
	StartGrace         time.Duration `config:"start-grace"`
	LeaseDuration      time.Duration `config:"lease-duration"`
}

var settingDefaults = sandboxSettings{
	MaxSandboxes:       0,
	TenantMaxSandboxes: 0,
	DefaultCPUMillis:   0,
	DefaultMemoryBytes: 0,
	DefaultPIDs:        1024,
	CommandTimeout:     0,
	CancelGrace:        10 * time.Second,
	RecordLimit:        1 << 30,
	FileLimit:          16 << 20,
	CallLimit:          1 << 20,
	CallTimeout:        30 * time.Second,
	ExecTimeout:        30 * time.Second,
	StartGrace:         time.Minute,
	LeaseDuration:      2 * time.Minute,
}

func countInDomain(v int64) bool { return v >= 0 }

func pidsInDomain(v int64) bool { return v == 0 || v >= minDefaultPIDs }

func timeoutInDomain(d time.Duration) bool { return d >= 0 }

func cancelGraceInDomain(d time.Duration) bool { return d >= minCancelGrace && d <= maxCancelGrace }

func recordLimitInDomain(v int64) bool { return v >= minRecordLimit }

func fileLimitInDomain(v int64) bool { return v > 0 }

func callLimitInDomain(v int64) bool { return v > 0 }

func callTimeoutInDomain(d time.Duration) bool { return d >= minCallTimeout && d <= maxCallTimeout }

func execTimeoutInDomain(d time.Duration) bool { return d >= minExecTimeout && d <= maxExecTimeout }

func startGraceInDomain(d time.Duration) bool { return d >= minStartGrace && d <= maxStartGrace }

func leaseDurationInDomain(d time.Duration) bool {
	return d >= minLeaseDuration && d <= maxLeaseDuration
}

func settingItem(path, description string, domain settings.Domain) settings.Item {
	return settings.Item{
		TitleKey:       path + ".title",
		DescriptionKey: path + ".description",
		Description:    description,
		Domain:         domain,
	}
}

func withRuleKey(item settings.Item, key string) settings.Item {
	item.RuleKey = key
	return item
}

func settingsSchema() settings.Schema {
	return settings.Schema{
		Namespace: settingsNamespace,
		Mounts:    []settings.Mount{{Value: &settingDefaults}},
		Items: map[string]settings.Item{
			"max-sandboxes": settingItem(maxSandboxesPath,
				"the most sandboxes running in the whole deployment, where zero means no limit; "+
					"read at every create and resume",
				settings.IntegersAtLeast(0, countInDomain)),
			"tenant-max-sandboxes": settingItem(tenantMaxSandboxesPath,
				"the most sandboxes one tenant has running, where zero means no limit; read at "+
					"every create and resume, and a tenant may hold its own value",
				settings.IntegersAtLeast(0, countInDomain)),
			"default-cpu-millis": settingItem(defaultCPUMillisPath,
				"the CPU limit in thousandths of a core taken when a declaration gives none, "+
					"where zero means no limit; fixed on the sandbox at creation",
				settings.IntegersAtLeast(0, countInDomain)),
			"default-memory-bytes": settingItem(defaultMemoryBytesPath,
				"the memory limit in bytes taken when a declaration gives none, where zero means "+
					"no limit; fixed on the sandbox at creation",
				settings.IntegersAtLeast(0, countInDomain)),
			"default-pids": withRuleKey(settingItem(defaultPIDsPath,
				"the process count limit taken when a declaration gives none, where zero means "+
					"no limit; fixed on the sandbox at creation",
				settings.DomainOf("zero or at least 16", pidsInDomain)), defaultPIDsPath+".rule"),
			"command-timeout": settingItem(commandTimeoutPath,
				"the timeout taken when a command gives none, where zero means no limit; read "+
					"when the command starts",
				settings.DurationsAtLeast(0, timeoutInDomain)),
			"cancel-grace": settingItem(cancelGracePath,
				"the grace between a request ending and the forced end, and the wait for the "+
					"rest of the session after the first process exits; read when a command starts",
				settings.DurationsBetween(minCancelGrace, maxCancelGrace, cancelGraceInDomain)),
			"record-limit": settingItem(recordLimitPath,
				"the total of the unread output of all commands in one sandbox, in bytes; read "+
					"when a command starts",
				settings.BytesAtLeast(minRecordLimit, recordLimitInDomain)),
			"file-limit": settingItem(fileLimitPath,
				"the size limit in bytes of a file written or read through the sandbox; read at "+
					"every file write and read",
				settings.BytesAtLeast(1, fileLimitInDomain)),
			"call-limit": settingItem(callLimitPath,
				"the size limit in bytes of one request a sandbox sends out and of its answer; "+
					"read at every request",
				settings.BytesAtLeast(1, callLimitInDomain)),
			"call-timeout": settingItem(callTimeoutPath,
				"the time limit of a call handler on one request from a sandbox; read at every request",
				settings.DurationsBetween(minCallTimeout, maxCallTimeout, callTimeoutInDomain)),
			"exec-timeout": settingItem(execTimeoutPath,
				"the time limit of one short call to the supervisor; read at every call",
				settings.DurationsBetween(minExecTimeout, maxExecTimeout, execTimeoutInDomain)),
			"start-grace": settingItem(startGracePath,
				"how long a command may take from its latest start attempt to appear in the "+
					"sandbox; read at every state query",
				settings.DurationsBetween(minStartGrace, maxStartGrace, startGraceInDomain)),
			"lease-duration": settingItem(leaseDurationPath,
				"the period of one lease on a sandbox; read at every acquisition",
				settings.DurationsBetween(minLeaseDuration, maxLeaseDuration, leaseDurationInDomain)),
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

func strictRead[T any](ctx context.Context, t *settingsTunables, layer func() settings.Layer,
	path string, fallback T, inDomain func(T) bool,
) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if t.store == nil {
		return fallback, nil
	}
	v, err := settings.Get[T](t.store, layer(), path)
	if err != nil {
		return zero, fmt.Errorf("%s: reading the setting %s: %w", settingsNamespace, path, err)
	}
	if !inDomain(v) {
		return zero, fmt.Errorf("%s: the setting %s holds %v, which is outside its domain",
			settingsNamespace, path, v)
	}
	return v, nil
}

func lenientRead[T any](t *settingsTunables, path string, fallback T, inDomain func(T) bool) T {
	if t.store == nil {
		return fallback
	}
	v, err := settings.Get[T](t.store, settings.Global(), path)
	switch {
	case err != nil:
		t.report(path, "the setting cannot be read, so its declared default is used", err.Error())
		return fallback
	case !inDomain(v):
		t.report(path, "the setting holds a value outside its domain, so its declared default is used",
			fmt.Sprint(v))
		return fallback
	}
	t.report(path, "", "")
	return v
}

// report writes one Error line per distinct fault of a setting and forgets the
// fault once the setting reads well again.
func (t *settingsTunables) report(path, problem, detail string) {
	t.mu.Lock()
	last, reported := t.reported[path]
	switch {
	case problem == "":
		delete(t.reported, path)
	case !reported || last != detail:
		t.reported[path] = detail
	default:
		problem = ""
	}
	t.mu.Unlock()
	if problem != "" {
		t.logger.Error(settingsNamespace+": "+problem, slog.String("key", path), slog.String("cause", detail))
	}
}

func globalLayer() settings.Layer { return settings.Global() }

func (t *settingsTunables) maxSandboxes(ctx context.Context) (int64, error) {
	return strictRead(ctx, t, globalLayer, maxSandboxesPath, settingDefaults.MaxSandboxes, countInDomain)
}

func (t *settingsTunables) tenantMaxSandboxes(ctx context.Context, tenantID string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !tenant.IsIdentifier(tenantID) {
		return 0, fmt.Errorf("%s: %q is not a tenant identifier, so %s has no layer to read",
			settingsNamespace, tenantID, tenantMaxSandboxesPath)
	}
	return strictRead(ctx, t, func() settings.Layer { return settings.ForTenant(tenantID) },
		tenantMaxSandboxesPath, settingDefaults.TenantMaxSandboxes, countInDomain)
}

func (t *settingsTunables) defaultLimits(ctx context.Context) (sandbox.Limits, error) {
	cpu, err := strictRead(ctx, t, globalLayer, defaultCPUMillisPath, settingDefaults.DefaultCPUMillis, countInDomain)
	if err != nil {
		return sandbox.Limits{}, err
	}
	memory, err := strictRead(ctx, t, globalLayer, defaultMemoryBytesPath, settingDefaults.DefaultMemoryBytes, countInDomain)
	if err != nil {
		return sandbox.Limits{}, err
	}
	pids, err := strictRead(ctx, t, globalLayer, defaultPIDsPath, settingDefaults.DefaultPIDs, pidsInDomain)
	if err != nil {
		return sandbox.Limits{}, err
	}
	return sandbox.Limits{CPUMillis: cpu, MemoryBytes: memory, PIDs: pids}, nil
}

func (t *settingsTunables) commandTimeout(ctx context.Context) (time.Duration, error) {
	return strictRead(ctx, t, globalLayer, commandTimeoutPath, settingDefaults.CommandTimeout, timeoutInDomain)
}

func (t *settingsTunables) cancelGrace(context.Context) time.Duration {
	return lenientRead(t, cancelGracePath, settingDefaults.CancelGrace, cancelGraceInDomain)
}

func (t *settingsTunables) recordLimit(context.Context) int64 {
	return lenientRead(t, recordLimitPath, settingDefaults.RecordLimit, recordLimitInDomain)
}

func (t *settingsTunables) fileLimit(context.Context) int64 {
	return lenientRead(t, fileLimitPath, settingDefaults.FileLimit, fileLimitInDomain)
}

func (t *settingsTunables) callLimit(context.Context) int64 {
	return lenientRead(t, callLimitPath, settingDefaults.CallLimit, callLimitInDomain)
}

func (t *settingsTunables) callTimeout(context.Context) time.Duration {
	return lenientRead(t, callTimeoutPath, settingDefaults.CallTimeout, callTimeoutInDomain)
}

func (t *settingsTunables) execTimeout(context.Context) time.Duration {
	return lenientRead(t, execTimeoutPath, settingDefaults.ExecTimeout, execTimeoutInDomain)
}

func (t *settingsTunables) startGrace(context.Context) time.Duration {
	return lenientRead(t, startGracePath, settingDefaults.StartGrace, startGraceInDomain)
}

func (t *settingsTunables) leaseDuration(context.Context) time.Duration {
	return lenientRead(t, leaseDurationPath, settingDefaults.LeaseDuration, leaseDurationInDomain)
}
