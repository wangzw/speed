package hostguard

import (
	"errors"
	"fmt"
	"maps"
	nethttp "net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	speedhttp "github.com/vislake/speed/pkg/http"
)

// TypeHostNotAllowed is the problem type answered when a request's Host is not among
// the endpoint's allowed hosts.
const TypeHostNotAllowed = "urn:speed:http:host-not-allowed"

// TypeOriginRejected is the problem type answered when an endpoint refuses requests
// that carry an Origin header.
const TypeOriginRejected = "urn:speed:http:origin-rejected"

type policyMatcher struct {
	checkHost    bool
	anyIP        bool
	hosts        map[string]struct{}
	addrs        map[netip.Addr]struct{}
	rejectOrigin bool
}

func compilePolicy(p Policy, lookup hostnameLookup) (policyMatcher, error) {
	if len(p.Unknown) > 0 {
		keys := slices.Sorted(maps.Keys(p.Unknown))
		return policyMatcher{}, fmt.Errorf("%w: %s %s not among the keys a policy takes. Correct the "+
			"spelling, or drop the entry", ErrInvalidPolicy, quoted(keys), plural(keys))
	}
	if len(p.AllowHosts) == 0 && !p.RejectOrigin {
		return policyMatcher{}, fmt.Errorf("%w: allow-hosts is empty and reject-origin is false, so "+
			"the policy checks nothing", ErrInvalidPolicy)
	}
	m := policyMatcher{
		checkHost:    len(p.AllowHosts) > 0,
		rejectOrigin: p.RejectOrigin,
	}
	if m.checkHost {
		m.hosts = make(map[string]struct{}, len(p.AllowHosts))
		m.addrs = make(map[netip.Addr]struct{}, len(p.AllowHosts))
	}
	for _, entry := range p.AllowHosts {
		if err := m.addEntry(entry, lookup); err != nil {
			return policyMatcher{}, err
		}
	}
	return m, nil
}

func (m *policyMatcher) addEntry(entry string, lookup hostnameLookup) error {
	switch entry {
	case "any-ip":
		m.anyIP = true
		return nil
	case "local-hostname":
		name, err := lookup()
		if err != nil {
			return fmt.Errorf("%w: local-hostname: %w", ErrInvalidPolicy, err)
		}
		normalized, err := normalizeHostname(strings.TrimSuffix(name, "."))
		if err != nil {
			return fmt.Errorf("%w: local-hostname: %w", ErrInvalidPolicy, err)
		}
		m.hosts[normalized] = struct{}{}
		return nil
	}
	trimmed := entry
	if !strings.Contains(entry, ":") {
		trimmed = strings.TrimSuffix(entry, ".")
	}
	if addr, err := parseIPLiteral(trimmed); err == nil {
		m.addrs[addr.Unmap()] = struct{}{}
		return nil
	}
	normalized, err := normalizeHostname(trimmed)
	if err != nil {
		return fmt.Errorf("%w: allow-hosts entry %q is neither an IP literal, nor a reserved word, "+
			"nor a hostname of ASCII letters, digits, '-', '_' and '.'", ErrInvalidPolicy, entry)
	}
	m.hosts[normalized] = struct{}{}
	return nil
}

func parseIPLiteral(s string) (netip.Addr, error) {
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, err
	}
	if addr.Zone() != "" {
		return netip.Addr{}, errors.New("IP literal carries a zone")
	}
	return addr, nil
}

func normalizeHostname(s string) (string, error) {
	normalized := asciiLower(s)
	if normalized == "" {
		return "", errors.New("hostname is empty")
	}
	for i := 0; i < len(normalized); i++ {
		c := normalized[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			continue
		}
		return "", fmt.Errorf("hostname %q contains %q, which is not an ASCII letter, digit, '-', '_' or '.'", s, c)
	}
	return normalized, nil
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

type requestHost struct {
	name string
	addr netip.Addr
	isIP bool
}

func parseRequestHost(raw string) (requestHost, bool) {
	if raw == "" {
		return requestHost{}, false
	}
	if raw[0] == '[' {
		return parseBracketedHost(raw)
	}
	switch strings.Count(raw, ":") {
	case 0:
		return parseHostPart(raw)
	case 1:
		host, port, _ := strings.Cut(raw, ":")
		if !validPort(port) {
			return requestHost{}, false
		}
		return parseHostPart(host)
	default:
		addr, err := parseIPLiteral(raw)
		if err != nil || !addr.Is6() {
			return requestHost{}, false
		}
		return requestHost{addr: addr.Unmap(), isIP: true}, true
	}
}

func parseBracketedHost(raw string) (requestHost, bool) {
	end := strings.IndexByte(raw, ']')
	if end < 0 {
		return requestHost{}, false
	}
	addr, err := parseIPLiteral(raw[1:end])
	if err != nil || !addr.Is6() {
		return requestHost{}, false
	}
	rest := raw[end+1:]
	if rest != "" {
		if rest[0] != ':' || !validPort(rest[1:]) {
			return requestHost{}, false
		}
	}
	return requestHost{addr: addr.Unmap(), isIP: true}, true
}

func parseHostPart(raw string) (requestHost, bool) {
	normalized := strings.TrimSuffix(asciiLower(raw), ".")
	if normalized == "" {
		return requestHost{}, false
	}
	if addr, err := parseIPLiteral(normalized); err == nil {
		if !addr.Is4() {
			return requestHost{}, false
		}
		return requestHost{addr: addr.Unmap(), isIP: true}, true
	}
	for i := 0; i < len(normalized); i++ {
		if normalized[i] >= 0x80 {
			return requestHost{}, false
		}
	}
	return requestHost{name: normalized}, true
}

func validPort(port string) bool {
	if port == "" {
		return false
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
	}
	_, err := strconv.ParseUint(port, 10, 16)
	return err == nil
}

func (m policyMatcher) allows(host string) bool {
	if !m.checkHost {
		return true
	}
	parsed, ok := parseRequestHost(host)
	if !ok {
		return false
	}
	if m.anyIP && parsed.isIP {
		return true
	}
	if parsed.isIP {
		_, found := m.addrs[parsed.addr]
		return found
	}
	_, found := m.hosts[parsed.name]
	return found
}

func newLayer(m policyMatcher) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !m.allows(c.Request.Host) {
			speedhttp.Fail(c, speedhttp.Problem{Status: nethttp.StatusForbidden, Type: TypeHostNotAllowed})
			return
		}
		if m.rejectOrigin && hasOriginHeader(c.Request.Header) {
			speedhttp.Fail(c, speedhttp.Problem{Status: nethttp.StatusForbidden, Type: TypeOriginRejected})
			return
		}
		c.Next()
	}
}

func hasOriginHeader(header nethttp.Header) bool {
	for key := range header {
		if strings.EqualFold(key, "Origin") {
			return true
		}
	}
	return false
}

// Responses returns a fresh slice declaring the refusal this module writes: one 403 in
// the default problem shape, with no ProblemType.
func Responses() []speedhttp.Response {
	return []speedhttp.Response{
		speedhttp.ProblemResponse(nethttp.StatusForbidden,
			"the request's Host is not among the endpoint's allowed hosts, or the endpoint refuses "+
				"requests that carry an Origin header"),
	}
}

func quoted(names []string) string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, strconv.Quote(name))
	}
	return strings.Join(out, ", ")
}

func plural(names []string) string {
	if len(names) == 1 {
		return "is"
	}
	return "are"
}
