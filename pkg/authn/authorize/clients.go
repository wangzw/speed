package authorize

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/vislake/speed/pkg/authn"
)

// client is what this module needs to know about a client: the identifier a
// request names, the name the consent page shows, whether the client described
// itself, and the redirect URIs its authorization may return to.
type client struct {
	ID            string
	Name          string
	SelfDescribed bool
	RedirectURIs  []string
}

// clientSource resolves a client_id. An id that does not hold is an error
// wrapping authn.ErrClientUnknown; a dependency that cannot answer wraps
// authn.ErrUnavailable.
type clientSource interface {
	lookup(ctx context.Context, id string) (client, error)
}

// registeredClients is the client source the deployment configures.
type registeredClients map[string]client

func (r registeredClients) lookup(_ context.Context, id string) (client, error) {
	c, ok := r[id]
	if !ok {
		return client{}, fmt.Errorf("%w: %s", authn.ErrClientUnknown, id)
	}
	return c, nil
}

// registeredClientsOf validates the configured clients and keys them by id.
func registeredClientsOf(items []clientConfig) (registeredClients, error) {
	out := make(registeredClients, len(items))
	for i, item := range items {
		switch {
		case item.ID == "":
			return nil, invalidClient(i, "its id is empty")
		case item.Name == "":
			return nil, invalidClient(i, "its name is empty")
		case len(item.RedirectURIs) == 0:
			return nil, invalidClient(i, "it names no redirect URI")
		case strings.HasPrefix(item.ID, "https://"):
			return nil, invalidClient(i, "its id begins with https://, which is reserved for a client metadata document")
		}
		if _, taken := out[item.ID]; taken {
			return nil, invalidClient(i, "its id is the same as an earlier client's")
		}
		for _, uri := range item.RedirectURIs {
			if !validRedirectURI(uri) {
				return nil, invalidClient(i, "a redirect URI is neither a loopback URI nor an absolute https URL without a fragment")
			}
		}
		out[item.ID] = client{
			ID:           item.ID,
			Name:         item.Name,
			RedirectURIs: slices.Clone(item.RedirectURIs),
		}
	}
	return out, nil
}

func invalidClient(index int, why string) error {
	return fmt.Errorf("%w: %s.%s[%d]: %s", authn.ErrInvalidConfig, ConfigNamespace, clientsItem, index, why)
}

// validRedirectURI accepts a loopback redirect URI or an absolute https URL
// without a fragment.
func validRedirectURI(raw string) bool {
	if _, ok := loopbackURI(raw); ok {
		u, err := url.Parse(raw)
		return err == nil && u.Fragment == "" && u.RawFragment == ""
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Scheme != "https" || u.Host == "" {
		return false
	}
	return u.Fragment == "" && u.RawFragment == ""
}

// redirectMatches reports whether raw is one of c's redirect URIs. A loopback
// URI is compared by scheme, host, path and query and not by port; every other
// URI is compared as written.
func redirectMatches(c client, raw string) bool {
	for _, registered := range c.RedirectURIs {
		if registered == raw {
			return true
		}
		first, ok := loopbackURI(registered)
		if !ok {
			continue
		}
		second, ok := loopbackURI(raw)
		if ok && first.equal(second) {
			return true
		}
	}
	return false
}

// loopbackShape is the part of a loopback redirect URI the comparison keeps.
type loopbackShape struct {
	host     string
	path     string
	query    string
	fragment string
	user     string
}

func (s loopbackShape) equal(other loopbackShape) bool { return s == other }

// loopbackURI parses raw as a loopback redirect URI: http, a loopback host, and
// a scheme written exactly in lower case. The port is not part of the shape.
func loopbackURI(raw string) (loopbackShape, bool) {
	if !strings.HasPrefix(raw, "http://") {
		return loopbackShape{}, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" {
		return loopbackShape{}, false
	}
	host := u.Hostname()
	if !isLoopbackHost(host) {
		return loopbackShape{}, false
	}
	user := ""
	if u.User != nil {
		user = u.User.String()
	}
	return loopbackShape{
		host:     host,
		path:     u.EscapedPath(),
		query:    u.RawQuery,
		fragment: u.EscapedFragment(),
		user:     user,
	}, true
}

// isLoopbackHost reports whether host is one of the names and addresses RFC 8252
// treats as loopback.
func isLoopbackHost(host string) bool {
	switch host {
	case "127.0.0.1", "::1", "localhost":
		return true
	}
	return false
}
