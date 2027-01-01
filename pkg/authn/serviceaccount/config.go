package serviceaccount

import (
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/settings"
)

const (
	secretUsesItem      = "secret-uses"
	secretMaxTTLItem    = "secret-max-ttl" //nolint:gosec // G101: a setting key name, not a credential.
	secretRetentionItem = "secret-retention"

	secretMaxTTLPath    = ModuleName + "." + secretMaxTTLItem
	secretRetentionPath = ModuleName + "." + secretRetentionItem

	recentWindowPath = "authn.mfa.recent-window"
	checkTTLPath     = "authn.session.check-ttl"
)

const (
	useExchange = "exchange"
	useDirect   = "direct"
)

type uses struct {
	exchange bool
	direct   bool
}

type moduleConfig struct {
	// SecretUses names the accepted service-secret uses.
	SecretUses []string `config:"secret-uses"`
}

var configDefaults = moduleConfig{SecretUses: []string{useExchange, useDirect}}

func (c moduleConfig) resolve() (uses, error) {
	var out uses
	for i, name := range c.SecretUses {
		switch name {
		case useExchange:
			out.exchange = true
		case useDirect:
			out.direct = true
		default:
			return uses{}, fmt.Errorf("%w: %s.%s holds %q at position %d; the accepted uses are %q and %q, "+
				"or an empty list for neither", authn.ErrInvalidConfig, ModuleName, secretUsesItem, name, i,
				useExchange, useDirect)
		}
	}
	return out, nil
}

func schema() config.Schema {
	return config.Schema{
		Namespace: ModuleName,
		Mounts:    []config.Mount{{Value: &configDefaults}},
		Items: map[string]config.Item{
			secretUsesItem: {
				Origins: config.OriginPrimary,
				Description: "the ways a service secret may be presented: exchange for client_credentials, " +
					"direct for an Authorization: Bearer credential; absent accepts both, and an explicit " +
					"empty list accepts neither",
			},
		},
	}
}

type options struct {
	SecretMaxTTL    time.Duration `config:"secret-max-ttl"`
	SecretRetention time.Duration `config:"secret-retention"`
}

var defaults = options{
	SecretMaxTTL:    0,
	SecretRetention: 720 * time.Hour,
}

const (
	secretMaxTTLMin     = time.Hour
	secretMaxTTLMax     = 87600 * time.Hour
	secretRetentionMin  = time.Hour
	secretRetentionMax  = 8760 * time.Hour
	defaultRecentWindow = 10 * time.Minute
	minRecentWindow     = time.Minute
	maxRecentWindow     = time.Hour
	defaultCheckTTL     = 5 * time.Second
	maxCheckTTL         = 60 * time.Second
)

func secretMaxTTLInDomain(d time.Duration) bool {
	return d == 0 || (d >= secretMaxTTLMin && d <= secretMaxTTLMax)
}

func secretRetentionInDomain(d time.Duration) bool {
	return d >= secretRetentionMin && d <= secretRetentionMax
}

func recentWindowInDomain(d time.Duration) bool {
	return d >= minRecentWindow && d <= maxRecentWindow
}

func checkTTLInDomain(d time.Duration) bool { return d >= 0 && d <= maxCheckTTL }

func settingsSchema() settings.Schema {
	return settings.Schema{
		Namespace: ModuleName,
		Mounts:    []settings.Mount{{Value: &defaults}},
		Items: map[string]settings.Item{
			secretMaxTTLItem: {
				TitleKey:       secretMaxTTLPath + ".title",
				DescriptionKey: secretMaxTTLPath + ".description",
				RuleKey:        secretMaxTTLPath + ".rule",
				Description: "how long a service secret may live at most, zero leaving the lifetime " +
					"unbounded; a nonzero value requires a new secret to carry an expiry no later than " +
					"this, and secrets already issued are not affected",
				Domain: settings.DomainOf("0, or durations from 1h to 87600h",
					secretMaxTTLInDomain),
			},
			secretRetentionItem: {
				TitleKey:       secretRetentionPath + ".title",
				DescriptionKey: secretRetentionPath + ".description",
				Description: "how long an expired or revoked service-secret row is kept before the sweep " +
					"deletes it",
				Domain: settings.DurationsBetween(secretRetentionMin, secretRetentionMax, secretRetentionInDomain),
			},
		},
	}
}

// settingReader reads the settings this module acts on. With no store every
// setting reads as its declared default, as does a failed read or a value
// outside the domain; the fault is reported at Error once for as long as it stands.
type settingReader struct {
	store  settings.Store
	logger *slog.Logger

	mu       sync.Mutex
	reported map[string]string
}

func newSettingReader(store settings.Store, logger *slog.Logger) *settingReader {
	return &settingReader{store: store, logger: logger, reported: make(map[string]string)}
}

func readSetting[T any](r *settingReader, path string, fallback T, inDomain func(T) bool) T {
	if r.store == nil {
		return fallback
	}
	value, err := settings.Get[T](r.store, settings.Global(), path)
	switch {
	case err != nil:
		r.report(path, "the setting cannot be read, so its declared default is used", err.Error())
		return fallback
	case !inDomain(value):
		r.report(path, "the setting holds a value outside its domain, so its declared default is used",
			fmt.Sprint(value))
		return fallback
	}
	r.report(path, "", "")
	return value
}

func (r *settingReader) report(path, problem, detail string) {
	r.mu.Lock()
	last, reported := r.reported[path]
	switch {
	case problem == "":
		delete(r.reported, path)
	case !reported || last != detail:
		r.reported[path] = detail
	default:
		problem = ""
	}
	r.mu.Unlock()
	if problem != "" {
		r.logger.Error("authn: "+ModuleName+": "+problem, slog.String("setting", path))
	}
}

func (r *settingReader) secretMaxTTL() time.Duration {
	return readSetting(r, secretMaxTTLPath, defaults.SecretMaxTTL, secretMaxTTLInDomain)
}

func (r *settingReader) secretRetention() time.Duration {
	return readSetting(r, secretRetentionPath, defaults.SecretRetention, secretRetentionInDomain)
}

func (r *settingReader) recentWindow() time.Duration {
	return readSetting(r, recentWindowPath, defaultRecentWindow, recentWindowInDomain)
}

func (r *settingReader) checkTTL() time.Duration {
	return readSetting(r, checkTTLPath, defaultCheckTTL, checkTTLInDomain)
}
