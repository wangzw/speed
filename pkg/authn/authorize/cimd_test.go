package authorize

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/egress"
	"github.com/vislake/speed/pkg/core/coretest"
)

// clientDocumentServer serves one document and counts the requests it got.
type clientDocumentServer struct {
	*httptest.Server
	hits atomic.Int32
}

func newClientDocumentServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *clientDocumentServer {
	t.Helper()
	s := &clientDocumentServer{}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		handler(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func writeDocument(w http.ResponseWriter, id, cacheControl string) {
	w.Header().Set("Content-Type", "application/json")
	if cacheControl != "" {
		w.Header().Set("Cache-Control", cacheControl)
	}
	fmt.Fprintf(w, `{"client_id":%q,"client_name":"Example","redirect_uris":["https://client.example.com/cb"]}`, id)
}

// The document rules: the id matches, the name is non-empty and truncated to
// 100 characters, redirect URIs are non-empty and valid, and the auth method is
// absent or none.
func TestTheClientMetadataDocumentRules(t *testing.T) {
	const id = "https://client.example.com/client.json"
	valid := clientMetadataDocument{
		ClientID:     id,
		ClientName:   "Example",
		RedirectURIs: []string{"https://client.example.com/cb"},
	}
	for _, tc := range []struct {
		name    string
		doc     clientMetadataDocument
		wantErr bool
		want    client
	}{
		{name: "a valid document", doc: valid, want: client{
			ID: id, Name: "Example", SelfDescribed: true,
			RedirectURIs: []string{"https://client.example.com/cb"},
		}},
		{name: "the auth method none", doc: func() clientMetadataDocument {
			d := valid
			d.TokenEndpointAuthMethod = "none"
			return d
		}(), want: client{
			ID: id, Name: "Example", SelfDescribed: true,
			RedirectURIs: []string{"https://client.example.com/cb"},
		}},
		{name: "a loopback redirect", doc: func() clientMetadataDocument {
			d := valid
			d.RedirectURIs = []string{"http://127.0.0.1:7777/callback"}
			return d
		}(), want: client{
			ID: id, Name: "Example", SelfDescribed: true,
			RedirectURIs: []string{"http://127.0.0.1:7777/callback"},
		}},
		{name: "a name is truncated", doc: func() clientMetadataDocument {
			d := valid
			d.ClientName = strings.Repeat("н", 120)
			return d
		}(), want: client{
			ID: id, Name: strings.Repeat("н", 100), SelfDescribed: true,
			RedirectURIs: []string{"https://client.example.com/cb"},
		}},
		{name: "a different client_id", doc: func() clientMetadataDocument {
			d := valid
			d.ClientID = "https://client.example.com/other.json"
			return d
		}(), wantErr: true},
		{name: "no client_name", doc: func() clientMetadataDocument {
			d := valid
			d.ClientName = ""
			return d
		}(), wantErr: true},
		{name: "no redirect_uris", doc: func() clientMetadataDocument {
			d := valid
			d.RedirectURIs = nil
			return d
		}(), wantErr: true},
		{name: "an invalid redirect", doc: func() clientMetadataDocument {
			d := valid
			d.RedirectURIs = []string{"http://client.example.com/cb"}
			return d
		}(), wantErr: true},
		{name: "a redirect with a fragment", doc: func() clientMetadataDocument {
			d := valid
			d.RedirectURIs = []string{"https://client.example.com/cb#x"}
			return d
		}(), wantErr: true},
		{name: "a confidential auth method", doc: func() clientMetadataDocument {
			d := valid
			d.TokenEndpointAuthMethod = "client_secret_basic"
			return d
		}(), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.doc.client(id)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("the document was accepted as %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("the document was refused: %v", err)
			}
			if got.ID != tc.want.ID || got.Name != tc.want.Name || got.SelfDescribed != tc.want.SelfDescribed {
				t.Errorf("client = %+v, want %+v", got, tc.want)
			}
			if len(got.RedirectURIs) != len(tc.want.RedirectURIs) {
				t.Fatalf("redirect URIs = %v, want %v", got.RedirectURIs, tc.want.RedirectURIs)
			}
			for i := range got.RedirectURIs {
				if got.RedirectURIs[i] != tc.want.RedirectURIs[i] {
					t.Errorf("redirect URIs = %v, want %v", got.RedirectURIs, tc.want.RedirectURIs)
				}
			}
		})
	}
}

// A fetched document becomes a self-described client.
func TestAFetchedDocumentBecomesASelfDescribedClient(t *testing.T) {
	var id string
	srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
		writeDocument(w, id, "")
	})
	id = srv.URL + "/client.json"
	docs := newMetadataDocuments(srv.Client(), func() bool { return true }, discardLogger())
	got, err := docs.lookup(t.Context(), id)
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if got.ID != id || !got.SelfDescribed || got.Name != "Example" {
		t.Errorf("client = %+v", got)
	}
}

