package docker

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/volume"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/sandbox"
)

var errNoSuchObject = fmt.Errorf("no such object: %w", errdefs.ErrNotFound)

// startFixture is a runtime over a fake daemon whose networks and volumes are all missing, with
// the logger captured.
type startFixture struct {
	rt   *dockerRuntime
	d    *fakeDaemon
	logs *logCapture
}

func newStartFixture(t *testing.T, edit func(*moduleConfig)) *startFixture {
	t.Helper()
	cfg := validConfig()
	cfg.DiskLimit = true
	if edit != nil {
		edit(&cfg)
	}
	checked, err := cfg.validate()
	if err != nil {
		t.Fatalf("the configuration of this case is refused: %v", err)
	}
	d := newFakeDaemon()
	d.fail("NetworkInspect", errNoSuchObject)
	d.fail("VolumeInspect", errNoSuchObject)
	logger, logs := newLogCapture()
	return &startFixture{rt: newConfiguredRuntime(d, &cfg, checked, logger), d: d, logs: logs}
}

func networkNamed(options map[string]string) client.NetworkInspectResult {
	return client.NetworkInspectResult{Network: network.Inspect{Network: network.Network{Options: options}}}
}

// TestStartCreatesMissingNetworks checks that starting the backend looks the networks up first and
// creates a missing plain and isolated bridge network with the deployment label, the isolated one
// with inter-container communication off, while right existing networks are kept.
func TestStartCreatesMissingNetworks(t *testing.T) {
	t.Run("both missing", func(t *testing.T) {
		f := newStartFixture(t, nil)
		if err := f.rt.startBackend(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		created := f.d.received("NetworkCreate")
		if len(created) != 2 {
			t.Fatalf("%d networks created, want 2", len(created))
		}
		plain, isolated := created[0], created[1]
		if plain.Args[0] != "speed-sandbox" || isolated.Args[0] != "speed-sandbox-isolated" {
			t.Errorf("networks created: %v, %v", plain.Args[0], isolated.Args[0])
		}
		plainOpts := plain.Args[1].(client.NetworkCreateOptions)
		isolatedOpts := isolated.Args[1].(client.NetworkCreateOptions)
		if plainOpts.Driver != "bridge" || isolatedOpts.Driver != "bridge" {
			t.Errorf("drivers %q and %q, want bridge", plainOpts.Driver, isolatedOpts.Driver)
		}
		if len(plainOpts.Options) != 0 {
			t.Errorf("the plain network carries options %v", plainOpts.Options)
		}
		if isolatedOpts.Options["com.docker.network.bridge.enable_icc"] != "false" || len(isolatedOpts.Options) != 1 {
			t.Errorf("the isolated network carries options %v", isolatedOpts.Options)
		}
		for _, o := range []client.NetworkCreateOptions{plainOpts, isolatedOpts} {
			if o.Labels["speed.sandbox.deployment"] != "prod" {
				t.Errorf("network labels %v lack the deployment", o.Labels)
			}
		}
	})
	t.Run("the first call of the start is the network look-up", func(t *testing.T) {
		f := newStartFixture(t, nil)
		if err := f.rt.startBackend(t.Context()); err != nil {
			t.Fatal(err)
		}
		if first := f.d.calls[0].Method; first != "NetworkInspect" {
			t.Errorf("the first daemon call is %s", first)
		}
	})
	t.Run("right networks that exist are not made again", func(t *testing.T) {
		f := newStartFixture(t, nil)
		f.d.on("NetworkInspect", func(c fakeCall) (any, error) {
			if c.Args[0] == "speed-sandbox-isolated" {
				return networkNamed(map[string]string{"com.docker.network.bridge.enable_icc": "false"}), nil
			}
			return networkNamed(nil), nil
		})
		if err := f.rt.startBackend(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		if n := len(f.d.received("NetworkCreate")); n != 0 {
			t.Errorf("%d networks created over existing ones", n)
		}
	})
	t.Run("a network another replica made first is taken", func(t *testing.T) {
		f := newStartFixture(t, nil)
		inspected := map[string]int{}
		f.d.on("NetworkInspect", func(c fakeCall) (any, error) {
			name := c.Args[0].(string)
			inspected[name]++
			if inspected[name] == 1 {
				return nil, errNoSuchObject
			}
			return networkNamed(map[string]string{"com.docker.network.bridge.enable_icc": "false"}), nil
		})
		f.d.fail("NetworkCreate", fmt.Errorf("exists: %w", errdefs.ErrConflict))
		if err := f.rt.startBackend(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
	})
	t.Run("a failed look-up ends the start", func(t *testing.T) {
		f := newStartFixture(t, nil)
		f.d.fail("NetworkInspect", errors.New("connection refused"))
		err := f.rt.startBackend(t.Context())
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("start = %v, want an error wrapping ErrRuntimeUnavailable", err)
		}
		if f.d.total() != 1 {
			t.Errorf("%d calls after the failed first one", f.d.total())
		}
	})
}

// TestStartRefusesAnIsolatedNetworkWithInterContainerTraffic checks that an existing isolated
// network that does not have inter-container communication off ends the start with ErrInvalidConfig
// naming isolated-network, before anything is created.
func TestStartRefusesAnIsolatedNetworkWithInterContainerTraffic(t *testing.T) {
	for name, options := range map[string]map[string]string{
		"no options":       nil,
		"the option is on": {"com.docker.network.bridge.enable_icc": "true"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStartFixture(t, nil)
			f.d.on("NetworkInspect", func(c fakeCall) (any, error) {
				if c.Args[0] == "speed-sandbox-isolated" {
					return networkNamed(options), nil
				}
				return networkNamed(nil), nil
			})
			err := f.rt.startBackend(t.Context())
			if !errors.Is(err, sandbox.ErrInvalidConfig) || !strings.Contains(err.Error(), ModuleName+".isolated-network") {
				t.Fatalf("start = %v, want ErrInvalidConfig naming isolated-network", err)
			}
			if n := len(f.d.received("NetworkCreate")); n != 0 {
				t.Errorf("%d networks created", n)
			}
			if n := len(f.d.received("VolumeInspect")); n != 0 {
				t.Errorf("the start went on to the volumes: %d calls", n)
			}
		})
	}
}

// TestStartBindsEachMountSourceVolume checks that starting the backend makes one local bind volume
// per mount source, labelled with the deployment only, keeps volumes already bound to the right
// directory and makes none without sources.
func TestStartBindsEachMountSourceVolume(t *testing.T) {
	edit := func(c *moduleConfig) {
		c.MountSources = map[string]string{"repo": "/srv/repo", "cache": "/srv/cache/"}
	}
	t.Run("missing volumes are made", func(t *testing.T) {
		f := newStartFixture(t, edit)
		if err := f.rt.startBackend(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		created := f.d.received("VolumeCreate")
		if len(created) != 2 {
			t.Fatalf("%d volumes created, want one per source", len(created))
		}
		want := []struct{ name, device string }{
			{"speed-prod-src-cache", "/srv/cache"},
			{"speed-prod-src-repo", "/srv/repo"},
		}
		for i, w := range want {
			o := created[i].Args[0].(client.VolumeCreateOptions)
			if o.Name != w.name || o.Driver != "local" {
				t.Errorf("volume %d: name %q, driver %q", i, o.Name, o.Driver)
			}
			if o.DriverOpts["type"] != "none" || o.DriverOpts["o"] != "bind" || o.DriverOpts["device"] != w.device || len(o.DriverOpts) != 3 {
				t.Errorf("volume %q options %v", o.Name, o.DriverOpts)
			}
			if o.Labels["speed.sandbox.deployment"] != "prod" {
				t.Errorf("volume %q labels %v lack the deployment", o.Name, o.Labels)
			}
			if _, isRecord := o.Labels["speed.sandbox.id"]; isRecord {
				t.Errorf("volume %q carries a sandbox identity", o.Name)
			}
		}
	})
	t.Run("volumes bound right are kept", func(t *testing.T) {
		f := newStartFixture(t, edit)
		f.d.on("VolumeInspect", func(c fakeCall) (any, error) {
			device := map[string]string{"speed-prod-src-repo": "/srv/repo", "speed-prod-src-cache": "/srv/cache"}[c.Args[0].(string)]
			return client.VolumeInspectResult{Volume: volume.Volume{Options: map[string]string{"device": device}}}, nil
		})
		if err := f.rt.startBackend(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		if n := len(f.d.received("VolumeCreate")) + len(f.d.received("VolumeRemove")); n != 0 {
			t.Errorf("%d volume changes over volumes that are right", n)
		}
	})
	t.Run("no source, no volume call", func(t *testing.T) {
		f := newStartFixture(t, nil)
		if err := f.rt.startBackend(t.Context()); err != nil {
			t.Fatal(err)
		}
		if n := len(f.d.received("VolumeInspect")); n != 0 {
			t.Errorf("%d volume look-ups", n)
		}
	})
}

// TestStartHandlesAVolumeBoundElsewhere checks that a mount source volume bound to another
// directory is removed without force and made again, while a volume still in use ends the start
// with ErrInvalidConfig naming it.
func TestStartHandlesAVolumeBoundElsewhere(t *testing.T) {
	edit := func(c *moduleConfig) { c.MountSources = map[string]string{"repo": "/srv/repo"} }
	elsewhere := func(f *startFixture) {
		f.d.on("VolumeInspect", func(fakeCall) (any, error) {
			return client.VolumeInspectResult{Volume: volume.Volume{Options: map[string]string{"device": "/srv/old"}}}, nil
		})
	}
	t.Run("it is removed and made again", func(t *testing.T) {
		f := newStartFixture(t, edit)
		elsewhere(f)
		if err := f.rt.startBackend(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		removed := f.d.received("VolumeRemove")
		if len(removed) != 1 || removed[0].Args[0] != "speed-prod-src-repo" {
			t.Fatalf("removed %v", removed)
		}
		if o := removed[0].Args[1].(client.VolumeRemoveOptions); o.Force {
			t.Error("the volume was removed by force")
		}
		created := f.d.received("VolumeCreate")
		if len(created) != 1 || created[0].Args[0].(client.VolumeCreateOptions).DriverOpts["device"] != "/srv/repo" {
			t.Fatalf("created %v", created)
		}
	})
	t.Run("a volume a container still uses ends the start", func(t *testing.T) {
		f := newStartFixture(t, edit)
		elsewhere(f)
		f.d.fail("VolumeRemove", fmt.Errorf("volume is in use: %w", errdefs.ErrConflict))
		err := f.rt.startBackend(t.Context())
		if !errors.Is(err, sandbox.ErrInvalidConfig) {
			t.Fatalf("start = %v, want ErrInvalidConfig", err)
		}
		for _, want := range []string{"speed-prod-src-repo", `"repo"`, "mount-sources"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the error %q does not name %s", err, want)
			}
		}
		if n := len(f.d.received("VolumeCreate")); n != 0 {
			t.Errorf("%d volumes created", n)
		}
	})
	t.Run("another failure to remove is the daemon's", func(t *testing.T) {
		f := newStartFixture(t, edit)
		elsewhere(f)
		f.d.fail("VolumeRemove", errors.New("boom"))
		if err := f.rt.startBackend(t.Context()); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("start = %v, want ErrRuntimeUnavailable", err)
		}
	})
}

// TestStartupDiagnosticsNameTheIgnoredDiskLimit checks that starting with the disk limit off logs
// one diagnostic saying that Limits.DiskBytes is ignored, and none with it on.
func TestStartupDiagnosticsNameTheIgnoredDiskLimit(t *testing.T) {
	setting := func(f *startFixture) []map[string]any {
		var out []map[string]any
		for _, rec := range f.logs.records(t) {
			if _, ok := rec["setting"]; ok {
				out = append(out, rec)
			}
		}
		return out
	}
	t.Run("off", func(t *testing.T) {
		f := newStartFixture(t, func(c *moduleConfig) { c.DiskLimit = false })
		if err := f.rt.startBackend(t.Context()); err != nil {
			t.Fatal(err)
		}
		got := setting(f)
		if len(got) != 1 {
			t.Fatalf("%d diagnostics, want one: %v", len(got), got)
		}
		rec := got[0]
		if rec["level"] != "INFO" || rec["setting"] != "disk-limit" || rec["value"] != false {
			t.Errorf("diagnostic %v", rec)
		}
		if msg, _ := rec["msg"].(string); !strings.Contains(msg, "Limits.DiskBytes") {
			t.Errorf("the message %q does not name Limits.DiskBytes", msg)
		}
	})
	t.Run("on", func(t *testing.T) {
		f := newStartFixture(t, func(c *moduleConfig) { c.DiskLimit = true })
		if err := f.rt.startBackend(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := setting(f); len(got) != 0 {
			t.Errorf("diagnostics %v with the limit on", got)
		}
	})
}

// TestStartWritesNoRootDirectoryToTheLog checks that starting the backend never writes a mount
// source root directory to the log.
func TestStartWritesNoRootDirectoryToTheLog(t *testing.T) {
	f := newStartFixture(t, func(c *moduleConfig) { c.MountSources = map[string]string{"repo": "/srv/secret-root"} })
	if err := f.rt.startBackend(t.Context()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.logs.text(), "secret-root") {
		t.Errorf("the log carries a mount source root:\n%s", f.logs.text())
	}
}
