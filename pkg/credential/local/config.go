package local

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	hostconfig "github.com/vislake/speed/pkg/config"
)

const (
	configNamespace = ModuleName

	hostItem       = "host"
	socketDirItem  = "socket-dir"
	staleAfterItem = "stale-after"

	hostKey       = configNamespace + "." + hostItem
	socketDirKey  = configNamespace + "." + socketDirItem
	staleAfterKey = configNamespace + "." + staleAfterItem
)

// socketNameLen is the length of the longest name the carrier gives a socket
// in socket-dir: the temporary name a signing socket listens under before it
// is renamed into place.
const socketNameLen = 32

type moduleConfig struct {
	Host       string        `config:"host"`
	SocketDir  string        `config:"socket-dir"`
	StaleAfter time.Duration `config:"stale-after"`
}

var configDefaults = moduleConfig{}

// config is the validated configuration of the module.
type config struct {
	// host identifies this replica in the environment records.
	host string
	// socketDir is the cleaned absolute socket directory, empty when none is
	// configured.
	socketDir string
	// staleAfter is zero when environments are never closed on the caller's
	// behalf.
	staleAfter time.Duration
}

// schema declares the module's configuration items.
func schema() hostconfig.Schema {
	return hostconfig.Schema{
		Namespace: configNamespace,
		Mounts:    []hostconfig.Mount{{Value: &configDefaults}},
		Items: map[string]hostconfig.Item{
			hostItem: {
				Origins: hostconfig.OriginPrimary,
				Description: "the identifier of this replica in the local environment records; empty means " +
					"the host name. Replicas on one host each set their own",
			},
			socketDirItem: {
				Origins: hostconfig.OriginPrimary,
				Description: "an absolute directory for the helper and signing sockets, short enough for a " +
					"socket name of 32 characters to fit the platform's socket path limit; created with " +
					"mode 0700 when missing, otherwise it must be a directory owned by the process's uid " +
					"with no group or other permission bits. Empty means local environments host no helper",
			},
			staleAfterItem: {
				Origins: hostconfig.OriginPrimary,
				Description: "how long after its last open an environment no process holds open is closed " +
					"by the replica of its host; zero, the default, never closes one, and a negative value " +
					"is refused",
			},
		},
	}
}

// readConfig decodes and validates the module's configuration, taking the
// host name when host is empty.
func readConfig(reader hostconfig.Reader) (config, error) {
	var raw moduleConfig
	if err := reader.Decode(configNamespace, &raw); err != nil {
		return config{}, err
	}
	host := raw.Host
	if host == "" {
		name, err := os.Hostname()
		if err != nil {
			return config{}, fmt.Errorf("%s: %s is empty and the host name cannot be read: %w", ModuleName, hostKey, err)
		}
		if name == "" {
			return config{}, fmt.Errorf("%s: %s is empty and the host name is empty", ModuleName, hostKey)
		}
		host = name
	}
	socketDir, err := checkSocketDir(raw.SocketDir)
	if err != nil {
		return config{}, err
	}
	if raw.StaleAfter < 0 {
		return config{}, fmt.Errorf("%s: %s is %s, which is negative; use zero to never close environments",
			ModuleName, staleAfterKey, raw.StaleAfter)
	}
	return config{host: host, socketDir: socketDir, staleAfter: raw.StaleAfter}, nil
}

// checkSocketDir returns the cleaned socket directory, refusing a relative
// one and one too long for a socket name to fit after it. Empty stays empty.
func checkSocketDir(dir string) (string, error) {
	if dir == "" {
		return "", nil
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%s: %s is %q, which is not an absolute path", ModuleName, socketDirKey, dir)
	}
	cleaned := filepath.Clean(dir)
	if length := len(cleaned) + 1 + socketNameLen; length > maxSocketPath {
		return "", fmt.Errorf("%s: %s is %q: with a socket name of %d characters the path is %d bytes, "+
			"over the platform's limit of %d bytes; choose a shorter directory",
			ModuleName, socketDirKey, cleaned, socketNameLen, length, maxSocketPath)
	}
	return cleaned, nil
}
