package docker

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/volume"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/sandbox"
)

const lifecycleDeployment = "lifecycle-dep"

func newLifecycleRuntime(t testing.TB) (*dockerRuntime, *fakeDaemon, *logCapture) {
	t.Helper()
	logger, logs := newLogCapture()
	d := newFakeDaemon()
	return newDockerRuntime(d, lifecycleDeployment, logger), d, logs
}

// receivedMethods lists the methods the daemon was called with, in order.
func receivedMethods(d *fakeDaemon) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, 0, len(d.calls))
	for _, c := range d.calls {
		out = append(out, c.Method)
	}
	return out
}

// TestReleaseAndRemoveTreatMissingAsSuccess checks that releasing a container or removing a
// container and volume that do not exist succeeds with the daemon's default stop options, while any
// other failure is returned as ErrRuntimeUnavailable.
func TestReleaseAndRemoveTreatMissingAsSuccess(t *testing.T) {
	t.Parallel()
	missing := fmt.Errorf("no such object: %w", errdefs.ErrNotFound)

	t.Run("release of a container that does not exist", func(t *testing.T) {
		t.Parallel()
		r, d, _ := newLifecycleRuntime(t)
		d.fail("ContainerStop", missing)
		if err := r.Release(t.Context(), testSandbox); err != nil {
			t.Fatalf("Release returned %v", err)
		}
		stops := d.received("ContainerStop")
		if len(stops) != 1 || stops[0].Args[0] != containerName(lifecycleDeployment, testSandbox) {
			t.Fatalf("the stop calls are %+v", stops)
		}
		if opts := stops[0].Args[1].(client.ContainerStopOptions); opts.Timeout != nil || opts.Signal != "" {
			t.Errorf("the stop was given %+v, want the daemon's defaults", opts)
		}
	})

	t.Run("remove of a container and a volume that do not exist", func(t *testing.T) {
		t.Parallel()
		r, d, _ := newLifecycleRuntime(t)
		d.fail("ContainerRemove", missing)
		d.fail("VolumeRemove", missing)
		for range 2 {
			if err := r.Remove(t.Context(), testSandbox); err != nil {
				t.Fatalf("Remove returned %v", err)
			}
		}
	})

	t.Run("another failure is returned", func(t *testing.T) {
		t.Parallel()
		r, d, _ := newLifecycleRuntime(t)
		d.fail("ContainerStop", fmt.Errorf("daemon down: %w", errdefs.ErrUnavailable))
		err := r.Release(t.Context(), testSandbox)
		if err == nil || !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("Release returned %v, want ErrRuntimeUnavailable", err)
		}
	})
}

// TestRemoveDeletesTheRecordVolumeAfterTheContainer checks that Remove force-removes the container
// before the record volume, keeps the volume when the container cannot be removed and reports a
// volume that cannot be removed.
func TestRemoveDeletesTheRecordVolumeAfterTheContainer(t *testing.T) {
	t.Parallel()
	t.Run("the container first, then the record volume", func(t *testing.T) {
		t.Parallel()
		r, d, _ := newLifecycleRuntime(t)
		if err := r.Remove(t.Context(), testSandbox); err != nil {
			t.Fatal(err)
		}
		if got, want := receivedMethods(d), []string{"ContainerRemove", "VolumeRemove"}; !slices.Equal(got, want) {
			t.Fatalf("the calls are %v, want %v", got, want)
		}
		opts := d.received("ContainerRemove")[0].Args[1].(client.ContainerRemoveOptions)
		if !opts.Force {
			t.Errorf("the container was removed with %+v, want force", opts)
		}
		if !opts.RemoveVolumes {
			t.Errorf("the container was removed with %+v, want its anonymous volumes removed with it", opts)
		}
		if got := d.received("ContainerRemove")[0].Args[0]; got != containerName(lifecycleDeployment, testSandbox) {
			t.Errorf("the container removed is %v", got)
		}
		if got := d.received("VolumeRemove")[0].Args[0]; got != recordVolumeName(lifecycleDeployment, testSandbox) {
			t.Errorf("the volume removed is %v", got)
		}
	})

	t.Run("a container that cannot be removed keeps the volume", func(t *testing.T) {
		t.Parallel()
		r, d, _ := newLifecycleRuntime(t)
		d.fail("ContainerRemove", fmt.Errorf("busy: %w", errdefs.ErrConflict))
		if err := r.Remove(t.Context(), testSandbox); err == nil {
			t.Fatal("Remove returned nil")
		}
		if n := len(d.received("VolumeRemove")); n != 0 {
			t.Errorf("the volume was removed %d times after the container failed", n)
		}
	})

	t.Run("a volume that cannot be removed is an error", func(t *testing.T) {
		t.Parallel()
		r, d, _ := newLifecycleRuntime(t)
		d.fail("VolumeRemove", fmt.Errorf("in use: %w", errdefs.ErrConflict))
		if err := r.Remove(t.Context(), testSandbox); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("Remove returned %v", err)
		}
	})
}

