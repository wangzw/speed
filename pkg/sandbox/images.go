package sandbox

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

const (
	defaultImageHost = "docker.io"
	defaultImageTag  = "latest"
)

var (
	imageHostPattern = regexp.MustCompile(
		`^[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?)*(?::[0-9]+)?$`)
	imagePathPartPattern = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*$`)
	imageTagPattern      = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	imageDigestPattern   = regexp.MustCompile(`^(?:sha256:[0-9a-f]{64}|sha512:[0-9a-f]{128})$`)
)

// NormalizeImage completes ref with the registry host, the namespace and the
// tag, keeping a digest when there is one. A reference that is not
// well-formed yields an error wrapping ErrInvalidRequest.
//
// The host is lower-cased, and only a first path segment of a reference that
// has a slash can be a host.
func NormalizeImage(ref string) (string, error) {
	invalid := func(why string) (string, error) {
		return "", fmt.Errorf("%w: image reference %q: %s", ErrInvalidRequest, ref, why)
	}
	if ref == "" {
		return invalid("empty")
	}
	if strings.ContainsFunc(ref, unicode.IsSpace) {
		return invalid("contains whitespace")
	}

	name, digest, hasDigest := strings.Cut(ref, "@")
	if hasDigest && !imageDigestPattern.MatchString(digest) {
		return invalid("malformed digest")
	}

	tag := ""
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name, tag = name[:i], name[i+1:]
		if !imageTagPattern.MatchString(tag) {
			return invalid("malformed tag")
		}
	}

	host := defaultImageHost
	path := name
	if first, rest, ok := strings.Cut(name, "/"); ok && isImageHost(first) {
		host, path = strings.ToLower(first), rest
		if !imageHostPattern.MatchString(host) {
			return invalid("malformed registry host")
		}
	}
	if path == "" {
		return invalid("empty repository path")
	}
	parts := strings.Split(path, "/")
	for _, part := range parts {
		if !imagePathPartPattern.MatchString(part) {
			return invalid("malformed repository path")
		}
	}
	if host == defaultImageHost && len(parts) == 1 {
		path = "library/" + path
	}

	full := host + "/" + path
	switch {
	case tag != "":
		full += ":" + tag
	case !hasDigest:
		full += ":" + defaultImageTag
	}
	if hasDigest {
		full += "@" + digest
	}
	return full, nil
}

func isImageHost(segment string) bool {
	return strings.ContainsAny(segment, ".:") || segment == "localhost"
}

// ImagePolicy is a parsed image allow-list, the rule sandbox.manager holds a
// declared image to. The zero value allows no image.
type ImagePolicy struct {
	any      bool
	exact    map[string]struct{}
	prefixes []string
}

// ParseImagePolicy parses an allow-list: an entry is a complete reference
// compared as a whole, a prefix ending in "*" that follows "/" or ":", or a
// lone "*". An entry without "*" must equal its own normalized form. An empty
// list or malformed entries yield an error wrapping ErrInvalidConfig that
// names every malformed entry by its index and value.
func ParseImagePolicy(entries []string) (ImagePolicy, error) {
	if len(entries) == 0 {
		return ImagePolicy{}, fmt.Errorf("%w: the image allow-list must hold at least one entry, "+
			"write \"*\" to allow any image", ErrInvalidConfig)
	}
	p := ImagePolicy{exact: make(map[string]struct{}, len(entries))}
	var errs []error
	for i, entry := range entries {
		if why := p.add(entry); why != "" {
			errs = append(errs, fmt.Errorf("%w: entry %d %q: %s", ErrInvalidConfig, i, entry, why))
		}
	}
	if len(errs) > 0 {
		return ImagePolicy{}, errors.Join(errs...)
	}
	return p, nil
}

// add records entry in p, or returns why it is malformed.
func (p *ImagePolicy) add(entry string) string {
	switch {
	case entry == "":
		return "empty entry"
	case entry == "*":
		p.any = true
	case strings.Contains(entry, "*"):
		prefix, ok := strings.CutSuffix(entry, "*")
		switch {
		case !ok || strings.Contains(prefix, "*"):
			return "\"*\" is allowed only at the end"
		case !strings.HasSuffix(prefix, "/") && !strings.HasSuffix(prefix, ":"):
			return "\"*\" must follow \"/\" or \":\""
		case strings.ContainsFunc(entry, unicode.IsSpace):
			return "contains whitespace"
		}
		p.prefixes = append(p.prefixes, prefix)
	default:
		full, err := NormalizeImage(entry)
		if err != nil {
			return "not a valid image reference"
		}
		if full != entry {
			return "write the complete form " + full
		}
		p.exact[entry] = struct{}{}
	}
	return ""
}

// Allows completes ref as NormalizeImage does and reports whether an entry
// matches it. A malformed ref yields false and an error wrapping
// ErrInvalidRequest.
func (p ImagePolicy) Allows(ref string) (bool, error) {
	full, err := NormalizeImage(ref)
	if err != nil {
		return false, err
	}
	if p.any {
		return true, nil
	}
	if _, ok := p.exact[full]; ok {
		return true, nil
	}
	for _, prefix := range p.prefixes {
		if strings.HasPrefix(full, prefix) {
			return true, nil
		}
	}
	return false, nil
}
