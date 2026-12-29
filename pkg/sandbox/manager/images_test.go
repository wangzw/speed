package manager

import (
	"errors"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/sandbox"
)

// TestNormalizeImage checks that an image reference is completed to its full
// form, that completing it again changes nothing, and that malformed
// references are rejected as invalid requests.
func TestNormalizeImage(t *testing.T) {
	t.Run("completes", testNormalizeImageCompletes)
	t.Run("rejects", testNormalizeImageRejects)
}

// TestImagePolicy checks that the image allow list matches exact entries,
// prefix entries that stop at a path boundary, the lone star and digests,
// and that malformed patterns are rejected as an invalid configuration.
func TestImagePolicy(t *testing.T) {
	t.Run("matches", testImagePolicyMatches)
	t.Run("rejects", testImagePolicyRejects)
}

const imageTestDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func testNormalizeImageCompletes(t *testing.T) {
	cases := []struct{ name, ref, want string }{
		{"bare name", "alpine", "docker.io/library/alpine:latest"},
		{"name with tag", "alpine:3.20", "docker.io/library/alpine:3.20"},
		{"namespace", "acme/tool", "docker.io/acme/tool:latest"},
		{"explicit docker host", "docker.io/alpine", "docker.io/library/alpine:latest"},
		{"explicit docker host with namespace", "docker.io/acme/tool:v1", "docker.io/acme/tool:v1"},
		{"host with dot", "ghcr.io/acme/tool", "ghcr.io/acme/tool:latest"},
		{"host with port", "registry:5000/tool", "registry:5000/tool:latest"},
		{"host with port and tag", "registry:5000/tool:v2", "registry:5000/tool:v2"},
		{"localhost", "localhost/tool", "localhost/tool:latest"},
		{"host is lower-cased", "GHCR.io/acme/tool", "ghcr.io/acme/tool:latest"},
		{"nested path", "ghcr.io/acme/team/tool:1", "ghcr.io/acme/team/tool:1"},
		{"separators in path", "acme/my_tool.x-y__z", "docker.io/acme/my_tool.x-y__z:latest"},
		{"digest only", "alpine@" + imageTestDigest, "docker.io/library/alpine@" + imageTestDigest},
		{"tag and digest", "ghcr.io/acme/tool:v1@" + imageTestDigest, "ghcr.io/acme/tool:v1@" + imageTestDigest},
		{"sha512 digest", "alpine@sha512:" + strings.Repeat("ab", 64), "docker.io/library/alpine@sha512:" + strings.Repeat("ab", 64)},
		{"already complete", "docker.io/library/alpine:latest", "docker.io/library/alpine:latest"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeImage(tc.ref)
			if err != nil {
				t.Fatalf("normalizeImage(%q) failed: %v", tc.ref, err)
			}
			if got != tc.want {
				t.Fatalf("normalizeImage(%q) = %q, want %q", tc.ref, got, tc.want)
			}
			again, err := normalizeImage(got)
			if err != nil || again != got {
				t.Fatalf("normalizeImage is not idempotent: %q gave %q, %v", got, again, err)
			}
		})
	}
}

func testNormalizeImageRejects(t *testing.T) {
	cases := []struct{ name, ref string }{
		{"empty", ""},
		{"space inside", "alpine 3"},
		{"leading space", " alpine"},
		{"tab", "alpine\t"},
		{"upper-case path", "acme/Tool"},
		{"upper-case name", "Alpine"},
		{"empty tag", "alpine:"},
		{"bad tag", "alpine:-1"},
		{"overlong tag", "alpine:" + strings.Repeat("a", 129)},
		{"short digest", "alpine@sha256:abcd"},
		{"unknown digest algorithm", "alpine@md5:" + strings.Repeat("a", 32)},
		{"upper-case digest", "alpine@sha256:" + strings.ToUpper(strings.Repeat("a", 64))},
		{"empty digest", "alpine@"},
		{"empty path", "ghcr.io/"},
		{"empty segment", "acme//tool"},
		{"leading slash", "/alpine"},
		{"trailing slash", "acme/"},
		{"bad separator", "acme/tool-"},
		{"bad host", "gh_cr.io/acme/tool"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeImage(tc.ref)
			if !errors.Is(err, sandbox.ErrInvalidRequest) {
				t.Fatalf("normalizeImage(%q) = %q, %v, want an error wrapping ErrInvalidRequest", tc.ref, got, err)
			}
		})
	}
}

