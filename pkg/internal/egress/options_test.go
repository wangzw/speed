package egress

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// TestTheBodyCapFollowsTheOption checks that a body is capped at the client's
// MaxBodyBytes, at 1 MiB when the option is zero, and that reading past the cap
// fails with ErrBodyTooLarge.
func TestTheBodyCapFollowsTheOption(t *testing.T) {
	cases := []struct {
		limit   int64
		size    int
		wantLen int
		wantErr bool
	}{
		{0, 1 << 20, 1 << 20, false},
		{0, 1<<20 + 1, 1 << 20, true},
		{10, 10, 10, false},
		{10, 11, 10, true},
		{2 << 20, 2 << 20, 2 << 20, false},
		{2 << 20, 2<<20 + 1, 2 << 20, true},
	}
	for _, c := range cases {
		srv, pool := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.(http.Flusher).Flush()
			_, _ = w.Write(bytes.Repeat([]byte{'a'}, c.size))
		}))
		resp, err := get(New(Options{AllowLoopback: true, RootCAs: pool, MaxBodyBytes: c.limit}), srv.URL)
		if err != nil && !errors.Is(err, ErrBodyTooLarge) {
			t.Fatalf("limit %d, %d bytes: %v", c.limit, c.size, err)
		}
		got, _ := io.ReadAll(resp.Body)
		if errors.Is(err, ErrBodyTooLarge) != c.wantErr || len(got) != c.wantLen {
			t.Errorf("limit %d, %d bytes: read %d, err %v; want %d, ErrBodyTooLarge: %v",
				c.limit, c.size, len(got), err, c.wantLen, c.wantErr)
		}
	}
}

// TestCappedBodyTakesTheLargestLimit checks that a cap of math.MaxInt64 reads a
// body whole instead of overflowing.
func TestCappedBodyTakesTheLargestLimit(t *testing.T) {
	b := &cappedBody{body: io.NopCloser(strings.NewReader("whole")), left: math.MaxInt64}
	if got, err := io.ReadAll(b); err != nil || string(got) != "whole" {
		t.Errorf("read %q, %v; want the whole body", got, err)
	}
}

// TestInvalidOptionsPanic checks that New refuses a negative body cap and a
// redirect policy that is not declared.
func TestInvalidOptionsPanic(t *testing.T) {
	for name, o := range map[string]Options{
		"negative cap":     {MaxBodyBytes: -1},
		"unknown redirect": {Redirect: RedirectSameOrigin + 1},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: New did not panic", name)
				}
			}()
			New(o)
		}()
	}
}

// redirector answers /chain/{n} with a redirect to /chain/{n-1} and /chain/0
// with ok, /loop with a redirect to itself, /to?u= with a redirect to u, and
// /close with a redirect to /chain/0 on a connection it then closes.
func redirector(hits *counter) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/chain/{n}", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.PathValue("n"))
		if n == 0 {
			ok(w, r)
			return
		}
		http.Redirect(w, r, "/chain/"+strconv.Itoa(n-1), http.StatusFound)
	})
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/loop", http.StatusFound)
	})
	mux.HandleFunc("/to", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r.URL.Query().Get("u"), http.StatusFound)
	})
	mux.HandleFunc("/close", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		http.Redirect(w, r, "/chain/0", http.StatusFound)
	})
	return hits.handler(mux.ServeHTTP)
}

