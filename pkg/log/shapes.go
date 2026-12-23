package log

import (
	"fmt"
	"strings"
)

// URLUserinfoMatcher returns a Matcher reporting the userinfo of each URL that carries an
// authority after a scheme: the span runs from after "://" to the last '@' of the authority and is
// reported only when non-empty. The scheme is the contiguous run of ASCII letters, digits, '+',
// '-', '.' ending at "://", taken from its first ASCII letter on; digits, '+', '-', '.' before that
// letter do not affect the match, and the run must contain an ASCII letter. The authority ends at
// the first '/', '?', '#', ASCII whitespace or control byte, '"', '<', '>', '`', or the end of the
// value. A "://" inside a matched authority starts another URL, so a repeated scheme still has its
// password masked. It registers nothing, reads and modifies no rule set, holds no mutable state,
// and is safe for concurrent use.
func URLUserinfoMatcher() Matcher {
	return func(value string) []Span {
		var spans []Span
		for from := 0; from < len(value); {
			rel := strings.Index(value[from:], "://")
			if rel < 0 {
				break
			}
			at := from + rel
			schemeStart := at
			for schemeStart > 0 && isSchemeByte(value[schemeStart-1]) {
				schemeStart--
			}
			for schemeStart < at && !isASCIILetter(value[schemeStart]) {
				schemeStart++
			}
			if schemeStart == at {
				from = at + 1
				continue
			}
			authorityStart := at + 3
			end := authorityStart
			for end < len(value) && !isAuthorityEnd(value[end]) {
				end++
			}
			if last := strings.LastIndexByte(value[authorityStart:end], '@'); last > 0 {
				spans = append(spans, Span{Start: authorityStart, End: authorityStart + last})
			}
			from = authorityStart
		}
		return spans
	}
}

const schemeNameRule = "A scheme name may hold only ASCII letters, digits and !#$%&'*+-.^_`|~"

// AuthSchemeMatcher returns a Matcher reporting the credentials following any of the given
// authentication schemes. Each scheme name is trimmed of surrounding whitespace and may hold only
// RFC 9110 token characters: ASCII letters, digits and !#$%&'*+-.^_`|~. It panics when no scheme is
// given, a name is empty after trimming, or a name holds another byte, naming the argument index,
// and for a bad byte the name, and stating what a scheme name may hold. In the text a scheme name
// matches ASCII case-insensitively where the byte before it is not an ASCII letter or digit, or it
// starts the value, and one or more spaces or tabs follow it; a line break does not separate. The
// token is the following run of ASCII letters, digits, '-', '.', '_', '~', '+', '/' and '=', with
// '=' allowed anywhere; it is reported when it holds at least one byte other than '=', so a run of
// '=' alone or no run reports nothing. Only the token is reported, never the scheme name or the
// separator, and there is no prose allow-list. Every occurrence that meets these conditions is
// reported, including one that starts inside a matched token (so a repeated scheme prefix still
// has the token after it masked) and one overlapping an occurrence that did not match, in
// ascending order of Start. Credentials written as an auth-param list (Digest username="…",
// response="…") are covered only as far as the token bytes directly after the scheme name; for the
// parameter values use KeyValueMatcher. It registers nothing, reads and modifies no rule set, holds
// no mutable state, is safe for concurrent use, and allocates nothing on a value it reports nothing
// for.
func AuthSchemeMatcher(schemes ...string) Matcher {
	if len(schemes) == 0 {
		panic("log: AuthSchemeMatcher: no scheme given. " + schemeNameRule)
	}
	folded := make([]string, len(schemes))
	for i, raw := range schemes {
		scheme := strings.TrimSpace(raw)
		if scheme == "" {
			panic(fmt.Sprintf("log: AuthSchemeMatcher[%d]: the scheme name is empty after trimming whitespace. %s", i, schemeNameRule))
		}
		for j := 0; j < len(scheme); j++ {
			if !isSchemeTokenByte(scheme[j]) {
				panic(fmt.Sprintf("log: AuthSchemeMatcher[%d]: the scheme name %q holds a byte outside ASCII "+
					"letters, digits and !#$%%&'*+-.^_`|~. %s", i, scheme, schemeNameRule))
			}
		}
		folded[i] = strings.ToLower(scheme)
	}
	return func(value string) []Span {
		var spans []Span
		for at := 0; at < len(value); at++ {
			for _, scheme := range folded {
				if at+len(scheme) > len(value) || !equalFoldASCII(value[at:at+len(scheme)], scheme) {
					continue
				}
				if at > 0 && isASCIILetterOrDigit(value[at-1]) {
					continue
				}
				pos := at + len(scheme)
				separator := pos
				for pos < len(value) && (value[pos] == ' ' || value[pos] == '\t') {
					pos++
				}
				if pos == separator {
					continue
				}
				tokenStart := pos
				hasNonEquals := false
				for pos < len(value) && isAuthTokenByte(value[pos]) {
					if value[pos] != '=' {
						hasNonEquals = true
					}
					pos++
				}
				if pos == tokenStart || !hasNonEquals {
					continue
				}
				if n := len(spans); n > 0 && spans[n-1].Start == tokenStart && spans[n-1].End == pos {
					break
				}
				spans = append(spans, Span{Start: tokenStart, End: pos})
				break
			}
		}
		return spans
	}
}

