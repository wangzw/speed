package delivery

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/vislake/speed/pkg/settings"
)

const settingsNamespace = ModuleName

const (
	convergeIntervalPath = settingsNamespace + ".converge-interval"
	leaseDurationPath    = settingsNamespace + ".lease-duration"
	helperRetryPath      = settingsNamespace + ".helper-retry"
	livenessIntervalPath = settingsNamespace + ".liveness-interval"
	writeTimeoutPath     = settingsNamespace + ".write-timeout"
	maxHelperRetry       = 30 * time.Minute
	minConvergeInterval  = 10 * time.Second
	maxConvergeInterval  = time.Hour
	minLeaseDuration     = 10 * time.Second
	maxLeaseDuration     = time.Hour
	minLivenessInterval  = time.Minute
	maxLivenessInterval  = 24 * time.Hour
	minWriteTimeout      = time.Second
	maxWriteTimeout      = 10 * time.Minute
)

// deliverySettings mounts the five settings; its field values are the declared
// defaults.
type deliverySettings struct {
	ConvergeInterval time.Duration `config:"converge-interval"`
	LeaseDuration    time.Duration `config:"lease-duration"`
	HelperRetry      time.Duration `config:"helper-retry"`
	LivenessInterval time.Duration `config:"liveness-interval"`
	WriteTimeout     time.Duration `config:"write-timeout"`
}

var settingDefaults = deliverySettings{
	ConvergeInterval: time.Minute,
	LeaseDuration:    2 * time.Minute,
	HelperRetry:      5 * time.Minute,
	LivenessInterval: 10 * time.Minute,
	WriteTimeout:     30 * time.Second,
}

func convergeIntervalInDomain(d time.Duration) bool {
	return d >= minConvergeInterval && d <= maxConvergeInterval
}

func leaseDurationInDomain(d time.Duration) bool {
	return d >= minLeaseDuration && d <= maxLeaseDuration
}

func helperRetryInDomain(d time.Duration) bool { return d >= 0 && d <= maxHelperRetry }

func livenessIntervalInDomain(d time.Duration) bool {
	return d >= minLivenessInterval && d <= maxLivenessInterval
}

func writeTimeoutInDomain(d time.Duration) bool {
	return d >= minWriteTimeout && d <= maxWriteTimeout
}

func settingItem(path, description string, domain settings.Domain) settings.Item {
	return settings.Item{
		TitleKey:       path + ".title",
		DescriptionKey: path + ".description",
		Description:    description,
		Domain:         domain,
	}
}

func settingsSchema() settings.Schema {
	return settings.Schema{
		Namespace: settingsNamespace,
		Mounts:    []settings.Mount{{Value: &settingDefaults}},
		Items: map[string]settings.Item{
			"converge-interval": settingItem(convergeIntervalPath,
				"how often the convergence loop runs; read again after each interval, so a change "+
					"takes effect from the next round",
				settings.DomainOf("the durations from ten seconds to one hour", convergeIntervalInDomain)),
			"lease-duration": settingItem(leaseDurationPath,
				"the period of one lease on an environment; read at every acquisition",
				settings.DomainOf("the durations from ten seconds to one hour", leaseDurationInDomain)),
			"helper-retry": settingItem(helperRetryPath,
				"how long a helper program that cannot reach the platform retries, written into its "+
					"configuration file, where zero means no retry; read when the file is next written",
				settings.DomainOf("zero or a duration up to thirty minutes", helperRetryInDomain)),
			"liveness-interval": settingItem(livenessIntervalPath,
				"how often the liveness check runs; read again after each interval, so a change "+
					"takes effect from the next check",
				settings.DomainOf("the durations from one minute to twenty-four hours", livenessIntervalInDomain)),
			"write-timeout": settingItem(writeTimeoutPath,
				"the time limit of one call to a carrier; read at every call",
				settings.DomainOf("the durations from one second to ten minutes", writeTimeoutInDomain)),
		},
	}
}

// settingsTunables implements tunables over a settings.Store, which may be nil
// when no settings module is assembled. Every read is lenient: a value that
// cannot be read or lies outside its domain gives the declared default.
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

func (t *settingsTunables) read(path string, fallback time.Duration, inDomain func(time.Duration) bool) time.Duration {
	if t.store == nil {
		return fallback
	}
	v, err := settings.Get[time.Duration](t.store, settings.Global(), path)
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

func (t *settingsTunables) convergeInterval(context.Context) time.Duration {
	return t.read(convergeIntervalPath, settingDefaults.ConvergeInterval, convergeIntervalInDomain)
}

func (t *settingsTunables) leaseDuration(context.Context) time.Duration {
	return t.read(leaseDurationPath, settingDefaults.LeaseDuration, leaseDurationInDomain)
}

func (t *settingsTunables) helperRetry(context.Context) time.Duration {
	return t.read(helperRetryPath, settingDefaults.HelperRetry, helperRetryInDomain)
}

func (t *settingsTunables) livenessInterval(context.Context) time.Duration {
	return t.read(livenessIntervalPath, settingDefaults.LivenessInterval, livenessIntervalInDomain)
}

func (t *settingsTunables) writeTimeout(context.Context) time.Duration {
	return t.read(writeTimeoutPath, settingDefaults.WriteTimeout, writeTimeoutInDomain)
}