// TestRedirectPolicies checks that no redirect is followed by default, and
// that the same-origin policy follows up to ten redirects within the origin
// and refuses one to another host, scheme or port, or past the tenth.
func TestRedirectPolicies(t *testing.T) {
	var hits, otherHits counter
	srv, pool := tlsServer(t, redirector(&hits))
	// httptest servers share one certificate, so the pool trusts both.
	other, _ := tlsServer(t, redirector(&otherHits))
	port := portOf(t, srv)
	to := func(from, target string) string { return from + "/to?u=" + url.QueryEscape(target) }
	names := &fixedLookup{table: map[string][]string{"example.com": {"127.0.0.1"}}}

	cases := []struct {
		name       string
		policy     Redirect
		url        string
		wantErr    error
		wantStatus int
		wantHits   int32
	}{
		{"the default hands it back", RedirectNone, srv.URL + "/chain/1", nil, http.StatusFound, 1},
		{"same origin is followed", RedirectSameOrigin, srv.URL + "/chain/3", nil, http.StatusOK, 4},
		{"the tenth is followed", RedirectSameOrigin, srv.URL + "/chain/10", nil, http.StatusOK, 11},
		{"the eleventh is refused", RedirectSameOrigin, srv.URL + "/loop", ErrRedirectRefused, http.StatusFound, 11},
		{"another host is refused", RedirectSameOrigin, to("https://example.com:"+port, srv.URL+"/chain/0"), ErrRedirectRefused, http.StatusFound, 1},
		{"another scheme is refused", RedirectSameOrigin, to(srv.URL, "http://127.0.0.1:"+port+"/chain/0"), ErrRedirectRefused, http.StatusFound, 1},
		{"another port is refused", RedirectSameOrigin, to(srv.URL, other.URL+"/chain/0"), ErrRedirectRefused, http.StatusFound, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hits.n.Store(0)
			otherHits.n.Store(0)
			client := build(Options{AllowLoopback: true, RootCAs: pool, Redirect: c.policy}, hooks{lookup: names.lookup})

			resp, err := get(client, c.url)

			if !errors.Is(err, c.wantErr) {
				t.Fatalf("err = %v, want %v", err, c.wantErr)
			}
			if resp == nil {
				t.Fatalf("no response, want status %d", c.wantStatus)
			}
			if resp.StatusCode != c.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, c.wantStatus)
			}
			if n := hits.n.Load() + otherHits.n.Load(); n != c.wantHits {
				t.Errorf("the servers saw %d requests, want %d", n, c.wantHits)
			}
		})
	}
}

// TestTheOriginComparison checks that the same-origin policy compares the
// scheme, the host without regard to case, and the port with a missing one read
// as the scheme's default.
func TestTheOriginComparison(t *testing.T) {
	check := New(Options{Redirect: RedirectSameOrigin}).CheckRedirect
	for _, c := range []struct {
		first, next string
		same        bool
	}{
		{"https://example.com/a", "https://EXAMPLE.com:443/b?q", true},
		{"https://[2001:db8::1]:443/", "https://[2001:db8::1]/x", true},
		{"https://example.com/", "https://example.com:8443/", false},
		{"https://example.com:443/", "http://example.com:443/", false},
		{"https://example.com/", "https://www.example.com/", false},
		{"https://xσ.example/", "https://xς.example/", false},
	} {
		first, _ := http.NewRequest(http.MethodGet, c.first, nil)
		next, _ := http.NewRequest(http.MethodGet, c.next, nil)
		err := check(next, []*http.Request{first})
		if c.same && err != nil || !c.same && !errors.Is(err, ErrRedirectRefused) {
			t.Errorf("%s then %s: err = %v, want same origin: %v", c.first, c.next, err, c.same)
		}
	}
}

// TestASameOriginHopIsJudgedAtItsConnection checks that the connection a
// followed redirect opens is judged like the first, so a name that now
// resolves to a private or link-local address is refused.
func TestASameOriginHopIsJudgedAtItsConnection(t *testing.T) {
	var hits counter
	srv, pool := tlsServer(t, redirector(&hits))
	port := portOf(t, srv)
	for _, later := range []string{"10.1.2.3", "169.254.169.254"} {
		var calls atomic.Int32
		lookup := func(context.Context, string) ([]netip.Addr, error) {
			if calls.Add(1) == 1 {
				return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
			}
			return []netip.Addr{netip.MustParseAddr(later)}, nil
		}
		hits.n.Store(0)
		var j judged
		client := build(Options{AllowLoopback: true, RootCAs: pool, Redirect: RedirectSameOrigin}, hooks{lookup: lookup, control: j.hook})

		_, err := get(client, "https://example.com:"+port+"/close")

		if !errors.Is(err, ErrDestinationDenied) {
			t.Errorf("%s: err = %v, want ErrDestinationDenied", later, err)
		}
		if want := []string{"127.0.0.1:" + port, later + ":" + port}; !equal(j.seen(), want) {
			t.Errorf("%s: judged %v, want %v", later, j.seen(), want)
		}
		if n := hits.n.Load(); n != 1 {
			t.Errorf("%s: the server saw %d requests, want 1", later, n)
		}
	}
}