// The document size bound is exact: the largest permitted document is accepted
// and one byte more is refused.
func TestTheDocumentSizeBoundary(t *testing.T) {
	if got := newMetadataDocuments(http.DefaultClient, nil, discardLogger()).maxBytes; got != 16384 {
		t.Fatalf("the constructed document bound is %d bytes, want 16384", got)
	}
	document := func(id string) string {
		return fmt.Sprintf(`{"client_id":%q,"client_name":"Example","redirect_uris":["https://client.example.com/cb"]}`, id)
	}
	for _, tc := range []struct {
		name    string
		size    int
		wantErr bool
	}{
		{name: "exactly the bound", size: 16384},
		{name: "one byte over", size: 16385, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var id string
			srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				body := document(id)
				fmt.Fprint(w, body+strings.Repeat(" ", tc.size-len(body)))
			})
			id = srv.URL + "/client.json"
			docs := newMetadataDocuments(srv.Client(), func() bool { return true }, discardLogger())
			got, err := docs.lookup(t.Context(), id)
			if tc.wantErr {
				if !errors.Is(err, authn.ErrClientUnknown) {
					t.Fatalf("lookup of a document over the bound = %v, want ErrClientUnknown", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("lookup of a document at the bound: %v", err)
			}
			if got.ID != id {
				t.Errorf("client = %+v, want the document at the bound", got)
			}
		})
	}
}

// A document served as something other than JSON is refused.
func TestANonJSONDocumentIsRefused(t *testing.T) {
	var id string
	srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintf(w, `{"client_id":%q,"client_name":"Example","redirect_uris":["https://client.example.com/cb"]}`, id)
	})
	id = srv.URL + "/client.json"
	docs := newMetadataDocuments(srv.Client(), func() bool { return true }, discardLogger())
	if _, err := docs.lookup(t.Context(), id); !errors.Is(err, authn.ErrClientUnknown) {
		t.Fatalf("lookup of a text/plain document = %v, want ErrClientUnknown", err)
	}
}

// An answer that is not a 200 is refused even when it carries a valid document.
func TestANon200AnswerIsRefused(t *testing.T) {
	for _, status := range []int{http.StatusNonAuthoritativeInfo, http.StatusMultipleChoices, http.StatusFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var id string
			srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				fmt.Fprintf(w, `{"client_id":%q,"client_name":"Example","redirect_uris":["https://client.example.com/cb"]}`, id)
			})
			id = srv.URL + "/client.json"
			docs := newMetadataDocuments(srv.Client(), func() bool { return true }, discardLogger())
			if _, err := docs.lookup(t.Context(), id); !errors.Is(err, authn.ErrClientUnknown) {
				t.Fatalf("lookup of a %d document = %v, want ErrClientUnknown", status, err)
			}
		})
	}
}

