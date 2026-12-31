package main

import (
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
)

const envPrefix = "DEMO"

const hostModuleName = "host"

func init() { core.ProcessRegistry.Register(hostModule()) }

// hostModule carries the host's own inputs: the environment prefix, the
// defaults document compiled into the binary and the variables the frontend
// dev server reads. DefaultLocator is empty so a command, version included,
// need not depend on a file being installed.
func hostModule() core.Module {
	return core.Module{
		Name:      hostModuleName,
		Resources: []any{config.HostIdentity{Prefix: envPrefix}, platformDefaults{}, devServerSchema()},
	}
}

// devServerInput holds the variables the frontend dev server reads from the
// environment `make dev` shares with this program. The program never reads
// them; declaring them keeps the load from reporting them as unclaimed.
type devServerInput struct {
	Port         string `config:"port"`
	BackendProxy string `config:"backend-proxy"`
}

func devServerSchema() config.Schema {
	return config.Schema{
		Namespace: "devserver",
		Mounts:    []config.Mount{{Value: &devServerInput{}}},
		Items: map[string]config.Item{
			"port": {
				Origins:     config.OriginEnv,
				EnvName:     envPrefix + "_WEB_PORT",
				Description: "the frontend dev server's port; the dev server (vite) reads it, this program does not use it",
			},
			"backend-proxy": {
				Origins:     config.OriginEnv,
				EnvName:     envPrefix + "_WEB_BACKEND_PROXY",
				Description: "the origin the dev server proxies the backend to; the dev server (vite) reads it, this program does not use it",
			},
		},
	}
}
