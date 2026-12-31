package delivery

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// renderString parses and renders s with no socket resolver.
func renderString(t *testing.T, s string, values map[string]map[string][]byte, root string) string {
	t.Helper()
	tpl, err := parseTemplate(s)
	if err != nil {
		t.Fatalf("parseTemplate(%q): %v", s, err)
	}
	got, err := tpl.render(values, root, nil)
	if err != nil {
		t.Fatalf("render(%q): %v", s, err)
	}
	return got
}

// TestTemplateFieldRef checks that field references render the field's bytes
// as they are, splitting the reference at its first dot.
func TestTemplateFieldRef(t *testing.T) {
	values := map[string]map[string][]byte{
		"gh":  {"login": []byte("octo"), "token": []byte("t0k")},
		"raw": {"bin": {0xff, 0x00, 'x'}},
		"a":   {"b.c": []byte("dotted")},
	}
	cases := []struct{ tpl, want string }{
		{"user=${gh.login}&t=${gh.token}", "user=octo&t=t0k"},
		{"${raw.bin}", "\xff\x00x"},
		{"${a.b.c}", "dotted"},
		{"plain text", "plain text"},
	}
	for _, c := range cases {
		if got := renderString(t, c.tpl, values, ""); got != c.want {
			t.Errorf("render(%q) = %q, want %q", c.tpl, got, c.want)
		}
	}
}

// TestTemplateEncodings checks base64, json and url, and what the encodings'
// parentheses may contain.
func TestTemplateEncodings(t *testing.T) {
	values := map[string]map[string][]byte{
		"c": {"user": []byte("user"), "pass": []byte("pass"), "odd": []byte("a b/c~é\xff-._"), "j": []byte("\"q\" \\ \x01\n\t<tag>&")},
	}
	cases := []struct{ tpl, want string }{
		{"${base64(${c.user}:${c.pass})}", "dXNlcjpwYXNz"},
		{"${base64(a)}", "YQ=="},
		{"${url(${c.odd})}", "a%20b%2Fc~%C3%A9%FF-._"},
		{"${json(${c.j})}", `\"q\" \\ \u0001\n\t<tag>&`},
		{"${url(${root}/a$$b$)c(d)}", "%2Fr%2Fa%24b%29c%28d"},
		{"${json(x}y{z)}", "x}y{z"},
		{"${base64()}", ""},
		{"Basic ${base64(${c.user}:${c.pass})}!", "Basic dXNlcjpwYXNz!"},
	}
	for _, c := range cases {
		if got := renderString(t, c.tpl, values, "/r"); got != c.want {
			t.Errorf("render(%q) = %q, want %q", c.tpl, got, c.want)
		}
	}
}

// TestTemplateRootAndDollar checks ${root}, $$ and that bare parentheses are
// plain text outside a function.
func TestTemplateRootAndDollar(t *testing.T) {
	cases := []struct{ tpl, root, want string }{
		{"${root}/etc/conf", "/home/env", "/home/env/etc/conf"},
		{"${root}/etc/conf", "", "/etc/conf"},
		{"cost $$5 and $$$$${root}", "/r", "cost $5 and $$/r"},
		{"$$$${root}", "/r", "$${root}"},
		{"f(x) (y)", "", "f(x) (y)"},
		{"${root.dir}", "/r", "v"},
	}
	values := map[string]map[string][]byte{"root": {"dir": []byte("v")}}
	for _, c := range cases {
		if got := renderString(t, c.tpl, values, c.root); got != c.want {
			t.Errorf("render(%q, root %q) = %q, want %q", c.tpl, c.root, got, c.want)
		}
	}
}

// TestTemplateSocket checks that ${socket(…)} renders through the callback
// and fails when the callback fails or is nil.
func TestTemplateSocket(t *testing.T) {
	tpl, err := parseTemplate("SSH_AUTH_SOCK=${socket(/run/a$)b.sock)}")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := tpl.sockets(), []string{"/run/a)b.sock"}; !slices.Equal(got, want) {
		t.Errorf("sockets() = %q, want %q", got, want)
	}
	var asked []string
	got, err := tpl.render(nil, "/root", func(p string) (string, error) {
		asked = append(asked, p)
		return "/tmp/agent-1/s", nil
	})
	if err != nil || got != "SSH_AUTH_SOCK=/tmp/agent-1/s" {
		t.Errorf("render = %q, %v, want %q", got, err, "SSH_AUTH_SOCK=/tmp/agent-1/s")
	}
	if !slices.Equal(asked, []string{"/run/a)b.sock"}) {
		t.Errorf("callback asked for %q", asked)
	}

	cause := errors.New("carrier down")
	_, err = tpl.render(nil, "", func(string) (string, error) { return "", cause })
	if !errors.Is(err, cause) {
		t.Errorf("render with a failing callback = %v, want it to wrap %v", err, cause)
	}

	_, err = tpl.render(nil, "", nil)
	if err == nil {
		t.Fatal("render with a nil callback = nil error")
	}
	if errors.Is(err, ErrInvalidPlan) || errors.Is(err, errMissingField) {
		t.Errorf("render with a nil callback = %v, want an internal error", err)
	}
}

