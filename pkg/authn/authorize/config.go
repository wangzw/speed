package authorize

import (
	"fmt"
	"log/slog"
	"net/url"
	"sync"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	"github.com/vislake/speed/pkg/authn/internal/tokenaddr"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/settings"
)

// ConfigNamespace is where this module's input items and settings are mounted.
const ConfigNamespace = ModuleName

const (
	clientsItem       = "clients"
	clientMetadataKey = "client-metadata"
	consentPathKey    = "consent-path"

	defaultConsentPath = "/oauth/consent"
)

// clientConfig is one registered client as configuration carries it.
type clientConfig struct {
	ID           string   `config:"id"`
	Name         string   `config:"name"`
	RedirectURIs []string `config:"redirect-uris"`
}

type moduleConfig struct {
	Clients []clientConfig `config:"clients"`
}

func schema() config.Schema {
	return config.Schema{
		Namespace: ConfigNamespace,
		Mounts:    []config.Mount{{Value: &moduleConfig{}}},
		Items: map[string]config.Item{
			clientsItem: {
				Origins: config.OriginPrimary,
				Description: "the clients this deployment registers, each with an identifier, a name and its " +
					"redirect URIs; empty is legal and leaves only self-described clients able to start an " +
					"authorization",
			},
		},
	}
}

// settingDefaults carries the declared defaults the settings schema publishes.
type settingDefaults struct {
	ClientMetadata bool   `config:"client-metadata"`
	ConsentPath    string `config:"consent-path"`
}

var declaredSettings = settingDefaults{ConsentPath: defaultConsentPath}

func settingsSchema() settings.Schema {
	return settings.Schema{
		Namespace: ConfigNamespace,
		Mounts:    []settings.Mount{{Value: &declaredSettings}},
		Items: map[string]settings.Item{
			clientMetadataKey: {
				Description: "accept clients that describe themselves in a client metadata document; a " +
					"relaxation switch, off by default",
				Domain: settings.DomainOf("a boolean", func(bool) bool { return true }),
			},
			consentPathKey: {
				Description: "the path of the front-end consent page, a relative path within the product",
				Domain:      settings.DomainOf("a relative path within the product", mount.RelativeReturnTo),
			},
		},
	}
}

// readConfig reads the registered clients and the issuer and audience view the
// module runs on, refusing a startup it cannot serve.
func readConfig(reader config.Reader) (registeredClients, tokenaddr.Addresses, error) {
	var cfg moduleConfig
	if err := reader.Decode(ConfigNamespace, &cfg); err != nil {
		return nil, tokenaddr.Addresses{}, err
	}
	addresses, err := tokenaddr.Resolve(reader)
	if err != nil {
		return nil, tokenaddr.Addresses{}, err
	}
	if addresses.PublicURL == "" {
		return nil, tokenaddr.Addresses{}, fmt.Errorf("%w: %s.%s is empty, and the authorize endpoint sends "+
			"the user agent to the consent page at that address", authn.ErrInvalidConfig, "authn.gate.mount",
			"public-url")
	}
	if err = checkIssuer(addresses.Issuer); err != nil {
		return nil, tokenaddr.Addresses{}, err
	}
	clients, err := registeredClientsOf(cfg.Clients)
	if err != nil {
		return nil, tokenaddr.Addresses{}, err
	}
	return clients, addresses, nil
}

// checkIssuer holds authn.token.issuer to the shape the authorize endpoint
// publishes and redirects with: an absolute https URL without a query or
// fragment, or http on a loopback host.
func checkIssuer(issuer string) error {
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.RawFragment != "" {
		return fmt.Errorf("%w: %s.%s is not an absolute URL without a query or fragment", authn.ErrInvalidConfig,
			"authn.token", "issuer")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if isLoopbackHost(u.Hostname()) {
			return nil
		}
	}
	return fmt.Errorf("%w: %s.%s is not https", authn.ErrInvalidConfig, "authn.token", "issuer")
}

// settingReader reads this module's two settings. A tuning setting that cannot
// be read takes its declared default; the consent path cannot, because a page
// this module cannot name is no place to send the user agent.
type settingReader struct {
	store  settings.Store
	logger *slog.Logger

	mu       sync.Mutex
	reported map[string]string
}

func newSettingReader(store settings.Store, logger *slog.Logger) *settingReader {
	return &settingReader{store: store, logger: logger, reported: make(map[string]string)}
}

func (r *settingReader) consentPath() (string, bool) {
	if r.store == nil {
		return declaredSettings.ConsentPath, true
	}
	value, err := settings.Get[string](r.store, settings.Global(), ConfigNamespace+"."+consentPathKey)
	switch {
	case err != nil:
		r.report(consentPathKey, "the setting cannot be read", err.Error())
		return "", false
	case !mount.RelativeReturnTo(value):
		r.report(consentPathKey, "the setting is outside its domain", "")
		return "", false
	}
	return value, true
}

func (r *settingReader) report(key, problem, detail string) {
	r.mu.Lock()
	last, reported := r.reported[key]
	switch {
	case problem == "":
		delete(r.reported, key)
	case !reported || last != detail:
		r.reported[key] = detail
	default:
		problem = ""
	}
	r.mu.Unlock()
	if problem != "" {
		r.logger.Error(diagnosticPrefix+ModuleName+": "+problem, slog.String("setting", ConfigNamespace+"."+key))
	}
}
