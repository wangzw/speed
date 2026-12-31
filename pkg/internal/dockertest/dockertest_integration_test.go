//go:build integration

package dockertest

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/core/coretest"
)

func pullImage(t *testing.T, c *client.Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Minute))
	defer cancel()
	resp, err := c.ImagePull(ctx, Image, client.ImagePullOptions{})
	if err != nil {
		t.Fatalf("pulling the test image: %v", err)
	}
	defer resp.Close()
	if err := resp.Wait(ctx); err != nil {
		t.Fatalf("pulling the test image: %v", err)
	}
}

// TestArchIsAGOARCH checks against the host daemon that Arch reports a GOARCH spelling matching the
// architecture of the image the daemon pulls.
func TestArchIsAGOARCH(t *testing.T) {
	t.Parallel()
	got := Arch(t)
	if !slices.Contains([]string{"amd64", "arm64", "arm", "386", "ppc64le", "s390x", "riscv64"}, got) {
		t.Fatalf("Arch = %q, not a GOARCH spelling", got)
	}
	c := Client(t)
	pullImage(t, c)
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(30*time.Second))
	defer cancel()
	info, err := c.ImageInspect(ctx, Image)
	if err != nil {
		t.Fatal(err)
	}
	if info.Architecture != got {
		t.Errorf("the daemon pulled the image for %q, Arch says %q", info.Architecture, got)
	}
}

// TestBuildImage checks against the host daemon that BuildImage puts each file in the image with its
// content and mode 0755, labels the image with its name, and that once the test ends neither the
// image nor a dangling image with its label remains.
func TestBuildImage(t *testing.T) {
	t.Parallel()
	c := Client(t)
	files := map[string][]byte{
		"/etc/passwd":         []byte("root:x:0:0:root:/root:/bin/sh\nrunner:x:1234:1234::/tmp:/bin/sh\n"),
		"/usr/local/bin/tool": []byte("#!/bin/sh\necho tool\n"),
	}
	var name string

	t.Run("owner", func(t *testing.T) {
		name = BuildImage(t, Image, files)
		if !strings.HasPrefix(name, DeploymentPrefix) {
			t.Errorf("image name %q does not start with %q", name, DeploymentPrefix)
		}
		deployment := Deployment(t)
		ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(time.Minute))
		defer cancel()
		info, err := c.ImageInspect(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if info.Config == nil || info.Config.Labels[DeploymentLabel] != name {
			t.Errorf("the image does not carry %s=%s: %+v", DeploymentLabel, name, info.Config)
		}
		for _, filter := range imageFilters(name)[:2] {
			if ids := listImages(ctx, t, c, filter); !slices.Equal(ids, []string{info.ID}) {
				t.Errorf("images matching %v are %v, want the built %s", filter, ids, info.ID)
			}
		}
		created, err := c.ContainerCreate(ctx, client.ContainerCreateOptions{
			Name:   deployment + "-container",
			Config: &container.Config{Image: name, Labels: map[string]string{DeploymentLabel: deployment}},
		})
		if err != nil {
			t.Fatal(err)
		}
		for dest, want := range files {
			got, mode := readContainerFile(ctx, t, c, created.ID, dest)
			if !bytes.Equal(got, want) {
				t.Errorf("%s in the image holds %q, want %q", dest, got, want)
			}
			if mode != 0o755 {
				t.Errorf("%s in the image has mode %o, want 755", dest, mode)
			}
		}
	})

	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(time.Minute))
	defer cancel()
	for _, filter := range imageFilters(name) {
		if ids := listImages(ctx, t, c, filter); len(ids) != 0 {
			t.Errorf("after the test ended, images %v matching %v remain", ids, filter)
		}
	}
}

// pulledBase is the base TestBuildImagePullsAMissingBase builds from, pinned by the digest of its
// index: hello-world, a few kilobytes that nothing else in the repository's tests runs, so removing
// it disturbs no other test.
const pulledBase = "hello-world@sha256:8c1bdbe92e92a6c632bd8ece95b3547a40c7607df1e44fd91f649a030a4abdd1"

// TestBuildImagePullsAMissingBase checks against the host daemon that BuildImage pulls a base the
// daemon does not hold and then builds from it, and that the pulled base is the one reference the
// test removes. It removes that digest reference before and after, and no other image.
func TestBuildImagePullsAMissingBase(t *testing.T) {
	t.Parallel()
	c := Client(t)
	removePulledBase(t, c)
	t.Cleanup(func() { removePulledBase(t, c) })
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(time.Minute))
	defer cancel()
	if _, err := c.ImageInspect(ctx, pulledBase); !cerrdefs.IsNotFound(err) {
		t.Fatalf("the daemon still holds %s after its removal, inspecting it returned %v", pulledBase, err)
	}

	name := BuildImage(t, pulledBase, map[string][]byte{"/greeting": []byte("hello\n")})

	if _, err := c.ImageInspect(ctx, pulledBase); err != nil {
		t.Errorf("after the build the daemon does not hold the base %s: %v", pulledBase, err)
	}
	info, err := c.ImageInspect(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	if info.Config == nil || info.Config.Labels[DeploymentLabel] != name {
		t.Errorf("the image built from the pulled base does not carry %s=%s: %+v", DeploymentLabel, name, info.Config)
	}
}

