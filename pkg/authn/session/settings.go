package session

import (
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/vislake/speed/pkg/settings"
)

// The keys of the settings this module reads, relative to its namespace.
const (
	idleTimeoutKey     = "idle-timeout"
	absoluteTimeoutKey = "absolute-timeout"
	tokenAbsoluteKey   = "token-absolute-timeout"
	ssoAbsoluteKey     = "sso-absolute-timeout"
	touchIntervalKey   = "touch-interval"
	checkTTLKey        = "check-ttl"
	maxPerAccountKey   = "max-per-account"
	retentionKey       = "retention"

	idleTimeoutPath     = ConfigNamespace + "." + idleTimeoutKey
	absoluteTimeoutPath = ConfigNamespace + "." + absoluteTimeoutKey
	tokenAbsolutePath   = ConfigNamespace + "." + tokenAbsoluteKey
	ssoAbsolutePath     = ConfigNamespace + "." + ssoAbsoluteKey
	touchIntervalPath   = ConfigNamespace + "." + touchIntervalKey
	checkTTLPath        = ConfigNamespace + "." + checkTTLKey
	maxPerAccountPath   = ConfigNamespace + "." + maxPerAccountKey
	retentionPath       = ConfigNamespace + "." + retentionKey
)

// The domains of the settings: the one statement of each range. A stored value
// is judged against it again on every read.
const (
	idleTimeoutMin     = time.Minute
	idleTimeoutMax     = 24 * time.Hour
	absoluteTimeoutMin = 10 * time.Minute
	absoluteTimeoutMax = 30 * 24 * time.Hour
	tokenAbsoluteMin   = time.Hour
	tokenAbsoluteMax   = 8760 * time.Hour
	ssoAbsoluteMin     = 10 * time.Minute
	ssoAbsoluteMax     = 30 * 24 * time.Hour
	touchIntervalMin   = 5 * time.Second
	touchIntervalMax   = 10 * time.Minute
	checkTTLMax        = 60 * time.Second
	maxPerAccountMin   = 1
	maxPerAccountMax   = 1000
	retentionMin       = time.Hour
	retentionMax       = 8760 * time.Hour
)

// lifetimeUpperBound is the largest upper bound among the absolute-timeout
// domains: the Lifetime the session library is built with, so its own deadline
// never ends a session the settings still allow.
const lifetimeUpperBound = max(absoluteTimeoutMax, tokenAbsoluteMax, ssoAbsoluteMax)

// options carries the settings items and their declared defaults; it is the
// prototype the settings module reads the defaults off and never receives a value.
type options struct {
	IdleTimeout          time.Duration `config:"idle-timeout"`
	AbsoluteTimeout      time.Duration `config:"absolute-timeout"`
	TokenAbsoluteTimeout time.Duration `config:"token-absolute-timeout"`
	SSOAbsoluteTimeout   time.Duration `config:"sso-absolute-timeout"`
	TouchInterval        time.Duration `config:"touch-interval"`
	CheckTTL             time.Duration `config:"check-ttl"`
	MaxPerAccount        int           `config:"max-per-account"`
	Retention            time.Duration `config:"retention"`
}

var defaults = options{
	IdleTimeout:          30 * time.Minute,
	AbsoluteTimeout:      12 * time.Hour,
	TokenAbsoluteTimeout: 720 * time.Hour,
	SSOAbsoluteTimeout:   8 * time.Hour,
	TouchInterval:        60 * time.Second,
	CheckTTL:             5 * time.Second,
	MaxPerAccount:        20,
	Retention:            168 * time.Hour,
}

func inRange(d, lo, hi time.Duration) bool { return d >= lo && d <= hi }

func idleTimeoutInDomain(d time.Duration) bool { return inRange(d, idleTimeoutMin, idleTimeoutMax) }
func absoluteTimeoutInDomain(d time.Duration) bool {
	return inRange(d, absoluteTimeoutMin, absoluteTimeoutMax)
}

func tokenAbsoluteInDomain(d time.Duration) bool {
	return inRange(d, tokenAbsoluteMin, tokenAbsoluteMax)
}
func ssoAbsoluteInDomain(d time.Duration) bool { return inRange(d, ssoAbsoluteMin, ssoAbsoluteMax) }
func touchIntervalInDomain(d time.Duration) bool {
	return inRange(d, touchIntervalMin, touchIntervalMax)
}
func checkTTLInDomain(d time.Duration) bool  { return inRange(d, 0, checkTTLMax) }
func maxPerAccountInDomain(n int) bool       { return n >= maxPerAccountMin && n <= maxPerAccountMax }
func retentionInDomain(d time.Duration) bool { return inRange(d, retentionMin, retentionMax) }

