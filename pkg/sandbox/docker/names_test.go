package docker

import (
	"regexp"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/sandbox/internal/dockertest"
)

// daemonName is what the daemon accepts as the name of a container or a volume.
var daemonName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// TestNamesAndLabels checks that container, volume and label names keep their persistent formats,
// stay distinct and within the daemon's limits, and that the sandbox identity and deployment filter
// can be read back from labels.
func TestNamesAndLabels(t *testing.T) {
	const id = "0198a3c2-7d1e-7a40-9c55-3f2b8a6e1d04"
	const other = "0198a3c2-7d1e-7a40-9c55-3f2b8a6e1d05"

	// The formats are persistent: a container or a volume made by an earlier release is found by
	// them, so they are written out here and never derived from the code under test.
	if got, want := containerName("prod", id), "speed-prod-"+id; got != want {
		t.Errorf("containerName = %q, want %q", got, want)
	}
	if got, want := recordVolumeName("prod", id), "speed-prod-"+id+"-record"; got != want {
		t.Errorf("recordVolumeName = %q, want %q", got, want)
	}
	if got, err := sourceVolumeName("prod", "repo_a-1"); err != nil || got != "speed-prod-src-repo_a-1" {
		t.Errorf("sourceVolumeName = %q, %v", got, err)
	}
	if labelDeployment != "speed.sandbox.deployment" || labelSandboxID != "speed.sandbox.id" {
		t.Errorf("the label keys changed: %q, %q", labelDeployment, labelSandboxID)
	}
	if labelDeployment != dockertest.DeploymentLabel {
		t.Errorf("the fixture cleans up by %q, the backend labels with %q", dockertest.DeploymentLabel, labelDeployment)
	}

	first, second := containerName("prod", id), containerName("prod", id)
	firstRecord, secondRecord := recordVolumeName("prod", id), recordVolumeName("prod", id)
	if first != second || firstRecord != secondRecord {
		t.Error("a name changes between calls")
	}
	distinct := map[string]bool{
		containerName("prod", id):       true,
		containerName("prod", other):    true,
		containerName("stage", id):      true,
		recordVolumeName("prod", id):    true,
		recordVolumeName("prod", other): true,
	}
	src, err := sourceVolumeName("prod", "repo")
	if err != nil {
		t.Fatal(err)
	}
	distinct[src] = true
	if len(distinct) != 6 {
		t.Errorf("names of different things collide: %v", distinct)
	}

	deployment := strings.Repeat("d", 32)
	for _, name := range []string{containerName(deployment, id), recordVolumeName(deployment, id)} {
		if len(name) > maxNameLength || !daemonName.MatchString(name) {
			t.Errorf("%q does not fit the daemon's limits", name)
		}
	}
	atLimit := strings.Repeat("s", maxNameLength-len("speed-prod-src-"))
	if name, err := sourceVolumeName("prod", atLimit); err != nil || len(name) != maxNameLength || !daemonName.MatchString(name) {
		t.Errorf("a source name at the limit: %d characters, %v", len(name), err)
	}
	if _, err := sourceVolumeName("prod", atLimit+"s"); err == nil {
		t.Error("a source name over the limit was given a volume name")
	}

	labels := sandboxLabels("prod", id)
	if len(labels) != 2 || labels["speed.sandbox.deployment"] != "prod" || labels["speed.sandbox.id"] != id {
		t.Errorf("sandboxLabels = %v", labels)
	}
	if got, ok := sandboxIDOf(labels); !ok || got != id {
		t.Errorf("the sandbox identity read back is %q, %v", got, ok)
	}
	shared := deploymentLabels("prod")
	if len(shared) != 1 || shared["speed.sandbox.deployment"] != "prod" {
		t.Errorf("deploymentLabels = %v", shared)
	}
	if got, ok := sandboxIDOf(shared); ok {
		t.Errorf("an object without a sandbox yields identity %q", got)
	}
	if _, ok := sandboxIDOf(map[string]string{labelSandboxID: ""}); ok {
		t.Error("an empty identity label counts as an identity")
	}
	if _, ok := sandboxIDOf(nil); ok {
		t.Error("no labels yield an identity")
	}

	filter := deploymentFilter("prod")
	if len(filter) != 1 || !filter["label"]["speed.sandbox.deployment=prod"] {
		t.Errorf("deploymentFilter = %v", filter)
	}
}
