package log

import (
	"slices"
	"strings"
	"sync"
	"testing"
)

// TestURLUserinfoMatcherReportsUserinfoSpans pins the exact span each URL shape reports from after
// "://" to the last "@" of its authority.
func TestURLUserinfoMatcherReportsUserinfoSpans(t *testing.T) {
	match := URLUserinfoMatcher()
	if match == nil {
		t.Fatal("URLUserinfoMatcher returned nil")
	}
	for _, c := range []struct {
		name string
		in   string
		want []Span
	}{
		{
			name: "user and password",
			in:   `https://user:pass@example.com/path`,
			want: []Span{{Start: 8, End: 17}},
		},
		{
			name: "token-only userinfo",
			in:   `https://token@example.com`,
			want: []Span{{Start: 8, End: 13}},
		},
		{
			name: "@ in the password",
			in:   `https://user:p@ss@example.com`,
			want: []Span{{Start: 8, End: 17}},
		},
		{
			name: "quoted URL as url.Error prints it",
			in:   `Get "https://user:pass@example.com/oauth/token": dial tcp: connection refused`,
			want: []Span{{Start: 13, End: 22}},
		},
		{
			name: "two URLs in one string",
			in:   `first https://a:1@one.test then http://b@two.test/x`,
			want: []Span{{Start: 14, End: 17}, {Start: 39, End: 40}},
		},
		{
			name: "scheme with plus",
			in:   `git+ssh://user@host`,
			want: []Span{{Start: 10, End: 14}},
		},
		{
			name: "scheme with dot",
			in:   `a.b://user@host`,
			want: []Span{{Start: 6, End: 10}},
		},
		{
			name: "scheme after leading digits and dot",
			in:   `1.https://u:secret@h`,
			want: []Span{{Start: 10, End: 18}},
		},
		{
			name: "scheme after leading hyphen",
			in:   `-postgres://u:secret@h`,
			want: []Span{{Start: 12, End: 20}},
		},
		{
			name: "scheme after leading digit",
			in:   `1http://user@host`,
			want: []Span{{Start: 8, End: 12}},
		},
		{
			name: "overlapping scheme in the same authority",
			in:   `https://https://u:secret@h/`,
			want: []Span{{Start: 16, End: 24}},
		},
		{
			name: "overlapping scheme ending the first authority",
			in:   `http://hosthttp://u:secret@h`,
			want: []Span{{Start: 18, End: 26}},
		},
		{
			name: "mixed-case scheme",
			in:   `HTTPS://user:pass@host`,
			want: []Span{{Start: 8, End: 17}},
		},
		{
			name: "query ends the authority",
			in:   `https://u:p@host?x=@y#@z`,
			want: []Span{{Start: 8, End: 11}},
		},
		{
			name: "fragment ends the authority",
			in:   `https://user@host#frag@ment`,
			want: []Span{{Start: 8, End: 12}},
		},
		{
			name: "backtick ends the authority",
			in:   "https://user@host`more@rest",
			want: []Span{{Start: 8, End: 12}},
		},
		{
			name: "control byte ends the authority",
			in:   "https://user@host\x00more@rest",
			want: []Span{{Start: 8, End: 12}},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := match(c.in)
			if !slices.Equal(got, c.want) {
				t.Errorf("spans for %q are %v, want %v", c.in, got, c.want)
			}
		})
	}
}

// TestURLUserinfoMatcherReportsNoSpanWithoutValidUserinfo pins the inputs on which URLUserinfoMatcher
// reports nothing: no scheme, a malformed scheme, an authority ending before the "@", and empty
// userinfo.
func TestURLUserinfoMatcherReportsNoSpanWithoutValidUserinfo(t *testing.T) {
	match := URLUserinfoMatcher()
	if match == nil {
		t.Fatal("URLUserinfoMatcher returned nil")
	}
	for _, in := range []string{
		`user@example.com`,
		`https:user@example.com`,
		`://user@host`,
		`1://user@host`,
		`url="https://h"&b=c@d`,
		`https://host/path@file`,
		`https://host?next=user@host`,
		`https://host#user@host`,
		`https://@host/path`,
		`http:///user@host`,
		`ftp://example.com`,
		`://://user@host`,
		``,
	} {
		t.Run(in, func(t *testing.T) {
			if spans := match(in); len(spans) != 0 {
				t.Errorf("%q yielded spans %v, want none", in, spans)
			}
		})
	}
}

