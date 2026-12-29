package manager

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/vislake/speed/pkg/sandbox"
)

const (
	defaultImageHost = "docker.io"
	defaultImageTag  = "latest"
	imagesConfigKey  = "images"
)

var (
	imageHostPattern = regexp.MustCompile(
		`^[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?)*(?::[0-9]+)?$`)
	imagePathPartPattern = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*$`)
	imageTagPattern      = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	imageDigestPattern   = regexp.MustCompile(`^(?:sha256:[0-9a-f]{64}|sha512:[0-9a-f]{128})$`)
)

// normalizeImage completes ref with the registry host, the namespace and the
// tag, keeping a digest when there is one. A reference that is not
// well-formed yields an error wrapping sandbox.ErrInvalidRequest.
//
// The host is lower-cased, and only a first path segment of a reference that
// has a slash can be a host.
func normalizeImage(ref string) (string, error) {
	invalid := func(why string) (string, error) {
		return "", fmt.Errorf("%w: image reference %q: %s", sandbox.ErrInvalidRequest, ref, why)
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

// imagePolicy is the parsed allowlist of images a sandbox may declare.
type imagePolicy struct {
	any      bool
	exact    map[string]struct{}
	prefixes []string
}

// parseImagePolicy parses the allowlist: an entry is a complete reference
// compared as a whole, a prefix ending in "*" that follows "/" or ":", or a
// lone "*". An entry without "*" must equal its own normalized form.
// An empty list or a malformed entry yields an error wrapping
// sandbox.ErrInvalidConfig that names images.
func parseImagePolicy(patterns []string) (imagePolicy, error) {
	if len(patterns) == 0 {
		return imagePolicy{}, fmt.Errorf("%w: %s must list at least one entry, "+
			"write \"*\" to allow any image", sandbox.ErrInvalidConfig, imagesConfigKey)
	}
	p := imagePolicy{exact: make(map[string]struct{}, len(patterns))}
	for i, entry := range patterns {
		bad := func(why string) error {
			return fmt.Errorf("%w: %s[%d] %q: %s", sandbox.ErrInvalidConfig, imagesConfigKey, i, entry, why)
		}
		switch {
		case entry == "":
			return imagePolicy{}, bad("empty entry")
		case entry == "*":
			p.any = true
		case strings.Contains(entry, "*"):
			prefix, ok := strings.CutSuffix(entry, "*")
			switch {
			case !ok || strings.Contains(prefix, "*"):
				return imagePolicy{}, bad("\"*\" is allowed only at the end")
			case !strings.HasSuffix(prefix, "/") && !strings.HasSuffix(prefix, ":"):
				return imagePolicy{}, bad("\"*\" must follow \"/\" or \":\"")
			case strings.ContainsFunc(entry, unicode.IsSpace):
				return imagePolicy{}, bad("contains whitespace")
			}
			p.prefixes = append(p.prefixes, prefix)
		default:
			full, err := normalizeImage(entry)
			if err != nil {
				return imagePolicy{}, bad("not a valid image reference")
			}
			if full != entry {
				return imagePolicy{}, bad("write the complete form " + full)
			}
			p.exact[entry] = struct{}{}
		}
	}
	return p, nil
}

// allows reports whether full, a reference already completed by
// normalizeImage, matches an entry.
func (p imagePolicy) allows(full string) bool {
	if p.any {
		return true
	}
	if _, ok := p.exact[full]; ok {
		return true
	}
	for _, prefix := range p.prefixes {
		if strings.HasPrefix(full, prefix) {
			return true
		}
	}
	return false
}
