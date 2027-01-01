package egress_test

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/http/egress"
	internal "github.com/vislake/speed/pkg/internal/egress"
)

// server answers /size/{n} with n bytes and /redirect with a redirect to
// /size/2, over TLS on the loopback interface, with a pool that trusts it.
func server(t *testing.T) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/size/{n}", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.PathValue("n"))
		w.(http.Flusher).Flush()
		_, _ = w.Write(bytes.Repeat([]byte{'a'}, n))
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/size/2", http.StatusFound)
	})
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return srv, pool
}

func get(client *http.Client, url string) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	_, err = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, err
}

// TestTheDefaultsAreTheProductionClient checks that the zero options refuse a
// loopback server and plain http, follow no redirect and cap a body at 1 MiB.
func TestTheDefaultsAreTheProductionClient(t *testing.T) {
	srv, pool := server(t)
	reach := egress.New(egress.Options{AllowLoopback: true, RootCAs: pool})
	for _, c := range []struct {
		client     *http.Client
		url        string
		wantErr    error
		wantStatus int
	}{
		{egress.New(egress.Options{RootCAs: pool}), srv.URL + "/size/2", egress.ErrDestinationDenied, 0},
		{reach, "http://127.0.0.1:1/", egress.ErrSchemeNotHTTPS, 0},
		{reach, srv.URL + "/redirect", nil, http.StatusFound},
		{reach, srv.URL + "/size/1048576", nil, http.StatusOK},
		{reach, srv.URL + "/size/1048577", egress.ErrBodyTooLarge, http.StatusOK},
	} {
		status, err := get(c.client, c.url)
		if !errors.Is(err, c.wantErr) || status != c.wantStatus {
			t.Errorf("%s: %d, %v; want %d, %v", c.url, status, err, c.wantStatus, c.wantErr)
		}
	}
}

// TestEveryOptionReachesTheClient checks that AllowPrivate, MaxBodyBytes and
// RedirectSameOrigin are handed to the shared unit's client.
func TestEveryOptionReachesTheClient(t *testing.T) {
	srv, pool := server(t)
	for name, c := range map[string]struct {
		o          egress.Options
		url        string
		wantErr    error
		wantStatus int
	}{
		"private admits loopback": {egress.Options{AllowPrivate: true, RootCAs: pool}, "/size/2", nil, http.StatusOK},
		"a smaller cap":           {egress.Options{AllowLoopback: true, RootCAs: pool, MaxBodyBytes: 1}, "/size/2", egress.ErrBodyTooLarge, http.StatusOK},
		"a larger cap":            {egress.Options{AllowLoopback: true, RootCAs: pool, MaxBodyBytes: 2 << 20}, "/size/2097152", nil, http.StatusOK},
		"same origin is followed": {egress.Options{AllowLoopback: true, RootCAs: pool, Redirect: egress.RedirectSameOrigin}, "/redirect", nil, http.StatusOK},
	} {
		status, err := get(egress.New(c.o), srv.URL+c.url)
		if !errors.Is(err, c.wantErr) || status != c.wantStatus {
			t.Errorf("%s: %d, %v; want %d, %v", name, status, err, c.wantStatus, c.wantErr)
		}
	}
}

// TestTheSentinelsAreTheSharedUnits checks that each sentinel is the shared
// unit's own value, so errors.Is matches either name.
func TestTheSentinelsAreTheSharedUnits(t *testing.T) {
	for _, pair := range [][2]error{
		{egress.ErrDestinationDenied, internal.ErrDestinationDenied},
		{egress.ErrSchemeNotHTTPS, internal.ErrSchemeNotHTTPS},
		{egress.ErrBodyTooLarge, internal.ErrBodyTooLarge},
		{egress.ErrRedirectRefused, internal.ErrRedirectRefused},
	} {
		if !errors.Is(pair[0], pair[1]) {
			t.Errorf("%v is not the shared unit's %v", pair[0], pair[1])
		}
	}
}

// TestAnUndeclaredRedirectPolicyPanics checks that New refuses a redirect
// policy this package does not declare.
func TestAnUndeclaredRedirectPolicyPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("New did not panic")
		}
	}()
	egress.New(egress.Options{Redirect: egress.RedirectSameOrigin + 1})
}
