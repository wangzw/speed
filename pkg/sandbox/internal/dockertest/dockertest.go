// Package dockertest is the fixture of the Docker backend's integration tests, and of the tests
// of whatever drives that backend, against the Docker daemon of the host.
//
// The daemon is the one DOCKER_HOST names, the local unix socket when it is not set. A daemon that
// cannot be reached fails the test; it never skips it.
package dockertest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/core/coretest"
)

// Image is the multi-architecture image the tests run, pinned by the digest of its index: busybox
// 1.36.1, with amd64 and arm64 among its platforms.
const Image = "busybox@sha256:73aaf090f3d85aa34ee199857f03fa3a95c8ede2ffd4cc2cdb5b94e566b11662"

// DeploymentPrefix opens every name Deployment hands out, so objects a failed run left behind can
// be found by it.
const DeploymentPrefix = "sbxtest-"

// DeploymentLabel is the label key the backend puts the deployment name on.
const DeploymentLabel = "speed.sandbox.deployment"

// Client connects to the daemon the environment names (DOCKER_HOST, with the TLS variables) and
// negotiates the API version, which the client does by default. It fails the test when the daemon
// cannot be reached. DOCKER_API_VERSION, if set, fixes the version and turns negotiation off for
// whoever set it. The client is closed when the test ends.
func Client(t testing.TB) *client.Client {
	t.Helper()
	c, err := newClient()
	if err != nil {
		t.Fatalf("cannot build a Docker client from the environment: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(30*time.Second))
	defer cancel()
	if _, err := c.Ping(ctx, client.PingOptions{}); err != nil {
		t.Fatalf("cannot reach the Docker daemon (DOCKER_HOST=%q, empty means the local unix socket): %v",
			os.Getenv("DOCKER_HOST"), err)
	}
	return c
}

func newClient() (*client.Client, error) {
	return client.New(client.FromEnv)
}

// Arch returns the architecture of the daemon in the spelling of GOARCH.
func Arch(t testing.TB) string {
	t.Helper()
	c := Client(t)
	ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(30*time.Second))
	defer cancel()
	info, err := c.Info(ctx, client.InfoOptions{})
	if err != nil {
		t.Fatalf("cannot read the daemon's architecture (DOCKER_HOST=%q): %v", os.Getenv("DOCKER_HOST"), err)
	}
	arch, ok := goArch(info.Info.Architecture)
	if !ok {
		t.Fatalf("the daemon reports architecture %q, which has no GOARCH spelling here", info.Info.Architecture)
	}
	return arch
}

// goArch maps the architecture name a daemon reports, which is the kernel's, to GOARCH.
func goArch(reported string) (string, bool) {
	switch reported {
	case "x86_64", "amd64":
		return "amd64", true
	case "aarch64", "arm64":
		return "arm64", true
	case "armv7l", "armv6l", "arm":
		return "arm", true
	case "ppc64le":
		return "ppc64le", true
	case "s390x":
		return "s390x", true
	case "riscv64":
		return "riscv64", true
	case "i386", "i686", "386":
		return "386", true
	}
	return "", false
}

// Deployment returns a deployment name that belongs to this test alone: DeploymentPrefix and
// sixteen random hexadecimal digits, a valid value of the backend's deployment setting. When the
// test ends, the containers, volumes and networks that carry DeploymentLabel with this name are
// force-removed.
func Deployment(t testing.TB) string {
	t.Helper()
	name := newDeploymentName()
	t.Cleanup(func() { removeDeployment(t, name) })
	return name
}

func newDeploymentName() string {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		panic("dockertest: reading random bytes: " + err.Error())
	}
	return DeploymentPrefix + hex.EncodeToString(raw)
}

func removeDeployment(t testing.TB, name string) {
	t.Helper()
	c, err := newClient()
	if err != nil {
		t.Errorf("cannot build a Docker client to remove deployment %s: %v", name, err)
		return
	}
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(2*time.Minute))
	defer cancel()
	filter := make(client.Filters).Add("label", DeploymentLabel+"="+name)

	containers, err := c.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filter})
	if err != nil {
		t.Errorf("listing the containers of deployment %s (DOCKER_HOST=%q): %v", name, os.Getenv("DOCKER_HOST"), err)
		return
	}
	for _, item := range containers.Items {
		if _, rmErr := c.ContainerRemove(ctx, item.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); rmErr != nil {
			t.Errorf("removing container %s of deployment %s: %v", item.ID, name, rmErr)
		}
	}
	volumes, err := c.VolumeList(ctx, client.VolumeListOptions{Filters: filter})
	if err != nil {
		t.Errorf("listing the volumes of deployment %s: %v", name, err)
		return
	}
	for _, item := range volumes.Items {
		if _, rmErr := c.VolumeRemove(ctx, item.Name, client.VolumeRemoveOptions{Force: true}); rmErr != nil {
			t.Errorf("removing volume %s of deployment %s: %v", item.Name, name, rmErr)
		}
	}
	networks, err := c.NetworkList(ctx, client.NetworkListOptions{Filters: filter})
	if err != nil {
		t.Errorf("listing the networks of deployment %s: %v", name, err)
		return
	}
	for _, item := range networks.Items {
		if _, rmErr := c.NetworkRemove(ctx, item.ID, client.NetworkRemoveOptions{}); rmErr != nil {
			t.Errorf("removing network %s of deployment %s: %v", item.ID, name, rmErr)
		}
	}
}

// BuildLinux builds the Go package pkg, a path relative to the test's directory or an import path,
// with CGO_ENABLED=0 GOOS=linux GOARCH=arch and returns the executable's bytes. A failed build
// fails the test with the build's output.
func BuildLinux(t testing.TB, pkg, arch string) []byte {
	t.Helper()
	dir := t.TempDir()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("finding the go tool: %v", err)
	}
	limit := coretest.Scale(5 * time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	var output bytes.Buffer
	cmd := exec.CommandContext(ctx, goTool, "build", "-o", filepath.Join(dir, "binary"), pkg) //nolint:gosec // G204: the package and architecture come from the calling test, not from input.
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			t.Fatalf("building %s for linux/%s took longer than %v\n%s", pkg, arch, limit, output.String())
		}
		t.Fatalf("building %s for linux/%s: %v\n%s", pkg, arch, err, output.String())
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("opening the build directory: %v", err)
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile("binary")
	if err != nil {
		t.Fatalf("reading the built executable of %s: %v", pkg, err)
	}
	return data
}
