package docker

import (
	"archive/tar"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/registry"
	"github.com/moby/moby/api/types/volume"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/sandbox"
)

const (
	ensureNeverStarted = "0001-01-01T00:00:00Z"
	ensureStartedAt    = "2026-12-29T10:00:00Z"
	ensureEnvSecret    = "env-value-that-must-not-be-logged"
	ensureImageName    = "registry.example.com/team/app:1"
	// ensureVolumes is where the fake daemon's volumes are mounted, and ensureSrcData the mountpoint
	// of the "src" source's volume.
	ensureVolumes = "/var/lib/docker/volumes/"
	ensureSrcData = ensureVolumes + "speed-prod-src-src/_data"
)

// refusedMount is the mount a *sandbox.MountNotAllowedError in err carries, and whether err holds
// one.
func refusedMount(err error) (sandbox.Mount, bool) {
	refused, ok := errors.AsType[*sandbox.MountNotAllowedError](err)
	if !ok {
		return sandbox.Mount{}, false
	}
	return sandbox.Mount{Source: refused.Source, SubPath: refused.SubPath, Target: refused.Target}, true
}

// ensureWorld is a fake daemon that keeps one container the way a daemon would: Ensure's creation
// and start calls change what the next inspection answers. It sits on a prestartWorld for the
// archive calls and is configured with one mount source, "src", bound to /srv/src. A container
// created without a sandbox identity is a probe: it gets the ID "probe-<n>", n counting the probes,
// and leaves the kept container alone.
type ensureWorld struct {
	*prestartWorld
	cfg  moduleConfig
	logs *logCapture

	current      *container.InspectResponse
	nextPort     int
	imagePresent bool
	imageOS      string
	imageArch    string
	probes       int
}

func newEnsureWorld(t *testing.T, edit func(*moduleConfig)) *ensureWorld {
	t.Helper()
	w := &ensureWorld{prestartWorld: newPrestartWorld(t), nextPort: 40000, imagePresent: true, imageOS: "linux", imageArch: "amd64"}
	w.cfg = validConfig()
	w.cfg.DiskLimit = true
	w.cfg.MountSources = map[string]string{"src": "/srv/src"}
	if edit != nil {
		edit(&w.cfg)
	}
	checked, err := w.cfg.validate()
	if err != nil {
		t.Fatalf("the configuration of this case is refused: %v", err)
	}
	logger, logs := newLogCapture()
	w.logs = logs
	w.rt = newConfiguredRuntime(w.d, &w.cfg, checked, logger)

	w.d.on("ContainerInspect", func(fakeCall) (any, error) {
		if w.current == nil {
			return nil, errNoSuchObject
		}
		return client.ContainerInspectResult{Container: *w.current}, nil
	})
	w.d.on("ImageInspect", func(fakeCall) (any, error) {
		if !w.imagePresent {
			return nil, errNoSuchObject
		}
		return client.ImageInspectResult{Os: w.imageOS, Architecture: w.imageArch}, nil
	})
	w.d.on("ImagePull", func(fakeCall) (any, error) {
		w.imagePresent = true
		return nil, nil
	})
	w.d.on("VolumeInspect", func(c fakeCall) (any, error) {
		name := c.Args[0].(string)
		for source, root := range w.cfg.MountSources {
			if name == "speed-prod-src-"+source {
				return client.VolumeInspectResult{Volume: volume.Volume{
					Mountpoint: ensureVolumes + name + "/_data", Options: map[string]string{"device": root},
				}}, nil
			}
		}
		return nil, errNoSuchObject
	})
	w.d.on("ContainerCreate", func(c fakeCall) (any, error) {
		opts := c.Args[0].(client.ContainerCreateOptions)
		if _, ok := sandboxIDOf(opts.Config.Labels); !ok {
			w.probes++
			return client.ContainerCreateResult{ID: "probe-" + strconv.Itoa(w.probes)}, nil
		}
		w.current = &container.InspectResponse{
			Image:      "sha256:the-image",
			State:      &container.State{Status: container.StateCreated, StartedAt: ensureNeverStarted},
			Config:     opts.Config,
			HostConfig: opts.HostConfig,
		}
		return client.ContainerCreateResult{ID: "container-1"}, nil
	})
	w.d.on("ContainerStart", func(fakeCall) (any, error) {
		w.current.State = &container.State{Status: container.StateRunning, Running: true, StartedAt: ensureStartedAt}
		ports := network.PortMap{}
		keys := slices.SortedFunc(mapKeys(w.current.HostConfig.PortBindings), func(a, b network.Port) int { return int(a.Num()) - int(b.Num()) })
		for _, k := range keys {
			ports[k] = []network.PortBinding{{HostIP: w.current.HostConfig.PortBindings[k][0].HostIP, HostPort: strconv.Itoa(w.nextPort)}}
			w.nextPort++
		}
		w.current.NetworkSettings = &container.NetworkSettings{Ports: ports}
		return nil, nil
	})
	return w
}

