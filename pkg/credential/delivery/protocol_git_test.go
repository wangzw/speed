package delivery

import (
	"fmt"
	"testing"
	"time"
)

// TestGitCredentialParsesRequest checks that get is a fetch for the normalized
// host on the standard input, tolerating unknown keys and repeated wwwauth[],
// and that a request without host names no host.
func TestGitCredentialParsesRequest(t *testing.T) {
	cases := []struct {
		name, stdin, host string
	}{
		{"full", "protocol=https\nhost=Example.com:8443\npath=org/repo.git\n" +
			"wwwauth[]=Basic realm=\"a\"\nwwwauth[]=Bearer\ncapability[]=authtype\nunknown=1\nnot a pair\n\n", "example.com:8443"},
		{"no trailing newline", "protocol=https\nhost=example.com", "example.com"},
		{"repeated host", "host=a.example.com\nhost=b.example.com\n", "b.example.com"},
		{"after the blank line", "protocol=https\n\nhost=example.com\n", ""},
		{"no host", "protocol=https\nwwwauth[]=Basic\nwwwauth[]=Basic\n", ""},
		{"empty", "", ""},
	}
	for _, c := range cases {
		got := gitCredential{}.parse(HelperRequest{Args: []string{"get"}, Stdin: []byte(c.stdin)})
		if !got.fetch || got.host != c.host {
			t.Errorf("%s: parse = fetch %v, host of %d bytes; want a fetch, host of %d bytes (equal: %v)",
				c.name, got.fetch, len(got.host), len(c.host), got.host == c.host)
		}
	}
}

// TestGitCredentialIgnoresOtherActions checks that store, erase, an unknown
// action and no action are not fetches and are answered with nothing and a
// zero exit.
func TestGitCredentialIgnoresOtherActions(t *testing.T) {
	stdin := []byte("protocol=https\nhost=example.com\nusername=u\npassword=p\n\n")
	for i, args := range [][]string{{"store"}, {"erase"}, {"frobnicate"}, nil, {"GET"}} {
		c := gitCredential{}.parse(HelperRequest{Args: args, Stdin: stdin})
		if c.fetch {
			t.Errorf("request %d is a fetch", i)
		}
		answerCheckReply(t, fmt.Sprintf("reply to request %d", i), c.reply, HelperReply{})
	}
}

// TestGitCredentialReply checks that the reply writes the declared slots in
// the order username, password, then password_expiry_utc in Unix seconds when
// a value expires, each line ending in a newline.
func TestGitCredentialReply(t *testing.T) {
	cases := []struct {
		name   string
		slots  map[string]string
		expiry time.Time
		want   string
	}{
		{
			"both with expiry",
			map[string]string{"password": "p1", "username": "u1"},
			answerExpiry,
			"username=u1\npassword=p1\npassword_expiry_utc=1798689600\n",
		},
		{
			"both without expiry",
			map[string]string{"username": "u1", "password": "p1"},
			time.Time{},
			"username=u1\npassword=p1\n",
		},
		{"password only", map[string]string{"password": "p1"}, time.Time{}, "password=p1\n"},
		{"username only", map[string]string{"username": "u1"}, time.Time{}, "username=u1\n"},
		{"undeclared slot", map[string]string{"password": "p1", "token": "t1"}, time.Time{}, "password=p1\n"},
		{"empty password", map[string]string{"username": "u1", "password": ""}, time.Time{}, "username=u1\npassword=\n"},
	}
	for _, c := range cases {
		got, ok := gitCredential{}.reply(valueCall{fetch: true, host: "example.com"}, c.slots, c.expiry)
		if !ok {
			t.Errorf("%s: reply reports it cannot answer", c.name)
			continue
		}
		answerCheckReply(t, c.name, got, HelperReply{Stdout: []byte(c.want)})
	}
	got, ok := gitCredential{}.reply(valueCall{fetch: true}, map[string]string{}, time.Time{})
	if !ok {
		t.Error("no slots: reply reports it cannot answer")
	}
	answerCheckReply(t, "no slots", got, HelperReply{})
}

// TestGitCredentialLineBreakIsNoCredential checks that a slot rendering a
// newline or a NUL cannot be answered.
func TestGitCredentialLineBreakIsNoCredential(t *testing.T) {
	for name, slots := range map[string]map[string]string{
		"newline in password": {"username": "u1", "password": "p1\nusername=x"},
		"newline in username": {"username": "u1\n", "password": "p1"},
		"NUL in password":     {"username": "u1", "password": "p1\x00"},
		"NUL in username":     {"username": "\x00u1", "password": "p1"},
	} {
		got, ok := gitCredential{}.reply(valueCall{fetch: true}, slots, answerExpiry)
		if ok {
			t.Errorf("%s: reply answers %d bytes, want it to report it cannot answer", name, len(got.Stdout))
		}
	}
}

// TestGitCredentialNoCredential checks that git-credential answers no
// credential with nothing and a zero exit.
func TestGitCredentialNoCredential(t *testing.T) {
	answerCheckReply(t, "git-credential none", gitCredential{}.none(), HelperReply{})
}
