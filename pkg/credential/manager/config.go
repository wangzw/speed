package manager

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	hostconfig "github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	// ModuleName is the registered name of the credential manager module.
	ModuleName = "credential.manager"
	// ConfigNamespace is where the module's configuration items are mounted.
	ConfigNamespace = ModuleName
)

// ErrInvalidConfig is wrapped by every error that reports a configuration
// value, or a startup check of the configuration, the module cannot run on.
var ErrInvalidConfig = errors.New("credential.manager: invalid configuration")

const (
	configDirectoryRootItem = "directory-root"
	configProvidersItem     = "providers"
	configKindsItem         = "kinds"

	// configAgentsKey is the key under kinds.ssh-agent that declares the agents.
	configAgentsKey = "agents"
	// configSocketKey and configTenantsKey are the only keys of an agent.
	configSocketKey  = "socket"
	configTenantsKey = "tenants"
)

// configRaw is the shape the host's configuration decodes into.
type configRaw struct {
	DirectoryRoot string                     `config:"directory-root"`
	Providers     []configProviderEntry      `config:"providers"`
	Kinds         map[string]configKindEntry `config:"kinds"`
}

// configProviderEntry is one decoded element of providers.
type configProviderEntry struct {
	Name         string   `config:"name"`
	AuthURL      string   `config:"auth-url"`
	TokenURL     string   `config:"token-url"`
	DeviceURL    string   `config:"device-url"`
	RevokeURL    string   `config:"revoke-url"`
	UserinfoURL  string   `config:"userinfo-url"`
	ClientID     string   `config:"client-id"`
	ClientSecret string   `config:"client-secret"`
	RedirectURL  string   `config:"redirect-url"`
	Scopes       []string `config:"scopes"`
	AllowPrivate bool     `config:"allow-private"`

	// Unknown collects the keys of the element that no field above answers
	// for. The configuration checks no key inside a container, so without it a
	// misspelled key would vanish.
	Unknown map[string]any `config:",remain"`
}

// configKindEntry is one decoded value of kinds. Rest holds every other key,
// which belongs to the module that declares the kind.
type configKindEntry struct {
	Image     string         `config:"image"`
	IdleAfter time.Duration  `config:"idle-after"`
	Rest      map[string]any `config:",remain"`
}

var configDefaults = configRaw{}

// schema declares the module's configuration items.
func schema() hostconfig.Schema {
	return hostconfig.Schema{
		Namespace: ConfigNamespace,
		Mounts:    []hostconfig.Mount{{Value: &configDefaults}},
		Items: map[string]hostconfig.Item{
			configDirectoryRootItem: {
				Origins: hostconfig.OriginPrimary | hostconfig.OriginEnv,
				Description: "the root of the directory credentials: an absolute path on this process's " +
					"file system under which each tenant's directories take one level; empty accepts " +
					"no directory kind",
			},
			configProvidersItem: {
				Origins: hostconfig.OriginPrimary | hostconfig.OriginEnv,
				Description: "the OAuth providers, a list whose elements carry name, auth-url, token-url, " +
					"device-url, revoke-url, userinfo-url, client-id, client-secret, redirect-url, scopes " +
					"and allow-private; every address is https. Sensitive, because it holds the client secrets",
				Sensitive: true,
			},
			configKindsItem: {
				Origins: hostconfig.OriginPrimary | hostconfig.OriginEnv,
				Description: "the configuration of the credential kinds, a map from kind name to a map " +
					"holding image (the image of the tool a directory kind refreshes with), idle-after " +
					"(how long an idle directory goes before it refreshes) and the keys the kind itself " +
					"reads; kinds.ssh-agent.agents.<name> takes socket and tenants",
			},
		},
	}
}

// configError returns an ErrInvalidConfig error that names the configuration
// key, given relative to the namespace.
func configError(key, format string, args ...any) error {
	return fmt.Errorf("%w: %s.%s %s", ErrInvalidConfig, ConfigNamespace, key, fmt.Sprintf(format, args...))
}

// readConfig decodes and validates the module's configuration. Errors from the
// decoding come back as they are; every other error wraps ErrInvalidConfig.
func readConfig(reader hostconfig.Reader) (config, error) {
	var raw configRaw
	if err := reader.Decode(ConfigNamespace, &raw); err != nil {
		return config{}, err
	}
	if raw.DirectoryRoot != "" && !filepath.IsAbs(raw.DirectoryRoot) {
		return config{}, configError(configDirectoryRootItem,
			"is %q, which is not an absolute path", raw.DirectoryRoot)
	}
	providers, err := resolveProviders(raw.Providers)
	if err != nil {
		return config{}, err
	}
	kinds, err := resolveKinds(raw.Kinds)
	if err != nil {
		return config{}, err
	}
	return config{directoryRoot: raw.DirectoryRoot, providers: providers, kinds: kinds}, nil
}

func resolveProviders(entries []configProviderEntry) (map[string]provider, error) {
	providers := make(map[string]provider, len(entries))
	for i, entry := range entries {
		p, err := resolveProvider(i, entry, providers)
		if err != nil {
			return nil, err
		}
		providers[p.name] = p
	}
	return providers, nil
}

