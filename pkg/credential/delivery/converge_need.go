package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// needsConvergence reports whether the environment of row has to converge,
// given the change sequence the credential layer holds for it, the current
// instant on the deliverer's clock and the configuration digest of this
// replica. It does not look at Withdrawn: the caller skips a withdrawn plan.
func needsConvergence(row planRow, sequence int64, now time.Time, digest string) bool {
	return row.Converged == nil || *row.Converged != sequence ||
		row.ConvergeAt != nil && *row.ConvergeAt <= now.UnixMilli() ||
		row.Rewrite ||
		row.ConfigDigest != digest
}

// configDigest returns the SHA-256, in hexadecimal, of what this replica's
// configuration gives an environment: the enabled credential kinds, the
// configured providers, the digest of each architecture's helper program and
// the helper-retry setting. Orderings do not matter. It answers the error of
// reading the kinds or the providers.
func (d *deliverer) configDigest(ctx context.Context) (string, error) {
	kinds, err := d.creds.Kinds(ctx)
	if err != nil {
		return "", fmt.Errorf("credential.delivery: reading the enabled credential kinds: %w", err)
	}
	providers, err := d.authorizer.Providers(ctx)
	if err != nil {
		return "", fmt.Errorf("credential.delivery: reading the configured providers: %w", err)
	}
	parts := struct {
		Kinds       []string `json:"kinds"`
		Providers   []string `json:"providers"`
		Helpers     []string `json:"helpers"`
		HelperRetry string   `json:"helper_retry"`
	}{
		Kinds:       make([]string, 0, len(kinds)),
		Providers:   append(make([]string, 0, len(providers)), providers...),
		Helpers:     make([]string, 0, len(d.cfg.helperDigests)),
		HelperRetry: d.tunables.helperRetry(ctx).String(),
	}
	for _, k := range kinds {
		parts.Kinds = append(parts.Kinds, k.Name)
	}
	for arch, digest := range d.cfg.helperDigests {
		parts.Helpers = append(parts.Helpers, arch+"="+digest)
	}
	slices.Sort(parts.Kinds)
	slices.Sort(parts.Providers)
	slices.Sort(parts.Helpers)
	body, err := json.Marshal(parts)
	if err != nil {
		return "", fmt.Errorf("credential.delivery: encoding the configuration digest: %w", err)
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}
