package authorize

import (
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/settings"
)

func configFor(t *testing.T, body string) (registeredClients, error) {
	t.Helper()
	cfg, err := readConfig(configReader(t, body))
	return cfg.clients, err
}

func readConfigBody(t *testing.T, authorizeBody string) (resolvedConfig, error) {
	t.Helper()
	return readConfig(configReader(t, fmt.Sprintf(`{
		"authn": {
			"gate": {"mount": {"public-url": "https://app.example.com"}},
			"token": {"issuer": "https://issuer.example.com"},
			"authorize": {%s}
		}
	}`, authorizeBody)))
}

func writeCertificate(t *testing.T) string {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(srv.Close)
	path := filepath.Join(t.TempDir(), "ca.pem")
	encoded := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatalf("writing the certificate file: %v", err)
	}
	return path
}

// The loopback switch and the extra root file are read into the resolved
// configuration the egress client is built from.
func TestTheLoopbackSwitchAndRootCAFileAreRead(t *testing.T) {
	path := writeCertificate(t)
	cfg, err := readConfigBody(t, fmt.Sprintf(`"allow-loopback": true, "root-ca-file": %q`, path))
	if err != nil {
		t.Fatalf("readConfig: %v", err)
	}
	if !cfg.allowLoopback {
		t.Error("allow-loopback = false, want true")
	}
	if cfg.rootCAs == nil {
		t.Error("root-ca-file was read as no pool, want the certificates appended")
	}
}

// A root file that cannot be read, or holds no certificate, stops the startup
// and names the item.
func TestAnUnusableRootCAFileStopsTheStartup(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.pem")
	empty := filepath.Join(t.TempDir(), "empty.pem")
	if err := os.WriteFile(empty, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("writing the empty file: %v", err)
	}
	for name, path := range map[string]string{"missing": missing, "empty": empty} {
		t.Run(name, func(t *testing.T) {
			_, err := readConfigBody(t, fmt.Sprintf(`"root-ca-file": %q`, path))
			if !errors.Is(err, authn.ErrInvalidConfig) {
				t.Fatalf("readConfig: %v, want ErrInvalidConfig", err)
			}
			if !strings.Contains(err.Error(), rootCAFileItem) {
				t.Errorf("the refusal does not name %q: %v", rootCAFileItem, err)
			}
		})
	}
}

// The configured clients are registered and keyed by id.
func TestTheConfiguredClientsAreRegistered(t *testing.T) {
	clients, err := configFor(t, `{
		"authn": {
			"gate": {"mount": {"public-url": "https://app.example.com"}},
			"token": {"issuer": "https://issuer.example.com"},
			"authorize": {"clients": [
				{"id": "cli", "name": "Example CLI", "redirect-uris": ["http://127.0.0.1/callback", "https://example.com/cb"]},
				{"id": "other", "name": "Other", "redirect-uris": ["https://other.example.com/cb"]}
			]}
		}
	}`)
	if err != nil {
		t.Fatalf("readConfig: %v", err)
	}
	if len(clients) != 2 {
		t.Fatalf("%d clients registered, want 2", len(clients))
	}
	got, err := clients.lookup(t.Context(), "cli")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if got.ID != "cli" || got.Name != "Example CLI" || got.SelfDescribed {
		t.Errorf("lookup returned %+v, want the registered cli", got)
	}
	if len(got.RedirectURIs) != 2 {
		t.Errorf("the registered client carries %d redirect URIs, want 2", len(got.RedirectURIs))
	}
	if _, err := clients.lookup(t.Context(), "absent"); !errors.Is(err, authn.ErrClientUnknown) {
		t.Errorf("lookup of an unregistered id: %v, want ErrClientUnknown", err)
	}
}

// An empty client list is legal.
func TestAnEmptyClientListIsLegal(t *testing.T) {
	clients, err := configFor(t, `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "https://issuer.example.com"}}}`)
	if err != nil {
		t.Fatalf("readConfig: %v", err)
	}
	if len(clients) != 0 {
		t.Fatalf("%d clients registered, want none", len(clients))
	}
}

