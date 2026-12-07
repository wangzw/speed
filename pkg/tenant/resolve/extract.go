package resolve

import (
	"fmt"
	"net"
	nethttp "net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/vislake/speed/pkg/tenant"
)

var (
	_ tenant.Extractor = headerExtractor{}
	_ tenant.Extractor = subdomainExtractor{}
	_ tenant.Extractor = pathExtractor{}

	_ tenant.Placer = headerExtractor{}
	_ tenant.Placer = subdomainExtractor{}
	_ tenant.Placer = pathExtractor{}
)

type headerExtractor struct{ name string }

func (e headerExtractor) Extract(r *nethttp.Request) (string, bool) {
	name := strings.TrimSpace(r.Header.Get(e.name))
	return name, name != ""
}

// Place implements tenant.Placer: name becomes the configured header's only value, and a nil
// Header map is created first. The write is checked against Extract before it reaches r.
func (e headerExtractor) Place(r *nethttp.Request, name string) error {
	if reason, ok := unplaceableName(name); !ok {
		return notAddressable(HeaderExtractor, reason)
	}
	header := r.Header.Clone()
	if header == nil {
		header = make(nethttp.Header)
	}
	header.Set(e.name, name)
	probe := *r
	probe.Header = header
	if got, ok := e.Extract(&probe); !ok || got != name {
		return notReadBack(HeaderExtractor, name, got, ok)
	}
	r.Header = header
	return nil
}

type subdomainExtractor struct{ index int }

func (e subdomainExtractor) Extract(r *nethttp.Request) (string, bool) {
	host := r.Host
	if withoutPort, _, err := net.SplitHostPort(host); err == nil {
		host = withoutPort
	}
	labels := strings.Split(host, ".")
	if e.index < 0 || e.index >= len(labels) {
		return "", false
	}
	name := strings.ToLower(labels[e.index])
	return name, name != ""
}

// Place implements tenant.Placer: it replaces the label at the configured index with name in
// lower case and keeps the port. The result is checked against Extract before it reaches r.
func (e subdomainExtractor) Place(r *nethttp.Request, name string) error {
	if reason, ok := unplaceableName(name); !ok {
		return notAddressable(SubdomainExtractor, reason)
	}
	host, port := r.Host, ""
	hasPort := false
	if withoutPort, p, err := net.SplitHostPort(host); err == nil {
		host, port, hasPort = withoutPort, p, true
	}
	labels := strings.Split(host, ".")
	if e.index < 0 || e.index >= len(labels) {
		return notAddressable(SubdomainExtractor, fmt.Sprintf(
			"the host %q has %d labels, so index %d is out of range", host, len(labels), e.index))
	}
	placedName := strings.ToLower(name)
	labels[e.index] = placedName
	placed := strings.Join(labels, ".")
	if hasPort {
		placed = net.JoinHostPort(placed, port)
	}
	probe := *r
	probe.Host = placed
	if got, ok := e.Extract(&probe); !ok || got != placedName {
		return notReadBack(SubdomainExtractor, placedName, got, ok)
	}
	r.Host = placed
	return nil
}

type pathExtractor struct{ index int }

func (e pathExtractor) Extract(r *nethttp.Request) (string, bool) {
	segments := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if e.index < 0 || e.index >= len(segments) {
		return "", false
	}
	name := segments[e.index]
	return name, name != ""
}

// Place implements tenant.Placer: it replaces the segment at the configured index of the escaped
// path with the escaped name and keeps every other segment's bytes and the slash structure. The
// result is checked against Extract before it reaches r.
func (e pathExtractor) Place(r *nethttp.Request, name string) error {
	if reason, ok := unplaceableName(name); !ok {
		return notAddressable(PathExtractor, reason)
	}
	escaped := r.URL.EscapedPath()
	placed, count, ok := replaceEscapedSegment(escaped, e.index, url.PathEscape(name))
	if !ok {
		return notAddressable(PathExtractor, fmt.Sprintf(
			"the path %q has %d segments, so index %d is out of range", escaped, count, e.index))
	}
	path, err := url.PathUnescape(placed)
	if err != nil {
		return notAddressable(PathExtractor, fmt.Sprintf(
			"the rewritten path %q cannot be decoded", placed))
	}
	probe := *r
	probeURL := *r.URL
	probeURL.Path = path
	probeURL.RawPath = placed
	probe.URL = &probeURL
	if got, ok := e.Extract(&probe); !ok || got != name {
		return notReadBack(PathExtractor, name, got, ok)
	}
	r.URL.Path = path
	r.URL.RawPath = placed
	return nil
}

// replaceEscapedSegment replaces segment index of an escaped path with replacement and keeps the
// leading, trailing and repeated slashes and every other segment byte for byte. The index counts
// the segments after the leading and trailing slashes are trimmed, the way pathExtractor.Extract
// reads them. It reports the segment count and whether index was in range.
func replaceEscapedSegment(escaped string, index int, replacement string) (string, int, bool) {
	lead := 0
	for lead < len(escaped) && escaped[lead] == '/' {
		lead++
	}
	trail := len(escaped)
	for trail > lead && escaped[trail-1] == '/' {
		trail--
	}
	segments := strings.Split(escaped[lead:trail], "/")
	if index < 0 || index >= len(segments) {
		return "", len(segments), false
	}
	segments[index] = replacement
	joined := escaped[:lead] + strings.Join(segments, "/") + escaped[trail:]
	return joined, len(segments), true
}

// unplaceableName reports why a Placer cannot write a name, if it cannot: a name must be
// non-empty, must not be a dot segment, and must carry neither a blank nor a control character.
func unplaceableName(name string) (string, bool) {
	switch {
	case name == "":
		return "the name is empty", false
	case name == "." || name == "..":
		return "the name is a dot segment", false
	case strings.IndexFunc(name, unicode.IsSpace) >= 0:
		return "the name carries a blank", false
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return "the name carries a control character", false
	}
	return "", true
}

// notAddressable is a Place failure: it wraps tenant.ErrNotAddressable with the extraction and
// the reason the request cannot carry the name.
func notAddressable(extraction, reason string) error {
	return fmt.Errorf("%w: the %s extraction cannot write the request: %s",
		tenant.ErrNotAddressable, extraction, reason)
}

// notReadBack is a Place failure after the write was computed: the extraction did not return the
// name from the computed value.
func notReadBack(extraction, name, got string, ok bool) error {
	if ok {
		return notAddressable(extraction, fmt.Sprintf(
			"the name %q does not read back: the extraction returns %q", name, got))
	}
	return notAddressable(extraction, fmt.Sprintf(
		"the name %q does not read back: the extraction returns no name", name))
}