// TestBearerTokenMatcherReportsTokenSpans pins the exact token span BearerTokenMatcher reports
// after each accepted spelling, separator and token shape.
func TestBearerTokenMatcherReportsTokenSpans(t *testing.T) {
	match := BearerTokenMatcher()
	if match == nil {
		t.Fatal("BearerTokenMatcher returned nil")
	}
	for _, c := range []struct {
		name string
		in   string
		want []Span
	}{
		{
			name: "Bearer",
			in:   `Bearer abc123`,
			want: []Span{{Start: 7, End: 13}},
		},
		{
			name: "bearer",
			in:   `bearer abc`,
			want: []Span{{Start: 7, End: 10}},
		},
		{
			name: "BEARER",
			in:   `BEARER abc`,
			want: []Span{{Start: 7, End: 10}},
		},
		{
			name: "tab separator",
			in:   "Bearer\tabc",
			want: []Span{{Start: 7, End: 10}},
		},
		{
			name: "several spaces",
			in:   `Bearer  abc`,
			want: []Span{{Start: 8, End: 11}},
		},
		{
			name: "trailing padding",
			in:   `Bearer abc==`,
			want: []Span{{Start: 7, End: 12}},
		},
		{
			name: "full token alphabet",
			in:   `Bearer a-b.c_d~e+f/g==`,
			want: []Span{{Start: 7, End: 22}},
		},
		{
			name: "equals in the middle ends the token",
			in:   `Bearer abc=def`,
			want: []Span{{Start: 7, End: 11}},
		},
		{
			name: "after a header name",
			in:   `Authorization: Bearer tok`,
			want: []Span{{Start: 22, End: 25}},
		},
		{
			name: "preceded by equals",
			in:   `x=Bearer tok`,
			want: []Span{{Start: 9, End: 12}},
		},
		{
			name: "preceded by underscore",
			in:   `_Bearer tok`,
			want: []Span{{Start: 8, End: 11}},
		},
		{
			name: "preceded by open parenthesis",
			in:   `(Bearer tok)`,
			want: []Span{{Start: 8, End: 11}},
		},
		{
			name: "prose word after Bearer",
			in:   `Bearer header`,
			want: []Span{{Start: 7, End: 13}},
		},
		{
			name: "repeated Bearer after a header",
			in:   `Authorization: Bearer Bearer secret123`,
			want: []Span{{Start: 22, End: 28}, {Start: 29, End: 38}},
		},
		{
			name: "repeated Bearer in another case",
			in:   `bearer BEARER secret123`,
			want: []Span{{Start: 7, End: 13}, {Start: 14, End: 23}},
		},
		{
			name: "two tokens",
			in:   "\"Bearer one and bearer\ttwo\"",
			want: []Span{{Start: 8, End: 11}, {Start: 23, End: 26}},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := match(c.in)
			if !slices.Equal(got, c.want) {
				t.Errorf("spans for %q are %v, want %v", c.in, got, c.want)
			}
		})
	}
}

// TestBearerTokenMatcherReportsNoSpanWithoutToken pins the inputs on which BearerTokenMatcher
// reports nothing: a letter or digit before "bearer", no separator, and no token after the
// separator.
func TestBearerTokenMatcherReportsNoSpanWithoutToken(t *testing.T) {
	match := BearerTokenMatcher()
	if match == nil {
		t.Fatal("BearerTokenMatcher returned nil")
	}
	for _, in := range []string{
		`xBearer abc`,
		`1Bearer abc`,
		`Bearerabc`,
		`Bearer:abc`,
		`Bearer`,
		`Bearer `,
		"Bearer\t",
		"Bearer\nabc",
		`nothing here`,
		`unbearable`,
		``,
	} {
		t.Run(in, func(t *testing.T) {
			if spans := match(in); len(spans) != 0 {
				t.Errorf("%q yielded spans %v, want none", in, spans)
			}
		})
	}
}

