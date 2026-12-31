package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
)

// The names of the built-in kinds the module declares without an
// implementation. The registry puts m.oauth, m.sshKey and m.sshAgent into the
// kinds of these names when they are looked up.
const (
	kindOAuth    = "oauth"
	kindSSHKey   = "ssh-key"
	kindSSHAgent = "ssh-agent"
)

// enabledKinds returns the declared kinds without those of the modules that
// disabled reports as not enabled.
func enabledKinds(declared []core.Resource[credential.Kind], disabled func(module string) bool) []core.Resource[credential.Kind] {
	out := make([]core.Resource[credential.Kind], 0, len(declared))
	for _, d := range declared {
		if !disabled(d.Module) {
			out = append(out, d)
		}
	}
	return out
}

// kindRegistry implements kinds over the declared kinds.
type kindRegistry struct {
	m *manager
	// byName holds the kinds as declared.
	byName map[string]credential.Kind
	// names are the keys of byName in order.
	names []string
	// providers holds the outbound client of each configured provider and
	// public the one that reaches public addresses only.
	providers map[string]*http.Client
	public    *http.Client
}

// newKindRegistry builds the registry of the declared kinds and, once, the
// outbound clients of the configured providers. Two declarations of one name
// are an error naming the kind and both modules.
func newKindRegistry(m *manager, declared []core.Resource[credential.Kind]) (kinds, error) {
	owners := make(map[string]string, len(declared))
	byName := make(map[string]credential.Kind, len(declared))
	for _, d := range declared {
		name := d.Value.Name
		if first, taken := owners[name]; taken {
			return nil, fmt.Errorf("credential.manager: kind %q is declared by both module %q and module %q",
				name, first, d.Module)
		}
		owners[name] = d.Module
		byName[name] = d.Value
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	slices.Sort(names)
	providers, public := newProviderClients(m.cfg)
	if public == nil {
		public = failingClient(errors.New("credential.manager: there is no outbound client for public addresses"))
	}
	return &kindRegistry{m: m, byName: byName, names: names, providers: providers, public: public}, nil
}

// bound returns k with the implementation of a built-in kind in place.
func (r *kindRegistry) bound(k credential.Kind) credential.Kind {
	switch k.Name {
	case kindOAuth:
		k.Renewer = r.m.oauth
	case kindSSHKey:
		k.Signer = r.m.sshKey
	case kindSSHAgent:
		k.Signer = r.m.sshAgent
	}
	return k
}

func (r *kindRegistry) lookup(name string) (credential.Kind, bool) {
	k, ok := r.byName[name]
	if !ok {
		return credential.Kind{}, false
	}
	return r.bound(k), true
}

func (r *kindRegistry) list() []credential.Kind {
	out := make([]credential.Kind, 0, len(r.names))
	for _, name := range r.names {
		out = append(out, r.bound(r.byName[name]))
	}
	return out
}

// unavailable follows the order of the design: disabled, account-disabled,
// membership-suspended, kind-missing, provider-missing; the first that holds
// wins. A signing credential is also provider-missing when its Signer says it
// cannot sign now.
func (r *kindRegistry) unavailable(ctx context.Context, row credentialRow) credential.Unavailable {
	switch {
	case row.Disabled:
		return credential.UnavailableDisabled
	case row.AccountDisabled:
		return credential.UnavailableAccountDisabled
	case row.MembershipSuspended:
		return credential.UnavailableMembershipSuspended
	}
	kind, ok := r.lookup(row.Kind)
	if !ok {
		return credential.UnavailableKindMissing
	}
	if row.Provider != "" {
		if _, configured := r.m.cfg.providers[row.Provider]; !configured {
			return credential.UnavailableProviderMissing
		}
	}
	if kind.Signer == nil {
		return ""
	}
	state, err := decodeObject[[]byte](row.ID, "fields", row.Fields)
	if err != nil {
		r.m.logger.Error("credential.manager: the fields of a credential do not decode",
			slog.String("credential_id", row.ID))
		return credential.UnavailableProviderMissing
	}
	if _, usable := kind.Signer.Available(ctx, r.support(ctx, row.Kind, string(row.TenantID), row.Provider), state); !usable {
		return credential.UnavailableProviderMissing
	}
	return ""
}

func (r *kindRegistry) support(_ context.Context, kind, tenant, provider string) credential.Support {
	tree := r.m.cfg.kinds[kind].tree
	return credential.Support{
		HTTP:   r.providerClient(provider),
		Now:    r.m.clock.Now,
		Log:    r.m.kindLog,
		Tenant: tenant,
		Config: func(key string) (string, bool) {
			s, ok := configValue(tree, key).(string)
			return s, ok
		},
		ConfigList: func(key string) ([]string, bool) {
			return stringList(configValue(tree, key))
		},
	}
}

func (r *kindRegistry) providerClient(name string) *http.Client {
	if name == "" {
		return r.public
	}
	if c, ok := r.providers[name]; ok && c != nil {
		return c
	}
	if _, configured := r.m.cfg.providers[name]; configured {
		return failingClient(fmt.Errorf("credential.manager: provider %q has no outbound client", name))
	}
	return failingClient(fmt.Errorf("credential.manager: provider %q is not configured", name))
}

// configValue walks tree along the dot-separated path key and returns what it
// finds, nil when a segment is absent or an intermediate value is not a map.
func configValue(tree map[string]any, key string) any {
	if key == "" {
		return nil
	}
	var node any = tree
	for segment := range strings.SplitSeq(key, ".") {
		branch, ok := node.(map[string]any)
		if !ok {
			return nil
		}
		if node, ok = branch[segment]; !ok {
			return nil
		}
	}
	return node
}

// stringList reads v as a list of strings: a []string, or a []any whose
// elements are all strings, which is how decoded configuration holds a list.
func stringList(v any) ([]string, bool) {
	switch list := v.(type) {
	case []string:
		return slices.Clone(list), true
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}

// failingClient returns an outbound client whose every request fails with err
// before anything is sent.
func failingClient(err error) *http.Client {
	return &http.Client{Transport: failingTransport{err: err}}
}

type failingTransport struct{ err error }

func (t failingTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, t.err }