// A startup refusal wraps ErrInvalidConfig and names the item to correct.
func TestAStartupRefusalNamesWhatToCorrect(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{
			name: "an id is empty",
			body: `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "https://issuer.example.com"},
				"authorize": {"clients": [{"name": "n", "redirect-uris": ["https://example.com/cb"]}]}}}`,
			want: "clients[0]",
		},
		{
			name: "a name is empty",
			body: `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "https://issuer.example.com"},
				"authorize": {"clients": [{"id": "c", "redirect-uris": ["https://example.com/cb"]}]}}}`,
			want: "clients[0]",
		},
		{
			name: "no redirect URI",
			body: `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "https://issuer.example.com"},
				"authorize": {"clients": [{"id": "c", "name": "n"}]}}}`,
			want: "clients[0]",
		},
		{
			name: "a duplicate id",
			body: `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "https://issuer.example.com"},
				"authorize": {"clients": [
					{"id": "c", "name": "n", "redirect-uris": ["https://example.com/cb"]},
					{"id": "c", "name": "m", "redirect-uris": ["https://example.com/cb"]}]}}}`,
			want: "clients[1]",
		},
		{
			name: "an https id",
			body: `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "https://issuer.example.com"},
				"authorize": {"clients": [{"id": "https://example.com/client.json", "name": "n",
					"redirect-uris": ["https://example.com/cb"]}]}}}`,
			want: "https://",
		},
		{
			name: "an insecure redirect",
			body: `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "https://issuer.example.com"},
				"authorize": {"clients": [{"id": "c", "name": "n", "redirect-uris": ["http://example.com/cb"]}]}}}`,
			want: "redirect URI",
		},
		{
			name: "a redirect with a fragment",
			body: `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "https://issuer.example.com"},
				"authorize": {"clients": [{"id": "c", "name": "n",
					"redirect-uris": ["https://example.com/cb#x"]}]}}}`,
			want: "redirect URI",
		},
		{
			name: "an http issuer off loopback",
			body: `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "http://issuer.example.com"},
				"authorize": {"clients": []}}}`,
			want: "authn.token.issuer",
		},
		{
			name: "an issuer with a query",
			body: `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "https://issuer.example.com?x=1"},
				"authorize": {"clients": []}}}`,
			want: "authn.token.issuer",
		},
		{
			name: "an issuer with a fragment",
			body: `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "https://issuer.example.com#x"},
				"authorize": {"clients": []}}}`,
			want: "authn.token.issuer",
		},
		{
			name: "an issuer path with a dot segment",
			body: `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "https://issuer.example.com/a/../b"},
				"authorize": {"clients": []}}}`,
			want: "authn.token.issuer",
		},
		{
			name: "an issuer path with a double slash",
			body: `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "https://issuer.example.com/a//b"},
				"authorize": {"clients": []}}}`,
			want: "authn.token.issuer",
		},
		{
			name: "an issuer path with a colon",
			body: `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "https://issuer.example.com/a:b"},
				"authorize": {"clients": []}}}`,
			want: "authn.token.issuer",
		},
		{
			name: "an issuer path with a star",
			body: `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "https://issuer.example.com/a*b"},
				"authorize": {"clients": []}}}`,
			want: "authn.token.issuer",
		},
		{
			name: "an issuer path with percent-encoding",
			body: `{"authn": {"gate": {"mount": {"public-url": "https://app.example.com"}}, "token": {"issuer": "https://issuer.example.com/a%20b"},
				"authorize": {"clients": []}}}`,
			want: "authn.token.issuer",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := configFor(t, tc.body)
			if !errors.Is(err, authn.ErrInvalidConfig) {
				t.Fatalf("readConfig: %v, want ErrInvalidConfig", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not name %q: %v", tc.want, err)
			}
		})
	}
}

// The settings schema declares the client-metadata and consent-path keys.
func TestTheSettingsSchemaDeclaresBothKeys(t *testing.T) {
	schema := settingsSchema()
	for _, key := range []string{clientMetadataKey, consentPathKey} {
		item, ok := schema.Items[key]
		if !ok {
			t.Fatalf("the schema declares no %q", key)
		}
		if item.Description == "" {
			t.Errorf("%q carries no description", key)
		}
		want := settings.RuleText
		if key == clientMetadataKey {
			want = settings.RuleNone
		}
		if kind := item.Domain.Kind(); kind != want {
			t.Errorf("%q domain kind = %q, want %q (a switch carries no domain)", key, kind, want)
		}
	}
}

// Without a settings store the reader takes the declared defaults.
func TestTheSettingReaderFallsBackWithoutAStore(t *testing.T) {
	reader := newSettingReader(nil, discardLogger())
	if got, ok := reader.consentPath(); !ok || got != defaultConsentPath {
		t.Fatalf("consentPath without a store = (%q, %v), want %q", got, ok, defaultConsentPath)
	}
}