// TestKeyValueMatcherReportsValueSpans pins the exact value span KeyValueMatcher reports for a
// matching key whole and ASCII case-insensitively.
func TestKeyValueMatcherReportsValueSpans(t *testing.T) {
	for _, c := range []struct {
		name string
		keys []string
		in   string
		want []Span
	}{
		{
			name: "query string",
			keys: []string{"token"},
			in:   `GET /callback?token=s3cr3t&state=ok`,
			want: []Span{{Start: 20, End: 26}},
		},
		{
			name: "logfmt pair",
			keys: []string{"token"},
			in:   `level=info token=secret msg=hi`,
			want: []Span{{Start: 17, End: 23}},
		},
		{
			name: "mixed-case key",
			keys: []string{"token"},
			in:   `ToKeN=abc`,
			want: []Span{{Start: 6, End: 9}},
		},
		{
			name: "given key in upper case",
			keys: []string{"TOKEN"},
			in:   `token=abc`,
			want: []Span{{Start: 6, End: 9}},
		},
		{
			name: "key trimmed of surrounding whitespace",
			keys: []string{"  token\t"},
			in:   `token=abc`,
			want: []Span{{Start: 6, End: 9}},
		},
		{
			name: "key with digits, underscore and hyphen",
			keys: []string{"api-key_2"},
			in:   `api-key_2=value&x=1`,
			want: []Span{{Start: 10, End: 15}},
		},
		{
			name: "two pairs with the same key",
			keys: []string{"token"},
			in:   `token=a&token=b`,
			want: []Span{{Start: 6, End: 7}, {Start: 14, End: 15}},
		},
		{
			name: "value holding equals",
			keys: []string{"token"},
			in:   `token=a=b`,
			want: []Span{{Start: 6, End: 9}},
		},
		{
			name: "suffix after a dot",
			keys: []string{"password"},
			in:   `db.password=hunter2&x=1`,
			want: []Span{{Start: 12, End: 19}},
		},
		{
			name: "semicolon ends the value",
			keys: []string{"token"},
			in:   `token=abc;next=1`,
			want: []Span{{Start: 6, End: 9}},
		},
		{
			name: "quote ends the value",
			keys: []string{"token"},
			in:   `token=abc"rest`,
			want: []Span{{Start: 6, End: 9}},
		},
		{
			name: "space ends the value",
			keys: []string{"token"},
			in:   `token=abc def`,
			want: []Span{{Start: 6, End: 9}},
		},
		{
			name: "vertical tab ends the value",
			keys: []string{"token"},
			in:   "token=abc\vnext=1",
			want: []Span{{Start: 6, End: 9}},
		},
		{
			name: "form feed ends the value",
			keys: []string{"token"},
			in:   "token=abc\fnext=1",
			want: []Span{{Start: 6, End: 9}},
		},
		{
			name: "several given keys",
			keys: []string{"token", "password"},
			in:   `password=pw`,
			want: []Span{{Start: 9, End: 11}},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			match := KeyValueMatcher(c.keys...)
			if match == nil {
				t.Fatal("KeyValueMatcher returned nil")
			}
			got := match(c.in)
			if !slices.Equal(got, c.want) {
				t.Errorf("spans for %q are %v, want %v", c.in, got, c.want)
			}
		})
	}
}

// TestKeyValueMatcherReportsNoSpanWithoutMatchingPair pins the inputs on which KeyValueMatcher
// reports nothing: a longer key run, an empty or quoted value, and a pair whose key was not given.
func TestKeyValueMatcherReportsNoSpanWithoutMatchingPair(t *testing.T) {
	match := KeyValueMatcher("token", "secret")
	if match == nil {
		t.Fatal("KeyValueMatcher returned nil")
	}
	for _, in := range []string{
		`secretary=abc`,
		`mytoken=abc`,
		`token=`,
		`token=&x=1`,
		`token="abc"`,
		`other=abc`,
		`token`,
		`=abc`,
		`token= abc`,
		``,
	} {
		t.Run(in, func(t *testing.T) {
			if spans := match(in); len(spans) != 0 {
				t.Errorf("%q yielded spans %v, want none", in, spans)
			}
		})
	}
}

