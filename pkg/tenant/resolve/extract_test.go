package resolve

import (
	"errors"
	nethttp "net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/tenant"
)

func request(t *testing.T, target, host string, header map[string]string) *nethttp.Request {
	t.Helper()
	r := httptest.NewRequest(nethttp.MethodGet, target, nil)
	if host != "" {
		r.Host = host
	}
	for k, v := range header {
		r.Header.Set(k, v)
	}
	return r
}

// TestHeaderExtractor checks that the header extractor reads a tenant from a named
// header.
func TestHeaderExtractor(t *testing.T) {
	e := headerExtractor{name: "X-Tenant"}
	for _, tc := range []struct {
		what   string
		value  string
		want   string
		wantOK bool
	}{
		{"a plain value", "acme", "acme", true},
		{"surrounding space", "  acme  ", "acme", true},
		{"empty", "", "", false},
		{"blanks alone", "   ", "", false},
	} {
		t.Run(tc.what, func(t *testing.T) {
			h := map[string]string{}
			if tc.value != "" {
				h["X-Tenant"] = tc.value
			}
			got, ok := e.Extract(request(t, "/", "api.example.com", h))
			if got != tc.want || ok != tc.wantOK {
				t.Fatalf("got (%q, %v), want (%q, %v)", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

// TestSubdomainExtractor checks that the subdomain extractor reads a tenant from the
// host.
func TestSubdomainExtractor(t *testing.T) {
	for _, tc := range []struct {
		what  string
		host  string
		index int
		want  string
	}{
		{"the leading label", "acme.example.com", 0, "acme"},
		{"a middle label", "acme.example.com", 1, "example"},
		{"a port is not a label", "acme.example.com:8443", 0, "acme"},
		{"a host is read in lower case", "ACME.Example.com", 0, "acme"},
		{"out of range", "acme.example.com", 7, ""},
	} {
		t.Run(tc.what, func(t *testing.T) {
			got, ok := subdomainExtractor{index: tc.index}.
				Extract(request(t, "/", tc.host, nil))
			if tc.want == "" {
				if ok {
					t.Fatalf("got (%q, true), want no name", got)
				}
				return
			}
			if got != tc.want || !ok {
				t.Fatalf("got (%q, %v), want %q", got, ok, tc.want)
			}
		})
	}
}

// TestPathExtractor checks that the path extractor reads a tenant from the path
// segment.
func TestPathExtractor(t *testing.T) {
	for _, tc := range []struct {
		what  string
		path  string
		index int
		want  string
	}{
		{"the leading segment", "/acme/orders", 0, "acme"},
		{"a later segment", "/acme/orders", 1, "orders"},
		{"a trailing slash is not a segment", "/acme/orders/", 1, "orders"},
		{"out of range", "/acme", 3, ""},
		{"the root", "/", 0, ""},
	} {
		t.Run(tc.what, func(t *testing.T) {
			got, ok := pathExtractor{index: tc.index}.
				Extract(request(t, tc.path, "api.example.com", nil))
			if tc.want == "" {
				if ok {
					t.Fatalf("got (%q, true), want no name", got)
				}
				return
			}
			if got != tc.want || !ok {
				t.Fatalf("got (%q, %v), want %q", got, ok, tc.want)
			}
		})
	}
}

type stub struct{ name string }

func (s stub) Extract(*nethttp.Request) (string, bool) { return s.name, s.name != "" }

var _ tenant.Extractor = stub{}

// TestRegisterOutsideTheWindowPanics checks that registration outside the
// window panics with the fixing action in the message.
func TestRegisterOutsideTheWindowPanics(t *testing.T) {
	text := wantPanicMessage(t, func() {
		newResolver(settings{}, nil).Register("late", stub{})
	})
	for _, want := range []struct{ fragment, why string }{
		{"Migrate callback", "where the window that accepts registrations opens"},
		{"Start callback", "where it closes"},
		{"Init callback", "the fixing action the message names"},
	} {
		if !strings.Contains(text, want.fragment) {
			t.Fatalf("the panic text does not name %s (%q): %s", want.why, want.fragment, text)
		}
	}
}

func wantPanicMessage(t *testing.T, f func()) string {
	t.Helper()
	var text string
	func() {
		defer func() {
			raised := recover()
			if raised == nil {
				t.Fatal("the call did not panic")
			}
			s, ok := raised.(string)
			if !ok {
				t.Fatalf("the panic carried %T, want a message string", raised)
			}
			text = s
		}()
		f()
	}()
	return text
}

// TestSealRefusesADuplicateName checks that sealing refuses a duplicate name.
func TestSealRefusesADuplicateName(t *testing.T) {
	r := newResolver(settings{extractor: "header"}, nil)
	r.open()
	r.Register("header", stub{name: "acme"})
	r.Register("header", headerExtractor{name: "X-Tenant"})

	if err := r.seal(); err == nil {
		t.Fatal("a duplicate registration was accepted")
	}
}

// TestSealRefusesANameCarryingAnyBlank checks that a blank is any character
// Unicode counts as space.
func TestSealRefusesANameCarryingAnyBlank(t *testing.T) {
	for _, name := range []string{"a b", "a\tb", "a\nb", "a\rb", "a\vb", "a\fb", "a\u00a0b", "a\u2028b", "\u3000"} {
		t.Run(strconv.Quote(name), func(t *testing.T) {
			r := newResolver(settings{extractor: HeaderExtractor}, nil)
			r.open()
			r.Register(HeaderExtractor, headerExtractor{name: "X-Tenant"})
			r.Register(name, stub{name: "acme"})
			if err := r.seal(); !errors.Is(err, tenant.ErrInvalidExtractor) {
				t.Fatalf("registering %q gave %v at seal, want ErrInvalidExtractor", name, err)
			}
		})
	}
}

// TestSealRefusesAnUnregisteredSelection checks that sealing refuses an unregistered
// selection.
func TestSealRefusesAnUnregisteredSelection(t *testing.T) {
	r := newResolver(settings{extractor: "subdomain"}, nil)
	r.open()
	r.Register(HeaderExtractor, headerExtractor{name: "X-Tenant"})

	err := r.seal()
	if err == nil {
		t.Fatal("selecting an extractor that was never registered was accepted")
	}
	if !errors.Is(err, tenant.ErrNoExtractor) {
		t.Fatalf("got %v, want ErrNoExtractor", err)
	}
}

// TestSealRefusesANilImplementation checks that sealing refuses a nil implementation.
func TestSealRefusesANilImplementation(t *testing.T) {
	r := newResolver(settings{extractor: "custom"}, nil)
	r.open()
	r.Register("custom", nil)

	if err := r.seal(); err == nil {
		t.Fatal("a nil implementation was accepted")
	}
}

// TestSealSelectsTheConfiguredExtractor checks that sealing selects the configured
// extractor.
func TestSealSelectsTheConfiguredExtractor(t *testing.T) {
	r := newResolver(settings{extractor: HeaderExtractor}, nil)
	r.open()
	r.Register(HeaderExtractor, headerExtractor{name: "X-Tenant"})
	r.Register(PathExtractor, pathExtractor{index: 0})

	if err := r.seal(); err != nil {
		t.Fatalf("sealing: %v", err)
	}
	if _, ok := r.selected.(headerExtractor); !ok {
		t.Fatalf("selected %T, want the configured one", r.selected)
	}
}

// placeSurface is the part of a request a Place must change only on success.
type placeSurface struct {
	header     nethttp.Header
	host       string
	path       string
	rawPath    string
	rawQuery   string
	requestURI string
}

func surfaceOf(r *nethttp.Request) placeSurface {
	return placeSurface{
		header:     r.Header.Clone(),
		host:       r.Host,
		path:       r.URL.Path,
		rawPath:    r.URL.RawPath,
		rawQuery:   r.URL.RawQuery,
		requestURI: r.RequestURI,
	}
}

// TestPlaceRoundTripsThroughExtract checks that each built-in extraction reads back the name its
// Place wrote, with and without a value the request carried before.
func TestPlaceRoundTripsThroughExtract(t *testing.T) {
	for _, tc := range []struct {
		what      string
		extractor tenant.Placer
		extract   tenant.Extractor
		request   func(t *testing.T) *nethttp.Request
	}{
		{
			what:      "header with no prior value",
			extractor: headerExtractor{name: "X-Tenant"},
			extract:   headerExtractor{name: "X-Tenant"},
			request:   func(t *testing.T) *nethttp.Request { return request(t, "/", "api.example.com", nil) },
		},
		{
			what:      "header with a prior value",
			extractor: headerExtractor{name: "X-Tenant"},
			extract:   headerExtractor{name: "X-Tenant"},
			request: func(t *testing.T) *nethttp.Request {
				return request(t, "/", "api.example.com", map[string]string{"X-Tenant": "old"})
			},
		},
		{
			what:      "subdomain with no prior value",
			extractor: subdomainExtractor{index: 0},
			extract:   subdomainExtractor{index: 0},
			request:   func(t *testing.T) *nethttp.Request { return request(t, "/", "api.example.com", nil) },
		},
		{
			what:      "subdomain with a prior value",
			extractor: subdomainExtractor{index: 0},
			extract:   subdomainExtractor{index: 0},
			request:   func(t *testing.T) *nethttp.Request { return request(t, "/", "old.example.com", nil) },
		},
		{
			what:      "a later subdomain label",
			extractor: subdomainExtractor{index: 1},
			extract:   subdomainExtractor{index: 1},
			request:   func(t *testing.T) *nethttp.Request { return request(t, "/", "old.example.com", nil) },
		},
		{
			what:      "path with no prior value",
			extractor: pathExtractor{index: 0},
			extract:   pathExtractor{index: 0},
			request:   func(t *testing.T) *nethttp.Request { return request(t, "/orders/1", "api.example.com", nil) },
		},
		{
			what:      "path with a prior value",
			extractor: pathExtractor{index: 0},
			extract:   pathExtractor{index: 0},
			request:   func(t *testing.T) *nethttp.Request { return request(t, "/old/orders", "api.example.com", nil) },
		},
		{
			what:      "a later path segment",
			extractor: pathExtractor{index: 1},
			extract:   pathExtractor{index: 1},
			request: func(t *testing.T) *nethttp.Request {
				return request(t, "/v1/legacy/orders", "api.example.com", nil)
			},
		},
	} {
		t.Run(tc.what, func(t *testing.T) {
			r := tc.request(t)
			if err := tc.extractor.Place(r, "acme"); err != nil {
				t.Fatalf("Place: %v", err)
			}
			got, ok := tc.extract.Extract(r)
			if !ok || got != "acme" {
				t.Fatalf("Extract after Place gave (%q, %v), want (%q, true)", got, ok, "acme")
			}
		})
	}
}

// TestPlaceHeaderKeepsOneValue checks that Place writes the name as the header's only value.
func TestPlaceHeaderKeepsOneValue(t *testing.T) {
	r := request(t, "/", "api.example.com", nil)
	r.Header.Add("X-Tenant", "one")
	r.Header.Add("X-Tenant", "two")
	if err := (headerExtractor{name: "X-Tenant"}).Place(r, "acme"); err != nil {
		t.Fatalf("Place: %v", err)
	}
	if got := r.Header.Values("X-Tenant"); len(got) != 1 || got[0] != "acme" {
		t.Fatalf("the header carries %q, want one value %q", got, "acme")
	}
}

// TestPlaceHeaderOnANilHeaderMap checks that a request whose Header map is nil is written
// rather than panicking.
func TestPlaceHeaderOnANilHeaderMap(t *testing.T) {
	r := request(t, "/", "api.example.com", nil)
	r.Header = nil
	e := headerExtractor{name: "X-Tenant"}
	if err := e.Place(r, "acme"); err != nil {
		t.Fatalf("Place on a nil Header map: %v", err)
	}
	if got, ok := e.Extract(r); !ok || got != "acme" {
		t.Fatalf("Extract gave (%q, %v), want (%q, true)", got, ok, "acme")
	}
}

// TestPlaceSubdomainLowersTheName checks that the label Place writes is lower case, because the
// extraction reads hosts that way.
func TestPlaceSubdomainLowersTheName(t *testing.T) {
	r := request(t, "/", "api.example.com", nil)
	if err := (subdomainExtractor{index: 0}).Place(r, "ACME"); err != nil {
		t.Fatalf("Place: %v", err)
	}
	if r.Host != "acme.example.com" {
		t.Fatalf("Host is %q, want %q", r.Host, "acme.example.com")
	}
	if got, ok := (subdomainExtractor{index: 0}).Extract(r); !ok || got != "acme" {
		t.Fatalf("Extract gave (%q, %v), want (%q, true)", got, ok, "acme")
	}
}

// TestPlaceSubdomainKeepsThePort checks that Place replaces the label and leaves the port in
// place.
func TestPlaceSubdomainKeepsThePort(t *testing.T) {
	r := request(t, "/", "api.example.com:8443", nil)
	if err := (subdomainExtractor{index: 0}).Place(r, "acme"); err != nil {
		t.Fatalf("Place: %v", err)
	}
	if r.Host != "acme.example.com:8443" {
		t.Fatalf("Host is %q, want %q", r.Host, "acme.example.com:8443")
	}
}

// TestPlacePathEscapesTheName checks that a name needing escaping is written escaped in the raw
// path and reads back equal through Extract.
func TestPlacePathEscapesTheName(t *testing.T) {
	r := request(t, "/legacy/orders/1", "api.example.com", nil)
	if err := (pathExtractor{index: 0}).Place(r, "a,b"); err != nil {
		t.Fatalf("Place: %v", err)
	}
	if got, want := r.URL.Path, "/a,b/orders/1"; got != want {
		t.Fatalf("URL.Path is %q, want %q", got, want)
	}
	if got, want := r.URL.EscapedPath(), "/a%2Cb/orders/1"; got != want {
		t.Fatalf("the escaped path is %q, want %q", got, want)
	}
	if got, ok := (pathExtractor{index: 0}).Extract(r); !ok || got != "a,b" {
		t.Fatalf("Extract gave (%q, %v), want (%q, true)", got, ok, "a,b")
	}
}

// TestPlacePathKeepsOtherSegmentsEscaped checks that Place rewrites only the target segment of an
// escaped path and leaves the other segments' escapes in place.
func TestPlacePathKeepsOtherSegmentsEscaped(t *testing.T) {
	r := request(t, "http://api.example.com/t/a%2Fb/ops", "", nil)
	if err := (pathExtractor{index: 0}).Place(r, "acme"); err != nil {
		t.Fatalf("Place: %v", err)
	}
	if got, want := r.URL.EscapedPath(), "/acme/a%2Fb/ops"; got != want {
		t.Fatalf("the escaped path is %q, want %q", got, want)
	}
	if got, ok := (pathExtractor{index: 0}).Extract(r); !ok || got != "acme" {
		t.Fatalf("Extract gave (%q, %v), want (%q, true)", got, ok, "acme")
	}
}

// TestPlacePathIgnoresAStaleRawPath checks that Place derives the escaped path from the request's
// path rather than trusting a RawPath that no longer encodes it.
func TestPlacePathIgnoresAStaleRawPath(t *testing.T) {
	r := request(t, "http://api.example.com/t/a%2Fb/ops", "", nil)
	if got, want := r.URL.RawPath, "/t/a%2Fb/ops"; got != want {
		t.Fatalf("the request's RawPath is %q, want %q", got, want)
	}
	r.URL.Path = "/t/x/ops"
	if err := (pathExtractor{index: 0}).Place(r, "acme"); err != nil {
		t.Fatalf("Place: %v", err)
	}
	if got, want := r.URL.Path, "/acme/x/ops"; got != want {
		t.Fatalf("URL.Path is %q, want %q", got, want)
	}
	if got, ok := (pathExtractor{index: 0}).Extract(r); !ok || got != "acme" {
		t.Fatalf("Extract gave (%q, %v), want (%q, true)", got, ok, "acme")
	}
}

// TestPlacePathCountsSegmentsLikeExtract checks that the path index counts the escaped path's
// segments after the leading and trailing slashes are trimmed, the way Extract reads them, so
// that placing the leading segment of "//t/ops//" at index 0 writes "//acme/ops//".
func TestPlacePathCountsSegmentsLikeExtract(t *testing.T) {
	r := request(t, "http://api.example.com//t/ops//", "", nil)
	if got, want := r.URL.EscapedPath(), "//t/ops//"; got != want {
		t.Fatalf("the request's escaped path is %q, want %q", got, want)
	}
	if err := (pathExtractor{index: 0}).Place(r, "acme"); err != nil {
		t.Fatalf("Place: %v", err)
	}
	if got, want := r.URL.EscapedPath(), "//acme/ops//"; got != want {
		t.Fatalf("the escaped path is %q, want %q", got, want)
	}
	if got, ok := (pathExtractor{index: 0}).Extract(r); !ok || got != "acme" {
		t.Fatalf("Extract gave (%q, %v), want (%q, true)", got, ok, "acme")
	}
}

// TestReplaceEscapedSegment checks that the rewrite keeps the slash structure and every segment
// other than the target byte for byte.
func TestReplaceEscapedSegment(t *testing.T) {
	for _, tc := range []struct {
		what    string
		escaped string
		index   int
		want    string
	}{
		{"an escaped segment is kept", "/t/a%2Fb/ops", 0, "/acme/a%2Fb/ops"},
		{"leading and trailing slashes are kept", "//t/ops//", 0, "//acme/ops//"},
		{"a later segment after the leading slashes", "//t/ops//", 1, "//t/acme//"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			got, _, ok := replaceEscapedSegment(tc.escaped, tc.index, "acme")
			if !ok {
				t.Fatalf("index %d of %q was reported out of range", tc.index, tc.escaped)
			}
			if got != tc.want {
				t.Fatalf("the rewritten path is %q, want %q", got, tc.want)
			}
		})
	}
}

// assertPlaceRefused checks that Place failed with ErrNotAddressable naming every fragment and left
// the request as it was.
func assertPlaceRefused(
	t *testing.T, r *nethttp.Request, extractor tenant.Placer, name string,
	fragments []string,
) {
	t.Helper()
	before := surfaceOf(r)
	err := extractor.Place(r, name)
	if !errors.Is(err, tenant.ErrNotAddressable) {
		t.Fatalf("got %v, want ErrNotAddressable", err)
	}
	for _, fragment := range fragments {
		if !strings.Contains(err.Error(), fragment) {
			t.Fatalf("the error text %q does not name %q", err, fragment)
		}
	}
	if after := surfaceOf(r); !reflect.DeepEqual(before, after) {
		t.Fatalf("the failed Place changed the request:\nbefore %+v\nafter  %+v", before, after)
	}
}

// TestPlaceRefusesAnInvalidName checks that an empty, blank-bearing, control-bearing or
// dot-segment name is ErrNotAddressable for every built-in extractor.
func TestPlaceRefusesAnInvalidName(t *testing.T) {
	extractions := []struct {
		extraction string
		extractor  tenant.Placer
		request    func(t *testing.T) *nethttp.Request
	}{
		{"header", headerExtractor{name: "X-Tenant"}, func(t *testing.T) *nethttp.Request {
			return request(t, "/legacy/orders", "api.example.com", map[string]string{"X-Tenant": "keep"})
		}},
		{"subdomain", subdomainExtractor{index: 0}, func(t *testing.T) *nethttp.Request {
			return request(t, "/legacy/orders", "old.example.com", nil)
		}},
		{"path", pathExtractor{index: 0}, func(t *testing.T) *nethttp.Request {
			return request(t, "/legacy/orders", "api.example.com", nil)
		}},
	}
	for _, e := range extractions {
		for _, tc := range []struct {
			what   string
			name   string
			reason string
		}{
			{"empty", "", "empty"},
			{"a blank", "a b", "blank"},
			{"a control character", "a\x00b", "control"},
			{"a dot segment", ".", "dot segment"},
			{"two dot segments", "..", "dot segment"},
		} {
			t.Run(e.extraction+"/"+tc.what, func(t *testing.T) {
				assertPlaceRefused(t, e.request(t), e.extractor, tc.name,
					[]string{e.extraction, tc.reason})
			})
		}
	}
}

// TestPlaceRefusesANameItsExtractorDoesNotReadBack checks that a name the extractor would read
// differently is ErrNotAddressable.
func TestPlaceRefusesANameItsExtractorDoesNotReadBack(t *testing.T) {
	for _, tc := range []struct {
		what       string
		extractor  tenant.Placer
		name       string
		request    func(t *testing.T) *nethttp.Request
		extraction string
	}{
		{
			what:       "a subdomain name carrying a colon",
			extractor:  subdomainExtractor{index: 0},
			name:       "victim:x",
			request:    func(t *testing.T) *nethttp.Request { return request(t, "/", "t.example.com", nil) },
			extraction: "subdomain",
		},
		{
			what:       "a subdomain name carrying a dot",
			extractor:  subdomainExtractor{index: 0},
			name:       "acme.example",
			request:    func(t *testing.T) *nethttp.Request { return request(t, "/", "old.example.com", nil) },
			extraction: "subdomain",
		},
		{
			what:       "a path name carrying a slash",
			extractor:  pathExtractor{index: 0},
			name:       "acme/orders",
			request:    func(t *testing.T) *nethttp.Request { return request(t, "/legacy/orders", "api.example.com", nil) },
			extraction: "path",
		},
		{
			what:       "a path whose earlier segment is escaped",
			extractor:  pathExtractor{index: 1},
			name:       "acme",
			request:    func(t *testing.T) *nethttp.Request { return request(t, "http://api.example.com/a%2Fb/ops", "", nil) },
			extraction: "path",
		},
	} {
		t.Run(tc.what, func(t *testing.T) {
			assertPlaceRefused(t, tc.request(t), tc.extractor, tc.name,
				[]string{tc.extraction, "does not read back"})
		})
	}
}

// TestPlacePathRefusesADotSegmentInALaterSegment checks that a dot segment placed at a later path
// index is refused rather than read back: the written path would carry a dot segment that a later
// normalization step folds into another path.
func TestPlacePathRefusesADotSegmentInALaterSegment(t *testing.T) {
	for _, name := range []string{".", ".."} {
		t.Run(strconv.Quote(name), func(t *testing.T) {
			r := request(t, "http://api.example.com/x/t/ops", "", nil)
			assertPlaceRefused(t, r, pathExtractor{index: 1}, name, []string{"path", "dot segment"})
		})
	}
}

// TestPlacePathRefusesATrailingSlashOnlySegment checks that the trailing slash does not make an
// empty segment a path index can address.
func TestPlacePathRefusesATrailingSlashOnlySegment(t *testing.T) {
	r := request(t, "/legacy/", "api.example.com", nil)
	assertPlaceRefused(t, r, pathExtractor{index: 1}, "acme",
		[]string{"path", "/legacy/", "index 1"})
}

// TestPlaceRefusesAnOutOfRangeIndex checks that an index the request has no segment for is
// ErrNotAddressable naming the surface and the index.
func TestPlaceRefusesAnOutOfRangeIndex(t *testing.T) {
	for _, tc := range []struct {
		what      string
		extractor tenant.Placer
		request   func(t *testing.T) *nethttp.Request
		causes    []string
	}{
		{
			what:      "a host with too few labels",
			extractor: subdomainExtractor{index: 3},
			request:   func(t *testing.T) *nethttp.Request { return request(t, "/", "old.example.com", nil) },
			causes:    []string{"subdomain", "old.example.com", "index 3"},
		},
		{
			what:      "a path with too few segments",
			extractor: pathExtractor{index: 3},
			request:   func(t *testing.T) *nethttp.Request { return request(t, "/legacy", "api.example.com", nil) },
			causes:    []string{"path", "/legacy", "index 3"},
		},
	} {
		t.Run(tc.what, func(t *testing.T) {
			assertPlaceRefused(t, tc.request(t), tc.extractor, "acme", tc.causes)
		})
	}
}
