//go:build integration

package dockertest

import (
	"context"
	"slices"
	"testing"
	"time"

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