func mapKeys[K comparable, V any](m map[K]V) func(func(K) bool) {
	return func(yield func(K) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// stop turns the kept container into a stopped one that was started before.
func (w *ensureWorld) stop() {
	w.current.State = &container.State{Status: container.StateExited, StartedAt: ensureStartedAt}
	w.current.NetworkSettings = &container.NetworkSettings{}
}

func (w *ensureWorld) ensure(inst sandbox.Instance) ([]sandbox.PublishedPort, error) {
	res, err := w.ensureResult(inst)
	return res.Ports, err
}

func (w *ensureWorld) ensureResult(inst sandbox.Instance) (sandbox.EnsureResult, error) {
	return w.rt.Ensure(w.t.Context(), inst)
}

func (w *ensureWorld) created() client.ContainerCreateOptions {
	w.t.Helper()
	var created []client.ContainerCreateOptions
	for _, c := range w.d.received("ContainerCreate") {
		opts := c.Args[0].(client.ContainerCreateOptions)
		if _, ok := sandboxIDOf(opts.Config.Labels); ok {
			created = append(created, opts)
		}
	}
	if len(created) != 1 {
		w.t.Fatalf("%d containers of the sandbox were created, want 1", len(created))
	}
	return created[0]
}

func (w *ensureWorld) instance() sandbox.Instance {
	inst := w.prestartWorld.instance()
	inst.Image = ensureImageName
	return inst
}

// TestEnsureCreatesWithTheFixedConfig checks that Ensure creates a missing container with the fixed
// configuration (identity, supervisor entrypoint, labels, dropped capabilities, no log driver,
// record volume) and that nothing secret reaches the log.
func TestEnsureCreatesWithTheFixedConfig(t *testing.T) {
	w := newEnsureWorld(t, nil)
	inst := w.instance()
	inst.Env = map[string]string{"B": ensureEnvSecret, "A": "1"}
	if _, err := w.ensure(inst); err != nil {
		t.Fatal(err)
	}
	opts := w.created()
	cfg, host := opts.Config, opts.HostConfig

	if opts.Name != "speed-prod-"+testSandbox {
		t.Errorf("name = %q", opts.Name)
	}
	if cfg.Image != ensureImageName || cfg.User != "1000:1001" {
		t.Errorf("image %q, user %q", cfg.Image, cfg.User)
	}
	wantMain := []string{sandbox.SupervisorPath(prestartDigest(prestartProgram)), "idle"}
	if !slices.Equal(cfg.Entrypoint, wantMain) || len(cfg.Cmd) != 0 {
		t.Errorf("entrypoint %v and command %v, want %v and none", cfg.Entrypoint, cfg.Cmd, wantMain)
	}
	if cfg.WorkingDir != "" {
		t.Errorf("working directory %q overrides the image's", cfg.WorkingDir)
	}
	if want := []string{"A=1", "B=" + ensureEnvSecret}; !slices.Equal(cfg.Env, want) {
		t.Errorf("env = %v", cfg.Env)
	}
	wantLabels := map[string]string{"speed.sandbox.deployment": "prod", "speed.sandbox.id": testSandbox}
	if fmt.Sprint(cfg.Labels) != fmt.Sprint(wantLabels) {
		t.Errorf("labels = %v", cfg.Labels)
	}
	if host.Init == nil || !*host.Init {
		t.Errorf("init = %v", host.Init)
	}
	if !slices.Equal(host.CapDrop, []string{"ALL"}) || len(host.CapAdd) != 0 {
		t.Errorf("capabilities dropped %v, added %v", host.CapDrop, host.CapAdd)
	}
	if !slices.Equal(host.SecurityOpt, []string{"no-new-privileges"}) || host.Privileged {
		t.Errorf("security options %v, privileged %v", host.SecurityOpt, host.Privileged)
	}
	if host.LogConfig.Type != "none" {
		t.Errorf("log driver %q", host.LogConfig.Type)
	}
	if host.NetworkMode != "speed-sandbox" {
		t.Errorf("network %q", host.NetworkMode)
	}
	if host.AutoRemove || host.RestartPolicy.Name != "" {
		t.Errorf("auto-remove %v, restart policy %q", host.AutoRemove, host.RestartPolicy.Name)
	}

	vols := w.d.received("VolumeCreate")
	if len(vols) != 1 {
		t.Fatalf("%d volumes created, want the record volume", len(vols))
	}
	vopts := vols[0].Args[0].(client.VolumeCreateOptions)
	if vopts.Name != "speed-prod-"+testSandbox+"-record" || fmt.Sprint(vopts.Labels) != fmt.Sprint(wantLabels) {
		t.Errorf("record volume %q with labels %v", vopts.Name, vopts.Labels)
	}
	if len(host.Mounts) != 1 || host.Mounts[0].Source != vopts.Name || host.Mounts[0].Target != sandbox.RecordDir || host.Mounts[0].Type != mount.TypeVolume {
		t.Errorf("mounts = %+v, want the record volume only", host.Mounts)
	}

	t.Run("an isolated instance joins the isolated network", func(t *testing.T) {
		iso := newEnsureWorld(t, nil)
		inst := iso.instance()
		inst.Isolated = true
		if _, err := iso.ensure(inst); err != nil {
			t.Fatal(err)
		}
		if got := iso.created().HostConfig.NetworkMode; got != "speed-sandbox-isolated" {
			t.Errorf("network %q", got)
		}
	})
	t.Run("the order of the calls is look, check, make, prepare, start, read", func(t *testing.T) {
		var order []string
		for _, c := range w.d.calls {
			if n := len(order); n == 0 || order[n-1] != c.Method {
				order = append(order, c.Method)
			}
		}
		want := []string{"ContainerInspect", "ImageInspect", "VolumeCreate", "ContainerCreate"}
		if !slices.Equal(order[:4], want) || order[len(order)-2] != "ContainerStart" || order[len(order)-1] != "ContainerInspect" {
			t.Errorf("calls = %v", order)
		}
	})
	t.Run("nothing secret reaches the log", func(t *testing.T) {
		text := w.logs.text()
		for _, leak := range []string{ensureEnvSecret, ensureImageName, "/srv/src"} {
			if strings.Contains(text, leak) {
				t.Errorf("the log holds %q", leak)
			}
		}
	})
}

// TestEnsureMapsMountsPortsAndLimits checks that the instance's mounts, ports and resource limits
// become the container's volume mounts, port bindings on the publish address and cgroup limits, and
// that zero limits and a disabled disk limit set nothing.
func TestEnsureMapsMountsPortsAndLimits(t *testing.T) {
	w := newEnsureWorld(t, func(c *moduleConfig) { c.PublishAddress = "127.0.0.2" })
	mountFS{}.dir("/work", "/ro").install(w.d)
	inst := w.instance()
	inst.Mounts = []sandbox.Mount{
		{Source: "src", SubPath: "a/b", Target: "/work"},
		{Source: "src", Target: "/ro", ReadOnly: true},
	}
	inst.Ports = []sandbox.Port{{Port: 8080}, {Port: 53, Protocol: sandbox.UDP}}
	inst.Limits = sandbox.Limits{CPUMillis: 1500, MemoryBytes: 256 << 20, PIDs: 64, DiskBytes: 1 << 30}
	if _, err := w.ensure(inst); err != nil {
		t.Fatal(err)
	}
	opts := w.created()
	host := opts.HostConfig

	want := []mount.Mount{
		{Type: mount.TypeVolume, Source: "speed-prod-src-src", Target: "/work", VolumeOptions: &mount.VolumeOptions{NoCopy: true, Subpath: "a/b"}},
		{Type: mount.TypeVolume, Source: "speed-prod-src-src", Target: "/ro", ReadOnly: true, VolumeOptions: &mount.VolumeOptions{NoCopy: true}},
	}
	if len(host.Mounts) != 3 {
		t.Fatalf("mounts = %+v", host.Mounts)
	}
	for i, m := range want {
		got := host.Mounts[i]
		if got.Type != m.Type || got.Source != m.Source || got.Target != m.Target || got.ReadOnly != m.ReadOnly || got.VolumeOptions.NoCopy != m.VolumeOptions.NoCopy || got.VolumeOptions.Subpath != m.VolumeOptions.Subpath || len(got.VolumeOptions.Labels) != 0 {
			t.Errorf("mount %d = %+v (%+v), want %+v (%+v)", i, got, got.VolumeOptions, m, m.VolumeOptions)
		}
	}
	if host.Mounts[2].Target != sandbox.RecordDir {
		t.Errorf("the last mount is %+v, want the record volume", host.Mounts[2])
	}

	tcp, udp := network.MustParsePort("8080/tcp"), network.MustParsePort("53/udp")
	for _, p := range []network.Port{tcp, udp} {
		if _, ok := opts.Config.ExposedPorts[p]; !ok {
			t.Errorf("port %v is not exposed", p)
		}
		b := host.PortBindings[p]
		if len(b) != 1 || b[0].HostIP != netip.MustParseAddr("127.0.0.2") || b[0].HostPort != "" {
			t.Errorf("binding of %v = %+v, want the publish address and a port the daemon allocates", p, b)
		}
	}
	if len(host.PortBindings) != 2 {
		t.Errorf("%d bindings", len(host.PortBindings))
	}

	if host.NanoCPUs != 1_500_000_000 || host.Memory != 256<<20 || host.PidsLimit == nil || *host.PidsLimit != 64 {
		t.Errorf("cpu %d, memory %d, pids %v", host.NanoCPUs, host.Memory, host.PidsLimit)
	}
	if host.StorageOpt["size"] != strconv.Itoa(1<<30) || len(host.StorageOpt) != 1 {
		t.Errorf("storage options = %v", host.StorageOpt)
	}

	t.Run("limits of zero are not set", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		if _, err := w.ensure(w.instance()); err != nil {
			t.Fatal(err)
		}
		h := w.created().HostConfig
		if h.NanoCPUs != 0 || h.Memory != 0 || h.PidsLimit != nil || h.StorageOpt != nil {
			t.Errorf("cpu %d, memory %d, pids %v, storage %v", h.NanoCPUs, h.Memory, h.PidsLimit, h.StorageOpt)
		}
	})
	t.Run("the disk limit is ignored when it is off", func(t *testing.T) {
		w := newEnsureWorld(t, func(c *moduleConfig) { c.DiskLimit = false })
		inst := w.instance()
		inst.Limits.DiskBytes = 1 << 30
		if _, err := w.ensure(inst); err != nil {
			t.Fatal(err)
		}
		if h := w.created().HostConfig; h.StorageOpt != nil {
			t.Errorf("storage options %v with the disk limit off", h.StorageOpt)
		}
	})
}

// TestEnsureOnARunningContainerOnlyPlacesTheSupervisor checks that Ensure on a running container
// neither creates nor starts it and only places the supervisor, returning its current ports.
func TestEnsureOnARunningContainerOnlyPlacesTheSupervisor(t *testing.T) {
	w := newEnsureWorld(t, nil)
	inst := w.instance()
	inst.Ports = []sandbox.Port{{Port: 8080}}
	if _, err := w.ensure(inst); err != nil {
		t.Fatal(err)
	}
	creates, starts := len(w.d.received("ContainerCreate")), len(w.d.received("ContainerStart"))
	w.d.calls = nil
	w.puts, w.getList = nil, nil

	ports, err := w.ensure(inst)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.d.received("ContainerCreate"))+len(w.d.received("ContainerStart")) != 0 || creates != 1 || starts != 1 {
		t.Errorf("a running container was made or started again")
	}
	for _, m := range []string{"ContainerStatPath", "ContainerDiff", "VolumeInspect", "ImagePull", "VolumeCreate"} {
		if n := len(w.d.received(m)); n != 0 {
			t.Errorf("%d %s calls on a running container", n, m)
		}
	}
	if len(w.puts) != 2 || w.puts[0].Dest != "/" || w.puts[1].Dest != sandbox.SupervisorDir || w.puts[1].Entries[0].Name != "call" {
		t.Errorf("archives put: %+v, want the supervisor and the call program only", w.puts)
	}
	for _, p := range w.puts {
		for _, e := range p.Entries {
			if e.Name == "generation" {
				t.Errorf("a generation was written into a running container")
			}
		}
	}
	if len(ports) != 1 || ports[0].HostPort != 40000 {
		t.Errorf("ports = %+v", ports)
	}
}

const (
	ensureKindNew     = "new"
	ensureKindStopped = "stopped"
	ensureKindRunning = "running"
)

var ensureKinds = []string{ensureKindNew, ensureKindStopped, ensureKindRunning}

// ensureWithCallPath runs Ensure on a container of the given kind, a missing one, a stopped one that
// was started before or a running one, with call as what the container holds at sandbox.CallPath
// (nothing when nil). edit changes the world and the instance before anything runs. The world's
// calls and puts are those of the final Ensure only.
func ensureWithCallPath(t *testing.T, kind string, call []tarEntry, edit func(*ensureWorld, *sandbox.Instance)) (*ensureWorld, sandbox.EnsureResult, error) {
	t.Helper()
	w := newEnsureWorld(t, nil)
	inst := w.instance()
	if edit != nil {
		edit(w, &inst)
	}
	if kind != ensureKindNew {
		if _, err := w.ensure(inst); err != nil {
			t.Fatal(err)
		}
		if kind == ensureKindStopped {
			w.stop()
			w.files[mountTargetRecordPath] = []tarEntry{{Name: "mount-targets", Body: "{}"}}
		}
		w.d.calls = nil
		w.puts, w.getList = nil, nil
	}
	if call != nil {
		w.files[sandbox.CallPath] = call
	}
	res, err := w.ensureResult(inst)
	return w, res, err
}

// callPuts are the archives the world received that put a file named call.
func (w *ensureWorld) callPuts() []prestartPut {
	var out []prestartPut
	for _, p := range w.puts {
		if slices.ContainsFunc(p.Entries, func(e prestartPutEntry) bool { return e.Name == "call" }) {
			out = append(out, p)
		}
	}
	return out
}

func wantCallPut(program []byte) prestartPut {
	return prestartPut{Dest: sandbox.SupervisorDir, Entries: []prestartPutEntry{{Name: "call", Mode: 0o755, Body: string(program)}}}
}

// TestEnsurePlacesCallPath checks that Ensure on a new, a stopped and a running container puts the
// supervisor program for the image's architecture at sandbox.CallPath, as a root-owned file of mode
// 0755 into the supervisor directory, after the supervisor itself.
func TestEnsurePlacesCallPath(t *testing.T) {
	programs := map[string][]byte{"amd64": prestartProgram, "arm64": []byte("another program")}
	for arch, program := range programs {
		for _, kind := range ensureKinds {
			t.Run(kind+" "+arch, func(t *testing.T) {
				w, res, err := ensureWithCallPath(t, kind, nil, func(w *ensureWorld, _ *sandbox.Instance) { w.imageArch = arch })
				if err != nil {
					t.Fatal(err)
				}
				if res.Arch != arch {
					t.Errorf("Arch = %q, want %q", res.Arch, arch)
				}
				calls := w.callPuts()
				if len(calls) != 1 || !equalPut(calls[0], wantCallPut(program)) {
					t.Fatalf("the archives that put the call program are %+v, want one: %+v", calls, wantCallPut(program))
				}
				supervisorAt := slices.IndexFunc(w.puts, func(p prestartPut) bool {
					return slices.ContainsFunc(p.Entries, func(e prestartPutEntry) bool { return strings.HasSuffix(e.Name, "/supervisor") })
				})
				if callAt := slices.IndexFunc(w.puts, func(p prestartPut) bool { return equalPut(p, calls[0]) }); supervisorAt < 0 || callAt < supervisorAt {
					t.Errorf("the supervisor is put at %d and the call program at %d, want the supervisor first", supervisorAt, callAt)
				}
			})
		}
	}
}