// A document larger than 16 KiB is refused.
func TestAnOversizedDocumentIsRefused(t *testing.T) {
	var id string
	srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"client_id":%q,"client_name":%q,"redirect_uris":["https://client.example.com/cb"]}`,
			id, strings.Repeat("a", 16384))
	})
	id = srv.URL + "/client.json"
	docs := newMetadataDocuments(srv.Client(), func() bool { return true }, discardLogger())
	if _, err := docs.lookup(t.Context(), id); !errors.Is(err, authn.ErrClientUnknown) {
		t.Fatalf("lookup of an oversized document = %v, want ErrClientUnknown", err)
	}
}

// A fetch that overruns its deadline is refused.
func TestASlowDocumentIsRefused(t *testing.T) {
	var id string
	release := make(chan struct{})
	srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
		<-release
		writeDocument(w, id, "")
	})
	t.Cleanup(func() { close(release) })
	id = srv.URL + "/client.json"
	docs := newMetadataDocuments(srv.Client(), func() bool { return true }, discardLogger())
	docs.timeout = 50 * time.Millisecond

	start := time.Now()
	if _, err := docs.lookup(t.Context(), id); !errors.Is(err, authn.ErrClientUnknown) {
		t.Fatalf("lookup of a slow document = %v, want ErrClientUnknown", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("the deadline took %s, want it to end near 50ms", elapsed)
	}
}

// A constructed fetcher waits five seconds for one document.
func TestTheFetchDeadlineIsFiveSeconds(t *testing.T) {
	docs := newMetadataDocuments(http.DefaultClient, func() bool { return true }, discardLogger())
	if docs.timeout != 5*time.Second {
		t.Errorf("the constructed deadline is %s, want 5s", docs.timeout)
	}
}

// A good document is cached; a failed fetch is not.
func TestAGoodDocumentIsCachedAndAFailureIsNot(t *testing.T) {
	var id string
	var fail atomic.Bool
	fail.Store(true)
	srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
		if fail.Load() {
			http.Error(w, "unavailable", http.StatusInternalServerError)
			return
		}
		writeDocument(w, id, "max-age=60")
	})
	id = srv.URL + "/client.json"
	docs := newMetadataDocuments(srv.Client(), func() bool { return true }, discardLogger())

	if _, err := docs.lookup(t.Context(), id); !errors.Is(err, authn.ErrClientUnknown) {
		t.Fatalf("the failed fetch = %v, want ErrClientUnknown", err)
	}
	if srv.hits.Load() != 1 {
		t.Fatalf("the failed fetch made %d requests, want 1", srv.hits.Load())
	}

	fail.Store(false)
	for i := 0; i < 3; i++ {
		if _, err := docs.lookup(t.Context(), id); err != nil {
			t.Fatalf("lookup %d: %v", i, err)
		}
	}
	if srv.hits.Load() != 2 {
		t.Errorf("the document was fetched %d times, want once after the failure", srv.hits.Load()-1)
	}
}

// The cache lifetime is clamped to between one minute and one hour, with five
// minutes when the answer says nothing usable.
func TestTheCacheLifetimeIsClamped(t *testing.T) {
	for _, tc := range []struct {
		cacheControl string
		want         time.Duration
	}{
		{"", 5 * time.Minute},
		{"no-store", 5 * time.Minute},
		{"max-age=1", time.Minute},
		{"max-age=0", time.Minute},
		{"max-age=99999", time.Hour},
		{"max-age=600", 10 * time.Minute},
		{"public, max-age=120", 2 * time.Minute},
		{"max-age=abc", 5 * time.Minute},
	} {
		if got := cacheTTL(tc.cacheControl); got != tc.want {
			t.Errorf("cacheTTL(%q) = %s, want %s", tc.cacheControl, got, tc.want)
		}
	}
}

// A cached document is fetched again once its lifetime has passed, and the
// lifetime the answer states is the one applied when it is stored.
func TestAnExpiredDocumentIsFetchedAgain(t *testing.T) {
	var id string
	srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
		writeDocument(w, id, "max-age=60")
	})
	id = srv.URL + "/client.json"
	docs := newMetadataDocuments(srv.Client(), func() bool { return true }, discardLogger())

	for i := 0; i < 2; i++ {
		if _, err := docs.lookup(t.Context(), id); err != nil {
			t.Fatalf("lookup %d: %v", i, err)
		}
	}
	if got := srv.hits.Load(); got != 1 {
		t.Fatalf("the document was fetched %d times before it expired, want 1", got)
	}
	docs.mu.Lock()
	entry, cached := docs.entries[id]
	docs.mu.Unlock()
	if !cached {
		t.Fatal("the document was not cached")
	}
	if got := time.Until(entry.expires); got < 55*time.Second || got > 65*time.Second {
		t.Fatalf("the cached document expires in %s, want about the answer's minute", got)
	}

	docs.mu.Lock()
	entry.expires = time.Now().Add(-time.Second)
	docs.entries[id] = entry
	docs.mu.Unlock()

	if _, err := docs.lookup(t.Context(), id); err != nil {
		t.Fatalf("lookup after expiry: %v", err)
	}
	if got := srv.hits.Load(); got != 2 {
		t.Fatalf("the document was fetched %d times after it expired, want 2", got)
	}
}

// Writing a document drops the entries that have expired.
func TestWritingADocumentDropsExpiredEntries(t *testing.T) {
	var id string
	srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
		writeDocument(w, id, "max-age=60")
	})
	id = srv.URL + "/client.json"
	docs := newMetadataDocuments(srv.Client(), func() bool { return true }, discardLogger())

	docs.mu.Lock()
	for i := 0; i < 5; i++ {
		docs.entries[fmt.Sprintf("https://expired.example/%d", i)] = cachedDocument{
			client:  client{ID: "expired"},
			expires: time.Now().Add(-time.Minute),
		}
	}
	docs.mu.Unlock()

	if _, err := docs.lookup(t.Context(), id); err != nil {
		t.Fatalf("lookup: %v", err)
	}
	docs.mu.Lock()
	defer docs.mu.Unlock()
	if got := len(docs.entries); got != 1 {
		t.Fatalf("the cache holds %d entries, want only the one just written", got)
	}
}

// The cache keeps at most 1024 documents; one more answers its request without
// being stored.
func TestTheCacheHoldsAtMost1024Documents(t *testing.T) {
	var base string
	srv := newClientDocumentServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeDocument(w, base+r.URL.Path, "max-age=60")
	})
	base = srv.URL
	docs := newMetadataDocuments(srv.Client(), func() bool { return true }, discardLogger())

	const total = 1025
	for i := 0; i < total; i++ {
		if _, err := docs.lookup(t.Context(), fmt.Sprintf("%s/client/%d.json", base, i)); err != nil {
			t.Fatalf("lookup %d: %v", i, err)
		}
	}
	docs.mu.Lock()
	got := len(docs.entries)
	docs.mu.Unlock()
	if got > 1024 {
		t.Fatalf("the cache holds %d entries, want at most 1024", got)
	}

	last := fmt.Sprintf("%s/client/%d.json", base, total-1)
	before := srv.hits.Load()
	if _, err := docs.lookup(t.Context(), last); err != nil {
		t.Fatalf("lookup of the uncached document: %v", err)
	}
	if got := srv.hits.Load(); got != before+1 {
		t.Fatalf("the document beyond the bound was not fetched again: %d requests", got-before)
	}
}

// Concurrent lookups of one URL make one fetch.
func TestConcurrentLookupsOfOneURLMakeOneFetch(t *testing.T) {
	var id string
	srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(80 * time.Millisecond)
		writeDocument(w, id, "max-age=60")
	})
	id = srv.URL + "/client.json"
	docs := newMetadataDocuments(srv.Client(), func() bool { return true }, discardLogger())

	var wg sync.WaitGroup
	errs := make([]error, 5)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = docs.lookup(context.Background(), id)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("lookup %d: %v", i, err)
		}
	}
	if srv.hits.Load() != 1 {
		t.Errorf("the document was fetched %d times, want 1", srv.hits.Load())
	}
}

// The pool admits eight concurrent fetches; a ninth answers at once and makes
// no request while those eight are in flight.
func TestTheNinthConcurrentFetchIsRefused(t *testing.T) {
	const pool = 8
	release := make(chan struct{})
	srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
		<-release
	})
	var closeOnce sync.Once
	closeRelease := func() { closeOnce.Do(func() { close(release) }) }
	t.Cleanup(closeRelease)

	docs := newMetadataDocuments(srv.Client(), func() bool { return true }, discardLogger())
	var wg sync.WaitGroup
	for i := 0; i < pool; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = docs.lookup(context.Background(), fmt.Sprintf("%s/client/%d.json", srv.URL, i))
		}(i)
	}
	deadline := time.Now().Add(coretest.Scale(5 * time.Second))
	for srv.hits.Load() != pool {
		if time.Now().After(deadline) {
			t.Fatalf("%d of the pool's %d fetches started", srv.hits.Load(), pool)
		}
		time.Sleep(time.Millisecond)
	}

	done := make(chan error, 1)
	go func() {
		_, err := docs.lookup(context.Background(), srv.URL+"/client/extra.json")
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, authn.ErrClientUnknown) {
			t.Fatalf("the ninth fetch = %v, want ErrClientUnknown", err)
		}
	case <-time.After(coretest.Scale(2 * time.Second)):
		t.Fatal("the ninth fetch did not answer while the pool was full")
	}
	if got := srv.hits.Load(); got != pool {
		t.Fatalf("%d fetches started, want the pool's %d", got, pool)
	}
	closeRelease()
	wg.Wait()
}

// With the setting off, an eligible https id is refused without a fetch.
func TestTheSettingOffRefusesAnHTTPSClientID(t *testing.T) {
	srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a document was fetched with the setting off")
	})
	docs := newMetadataDocuments(srv.Client(), func() bool { return false }, discardLogger())
	if _, err := docs.lookup(t.Context(), srv.URL+"/client.json"); !errors.Is(err, authn.ErrClientUnknown) {
		t.Fatalf("lookup with the setting off = %v, want ErrClientUnknown", err)
	}
}

// An id that is not an eligible https URL with a path is refused before any
// request leaves.
func TestAnIneligibleClientIDIsRefused(t *testing.T) {
	transport := &countingTransport{}
	docs := newMetadataDocuments(&http.Client{Transport: transport}, func() bool { return true }, discardLogger())
	for _, id := range []string{
		"registered-client",
		"https://client.example.com",
		"https://client.example.com/",
		"https://client.example.com/client.json?x=1",
		"https://client.example.com/client.json#x",
		"https://client.example.com/client.json#",
		"http://client.example.com/client.json",
		"https://user@client.example.com/client.json",
		"https://client.example.com/a/../b",
		"https://client.example.com/./b",
	} {
		if _, err := docs.lookup(t.Context(), id); !errors.Is(err, authn.ErrClientUnknown) {
			t.Errorf("lookup(%q) = %v, want ErrClientUnknown", id, err)
		}
	}
	if got := transport.calls.Load(); got != 0 {
		t.Errorf("an ineligible id made %d requests, want none", got)
	}
}

// countingTransport reports a request it should never receive.
type countingTransport struct{ calls atomic.Int32 }

func (t *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	t.calls.Add(1)
	return nil, errors.New("the test reached the network")
}

// The authorize endpoint resolves a self-described client through its document.
func TestTheAuthorizeEndpointAcceptsADocumentClient(t *testing.T) {
	var id string
	srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"client_id":%q,"client_name":"Example","redirect_uris":["https://client.example.com/cb"]}`, id)
	})
	id = srv.URL + "/client.json"

	p := newEndpointRig(t, func(p *product) {
		p.clients = chainedClients{
			registered: p.clients,
			documents:  newMetadataDocuments(srv.Client(), func() bool { return true }, discardLogger()),
		}
	})
	rec := doAuthorize(t, p, url.Values{
		"response_type":         {"code"},
		"client_id":             {id},
		"redirect_uri":          {"https://client.example.com/cb"},
		"code_challenge":        {validChallenge},
		"code_challenge_method": {"S256"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	u := parseLocation(t, rec)
	if u.Host != "app.example.com" || u.Path != "/oauth/consent" {
		t.Fatalf("landed on %s, want the consent page", u)
	}
}

// A document that does not hold lands the user agent on the consent page with
// client-unknown.
func TestTheAuthorizeEndpointLandsClientUnknownForADocumentThatDoesNotHold(t *testing.T) {
	srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"client_id":"https://someone.example/client.json","client_name":"Example",`+
			`"redirect_uris":["https://client.example.com/cb"]}`)
	})
	id := srv.URL + "/client.json"

	p := newEndpointRig(t, func(p *product) {
		p.clients = chainedClients{
			registered: p.clients,
			documents:  newMetadataDocuments(srv.Client(), func() bool { return true }, discardLogger()),
		}
	})
	rec := doAuthorize(t, p, url.Values{
		"response_type":         {"code"},
		"client_id":             {id},
		"redirect_uri":          {"https://client.example.com/cb"},
		"code_challenge":        {validChallenge},
		"code_challenge_method": {"S256"},
	})
	u := parseLocation(t, rec)
	if u.Host != "app.example.com" || u.Fragment != "authn_error=client-unknown" {
		t.Fatalf("landed on %s with fragment %q, want client-unknown", u, u.Fragment)
	}
}

// The restricted egress client refuses a loopback document server unless the
// loopback switch is on and its certificate is trusted.
func TestTheDocumentsClientRefusesAndAdmitsLoopback(t *testing.T) {
	var id string
	srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
		writeDocument(w, id, "")
	})
	id = srv.URL + "/client.json"

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())

	for name, client := range map[string]*http.Client{
		"no switch": egress.New(egress.Options{RootCAs: pool}),
		"no root":   egress.New(egress.Options{AllowLoopback: true}),
	} {
		docs := newMetadataDocuments(client, func() bool { return true }, discardLogger())
		if _, err := docs.lookup(t.Context(), id); !errors.Is(err, authn.ErrClientUnknown) {
			t.Errorf("%s: lookup = %v, want ErrClientUnknown", name, err)
		}
	}

	docs := newMetadataDocuments(
		egress.New(egress.Options{AllowLoopback: true, RootCAs: pool}),
		func() bool { return true }, discardLogger())
	if _, err := docs.lookup(t.Context(), id); err != nil {
		t.Errorf("loopback and a trusted root: lookup = %v, want the client", err)
	}
}
