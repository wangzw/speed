package delivery

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	hostconfig "github.com/vislake/speed/pkg/config"
)

const (
	configNamespace = ModuleName
	helperItem      = "helper"
	helperKey       = configNamespace + "." + helperItem
)

// helperArchitectures lists the GOARCH values the helper file map may be keyed
// by: the architectures Go supports on Linux.
var helperArchitectures = []string{
	"386", "amd64", "arm", "arm64", "loong64",
	"mips", "mips64", "mips64le", "mipsle",
	"ppc64", "ppc64le", "riscv64", "s390x",
}

type moduleConfig struct {
	Helper map[string]string `config:"helper"`
}

var configDefaults = moduleConfig{}

// schema declares the module's configuration items.
func schema() hostconfig.Schema {
	return hostconfig.Schema{
		Namespace: configNamespace,
		Mounts:    []hostconfig.Mount{{Value: &configDefaults}},
		Items: map[string]hostconfig.Item{
			helperItem: {
				Origins: hostconfig.OriginPrimary,
				Description: "the helper program files by architecture name (a GOARCH value such as " +
					"amd64 or arm64), each built from pkg/credential/helper; each file must exist, be " +
					"readable and be non-empty. Empty means no helper item is accepted",
			},
		},
	}
}

// readConfig decodes and validates the module's configuration, reading the
// helper files so that a bad one fails before the module starts.
func readConfig(reader hostconfig.Reader) (config, error) {
	var raw moduleConfig
	if err := reader.Decode(configNamespace, &raw); err != nil {
		return config{}, err
	}
	programs, digests, err := readHelpers(raw.Helper)
	if err != nil {
		return config{}, err
	}
	return config{helpers: programs, helperDigests: digests}, nil
}

func readHelpers(files map[string]string) (programs map[string][]byte, digests map[string]string, err error) {
	if len(files) == 0 {
		return nil, nil, nil
	}
	arches := make([]string, 0, len(files))
	for arch := range files {
		arches = append(arches, arch)
	}
	sort.Strings(arches)
	programs = make(map[string][]byte, len(files))
	digests = make(map[string]string, len(files))
	for _, arch := range arches {
		if !slices.Contains(helperArchitectures, arch) {
			return nil, nil, fmt.Errorf("%s: %s names the architecture %q, which is not one of %s",
				ModuleName, helperKey, arch, strings.Join(helperArchitectures, ", "))
		}
		path := files[arch]
		content, readErr := os.ReadFile(path) //nolint:gosec // G304: the path is operator configuration
		if readErr != nil {
			return nil, nil, fmt.Errorf("%s: %s[%s] cannot read the helper file %q: %w",
				ModuleName, helperKey, arch, path, readErr)
		}
		if len(content) == 0 {
			return nil, nil, fmt.Errorf("%s: %s[%s] names the helper file %q, which is empty",
				ModuleName, helperKey, arch, path)
		}
		sum := sha256.Sum256(content)
		programs[arch] = content
		digests[arch] = hex.EncodeToString(sum[:])
	}
	return programs, digests, nil
}
