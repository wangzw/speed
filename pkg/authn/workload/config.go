// Package workload carries the workload identity exchange: it verifies identity
// tokens from configured issuers and registers the RFC 8693 token exchange at
// the token endpoint.
package workload

import (
	"crypto/x509"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/egress"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/observability"
)

// ModuleName is the name this module is registered under.
const ModuleName = "authn.workload"

const (
	issuersItem       = "issuers"
	issuerItem        = "issuer"
	audiencesItem     = "audiences"
	algorithmsItem    = "algorithms"
	allowLoopbackItem = "allow-loopback"
	rootCAFileItem    = "root-ca-file"
)

const (
	egressTimeout    = 5 * time.Second
	defaultAlgorithm = "RS256"
)

var signingAlgorithms = []string{
	"RS256", "RS384", "RS512",
	"PS256", "PS384", "PS512",
	"ES256", "ES384", "ES512",
}

type moduleConfig struct {
	Issuers       []issuerConfig `config:"issuers"`
	AllowLoopback bool           `config:"allow-loopback"`
	RootCAFile    string         `config:"root-ca-file"`
}

type issuerConfig struct {
	Issuer     string   `config:"issuer"`
	Audiences  []string `config:"audiences"`
	Algorithms []string `config:"algorithms"`
}

type resolved struct {
	issuers       []issuerConfig
	allowLoopback bool
	rootCAs       *x509.CertPool
}

func schema() config.Schema {
	var defaults moduleConfig
	return config.Schema{
		Namespace: ModuleName,
		Mounts:    []config.Mount{{Value: &defaults}},
		Items: map[string]config.Item{
			issuersItem: {
				Origins: config.OriginPrimary,
				Description: "the trusted workload identity-token issuers, each with the audiences it may " +
					"serve and the algorithms it may sign with; empty turns authn.workload off",
			},
			allowLoopbackItem: {
				Origins: config.OriginPrimary,
				Description: "whether the restricted client that fetches discovery documents and key sets " +
					"admits loopback addresses, for an issuer running on the same machine; production leaves it off",
			},
			rootCAFileItem: {
				Origins: config.OriginPrimary,
				Description: "a PEM file whose certificates are appended to the system roots that issuer " +
					"discovery and key sets are verified against, not a replacement for them; empty uses the system roots alone",
			},
		},
	}
}

func readConfig(reader config.Reader) (resolved, error) {
	var cfg moduleConfig
	if err := reader.Decode(ModuleName, &cfg); err != nil {
		return resolved{}, err
	}
	issuers, err := resolveIssuers(cfg.Issuers)
	if err != nil {
		return resolved{}, err
	}
	roots, err := egress.RootCAsFromFile(strings.TrimSpace(cfg.RootCAFile))
	if err != nil {
		return resolved{}, fmt.Errorf("%w: %s.%s: %w", authn.ErrInvalidConfig, ModuleName, rootCAFileItem, err)
	}
	return resolved{issuers: issuers, allowLoopback: cfg.AllowLoopback, rootCAs: roots}, nil
}

func resolveIssuers(raw []issuerConfig) ([]issuerConfig, error) {
	out := make([]issuerConfig, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for i, item := range raw {
		issuer := strings.TrimSpace(item.Issuer)
		if issuer == "" {
			return nil, fmt.Errorf("%w: %s.%s[%d].%s is empty", authn.ErrInvalidConfig,
				ModuleName, issuersItem, i, issuerItem)
		}
		parsed, err := url.Parse(issuer)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
			return nil, fmt.Errorf("%w: %s.%s[%d].%s is not an absolute https URL", authn.ErrInvalidConfig,
				ModuleName, issuersItem, i, issuerItem)
		}
		if parsed.RawQuery != "" || parsed.Fragment != "" {
			return nil, fmt.Errorf("%w: %s.%s[%d].%s carries a query or a fragment", authn.ErrInvalidConfig,
				ModuleName, issuersItem, i, issuerItem)
		}
		if seen[issuer] {
			return nil, fmt.Errorf("%w: %s.%s[%d].%s repeats an issuer another item names", authn.ErrInvalidConfig,
				ModuleName, issuersItem, i, issuerItem)
		}
		seen[issuer] = true
		audiences := compact(item.Audiences)
		if len(audiences) == 0 {
			return nil, fmt.Errorf("%w: %s.%s[%d].%s is empty", authn.ErrInvalidConfig,
				ModuleName, issuersItem, i, audiencesItem)
		}
		algorithms := compact(item.Algorithms)
		if len(algorithms) == 0 {
			algorithms = []string{defaultAlgorithm}
		}
		for _, alg := range algorithms {
			if !slices.Contains(signingAlgorithms, alg) {
				return nil, fmt.Errorf("%w: %s.%s[%d].%s holds %q, which is not a signing algorithm it accepts",
					authn.ErrInvalidConfig, ModuleName, issuersItem, i, algorithmsItem, alg)
			}
		}
		out = append(out, issuerConfig{Issuer: issuer, Audiences: audiences, Algorithms: algorithms})
	}
	return out, nil
}

func compact(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}

func newEgressClient(c resolved) *http.Client {
	client := egress.New(egress.Options{AllowLoopback: c.allowLoopback, RootCAs: c.rootCAs})
	client.Transport = observability.Transport(log.Transport(client.Transport))
	client.Timeout = egressTimeout
	return client
}

// newClient is the seam tests replace to reach a local issuer.
var newClient = newEgressClient
