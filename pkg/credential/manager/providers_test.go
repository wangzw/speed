package manager

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/internal/egress"
)

// providerGet sends a GET through client within a scaled deadline and returns
// the status and body.
func providerGet(ctx context.Context, client *http.Client, target string) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, coretest.Scale(10*time.Second))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), err
}

func providerMustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parsing %q: %v", raw, err)
	}
	return u
}

// TestNewProviderClientsPerProvider checks that each configured provider gets a
// client of its own that reaches a loopback TLS server only when the provider
// allows private addresses, that the public-only client is refused there too,
// that the clients trust cfg.rootCAs and carry the trace, and that a name not
// configured gets no client.
func TestNewProviderClientsPerProvider(t *testing.T) {
	var mu sync.Mutex
	var traceparents []string
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		traceparents = append(traceparents, r.Header.Get("traceparent"))
		mu.Unlock()
		_, _ = io.WriteString(w, "ok")
	}))
	// A refused handshake is expected here, so the server's error log is noise.
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())

	cfg := config{
		providers: map[string]provider{
			"inside":  {name: "inside", allowPrivate: true},
			"outside": {name: "outside"},
		},
		rootCAs: pool,
	}
	byProvider, public := newProviderClients(cfg)
	if got := slices.Sorted(maps.Keys(byProvider)); !slices.Equal(got, []string{"inside", "outside"}) {
		t.Fatalf("clients were built for %v, want [inside outside]", got)
	}
	inside, outside := byProvider["inside"], byProvider["outside"]
	if inside == nil || outside == nil || public == nil {
		t.Fatalf("a client is nil: inside %v, outside %v, public %v", inside, outside, public)
	}
	if inside == outside || inside == public || outside == public {
		t.Fatal("two of the clients are the same client")
	}
	for _, c := range []*http.Client{inside, outside, public} {
		t.Cleanup(c.CloseIdleConnections)
	}

	traceID := trace.TraceID{0x0a, 0xf7, 0x65, 0x19, 0x16, 0xcd, 0x43, 0xdd, 0x84, 0x48, 0xeb, 0x21, 0x1c, 0x80, 0x31, 0x9c}
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     trace.SpanID{0xb7, 0xad, 0x6b, 0x71, 0x69, 0x20, 0x33, 0x31},
		TraceFlags: trace.FlagsSampled,
	}))
	status, body, err := providerGet(ctx, inside, srv.URL)
	if err != nil || status != http.StatusOK || body != "ok" {
		t.Fatalf("the provider that allows private addresses got %d %q, %v; want 200 ok", status, body, err)
	}
	mu.Lock()
	seen := slices.Clone(traceparents)
	mu.Unlock()
	if len(seen) != 1 || !strings.Contains(seen[0], traceID.String()) {
		t.Errorf("the server saw traceparent %q, want one carrying trace %s", seen, traceID)
	}

	for name, client := range map[string]*http.Client{"the provider that does not allow private addresses": outside, "the public-only client": public} {
		if _, _, err := providerGet(ctx, client, srv.URL); !errors.Is(err, egress.ErrDestinationDenied) {
			t.Errorf("%s: err = %v, want egress.ErrDestinationDenied", name, err)
		}
	}

	t.Run("without rootCAs the system roots are used", func(t *testing.T) {
		clients, _ := newProviderClients(config{providers: map[string]provider{"inside": {name: "inside", allowPrivate: true}}})
		t.Cleanup(clients["inside"].CloseIdleConnections)
		_, _, err := providerGet(context.Background(), clients["inside"], srv.URL)
		if _, unverified := errors.AsType[*tls.CertificateVerificationError](err); !unverified {
			t.Errorf("err = %v, want a certificate verification failure", err)
		}
	})
}

// providerLookupTable is a providerResolver double that answers from a table
// and records the hosts it was asked about.
type providerLookupTable struct {
	mu      sync.Mutex
	answers map[string][]string
	err     error
	asked   []string
}

