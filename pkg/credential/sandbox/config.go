package sandbox

import (
	"fmt"
	"strings"

	hostconfig "github.com/vislake/speed/pkg/config"
)

const (
	moduleMountSourceItem = "mount-source"
	moduleMountSourceKey  = ModuleName + "." + moduleMountSourceItem
)

// moduleConfig is what the module reads from its configuration namespace.
type moduleConfig struct {
	MountSource string `config:"mount-source"`
}

// moduleSchema declares the module's configuration items.
func moduleSchema() hostconfig.Schema {
	return hostconfig.Schema{
		Namespace: ModuleName,
		Mounts:    []hostconfig.Mount{{Value: &moduleConfig{}}},
		Items: map[string]hostconfig.Item{
			moduleMountSourceItem: {
				Description: "the name of the mount source in the sandbox backend that points at the " +
					"directory-root of credential.manager; left empty, directory-shaped credentials " +
					"cannot be delivered into a sandbox",
			},
		},
	}
}

// moduleReadConfig decodes and validates the module's configuration. A mount
// source that is not empty must have no leading or trailing white space, which
// also rules out one made of white space alone. Whether the sandbox backend
// declares the source is decided by the backend when a sandbox is created.
func moduleReadConfig(reader hostconfig.Reader) (moduleConfig, error) {
	var cfg moduleConfig
	if err := reader.Decode(ModuleName, &cfg); err != nil {
		return moduleConfig{}, err
	}
	if cfg.MountSource != strings.TrimSpace(cfg.MountSource) {
		return moduleConfig{}, fmt.Errorf("%s is %q, which has leading or trailing white space", moduleMountSourceKey, cfg.MountSource)
	}
	return cfg, nil
}
