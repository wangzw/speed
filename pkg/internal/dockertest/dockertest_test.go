package dockertest

import (
	"archive/tar"
	"bytes"
	"debug/elf"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// idlePackage is the stand-in supervisor the backend's tests build.
const idlePackage = "../../sandbox/docker/testdata/idle"

var deploymentValue = regexp.MustCompile(`^[a-z0-9-]+$`)

// TestDeploymentNamesAreValidAndDistinct checks that generated deployment names carry the fixed
// prefix, are valid deployment values within the length limit and are never handed out twice.
func TestDeploymentNamesAreValidAndDistinct(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		name := newDeploymentName()
		if !strings.HasPrefix(name, DeploymentPrefix) {
			t.Errorf("%q does not start with %q", name, DeploymentPrefix)
		}
		if len(name) > 32 || !deploymentValue.MatchString(name) {
			t.Errorf("%q is not a valid deployment value: lower case letters, digits and hyphens, at most 32", name)
		}
		if seen[name] {
			t.Errorf("%q was handed out twice", name)
		}
		seen[name] = true
	}
}

// TestBuildLinuxProducesALinuxExecutable checks that BuildLinux yields a statically linked 64-bit
// Linux executable for the requested architecture.
func TestBuildLinuxProducesALinuxExecutable(t *testing.T) {
	for arch, machine := range map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64} {
		t.Run(arch, func(t *testing.T) {
			data := BuildLinux(t, idlePackage, arch)
			f, err := elf.NewFile(bytes.NewReader(data))
			if err != nil {
				t.Fatalf("the result is not an ELF file: %v", err)
			}
			defer f.Close()
			if f.Machine != machine || f.Class != elf.ELFCLASS64 || f.Type != elf.ET_EXEC {
				t.Errorf("machine %v class %v type %v, want %v, 64 bit, executable", f.Machine, f.Class, f.Type, machine)
			}
			if f.OSABI != elf.ELFOSABI_NONE && f.OSABI != elf.ELFOSABI_LINUX {
				t.Errorf("OS ABI %v", f.OSABI)
			}
			if f.Section(".interp") != nil {
				t.Error("the executable is dynamically linked, so it needs a loader the image may not have")
			}
		})
	}
}

// TestBuildImageContext checks that the build context holds a Dockerfile from the base that copies
// every file to its path, and every file with mode 0755, and that a path that is not absolute and
// clean is refused.
func TestBuildImageContext(t *testing.T) {
	files := map[string][]byte{
		"/etc/passwd":         []byte("root:x:0:0:root:/root:/bin/sh\n"),
		"/usr/local/bin/tool": []byte("#!/bin/sh\necho tool\n"),
		"/opt/a file \"q\"":   {},
	}
	tarball, err := buildContext(Image, files)
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string][]byte{}
	modes := map[string]int64{}
	tr := tar.NewReader(bytes.NewReader(tarball))
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag != tar.TypeReg {
			t.Errorf("entry %q has type %c, want a regular file", hdr.Name, hdr.Typeflag)
		}
		entries[hdr.Name] = data
		modes[hdr.Name] = hdr.Mode
	}
	dockerfile, ok := entries["Dockerfile"]
	if !ok {
		t.Fatalf("the context has no Dockerfile, only %v", slices.Sorted(maps.Keys(entries)))
	}
	lines := strings.Split(strings.TrimSuffix(string(dockerfile), "\n"), "\n")
	if lines[0] != "FROM "+Image {
		t.Errorf("the Dockerfile starts with %q, want FROM %s", lines[0], Image)
	}
	copied := map[string]string{}
	for _, line := range lines[1:] {
		args, ok := strings.CutPrefix(line, "COPY ")
		var pair []string
		if !ok || json.Unmarshal([]byte(args), &pair) != nil || len(pair) != 2 {
			t.Errorf("the Dockerfile line %q is not a COPY of one source to one destination", line)
			continue
		}
		copied[pair[1]] = pair[0]
	}
	for dest, want := range files {
		source, ok := copied[dest]
		if !ok {
			t.Errorf("the Dockerfile copies nothing to %q:\n%s", dest, dockerfile)
			continue
		}
		if got, ok := entries[source]; !ok || !bytes.Equal(got, want) {
			t.Errorf("the context's %q, copied to %q, holds %q (present %v), want %q", source, dest, got, ok, want)
		}
		if modes[source] != 0o755 {
			t.Errorf("the context's %q, copied to %q, has mode %o, want 755", source, dest, modes[source])
		}
	}
	if len(copied) != len(files) || len(entries) != len(files)+1 {
		t.Errorf("the context holds %d entries and copies %d files, want %d and %d", len(entries), len(copied), len(files)+1, len(files))
	}
	for _, dest := range []string{"etc/passwd", "/etc/../passwd", "/etc/", "/", ""} {
		if _, err := buildContext(Image, map[string][]byte{dest: nil}); err == nil {
			t.Errorf("the path %q was accepted", dest)
		}
	}
	if _, err := buildContext("busybox\nRUN true", nil); err == nil {
		t.Error("a base reference spanning two lines was accepted")
	}
}

// TestBuildImageContextChecksTheBaseReference checks that a base given with a tag, with a digest,
// with both or with neither starts the Dockerfile as written, and that a spelling that is not an
// image reference is refused with an error that names it.
func TestBuildImageContextChecksTheBaseReference(t *testing.T) {
	const digest = "sha256:73aaf090f3d85aa34ee199857f03fa3a95c8ede2ffd4cc2cdb5b94e566b11662"
	for name, base := range map[string]string{
		"tag":             "busybox:1.36.1",
		"digest":          "busybox@" + digest,
		"tag and digest":  "busybox:1.36.1@" + digest,
		"neither":         "busybox",
		"registry, a tag": "registry.example.com:5000/team/tool:v2",
	} {
		t.Run("accepts "+name, func(t *testing.T) {
			tarball, err := buildContext(base, nil)
			if err != nil {
				t.Fatalf("buildContext(%q): %v", base, err)
			}
			tr := tar.NewReader(bytes.NewReader(tarball))
			if _, err = tr.Next(); err != nil {
				t.Fatal(err)
			}
			dockerfile, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			if want := "FROM " + base + "\n"; string(dockerfile) != want {
				t.Errorf("the Dockerfile is %q, want %q", dockerfile, want)
			}
		})
	}
	for name, base := range map[string]string{
		"upper case name":        "BusyBox:1.36.1",
		"empty tag":              "busybox:",
		"short digest":           "busybox@sha256:abc",
		"space":                  "busy box",
		"second Dockerfile line": "busybox\nRUN true",
		"empty":                  "",
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			_, err := buildContext(base, nil)
			if err == nil {
				t.Fatalf("buildContext(%q) accepted it", base)
			}
			if !strings.Contains(err.Error(), "is not an image reference") {
				t.Errorf("the error %q does not say that %q is not an image reference", err, base)
			}
		})
	}
}

// TestGoArchSpellings checks that the architecture names a daemon reports map to GOARCH spellings
// and that an unknown name is not mapped.
func TestGoArchSpellings(t *testing.T) {
	for reported, want := range map[string]string{"x86_64": "amd64", "aarch64": "arm64", "armv7l": "arm", "s390x": "s390x"} {
		if got, ok := goArch(reported); !ok || got != want {
			t.Errorf("goArch(%q) = %q, %v, want %q", reported, got, ok, want)
		}
	}
	if got, ok := goArch("vax"); ok {
		t.Errorf("an unknown architecture was mapped to %q", got)
	}
}
