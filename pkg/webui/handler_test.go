package webui

import (
	"errors"
	"io/fs"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	entryDoc     = "<!doctype html><title>app</title>"
	replayDoc    = "<!doctype html><title>replay</title>"
	guideDoc     = "<!doctype html><title>docs guide</title>"
	galleryDoc   = "<!doctype html><title>gallery</title>"
	wellKnownDoc = "<!doctype html><title>well-known app</title>"
	spacedDoc    = "<!doctype html><title>my docs</title>"
	bomDocBody   = "<!doctype html><title>bom</title>"
	assetName    = "assets/app.abc123.js"
)

var bomDoc = string([]byte{0xEF, 0xBB, 0xBF}) + bomDocBody

func bundle() fstest.MapFS {
	return fstest.MapFS{
		entryDocument:                &fstest.MapFile{Data: []byte(entryDoc), ModTime: time.Unix(1_700_000_000, 0)},
		assetName:                    &fstest.MapFile{Data: []byte("console.log(1)")},
		"favicon.ico":                &fstest.MapFile{Data: []byte{0, 1, 2, 3}},
		"sub/page.txt":               &fstest.MapFile{Data: []byte("a sub page")},
		"assets/other.def.css":       &fstest.MapFile{Data: []byte("body{}")},
		"replay/index.html":          &fstest.MapFile{Data: []byte(replayDoc)},
		"docs/guide/index.html":      &fstest.MapFile{Data: []byte(guideDoc)},
		"assets/gallery/index.html":  &fstest.MapFile{Data: []byte(galleryDoc)},
		".well-known/app/index.html": &fstest.MapFile{Data: []byte(wellKnownDoc)},
		"my docs/index.html":         &fstest.MapFile{Data: []byte(spacedDoc)},
		"bom/index.html":             &fstest.MapFile{Data: []byte(bomDoc)},
		"v1.2/page.txt":              &fstest.MapFile{Data: []byte("a versioned directory")},
	}
}

func testEngine(fsys fs.FS, cfg Config) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	h := newHandler(fsys, cfg)
	engine.Handle(nethttp.MethodGet, wildcardRoute, h.handle)
	engine.Handle(nethttp.MethodHead, wildcardRoute, h.handle)
	return engine
}

