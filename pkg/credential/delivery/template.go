package delivery

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// errMissingField means a template references an alias or field the values do
// not have; the caller treats the alias as missing-field.
var errMissingField = errors.New("delivery: missing field")

// template is a parsed Item.Value or Route.Slots template.
type template struct {
	parts []part
}

// fieldRef is a ${alias.field} reference.
type fieldRef struct{ Alias, Field string }

type partKind int

const (
	partText partKind = iota
	partField
	partRoot
	partSocket
	partEncode
)

// part is one element of a template. text is the literal of partText and the
// helper path of partSocket; encode and inner belong to partEncode.
type part struct {
	kind   partKind
	text   string
	ref    fieldRef
	encode func(string) string
	inner  []part
}

var encodings = map[string]func(string) string{
	"base64": encodeBase64,
	"json":   encodeJSON,
	"url":    encodeURL,
}

const socketFunc = "socket"

// scope is where the parser is: at the top, inside an encoding's
// parentheses, or inside socket's parentheses.
type scope int

const (
	scopeTop scope = iota
	scopeEncode
	scopeSocket
)

// parseTemplate parses s. A syntax error wraps ErrInvalidPlan and names its
// byte offset.
func parseTemplate(s string) (*template, error) {
	p := parser{s: s}
	parts, err := p.sequence(scopeTop, 0)
	if err != nil {
		return nil, err
	}
	return &template{parts: parts}, nil
}

type parser struct {
	s   string
	pos int
}

func syntaxError(at int, format string, args ...any) error {
	return fmt.Errorf("%w: template at byte %d: %s", ErrInvalidPlan, at, fmt.Sprintf(format, args...))
}

// sequence parses up to the end of input at the top, or up to and including
// the closing ")" inside parentheses opened at open.
func (p *parser) sequence(sc scope, open int) ([]part, error) {
	var parts []part
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			parts = append(parts, part{kind: partText, text: text.String()})
			text.Reset()
		}
	}
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		if c == ')' && sc != scopeTop {
			p.pos++
			flush()
			return parts, nil
		}
		if c != '$' {
			text.WriteByte(c)
			p.pos++
			continue
		}
		at := p.pos
		if at+1 == len(p.s) {
			return nil, syntaxError(at, "lone $")
		}
		switch next := p.s[at+1]; {
		case next == '$':
			text.WriteByte('$')
			p.pos += 2
		case next == ')' && sc != scopeTop:
			text.WriteByte(')')
			p.pos += 2
		case next == '{' && sc != scopeSocket:
			p.pos += 2
			pt, err := p.expansion(sc, at)
			if err != nil {
				return nil, err
			}
			flush()
			parts = append(parts, pt)
		case next == '{':
			return nil, syntaxError(at, "${ inside socket()")
		default:
			return nil, syntaxError(at, "$ followed by %q", next)
		}
	}
	if sc != scopeTop {
		return nil, syntaxError(open, "unterminated parentheses")
	}
	flush()
	return parts, nil
}

// expansion parses what follows the "${" at offset at.
func (p *parser) expansion(sc scope, at int) (part, error) {
	rest := p.s[p.pos:]
	if strings.HasPrefix(rest, "root}") {
		p.pos += len("root}")
		return part{kind: partRoot}, nil
	}
	if name, _, found := strings.Cut(rest, "("); found {
		if enc, isEnc := encodings[name]; isEnc || name == socketFunc {
			if sc != scopeTop {
				return part{}, syntaxError(at, "%s() inside an encoding", name)
			}
			p.pos += len(name) + 1
			inner := scopeEncode
			if !isEnc {
				inner = scopeSocket
			}
			parts, err := p.sequence(inner, at)
			if err != nil {
				return part{}, err
			}
			if p.pos == len(p.s) || p.s[p.pos] != '}' {
				return part{}, syntaxError(at, "%s() not followed by }", name)
			}
			p.pos++
			if !isEnc {
				var path strings.Builder
				for _, pt := range parts {
					path.WriteString(pt.text)
				}
				return part{kind: partSocket, text: path.String()}, nil
			}
			return part{kind: partEncode, encode: enc, inner: parts}, nil
		}
	}
	end := strings.IndexByte(rest, '}')
	if end < 0 {
		return part{}, syntaxError(at, "unterminated ${")
	}
	body := rest[:end]
	if name, _, found := strings.Cut(body, "("); found {
		return part{}, syntaxError(at, "unknown function %q", name)
	}
	alias, field, _ := strings.Cut(body, ".")
	if !validName(alias) || !validName(field) {
		return part{}, syntaxError(at, "invalid reference %q", body)
	}
	p.pos += end + 1
	return part{kind: partField, ref: fieldRef{Alias: alias, Field: field}}, nil
}

