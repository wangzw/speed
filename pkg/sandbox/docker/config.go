package docker

import (
	"fmt"
	"net/netip"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/sandbox"
)

const (
	hostItem            = "host"
	tlsCAItem           = "tls-ca"
	tlsCertItem         = "tls-cert"
	tlsKeyItem          = "tls-key"
	deploymentItem      = "deployment"
	mountSourcesItem    = "mount-sources"
	networkItem         = "network"
	isolationItem       = "isolation"
	isolatedNetworkItem = "isolated-network"
	publishAddressItem  = "publish-address"
	registriesItem      = "registries"
	pullItem            = "pull"
	diskLimitItem       = "disk-limit"
)

// The two values of the pull item.
const (
	pullMissing = "missing"
	pullAlways  = "always"
)

// moduleConfig is the input of the module. The deployment's design lists the items and their
// domains.
type moduleConfig struct {
	Host            string                    `config:"host"`
	TLSCA           string                    `config:"tls-ca"`
	TLSCert         string                    `config:"tls-cert"`
	TLSKey          string                    `config:"tls-key"`
	Deployment      string                    `config:"deployment"`
	MountSources    map[string]string         `config:"mount-sources"`
	Network         string                    `config:"network"`
	Isolation       bool                      `config:"isolation"`
	IsolatedNetwork string                    `config:"isolated-network"`
	PublishAddress  string                    `config:"publish-address"`
	Registries      map[string]registryConfig `config:"registries"`
	Pull            string                    `config:"pull"`
	DiskLimit       bool                      `config:"disk-limit"`
}

// registryConfig is the credential of one image registry.
type registryConfig struct {
	Username string `config:"username"`
	Password string `config:"password"`
}

var configDefaults = moduleConfig{
	Network:         "speed-sandbox",
	IsolatedNetwork: "speed-sandbox-isolated",
	PublishAddress:  "127.0.0.1",
	Pull:            pullMissing,
}

func configItems() map[string]config.Item {
	return map[string]config.Item{
		hostItem: {
			Description: "the address of the Docker daemon; left empty, the local unix socket",
		},
		tlsCAItem: {
			Description: "the file of the certificate authority the daemon's certificate is checked against, for a TCP host; given together with tls-cert and tls-key",
		},
		tlsCertItem: {
			Description: "the file of the client certificate presented to the daemon, for a TCP host; given together with tls-ca and tls-key",
		},
		tlsKeyItem: {
			Description: "the file of the private key of the client certificate, for a TCP host; given together with tls-ca and tls-cert",
		},
		deploymentItem: {
			Required:    true,
			Description: "the name of this deployment, which marks every object the backend makes in the daemon; lower-case letters, digits and hyphens, at most 32 characters",
		},
		mountSourcesItem: {
			Origins:     config.OriginPrimary,
			Description: "the mount sources a sandbox may mount: each source name maps to an absolute root directory on the daemon's host; no root contains or equals another",
		},
		networkItem: {
			Description: "the name of the network the sandboxes that are not isolated join; created when it does not exist",
		},
		isolationItem: {
			Description: "state that the daemon manages the host's firewall rules, so that isolated sandboxes are really kept apart; set it only after checking that",
		},
		isolatedNetworkItem: {
			Description: "the name of the network the isolated sandboxes join, a bridge network with inter-container communication off; created when it does not exist",
		},
		publishAddressItem: {
			Description: "the IP address on the daemon's host that published ports are bound to",
		},
		registriesItem: {
			Origins:     config.OriginPrimary,
			Sensitive:   true,
			Description: "the credentials for image registries: each registry address maps to a username and a password",
		},
		pullItem: {
			Description: "when images are pulled: missing, or always",
		},
		diskLimitItem: {
			Description: "state that the daemon enforces a size limit on a container's writable layer, so that the disk limit of a sandbox is applied; set it only after checking that",
		},
	}
}

var (
	deploymentPattern  = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	mountSourcePattern = regexp.MustCompile(`^[a-z0-9_-]+$`)
	tcpHostSchemes     = []string{"tcp", "http", "https"}
)

// invalidConfig builds the error of an item that cannot run: it wraps sandbox.ErrInvalidConfig and
// names the item. Values are not echoed unless the item is no credential.
func invalidConfig(item, format string, args ...any) error {
	return fmt.Errorf("%w: %s.%s %s", sandbox.ErrInvalidConfig, ModuleName, item, fmt.Sprintf(format, args...))
}

// validated is the configuration after its domains were judged: the cleaned root of every mount
// source.
type validated struct {
	mountRoots map[string]string
}

