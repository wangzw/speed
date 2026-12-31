package delivery

import (
	"fmt"
	"testing"
	"time"
)

// TestDockerCredentialGet checks that get is a fetch for the normalized server
// address on the standard input and that the reply echoes the address trimmed
// but otherwise unchanged, with the declared slots only.
func TestDockerCredentialGet(t *testing.T) {
	d := dockerCredential{}
	const sent = "https://Registry.Example.com:5000/v2/"
	c := d.parse(HelperRequest{Args: []string{"get"}, Stdin: []byte("  " + sent + " \n")})
	if !c.fetch || c.host != "registry.example.com:5000" || c.target != sent {
		t.Fatalf("parse = fetch %v, host as expected %v, target as expected %v; want a fetch, the host and the target of the request",
			c.fetch, c.host == "registry.example.com:5000", c.target == sent)
	}
	if bare := d.parse(HelperRequest{Args: []string{"get"}}); !bare.fetch || bare.host != "" || bare.target != "" {
		t.Errorf("parse without input = fetch %v, host of %d bytes, target of %d bytes; want a fetch without a host",
			bare.fetch, len(bare.host), len(bare.target))
	}
	cases := []struct {
		name  string
		slots map[string]string
		want  string
	}{
		{
			"both",
			map[string]string{"Secret": "s1", "Username": "u1"},
			`{"ServerURL":"` + sent + `","Username":"u1","Secret":"s1"}` + "\n",
		},
		{"secret only", map[string]string{"Secret": "s1"}, `{"ServerURL":"` + sent + `","Secret":"s1"}` + "\n"},
		{
			"undeclared slot",
			map[string]string{"Username": "u1", "password": "p1"},
			`{"ServerURL":"` + sent + `","Username":"u1"}` + "\n",
		},
	}
	for _, tc := range cases {
		got, ok := d.reply(c, tc.slots, answerExpiry)
		if !ok {
			t.Errorf("%s: reply reports it cannot answer", tc.name)
			continue
		}
		answerCheckReply(t, tc.name, got, HelperReply{Stdout: []byte(tc.want)})
	}
	if _, ok := d.reply(c, map[string]string{"Secret": "s\xff"}, time.Time{}); ok {
		t.Error("a slot that is not UTF-8 is answered, want the reply to report it cannot answer")
	}
}

// TestDockerCredentialListIsEmpty checks that list is not a fetch and answers
// an empty table with a zero exit.
func TestDockerCredentialListIsEmpty(t *testing.T) {
	c := dockerCredential{}.parse(HelperRequest{Args: []string{"list"}})
	if c.fetch {
		t.Error("list is a fetch")
	}
	answerCheckReply(t, "list", c.reply, HelperReply{Stdout: []byte("{}\n")})
}

// TestDockerCredentialStoreAndErase checks that store and erase are not
// fetches and are answered with nothing and a zero exit.
func TestDockerCredentialStoreAndErase(t *testing.T) {
	stdin := []byte(`{"ServerURL":"example.com","Username":"u1","Secret":"s1"}`)
	for _, action := range []string{"store", "erase"} {
		c := dockerCredential{}.parse(HelperRequest{Args: []string{action}, Stdin: stdin})
		if c.fetch {
			t.Errorf("%s is a fetch", action)
		}
		answerCheckReply(t, action, c.reply, HelperReply{})
	}
}

// TestDockerCredentialUnknownAction checks that no action or an unknown one is
// not a fetch and is answered with an empty output and exit code 1.
func TestDockerCredentialUnknownAction(t *testing.T) {
	for i, args := range [][]string{nil, {"version"}, {"GET"}, {""}} {
		c := dockerCredential{}.parse(HelperRequest{Args: args, Stdin: []byte("example.com")})
		if c.fetch {
			t.Errorf("request %d is a fetch", i)
		}
		answerCheckReply(t, fmt.Sprintf("reply to request %d", i), c.reply, HelperReply{ExitCode: 1})
	}
}

// TestDockerCredentialNoCredential checks that docker-credential answers no
// credential with the text docker recognizes and exit code 1.
func TestDockerCredentialNoCredential(t *testing.T) {
	answerCheckReply(t, "docker-credential none", dockerCredential{}.none(),
		HelperReply{Stdout: []byte("credentials not found in native keychain\n"), ExitCode: 1})
}
