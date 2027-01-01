//go:build integration

package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/internal/dockertest"
	"github.com/vislake/speed/pkg/sandbox"
)

// TestDaemonCallsAgainstTheHostDaemon runs every operation the design lists against the host's
// Docker daemon and checks that each writes a success record, that a missing container writes a
// not-found failure record, and that no record leaks image, file or command content.
func TestDaemonCallsAgainstTheHostDaemon(t *testing.T) {
	t.Parallel()
	dockertest.Client(t) // fails the test, naming DOCKER_HOST, when the daemon cannot be reached
	deployment := dockertest.Deployment(t)
	cli, err := client.New(client.FromEnv, client.WithHTTPResponseHook(recordStatus))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	logger, logs := newLogCapture()
	c := newCalls(cli, logger)

	id := uuid.Must(uuid.NewV7()).String()
	name := containerName(deployment, id)
	recordVolume := recordVolumeName(deployment, id)
	network := deployment + "-net"
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}

	pullCtx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Minute))
	must("pulling the image", c.PullImage(pullCtx, id, dockertest.Image, client.ImagePullOptions{}))
	cancel()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()

	must("pinging the daemon", c.Ping(ctx))
	_, err = c.ImageInspect(ctx, id, dockertest.Image)
	must("inspecting the image", err)
	_, err = c.NetworkCreate(ctx, "", network, client.NetworkCreateOptions{Labels: deploymentLabels(deployment)})
	must("creating the network", err)
	_, err = c.NetworkInspect(ctx, "", network)
	must("inspecting the network", err)
	_, err = c.VolumeCreate(ctx, id, client.VolumeCreateOptions{Name: recordVolume, Labels: sandboxLabels(deployment, id)})
	must("creating the volume", err)
	_, err = c.VolumeInspect(ctx, id, recordVolume)
	must("inspecting the volume", err)
	volumes, err := c.VolumeList(ctx, "", client.VolumeListOptions{Filters: deploymentFilter(deployment)})
	must("listing the volumes", err)
	if len(volumes.Items) != 1 || volumes.Items[0].Name != recordVolume {
		t.Fatalf("the volume list is %v", volumes.Items)
	}

	_, err = c.ContainerCreate(ctx, id, client.ContainerCreateOptions{
		Name: name,
		Config: &container.Config{
			Image:  dockertest.Image,
			Cmd:    []string{"sleep", "300"},
			Labels: sandboxLabels(deployment, id),
		},
		HostConfig: &container.HostConfig{
			NetworkMode: container.NetworkMode(network),
			Mounts:      []mount.Mount{{Type: mount.TypeVolume, Source: recordVolume, Target: sandbox.RecordDir}},
		},
	})
	must("creating the container", err)

	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	must("writing the archive", tw.WriteHeader(&tar.Header{Name: "hello.txt", Mode: 0o644, Size: 5, Typeflag: tar.TypeReg}))
	_, err = tw.Write([]byte("hello"))
	must("writing the archive", err)
	must("writing the archive", tw.Close())
	must("putting the archive", c.ArchivePut(ctx, id, name, client.CopyToContainerOptions{DestinationPath: "/", Content: &archive}))
	stat, err := c.ArchiveStat(ctx, id, name, "/hello.txt")
	must("stating the file", err)
	if stat.Stat.Size != 5 {
		t.Errorf("the file's size is %d", stat.Stat.Size)
	}
	got, err := c.ArchiveGet(ctx, id, name, "/hello.txt")
	must("getting the file", err)
	header, err := tar.NewReader(got.Content).Next()
	_ = got.Content.Close()
	if err != nil || header.Name != "hello.txt" {
		t.Errorf("the archive's first entry is %v, %v", header, err)
	}

	must("starting the container", c.ContainerStart(ctx, id, name))
	listed, err := c.ContainerList(ctx, "", client.ContainerListOptions{All: true, Filters: deploymentFilter(deployment)})
	must("listing the containers", err)
	if len(listed.Items) != 1 {
		t.Fatalf("the container list holds %d items", len(listed.Items))
	}
	if gotID, ok := sandboxIDOf(listed.Items[0].Labels); !ok || gotID != id {
		t.Errorf("the sandbox identity read back from the listing is %q, %v", gotID, ok)
	}
	inspected, err := c.ContainerInspect(ctx, id, name)
	must("inspecting the container", err)
	if inspected.Container.State == nil || !inspected.Container.State.Running {
		t.Fatalf("the container is not running: %+v", inspected.Container.State)
	}

	var out bytes.Buffer
	res, err := c.Exec(ctx, id, name, sandbox.ExecRequest{
		Argv: []string{"/bin/sh", "-c", "cat"}, Stdin: strings.NewReader("knock"), Stdout: &out,
	})
	must("running cat", err)
	if res.ExitCode != 0 || res.PID == 0 || out.String() != "knock" {
		t.Errorf("cat gave %+v and %q", res, out.String())
	}
	res, err = c.Exec(ctx, id, name, sandbox.ExecRequest{Argv: []string{"/bin/sh", "-c", "exit 3"}, Stdout: io.Discard})
	must("running exit 3", err)
	if res.ExitCode != 3 {
		t.Errorf("exit 3 gave %+v", res)
	}
	res, err = c.Exec(ctx, id, name, sandbox.ExecRequest{Argv: []string{"/no-such-binary", "run"}, Stdout: io.Discard})
	must("running a missing file", err)
	if res.PID != 0 || res.ExitCode != 127 {
		t.Errorf("a missing file gave %+v, want no process and 127", res)
	}

	if _, err := c.ContainerChanges(ctx, id, name); err != nil {
		t.Errorf("reading the changes: %v", err)
	}
	if _, err := c.ContainerInspect(ctx, id, name+"-missing"); !errdefs.IsNotFound(err) {
		t.Errorf("inspecting a missing container returned %v, want not found", err)
	}
	timeout := 1
	must("stopping the container", c.ContainerStop(ctx, id, name, client.ContainerStopOptions{Timeout: &timeout}))
	must("removing the container", c.ContainerRemove(ctx, id, name, client.ContainerRemoveOptions{Force: true}))
	must("removing the volume", c.VolumeRemove(ctx, id, recordVolume, client.VolumeRemoveOptions{}))

	ok := map[string]int{}
	var missing map[string]any
	for _, rec := range logs.records(t) {
		op, _ := rec["operation"].(string)
		switch rec["outcome"] {
		case "ok":
			ok[op]++
		case "failed":
			missing = rec
		}
	}
	for _, op := range designOperations {
		if ok[op] == 0 {
			t.Errorf("no success record for %s", op)
		}
	}
	if ok["exec"] != 3 {
		t.Errorf("three execs wrote %d success records", ok["exec"])
	}
	if missing == nil || missing["operation"] != "container-inspect" || missing["cause"] != "not-found" ||
		missing["http_status"] != float64(404) {
		t.Errorf("the failure record of the missing container is %v", missing)
	}
	for _, leaked := range []string{"busybox", "sha256", "hello", "knock", "sleep"} {
		if strings.Contains(logs.text(), leaked) {
			t.Errorf("the records contain %q", leaked)
		}
	}
}

// TestPingAgainstTheHostDaemon checks that the backend's Ping answers nil against the host's Docker
// daemon with one record at debug level.
func TestPingAgainstTheHostDaemon(t *testing.T) {
	t.Parallel()
	dockertest.Client(t) // fails the test, naming DOCKER_HOST, when the daemon cannot be reached
	cli, err := client.New(client.FromEnv, client.WithHTTPResponseHook(recordStatus))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	logger, logs := newLogCapture()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(time.Minute))
	defer cancel()
	if err := newDockerRuntime(cli, dockertest.Deployment(t), logger).Ping(ctx); err != nil {
		t.Fatalf("Ping (DOCKER_HOST=%q): %v", os.Getenv("DOCKER_HOST"), err)
	}
	recs := logs.records(t)
	if len(recs) != 1 || recs[0]["level"] != "DEBUG" || recs[0]["operation"] != "ping" || recs[0]["outcome"] != "ok" {
		t.Errorf("the records are %v", recs)
	}
}