func settingsSchema() settings.Schema {
	return settings.Schema{
		Namespace: ConfigNamespace,
		Mounts:    []settings.Mount{{Value: &defaults}},
		Items: map[string]settings.Item{
			idleTimeoutKey: {
				TitleKey:       idleTimeoutPath + ".title",
				DescriptionKey: idleTimeoutPath + ".description",
				Description:    "how long a browser session may go unused before it ends",
				Domain:         settings.DurationsBetween(idleTimeoutMin, idleTimeoutMax, idleTimeoutInDomain),
			},
			absoluteTimeoutKey: {
				TitleKey:       absoluteTimeoutPath + ".title",
				DescriptionKey: absoluteTimeoutPath + ".description",
				Description:    "how long a browser session lasts at most, whatever its use",
				Domain:         settings.DurationsBetween(absoluteTimeoutMin, absoluteTimeoutMax, absoluteTimeoutInDomain),
			},
			tokenAbsoluteKey: {
				TitleKey:       tokenAbsolutePath + ".title",
				DescriptionKey: tokenAbsolutePath + ".description",
				Description:    "how long a token session lasts at most, which is also how long its refresh token does",
				Domain:         settings.DurationsBetween(tokenAbsoluteMin, tokenAbsoluteMax, tokenAbsoluteInDomain),
			},
			ssoAbsoluteKey: {
				TitleKey:       ssoAbsolutePath + ".title",
				DescriptionKey: ssoAbsolutePath + ".description",
				Description: "how long a session made by an enterprise SSO login lasts at most, whatever its kind; " +
					"the shorter of this and the kind's own period applies",
				Domain: settings.DurationsBetween(ssoAbsoluteMin, ssoAbsoluteMax, ssoAbsoluteInDomain),
			},
			touchIntervalKey: {
				TitleKey:       touchIntervalPath + ".title",
				DescriptionKey: touchIntervalPath + ".description",
				Description: "how seldom the use of a browser session extends its idle period; the interval " +
					"in effect never exceeds half the idle timeout",
				Domain: settings.DurationsBetween(touchIntervalMin, touchIntervalMax, touchIntervalInDomain),
			},
			checkTTLKey: {
				TitleKey:       checkTTLPath + ".title",
				DescriptionKey: checkTTLPath + ".description",
				Description: "how long a replica serves what it read about a session, an account and an impersonation " +
					"before reading again, which is the longest a revocation goes unseen by a replica that was not told; " +
					"0 reads the database on every request; authn.token's account and impersonation caches expire by it too",
				Domain: settings.DurationsBetween(0, checkTTLMax, checkTTLInDomain),
			},
			maxPerAccountKey: {
				TitleKey:       maxPerAccountPath + ".title",
				DescriptionKey: maxPerAccountPath + ".description",
				Description:    "how many browser and token sessions one account may hold before the least recently used is revoked",
				Domain:         settings.IntegersBetween(maxPerAccountMin, maxPerAccountMax, maxPerAccountInDomain),
			},
			retentionKey: {
				TitleKey:       retentionPath + ".title",
				DescriptionKey: retentionPath + ".description",
				Description: "how long a session row is kept after its absolute period has passed before the sweep " +
					"deletes it; a service session counts from its revocation, and one never revoked is not deleted by the clock",
				Domain: settings.DurationsBetween(retentionMin, retentionMax, retentionInDomain),
			},
		},
	}
}

// settingReader reads the settings this module acts on. With no store every
// setting reads as its declared default, as does a failed read or a value outside
// the domain; the fault is reported at Error once for as long as it stands.
type settingReader struct {
	store  settings.Store
	logger *slog.Logger

	mu       sync.Mutex
	reported map[string]string
}

func newSettingReader(logger *slog.Logger) *settingReader {
	return &settingReader{logger: logger, reported: make(map[string]string)}
}

// readSetting returns the value of one setting, or the declared default.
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

// report writes the Error line for a setting read as its default, once per fault
// and again only when it changes; an empty problem clears it.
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
		r.logger.Error(diagnosticPrefix+ModuleName+": "+problem, slog.String("setting", path))
	}
}

type timing struct {
	idle, absolute, tokenAbsolute, ssoAbsolute time.Duration
}

func (r *settingReader) timing() timing {
	return timing{
		idle:          readSetting(r, idleTimeoutPath, defaults.IdleTimeout, idleTimeoutInDomain),
		absolute:      readSetting(r, absoluteTimeoutPath, defaults.AbsoluteTimeout, absoluteTimeoutInDomain),
		tokenAbsolute: readSetting(r, tokenAbsolutePath, defaults.TokenAbsoluteTimeout, tokenAbsoluteInDomain),
		ssoAbsolute:   readSetting(r, ssoAbsolutePath, defaults.SSOAbsoluteTimeout, ssoAbsoluteInDomain),
	}
}

func (r *settingReader) touchInterval() time.Duration {
	return readSetting(r, touchIntervalPath, defaults.TouchInterval, touchIntervalInDomain)
}

func (r *settingReader) checkTTL() time.Duration {
	return readSetting(r, checkTTLPath, defaults.CheckTTL, checkTTLInDomain)
}

func (r *settingReader) maxPerAccount() int {
	return readSetting(r, maxPerAccountPath, defaults.MaxPerAccount, maxPerAccountInDomain)
}

func (r *settingReader) retention() time.Duration {
	return readSetting(r, retentionPath, defaults.Retention, retentionInDomain)
}