// TestEnsureLeavesCurrentCallPath checks that a call program that is already right, with the
// program's content, owned by root, readable and executable by others and not writable by the run
// identity (any identity for uid 0), is not put again by Ensure on any kind of container, and that
// it is read once to be compared.
func TestEnsureLeavesCurrentCallPath(t *testing.T) {
	cases := map[string]struct {
		call tarEntry
		uid0 bool
	}{
		"mode 0755":                   {call: tarEntry{Mode: 0o755}},
		"mode 0555":                   {call: tarEntry{Mode: 0o555}},
		"another group can write it":  {call: tarEntry{GID: 5, Mode: 0o775}},
		"a uid 0 identity, mode 0755": {call: tarEntry{Mode: 0o755}, uid0: true},
		"a uid 0 identity, mode 0555": {call: tarEntry{Mode: 0o555}, uid0: true},
	}
	for name, c := range cases {
		for _, kind := range ensureKinds {
			t.Run(name+" "+kind, func(t *testing.T) {
				c.call.Name, c.call.Body = "call", string(prestartProgram)
				w, _, err := ensureWithCallPath(t, kind, []tarEntry{c.call}, func(_ *ensureWorld, inst *sandbox.Instance) {
					if c.uid0 {
						inst.User = sandbox.User{}
					}
				})
				if err != nil {
					t.Fatal(err)
				}
				if calls := w.callPuts(); len(calls) != 0 {
					t.Errorf("a current call program was put again: %+v", calls)
				}
				reads := 0
				for _, p := range w.getList {
					if p == sandbox.CallPath {
						reads++
					}
				}
				if reads != 1 {
					t.Errorf("the call program was read %d times, want once", reads)
				}
			})
		}
	}
}

// TestEnsureReplacesStaleCallPath checks that a regular file at sandbox.CallPath that holds other
// content, belongs to someone else, can be written by the run identity or cannot be executed is
// replaced by the current program with one archive put, on every kind of container.
func TestEnsureReplacesStaleCallPath(t *testing.T) {
	current := string(prestartProgram)
	cases := map[string]struct {
		call tarEntry
		uid0 bool
	}{
		"other content":                   {call: tarEntry{Mode: 0o755, Body: "an older program"}},
		"a longer file":                   {call: tarEntry{Mode: 0o755, Body: current + "x"}},
		"a shorter file":                  {call: tarEntry{Mode: 0o755, Body: current[:5]}},
		"an empty file":                   {call: tarEntry{Mode: 0o755}},
		"another owner":                   {call: tarEntry{UID: 5, Mode: 0o755, Body: current}},
		"the run identity as owner":       {call: tarEntry{UID: 1000, Mode: 0o755, Body: current}},
		"the group of the run identity":   {call: tarEntry{GID: 1001, Mode: 0o775, Body: current}},
		"everyone can write it":           {call: tarEntry{Mode: 0o777, Body: current}},
		"others cannot execute it":        {call: tarEntry{Mode: 0o750, Body: current}},
		"others cannot read it":           {call: tarEntry{Mode: 0o711, Body: current}},
		"other content, a uid 0 identity": {call: tarEntry{Mode: 0o755, Body: "an older program"}, uid0: true},
		"another owner, a uid 0 identity": {call: tarEntry{UID: 5, Mode: 0o755, Body: current}, uid0: true},
	}
	for name, c := range cases {
		for _, kind := range ensureKinds {
			t.Run(name+" "+kind, func(t *testing.T) {
				c.call.Name = "call"
				w, _, err := ensureWithCallPath(t, kind, []tarEntry{c.call}, func(_ *ensureWorld, inst *sandbox.Instance) {
					if c.uid0 {
						inst.User = sandbox.User{}
					}
				})
				if err != nil {
					t.Fatal(err)
				}
				if calls := w.callPuts(); len(calls) != 1 || !equalPut(calls[0], wantCallPut(prestartProgram)) {
					t.Errorf("the archives that put the call program are %+v, want one: %+v", calls, wantCallPut(prestartProgram))
				}
			})
		}
	}
}

// TestEnsureRefusesACallPathThatIsNotARegularFile checks that a directory, a symbolic link or
// another kind of entry at sandbox.CallPath fails Ensure with ErrImageUnusable, with the zero
// result, without any archive put of the call program and without starting the container.
func TestEnsureRefusesACallPathThatIsNotARegularFile(t *testing.T) {
	cases := map[string]tarEntry{
		"a directory":     {Name: "call", Dir: true, Mode: 0o755},
		"a symbolic link": {Name: "call", Mode: 0o777, Linkname: "/bin/sh"},
		"a named pipe":    {Name: "call", Mode: 0o644, Type: tar.TypeFifo},
		"a hard link":     {Name: "call", Mode: 0o644, Linkname: ".speed-sandbox/generation", Type: tar.TypeLink},
	}
	for name, entry := range cases {
		for _, kind := range ensureKinds {
			t.Run(name+" "+kind, func(t *testing.T) {
				w, res, err := ensureWithCallPath(t, kind, []tarEntry{entry}, nil)
				if !errors.Is(err, sandbox.ErrImageUnusable) {
					t.Fatalf("got %v, want ErrImageUnusable", err)
				}
				if res.Arch != "" || res.Ports != nil {
					t.Errorf("a failed Ensure returned %+v", res)
				}
				if calls := w.callPuts(); len(calls) != 0 {
					t.Errorf("the call program was put over a path that is not a regular file: %+v", calls)
				}
				if n := len(w.d.received("ContainerStart")); n != 0 {
					t.Errorf("a container that was refused was started %d times", n)
				}
			})
		}
	}
}

// TestEnsureStartsAStoppedContainer checks that Ensure starts an existing stopped container after
// placing the supervisor, resolving and recording the mount targets of one never started, and
// checking one started before against its record.
func TestEnsureStartsAStoppedContainer(t *testing.T) {
	t.Run("one that was never started has its targets resolved and recorded", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		mountFS{}.dir("/work").install(w.d)
		inst := w.instance()
		inst.Mounts = []sandbox.Mount{{Source: "src", Target: "/work"}}
		w.current = &container.InspectResponse{
			Image:      "sha256:the-image",
			State:      &container.State{Status: container.StateCreated, StartedAt: ensureNeverStarted},
			Config:     &container.Config{Entrypoint: ensureCurrentEntrypoint()},
			HostConfig: &container.HostConfig{},
		}
		if _, err := w.ensure(inst); err != nil {
			t.Fatal(err)
		}
		if n := len(w.d.received("ContainerCreate")); n != 0 {
			t.Errorf("%d containers created over an existing one", n)
		}
		if n := len(w.d.received("ContainerStart")); n != 1 {
			t.Errorf("%d starts", n)
		}
		recorded := false
		for _, p := range w.puts {
			for _, e := range p.Entries {
				recorded = recorded || strings.HasSuffix(e.Name, "/mount-targets")
			}
		}
		if !recorded {
			t.Errorf("the resolution was not recorded: %+v", w.puts)
		}
		var gotGeneration bool
		for _, p := range w.puts {
			for _, e := range p.Entries {
				gotGeneration = gotGeneration || (e.Name == "generation" && e.Body == "7")
			}
		}
		if !gotGeneration {
			t.Errorf("the generation was not written before the start")
		}
	})

	t.Run("one that was started before is compared with its record", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		w.current = &container.InspectResponse{
			Image:      "sha256:the-image",
			State:      &container.State{Status: container.StateExited, StartedAt: ensureStartedAt},
			HostConfig: &container.HostConfig{},
		}
		_, err := w.ensure(w.instance())
		if !errors.Is(err, sandbox.ErrMountNotAllowed) {
			t.Fatalf("Ensure without a record = %v, want ErrMountNotAllowed", err)
		}
		if n := len(w.d.received("ContainerStart")); n != 0 {
			t.Errorf("a container with no record was started")
		}
		w.files[mountTargetRecordPath] = []tarEntry{{Name: "mount-targets", Body: "{}"}}
		if _, err := w.ensure(w.instance()); err != nil {
			t.Fatalf("Ensure with a record: %v", err)
		}
		if n := len(w.d.received("ContainerStart")); n != 1 {
			t.Errorf("%d starts", n)
		}
		if n := len(w.d.received("ContainerDiff")); n != 0 {
			t.Errorf("a started container had its diff read")
		}
	})

	t.Run("the supervisor goes in before the start", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		if _, err := w.ensure(w.instance()); err != nil {
			t.Fatal(err)
		}
		w.stop()
		w.files[mountTargetRecordPath] = []tarEntry{{Name: "mount-targets", Body: "{}"}}
		w.d.calls = nil
		if _, err := w.ensure(w.instance()); err != nil {
			t.Fatal(err)
		}
		var firstStart, lastPut int
		for i, c := range w.d.calls {
			switch c.Method {
			case "ContainerStart":
				firstStart = i
			case "CopyToContainer":
				lastPut = i
			}
		}
		if lastPut > firstStart || firstStart == 0 {
			t.Errorf("the last archive put is call %d, the start call %d", lastPut, firstStart)
		}
	})
}

// ensureCurrentEntrypoint is the main process of a container made for the test instance on amd64.
func ensureCurrentEntrypoint() []string {
	return []string{sandbox.SupervisorPath(prestartDigest(prestartProgram)), "idle"}
}