// removePulledBase removes the digest reference pulledBase and nothing else, and accepts that the
// daemon does not hold it.
func removePulledBase(t *testing.T, c *client.Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), coretest.Scale(time.Minute))
	defer cancel()
	if _, err := c.ImageRemove(ctx, pulledBase, client.ImageRemoveOptions{}); err != nil && !cerrdefs.IsNotFound(err) {
		t.Errorf("removing the base image %s: %v", pulledBase, err)
	}
}

// imageFilters selects the image named name by its name, by its label, and, last, the dangling
// images that carry its label.
func imageFilters(name string) []client.Filters {
	return []client.Filters{
		make(client.Filters).Add("reference", name),
		make(client.Filters).Add("label", DeploymentLabel+"="+name),
		make(client.Filters).Add("label", DeploymentLabel+"="+name).Add("dangling", "true"),
	}
}

func listImages(ctx context.Context, t *testing.T, c *client.Client, filter client.Filters) []string {
	t.Helper()
	images, err := c.ImageList(ctx, client.ImageListOptions{All: true, Filters: filter})
	if err != nil {
		t.Fatalf("listing the images matching %v: %v", filter, err)
	}
	ids := make([]string, 0, len(images.Items))
	for _, item := range images.Items {
		ids = append(ids, item.ID)
	}
	return ids
}

func readContainerFile(ctx context.Context, t *testing.T, c *client.Client, id, file string) ([]byte, int64) {
	t.Helper()
	res, err := c.CopyFromContainer(ctx, id, client.CopyFromContainerOptions{SourcePath: file})
	if err != nil {
		t.Fatalf("reading %s from the container: %v", file, err)
	}
	defer func() { _ = res.Content.Close() }()
	tr := tar.NewReader(res.Content)
	hdr, err := tr.Next()
	if err != nil {
		t.Fatalf("reading %s from the container: %v", file, err)
	}
	data, err := io.ReadAll(tr)
	if err != nil {
		t.Fatalf("reading %s from the container: %v", file, err)
	}
	return data, hdr.Mode & 0o7777
}

// TestDeploymentCleanupRemovesLabelledObjects checks against the host daemon that when the test
// ends its deployment's containers, volumes and networks are removed and another deployment's
// objects are left alone.
func TestDeploymentCleanupRemovesLabelledObjects(t *testing.T) {
	t.Parallel()
	c := Client(t)
	pullImage(t, c)
	bystander := Deployment(t)
	var name string
	labelled := func(deployment string) map[string]string { return map[string]string{DeploymentLabel: deployment} }

	t.Run("owner", func(t *testing.T) {
		name = Deployment(t)
		ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(time.Minute))
		defer cancel()
		if _, err := c.ContainerCreate(ctx, client.ContainerCreateOptions{
			Name:   name + "-container",
			Config: &container.Config{Image: Image, Cmd: []string{"sleep", "300"}, Labels: labelled(name)},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.VolumeCreate(ctx, client.VolumeCreateOptions{Name: name + "-volume", Labels: labelled(name)}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.NetworkCreate(ctx, name+"-network", client.NetworkCreateOptions{Labels: labelled(name)}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.VolumeCreate(ctx, client.VolumeCreateOptions{Name: bystander + "-volume", Labels: labelled(bystander)}); err != nil {
			t.Fatal(err)
		}
	})

	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(time.Minute))
	defer cancel()
	filter := make(client.Filters).Add("label", DeploymentLabel+"="+name)
	containers, err := c.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filter})
	if err != nil {
		t.Fatal(err)
	}
	volumes, err := c.VolumeList(ctx, client.VolumeListOptions{Filters: filter})
	if err != nil {
		t.Fatal(err)
	}
	networks, err := c.NetworkList(ctx, client.NetworkListOptions{Filters: filter})
	if err != nil {
		t.Fatal(err)
	}
	if len(containers.Items) != 0 || len(volumes.Items) != 0 || len(networks.Items) != 0 {
		t.Errorf("after the test ended, %d containers, %d volumes and %d networks of the deployment remain",
			len(containers.Items), len(volumes.Items), len(networks.Items))
	}
	if _, err := c.VolumeInspect(ctx, bystander+"-volume", client.VolumeInspectOptions{}); err != nil {
		t.Errorf("another deployment's volume was removed with it: %v", err)
	}
}