func testImagePolicyMatches(t *testing.T) {
	t.Run("exact entry matches the whole string only", func(t *testing.T) {
		p := mustParseImagePolicy(t, "docker.io/library/alpine:3.20")
		assertAllows(t, p, "docker.io/library/alpine:3.20", true)
		assertAllows(t, p, "docker.io/library/alpine:3.20.1", false)
		assertAllows(t, p, "docker.io/library/alpine:latest", false)
	})
	t.Run("prefix stops at the namespace boundary", func(t *testing.T) {
		p := mustParseImagePolicy(t, "docker.io/library/*")
		assertAllows(t, p, "docker.io/library/foo:latest", true)
		assertAllows(t, p, "docker.io/libraryx/foo:latest", false)
		assertAllows(t, p, "docker.io/acme/foo:latest", false)
	})
	t.Run("prefix stops at the image name boundary", func(t *testing.T) {
		p := mustParseImagePolicy(t, "ghcr.io/acme/tool:*")
		assertAllows(t, p, "ghcr.io/acme/tool:v1", true)
		assertAllows(t, p, "ghcr.io/acme/toolbox:v1", false)
	})
	t.Run("prefix stops at the host boundary", func(t *testing.T) {
		p := mustParseImagePolicy(t, "ghcr.io/*")
		assertAllows(t, p, "ghcr.io/acme/tool:v1", true)
		assertAllows(t, p, "ghcr.io.evil.test/acme/tool:v1", false)
	})
	t.Run("lone star allows any image", func(t *testing.T) {
		p := mustParseImagePolicy(t, "*")
		assertAllows(t, p, "docker.io/library/alpine:latest", true)
		assertAllows(t, p, "registry:5000/a/b/c:1", true)
	})
	t.Run("several entries are alternatives", func(t *testing.T) {
		p := mustParseImagePolicy(t, "docker.io/library/alpine:3.20", "ghcr.io/acme/*")
		assertAllows(t, p, "docker.io/library/alpine:3.20", true)
		assertAllows(t, p, "ghcr.io/acme/tool:v1", true)
		assertAllows(t, p, "docker.io/library/busybox:latest", false)
	})
	t.Run("digest entry is exact", func(t *testing.T) {
		entry := "docker.io/library/alpine@" + imageTestDigest
		p := mustParseImagePolicy(t, entry)
		assertAllows(t, p, entry, true)
		assertAllows(t, p, "docker.io/library/alpine:latest", false)
	})
}

func testImagePolicyRejects(t *testing.T) {
	cases := []struct {
		name     string
		patterns []string
	}{
		{"nil list", nil},
		{"empty list", []string{}},
		{"empty entry", []string{""}},
		{"bad entry among good ones", []string{"docker.io/library/alpine:latest", ""}},
		{"star in the middle", []string{"docker.io/*/alpine:latest"}},
		{"star at the start", []string{"*docker.io/library/alpine:latest"}},
		{"two stars", []string{"docker.io/**"}},
		{"star in the namespace and at the end", []string{"docker.io/*/*"}},
		{"star after a name character", []string{"docker.io/library/alp*"}},
		{"star after a host", []string{"docker.io*"}},
		{"star after a dot", []string{"docker.*"}},
		{"star with whitespace", []string{"docker.io/lib rary/*"}},
		{"incomplete entry", []string{"alpine"}},
		{"entry without tag", []string{"docker.io/library/alpine"}},
		{"entry without host", []string{"library/alpine:latest"}},
		{"malformed reference", []string{"docker.io/Library/alpine:latest"}},
		{"whitespace entry", []string{" "}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseImagePolicy(tc.patterns)
			if !errors.Is(err, sandbox.ErrInvalidConfig) {
				t.Fatalf("parseImagePolicy(%q) = %v, want an error wrapping ErrInvalidConfig", tc.patterns, err)
			}
			if !strings.Contains(err.Error(), "images") {
				t.Fatalf("the error %q does not name images", err)
			}
		})
	}
}

func mustParseImagePolicy(t *testing.T, patterns ...string) imagePolicy {
	t.Helper()
	p, err := parseImagePolicy(patterns)
	if err != nil {
		t.Fatalf("parseImagePolicy(%q) failed: %v", patterns, err)
	}
	return p
}

func assertAllows(t *testing.T, p imagePolicy, full string, want bool) {
	t.Helper()
	if got := p.allows(full); got != want {
		t.Fatalf("allows(%q) = %v, want %v", full, got, want)
	}
}