// TestEnsureChecksTheMountSourcesOfAnExistingContainer checks that a stopped container whose
// instance mounts an undeclared source is not started, and that a running one is not disturbed.
func TestEnsureChecksTheMountSourcesOfAnExistingContainer(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    container.ContainerState
		startedAt string
	}{
		{"one that was never started", container.StateCreated, ensureNeverStarted},
		{"one that was started before", container.StateExited, ensureStartedAt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newEnsureWorld(t, nil)
			w.files[mountTargetRecordPath] = []tarEntry{{Name: "mount-targets", Body: "{}"}}
			inst := w.instance()
			inst.Mounts = []sandbox.Mount{{Source: "src", Target: "/work"}, {Source: "gone", Target: "/gone"}}
			w.current = &container.InspectResponse{
				Image:      "sha256:the-image",
				State:      &container.State{Status: tc.status, StartedAt: tc.startedAt},
				Config:     &container.Config{Entrypoint: ensureCurrentEntrypoint()},
				HostConfig: &container.HostConfig{},
			}
			_, err := w.ensure(inst)
			if !errors.Is(err, sandbox.ErrMountNotAllowed) || !strings.Contains(err.Error(), `"gone"`) {
				t.Fatalf("Ensure = %v, want ErrMountNotAllowed naming the source", err)
			}
			for _, m := range []string{"ContainerStart", "ContainerRemove", "ContainerCreate", "CopyToContainer"} {
				if n := len(w.d.received(m)); n != 0 {
					t.Errorf("%d %s calls for an undeclared source", n, m)
				}
			}

			w.current.State = &container.State{Status: container.StateRunning, Running: true, StartedAt: ensureStartedAt}
			w.current.NetworkSettings = &container.NetworkSettings{}
			if _, err := w.ensure(inst); err != nil {
				t.Fatalf("Ensure on the running container = %v", err)
			}
			if n := len(w.d.received("ContainerStart")); n != 0 {
				t.Errorf("%d starts of a running container", n)
			}
		})
	}
}

// TestEnsureMakesAgainANeverStartedContainerWithAnOldSupervisor checks that a never-started
// container whose main process is an earlier supervisor is removed together with its anonymous
// volumes and made again with the record volume kept, and that one started before is not.
func TestEnsureMakesAgainANeverStartedContainerWithAnOldSupervisor(t *testing.T) {
	old := []string{sandbox.SupervisorPath(prestartDigest([]byte("an earlier supervisor program"))), "idle"}
	existing := func(w *ensureWorld, startedAt string) {
		w.current = &container.InspectResponse{
			Image:      "sha256:the-image",
			State:      &container.State{Status: container.StateCreated, StartedAt: startedAt},
			Config:     &container.Config{Entrypoint: old},
			HostConfig: &container.HostConfig{},
		}
		w.d.on("ContainerRemove", func(fakeCall) (any, error) {
			w.current = nil
			return nil, nil
		})
	}

	w := newEnsureWorld(t, nil)
	existing(w, ensureNeverStarted)
	if _, err := w.ensure(w.instance()); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, c := range w.d.calls {
		if c.Method == "ContainerRemove" || c.Method == "ContainerCreate" || c.Method == "ContainerStart" {
			order = append(order, c.Method)
		}
	}
	if want := []string{"ContainerRemove", "ContainerCreate", "ContainerStart"}; !slices.Equal(order, want) {
		t.Fatalf("calls = %v, want %v", order, want)
	}
	remove := w.d.received("ContainerRemove")[0]
	if remove.Args[0] != prestartContainer || !remove.Args[1].(client.ContainerRemoveOptions).RemoveVolumes {
		t.Errorf("removed %v with %+v, want its anonymous volumes removed with it", remove.Args[0], remove.Args[1])
	}
	if got := w.created().Config.Entrypoint; !slices.Equal(got, ensureCurrentEntrypoint()) {
		t.Errorf("entrypoint of the new container = %v, want %v", got, ensureCurrentEntrypoint())
	}
	if n := len(w.d.received("VolumeRemove")); n != 0 {
		t.Errorf("%d volumes removed", n)
	}

	t.Run("one that was started before is not removed", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		existing(w, ensureStartedAt)
		w.files[mountTargetRecordPath] = []tarEntry{{Name: "mount-targets", Body: "{}"}}
		if _, err := w.ensure(w.instance()); err != nil {
			t.Fatal(err)
		}
		if n := len(w.d.received("ContainerRemove")) + len(w.d.received("ContainerCreate")); n != 0 {
			t.Errorf("%d removals and creations of a container started before", n)
		}
		if n := len(w.d.received("ContainerStart")); n != 1 {
			t.Errorf("%d starts", n)
		}
	})
	t.Run("one with no supervisor for its architecture is not removed", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		existing(w, ensureNeverStarted)
		w.imageArch = "riscv64"
		if _, err := w.ensure(w.instance()); !errors.Is(err, sandbox.ErrSupervisorUnavailable) {
			t.Fatalf("Ensure = %v, want ErrSupervisorUnavailable", err)
		}
		if n := len(w.d.received("ContainerRemove")); n != 0 {
			t.Errorf("%d removals", n)
		}
	})
}

// TestEnsurePullPolicy checks that the pull policy decides whether the image is pulled, and that
// the always policy pulls before a creation but not when restarting an existing container.
func TestEnsurePullPolicy(t *testing.T) {
	cases := []struct {
		name    string
		pull    string
		present bool
		pulls   int
	}{
		{"missing and present", pullMissing, true, 0},
		{"missing and absent", pullMissing, false, 1},
		{"always and present", pullAlways, true, 1},
		{"always and absent", pullAlways, false, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newEnsureWorld(t, func(c *moduleConfig) { c.Pull = tc.pull })
			w.imagePresent = tc.present
			if _, err := w.ensure(w.instance()); err != nil {
				t.Fatal(err)
			}
			if n := len(w.d.received("ImagePull")); n != tc.pulls {
				t.Errorf("%d pulls, want %d", n, tc.pulls)
			}
		})
	}
	t.Run("always pulls before every creation and not for a container that exists", func(t *testing.T) {
		w := newEnsureWorld(t, func(c *moduleConfig) { c.Pull = pullAlways })
		if _, err := w.ensure(w.instance()); err != nil {
			t.Fatal(err)
		}
		w.stop()
		w.files[mountTargetRecordPath] = []tarEntry{{Name: "mount-targets", Body: "{}"}}
		if _, err := w.ensure(w.instance()); err != nil {
			t.Fatal(err)
		}
		if n := len(w.d.received("ImagePull")); n != 1 {
			t.Errorf("%d pulls over one creation and one restart", n)
		}
	})
}

// TestEnsureUsesTheMatchingRegistryCredentials checks that a pull sends the credentials of the
// registry the image name belongs to, none for an unlisted registry, and that no credential or
// image name reaches the log.
func TestEnsureUsesTheMatchingRegistryCredentials(t *testing.T) {
	edit := func(c *moduleConfig) {
		c.Pull = pullAlways
		c.Registries = map[string]registryConfig{
			"registry.example.com": {Username: "alice", Password: "pw-private"},
			"docker.io":            {Username: "hub", Password: "pw-hub"},
			"other.example.com":    {Username: "bob", Password: "pw-other"},
		}
	}
	decode := func(t *testing.T, w *ensureWorld) registry.AuthConfig {
		t.Helper()
		pulls := w.d.received("ImagePull")
		if len(pulls) != 1 {
			t.Fatalf("%d pulls", len(pulls))
		}
		raw := pulls[0].Args[1].(client.ImagePullOptions).RegistryAuth
		if raw == "" {
			return registry.AuthConfig{}
		}
		body, err := base64.URLEncoding.DecodeString(raw)
		if err != nil {
			t.Fatal(err)
		}
		var auth registry.AuthConfig
		if err := json.Unmarshal(body, &auth); err != nil {
			t.Fatal(err)
		}
		return auth
	}
	for _, tc := range []struct{ name, image, user, server string }{
		{"a named registry", ensureImageName, "alice", "registry.example.com"},
		{"a registry with a port", "other.example.com/app", "bob", "other.example.com"},
		{"docker hub, by a plain name", "busybox:1", "hub", "docker.io"},
		{"docker hub, by a user name", "someone/app", "hub", "docker.io"},
		{"a registry with no entry", "unknown.example.com/app", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newEnsureWorld(t, edit)
			inst := w.instance()
			inst.Image = tc.image
			if _, err := w.ensure(inst); err != nil {
				t.Fatal(err)
			}
			auth := decode(t, w)
			if auth.Username != tc.user || auth.ServerAddress != tc.server {
				t.Errorf("credential for %q = %+v, want user %q at %q", tc.image, auth, tc.user, tc.server)
			}
			text := w.logs.text()
			for _, leak := range []string{"pw-private", "pw-hub", "pw-other", "alice", tc.image} {
				if strings.Contains(text, leak) {
					t.Errorf("the log holds %q", leak)
				}
			}
		})
	}
}

// TestEnsureRefusesAnUndeclaredMountSource checks that a mount naming a source the configuration
// does not declare is refused with ErrMountNotAllowed carrying that mount before any daemon object
// is made.
func TestEnsureRefusesAnUndeclaredMountSource(t *testing.T) {
	w := newEnsureWorld(t, nil)
	inst := w.instance()
	undeclared := sandbox.Mount{Source: "elsewhere", SubPath: "y", Target: "/b"}
	inst.Mounts = []sandbox.Mount{{Source: "src", Target: "/a"}, undeclared}
	_, err := w.ensure(inst)
	if !errors.Is(err, sandbox.ErrMountNotAllowed) || !strings.Contains(err.Error(), `"elsewhere"`) {
		t.Fatalf("Ensure = %v, want ErrMountNotAllowed naming the source", err)
	}
	if got, ok := refusedMount(err); !ok || got != undeclared {
		t.Errorf("the refusal carries %+v (%v), want %+v", got, ok, undeclared)
	}
	for _, m := range []string{"ContainerCreate", "VolumeCreate", "ImagePull", "VolumeInspect", "ImageInspect"} {
		if n := len(w.d.received(m)); n != 0 {
			t.Errorf("%d %s calls for an undeclared source", n, m)
		}
	}
}

