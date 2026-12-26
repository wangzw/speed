package hostguard

import (
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	speedhttp "github.com/vislake/speed/pkg/http"
)

func compilePolicyForTest(t *testing.T, p Policy, lookup hostnameLookup) policyMatcher {
	t.Helper()
	m, err := compilePolicy(p, lookup)
	if err != nil {
		t.Fatalf("compiling policy %+v gave %v, want no error", p, err)
	}
	return m
}

// TestHostMatching checks the request host parsing and matching rules case by case.
func TestHostMatching(t *testing.T) {
	t.Parallel()

	const fixedHostname = "Build-Host.Example"
	fixedLookup := func() (string, error) { return fixedHostname, nil }
	cases := []struct {
		name   string
		policy Policy
		host   string
		want   bool
	}{
		{"case and trailing dot match", Policy{AllowHosts: []string{"example.com"}}, "EXAMPLE.com.", true},
		{"port is stripped", Policy{AllowHosts: []string{"example.com"}}, "example.com:8080", true},
		{"port zero is accepted", Policy{AllowHosts: []string{"example.com"}}, "example.com:0", true},
		{"port 65535 is accepted", Policy{AllowHosts: []string{"example.com"}}, "example.com:65535", true},
		{"empty port is refused", Policy{AllowHosts: []string{"example.com"}}, "example.com:", false},
		{"port above 65535 is refused", Policy{AllowHosts: []string{"example.com"}}, "example.com:65536", false},
		{"non-numeric port is refused", Policy{AllowHosts: []string{"example.com"}}, "example.com:8x", false},
		{"signed port is refused", Policy{AllowHosts: []string{"example.com"}}, "example.com:+80", false},
		{"bracketed IPv6 with port", Policy{AllowHosts: []string{"::1"}}, "[::1]:8080", true},
		{"bracketed IPv6 without port", Policy{AllowHosts: []string{"::1"}}, "[::1]", true},
		{"bare IPv6", Policy{AllowHosts: []string{"::1"}}, "::1", true},
		{"unbalanced bracket is refused", Policy{AllowHosts: []string{"::1"}}, "[::1", false},
		{"zoned bracketed IPv6 is refused", Policy{AllowHosts: []string{"fe80::1"}}, "[fe80::1%25eth0]:80", false},
		{"zoned bare IPv6 is refused", Policy{AllowHosts: []string{"fe80::1"}}, "fe80::1%eth0", false},
		{"empty host is refused", Policy{AllowHosts: []string{"example.com"}}, "", false},
		{"dot alone is refused", Policy{AllowHosts: []string{"example.com"}}, ".", false},
		{"IPv4-mapped IPv6 matches its IPv4 entry", Policy{AllowHosts: []string{"127.0.0.1"}}, "::ffff:127.0.0.1", true},
		{"IPv4 host matches an IPv4-mapped IPv6 entry", Policy{AllowHosts: []string{"::ffff:127.0.0.1"}}, "127.0.0.1", true},
		{"IPv4 host with port matches", Policy{AllowHosts: []string{"127.0.0.1"}}, "127.0.0.1:8080", true},
		{"IPv4 entry with trailing dot matches", Policy{AllowHosts: []string{"127.0.0.1."}}, "127.0.0.1", true},
		{"IPv6 spellings compare as addresses", Policy{AllowHosts: []string{"0:0:0:0:0:0:0:1"}}, "[::1]", true},
		{"IPv4 in brackets is refused", Policy{AllowHosts: []string{"127.0.0.1"}}, "[127.0.0.1]", false},
		{"entry trailing dot is stripped", Policy{AllowHosts: []string{"Example.COM."}}, "example.com", true},
		{"any-ip accepts IPv4", Policy{AllowHosts: []string{"any-ip"}}, "192.0.2.1", true},
		{"any-ip accepts IPv6", Policy{AllowHosts: []string{"any-ip"}}, "[2001:db8::1]:8443", true},
		{"any-ip refuses a hostname", Policy{AllowHosts: []string{"any-ip"}}, "example.com", false},
		{"local-hostname matches in any case with a trailing dot", Policy{AllowHosts: []string{"local-hostname"}}, "build-host.example.", true},
		{"local-hostname refuses another host", Policy{AllowHosts: []string{"local-hostname"}}, "other.example", false},
		{"localhost matches its name", Policy{AllowHosts: []string{"localhost"}}, "LOCALHOST.", true},
		{"localhost refuses a loopback address", Policy{AllowHosts: []string{"localhost"}}, "127.0.0.1", false},
		{"localhost does not match a prefix name", Policy{AllowHosts: []string{"localhost"}}, "localhost.example", false},
		{"a policy without allow-hosts admits every host", Policy{RejectOrigin: true}, "evil.example", true},
		{"Unicode Kelvin sign in the request host does not fold to k", Policy{AllowHosts: []string{"kubernetes.local"}}, "Kubernetes.local", false},
		{"Unicode dotted capital I in the request host does not fold to i", Policy{AllowHosts: []string{"i.example"}}, "İ.example", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m := compilePolicyForTest(t, tc.policy, fixedLookup)
			if got := m.allows(tc.host); got != tc.want {
				t.Fatalf("policy %+v allowed host %q is %v, want %v", tc.policy, tc.host, got, tc.want)
			}
		})
	}
}

