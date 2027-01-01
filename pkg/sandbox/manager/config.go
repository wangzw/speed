package manager

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	hostconfig "github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/sandbox"
)

const (
	// ModuleName is the registered name of the sandbox manager module.
	ModuleName = "sandbox.manager"
	// ConfigNamespace is where the module's configuration items are mounted.
	ConfigNamespace = ModuleName

	imagesItem            = "images"
	allowRootItem         = "allow-root"
	reconcileIntervalItem = "reconcile-interval"
	supervisorItem        = "supervisor"

	imagesKey            = ConfigNamespace + "." + imagesItem
	reconcileIntervalKey = ConfigNamespace + "." + reconcileIntervalItem
	supervisorKey        = ConfigNamespace + "." + supervisorItem
)

const (
	defaultReconcileInterval = time.Minute
	minReconcileInterval     = time.Second
)

// supervisorArchitectures lists the GOARCH values the supervisor file map may
// be keyed by: the architectures Go supports on Linux.
var supervisorArchitectures = []string{
	"386", "amd64", "arm", "arm64", "loong64",
	"mips", "mips64", "mips64le", "mipsle",
	"ppc64", "ppc64le", "riscv64", "s390x",
}

var configDefaults = moduleConfig{
	ReconcileInterval: defaultReconcileInterval,
}

type moduleConfig struct {
	Images            []string          `config:"images"`
	AllowRoot         bool              `config:"allow-root"`
	ReconcileInterval time.Duration     `config:"reconcile-interval"`
	Supervisor        map[string]string `config:"supervisor"`
}

// schema declares the module's configuration items.
func schema() hostconfig.Schema {
	return hostconfig.Schema{
		Namespace: ConfigNamespace,
		Mounts:    []hostconfig.Mount{{Value: &configDefaults}},
		Items: map[string]hostconfig.Item{
			imagesItem: {
				Origins: hostconfig.OriginPrimary,
				Description: "the images a sandbox may declare: complete references, prefixes ending in " +
					"\"*\" after \"/\" or \":\", or \"*\" alone. Required, and at least one entry",
			},
			allowRootItem: {
				Origins: hostconfig.OriginPrimary,
				Description: "whether a sandbox may declare root as its user; off by default, so a " +
					"sandbox runs as an unprivileged user unless this is turned on",
			},
			reconcileIntervalItem: {
				Origins: hostconfig.OriginPrimary,
				Description: "how often reconciliation runs, at least 1s; zero or negative turns " +
					"reconciliation off, leaving the sandboxes of deleted tenants for the caller to destroy",
			},
			supervisorItem: {
				Origins: hostconfig.OriginPrimary,
				Description: "the supervisor program files by architecture name (a GOARCH value such as " +
					"amd64 or arm64); at least one entry, each file must exist, be readable and be non-empty",
			},
		},
	}
}

// readConfig decodes and validates the module's configuration, reading the
// supervisor files so that a bad one fails before the module starts.
func readConfig(reader hostconfig.Reader) (config, error) {
	var raw moduleConfig
	if err := reader.Decode(ConfigNamespace, &raw); err != nil {
		return config{}, err
	}
	policy, err := sandbox.ParseImagePolicy(raw.Images)
	if err != nil {
		return config{}, fmt.Errorf("%s: %w", imagesKey, err)
	}
	if raw.ReconcileInterval > 0 && raw.ReconcileInterval < minReconcileInterval {
		return config{}, fmt.Errorf("%w: %s is %s, which is below the minimum of %s; "+
			"use zero or a negative value to turn reconciliation off",
			sandbox.ErrInvalidConfig, reconcileIntervalKey, raw.ReconcileInterval, minReconcileInterval)
	}
	programs, digests, err := readSupervisors(raw.Supervisor)
	if err != nil {
		return config{}, err
	}
	return config{
		Images:            policy,
		AllowRoot:         raw.AllowRoot,
		ReconcileInterval: raw.ReconcileInterval,
		Supervisors:       programs,
		SupervisorDigests: digests,
	}, nil
}

func readSupervisors(files map[string]string) (programs map[string][]byte, digests map[string]string, err error) {
	if len(files) == 0 {
		return nil, nil, fmt.Errorf("%w: %s must name at least one architecture and its supervisor file",
			sandbox.ErrInvalidConfig, supervisorKey)
	}
	arches := make([]string, 0, len(files))
	for arch := range files {
		arches = append(arches, arch)
	}
	sort.Strings(arches)
	programs = make(map[string][]byte, len(files))
	digests = make(map[string]string, len(files))
	for _, arch := range arches {
		if !slices.Contains(supervisorArchitectures, arch) {
			return nil, nil, fmt.Errorf("%w: %s names the architecture %q, which is not one of %s",
				sandbox.ErrInvalidConfig, supervisorKey, arch, strings.Join(supervisorArchitectures, ", "))
		}
		path := files[arch]
		content, readErr := os.ReadFile(path) //nolint:gosec // G304: the path is operator configuration
		if readErr != nil {
			return nil, nil, fmt.Errorf("%w: %s[%s] cannot read the supervisor file %q: %w",
				sandbox.ErrInvalidConfig, supervisorKey, arch, path, readErr)
		}
		if len(content) == 0 {
			return nil, nil, fmt.Errorf("%w: %s[%s] names the supervisor file %q, which is empty",
				sandbox.ErrInvalidConfig, supervisorKey, arch, path)
		}
		sum := sha256.Sum256(content)
		programs[arch] = content
		digests[arch] = hex.EncodeToString(sum[:])
	}
	return programs, digests, nil
}