// TestEnsureChecksEachMountSourceVolumeBeforeCreate checks that each mount source volume is
// inspected once and that a missing, differently bound or optionless volume is refused with
// ErrMountNotAllowed before anything is created, while a failed look-up is a runtime failure.
func TestEnsureChecksEachMountSourceVolumeBeforeCreate(t *testing.T) {
	two := func(c *moduleConfig) { c.MountSources = map[string]string{"src": "/srv/src", "cache": "/srv/cache"} }
	for _, tc := range []struct {
		name  string
		setup func(w *ensureWorld)
	}{
		{"a volume that does not exist", func(w *ensureWorld) {
			w.d.fail("VolumeInspect", errNoSuchObject)
		}},
		{"a volume bound to another directory", func(w *ensureWorld) {
			w.d.on("VolumeInspect", func(fakeCall) (any, error) {
				return client.VolumeInspectResult{Volume: volume.Volume{Options: map[string]string{"device": "/srv/other"}}}, nil
			})
		}},
		{"a volume with no options", func(w *ensureWorld) {
			w.d.on("VolumeInspect", func(fakeCall) (any, error) { return client.VolumeInspectResult{}, nil })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newEnsureWorld(t, two)
			tc.setup(w)
			inst := w.instance()
			inst.Mounts = []sandbox.Mount{{Source: "src", SubPath: "x", Target: "/a"}}
			_, err := w.ensure(inst)
			if !errors.Is(err, sandbox.ErrMountNotAllowed) {
				t.Fatalf("Ensure = %v, want ErrMountNotAllowed", err)
			}
			if got, ok := refusedMount(err); !ok || got != (sandbox.Mount{Source: "src"}) {
				t.Errorf("the refusal carries %+v (%v), want the source alone", got, ok)
			}
			if strings.Contains(err.Error(), "/srv/") {
				t.Errorf("the error names a root directory: %v", err)
			}
			for _, m := range []string{"ContainerCreate", "VolumeCreate", "VolumeRemove", "ImagePull"} {
				if n := len(w.d.received(m)); n != 0 {
					t.Errorf("%d %s calls after a refused volume", n, m)
				}
			}
		})
	}
	t.Run("each source used is looked at once", func(t *testing.T) {
		w := newEnsureWorld(t, two)
		mountFS{}.dir("/a", "/b", "/c").install(w.d)
		inst := w.instance()
		inst.Mounts = []sandbox.Mount{{Source: "src", Target: "/a"}, {Source: "cache", Target: "/b"}, {Source: "src", SubPath: "x", Target: "/c"}}
		if _, err := w.ensure(inst); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, c := range w.d.received("VolumeInspect") {
			names = append(names, c.Args[0].(string))
		}
		slices.Sort(names)
		if !slices.Equal(names, []string{"speed-prod-src-cache", "speed-prod-src-src"}) {
			t.Errorf("volumes looked at: %v", names)
		}
	})
	t.Run("a failed look-up is a runtime failure", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		w.d.fail("VolumeInspect", errors.New("connection refused"))
		inst := w.instance()
		inst.Mounts = []sandbox.Mount{{Source: "src", Target: "/a"}}
		if _, err := w.ensure(inst); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("Ensure = %v, want ErrRuntimeUnavailable", err)
		}
	})
}

// TestEnsureRefusesANonLinuxImage checks that an image that is not a Linux image is refused with
// ErrImageUnusable, and one of an architecture with no supervisor with ErrSupervisorUnavailable,
// before any container or volume is created.
func TestEnsureRefusesANonLinuxImage(t *testing.T) {
	w := newEnsureWorld(t, nil)
	w.imageOS = "windows"
	_, err := w.ensure(w.instance())
	if !errors.Is(err, sandbox.ErrImageUnusable) {
		t.Fatalf("Ensure = %v, want ErrImageUnusable", err)
	}
	for _, m := range []string{"ContainerCreate", "VolumeCreate"} {
		if n := len(w.d.received(m)); n != 0 {
			t.Errorf("%d %s calls for a non-Linux image", n, m)
		}
	}

	t.Run("an image of an architecture the instance has no supervisor for", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		w.imageArch = "riscv64"
		_, err := w.ensure(w.instance())
		if !errors.Is(err, sandbox.ErrSupervisorUnavailable) {
			t.Fatalf("Ensure = %v, want ErrSupervisorUnavailable", err)
		}
		for _, m := range []string{"ContainerCreate", "VolumeCreate"} {
			if n := len(w.d.received(m)); n != 0 {
				t.Errorf("%d %s calls without a supervisor", n, m)
			}
		}
	})
}

// TestEnsureMapsAPullFailureToImageUnusable checks that a pull the daemon answered with an error,
// in its answer or in its answer stream, is ErrImageUnusable, while a failure without an answer is
// ErrRuntimeUnavailable.
func TestEnsureMapsAPullFailureToImageUnusable(t *testing.T) {
	t.Run("an answer of the daemon", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		w.imagePresent = false
		w.d.on("ImagePull", func(fakeCall) (any, error) { return nil, fmt.Errorf("pull access denied: %w", errdefs.ErrNotFound) })
		_, err := w.ensure(w.instance())
		if !errors.Is(err, sandbox.ErrImageUnusable) || errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("Ensure = %v, want ErrImageUnusable alone", err)
		}
		if !errors.Is(err, errdefs.ErrNotFound) {
			t.Errorf("the daemon's error is lost: %v", err)
		}
		if n := len(w.d.received("ContainerCreate")); n != 0 {
			t.Errorf("a container was made after a failed pull")
		}
	})
	t.Run("a failure with no answer", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		w.imagePresent = false
		w.d.on("ImagePull", func(fakeCall) (any, error) { return nil, errors.New("dial unix: connection refused") })
		_, err := w.ensure(w.instance())
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || errors.Is(err, sandbox.ErrImageUnusable) {
			t.Fatalf("Ensure = %v, want ErrRuntimeUnavailable alone", err)
		}
	})
	t.Run("an error the daemon reported inside the answer stream", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		w.imagePresent = false
		w.d.on("ImagePull", func(fakeCall) (any, error) {
			return &fakePull{err: &jsonstream.Error{Message: "no matching manifest for linux/amd64 in the manifest list entries"}}, nil
		})
		_, err := w.ensure(w.instance())
		if !errors.Is(err, sandbox.ErrImageUnusable) || errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("Ensure = %v, want ErrImageUnusable alone", err)
		}
		var pulls int
		for _, rec := range w.logs.records(t) {
			if rec["operation"] != "image-pull" {
				continue
			}
			pulls++
			if cause := rec["cause"]; cause == "transport" || cause == "connection" || cause == "canceled" || cause == "deadline-exceeded" {
				t.Errorf("the pull's record has the no-answer cause %v", cause)
			}
		}
		if pulls != 1 {
			t.Errorf("%d image-pull records", pulls)
		}
	})
	t.Run("a failure of the answer stream", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		w.imagePresent = false
		w.d.on("ImagePull", func(fakeCall) (any, error) { return &fakePull{err: errors.New("unexpected EOF")}, nil })
		_, err := w.ensure(w.instance())
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || errors.Is(err, sandbox.ErrImageUnusable) {
			t.Fatalf("Ensure = %v, want ErrRuntimeUnavailable alone", err)
		}
	})
}

// TestEnsureMapsAStartRefusalOfTheSubPathToMountNotAllowed checks that a daemon refusal of a
// sub-path mount while resolving or starting is ErrMountNotAllowed carrying the mount whose path it
// names, or no mount when it names none, and leaves the container unstarted, while a stat failure,
// which carries no text, stays a runtime failure.
func TestEnsureMapsAStartRefusalOfTheSubPathToMountNotAllowed(t *testing.T) {
	work := sandbox.Mount{Source: "src", SubPath: "link", Target: "/work"}
	inst := func(w *ensureWorld) sandbox.Instance {
		i := w.instance()
		i.Mounts = []sandbox.Mount{work}
		return i
	}
	missing := "cannot access path " + ensureSrcData + "/link: lstat " + ensureSrcData + "/link: no such file or directory"
	t.Run("from the first archive-get", func(t *testing.T) {
		for _, tc := range []struct {
			text string
			want sandbox.Mount
		}{
			{missing, work},
			{"path concatenation escapes the base directory", sandbox.Mount{}},
		} {
			w := newEnsureWorld(t, nil)
			w.d.fail("ContainerStatPath", errStatWithoutText)
			w.d.fail("CopyFromContainer", daemonAnswer(tc.text, errdefs.ErrInternal))
			_, err := w.ensure(inst(w))
			if !errors.Is(err, sandbox.ErrMountNotAllowed) || errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Errorf("%q: Ensure = %v, want ErrMountNotAllowed", tc.text, err)
			}
			if got, ok := refusedMount(err); !ok || got != tc.want {
				t.Errorf("%q: the refusal carries %+v (%v), want %+v", tc.text, got, ok, tc.want)
			}
			if n := len(w.d.received("ContainerStart")); n != 0 {
				t.Errorf("%q: the container was started", tc.text)
			}
		}
	})
	t.Run("an archive-stat failure, which carries no text, stays a runtime failure", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		w.d.fail("ContainerStatPath", errStatWithoutText)
		_, err := w.ensure(inst(w))
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || errors.Is(err, sandbox.ErrMountNotAllowed) {
			t.Errorf("Ensure = %v, want ErrRuntimeUnavailable", err)
		}
	})
	t.Run("from the start", func(t *testing.T) {
		for _, tc := range []struct {
			text string
			kind error
			want sandbox.Mount
		}{
			{missing, errdefs.ErrNotFound, work},
			{"path concatenation escapes the base directory", errdefs.ErrInvalidArgument, sandbox.Mount{}},
		} {
			w := newEnsureWorld(t, nil)
			mountFS{}.dir("/work").install(w.d)
			w.d.fail("ContainerStart", fmt.Errorf("%s: %w", tc.text, tc.kind))
			_, err := w.ensure(inst(w))
			if !errors.Is(err, sandbox.ErrMountNotAllowed) || errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Errorf("%q: Ensure = %v, want ErrMountNotAllowed", tc.text, err)
			}
			if got, ok := refusedMount(err); !ok || got != tc.want {
				t.Errorf("%q: the refusal carries %+v (%v), want %+v", tc.text, got, ok, tc.want)
			}
		}
	})
	t.Run("from the creation of the container", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		w.d.fail("ContainerCreate", fmt.Errorf("subpath must be a relative path within the volume: %w", errdefs.ErrInvalidArgument))
		_, err := w.ensure(inst(w))
		if !errors.Is(err, sandbox.ErrMountNotAllowed) {
			t.Errorf("Ensure = %v, want ErrMountNotAllowed", err)
		}
		if got, ok := refusedMount(err); !ok || got != (sandbox.Mount{}) {
			t.Errorf("the refusal carries %+v (%v), want no mount", got, ok)
		}
	})
	t.Run("any other start failure is a runtime failure", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		w.d.fail("ContainerStart", fmt.Errorf("OCI runtime create failed: %w", errdefs.ErrInternal))
		_, err := w.ensure(w.instance())
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || errors.Is(err, sandbox.ErrMountNotAllowed) {
			t.Errorf("Ensure = %v, want ErrRuntimeUnavailable", err)
		}
	})
}

