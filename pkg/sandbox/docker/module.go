package docker

import (
	"context"
	"log/slog"

	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/sandbox"
)

// ModuleName is the module's name in the registry. Its configuration items hang under the
// namespace of the same name.
const ModuleName = "sandbox.docker"

func init() { core.ProcessRegistry.Register(newModule()) }

// newModule builds the descriptor the process registry holds: the Runtime seam delivered
// exclusively, with the Docker backend behind it.
func newModule() core.Module {
	return sandbox.NewModule(sandbox.Spec[moduleConfig]{
		ModuleName:      ModuleName,
		ConfigNamespace: ModuleName,
		Config:          &configDefaults,
		Items:           configItems(),
		Stance:          moduleStance,
		Secrets:         registrySecrets,
		Open:            openBackend,
	})
}

func moduleStance(*moduleConfig) (core.Enablement, error) {
	return core.Enablement{State: core.StateEnabled}, nil
}

// openBackend judges the configuration, builds the daemon client from it and starts the backend.
// The first call to the daemon is the connectivity check, so an unreachable daemon ends the start
// with an error wrapping sandbox.ErrRuntimeUnavailable.
func openBackend(ctx context.Context, cfg *moduleConfig, logger *slog.Logger) (sandbox.Runtime, error) {
	checked, err := cfg.validate()
	if err != nil {
		return nil, err
	}
	cli, err := newDaemonClient(cfg)
	if err != nil {
		return nil, err
	}
	rt := newConfiguredRuntime(cli, cfg, checked, logger)
	if err := rt.startBackend(ctx); err != nil {
		_ = cli.Close()
		return nil, err
	}
	return rt, nil
}

// newDaemonClient builds the client from the configuration alone. It does not read the
// environment: DOCKER_API_VERSION, which client.FromEnv honours, would fix the API version and
// switch version negotiation off. Negotiation is the client's default.
func newDaemonClient(cfg *moduleConfig) (*client.Client, error) {
	opts := []client.Opt{client.WithHTTPResponseHook(recordStatus)}
	if cfg.Host != "" {
		opts = append(opts, client.WithHost(cfg.Host))
	}
	if cfg.tlsGiven() {
		opts = append(opts, client.WithTLSClientConfig(cfg.TLSCA, cfg.TLSCert, cfg.TLSKey))
	}
	cli, err := client.New(opts...)
	if err != nil {
		return nil, invalidConfig(hostItem, "or the TLS files do not give a daemon client: %v", err)
	}
	return cli, nil
}
