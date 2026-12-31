package delivery

import (
	"bytes"
	"slices"
	"testing"
	"time"
)

// answerExpiry is an expiry away from UTC; it is 2026-12-31T04:00:00Z, Unix
// second 1798689600.
var answerExpiry = time.Date(2026, 12, 31, 12, 0, 0, 0, time.FixedZone("UTC+8", 8*60*60))

// answerCheckReply fails the case unless got has the standard output and the
// exit code of want; the message names the case, the lengths, the exit codes
// and the offset of the first differing byte, never the content.
func answerCheckReply(t *testing.T, name string, got, want HelperReply) {
	t.Helper()
	if got.ExitCode != want.ExitCode {
		t.Errorf("%s: exit code = %d, want %d", name, got.ExitCode, want.ExitCode)
	}
	if !bytes.Equal(got.Stdout, want.Stdout) {
		t.Errorf("%s: standard output is %d bytes, want %d; the first difference is at offset %d",
			name, len(got.Stdout), len(want.Stdout), answerFirstDifference(got.Stdout, want.Stdout))
	}
}

// answerFirstDifference returns the offset of the first byte at which a and b
// differ, or the length of the shorter one when one is a prefix of the other.
func answerFirstDifference(a, b []byte) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

// TestNormalizeHost checks that hosts written with any case, scheme, user
// name, path or port reduce to the lower-case host or host:port, that IPv6
// literals keep their brackets and that an empty host stays empty.
func TestNormalizeHost(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"  ", ""},
		{"Example.COM", "example.com"},
		{"example.com:8443", "example.com:8443"},
		{" example.com \n", "example.com"},
		{"https://example.com", "example.com"},
		{"https://Example.com:8443/org/repo.git", "example.com:8443"},
		{"git@example.com", "example.com"},
		{"https://user:secret@Example.com/x", "example.com"},
		{"example.com/path?q=1#f", "example.com"},
		{"registry.example.com?x=1", "registry.example.com"},
		{"[::1]", "[::1]"},
		{"[::1]:8080", "[::1]:8080"},
		{"http://[FE80::1]/path", "[fe80::1]"},
		{"ssh://u@[2001:DB8::2]:2222/repo", "[2001:db8::2]:2222"},
	}
	for _, c := range cases {
		if got := normalizeHost(c.in); got != c.want {
			t.Errorf("normalizeHost(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestValueProtocolsMatchTable checks that the value conventions are exactly
// the four conventions besides ssh-agent, and that each has the slots and the
// host flag of the calling convention table.
func TestValueProtocolsMatchTable(t *testing.T) {
	hostRequests := map[string]HelperRequest{
		protocolGit:    {Args: []string{"get"}, Stdin: []byte("protocol=https\nhost=example.com\n\n")},
		protocolAWS:    {Stdin: []byte("host=example.com\n")},
		protocolDocker: {Args: []string{"get"}, Stdin: []byte("example.com\n")},
		protocolPlain:  {Args: []string{"get"}, Stdin: []byte("host=example.com\n")},
	}
	if len(valueProtocols) != len(hostRequests) {
		t.Errorf("valueProtocols has %d entries, want %d", len(valueProtocols), len(hostRequests))
	}
	for name, r := range hostRequests {
		p, ok := lookupValueProtocol(name)
		if !ok {
			t.Errorf("lookupValueProtocol(%q) not found", name)
			continue
		}
		spec, ok := lookupProtocol(name)
		if !ok {
			t.Errorf("lookupProtocol(%q) not found", name)
			continue
		}
		if !slices.Equal(p.slots(), spec.slots) {
			t.Errorf("%s: slots = %q, table has %q", name, p.slots(), spec.slots)
		}
		c := p.parse(r)
		if !c.fetch {
			t.Errorf("%s: parse of a fetch is not a fetch", name)
		}
		if got := c.host != ""; got != spec.host {
			t.Errorf("%s: parse names a host: %v, table host flag %v", name, got, spec.host)
		}
	}
	for _, name := range []string{protocolSSHAgent, "", "Plain", "git", "docker"} {
		if _, ok := lookupValueProtocol(name); ok {
			t.Errorf("lookupValueProtocol(%q) found", name)
		}
	}
}

// TestPlainReply checks that plain treats every call as a fetch without a host
// and answers with the value slot byte for byte, or with nothing when the
// route declares no value.
func TestPlainReply(t *testing.T) {
	p := plainValue{}
	for i, r := range []HelperRequest{{}, {Args: []string{"store"}, Stdin: []byte("host=example.com\n")}} {
		if c := p.parse(r); !c.fetch || c.host != "" {
			t.Errorf("request %d: parse = fetch %v, host of %d bytes; want a fetch without a host", i, c.fetch, len(c.host))
		}
	}
	cases := []struct {
		name  string
		slots map[string]string
		want  HelperReply
	}{
		{"value", map[string]string{"value": "tok\nline two\x00"}, HelperReply{Stdout: []byte("tok\nline two\x00")}},
		{"empty value", map[string]string{"value": ""}, HelperReply{}},
		{"no value", map[string]string{}, HelperReply{}},
	}
	for _, c := range cases {
		got, ok := p.reply(valueCall{fetch: true}, c.slots, answerExpiry)
		if !ok {
			t.Errorf("%s: reply reports it cannot answer", c.name)
		}
		answerCheckReply(t, c.name, got, c.want)
	}
}

// TestPlainNoCredential checks that plain answers no credential with an empty
// output and exit code 1.
func TestPlainNoCredential(t *testing.T) {
	answerCheckReply(t, "plain none", plainValue{}.none(), HelperReply{ExitCode: 1})
}
