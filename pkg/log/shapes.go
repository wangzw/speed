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

// BearerTokenMatcher returns a Matcher reporting the token following "Bearer", matched ASCII
// case-insensitively, where the byte before "Bearer" is not an ASCII letter or digit (or "Bearer"
// starts the value) and one or more spaces or tabs separate it from the token. The token is the
// following non-empty run of ASCII letters, digits, '-', '.', '_', '~', '+', '/', plus any '='
// directly after it; only the token is reported, never "Bearer" or the separator. A "Bearer" at
// the start of a matched token starts another match, so a repeated "Bearer" prefix still has the
// token after it masked. It registers nothing, reads and modifies no rule set, holds no mutable
// state, and is safe for concurrent use.
func BearerTokenMatcher() Matcher {
	const keyword = "bearer"
	return func(value string) []Span {
		var spans []Span
		for from := 0; from < len(value); {
			at := indexFoldASCII(value, keyword, from)
			if at < 0 {
				break
			}
			if at > 0 && isASCIILetterOrDigit(value[at-1]) {
				from = at + len(keyword)
				continue
			}
			pos := at + len(keyword)
			separator := pos
			for pos < len(value) && (value[pos] == ' ' || value[pos] == '\t') {
				pos++
			}
			if pos == separator {
				from = at + len(keyword)
				continue
			}
			tokenStart := pos
			for pos < len(value) && isBearerTokenByte(value[pos]) {
				pos++
			}
			if pos == tokenStart {
				from = at + len(keyword)
				continue
			}
			for pos < len(value) && value[pos] == '=' {
				pos++
			}
			spans = append(spans, Span{Start: tokenStart, End: pos})
			from = tokenStart
		}
		return spans
	}
}

// KeyValueMatcher returns a Matcher reporting the value of each key=value pair whose key, the
// longest run of ASCII letters, digits, '_' and '-' directly before '=', is one of keys after
// trimming surrounding whitespace, compared whole and ASCII case-insensitively. It panics when no
// key is given or a key is empty or holds another byte, naming the argument index and what a key
// may hold. The value runs from after '=' to the first '&', ';', '"', ASCII whitespace, or the end
// of the value and is reported only when non-empty. It covers neither a quoted value (key="…") nor
// the key: value form. It registers nothing, reads and modifies no rule set, holds no mutable
// state, and is safe for concurrent use.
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

func isBearerTokenByte(b byte) bool {
	return isASCIILetterOrDigit(b) || b == '-' || b == '.' || b == '_' || b == '~' || b == '+' || b == '/'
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

func indexFoldASCII(s, needle string, from int) int {
	for at := from; at+len(needle) <= len(s); at++ {
		if equalFoldASCII(s[at:at+len(needle)], needle) {
			return at
		}
	}
	return -1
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
