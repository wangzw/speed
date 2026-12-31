// Package dockertest is the fixture of the integration tests that run containers against the
// Docker daemon of the host, whether they test the Docker backend itself or whatever drives it.
//
// The daemon is the one DOCKER_HOST names, the local unix socket when it is not set. A daemon that
// cannot be reached fails the test; it never skips it.
package dockertest

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/distribution/reference"
	"github.com/moby/moby/api/types/build"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/client"
)

// pullTimeout, buildTimeout, inspectTimeout and removeTimeout only bound a daemon or a registry that
// hangs and judge nothing, so they are fixed rather than scaled like a test's waits.
const (
	pullTimeout    = 10 * time.Minute
	buildTimeout   = 10 * time.Minute
	inspectTimeout = 60 * time.Second
	removeTimeout  = 60 * time.Second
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
	if _, err := c.Ping(t.Context(), client.PingOptions{}); err != nil {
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
	info, err := c.Info(t.Context(), client.InfoOptions{})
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
	ctx := context.WithoutCancel(t.Context())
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

// BuildImage builds an image with BuildKit on the daemon Client connects to: base with each entry
// of files copied, with mode 0755, to its key, an absolute and clean path in the image. It returns
// the image's name, DeploymentPrefix and sixteen random hexadecimal digits, which also is the value
// of the image's DeploymentLabel. base is an image reference, with a tag, a digest, both or
// neither; one that does not parse as a reference fails the test. A base the daemon does not hold
// is pulled first, because BuildKit cannot resolve the remote base of a build that sends no
// session; one it holds is not pulled again, and the pulled base is left in place. An invalid path,
// an error the pull or the build reports fails the test with the daemon's own message. When the
// test ends the name is removed, and the image with it unless another name still refers to it; a
// container still using the image then fails the removal, so a test that runs containers from it
// calls Deployment after BuildImage.
func BuildImage(t testing.TB, base string, files map[string][]byte) string {
	t.Helper()
	tarball, err := buildContext(base, files)
	if err != nil {
		t.Fatalf("building the context of an image from %s: %v", base, err)
	}
	c := Client(t)
	pullIfMissing(t, c, base)
	name := newDeploymentName()
	t.Cleanup(func() { removeImage(t, name) })
	ctx, cancel := context.WithTimeout(t.Context(), buildTimeout)
	defer cancel()
	resp, err := c.ImageBuild(ctx, bytes.NewReader(tarball), client.ImageBuildOptions{
		Tags:    []string{name},
		Labels:  map[string]string{DeploymentLabel: name},
		Remove:  true,
		Version: build.BuilderBuildKit,
	})
	if err != nil {
		t.Fatalf("building image %s from %s (DOCKER_HOST=%q): %v", name, base, os.Getenv("DOCKER_HOST"), err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := readBuildStream(resp.Body); err != nil {
		t.Fatalf("building image %s from %s: %v", name, base, err)
	}
	return name
}

// pullIfMissing pulls the image base names unless the daemon already holds it, and reads the pull's
// stream to its end, so an error the stream reports fails the test.
func pullIfMissing(t testing.TB, c *client.Client, base string) {
	t.Helper()
	inspectCtx, cancelInspect := context.WithTimeout(t.Context(), inspectTimeout)
	defer cancelInspect()
	_, err := c.ImageInspect(inspectCtx, base)
	if err == nil {
		return
	}
	if !cerrdefs.IsNotFound(err) {
		t.Fatalf("looking for the base image %s (DOCKER_HOST=%q): %v", base, os.Getenv("DOCKER_HOST"), err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), pullTimeout)
	defer cancel()
	resp, err := c.ImagePull(ctx, base, client.ImagePullOptions{})
	if err != nil {
		t.Fatalf("pulling the base image %s (DOCKER_HOST=%q): %v", base, os.Getenv("DOCKER_HOST"), err)
	}
	defer func() { _ = resp.Close() }()
	if err := resp.Wait(ctx); err != nil {
		t.Fatalf("pulling the base image %s: %v", base, err)
	}
}

// buildContext returns the tar the build reads: a Dockerfile from base and, under names of their
// own, the files it copies to their paths.
func buildContext(base string, files map[string][]byte) ([]byte, error) {
	if _, err := reference.ParseNormalizedNamed(base); err != nil {
		return nil, fmt.Errorf("%q is not an image reference: %w", base, err)
	}
	var dockerfile strings.Builder
	fmt.Fprintf(&dockerfile, "FROM %s\n", base)
	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	for i, dest := range slices.Sorted(maps.Keys(files)) {
		if !path.IsAbs(dest) || path.Clean(dest) != dest || dest == "/" {
			return nil, fmt.Errorf("%q is not an absolute, clean path to a file", dest)
		}
		source := "file" + strconv.Itoa(i)
		args, err := json.Marshal([]string{source, dest})
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&dockerfile, "COPY %s\n", args)
		if err := writeTarFile(tw, source, 0o755, files[dest]); err != nil {
			return nil, err
		}
	}
	if err := writeTarFile(tw, "Dockerfile", 0o644, []byte(dockerfile.String())); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func writeTarFile(tw *tar.Writer, name string, mode int64, data []byte) error {
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: mode, Size: int64(len(data))}); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

// readBuildStream reads the build's JSON stream to its end and returns the first error it reports,
// with the build's output before it.
func readBuildStream(r io.Reader) error {
	dec := json.NewDecoder(r)
	var output strings.Builder
	for {
		var msg jsonstream.Message
		if err := dec.Decode(&msg); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("reading the build's stream: %w\n%s", err, output.String())
		}
		output.WriteString(msg.Stream)
		if msg.Error != nil {
			return fmt.Errorf("%s\n%s", msg.Error.Message, output.String())
		}
	}
}

func removeImage(t testing.TB, name string) {
	t.Helper()
	c, err := newClient()
	if err != nil {
		t.Errorf("cannot build a Docker client to remove image %s: %v", name, err)
		return
	}
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), removeTimeout)
	defer cancel()
	if _, err := c.ImageRemove(ctx, name, client.ImageRemoveOptions{PruneChildren: true}); err != nil && !cerrdefs.IsNotFound(err) {
		t.Errorf("removing image %s (DOCKER_HOST=%q): %v", name, os.Getenv("DOCKER_HOST"), err)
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
	var output bytes.Buffer
	cmd := exec.CommandContext(t.Context(), goTool, "build", "-o", filepath.Join(dir, "binary"), pkg) //nolint:gosec // G204: the package and architecture come from the calling test, not from input.
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err = cmd.Run(); err != nil {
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