// ensureWorkRecord is the record of a target /work that is a directory of the image.
const ensureWorkRecord = `{"/work":{"resolved":"/work","levels":[{"path":"/work","kind":"dir"}]}}`

// ensureStates sets up each existing state Ensure starts from on a fresh world.
var ensureStates = []struct {
	name  string
	setup func(w *ensureWorld)
}{
	{"a container that does not exist", func(*ensureWorld) {}},
	{"one that was never started", func(w *ensureWorld) {
		w.current = &container.InspectResponse{
			Image:      "sha256:the-image",
			State:      &container.State{Status: container.StateCreated, StartedAt: ensureNeverStarted},
			Config:     &container.Config{Entrypoint: ensureCurrentEntrypoint()},
			HostConfig: &container.HostConfig{},
		}
	}},
	{"one that was never started, made with an earlier supervisor", func(w *ensureWorld) {
		w.current = &container.InspectResponse{
			Image:      "sha256:the-image",
			State:      &container.State{Status: container.StateCreated, StartedAt: ensureNeverStarted},
			Config:     &container.Config{Entrypoint: []string{sandbox.SupervisorPath(prestartDigest([]byte("earlier"))), "idle"}},
			HostConfig: &container.HostConfig{},
		}
		w.d.on("ContainerRemove", func(fakeCall) (any, error) {
			w.current = nil
			return nil, nil
		})
	}},
	{"one that was started before", func(w *ensureWorld) {
		w.current = &container.InspectResponse{
			Image:      "sha256:the-image",
			State:      &container.State{Status: container.StateExited, StartedAt: ensureStartedAt},
			Config:     &container.Config{Entrypoint: ensureCurrentEntrypoint()},
			HostConfig: &container.HostConfig{},
		}
		w.files[mountTargetRecordPath] = []tarEntry{{Name: "mount-targets", Body: ensureWorkRecord}}
	}},
}

// TestEnsureMakesItsFirstArchiveCallAnArchiveGet checks that the first archive call on every path
// to a start is an archive-get, whose failure carries the daemon's text, and not an archive-stat.
func TestEnsureMakesItsFirstArchiveCallAnArchiveGet(t *testing.T) {
	for _, st := range ensureStates {
		t.Run(st.name, func(t *testing.T) {
			w := newEnsureWorld(t, nil)
			mountFS{}.dir("/work").install(w.d)
			st.setup(w)
			inst := w.instance()
			inst.Mounts = []sandbox.Mount{{Source: "src", Target: "/work"}}
			if _, err := w.ensure(inst); err != nil {
				t.Fatal(err)
			}
			for _, c := range w.d.calls {
				switch c.Method {
				case "CopyFromContainer":
					return
				case "ContainerStatPath", "CopyToContainer":
					t.Fatalf("the first archive call is %s", c.Method)
				}
			}
			t.Fatal("no archive call was made")
		})
	}
}

// TestEnsureInspectsBeforeItWritesAnything checks that a supervisor directory or a scratch
// directory that is not a directory is refused before anything, the mount target record included,
// is put into the container.
func TestEnsureInspectsBeforeItWritesAnything(t *testing.T) {
	for _, tc := range []struct {
		name  string
		where string
		entry tarEntry
		stat  func(mountFS)
	}{
		{"a regular file", sandbox.SupervisorDir, tarEntry{Name: ".speed-sandbox", Mode: 0o644}, func(m mountFS) { m.file(sandbox.SupervisorDir) }},
		{"a symbolic link", sandbox.SupervisorDir, tarEntry{Name: ".speed-sandbox", Linkname: "/tmp"}, func(m mountFS) { m.link(sandbox.SupervisorDir, "/tmp") }},
		{"a scratch directory that is a regular file", sandbox.ScratchDir, tarEntry{Name: ".speed-scratch", Mode: 0o644}, func(m mountFS) { m.file(sandbox.ScratchDir) }},
		{"a scratch directory that is a symbolic link", sandbox.ScratchDir, tarEntry{Name: ".speed-scratch", Linkname: "/etc"}, func(m mountFS) { m.link(sandbox.ScratchDir, "/etc") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newEnsureWorld(t, nil)
			fsys := mountFS{}.dir("/work", "/tmp", "/etc")
			tc.stat(fsys)
			fsys.install(w.d)
			w.files[tc.where] = []tarEntry{tc.entry}
			w.d.fail("CopyToContainer", errdefs.ErrInvalidArgument)
			inst := w.instance()
			inst.Mounts = []sandbox.Mount{{Source: "src", Target: "/work"}}
			_, err := w.ensure(inst)
			if !errors.Is(err, sandbox.ErrImageUnusable) {
				t.Fatalf("Ensure = %v, want ErrImageUnusable", err)
			}
			if n := len(w.d.received("CopyToContainer")); n != 0 {
				t.Errorf("%d archives were put before the refusal", n)
			}
		})
	}
}

// TestEnsureRefusesASubPathAtTheInspection checks that a sub-path refusal answered to the
// inspection's archive-get of the root stops Ensure before anything is put into the container, and
// carries the mount only when the daemon names its path.
func TestEnsureRefusesASubPathAtTheInspection(t *testing.T) {
	work := sandbox.Mount{Source: "src", SubPath: "link", Target: "/work"}
	for _, tc := range []struct {
		text string
		kind error
		want sandbox.Mount
	}{
		{"Error response from daemon: cannot access path " + ensureSrcData + "/link: lstat " + ensureSrcData + "/link: no such file or directory", errdefs.ErrInternal, work},
		{"Error response from daemon: path concatenation escapes the base directory, base: /v/_data, subpath: link", errdefs.ErrInvalidArgument, sandbox.Mount{}},
		{"Error response from daemon: subpath must be a relative path within the volume", errdefs.ErrInvalidArgument, sandbox.Mount{}},
	} {
		w := newEnsureWorld(t, nil)
		mountFS{}.dir("/work").install(w.d)
		get := w.d.handlers["CopyFromContainer"]
		w.d.on("CopyFromContainer", func(c fakeCall) (any, error) {
			if c.Args[1].(client.CopyFromContainerOptions).SourcePath == "/" {
				return nil, daemonAnswer(tc.text, tc.kind)
			}
			return get(c)
		})
		inst := w.instance()
		inst.Mounts = []sandbox.Mount{work}
		_, err := w.ensure(inst)
		if !errors.Is(err, sandbox.ErrMountNotAllowed) || errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Errorf("%q: Ensure = %v, want ErrMountNotAllowed alone", tc.text, err)
		}
		if got, ok := refusedMount(err); !ok || got != tc.want {
			t.Errorf("%q: the refusal carries %+v (%v), want %+v", tc.text, got, ok, tc.want)
		}
		if n := len(w.d.received("CopyToContainer")) + len(w.d.received("ContainerStart")); n != 0 {
			t.Errorf("%q: %d archive puts and starts followed the refusal", tc.text, n)
		}
	}
}

// TestEnsureNamesTheTargetOfALevelNoLongerADirectory checks that the daemon's refusal to lay a
// mount below a level that is no longer a directory is answered with ErrMountNotAllowed naming the
// target and carrying that mount, whichever archive call meets it first.
func TestEnsureNamesTheTargetOfALevelNoLongerADirectory(t *testing.T) {
	data := sandbox.Mount{Source: "src", SubPath: "d", Target: "/mnt-swap/mid/data"}
	for _, st := range ensureStates[1:] {
		t.Run(st.name, func(t *testing.T) {
			w := newEnsureWorld(t, nil)
			st.setup(w)
			w.d.fail("ContainerStatPath", errStatWithoutText)
			w.d.fail("CopyFromContainer", daemonAnswer("Error response from daemon: lstat /var/lib/docker/rootfs/overlayfs/abc/mnt-swap/mid/data: not a directory", errdefs.ErrInternal))
			inst := w.instance()
			inst.Mounts = []sandbox.Mount{{Source: "src", Target: "/work"}, data}
			_, err := w.ensure(inst)
			if !errors.Is(err, sandbox.ErrMountNotAllowed) || errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Fatalf("Ensure = %v, want ErrMountNotAllowed alone", err)
			}
			if !strings.Contains(err.Error(), `mount target "/mnt-swap/mid/data"`) {
				t.Errorf("the error %q does not name the target", err)
			}
			if got, ok := refusedMount(err); !ok || got != data {
				t.Errorf("the refusal carries %+v (%v), want %+v", got, ok, data)
			}
			if n := len(w.d.received("CopyToContainer")) + len(w.d.received("ContainerStart")); n != 0 {
				t.Errorf("%d archive puts and starts followed the refusal", n)
			}
		})
	}
}

