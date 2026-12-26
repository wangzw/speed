package authorize

import (
	"crypto/x509"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/egress"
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
	allowLoopbackItem = "allow-loopback"
	rootCAFileItem    = "root-ca-file"

	defaultConsentPath = "/oauth/consent"
)

// clientConfig is one registered client as configuration carries it.
type clientConfig struct {
	ID           string   `config:"id"`
	Name         string   `config:"name"`
	RedirectURIs []string `config:"redirect-uris"`
}

type moduleConfig struct {
	Clients       []clientConfig `config:"clients"`
	AllowLoopback bool           `config:"allow-loopback"`
	RootCAFile    string         `config:"root-ca-file"`
}

// resolvedConfig is what the module runs on: the registered clients, the
// issuer and audience view, and the restricted egress client's settings.
type resolvedConfig struct {
	clients       registeredClients
	addresses     tokenaddr.Addresses
	allowLoopback bool
	rootCAs       *x509.CertPool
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
			allowLoopbackItem: {
				Origins: config.OriginPrimary,
				Description: "admit loopback addresses through the restricted client that fetches a client " +
					"metadata document; development and testing only, and it never admits plain HTTP",
			},
			rootCAFileItem: {
				Origins: config.OriginPrimary,
				Description: "a PEM file whose certificates are appended to the system roots the client " +
					"metadata document is fetched under, not a replacement for them; empty uses the system " +
					"roots alone",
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
				TitleKey:       clientMetadataPath + ".title",
				DescriptionKey: clientMetadataPath + ".description",
				Control:        settings.ControlSwitch,
				Description: "whether clients that describe themselves in a client metadata document are accepted, " +
					"which the authorization server metadata then announces; off by default, and turning it on " +
					"relaxes the check that a client must be registered by the deployer",
				Domain: settings.DomainOf("a boolean", func(bool) bool { return true }),
			},
			consentPathKey: {
				TitleKey:       ConfigNamespace + "." + consentPathKey + ".title",
				DescriptionKey: ConfigNamespace + "." + consentPathKey + ".description",
				Description:    "the path of the front-end consent page, a relative path within the product",
				Domain:         settings.DomainOf("a relative path within the product", mount.RelativeReturnTo),
			},
		},
	}
}

// readConfig reads the registered clients, the issuer and audience view the
// module runs on, and the restricted client's settings, refusing a startup it
// cannot serve.
func readConfig(reader config.Reader) (resolvedConfig, error) {
	var cfg moduleConfig
	if err := reader.Decode(ConfigNamespace, &cfg); err != nil {
		return resolvedConfig{}, err
	}
	addresses, err := tokenaddr.Resolve(reader)
	if err != nil {
		return resolvedConfig{}, err
	}
	if addresses.PublicURL == "" {
		return resolvedConfig{}, fmt.Errorf("%w: %s.%s is empty, and the authorize endpoint sends "+
			"the user agent to the consent page at that address", authn.ErrInvalidConfig, "authn.gate.mount",
			"public-url")
	}
	if err = checkIssuer(addresses.Issuer); err != nil {
		return resolvedConfig{}, err
	}
	clients, err := registeredClientsOf(cfg.Clients)
	if err != nil {
		return resolvedConfig{}, err
	}
	rootCAs, err := egress.RootCAsFromFile(strings.TrimSpace(cfg.RootCAFile))
	if err != nil {
		return resolvedConfig{}, fmt.Errorf("%w: %s.%s: %w", authn.ErrInvalidConfig, ConfigNamespace,
			rootCAFileItem, err)
	}
	return resolvedConfig{
		clients:       clients,
		addresses:     addresses,
		allowLoopback: cfg.AllowLoopback,
		rootCAs:       rootCAs,
	}, nil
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
	if !serveableIssuerPath(issuer, u) {
		return fmt.Errorf("%w: %s.%s has a path the discovery route cannot be mounted at",
			authn.ErrInvalidConfig, "authn.token", "issuer")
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

// serveableIssuerPath reports whether the issuer's path can be appended to the
// well-known prefix and matched as a route.
func serveableIssuerPath(raw string, u *url.URL) bool {
	if u.Path != "" && (hasDotSegment(u.Path) || strings.Contains(u.Path, "//") ||
		strings.ContainsAny(u.Path, ":*")) {
		return false
	}
	afterScheme := raw[len(u.Scheme)+len("://"):]
	if slash := strings.IndexByte(afterScheme, '/'); slash >= 0 &&
		strings.ContainsRune(afterScheme[slash:], '%') {
		return false
	}
	return true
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

// clientMetadata reports whether self-described clients are accepted. A read
// failure takes the declared default, false, and is reported at Error.
func (r *settingReader) clientMetadata() bool {
	if r.store == nil {
		return declaredSettings.ClientMetadata
	}
	value, err := settings.Get[bool](r.store, settings.Global(), ConfigNamespace+"."+clientMetadataKey)
	if err != nil {
		r.report(clientMetadataKey, "the setting cannot be read, so its declared default is used", err.Error())
		return declaredSettings.ClientMetadata
	}
	r.report(clientMetadataKey, "", "")
	return value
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
