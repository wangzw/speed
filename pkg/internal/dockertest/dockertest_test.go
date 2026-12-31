package dockertest

import (
	"bytes"
	"debug/elf"
	"regexp"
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