// TestMountRefusalsCarryTheDeclaredMount checks how a refusal of a missing sub-path is tied to a
// declared mount by the path the daemon names, the mountpoint of the source's volume joined with the
// sub-path: the one mount with that path gets all three fields, several mounts of one source and
// sub-path get Source and SubPath, and a path no mount has or an answer naming no path gets none.
func TestMountRefusalsCarryTheDeclaredMount(t *testing.T) {
	const cacheData = ensureVolumes + "speed-prod-src-cache/_data"
	two := func(c *moduleConfig) { c.MountSources = map[string]string{"src": "/srv/src", "cache": "/srv/cache"} }
	mounts := []sandbox.Mount{
		{Source: "cache", SubPath: "a/b", Target: "/one"},
		{Source: "src", SubPath: "a/b", Target: "/two"},
		{Source: "src", SubPath: "c", Target: "/three"},
		{Source: "src", SubPath: "c", Target: "/four"},
	}
	for _, tc := range []struct {
		name, answer string
		want         sandbox.Mount
	}{
		{"the one mount with the named path", "cannot access path " + ensureSrcData + "/a/b: lstat " + ensureSrcData + "/a: no such file or directory", mounts[1]},
		{"the same sub-path of another source", "cannot access path " + cacheData + "/a/b: lstat " + cacheData + "/a: no such file or directory", mounts[0]},
		{"several mounts of one source and sub-path", "cannot access path " + ensureSrcData + "/c: lstat " + ensureSrcData + "/c: no such file or directory", sandbox.Mount{Source: "src", SubPath: "c"}},
		{"a path no declared mount has", "cannot access path " + ensureSrcData + "/a: lstat " + ensureSrcData + "/a: no such file or directory", sandbox.Mount{}},
		{"an answer that names no path", "path concatenation escapes the base directory, base: " + ensureSrcData + ", subpath: c", sandbox.Mount{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newEnsureWorld(t, two)
			refuseContainerArchiveGet(w, daemonAnswer("Error response from daemon: "+tc.answer, errdefs.ErrInternal))
			inst := w.instance()
			inst.Mounts = mounts
			_, err := w.ensure(inst)
			if !errors.Is(err, sandbox.ErrMountNotAllowed) || !strings.Contains(err.Error(), tc.answer) {
				t.Fatalf("Ensure = %v, want ErrMountNotAllowed with the daemon's answer", err)
			}
			if got, ok := refusedMount(err); !ok || got != tc.want {
				t.Errorf("the refusal carries %+v (%v), want %+v", got, ok, tc.want)
			}
		})
	}
}

// refuseContainerArchiveGet makes every archive-get of the sandbox's container meet err, while the
// container of a probe is read as before.
func refuseContainerArchiveGet(w *ensureWorld, err error) {
	get := w.d.handlers["CopyFromContainer"]
	w.d.on("CopyFromContainer", func(c fakeCall) (any, error) {
		if c.Args[0] != prestartContainer {
			return get(c)
		}
		return nil, err
	})
}

// refusalOf runs Ensure for mounts on w while every archive-get of the sandbox's container meets the
// daemon's refusal of the missing path named, and returns the mount the refusal carries.
func refusalOf(t *testing.T, w *ensureWorld, mounts []sandbox.Mount, named string) sandbox.Mount {
	t.Helper()
	refuseContainerArchiveGet(w, daemonAnswer("Error response from daemon: cannot access path "+named+": lstat "+named+": no such file or directory", errdefs.ErrInternal))
	inst := w.instance()
	inst.Mounts = mounts
	_, err := w.ensure(inst)
	got, ok := refusedMount(err)
	if !errors.Is(err, sandbox.ErrMountNotAllowed) || !ok {
		t.Fatalf("Ensure = %v, want ErrMountNotAllowed inside a *MountNotAllowedError", err)
	}
	return got
}