func ask(t *testing.T, engine *gin.Engine, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func defaultConfig() Config { return Config{Endpoint: "public"} }

// TestAFileIsAnsweredWithItsBytesAndTheRightCacheHeader checks a content-addressed
// file's bytes, its long cache header and its media type.
func TestAFileIsAnsweredWithItsBytesAndTheRightCacheHeader(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	rec := ask(t, engine, nethttp.MethodGet, "/"+assetName)
	if rec.Code != nethttp.StatusOK {
		t.Fatalf("GET /%s answered %d, want 200", assetName, rec.Code)
	}
	if got := rec.Body.String(); got != "console.log(1)" {
		t.Fatalf("GET /%s answered %q, want the file's bytes", assetName, got)
	}
	if got := rec.Header().Get("Cache-Control"); got != longCache {
		t.Fatalf("GET /%s carries Cache-Control %q, want %q", assetName, got, longCache)
	}
	if ct := rec.Header().Get("Content-Type"); ct == "" {
		t.Fatalf("GET /%s carries no Content-Type, want one ServeContent derived", assetName)
	}
}

// TestAFileOutsideTheContentAddressedSubtreeIsNotCached checks that a file beside
// the entry document is answered no-cache.
func TestAFileOutsideTheContentAddressedSubtreeIsNotCached(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	rec := ask(t, engine, nethttp.MethodGet, "/favicon.ico")
	if rec.Code != nethttp.StatusOK {
		t.Fatalf("GET /favicon.ico answered %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != noCache {
		t.Fatalf("GET /favicon.ico carries Cache-Control %q, want %q", got, noCache)
	}
}

// TestAnUnknownPathFallsBackToTheEntryDocument checks that the root and a
// client-side route fall back to the entry document with no-cache.
func TestAnUnknownPathFallsBackToTheEntryDocument(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	for _, target := range []string{"/", "/a/client/route", "/a/deep/link/that/is/not/here"} {
		rec := ask(t, engine, nethttp.MethodGet, target)
		if rec.Code != nethttp.StatusOK {
			t.Fatalf("GET %s answered %d, want 200 (the entry document)", target, rec.Code)
		}
		if got := rec.Body.String(); got != entryDoc {
			t.Fatalf("GET %s answered %q, want the entry document", target, got)
		}
		if got := rec.Header().Get("Cache-Control"); got != noCache {
			t.Fatalf("GET %s carries Cache-Control %q, want %q", target, got, noCache)
		}
	}
}

// TestAMissUnderTheContentAddressedSubtreeDoesNotFallBack checks that a missing
// asset answers 404 rather than the entry document.
func TestAMissUnderTheContentAddressedSubtreeDoesNotFallBack(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	rec := ask(t, engine, nethttp.MethodGet, "/assets/missing.deadbeef.js")
	if rec.Code != nethttp.StatusNotFound {
		t.Fatalf("GET a missing asset answered %d, want 404 (no fallback)", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("GET a missing asset answered with media type %q, want a problem document", ct)
	}
	if body := rec.Body.String(); body == entryDoc {
		t.Fatalf("GET a missing asset answered the entry document; an asset miss must not fall back")
	}
}

// TestAMissingStaticResourceDoesNotFallBack checks that a missing extensioned
// path answers 404 rather than the entry document.
func TestAMissingStaticResourceDoesNotFallBack(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	for _, target := range []string{
		"/runtime-config.json",
		"/favicon-missing.ico",
		"/sub/missing.js",
		"/.well-known/appspecific.json",
	} {
		rec := ask(t, engine, nethttp.MethodGet, target)
		if rec.Code != nethttp.StatusNotFound {
			t.Fatalf("GET %s answered %d, want 404 (a missing static resource does not fall back)",
				target, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
			t.Fatalf("GET %s answered media type %q, want a problem document", target, ct)
		}
		if body := rec.Body.String(); body == entryDoc {
			t.Fatalf("GET %s answered the entry document; a missing static resource must not fall back",
				target)
		}
	}
}

// TestAMissingResourceUnderAReservedPrefixDoesNotFallBack checks that an
// extensionless resource under a reserved prefix answers 404.
func TestAMissingResourceUnderAReservedPrefixDoesNotFallBack(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	for _, target := range []string{
		"/.well-known/acme-challenge/sometoken",
		"/.well-known/apple-app-site-association",
	} {
		rec := ask(t, engine, nethttp.MethodGet, target)
		if rec.Code != nethttp.StatusNotFound {
			t.Fatalf("GET %s answered %d, want 404 (a resource under a reserved prefix does not fall back)",
				target, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
			t.Fatalf("GET %s answered media type %q, want a problem document", target, ct)
		}
		if body := rec.Body.String(); body == entryDoc {
			t.Fatalf("GET %s answered the entry document; a resource miss must not fall back", target)
		}
	}
}

// TestAConfiguredResourcePrefixDoesNotFallBack checks that a configured prefix
// answers 404 while a bare path outside it still falls back.
func TestAConfiguredResourcePrefixDoesNotFallBack(t *testing.T) {
	cfg := defaultConfig()
	cfg.ResourcePrefixes = []string{"CNAME", "runtime-config"}
	engine := testEngine(bundle(), cfg)

	for _, target := range []string{"/CNAME", "/runtime-config", "/CNAME/nested"} {
		rec := ask(t, engine, nethttp.MethodGet, target)
		if rec.Code != nethttp.StatusNotFound {
			t.Fatalf("GET %s answered %d, want 404 (a configured resource prefix does not fall back)",
				target, rec.Code)
		}
		if body := rec.Body.String(); body == entryDoc {
			t.Fatalf("GET %s answered the entry document; a resource miss must not fall back", target)
		}
	}

	rec := ask(t, engine, nethttp.MethodGet, "/favicon")
	if rec.Code != nethttp.StatusOK || rec.Body.String() != entryDoc {
		t.Fatalf("GET /favicon answered %d %q, want the entry document: an extensionless path "+
			"outside every resource prefix is a client-side route", rec.Code, rec.Body.String())
	}
}

// TestADirectoryIsTreatedAsAMissAndFallsBack checks that a directory without
// index.html falls back to the entry document as a miss.
func TestADirectoryIsTreatedAsAMissAndFallsBack(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	for _, target := range []string{"/sub", "/sub/"} {
		rec := ask(t, engine, nethttp.MethodGet, target)
		if rec.Code != nethttp.StatusOK {
			t.Fatalf("GET %s answered %d, want 200 (a directory without index.html is a miss)",
				target, rec.Code)
		}
		if got := rec.Body.String(); got != entryDoc {
			t.Fatalf("GET %s answered %q, want the entry document", target, got)
		}
	}
}

// TestADirectoryWithAnIndexHtmlIsAnsweredWithThatFile checks that a directory
// holding index.html is answered with that file and no-cache, for GET and HEAD,
// at the top level and nested.
func TestADirectoryWithAnIndexHtmlIsAnsweredWithThatFile(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	cases := []struct {
		target string
		body   string
	}{
		{"/replay/", replayDoc},
		{"/docs/guide/", guideDoc},
	}
	for _, tc := range cases {
		t.Run("GET "+tc.target, func(t *testing.T) {
			rec := ask(t, engine, nethttp.MethodGet, tc.target)
			if rec.Code != nethttp.StatusOK {
				t.Fatalf("GET %s answered %d, want 200 (the directory's index.html)", tc.target, rec.Code)
			}
			if got := rec.Body.String(); got != tc.body {
				t.Fatalf("GET %s answered %q, want %q", tc.target, got, tc.body)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
				t.Fatalf("GET %s carries Content-Type %q, want an HTML media type", tc.target, ct)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != noCache {
				t.Fatalf("GET %s carries Cache-Control %q, want %q", tc.target, cc, noCache)
			}
		})
		t.Run("HEAD "+tc.target, func(t *testing.T) {
			rec := ask(t, engine, nethttp.MethodHead, tc.target)
			if rec.Code != nethttp.StatusOK {
				t.Fatalf("HEAD %s answered %d, want 200", tc.target, rec.Code)
			}
			if rec.Body.Len() != 0 {
				t.Fatalf("HEAD %s answered a body of %d bytes, want none", tc.target, rec.Body.Len())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
				t.Fatalf("HEAD %s carries Content-Type %q, want an HTML media type", tc.target, ct)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != noCache {
				t.Fatalf("HEAD %s carries Cache-Control %q, want %q", tc.target, cc, noCache)
			}
			if got := rec.Header().Get("Content-Length"); got != strconv.Itoa(len(tc.body)) {
				t.Fatalf("HEAD %s carries Content-Length %q, want %d (the directory's index.html length)",
					tc.target, got, len(tc.body))
			}
		})
	}
}

// TestADirectoryIndexHtmlIsTypedAsHTMLDespiteABOM checks that an index.html
// starting with a UTF-8 BOM, which content sniffing reads as plain text, is
// still answered with an HTML media type because the file name decides it.
func TestADirectoryIndexHtmlIsTypedAsHTMLDespiteABOM(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	rec := ask(t, engine, nethttp.MethodGet, "/bom/")
	if rec.Code != nethttp.StatusOK {
		t.Fatalf("GET /bom/ answered %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != bomDoc {
		t.Fatalf("GET /bom/ answered %q, want the directory's index.html", got)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("GET /bom/ carries Content-Type %q, want an HTML media type", ct)
	}
}

// TestADirectoryWithAnIndexHtmlRedirectsTheUnslashedPath checks that the unslashed
// form of a directory holding index.html answers 301 to the slashed path.
func TestADirectoryWithAnIndexHtmlRedirectsTheUnslashedPath(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	cases := []struct {
		name     string
		method   string
		target   string
		location string
	}{
		{"GET", nethttp.MethodGet, "/replay", "/replay/"},
		{"HEAD", nethttp.MethodHead, "/replay", "/replay/"},
		{"query kept", nethttp.MethodGet, "/replay?tab=2", "/replay/?tab=2"},
		{"folded traversal", nethttp.MethodGet, "/x/../replay", "/replay/"},
		{"escaped name", nethttp.MethodGet, "/my%20docs", "/my%20docs/"},
		{"encoded slash", nethttp.MethodGet, "/replay%2F", "/replay/"},
		{"nested directory", nethttp.MethodGet, "/docs/guide", "/docs/guide/"},
	}
	for _, tc := range cases {
		t.Run(tc.name+" "+tc.target, func(t *testing.T) {
			rec := ask(t, engine, tc.method, tc.target)
			if rec.Code != nethttp.StatusMovedPermanently {
				t.Fatalf("%s %s answered %d, want 301", tc.method, tc.target, rec.Code)
			}
			if got := rec.Header().Get("Location"); got != tc.location {
				t.Fatalf("%s %s carries Location %q, want %q", tc.method, tc.target, got, tc.location)
			}
			if got := rec.Header().Get("Cache-Control"); got != noCache {
				t.Fatalf("%s %s carries Cache-Control %q, want %q", tc.method, tc.target, got, noCache)
			}
			if tc.method == nethttp.MethodHead && rec.Body.Len() != 0 {
				t.Fatalf("HEAD %s answered a body of %d bytes, want none", tc.target, rec.Body.Len())
			}
		})
	}
}

// TestADirectoryWithoutAnIndexHtmlFallsBackWithoutRedirecting checks that a
// directory with no index.html keeps answering as a miss: the entry document
// for an extensionless path, 404 for the asset subtree and a dotted directory.
func TestADirectoryWithoutAnIndexHtmlFallsBackWithoutRedirecting(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	for _, target := range []string{"/sub", "/sub/", "/a/client/route"} {
		rec := ask(t, engine, nethttp.MethodGet, target)
		if rec.Code != nethttp.StatusOK || rec.Body.String() != entryDoc {
			t.Fatalf("GET %s answered %d %q, want 200 with the entry document",
				target, rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != noCache {
			t.Fatalf("GET %s carries Cache-Control %q, want %q", target, cc, noCache)
		}
		if loc := rec.Header().Get("Location"); loc != "" {
			t.Fatalf("GET %s carries Location %q, want none: a directory without index.html does not redirect",
				target, loc)
		}
	}

	for _, target := range []string{"/assets", "/assets/", "/v1.2", "/v1.2/"} {
		rec := ask(t, engine, nethttp.MethodGet, target)
		if rec.Code != nethttp.StatusNotFound {
			t.Fatalf("GET %s answered %d, want 404", target, rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "" {
			t.Fatalf("GET %s carries Location %q, want none: a directory without index.html does not redirect",
				target, loc)
		}
	}
}

// TestADirectoryEntryIgnoresThePrefixItSitsUnder checks that a directory holding
// index.html is answered no-cache even under asset-prefix or a resource prefix,
// and that its unslashed form still redirects there.
func TestADirectoryEntryIgnoresThePrefixItSitsUnder(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	for _, tc := range []struct {
		target string
		body   string
	}{
		{"/assets/gallery/", galleryDoc},
		{"/.well-known/app/", wellKnownDoc},
	} {
		t.Run("GET "+tc.target, func(t *testing.T) {
			rec := ask(t, engine, nethttp.MethodGet, tc.target)
			if rec.Code != nethttp.StatusOK || rec.Body.String() != tc.body {
				t.Fatalf("GET %s answered %d %q, want 200 with the directory's index.html",
					tc.target, rec.Code, rec.Body.String())
			}
			if cc := rec.Header().Get("Cache-Control"); cc != noCache {
				t.Fatalf("GET %s carries Cache-Control %q, want %q, not the long lifetime",
					tc.target, cc, noCache)
			}
		})
	}

	for _, tc := range []struct {
		target   string
		location string
	}{
		{"/assets/gallery", "/assets/gallery/"},
		{"/.well-known/app", "/.well-known/app/"},
	} {
		t.Run("GET "+tc.target, func(t *testing.T) {
			rec := ask(t, engine, nethttp.MethodGet, tc.target)
			if rec.Code != nethttp.StatusMovedPermanently {
				t.Fatalf("GET %s answered %d, want 301", tc.target, rec.Code)
			}
			if got := rec.Header().Get("Location"); got != tc.location {
				t.Fatalf("GET %s carries Location %q, want %q", tc.target, got, tc.location)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != noCache {
				t.Fatalf("GET %s carries Cache-Control %q, want %q", tc.target, cc, noCache)
			}
		})
	}
}

// TestADirectoryEntryDoesNotEnableLongestPrefixFallback checks that a path below
// a directory with its own index.html keeps the root fallback or 404 and the root
// itself still answers the entry document.
func TestADirectoryEntryDoesNotEnableLongestPrefixFallback(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	for _, target := range []string{"/replay/unknown", "/"} {
		rec := ask(t, engine, nethttp.MethodGet, target)
		if rec.Code != nethttp.StatusOK || rec.Body.String() != entryDoc {
			t.Fatalf("GET %s answered %d %q, want 200 with the root entry document",
				target, rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != noCache {
			t.Fatalf("GET %s carries Cache-Control %q, want %q", target, cc, noCache)
		}
	}

	rec := ask(t, engine, nethttp.MethodGet, "/replay/missing.js")
	if rec.Code != nethttp.StatusNotFound {
		t.Fatalf("GET /replay/missing.js answered %d, want 404 (no longest-prefix fallback)", rec.Code)
	}
	if body := rec.Body.String(); body == replayDoc {
		t.Fatalf("GET /replay/missing.js answered replay/index.html; a missing static resource must not fall back")
	}
}

// TestADirectoryEntryFallsBackWhenTheIndexIsNotAFile checks that a directory
// whose index.html is itself a directory is treated as a miss.
func TestADirectoryEntryFallsBackWhenTheIndexIsNotAFile(t *testing.T) {
	b := bundle()
	b["collide/index.html/placeholder"] = &fstest.MapFile{Data: []byte("x")}
	engine := testEngine(b, defaultConfig())

	for _, target := range []string{"/collide", "/collide/"} {
		rec := ask(t, engine, nethttp.MethodGet, target)
		if rec.Code != nethttp.StatusOK || rec.Body.String() != entryDoc {
			t.Fatalf("GET %s answered %d %q, want 200 with the entry document",
				target, rec.Code, rec.Body.String())
		}
		if loc := rec.Header().Get("Location"); loc != "" {
			t.Fatalf("GET %s carries Location %q, want none", target, loc)
		}
	}
}

// TestADirectoryEntryReadFailureAnswers500 checks that a non-absence read failure
// of a directory's index.html answers 500 and names that file.
func TestADirectoryEntryReadFailureAnswers500(t *testing.T) {
	engine := testEngine(failingIndexFS{inner: bundle()}, defaultConfig())

	for _, target := range []string{"/replay", "/replay/"} {
		rec := ask(t, engine, nethttp.MethodGet, target)
		if rec.Code != nethttp.StatusInternalServerError {
			t.Fatalf("GET %s answered %d, want 500", target, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
			t.Fatalf("GET %s answered media type %q, want a problem document", target, ct)
		}
		if body := rec.Body.String(); !strings.Contains(body, "replay/index.html") {
			t.Fatalf("GET %s answered %q, want the detail to name replay/index.html", target, body)
		}
	}
}

// TestADirectoryEntryStatFailureAnswers500 checks that a failure to stat a
// directory's index.html answers 500 and names that file.
func TestADirectoryEntryStatFailureAnswers500(t *testing.T) {
	engine := testEngine(statFailingIndexFS{inner: bundle()}, defaultConfig())

	rec := ask(t, engine, nethttp.MethodGet, "/replay/")
	if rec.Code != nethttp.StatusInternalServerError {
		t.Fatalf("GET /replay/ answered %d, want 500", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("GET /replay/ answered media type %q, want a problem document", ct)
	}
	if body := rec.Body.String(); !strings.Contains(body, "replay/index.html") {
		t.Fatalf("GET /replay/ answered %q, want the detail to name replay/index.html", body)
	}
}

// TestADirectoryEntryRefusesDoubleSlashWithoutRedirect checks that a request
// path beginning with two slashes is still refused and carries no Location that
// begins with two slashes.
func TestADirectoryEntryRefusesDoubleSlashWithoutRedirect(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	for _, target := range []string{"//replay", "//replay/", "//evil.example"} {
		rec := ask(t, engine, nethttp.MethodGet, target)
		if rec.Code != nethttp.StatusNotFound {
			t.Fatalf("GET %s answered %d, want 404", target, rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "" {
			t.Fatalf("GET %s carries Location %q, want none", target, loc)
		}
	}
}

// TestHeadAnswersTheHeadersAndNoBody checks that HEAD answers the headers with no
// body for a file and for the fallback.
func TestHeadAnswersTheHeadersAndNoBody(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	t.Run("a file under the content-addressed subtree", func(t *testing.T) {
		rec := ask(t, engine, nethttp.MethodHead, "/"+assetName)
		if rec.Code != nethttp.StatusOK {
			t.Fatalf("HEAD /%s answered %d, want 200", assetName, rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("HEAD /%s answered a body of %d bytes, want none", assetName, rec.Body.Len())
		}
		if got := rec.Header().Get("Cache-Control"); got != longCache {
			t.Fatalf("HEAD /%s carries Cache-Control %q, want %q", assetName, got, longCache)
		}
	})

	t.Run("the entry document through the fallback", func(t *testing.T) {
		rec := ask(t, engine, nethttp.MethodHead, "/a/client/route")
		if rec.Code != nethttp.StatusOK {
			t.Fatalf("HEAD a client route answered %d, want 200", rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("HEAD a client route answered a body of %d bytes, want none", rec.Body.Len())
		}
		if ct := rec.Header().Get("Content-Type"); ct == "" {
			t.Fatalf("HEAD a client route carries no Content-Type, want the entry document's")
		}
	})
}

// TestAnEmptyBundleAnswers404AndNotAFailure checks that an empty bundle answers
// 404 rather than failing.
func TestAnEmptyBundleAnswers404AndNotAFailure(t *testing.T) {
	engine := testEngine(fstest.MapFS{}, defaultConfig())

	for _, target := range []string{"/", "/a/client/route", "/assets/app.js"} {
		rec := ask(t, engine, nethttp.MethodGet, target)
		if rec.Code != nethttp.StatusNotFound {
			t.Fatalf("GET %s against an empty bundle answered %d, want 404", target, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
			t.Fatalf("GET %s against an empty bundle answered media type %q, want a problem document",
				target, ct)
		}
	}
}

// TestAPathThatIsNotAValidBundlePathIsRefused checks that a traversal is refused.
func TestAPathThatIsNotAValidBundlePathIsRefused(t *testing.T) {
	engine := testEngine(bundle(), defaultConfig())

	rec := ask(t, engine, nethttp.MethodGet, "/../index.html")
	if rec.Code != nethttp.StatusNotFound {
		t.Fatalf("GET /../index.html answered %d, want 404", rec.Code)
	}
}

// TestAPathContainingNULIsRefused checks that a request path whose lookup key
// contains a NUL byte answers 404 with no error recorded, from a directory
// bundle and from an in-memory one alike.
func TestAPathContainingNULIsRefused(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, entryDocument), []byte(entryDoc), 0o600); err != nil {
		t.Fatalf("writing %s: %v", entryDocument, err)
	}
	for name, fsys := range map[string]fs.FS{
		"a directory bundle":  os.DirFS(dir),
		"an in-memory bundle": bundle(),
	} {
		for _, target := range []string{"/replay%00", "/replay/%00"} {
			t.Run(name+" "+target, func(t *testing.T) {
				rec, recorded := askWithErrors(t, fsys, target)
				if rec.Code != nethttp.StatusNotFound {
					t.Fatalf("GET %s answered %d, want 404", target, rec.Code)
				}
				if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
					t.Fatalf("GET %s answered media type %q, want a problem document", target, ct)
				}
				if body := rec.Body.String(); body == entryDoc {
					t.Fatalf("GET %s answered the entry document; a NUL path must be refused", target)
				}
				if len(recorded) != 0 {
					t.Fatalf("GET %s recorded errors %v, want none", target, recorded)
				}
			})
		}
	}
}

func askWithErrors(t *testing.T, fsys fs.FS, target string) (*httptest.ResponseRecorder, []error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	var recorded []error
	engine.Use(func(c *gin.Context) {
		c.Next()
		for _, entry := range c.Errors {
			recorded = append(recorded, entry.Err)
		}
	})
	h := newHandler(fsys, defaultConfig())
	engine.Handle(nethttp.MethodGet, wildcardRoute, h.handle)
	req := httptest.NewRequest(nethttp.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec, recorded
}

// TestAReadFailureOtherThanAbsenceAnswers500 checks that a non-absence read
// failure answers 500.
func TestAReadFailureOtherThanAbsenceAnswers500(t *testing.T) {
	engine := testEngine(failingFS{}, defaultConfig())

	rec := ask(t, engine, nethttp.MethodGet, "/anything")
	if rec.Code != nethttp.StatusInternalServerError {
		t.Fatalf("GET a path whose read failed answered %d, want 500", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("the 500 answered media type %q, want a problem document", ct)
	}
}

// TestTheSameBundleFromDiskAnswersTheSame checks the seekable os.DirFS branch.
func TestTheSameBundleFromDiskAnswersTheSame(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{
		entryDocument: entryDoc,
		assetName:     "console.log(1)",
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatalf("creating %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatalf("writing %s: %v", path, err)
		}
	}
	engine := testEngine(os.DirFS(dir), defaultConfig())

	rec := ask(t, engine, nethttp.MethodGet, "/"+assetName)
	if rec.Code != nethttp.StatusOK || rec.Body.String() != "console.log(1)" {
		t.Fatalf("GET /%s from disk answered %d %q, want 200 with the file's bytes",
			assetName, rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != longCache {
		t.Fatalf("GET /%s from disk carries Cache-Control %q, want %q", assetName, got, longCache)
	}

	rec = ask(t, engine, nethttp.MethodGet, "/a/client/route")
	if rec.Code != nethttp.StatusOK || rec.Body.String() != entryDoc {
		t.Fatalf("GET a client route from disk answered %d %q, want 200 with the entry document",
			rec.Code, rec.Body.String())
	}
}

// TestAnUnseekableBundleIsReadWhole checks the read-it-whole branch of contents.
func TestAnUnseekableBundleIsReadWhole(t *testing.T) {
	engine := testEngine(plainFS{bundle()}, defaultConfig())

	rec := ask(t, engine, nethttp.MethodGet, "/"+assetName)
	if rec.Code != nethttp.StatusOK {
		t.Fatalf("GET /%s from an unseekable bundle answered %d, want 200", assetName, rec.Code)
	}
	if got := rec.Body.String(); got != "console.log(1)" {
		t.Fatalf("GET /%s from an unseekable bundle answered %q, want the file's bytes", assetName, got)
	}
	if got := rec.Header().Get("Cache-Control"); got != longCache {
		t.Fatalf("GET /%s from an unseekable bundle carries Cache-Control %q, want %q",
			assetName, got, longCache)
	}
}

// TestLookupKeyFoldsAndNeverClimbsAboveTheRoot checks lookupKey's cleaning of the
// catch-all value.
func TestLookupKeyFoldsAndNeverClimbsAboveTheRoot(t *testing.T) {
	cases := map[string]string{
		"/":                 ".",
		"":                  ".",
		"/index.html":       "index.html",
		"/a/b/c.js":         "a/b/c.js",
		"/a/./b":            "a/b",
		"/a/../b":           "b",
		"/../../etc/passwd": "../../etc/passwd",
	}
	for param, want := range cases {
		if got := lookupKey(param); got != want {
			t.Errorf("lookupKey(%q) = %q, want %q", param, got, want)
		}
	}
}

type failingFS struct{}

func (failingFS) Open(string) (fs.File, error) { return nil, errBoom }

var errBoom = errors.New("boom")

type failingIndexFS struct{ inner fs.FS }

func (f failingIndexFS) Open(name string) (fs.File, error) {
	if name == "replay/index.html" {
		return nil, errBoom
	}
	return f.inner.Open(name)
}

type statFailingIndexFS struct{ inner fs.FS }

func (f statFailingIndexFS) Open(name string) (fs.File, error) {
	file, err := f.inner.Open(name)
	if err != nil {
		return nil, err
	}
	if name == "replay/index.html" {
		return statFailingFile{File: file}, nil
	}
	return file, nil
}

type statFailingFile struct{ fs.File }

func (statFailingFile) Stat() (fs.FileInfo, error) { return nil, errBoom }

type plainFS struct{ inner fs.FS }

func (p plainFS) Open(name string) (fs.File, error) {
	file, err := p.inner.Open(name)
	if err != nil {
		return nil, err
	}
	return plainFile{File: file}, nil
}

type plainFile struct{ fs.File }