// validate judges the domains of the items and the relations between them. Each failure wraps
// sandbox.ErrInvalidConfig and names the item.
func (c *moduleConfig) validate() (validated, error) {
	if c.Deployment == "" {
		return validated{}, invalidConfig(deploymentItem, "must be set")
	}
	if !deploymentPattern.MatchString(c.Deployment) {
		return validated{}, invalidConfig(deploymentItem, "is %q, and holds lower-case letters, digits and hyphens, at most 32 characters", c.Deployment)
	}
	if err := c.validateTransport(); err != nil {
		return validated{}, err
	}
	if c.Network == "" {
		return validated{}, invalidConfig(networkItem, "must not be empty")
	}
	if c.IsolatedNetwork == "" {
		return validated{}, invalidConfig(isolatedNetworkItem, "must not be empty")
	}
	if c.Network == c.IsolatedNetwork {
		return validated{}, invalidConfig(isolatedNetworkItem, "equals %s (%q), and sandboxes that are not isolated would join a network with inter-container communication off",
			networkItem, c.Network)
	}
	if addr, err := netip.ParseAddr(c.PublishAddress); err != nil || addr.Zone() != "" {
		return validated{}, invalidConfig(publishAddressItem, "is %q, and holds one IP address literal", c.PublishAddress)
	}
	if c.Pull != pullMissing && c.Pull != pullAlways {
		return validated{}, invalidConfig(pullItem, "is %q, and holds %s or %s", c.Pull, pullMissing, pullAlways)
	}
	for address := range c.Registries {
		if address == "" {
			return validated{}, invalidConfig(registriesItem, "holds an entry with an empty registry address")
		}
	}
	roots, err := c.validateMountSources()
	if err != nil {
		return validated{}, err
	}
	return validated{mountRoots: roots}, nil
}

func (c *moduleConfig) validateTransport() error {
	if c.Host != "" {
		u, err := client.ParseHostURL(c.Host)
		if err != nil {
			return invalidConfig(hostItem, "is not a daemon address: %v", err)
		}
		if c.tlsGiven() && !slices.Contains(tcpHostSchemes, u.Scheme) {
			return invalidConfig(hostItem, "is a %s address, and TLS is for a TCP address", u.Scheme)
		}
	}
	files := []struct{ item, file string }{{tlsCAItem, c.TLSCA}, {tlsCertItem, c.TLSCert}, {tlsKeyItem, c.TLSKey}}
	given := 0
	for _, f := range files {
		if f.file != "" {
			given++
		}
	}
	switch {
	case given == 0:
		return nil
	case given != len(files):
		return fmt.Errorf("%w: %[2]s.%[3]s, %[2]s.%[4]s and %[2]s.%[5]s are given all together or not at all",
			sandbox.ErrInvalidConfig, ModuleName, tlsCAItem, tlsCertItem, tlsKeyItem)
	case c.Host == "":
		return invalidConfig(hostItem, "is empty, and TLS is for a TCP address")
	}
	for _, f := range files {
		file, err := os.Open(f.file)
		if err != nil {
			return invalidConfig(f.item, "cannot be read: %v", err)
		}
		_ = file.Close()
	}
	return nil
}

func (c *moduleConfig) tlsGiven() bool {
	return c.TLSCA != "" || c.TLSCert != "" || c.TLSKey != ""
}

// validateMountSources judges the names and roots of the mount sources and returns the cleaned
// roots. Roots are compared as cleaned paths, character by character: the daemon may be on another
// host, so no link is resolved, and two roots that reach the same directory through a link are not
// found.
func (c *moduleConfig) validateMountSources() (map[string]string, error) {
	names := make([]string, 0, len(c.MountSources))
	for name := range c.MountSources {
		names = append(names, name)
	}
	slices.Sort(names)
	roots := make(map[string]string, len(names))
	for _, name := range names {
		if !mountSourcePattern.MatchString(name) {
			return nil, invalidConfig(mountSourcesItem, "holds a source named %q, and source names hold lower-case letters, digits, hyphens and underscores", name)
		}
		if _, err := sourceVolumeName(c.Deployment, name); err != nil {
			return nil, invalidConfig(mountSourcesItem, "holds a source %q whose volume name is too long", name)
		}
		root := c.MountSources[name]
		if !path.IsAbs(root) {
			return nil, invalidConfig(mountSourcesItem, "holds source %q with a root that is not an absolute path", name)
		}
		roots[name] = path.Clean(root)
	}
	for i, a := range names {
		for _, b := range names[i+1:] {
			switch {
			case roots[a] == roots[b]:
				return nil, invalidConfig(mountSourcesItem, "holds the sources %q and %q with the same root", a, b)
			case rootContains(roots[a], roots[b]), rootContains(roots[b], roots[a]):
				return nil, invalidConfig(mountSourcesItem, "holds the sources %q and %q with one root inside the other", a, b)
			}
		}
	}
	return roots, nil
}

// rootContains reports whether the cleaned path inner lies inside the cleaned path outer.
func rootContains(outer, inner string) bool {
	return outer == "/" || strings.HasPrefix(inner, outer+"/")
}

// registrySecrets are the passwords of the registries, in the order of their addresses.
func registrySecrets(cfg *moduleConfig) []string {
	addresses := make([]string, 0, len(cfg.Registries))
	for address := range cfg.Registries {
		addresses = append(addresses, address)
	}
	slices.Sort(addresses)
	var out []string
	for _, address := range addresses {
		if password := cfg.Registries[address].Password; password != "" {
			out = append(out, password)
		}
	}
	return out
}