// resolveProvider validates one element of providers; taken holds the
// providers resolved before it.
func resolveProvider(index int, entry configProviderEntry, taken map[string]provider) (provider, error) {
	if strings.TrimSpace(entry.Name) == "" {
		return provider{}, configError(fmt.Sprintf("%s[%d].name", configProvidersItem, index), "is empty")
	}
	at := fmt.Sprintf("%s[%s]", configProvidersItem, entry.Name)
	if _, twice := taken[entry.Name]; twice {
		return provider{}, configError(at+".name", "is declared twice")
	}
	if len(entry.Unknown) > 0 {
		return provider{}, configError(at, "has the key %q, which names no provider setting",
			slices.Sorted(maps.Keys(entry.Unknown))[0])
	}
	if entry.TokenURL == "" {
		return provider{}, configError(at+".token-url", "is required")
	}
	if entry.ClientID == "" {
		return provider{}, configError(at+".client-id", "is required")
	}
	p := provider{
		name:         entry.Name,
		clientID:     entry.ClientID,
		clientSecret: entry.ClientSecret,
		scopes:       slices.Clone(entry.Scopes),
		allowPrivate: entry.AllowPrivate,
	}
	addresses := []struct {
		item string
		raw  string
		dest **url.URL
	}{
		{"auth-url", entry.AuthURL, &p.authURL},
		{"token-url", entry.TokenURL, &p.tokenURL},
		{"device-url", entry.DeviceURL, &p.deviceURL},
		{"revoke-url", entry.RevokeURL, &p.revokeURL},
		{"userinfo-url", entry.UserinfoURL, &p.userinfoURL},
		{"redirect-url", entry.RedirectURL, &p.redirectURL},
	}
	for _, a := range addresses {
		if a.raw == "" {
			continue
		}
		u, err := parseProviderAddress(at+"."+a.item, a.raw)
		if err != nil {
			return provider{}, err
		}
		*a.dest = u
	}
	if p.authURL != nil && p.redirectURL == nil {
		return provider{}, configError(at+".redirect-url", "is required when auth-url is set")
	}
	return p, nil
}

// parseProviderAddress parses an https address that has a host and carries no
// user information. The error never repeats raw, which may hold a credential.
func parseProviderAddress(key, raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return nil, configError(key, "is not a valid address")
	case u.Scheme != "https":
		return nil, configError(key, "must be an https address, and its scheme is %q", u.Scheme)
	case u.Hostname() == "":
		return nil, configError(key, "has no host")
	case u.User != nil:
		return nil, configError(key, "must not carry user information")
	}
	return u, nil
}

func resolveKinds(entries map[string]configKindEntry) (map[string]kindConfig, error) {
	kinds := make(map[string]kindConfig, len(entries))
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		entry := entries[name]
		at := configKindsItem + "." + name
		if entry.IdleAfter < 0 {
			return nil, configError(at+".idle-after",
				"is %s; it must not be negative, and zero takes the value the kind gives", entry.IdleAfter)
		}
		if name == kindSSHAgent {
			if agents, present := entry.Rest[configAgentsKey]; present {
				if err := checkAgents(at+"."+configAgentsKey, agents); err != nil {
					return nil, err
				}
			}
		}
		tree := make(map[string]any, len(entry.Rest)+1)
		maps.Copy(tree, entry.Rest)
		if entry.Image != "" {
			tree["image"] = entry.Image
		}
		kinds[name] = kindConfig{image: entry.Image, idleAfter: entry.IdleAfter, tree: tree}
	}
	return kinds, nil
}

// checkAgents validates the agents of the ssh-agent kind: a map from agent
// name to an entry that has a socket and may list tenants. It never touches
// the socket.
func checkAgents(at string, agents any) error {
	byName, ok := agents.(map[string]any)
	if !ok {
		return configError(at, "must map each agent name to its entry")
	}
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		if !validAgentName(name) {
			return configError(fmt.Sprintf("%s[%q]", at, name), "is not a legal agent name: it takes 1 to %d "+
				"characters of a-z, 0-9, '-' and '_', starting with a letter or a digit, because a dot would "+
				"be read as two levels of the configuration path", maxAgentNameLength)
		}
		if err := checkAgent(at+"."+name, byName[name]); err != nil {
			return err
		}
	}
	return nil
}

func checkAgent(at string, value any) error {
	entry, ok := value.(map[string]any)
	if !ok {
		return configError(at, "must be a map holding %s and %s", configSocketKey, configTenantsKey)
	}
	for _, key := range slices.Sorted(maps.Keys(entry)) {
		if key != configSocketKey && key != configTenantsKey {
			return configError(at, "has the key %q; an agent takes only %s and %s",
				key, configSocketKey, configTenantsKey)
		}
	}
	rawSocket, present := entry[configSocketKey]
	if !present {
		return configError(at+"."+configSocketKey, "is required")
	}
	socket, ok := rawSocket.(string)
	switch {
	case !ok:
		return configError(at+"."+configSocketKey, "must be a string")
	case socket == "":
		return configError(at+"."+configSocketKey, "is empty")
	case !filepath.IsAbs(socket):
		return configError(at+"."+configSocketKey, "is %q, which is not an absolute path", socket)
	}
	rawTenants, present := entry[configTenantsKey]
	if !present {
		return nil
	}
	tenants, ok := stringList(rawTenants)
	if !ok {
		return configError(at+"."+configTenantsKey, "must be a list of tenant identifiers")
	}
	for i, id := range tenants {
		if !tenant.IsIdentifier(id) {
			return configError(fmt.Sprintf("%s.%s[%d]", at, configTenantsKey, i),
				"is %q, which is not a tenant identifier", id)
		}
	}
	return nil
}

// configSecret is the client secret of one provider.
type configSecret struct {
	provider string
	secret   string
}

// configSecrets returns the non-empty client secrets of cfg, ordered by
// provider name, for the module to register as redaction rules.
func configSecrets(cfg config) []configSecret {
	var secrets []configSecret
	for _, name := range slices.Sorted(maps.Keys(cfg.providers)) {
		if secret := cfg.providers[name].clientSecret; secret != "" {
			secrets = append(secrets, configSecret{provider: name, secret: secret})
		}
	}
	return secrets
}