// TestTemplateEmptyResult checks that a template may render to the empty
// string.
func TestTemplateEmptyResult(t *testing.T) {
	values := map[string]map[string][]byte{"a": {"f": {}}}
	for _, s := range []string{"", "${a.f}", "${root}", "${base64(${a.f})}"} {
		if got := renderString(t, s, values, ""); got != "" {
			t.Errorf("render(%q) = %q, want empty", s, got)
		}
	}
}

// TestTemplateMissingField checks that a missing alias or field answers
// errMissingField naming them and no value.
func TestTemplateMissingField(t *testing.T) {
	const secret = "s3cr3t-value"
	values := map[string]map[string][]byte{"gh": {"token": []byte(secret)}}
	cases := []struct{ tpl, alias, field string }{
		{"${gh.token}${aws.key}", "aws", "key"},
		{"${gh.token}:${gh.password}", "gh", "password"},
		{"${base64(${gh.token}${gh.user})}", "gh", "user"},
	}
	for _, c := range cases {
		tpl, err := parseTemplate(c.tpl)
		if err != nil {
			t.Fatalf("parseTemplate(%q): %v", c.tpl, err)
		}
		got, err := tpl.render(values, "", nil)
		if !errors.Is(err, errMissingField) {
			t.Errorf("render(%q) = %q, %v, want errMissingField", c.tpl, got, err)
			continue
		}
		if errors.Is(err, ErrInvalidPlan) {
			t.Errorf("render(%q) = %v, matches ErrInvalidPlan", c.tpl, err)
		}
		msg := err.Error()
		if strings.Contains(msg, secret) {
			t.Errorf("render(%q) error %q contains a value", c.tpl, msg)
		}
		if !strings.Contains(msg, c.alias+"."+c.field) {
			t.Errorf("render(%q) error %q does not name %s.%s", c.tpl, msg, c.alias, c.field)
		}
	}
}

// TestTemplateRejectsNestedEncoding checks that an encoding or socket inside
// an encoding's parentheses answers ErrInvalidPlan.
func TestTemplateRejectsNestedEncoding(t *testing.T) {
	for _, s := range []string{
		"${base64(${json(x)})}",
		"${url(a${base64(${a.b})}b)}",
		"${json(${socket(/run/s)})}",
		"${base64(${url(x)})}",
	} {
		if _, err := parseTemplate(s); !errors.Is(err, ErrInvalidPlan) {
			t.Errorf("parseTemplate(%q) = %v, want ErrInvalidPlan", s, err)
		}
	}
}

// TestTemplateSyntaxErrors checks that malformed templates answer
// ErrInvalidPlan naming the offending byte offset.
func TestTemplateSyntaxErrors(t *testing.T) {
	cases := []struct {
		tpl string
		at  int
	}{
		{"${foo(x)}", 0},
		{"a$)b", 1},
		{"ab$", 2},
		{"$x", 0},
		{"x${", 1},
		{"x${a.b", 1},
		{"${base64(abc", 0},
		{"${base64(abc)x}", 0},
		{"${base64(a$xb)}", 10},
		{"${.f}", 0},
		{"${a.}", 0},
		{"${a}", 0},
		{"${}", 0},
		{"${a .b}", 0},
		{"${a.b c}", 0},
		{"${a.b$}", 0},
		{"${a.{b}", 0},
		{"z${socket(${a.b})}", 10},
		{"${socket(/x$y)}", 11},
		{"${socket(/x)", 0},
	}
	for _, c := range cases {
		_, err := parseTemplate(c.tpl)
		if !errors.Is(err, ErrInvalidPlan) {
			t.Errorf("parseTemplate(%q) = %v, want ErrInvalidPlan", c.tpl, err)
			continue
		}
		if want := fmt.Sprintf("byte %d:", c.at); !strings.Contains(err.Error(), want) {
			t.Errorf("parseTemplate(%q) = %v, want it to name %q", c.tpl, err, want)
		}
	}
}

// TestTemplateRefs checks that refs and sockets list references in order of
// first appearance without duplicates, including those inside encodings.
func TestTemplateRefs(t *testing.T) {
	tpl, err := parseTemplate("${b.y}${a.x}${base64(${a.x}${c.z})}${b.y}${socket(/s2)}${socket(/s1)}${socket(/s2)}${root}")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := tpl.refs(), []fieldRef{{"b", "y"}, {"a", "x"}, {"c", "z"}}; !slices.Equal(got, want) {
		t.Errorf("refs() = %v, want %v", got, want)
	}
	if got, want := tpl.sockets(), []string{"/s2", "/s1"}; !slices.Equal(got, want) {
		t.Errorf("sockets() = %q, want %q", got, want)
	}
	plain, err := parseTemplate("no references")
	if err != nil {
		t.Fatal(err)
	}
	if len(plain.refs()) != 0 || len(plain.sockets()) != 0 {
		t.Errorf("plain template refs = %v, sockets = %q, want none", plain.refs(), plain.sockets())
	}
}
