package delivery

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/vislake/speed/pkg/credential"
)

// aliasCredential is what the plan check knows of the credential an alias
// names.
type aliasCredential struct {
	form credential.Form
	// kind is the declaration of the credential's kind; nil when no enabled
	// module declares it.
	kind *credential.KindInfo
}

// aliasInfo resolves the credential of every alias in uses, calling
// Credentials.Get once per distinct credential and Credentials.Kinds at most
// once. An alias whose credential Get answers credential.ErrNotFound for is left
// out of the result; any other error is returned as it is.
func (d *deliverer) aliasInfo(ctx context.Context, uses map[string]credential.Use) (map[string]aliasCredential, error) {
	looked := map[string]*credential.Credential{}
	found := false
	for _, alias := range slices.Sorted(maps.Keys(uses)) {
		id := uses[alias].Credential
		if _, done := looked[id]; done {
			continue
		}
		cred, err := d.creds.Get(ctx, id)
		switch {
		case err == nil:
			looked[id] = &cred
			found = true
		case errors.Is(err, credential.ErrNotFound):
			looked[id] = nil
		default:
			return nil, err
		}
	}
	if !found {
		return nil, nil
	}
	kinds, err := d.creds.Kinds(ctx)
	if err != nil {
		return nil, err
	}
	declared := make(map[string]*credential.KindInfo, len(kinds))
	for i := range kinds {
		declared[kinds[i].Name] = &kinds[i]
	}
	out := map[string]aliasCredential{}
	for alias, use := range uses {
		if cred := looked[use.Credential]; cred != nil {
			out[alias] = aliasCredential{form: cred.Form, kind: declared[cred.Kind]}
		}
	}
	return out, nil
}