// TestMountRefusalIsNotTiedThroughAMountpointPrefix checks that a refused path under one source's
// volume is not tied to a mount of a source whose mountpoint is a prefix of that volume's, as a
// string or as a path.
func TestMountRefusalIsNotTiedThroughAMountpointPrefix(t *testing.T) {
	two := func(c *moduleConfig) { c.MountSources = map[string]string{"src": "/srv/src", "cache": "/srv/cache"} }
	for _, tc := range []struct {
		name, cacheMountpoint string
		mounts                []sandbox.Mount
	}{
		{"a string prefix", "/mnt/v2", []sandbox.Mount{{Source: "src", SubPath: "x", Target: "/one"}, {Source: "cache", SubPath: "x", Target: "/two"}}},
		{"a path prefix", "/mnt/v/cache", []sandbox.Mount{{Source: "src", SubPath: "cache", Target: "/one"}, {Source: "cache", SubPath: "x", Target: "/two"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newEnsureWorld(t, two)
			mountpoints := map[string]string{"speed-prod-src-src": "/mnt/v", "speed-prod-src-cache": tc.cacheMountpoint}
			w.d.on("VolumeInspect", func(c fakeCall) (any, error) {
				name := c.Args[0].(string)
				root := w.cfg.MountSources[strings.TrimPrefix(name, "speed-prod-src-")]
				return client.VolumeInspectResult{Volume: volume.Volume{Mountpoint: mountpoints[name], Options: map[string]string{"device": root}}}, nil
			})
			if got := refusalOf(t, w, tc.mounts, tc.cacheMountpoint+"/x"); got != tc.mounts[1] {
				t.Errorf("the refusal carries %+v, want %+v", got, tc.mounts[1])
			}
		})
	}
}

// TestMountRefusalIsNotTiedThroughAParentSubPath checks that a refused sub-path is not tied to a
// mount of the same source whose sub-path is its parent or a string prefix of it, nor the other
// way round.
func TestMountRefusalIsNotTiedThroughAParentSubPath(t *testing.T) {
	mounts := []sandbox.Mount{
		{Source: "src", SubPath: "a", Target: "/one"},
		{Source: "src", SubPath: "a/b", Target: "/two"},
		{Source: "src", SubPath: "ab", Target: "/three"},
	}
	for _, want := range mounts {
		if got := refusalOf(t, newEnsureWorld(t, nil), mounts, ensureSrcData+"/"+want.SubPath); got != want {
			t.Errorf("a refusal of %s carries %+v, want %+v", want.SubPath, got, want)
		}
	}
}

// probeTrail lists in order the containers made without a sandbox identity, as "create" and their
// mounts, every archive-get, as "read" and the container, and every container removal, as "remove"
// and the container, up to and including the first archive-get of the sandbox's container.
func probeTrail(w *ensureWorld) []string {
	w.d.mu.Lock()
	defer w.d.mu.Unlock()
	var out []string
	for _, c := range w.d.calls {
		switch c.Method {
		case "ContainerCreate":
			opts := c.Args[0].(client.ContainerCreateOptions)
			if _, ok := sandboxIDOf(opts.Config.Labels); ok {
				continue
			}
			line := "create"
			for _, m := range opts.HostConfig.Mounts {
				line += " " + m.Source + ":" + m.Target
				if m.VolumeOptions != nil {
					line += ":" + m.VolumeOptions.Subpath
				}
			}
			out = append(out, line)
		case "CopyFromContainer":
			out = append(out, "read "+c.Args[0].(string))
			if c.Args[0] == prestartContainer {
				return out
			}
		case "ContainerRemove":
			out = append(out, "remove "+c.Args[0].(string))
		}
	}
	return out
}

// TestEnsureProbesEachSubPathAloneBeforeTheArchiveGet checks the probes an instance with two mounts
// or more, one with a sub-path, gets before its container is first read: their order, labels,
// configuration, image and removal, how a refusal or a failed removal ends Ensure, and that a single
// mount or mounts without a sub-path are not probed.
func TestEnsureProbesEachSubPathAloneBeforeTheArchiveGet(t *testing.T) {
	mounts := []sandbox.Mount{
		{Source: "src", SubPath: "a", Target: "/one"},
		{Source: "cache", Target: "/two"},
		{Source: "cache", SubPath: "b/c", Target: "/three"},
	}
	run := func(t *testing.T, mounts []sandbox.Mount, edit func(*ensureWorld)) (*ensureWorld, []string, error) {
		t.Helper()
		w := newEnsureWorld(t, func(c *moduleConfig) { c.MountSources = map[string]string{"src": "/srv/src", "cache": "/srv/cache"} })
		mountFS{}.dir("/one", "/two", "/three").install(w.d)
		if edit != nil {
			edit(w)
		}
		inst := w.instance()
		inst.Mounts = mounts
		_, err := w.ensure(inst)
		return w, probeTrail(w), err
	}
	read := "read " + prestartContainer
	probed := []string{
		"create speed-prod-src-src:/one:a", "read probe-1", "remove probe-1",
		"create speed-prod-src-cache:/three:b/c", "read probe-2", "remove probe-2",
		read,
	}
	probeImages := func(w *ensureWorld) []string {
		var out []string
		for _, c := range w.d.received("ContainerCreate") {
			if opts := c.Args[0].(client.ContainerCreateOptions); opts.Config.Labels[labelSandboxID] == "" {
				out = append(out, opts.Config.Image)
			}
		}
		return out
	}

	t.Run("each sub-path alone before the archive-get", func(t *testing.T) {
		w, trail, err := run(t, mounts, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(trail, probed) {
			t.Errorf("calls = %q, want %q", trail, probed)
		}
		for _, c := range w.d.received("ContainerCreate") {
			labels := c.Args[0].(client.ContainerCreateOptions).Config.Labels
			if _, ok := sandboxIDOf(labels); !ok && labels[labelDeployment] != w.cfg.Deployment {
				t.Errorf("a probe carries the labels %v, want the deployment %q", labels, w.cfg.Deployment)
			}
		}
	})
	t.Run("a refused probe ends Ensure before the archive-get", func(t *testing.T) {
		named := ensureVolumes + "speed-prod-src-cache/_data/b/c"
		_, trail, err := run(t, mounts, func(w *ensureWorld) {
			get := w.d.handlers["CopyFromContainer"]
			w.d.on("CopyFromContainer", func(c fakeCall) (any, error) {
				if c.Args[0] == "probe-2" {
					return nil, daemonAnswer("Error response from daemon: cannot access path "+named+": lstat "+named+": no such file or directory", errdefs.ErrInternal)
				}
				return get(c)
			})
		})
		if got, ok := refusedMount(err); !errors.Is(err, sandbox.ErrMountNotAllowed) || !ok || got != mounts[2] {
			t.Errorf("Ensure = %v carrying %+v, want the refusal of %+v", err, got, mounts[2])
		}
		if slices.Contains(trail, read) || len(trail) == 0 || trail[len(trail)-1] != "remove probe-2" {
			t.Errorf("calls = %q, want the refused probe removed and no read of the sandbox's container", trail)
		}
	})
	t.Run("a probe that cannot be removed fails Ensure", func(t *testing.T) {
		_, trail, err := run(t, mounts, func(w *ensureWorld) { w.d.fail("ContainerRemove", errors.New("connection reset")) })
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Errorf("Ensure = %v, want ErrRuntimeUnavailable", err)
		}
		if slices.Contains(trail, read) {
			t.Errorf("calls = %q, want no read of the sandbox's container", trail)
		}
	})
	t.Run("a refused probe that cannot be removed carries both sentinels", func(t *testing.T) {
		named := ensureSrcData + "/a"
		_, trail, err := run(t, mounts, func(w *ensureWorld) {
			get := w.d.handlers["CopyFromContainer"]
			w.d.on("CopyFromContainer", func(c fakeCall) (any, error) {
				if c.Args[0] == "probe-1" {
					return nil, daemonAnswer("Error response from daemon: cannot access path "+named+": lstat "+named+": no such file or directory", errdefs.ErrInternal)
				}
				return get(c)
			})
			w.d.fail("ContainerRemove", errors.New("connection reset"))
		})
		got, ok := refusedMount(err)
		if !errors.Is(err, sandbox.ErrMountNotAllowed) || !errors.Is(err, sandbox.ErrRuntimeUnavailable) || !ok || got != mounts[0] {
			t.Errorf("Ensure = %v carrying %+v, want the refusal of %+v with ErrRuntimeUnavailable", err, got, mounts[0])
		}
		if slices.Contains(trail, read) {
			t.Errorf("calls = %q, want no read of the sandbox's container", trail)
		}
	})
	t.Run("a probe is read-only, not pre-filled, off the network, never started and removed with its volumes", func(t *testing.T) {
		w, _, err := run(t, mounts, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range w.d.received("ContainerCreate") {
			opts := c.Args[0].(client.ContainerCreateOptions)
			if opts.Config.Labels[labelSandboxID] != "" {
				continue
			}
			ms := opts.HostConfig.Mounts
			if len(ms) != 1 || !ms[0].ReadOnly || ms[0].VolumeOptions == nil || !ms[0].VolumeOptions.NoCopy || opts.HostConfig.NetworkMode != "none" {
				t.Errorf("a probe is made with the network %q and mounts %+v, want network none and one read-only mount that is not pre-filled", opts.HostConfig.NetworkMode, ms)
			}
		}
		if got := probeImages(w); !slices.Equal(got, []string{ensureImageName, ensureImageName}) {
			t.Errorf("the probes of a new container use the images %q, want the instance's", got)
		}
		for _, c := range w.d.received("ContainerStart") {
			if id := c.Args[0].(string); strings.HasPrefix(id, "probe-") {
				t.Errorf("the probe %s was started", id)
			}
		}
		removed := w.d.received("ContainerRemove")
		if len(removed) != w.probes {
			t.Errorf("%d removals for %d probes", len(removed), w.probes)
		}
		for _, c := range removed {
			if opts := c.Args[1].(client.ContainerRemoveOptions); !opts.Force || !opts.RemoveVolumes {
				t.Errorf("the probe %v is removed with %+v, want Force and RemoveVolumes", c.Args[0], opts)
			}
		}
	})
	t.Run("a probe that is already gone counts as removed", func(t *testing.T) {
		_, trail, err := run(t, mounts, func(w *ensureWorld) { w.d.fail("ContainerRemove", errNoSuchObject) })
		if err != nil {
			t.Fatalf("Ensure = %v, want success", err)
		}
		if !slices.Equal(trail, probed) {
			t.Errorf("calls = %q, want %q", trail, probed)
		}
	})
	t.Run("a container that exists is probed with its own image before the archive-get", func(t *testing.T) {
		const existing = "sha256:the-existing-image"
		w, trail, err := run(t, mounts, func(w *ensureWorld) {
			w.current = &container.InspectResponse{
				Image:      existing,
				State:      &container.State{Status: container.StateCreated, StartedAt: ensureNeverStarted},
				Config:     &container.Config{Entrypoint: ensureCurrentEntrypoint()},
				HostConfig: &container.HostConfig{},
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(trail, probed) {
			t.Errorf("calls = %q, want %q", trail, probed)
		}
		if got := probeImages(w); !slices.Equal(got, []string{existing, existing}) {
			t.Errorf("the probes use the images %q, want the container's %q", got, existing)
		}
	})
	for _, tc := range []struct {
		name   string
		mounts []sandbox.Mount
	}{
		{"a single mount with a sub-path is not probed", mounts[:1]},
		{"mounts without a sub-path are not probed", []sandbox.Mount{mounts[1], {Source: "src", Target: "/one"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, trail, err := run(t, tc.mounts, nil)
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{read}; !slices.Equal(trail, want) {
				t.Errorf("calls = %q, want %q", trail, want)
			}
		})
	}
}

// TestEnsureReturnsThePublishedPorts checks that Ensure returns the host ports the daemon bound,
// read again after every start, and fails when the daemon bound none for a requested port.
func TestEnsureReturnsThePublishedPorts(t *testing.T) {
	w := newEnsureWorld(t, func(c *moduleConfig) { c.PublishAddress = "127.0.0.2" })
	inst := w.instance()
	inst.Ports = []sandbox.Port{{Port: 8080}, {Port: 53, Protocol: sandbox.UDP}}
	first, err := w.ensure(inst)
	if err != nil {
		t.Fatal(err)
	}
	want := []sandbox.PublishedPort{
		{Port: 8080, Protocol: sandbox.TCP, Host: "127.0.0.2", HostPort: 40001},
		{Port: 53, Protocol: sandbox.UDP, Host: "127.0.0.2", HostPort: 40000},
	}
	if !slices.Equal(first, want) {
		t.Errorf("ports = %+v, want %+v", first, want)
	}

	t.Run("every start reads the ports again", func(t *testing.T) {
		w.stop()
		w.files[mountTargetRecordPath] = []tarEntry{{Name: "mount-targets", Body: "{}"}}
		second, err := w.ensure(inst)
		if err != nil {
			t.Fatal(err)
		}
		if second[0].HostPort != 40003 || second[1].HostPort != 40002 {
			t.Errorf("ports after the restart = %+v", second)
		}
	})
	t.Run("no port, no ports", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		got, err := w.ensure(w.instance())
		if err != nil || len(got) != 0 {
			t.Errorf("Ensure = %v, %v", got, err)
		}
	})
	t.Run("a port the daemon has bound nothing for is a failure", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		w.d.on("ContainerStart", func(fakeCall) (any, error) {
			w.current.State = &container.State{Running: true, StartedAt: ensureStartedAt}
			return nil, nil
		})
		inst := w.instance()
		inst.Ports = []sandbox.Port{{Port: 8080}}
		if _, err := w.ensure(inst); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Errorf("Ensure = %v, want ErrRuntimeUnavailable", err)
		}
	})
}

// TestEnsureReturnsImageArch checks that Ensure returns the architecture of the container's image
// on every path (a container made, one that runs, one stopped that was started before), with the
// ports as before, and returns the zero result when it fails.
func TestEnsureReturnsImageArch(t *testing.T) {
	w := newEnsureWorld(t, nil)
	w.imageArch = "riscv64"
	inst := w.instance()
	inst.Supervisor = map[string][]byte{"riscv64": prestartProgram}
	inst.Ports = []sandbox.Port{{Port: 8080}}

	steps := []struct {
		name string
		prep func()
		port uint16
	}{
		{"a container that does not exist", func() {}, 40000},
		{"a container that runs", func() {}, 40000},
		{"a stopped container started before", func() {
			w.stop()
			w.files[mountTargetRecordPath] = []tarEntry{{Name: "mount-targets", Body: "{}"}}
		}, 40001},
	}
	for _, s := range steps {
		s.prep()
		got, err := w.ensureResult(inst)
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		want := sandbox.EnsureResult{
			Ports: []sandbox.PublishedPort{{Port: 8080, Protocol: sandbox.TCP, Host: w.cfg.PublishAddress, HostPort: s.port}},
			Arch:  "riscv64",
		}
		if !slices.Equal(got.Ports, want.Ports) || got.Arch != want.Arch {
			t.Errorf("%s: Ensure = %+v, want %+v", s.name, got, want)
		}
	}

	t.Run("a failure returns the zero result", func(t *testing.T) {
		w := newEnsureWorld(t, nil)
		w.imageOS = "windows"
		got, err := w.ensureResult(w.instance())
		if !errors.Is(err, sandbox.ErrImageUnusable) {
			t.Fatalf("Ensure = %v, want ErrImageUnusable", err)
		}
		if got.Arch != "" || got.Ports != nil {
			t.Errorf("result = %+v on failure", got)
		}
	})
}

// TestTheBackendImplementsRuntime checks at compile time that dockerRuntime implements
// sandbox.Runtime and that it reports the module name.
func TestTheBackendImplementsRuntime(t *testing.T) {
	var rt sandbox.Runtime = &dockerRuntime{}
	if rt.Name() != ModuleName {
		t.Errorf("Name = %q", rt.Name())
	}
}