// validName reports whether s is a non-empty alias or field name.
func validName(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return strings.ContainsRune("${}()", r) || unicode.IsSpace(r)
	})
}

// refs returns the field references in order of first appearance.
func (t *template) refs() []fieldRef {
	var out []fieldRef
	var walk func([]part)
	walk = func(parts []part) {
		for _, pt := range parts {
			switch pt.kind {
			case partField:
				if !slices.Contains(out, pt.ref) {
					out = append(out, pt.ref)
				}
			case partEncode:
				walk(pt.inner)
			}
		}
	}
	walk(t.parts)
	return out
}

// sockets returns the helper paths of the ${socket(…)} references, as written
// with escapes resolved, in order of first appearance.
func (t *template) sockets() []string {
	var out []string
	for _, pt := range t.parts {
		if pt.kind == partSocket && !slices.Contains(out, pt.text) {
			out = append(out, pt.text)
		}
	}
	return out
}

// render fills the template from values, keyed by alias then field, with root
// for ${root} and socket for ${socket(…)}. A missing alias or field wraps
// errMissingField and names them without any value; an error from socket is
// wrapped. The result may be empty.
func (t *template) render(values map[string]map[string][]byte, root string,
	socket func(helperPath string) (string, error),
) (string, error) {
	r := renderer{values: values, root: root, socket: socket}
	var b strings.Builder
	if err := r.write(&b, t.parts); err != nil {
		return "", err
	}
	return b.String(), nil
}

type renderer struct {
	values map[string]map[string][]byte
	root   string
	socket func(helperPath string) (string, error)
}

func (r renderer) write(b *strings.Builder, parts []part) error {
	for _, pt := range parts {
		switch pt.kind {
		case partText:
			b.WriteString(pt.text)
		case partField:
			fields, ok := r.values[pt.ref.Alias]
			if !ok {
				return fmt.Errorf("%w: %s.%s: the alias has no value", errMissingField, pt.ref.Alias, pt.ref.Field)
			}
			v, ok := fields[pt.ref.Field]
			if !ok {
				return fmt.Errorf("%w: %s.%s: the value has no such field", errMissingField, pt.ref.Alias, pt.ref.Field)
			}
			b.Write(v)
		case partRoot:
			b.WriteString(r.root)
		case partSocket:
			if r.socket == nil {
				return fmt.Errorf("delivery: template references socket %q and no socket resolver is given", pt.text)
			}
			addr, err := r.socket(pt.text)
			if err != nil {
				return fmt.Errorf("delivery: socket address of %q: %w", pt.text, err)
			}
			b.WriteString(addr)
		case partEncode:
			var inner strings.Builder
			if err := r.write(&inner, pt.inner); err != nil {
				return err
			}
			b.WriteString(pt.encode(inner.String()))
		}
	}
	return nil
}

func encodeBase64(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

// encodeJSON returns the content of the JSON string for s, without the
// quotes and without escaping HTML characters.
func encodeJSON(s string) string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(s) // encoding a string cannot fail
	out := bytes.TrimSuffix(b.Bytes(), []byte("\n"))
	return string(out[1 : len(out)-1])
}

// encodeURL keeps the RFC 3986 unreserved characters and writes every other
// byte as %XX in upper-case hexadecimal.
func encodeURL(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte("-._~", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0xf])
	}
	return b.String()
}
