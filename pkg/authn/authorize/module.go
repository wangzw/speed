// Package authorize makes the system an OAuth authorization server for public
// clients: it accepts an authorization request, takes the user's decision on a
// consent page, and exchanges the resulting code for a token pair hung on a
// token session.
package authorize

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	"github.com/vislake/speed/pkg/authn/internal/tokenaddr"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/kv"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/settings"
)

const diagnosticPrefix = "authn: "

//go:embed openapi/authorize.json
var authorizeFragment []byte

func init() { core.ProcessRegistry.Register(Module()) }

// product is the module's instance: the client source, the resolved addresses,
// the record store and the capabilities the routes use.
type product struct {
	clients   clientSource
	addresses tokenaddr.Addresses
	store     *store

	mounter   mount.Mounter
	registrar grant.Registrar

	sessions    authn.Sessions
	tokens      authn.Tokens
	accounts    authn.Accounts
	memberships authn.Memberships

	names     authn.TenantNameResolver
	directory authn.TenantDirectory

	setting *settingReader
	audit   audit.Audit
	logger  *slog.Logger
}

// Module is the descriptor a host registers. It delivers no capability: it
// mounts routes and registers the authorization_code grant on the token
// endpoint's registration point.
func Module() core.Module {
	return core.Module{
		Name: ModuleName,
		Requires: []core.Requirement{
			{Token: (*mount.Mounter)(nil)},
			{Token: (*grant.Registrar)(nil)},
			{Token: (*kv.KV)(nil)},
			{Token: (*authn.Sessions)(nil)},
			{Token: (*authn.Tokens)(nil)},
			{Token: (*authn.Accounts)(nil)},
			{Token: (*authn.Memberships)(nil)},
			{Token: (*authn.TenantNameResolver)(nil), Optional: true},
			{Token: (*authn.TenantDirectory)(nil), Optional: true},
			{Token: (*settings.Store)(nil), Optional: true},
			{Token: (*audit.Audit)(nil), Optional: true},
			{Token: (*log.Logger)(nil), Optional: true},
		},
		Resources: []any{
			schema(),
			settingsSchema(),
			authorizeSpec,
			operations,
		},

		Prepare: func(_ context.Context, reg *core.Registry) (core.Enablement, error) {
			reader, err := readerOf(reg)
			if err != nil {
				return core.Enablement{}, err
			}
			if _, _, err := readConfig(reader); err != nil {
				return core.Enablement{}, err
			}
			return core.Enablement{State: core.StateEnabled}, nil
		},

		New: func(_ context.Context, reg *core.Registry) (any, error) {
			return newProduct(reg)
		},

		Init: func(_ context.Context, _ *core.Registry, instance any) error {
			p, ok := instance.(*product)
			if !ok || p == nil {
				return nil
			}
			p.mountRoutes()
			p.registerCodeGrant()
			return nil
		},
	}
}

func readerOf(reg *core.Registry) (config.Reader, error) {
	reader, err := core.Resolve[config.Reader](reg)
	if err != nil {
		return nil, fmt.Errorf("%s%s: the keys are read from configuration, and no reader was handed to the "+
			"registry before the assembly began: %w", diagnosticPrefix, ModuleName, err)
	}
	return reader, nil
}

func newProduct(reg *core.Registry) (*product, error) {
	reader, err := readerOf(reg)
	if err != nil {
		return nil, err
	}
	clients, addresses, err := readConfig(reader)
	if err != nil {
		return nil, err
	}
	mounter, err := core.Resolve[mount.Mounter](reg)
	if err != nil {
		return nil, err
	}
	registrar, err := core.Resolve[grant.Registrar](reg)
	if err != nil {
		return nil, err
	}
	records, err := core.Resolve[kv.KV](reg)
	if err != nil {
		return nil, err
	}
	sessions, err := core.Resolve[authn.Sessions](reg)
	if err != nil {
		return nil, err
	}
	tokens, err := core.Resolve[authn.Tokens](reg)
	if err != nil {
		return nil, err
	}
	accounts, err := core.Resolve[authn.Accounts](reg)
	if err != nil {
		return nil, err
	}
	memberships, err := core.Resolve[authn.Memberships](reg)
	if err != nil {
		return nil, err
	}

	p := &product{
		clients:     clients,
		addresses:   addresses,
		store:       newStore(records),
		mounter:     mounter,
		registrar:   registrar,
		sessions:    sessions,
		tokens:      tokens,
		accounts:    accounts,
		memberships: memberships,
		logger:      log.Default(),
	}
	if delivered, err := core.Resolve[log.Logger](reg); err == nil {
		p.logger = delivered.Named(ModuleName)
	}
	if names, err := core.Resolve[authn.TenantNameResolver](reg); err == nil {
		p.names = names
	} else if !errors.Is(err, core.ErrMissingProvider) {
		return nil, fmt.Errorf("%s%s: taking up the tenant name resolver: %w", diagnosticPrefix, ModuleName, err)
	}
	if directory, err := core.Resolve[authn.TenantDirectory](reg); err == nil {
		p.directory = directory
	} else if !errors.Is(err, core.ErrMissingProvider) {
		return nil, fmt.Errorf("%s%s: taking up the tenant directory: %w", diagnosticPrefix, ModuleName, err)
	}
	var store settings.Store
	if value, err := core.Resolve[settings.Store](reg); err == nil {
		store = value
	} else if !errors.Is(err, core.ErrMissingProvider) {
		return nil, fmt.Errorf("%s%s: taking up the settings store: %w", diagnosticPrefix, ModuleName, err)
	}
	p.setting = newSettingReader(store, p.logger)
	if recorder, err := core.Resolve[audit.Audit](reg); err == nil {
		p.audit = recorder
	} else if !errors.Is(err, core.ErrMissingProvider) {
		return nil, fmt.Errorf("%s%s: taking up the audit capability: %w", diagnosticPrefix, ModuleName, err)
	}

	if len(clients) == 0 {
		p.logger.Info(diagnosticPrefix + ModuleName + ": no client is registered; only a self-described client " +
			"can start an authorization while " + ConfigNamespace + "." + clientMetadataKey + " is true")
	}
	return p, nil
}