func (l *providerLookupTable) lookup(_ context.Context, network, host string) ([]netip.Addr, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.asked = append(l.asked, network+"/"+host)
	if l.err != nil {
		return nil, l.err
	}
	answers, ok := l.answers[host]
	if !ok {
		return nil, errors.New("no such host in the test resolver")
	}
	out := make([]netip.Addr, len(answers))
	for i, a := range answers {
		out[i] = netip.MustParseAddr(a)
	}
	return out, nil
}

func (l *providerLookupTable) hosts() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.asked)
}

// TestCheckProviderAddresses checks that every configured address of a provider
// is judged before connecting: public addresses pass, a literal or resolved
// address the options do not permit answers ErrAddressNotAllowed, and a host
// that does not resolve answers ErrUpstream.
func TestCheckProviderAddresses(t *testing.T) {
	publicAnswers := map[string][]string{
		"auth.example.test":     {"93.184.215.14"},
		"token.example.test":    {"93.184.215.15", "2606:4700::6810:84e5"},
		"device.example.test":   {"93.184.215.16"},
		"revoke.example.test":   {"93.184.215.17"},
		"userinfo.example.test": {"93.184.215.18"},
		"inside.example.test":   {"10.1.1.1"},
	}
	setters := []struct {
		role string
		set  func(p *provider, u *url.URL)
	}{
		{"authorization", func(p *provider, u *url.URL) { p.authURL = u }},
		{"token", func(p *provider, u *url.URL) { p.tokenURL = u }},
		{"device authorization", func(p *provider, u *url.URL) { p.deviceURL = u }},
		{"revocation", func(p *provider, u *url.URL) { p.revokeURL = u }},
		{"userinfo", func(p *provider, u *url.URL) { p.userinfoURL = u }},
	}
	fullProvider := func(t *testing.T) provider {
		return provider{
			name:        "acme",
			authURL:     providerMustURL(t, "https://auth.example.test/authorize"),
			tokenURL:    providerMustURL(t, "https://token.example.test/token"),
			deviceURL:   providerMustURL(t, "https://device.example.test/device"),
			revokeURL:   providerMustURL(t, "https://revoke.example.test/revoke"),
			userinfoURL: providerMustURL(t, "https://userinfo.example.test/userinfo"),
		}
	}

	t.Run("public addresses pass and every address is checked", func(t *testing.T) {
		l := &providerLookupTable{answers: publicAnswers}
		p := fullProvider(t)
		if err := checkProviderAddresses(context.Background(), p, l.lookup, p.egressOptions(nil)); err != nil {
			t.Fatalf("checkProviderAddresses = %v, want nil", err)
		}
		want := []string{"ip/auth.example.test", "ip/token.example.test", "ip/device.example.test", "ip/revoke.example.test", "ip/userinfo.example.test"}
		if got := l.hosts(); !slices.Equal(got, want) {
			t.Errorf("looked up %v, want %v", got, want)
		}
	})

	t.Run("absent addresses are not looked up", func(t *testing.T) {
		l := &providerLookupTable{answers: publicAnswers}
		p := provider{
			name:     "acme",
			authURL:  providerMustURL(t, "https://auth.example.test/authorize"),
			tokenURL: providerMustURL(t, "https://token.example.test/token"),
		}
		if err := checkProviderAddresses(context.Background(), p, l.lookup, p.egressOptions(nil)); err != nil {
			t.Fatalf("checkProviderAddresses = %v, want nil", err)
		}
		if got, want := l.hosts(), []string{"ip/auth.example.test", "ip/token.example.test"}; !slices.Equal(got, want) {
			t.Errorf("looked up %v, want %v", got, want)
		}
	})

	t.Run("literal addresses", func(t *testing.T) {
		cases := []struct {
			host         string
			allowPrivate bool
			allowed      bool
		}{
			{"8.8.8.8", false, true},
			{"[2606:4700:4700::1111]", false, true},
			{"10.0.0.1", false, false},
			{"172.16.0.1", false, false},
			{"192.168.1.1", false, false},
			{"127.0.0.1", false, false},
			{"[::1]", false, false},
			{"[::ffff:10.0.0.1]", false, false},
			{"169.254.169.254", false, false},
			{"10.0.0.1", true, true},
			{"127.0.0.1", true, true},
			{"[::1]", true, true},
			{"169.254.169.254", true, false},
			{"100.100.100.200", true, false},
			{"[fd00:ec2::254]", true, false},
		}
		for _, c := range cases {
			l := &providerLookupTable{err: errors.New("a literal address was looked up")}
			p := provider{name: "acme", tokenURL: providerMustURL(t, "https://"+c.host+":8443/token"), allowPrivate: c.allowPrivate}
			err := checkProviderAddresses(context.Background(), p, l.lookup, p.egressOptions(nil))
			switch {
			case c.allowed && err != nil:
				t.Errorf("%s with allow-private %v: err = %v, want nil", c.host, c.allowPrivate, err)
			case !c.allowed && (!errors.Is(err, credential.ErrAddressNotAllowed) || errors.Is(err, credential.ErrUpstream)):
				t.Errorf("%s with allow-private %v: err = %v, want ErrAddressNotAllowed only", c.host, c.allowPrivate, err)
			}
			if asked := l.hosts(); len(asked) != 0 {
				t.Errorf("%s: looked up %v for a literal address", c.host, asked)
			}
		}
	})

	t.Run("one refused record among several refuses the host", func(t *testing.T) {
		l := &providerLookupTable{answers: map[string][]string{"mixed.example.test": {"93.184.215.14", "10.9.8.7", "93.184.215.15"}}}
		p := provider{name: "acme", tokenURL: providerMustURL(t, "https://mixed.example.test/token")}
		err := checkProviderAddresses(context.Background(), p, l.lookup, p.egressOptions(nil))
		if !errors.Is(err, credential.ErrAddressNotAllowed) {
			t.Errorf("err = %v, want ErrAddressNotAllowed", err)
		}
	})

	t.Run("a host that does not resolve", func(t *testing.T) {
		for name, l := range map[string]*providerLookupTable{
			"lookup fails":           {err: errors.New("resolver unreachable")},
			"lookup answers nothing": {answers: map[string][]string{"token.example.test": {}}},
		} {
			p := provider{name: "acme", tokenURL: providerMustURL(t, "https://token.example.test/token")}
			err := checkProviderAddresses(context.Background(), p, l.lookup, p.egressOptions(nil))
			if !errors.Is(err, credential.ErrUpstream) || errors.Is(err, credential.ErrAddressNotAllowed) {
				t.Errorf("%s: err = %v, want ErrUpstream only", name, err)
			}
		}
	})

	t.Run("each address is checked on its own", func(t *testing.T) {
		for _, s := range setters {
			l := &providerLookupTable{answers: publicAnswers}
			p := fullProvider(t)
			s.set(&p, providerMustURL(t, "https://inside.example.test/endpoint"))
			err := checkProviderAddresses(context.Background(), p, l.lookup, p.egressOptions(nil))
			if !errors.Is(err, credential.ErrAddressNotAllowed) {
				t.Errorf("the %s address leading inside: err = %v, want ErrAddressNotAllowed", s.role, err)
				continue
			}
			if !strings.Contains(err.Error(), "the "+s.role+" address") {
				t.Errorf("the %s address leading inside: the error %q does not name it", s.role, err)
			}
			allowed := p
			allowed.allowPrivate = true
			if err := checkProviderAddresses(context.Background(), allowed, l.lookup, allowed.egressOptions(nil)); err != nil {
				t.Errorf("the %s address leading inside with allow-private: err = %v, want nil", s.role, err)
			}
		}
	})
}