// TestLocalHostnameMatchesTheProcessHostname checks local-hostname against the value os.Hostname returns.
func TestLocalHostnameMatchesTheProcessHostname(t *testing.T) {
	t.Parallel()

	hostname, err := os.Hostname()
	if err != nil {
		t.Fatalf("os.Hostname: %v", err)
	}
	if hostname == "" {
		t.Fatal("os.Hostname returned an empty name")
	}
	m, err := compilePolicy(Policy{AllowHosts: []string{"local-hostname"}}, os.Hostname)
	if err != nil {
		t.Fatalf("compiling local-hostname with the process hostname %q gave %v", hostname, err)
	}
	for _, host := range []string{hostname, strings.ToUpper(hostname), hostname + ".", strings.ToUpper(hostname) + "."} {
		if !m.allows(host) {
			t.Errorf("local-hostname refused %q, the process hostname is %q", host, hostname)
		}
	}
}

// TestProblemTypeConstants pins the exported problem type URNs.
func TestProblemTypeConstants(t *testing.T) {
	t.Parallel()

	if TypeHostNotAllowed != "urn:speed:http:host-not-allowed" {
		t.Errorf("TypeHostNotAllowed is %q, want urn:speed:http:host-not-allowed", TypeHostNotAllowed)
	}
	if TypeOriginRejected != "urn:speed:http:origin-rejected" {
		t.Errorf("TypeOriginRejected is %q, want urn:speed:http:origin-rejected", TypeOriginRejected)
	}
}

// TestResponsesDeclaresOneDefaultProblem checks the response declaration's shape and that each call returns independent values.
func TestResponsesDeclaresOneDefaultProblem(t *testing.T) {
	t.Parallel()

	first := Responses()
	if len(first) != 1 {
		t.Fatalf("Responses returned %d responses, want 1", len(first))
	}
	got := first[0]
	if got.Status != http.StatusForbidden {
		t.Errorf("the response status is %d, want 403", got.Status)
	}
	if got.ProblemType != "" {
		t.Errorf("ProblemType is %q, want empty", got.ProblemType)
	}
	if got.Body == nil {
		t.Fatal("the response declares no body")
	}
	if got.Body.MediaType != "application/problem+json" {
		t.Errorf("the body media type is %q, want application/problem+json", got.Body.MediaType)
	}
	if want := reflect.TypeFor[speedhttp.ProblemDocument](); got.Body.Structure != want {
		t.Errorf("the body structure is %v, want %v", got.Body.Structure, want)
	}
	lower := strings.ToLower(got.Description)
	for _, want := range []string{"host", "origin"} {
		if !strings.Contains(lower, want) {
			t.Errorf("the description does not name %q: %q", want, got.Description)
		}
	}

	second := Responses()
	first[0].Status = http.StatusTeapot
	first[0].Description = "changed"
	if second[0].Status != http.StatusForbidden {
		t.Errorf("mutating the first slice changed the second status to %d", second[0].Status)
	}
	if second[0].Description == "changed" {
		t.Error("mutating the first slice changed the second description")
	}
	if first[0].Body == second[0].Body {
		t.Error("two responses share one Body value")
	}
}