// TestKeyValueMatcherPanicsOnUnusableKey pins that KeyValueMatcher rejects a missing or unusable key
// at the call site, naming the argument position and what a key may hold.
func TestKeyValueMatcherPanicsOnUnusableKey(t *testing.T) {
	const allowed = "ASCII letters, digits, '_' and '-'"
	for _, c := range []struct {
		name      string
		keys      []string
		wantIndex string
	}{
		{name: "no key", keys: nil, wantIndex: ""},
		{name: "empty key", keys: []string{""}, wantIndex: "[0]"},
		{name: "blank key", keys: []string{" \t\n"}, wantIndex: "[0]"},
		{name: "dot in key", keys: []string{"a.b"}, wantIndex: "[0]"},
		{name: "equals in key", keys: []string{"a=b"}, wantIndex: "[0]"},
		{name: "space inside key", keys: []string{"a b"}, wantIndex: "[0]"},
		{name: "non-ASCII byte in key", keys: []string{"kéy"}, wantIndex: "[0]"},
		{name: "later argument", keys: []string{"token", "bad.key"}, wantIndex: "[1]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := panicText(t, func() { KeyValueMatcher(c.keys...) })
			if !strings.Contains(got, "KeyValueMatcher") {
				t.Errorf("the panic reads %q, want it to name KeyValueMatcher", got)
			}
			if c.wantIndex != "" && !strings.Contains(got, c.wantIndex) {
				t.Errorf("the panic reads %q, want it to name argument %s", got, c.wantIndex)
			}
			if !strings.Contains(got, allowed) {
				t.Errorf("the panic reads %q, want it to say a key may hold only %s", got, allowed)
			}
		})
	}
}

// TestUserinfoBearerAndKeyValueMatcherConstructorsChangeNothing pins that building each matcher
// leaves the process rule set untouched and still in force.
func TestUserinfoBearerAndKeyValueMatcherConstructorsChangeNothing(t *testing.T) {
	isolateRules(t)
	before := rules.Load()
	matchers := []Matcher{
		URLUserinfoMatcher(),
		BearerTokenMatcher(),
		KeyValueMatcher("token"),
	}
	const sample = `https://user:pass@host token=secret Bearer abc`
	for i, match := range matchers {
		if match == nil {
			t.Fatalf("constructor %d returned a nil matcher", i)
		}
		if got := match(sample); len(got) == 0 {
			t.Errorf("constructor %d reported no span for %q", i, sample)
		}
	}
	if after := rules.Load(); after != before {
		t.Errorf("building the matchers replaced the rule set: %p -> %p", before, after)
	}
	if got := len(currentRules().patterns); got != 0 {
		t.Errorf("building the matchers registered %d patterns, want none", got)
	}
	if got := RedactString(sample); got != sample {
		t.Errorf("RedactString(%q) returned %q without a registration", sample, got)
	}
}

// TestUserinfoBearerAndKeyValueMatchersAreConcurrencySafe pins that each matcher reports the same
// spans when called from several goroutines at once.
func TestUserinfoBearerAndKeyValueMatchersAreConcurrencySafe(t *testing.T) {
	const goroutines = 8
	const rounds = 50
	for _, c := range []struct {
		name  string
		match Matcher
		in    string
		want  []Span
	}{
		{
			name:  "URLUserinfoMatcher",
			match: URLUserinfoMatcher(),
			in:    `https://user:pass@example.com/path`,
			want:  []Span{{Start: 8, End: 17}},
		},
		{
			name:  "BearerTokenMatcher",
			match: BearerTokenMatcher(),
			in:    `Bearer abc123`,
			want:  []Span{{Start: 7, End: 13}},
		},
		{
			name:  "KeyValueMatcher",
			match: KeyValueMatcher("token"),
			in:    `token=secret&next=1`,
			want:  []Span{{Start: 6, End: 12}},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			var wg sync.WaitGroup
			for range goroutines {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for range rounds {
						if got := c.match(c.in); !slices.Equal(got, c.want) {
							t.Errorf("spans for %q are %v, want %v", c.in, got, c.want)
						}
					}
				}()
			}
			wg.Wait()
		})
	}
}