// BearerTokenMatcher returns a Matcher reporting the token following the "Bearer" scheme (RFC
// 6750), equivalent to AuthSchemeMatcher("Bearer").
func BearerTokenMatcher() Matcher {
	return AuthSchemeMatcher("Bearer")
}

// KeyValueMatcher returns a Matcher reporting the value of each key=value pair whose key, the
// longest run of ASCII letters, digits, '_' and '-' directly before '=', is one of keys after
// trimming surrounding whitespace, compared whole and ASCII case-insensitively. It panics when no
// key is given or a key is empty or holds another byte, naming the argument index and what a key
// may hold. A value whose first byte is not '"' runs from after '=' to the first '&', ';', '"',
// ASCII whitespace, or the end of the value. A value whose first byte is '"' runs from after that
// quote to the next '"' not escaped by a backslash, exclusive; a backslash escapes the one byte
// after it, so \" and \\ stay inside, and with no closing quote the value runs to the end. The
// quotes are never part of the span, and an empty quoted value ("", or a lone '"' at the end)
// reports nothing. Scanning resumes after the closing quote, at the end when unclosed, so an '='
// inside a reported quoted value starts no second span. Either value is reported only when
// non-empty. It covers neither a single-quoted value, the key: value form, nor whitespace around
// '='. A quoted value whose quotes an outer quoting escaped again, such as password=\"…\" inside a
// %q or JSON string, is not covered. It registers nothing, reads and modifies no rule set, holds no
// mutable state, and is safe for concurrent use.
func KeyValueMatcher(keys ...string) Matcher {
	if len(keys) == 0 {
		panic("log: KeyValueMatcher: no key given. A key name may hold only ASCII letters, digits, '_' and '-'")
	}
	folded := make(map[string]struct{}, len(keys))
	for i, raw := range keys {
		key := strings.TrimSpace(raw)
		if key == "" {
			panic(fmt.Sprintf("log: KeyValueMatcher[%d]: the key name is empty after trimming whitespace. "+
				"A key name may hold only ASCII letters, digits, '_' and '-'", i))
		}
		for j := 0; j < len(key); j++ {
			if !isKeyByte(key[j]) {
				panic(fmt.Sprintf("log: KeyValueMatcher[%d]: the key name %q holds a byte outside ASCII "+
					"letters, digits, '_' and '-'. A key name may hold only ASCII letters, digits, '_' and '-'", i, key))
			}
		}
		folded[strings.ToLower(key)] = struct{}{}
	}
	return func(value string) []Span {
		var spans []Span
		for from := 0; from < len(value); {
			rel := strings.IndexByte(value[from:], '=')
			if rel < 0 {
				break
			}
			eq := from + rel
			from = eq + 1
			keyStart := eq
			for keyStart > 0 && isKeyByte(value[keyStart-1]) {
				keyStart--
			}
			if keyStart == eq {
				continue
			}
			if _, ok := folded[strings.ToLower(value[keyStart:eq])]; !ok {
				continue
			}
			if from < len(value) && value[from] == '"' {
				start := from + 1
				end := start
				closed := false
				for end < len(value) {
					if value[end] == '\\' {
						if end+1 < len(value) {
							end += 2
							continue
						}
						end++
						break
					}
					if value[end] == '"' {
						closed = true
						break
					}
					end++
				}
				if end != start {
					spans = append(spans, Span{Start: start, End: end})
				}
				if closed {
					from = end + 1
				} else {
					from = end
				}
				continue
			}
			end := from
			for end < len(value) && !isKeyValueEnd(value[end]) {
				end++
			}
			if end == from {
				continue
			}
			spans = append(spans, Span{Start: from, End: end})
			from = end
		}
		return spans
	}
}

func isSchemeByte(b byte) bool {
	return isASCIILetterOrDigit(b) || b == '+' || b == '-' || b == '.'
}

func isSchemeTokenByte(b byte) bool {
	if isASCIILetterOrDigit(b) {
		return true
	}
	switch b {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	}
	return false
}

func isAuthTokenByte(b byte) bool {
	return isASCIILetterOrDigit(b) || b == '-' || b == '.' || b == '_' || b == '~' || b == '+' || b == '/' || b == '='
}

func isKeyByte(b byte) bool {
	return isASCIILetterOrDigit(b) || b == '_' || b == '-'
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isASCIILetterOrDigit(b byte) bool {
	return isASCIILetter(b) || isASCIIDigit(b)
}

func isAuthorityEnd(b byte) bool {
	switch b {
	case '/', '?', '#', '"', '<', '>', '`':
		return true
	}
	return b <= ' ' || b == 0x7f
}

func isKeyValueEnd(b byte) bool {
	switch b {
	case '&', ';', '"':
		return true
	}
	return isASCIIWhitespace(b)
}

func isASCIIWhitespace(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	}
	return false
}

func equalFoldASCII(s, needle string) bool {
	for i := 0; i < len(needle); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != needle[i] {
			return false
		}
	}
	return true
}
