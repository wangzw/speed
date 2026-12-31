package manager

import (
	"context"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/internal/egress"
	"github.com/vislake/speed/pkg/observability"
)

// providerResolver resolves a host name to its addresses, with the signature of
// net.Resolver.LookupNetIP.
type providerResolver func(ctx context.Context, network, host string) ([]netip.Addr, error)

// newProviderClients builds one restricted outbound client for each configured
// provider, opening the private ranges for a provider that allows private
// addresses, and a public-only client. Every client verifies against
// cfg.rootCAs and carries the trace across the hop.
func newProviderClients(cfg config) (byProvider map[string]*http.Client, public *http.Client) {
	byProvider = make(map[string]*http.Client, len(cfg.providers))
	for name, p := range cfg.providers {
		byProvider[name] = tracedProviderClient(p.egressOptions(cfg.rootCAs))
	}
	return byProvider, tracedProviderClient(egress.Options{RootCAs: cfg.rootCAs})
}

func tracedProviderClient(o egress.Options) *http.Client {
	client := egress.New(o)
	client.Transport = observability.Transport(client.Transport)
	return client
}

// egressOptions returns the options of p's outbound client.
func (p provider) egressOptions(rootCAs *x509.CertPool) egress.Options {
	return egress.Options{AllowPrivate: p.allowPrivate, RootCAs: rootCAs}
}

// checkProviderAddresses judges every configured address of p by o before any
// connection is made. A literal IP is judged as it is and a host name by every
// address lookup gives for it. An address o does not permit answers an error
// wrapping credential.ErrAddressNotAllowed; a host that does not resolve
// answers one wrapping credential.ErrUpstream.
func checkProviderAddresses(ctx context.Context, p provider, lookup providerResolver, o egress.Options) error {
	endpoints := []struct {
		role string
		url  *url.URL
	}{
		{"authorization", p.authURL},
		{"token", p.tokenURL},
		{"device authorization", p.deviceURL},
		{"revocation", p.revokeURL},
		{"userinfo", p.userinfoURL},
	}
	checked := make(map[string]bool, len(endpoints))
	for _, e := range endpoints {
		if e.url == nil {
			continue
		}
		host := e.url.Hostname()
		if checked[host] {
			continue
		}
		checked[host] = true
		addrs, err := resolveProviderHost(ctx, lookup, host)
		if err != nil {
			return fmt.Errorf("%w: the %s address of provider %q does not resolve: %w",
				credential.ErrUpstream, e.role, p.name, err)
		}
		for _, addr := range addrs {
			if !egress.PermittedBy(addr, o) {
				return fmt.Errorf("%w: the %s address of provider %q leads to %s",
					credential.ErrAddressNotAllowed, e.role, p.name, addr)
			}
		}
	}
	return nil
}

func resolveProviderHost(ctx context.Context, lookup providerResolver, host string) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr}, nil
	}
	addrs, err := lookup(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no addresses for host %q", host)
	}
	return addrs, nil
}
