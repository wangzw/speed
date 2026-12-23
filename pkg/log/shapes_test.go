package log

import (
	"bytes"
	"fmt"
	"log/slog"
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

var bearerTokenSpanCases = []struct {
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
		name: "equals in the middle stays in the token",
		in:   `Bearer abc=def`,
		want: []Span{{Start: 7, End: 14}},
	},
	{
		name: "leading equals",
		in:   `Bearer =abc`,
		want: []Span{{Start: 7, End: 11}},
	},
	{
		name: "equals around the token",
		in:   `Bearer ==abc==`,
		want: []Span{{Start: 7, End: 14}},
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
}

var bearerTokenNoSpanInputs = []string{
	`xBearer abc`,
	`1Bearer abc`,
	`Bearerabc`,
	`Bearer:abc`,
	`Bearer`,
	`Bearer `,
	"Bearer\t",
	"Bearer\nabc",
	`Bearer ===`,
	`Bearer =`,
	`nothing here`,
	`unbearable`,
	``,
}

// TestBearerTokenMatcherReportsTokenSpans pins the exact token span BearerTokenMatcher reports
// after each accepted spelling, separator and token shape.
func TestBearerTokenMatcherReportsTokenSpans(t *testing.T) {
	match := BearerTokenMatcher()
	if match == nil {
		t.Fatal("BearerTokenMatcher returned nil")
	}
	for _, c := range bearerTokenSpanCases {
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
	for _, in := range bearerTokenNoSpanInputs {
		t.Run(in, func(t *testing.T) {
			if spans := match(in); len(spans) != 0 {
				t.Errorf("%q yielded spans %v, want none", in, spans)
			}
		})
	}
}

// TestBearerTokenMatcherEqualsAuthSchemeMatcherBearer pins that BearerTokenMatcher reports exactly
// what AuthSchemeMatcher("Bearer") reports on every input of the Bearer tables.
func TestBearerTokenMatcherEqualsAuthSchemeMatcherBearer(t *testing.T) {
	bearer := BearerTokenMatcher()
	scheme := AuthSchemeMatcher("Bearer")
	for _, c := range bearerTokenSpanCases {
		t.Run("span/"+c.name, func(t *testing.T) {
			got := bearer(c.in)
			if want := scheme(c.in); !slices.Equal(got, want) {
				t.Errorf("spans for %q are %v from BearerTokenMatcher and %v from AuthSchemeMatcher(Bearer), want all equal", c.in, got, want)
			}
		})
	}
	for _, in := range bearerTokenNoSpanInputs {
		t.Run("none/"+in, func(t *testing.T) {
			got := bearer(in)
			if want := scheme(in); !slices.Equal(got, want) {
				t.Errorf("spans for %q are %v from BearerTokenMatcher and %v from AuthSchemeMatcher(Bearer), want all equal", in, got, want)
			}
		})
	}
}

// TestAuthSchemeMatcherReportsTokenSpans pins the exact token span AuthSchemeMatcher reports after
// each accepted scheme spelling, separator and token shape.
func TestAuthSchemeMatcherReportsTokenSpans(t *testing.T) {
	for _, c := range []struct {
		name    string
		schemes []string
		in      string
		want    []Span
	}{
		{
			name:    "Basic credential",
			schemes: []string{"Basic"},
			in:      `Authorization: Basic dXNlcjpwYXNz`,
			want:    []Span{{Start: 21, End: 33}},
		},
		{
			name:    "lower-case scheme in text",
			schemes: []string{"Basic"},
			in:      `basic abc`,
			want:    []Span{{Start: 6, End: 9}},
		},
		{
			name:    "upper-case scheme in text",
			schemes: []string{"Basic"},
			in:      `BASIC abc`,
			want:    []Span{{Start: 6, End: 9}},
		},
		{
			name:    "tab separator",
			schemes: []string{"Basic"},
			in:      "Basic\tabc",
			want:    []Span{{Start: 6, End: 9}},
		},
		{
			name:    "scheme trimmed of surrounding whitespace",
			schemes: []string{" basic "},
			in:      `Basic abc`,
			want:    []Span{{Start: 6, End: 9}},
		},
		{
			name:    "two schemes both present",
			schemes: []string{"Basic", "Bearer"},
			in:      `bearer Basic abc`,
			want:    []Span{{Start: 7, End: 12}, {Start: 13, End: 16}},
		},
		{
			name:    "scheme holding non-letter token byte",
			schemes: []string{"X-API-Key"},
			in:      `X-API-Key abc`,
			want:    []Span{{Start: 10, End: 13}},
		},
		{
			name:    "overlaps an occurrence that did not match",
			schemes: []string{"!!"},
			in:      `!!! tok`,
			want:    []Span{{Start: 4, End: 7}},
		},
		{
			name:    "shorter scheme is a suffix of the longer",
			schemes: []string{"X-Token", "Token"},
			in:      `X-Token secret123`,
			want:    []Span{{Start: 8, End: 17}},
		},
		{
			name:    "longer scheme before its suffix",
			schemes: []string{"Token", "X-Token"},
			in:      `X-Token secret123`,
			want:    []Span{{Start: 8, End: 17}},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			match := AuthSchemeMatcher(c.schemes...)
			if match == nil {
				t.Fatal("AuthSchemeMatcher returned nil")
			}
			got := match(c.in)
			if !slices.Equal(got, c.want) {
				t.Errorf("spans for %q are %v, want %v", c.in, got, c.want)
			}
		})
	}
}

// TestAuthSchemeMatcherMasksBasicCredential pins the masked text RedactWith writes for a credential
// following a scheme other than Bearer.
func TestAuthSchemeMatcherMasksBasicCredential(t *testing.T) {
	in := `Authorization: Basic dXNlcjpwYXNz`
	got := RedactWith(in, AuthSchemeMatcher("Basic"))
	const want = `Authorization: Basic [REDACTED]`
	if got != want {
		t.Errorf("RedactWith(%q) = %q, want %q", in, got, want)
	}
}

// TestAuthSchemeMatcherReportsNoSpanWithoutToken pins the inputs on which AuthSchemeMatcher reports
// nothing: no leading boundary, no separator, a line break, no token, an all-equals token, or
// another scheme.
func TestAuthSchemeMatcherReportsNoSpanWithoutToken(t *testing.T) {
	for _, c := range []struct {
		name    string
		schemes []string
		in      string
	}{
		{name: "letter before scheme", schemes: []string{"Basic"}, in: `xBasic abc`},
		{name: "scheme runs into the next word", schemes: []string{"Basic"}, in: `Basicabc`},
		{name: "nothing after scheme", schemes: []string{"Basic"}, in: `Basic`},
		{name: "trailing space after scheme", schemes: []string{"Basic"}, in: `Basic `},
		{name: "line break does not separate", schemes: []string{"Basic"}, in: "Basic\nabc"},
		{name: "all-equals token", schemes: []string{"Basic"}, in: `Basic ===`},
		{name: "single-equals token", schemes: []string{"Basic"}, in: `Basic =`},
		{name: "other scheme", schemes: []string{"Basic"}, in: `Bearer abc`},
		{name: "empty", schemes: []string{"Basic"}, in: ``},
	} {
		t.Run(c.name, func(t *testing.T) {
			match := AuthSchemeMatcher(c.schemes...)
			if spans := match(c.in); len(spans) != 0 {
				t.Errorf("%q yielded spans %v, want none", c.in, spans)
			}
		})
	}
}

// TestAuthSchemeMatcherPanicsOnUnusableScheme pins that AuthSchemeMatcher rejects a missing or
// unusable scheme name at the call site, naming the argument position, for a bad byte the name,
// and what a scheme name may hold.
func TestAuthSchemeMatcherPanicsOnUnusableScheme(t *testing.T) {
	const allowed = "A scheme name may hold only ASCII letters, digits and !#$%&'*+-.^_`|~"
	for _, c := range []struct {
		name      string
		schemes   []string
		wantIndex string
		wantName  string
	}{
		{name: "no scheme", schemes: nil, wantIndex: ""},
		{name: "empty scheme", schemes: []string{""}, wantIndex: "[0]"},
		{name: "blank scheme", schemes: []string{"  "}, wantIndex: "[0]"},
		{name: "space inside scheme", schemes: []string{"Bea rer"}, wantIndex: "[0]", wantName: `"Bea rer"`},
		{name: "colon in scheme", schemes: []string{"Bearer:"}, wantIndex: "[0]", wantName: `"Bearer:"`},
		{name: "equals in scheme", schemes: []string{"Basic="}, wantIndex: "[0]", wantName: `"Basic="`},
		{name: "quote in scheme", schemes: []string{`a"b`}, wantIndex: "[0]", wantName: `"a\"b"`},
		{name: "non-ASCII byte in scheme", schemes: []string{"Bé"}, wantIndex: "[0]", wantName: `"Bé"`},
		{name: "later argument", schemes: []string{"Basic", "Bea rer"}, wantIndex: "[1]", wantName: `"Bea rer"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := panicText(t, func() { AuthSchemeMatcher(c.schemes...) })
			if !strings.HasPrefix(got, "log: AuthSchemeMatcher") {
				t.Errorf("the panic reads %q, want it to start with log: AuthSchemeMatcher", got)
			}
			if c.wantIndex != "" && !strings.Contains(got, c.wantIndex) {
				t.Errorf("the panic reads %q, want it to name argument %s", got, c.wantIndex)
			}
			if c.wantName != "" && !strings.Contains(got, c.wantName) {
				t.Errorf("the panic reads %q, want it to name %s", got, c.wantName)
			}
			if !strings.Contains(got, allowed) {
				t.Errorf("the panic reads %q, want it to say %q", got, allowed)
			}
		})
	}
}

// TestAuthSchemeMatcherDoesNotAllocateWithoutMatch pins that AuthSchemeMatcher allocates nothing on
// a value for which it reports no span.
func TestAuthSchemeMatcherDoesNotAllocateWithoutMatch(t *testing.T) {
	match := AuthSchemeMatcher("Basic", "Bearer")
	const in = `no authenticated value here`
	if spans := match(in); len(spans) != 0 {
		t.Fatalf("spans for %q are %v, want none", in, spans)
	}
	if allocs := testing.AllocsPerRun(100, func() { _ = match(in) }); allocs != 0 {
		t.Errorf("%d allocations per match on a value with no match, want 0", int(allocs))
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
			name: "quoted value",
			keys: []string{"token"},
			in:   `token="abc"`,
			want: []Span{{Start: 7, End: 10}},
		},
		{
			name: "quoted value with a space",
			keys: []string{"password", "token"},
			in:   `password="secret value" level=info`,
			want: []Span{{Start: 10, End: 22}},
		},
		{
			name: "unclosed quoted value",
			keys: []string{"token"},
			in:   `token="abc`,
			want: []Span{{Start: 7, End: 10}},
		},
		{
			name: "resume after the closing quote",
			keys: []string{"token"},
			in:   `token="token=x" y`,
			want: []Span{{Start: 7, End: 14}},
		},
		{
			name: "single quotes are not quotes",
			keys: []string{"token"},
			in:   `token='a b'`,
			want: []Span{{Start: 6, End: 8}},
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
// reports nothing: a longer key run, an empty value, forms still outside its coverage, and a pair
// whose key was not given.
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
		`token=""`,
		`token="`,
		`token = abc`,
		`token: abc`,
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

// TestKeyValueMatcherMasksQuotedValues pins the masked text RedactWith writes for quoted values:
// a value with a space, the %q form with an escaped quote and backslash, and an unclosed quote.
func TestKeyValueMatcherMasksQuotedValues(t *testing.T) {
	match := KeyValueMatcher("password", "token")
	for _, c := range []struct {
		name string
		in   string
		want string
	}{
		{
			name: "quoted value with a space",
			in:   `password="secret value" level=info`,
			want: `password="[REDACTED]" level=info`,
		},
		{
			name: "percent q form",
			in:   fmt.Sprintf("password=%q next=1", "a\"b\\"),
			want: `password="[REDACTED]" next=1`,
		},
		{
			name: "unclosed quoted value",
			in:   `token="abc`,
			want: `token="[REDACTED]`,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := RedactWith(c.in, match); got != c.want {
				t.Errorf("RedactWith(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestKeyValueMatcherMasksSlogTextValues pins that KeyValueMatcher masks both quoted and unquoted
// values in a line written by slog's text handler, leaving every other byte unchanged.
func TestKeyValueMatcherMasksSlogTextValues(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	logger.Info("request", "password", `secret "v" \x`, "token", "plain")
	line := buf.String()
	const pairs = `password="secret \"v\" \\x" token=plain`
	if !strings.Contains(line, pairs) {
		t.Fatalf("the slog text line %q does not contain %q", line, pairs)
	}
	want := strings.Replace(line, pairs, `password="[REDACTED]" token=[REDACTED]`, 1)
	if got := RedactWith(line, KeyValueMatcher("password", "token")); got != want {
		t.Errorf("RedactWith(%q) = %q, want %q", line, got, want)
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
		AuthSchemeMatcher("Basic", "Bearer"),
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
			name:  "AuthSchemeMatcher",
			match: AuthSchemeMatcher("Basic", "Bearer"),
			in:    `Basic abc`,
			want:  []Span{{Start: 6, End: 9}},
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
