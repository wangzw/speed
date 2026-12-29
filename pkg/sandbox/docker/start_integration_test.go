//go:build integration

package docker

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/dockertest"
)

// integrationConfig is a configuration for the host's daemon: a deployment, networks and a mount
// source root of this test alone.
func integrationConfig(t *testing.T, deployment, root string) *moduleConfig {
	t.Helper()
	cfg := configDefaults
	cfg.Host = os.Getenv("DOCKER_HOST")
	cfg.Deployment = deployment
	cfg.Network = deployment + "-net"
	cfg.IsolatedNetwork = deployment + "-iso"
	cfg.MountSources = map[string]string{"repo": root}
	return &cfg
}

// TestModuleStartsAgainstTheHostDaemon checks against the host daemon that assembling the module
// yields a runtime reporting its name and capabilities, and that it creates the labelled networks
// and the mount source volume bound to its root.
func TestModuleStartsAgainstTheHostDaemon(t *testing.T) {
	t.Parallel()
	cli := dockertest.Client(t)
	deployment := dockertest.Deployment(t)
	root := t.TempDir()

	body, err := json.Marshal(map[string]any{"sandbox": map[string]any{"docker": map[string]any{
		"host":             os.Getenv("DOCKER_HOST"),
		"deployment":       deployment,
		"network":          deployment + "-net",
		"isolated-network": deployment + "-iso",
		"isolation":        true,
		"mount-sources":    map[string]string{"repo": root},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	reg := registryFor(t, string(body))
	var rt sandbox.Runtime
	err = reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageInit,
		Participants: []string{ModuleName, config.ModuleName},
		Action: func(_ context.Context, reg *core.Registry) error {
			var resolveErr error
			rt, resolveErr = core.Resolve[sandbox.Runtime](reg)
			return resolveErr
		},
	})
	if err != nil {
		t.Fatalf("assembling the module against the daemon (DOCKER_HOST=%q): %v", os.Getenv("DOCKER_HOST"), err)
	}
	if rt.Name() != ModuleName {
		t.Errorf("Name = %q", rt.Name())
	}
	if caps := rt.Capabilities(); !caps.Isolation || caps.DiskLimit {
		t.Errorf("Capabilities = %+v", caps)
	}

	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(time.Minute))
	defer cancel()
	for _, name := range []string{deployment + "-net", deployment + "-iso"} {
		res, inspectErr := cli.NetworkInspect(ctx, name, client.NetworkInspectOptions{})
		if inspectErr != nil {
			t.Fatalf("network %s was not made: %v", name, inspectErr)
		}
		if res.Network.Labels[dockertest.DeploymentLabel] != deployment {
			t.Errorf("network %s labels %v", name, res.Network.Labels)
		}
	}
	vol, err := cli.VolumeInspect(ctx, "speed-"+deployment+"-src-repo", client.VolumeInspectOptions{})
	if err != nil {
		t.Fatalf("the mount source volume was not made: %v", err)
	}
	if vol.Volume.Options["device"] != root || vol.Volume.Labels[dockertest.DeploymentLabel] != deployment {
		t.Errorf("volume options %v, labels %v", vol.Volume.Options, vol.Volume.Labels)
	}
}

// TestIsolatedNetworkReadsBackWithInterContainerTrafficOff checks against the host daemon that
// starting twice reuses the networks, the isolated one having inter-container communication off and
// the plain one not.
func TestIsolatedNetworkReadsBackWithInterContainerTrafficOff(t *testing.T) {
	t.Parallel()
	cli := dockertest.Client(t)
	deployment := dockertest.Deployment(t)
	cfg := integrationConfig(t, deployment, t.TempDir())

	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(time.Minute))
	defer cancel()
	for round := range 2 {
		// The second round finds the networks and the volume it made in the first.
		if _, err := openBackend(ctx, cfg, nil); err != nil {
			t.Fatalf("round %d: starting against the daemon (DOCKER_HOST=%q): %v", round, os.Getenv("DOCKER_HOST"), err)
		}
	}
	iso, err := cli.NetworkInspect(ctx, cfg.IsolatedNetwork, client.NetworkInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := iso.Network.Options["com.docker.network.bridge.enable_icc"]; got != "false" {
		t.Errorf("the isolated network reads back enable_icc=%q, want false", got)
	}
	plain, err := cli.NetworkInspect(ctx, cfg.Network, client.NetworkInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got, set := plain.Network.Options["com.docker.network.bridge.enable_icc"]; set && got == "false" {
		t.Errorf("the plain network has inter-container communication off")
	}
}
