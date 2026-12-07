package authorize

import (
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// Only a loopback URI or an absolute https URL without a fragment is a redirect URI.
func TestValidRedirectURIAcceptsLoopbackAndHTTPS(t *testing.T) {
	for _, uri := range []string{
		"http://127.0.0.1/callback",
		"http://127.0.0.1:7777/callback",
		"http://localhost:3000/cb?x=1",
		"http://[::1]:8080/cb",
		"https://example.com/callback",
		"https://example.com:8443/callback?x=1",
	} {
		if !validRedirectURI(uri) {
			t.Errorf("validRedirectURI(%q) = false, want true", uri)
		}
	}
	for _, uri := range []string{
		"",
		"/relative",
		"http://example.com/cb",
		"https://example.com/cb#fragment",
		"ftp://example.com/cb",
		"https://",
	} {
		if validRedirectURI(uri) {
			t.Errorf("validRedirectURI(%q) = true, want false", uri)
		}
	}
}

// A redirect match ignores the port only for a loopback URI and compares everything else.
func TestARedirectMatchIsPortInsensitiveOnlyForLoopback(t *testing.T) {
	c := client{ID: "c", RedirectURIs: []string{
		"http://127.0.0.1:7777/callback",
		"http://localhost:3000/cb?a=1;b=2",
		"https://example.com/callback",
	}}
	for _, tc := range []struct {
		name string
		raw  string
		want bool
	}{
		{"loopback under another port", "http://127.0.0.1:8888/callback", true},
		{"loopback without a port", "http://127.0.0.1/callback", true},
		{"loopback path differs", "http://127.0.0.1:7777/other", false},
		{"loopback query differs", "http://127.0.0.1:7777/callback?x=1", false},
		{"loopback host differs", "http://localhost:7777/callback", false},
		{"loopback scheme differs", "https://127.0.0.1:7777/callback", false},
		{"loopback percent encoding differs", "http://127.0.0.1:7777/call%62ack", false},
		{"loopback user info differs", "http://u@127.0.0.1:7777/callback", false},
		{"loopback fragment differs", "http://127.0.0.1:7777/callback#x", false},
		{"loopback query with a semicolon, exact", "http://localhost:3000/cb?a=1;b=2", true},
		{"exact https", "https://example.com/callback", true},
		{"https on another port", "https://example.com:8443/callback", false},
		{"https case differs", "https://Example.com/callback", false},
		{"https trailing slash differs", "https://example.com/callback/", false},
		{"https percent encoding differs", "https://example.com/call%62ack", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := redirectMatches(c, tc.raw); got != tc.want {
				t.Fatalf("redirectMatches(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

// An unregistered client id wraps ErrClientUnknown.
func TestAnUnknownClientIsClientUnknown(t *testing.T) {
	clients, err := registeredClientsOf([]clientConfig{
		{ID: "c", Name: "n", RedirectURIs: []string{"https://example.com/cb"}},
	})
	if err != nil {
		t.Fatalf("registeredClientsOf: %v", err)
	}
	if _, err := clients.lookup(t.Context(), "c"); err != nil {
		t.Fatalf("lookup of a registered client: %v", err)
	}
	if _, err := clients.lookup(t.Context(), "other"); !errors.Is(err, authn.ErrClientUnknown) {
		t.Fatalf("lookup of an unknown client: %v, want ErrClientUnknown", err)
	}
}
