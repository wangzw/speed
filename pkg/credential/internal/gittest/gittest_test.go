package gittest

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

const requestTimeout = 30 * time.Second

type gittestCredentials struct {
	user, password string
}

// gittestRecorder is a Check that records every user name and password it is
// asked about and accepts only want.
type gittestRecorder struct {
	want gittestCredentials

	mu   sync.Mutex
	seen []gittestCredentials
}

func (r *gittestRecorder) check(user, password string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, gittestCredentials{user: user, password: password})
	return user == r.want.user && password == r.want.password
}

func (r *gittestRecorder) calls() []gittestCredentials {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]gittestCredentials(nil), r.seen...)
}

// gittestGet sends an advertisement request for a repository that does not
// exist, optionally with basic authentication, and returns the response with
// its body read.
func gittestGet(t *testing.T, s *Server, auth *gittestCredentials) (*http.Response, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(requestTimeout))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL+"/missing.git/info/refs?service=git-upload-pack", nil)
	if err != nil {
		t.Fatalf("build the request: %v", err)
	}
	if auth != nil {
		req.SetBasicAuth(auth.user, auth.password)
	}
	transport := &http.Transport{}
	t.Cleanup(transport.CloseIdleConnections)
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		t.Fatalf("send the request: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read the response body: %v", err)
	}
	return resp, string(body)
}

func requireChallenge(t *testing.T, resp *http.Response, body string) {
	t.Helper()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401; body %q", resp.StatusCode, body)
	}
	if got := resp.Header.Get("WWW-Authenticate"); !strings.HasPrefix(got, "Basic realm=") {
		t.Fatalf("WWW-Authenticate = %q, want a Basic challenge with a realm", got)
	}
}

// TestRejectsMissingCredentials checks that a request without basic
// authentication is answered 401 with a Basic challenge and never reaches
// Check.
func TestRejectsMissingCredentials(t *testing.T) {
	t.Parallel()
	rec := &gittestRecorder{want: gittestCredentials{user: "alice", password: "s3cret"}}
	s := New(t, Options{Check: rec.check})

	resp, body := gittestGet(t, s, nil)

	requireChallenge(t, resp, body)
	if got := rec.calls(); len(got) != 0 {
		t.Fatalf("Check was called %d times for a request without credentials", len(got))
	}
}

// TestRejectsWrongPassword checks that credentials Check refuses are answered
// 401 with a Basic challenge after Check received them unchanged, and that a
// server without Check refuses every request.
func TestRejectsWrongPassword(t *testing.T) {
	t.Parallel()
	rec := &gittestRecorder{want: gittestCredentials{user: "alice", password: "s3cret"}}
	s := New(t, Options{Check: rec.check})
	sent := gittestCredentials{user: "alice", password: "wr:ng @%+/é"}

	resp, body := gittestGet(t, s, &sent)

	requireChallenge(t, resp, body)
	got := rec.calls()
	if len(got) != 1 || got[0] != sent {
		t.Fatalf("Check received %d calls, want exactly one with the credentials sent", len(got))
	}

	unchecked := New(t, Options{})
	resp, body = gittestGet(t, unchecked, &rec.want)
	requireChallenge(t, resp, body)
}