func labelled(id string) map[string]string { return sandboxLabels(lifecycleDeployment, id) }

// TestObserveListsStoppedAndVolumeOnlyInstances checks that Observe lists every sandbox of the
// deployment once, whether it has a running container, a stopped one or only a record volume, in
// sandbox ID order.
func TestObserveListsStoppedAndVolumeOnlyInstances(t *testing.T) {
	t.Parallel()
	r, d, _ := newLifecycleRuntime(t)
	d.on("ContainerList", func(fakeCall) (any, error) {
		return client.ContainerListResult{Items: []container.Summary{
			{Labels: labelled("run"), State: container.StateRunning},
			{Labels: labelled("stopped"), State: container.StateExited},
			{Labels: labelled("both"), State: container.StateCreated},
			{Labels: deploymentLabels(lifecycleDeployment), State: container.StateRunning},
		}}, nil
	})
	d.on("VolumeList", func(fakeCall) (any, error) {
		return client.VolumeListResult{Items: []volume.Volume{
			{Name: "run-record", Labels: labelled("run")},
			{Name: "both-record", Labels: labelled("both")},
			{Name: "orphan-record", Labels: labelled("orphan")},
		}}, nil
	})
	got, err := r.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []sandbox.Observed{
		{SandboxID: "both", Running: false},
		{SandboxID: "orphan", Running: false},
		{SandboxID: "run", Running: true},
		{SandboxID: "stopped", Running: false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Observe returned %+v, want %+v", got, want)
	}
	list := d.received("ContainerList")[0].Args[0].(client.ContainerListOptions)
	if !list.All || !reflect.DeepEqual(list.Filters, deploymentFilter(lifecycleDeployment)) {
		t.Errorf("containers were listed with %+v, want all of the deployment", list)
	}
	vlist := d.received("VolumeList")[0].Args[0].(client.VolumeListOptions)
	if !reflect.DeepEqual(vlist.Filters, deploymentFilter(lifecycleDeployment)) {
		t.Errorf("volumes were listed with %+v, want those of the deployment", vlist)
	}
}

// TestObserveIgnoresMountSourceVolumes checks that Observe lists nothing for volumes that carry no
// sandbox identity, such as mount source volumes.
func TestObserveIgnoresMountSourceVolumes(t *testing.T) {
	t.Parallel()
	r, d, _ := newLifecycleRuntime(t)
	d.on("VolumeList", func(fakeCall) (any, error) {
		return client.VolumeListResult{Items: []volume.Volume{
			{Name: "speed-" + lifecycleDeployment + "-src-team", Labels: deploymentLabels(lifecycleDeployment)},
			{Name: "unlabelled"},
		}}, nil
	})
	got, err := r.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("Observe returned %+v, want nothing for volumes without a sandbox identity", got)
	}
}

// TestPingAsksTheDaemonOnce checks that Ping makes one daemon call, the ping without version
// negotiation, and nothing else, and that a refused ping is not retried and wraps
// ErrRuntimeUnavailable.
func TestPingAsksTheDaemonOnce(t *testing.T) {
	rt, d, _ := newLifecycleRuntime(t)
	if err := rt.Ping(t.Context()); err != nil {
		t.Fatalf("Ping = %v", err)
	}
	if got := receivedMethods(d); !slices.Equal(got, []string{"Ping"}) || d.received("Ping")[0].Args[0] != (client.PingOptions{}) {
		t.Fatalf("the daemon received %v with %v, want one ping without negotiation", got, d.calls)
	}
	d.fail("Ping", fmt.Errorf("the daemon is shutting down: %w", errdefs.ErrUnavailable))
	if err := rt.Ping(t.Context()); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
		t.Errorf("a refused Ping = %v, want ErrRuntimeUnavailable", err)
	}
	if n := len(d.received("Ping")); n != 2 {
		t.Errorf("two Ping calls reached the daemon %d times", n)
	}
}

// TestPingFailsWhenTheDaemonAnswers500 checks with the real client that a /_ping answered with 500
// fails the probe with ErrRuntimeUnavailable after the client tried a HEAD and then a GET.
func TestPingFailsWhenTheDaemonAnswers500(t *testing.T) {
	var mu sync.Mutex
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"the daemon is unhealthy"}`))
	}))
	defer srv.Close()
	cli, err := client.New(client.WithHost("tcp://"+srv.Listener.Addr().String()), client.WithHTTPResponseHook(recordStatus))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Close() }()
	logger, _ := newLogCapture()
	if err := newDockerRuntime(cli, lifecycleDeployment, logger).Ping(t.Context()); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
		t.Errorf("Ping = %v, want ErrRuntimeUnavailable", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"HEAD /_ping", "GET /_ping"}; !slices.Equal(requests, want) {
		t.Errorf("the daemon received %v, want %v", requests, want)
	}
}
