package resolve

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"unicode"

	"github.com/vislake/speed/pkg/authn"
)

const displayNameMax = 100

const (
	viaJIT    = "jit"
	viaSignup = "signup"
)

// displayNameOrDefault makes a name fit to store: invalid UTF-8 and control characters
// dropped, the ends trimmed, cut to displayNameMax characters, falling back to the username
// when it empties out.
func displayNameOrDefault(name, username string) string {
	name = strings.ToValidUTF8(name, "")
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if runes := []rune(name); len(runes) > displayNameMax {
		name = string(runes[:displayNameMax])
	}
	if name == "" {
		return username
	}
	return name
}

// provision gives the host's Provisioner the account about to be created and returns it with
// the two fields the host may change; anything else is dropped. A refusal is
// authn.ErrProvisionRefused, any other failure an unavailable dependency.
func (r *Resolver) provision(ctx context.Context, in authn.CreateAccount, via string) (authn.CreateAccount, error) {
	if r.provisioner != nil {
		out, err := r.provisioner.Provision(ctx, in.Clone(), via)
		switch {
		case errors.Is(err, authn.ErrProvisionRefused):
			return in, fmt.Errorf("resolve: %w", authn.ErrProvisionRefused)
		case err != nil:
			return in, &seamFault{seam: "the provisioner", cause: err}
		}
		in.DisplayName = out.DisplayName
		in.Attributes = maps.Clone(out.Attributes)
	}
	in.DisplayName = displayNameOrDefault(in.DisplayName, in.Username)
	return in, nil
}

type newAccount struct {
	create     authn.CreateAccount
	link       authn.ExternalLink
	membership *authn.Membership
}

// createBound creates an account for an external identity in one Create: the account, its
// identifiers and credential, the provisioning seam's work, the (provider, subject) binding and
// the enterprise tenant membership commit or roll back together. A Create that fails on the
// binding or the address has rolled back; the binding is read back, and finding it signs in to
// the account the winning first login made. Not finding it returns the original error.
func (r *Resolver) createBound(ctx context.Context, n newAccount) (id authn.AccountID, created bool, err error) {
	link := n.link
	create := n.create
	// Attached after provision, so the Provisioner's input carries neither.
	create.External = &link
	create.Membership = n.membership
	acct, err := r.admin.Create(ctx, create)
	switch {
	case errors.Is(err, authn.ErrAccountExists), errors.Is(err, authn.ErrContactTaken):
		winner, found, rerr := r.binding(ctx, link.Provider, link.Subject)
		switch {
		case rerr != nil:
			return "", false, rerr
		case found:
			return winner, false, nil
		}
		return "", false, err
	case err != nil:
		return "", false, err
	}
	return acct.ID, true, nil
}

// binding reads the account an external identity is bound to. found is false
// when there is none.
func (r *Resolver) binding(ctx context.Context, provider, subject string) (id authn.AccountID, found bool, err error) {
	id, err = r.accounts.ByExternal(ctx, provider, subject)
	switch {
	case err == nil:
		return id, true, nil
	case errors.Is(err, authn.ErrAccountNotFound):
		return "", false, nil
	}
	return "", false, err
}
