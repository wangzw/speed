package docker

import (
	"fmt"

	"github.com/moby/moby/client"
)

// The label keys the backend puts on what it creates. They are a persistent format: containers
// and volumes made by an earlier release are recognised by them, so neither the keys nor the
// derivations below change between versions.
const (
	// labelDeployment carries the configured deployment name. Containers, record volumes, mount
	// source volumes and the networks the backend creates all carry it.
	labelDeployment = "speed.sandbox.deployment"
	// labelSandboxID carries the sandbox identity. Only a sandbox's container and record volume
	// carry it, so a volume with this label is a record volume.
	labelSandboxID = "speed.sandbox.id"
)

// maxNameLength is the longest name the backend lets itself give a container or a volume. A
// volume name becomes a directory name on the daemon's host, which bounds it at 255 bytes.
const maxNameLength = 255

// containerName is the name of the sandbox's container: "speed-<deployment>-<sandbox id>".
// The format is persistent. The deployment name is at most 32 characters and a sandbox identity is
// a 36 character UUID, so the result is far below maxNameLength.
func containerName(deployment, sandboxID string) string {
	return "speed-" + deployment + "-" + sandboxID
}

// recordVolumeName is the name of the sandbox's record volume: the container's name followed by
// "-record". The format is persistent.
func recordVolumeName(deployment, sandboxID string) string {
	return containerName(deployment, sandboxID) + "-record"
}

// sourceVolumeName is the name of the volume that stands for one mount source:
// "speed-<deployment>-src-<source>". The format is persistent. A sandbox identity starts with a
// hexadecimal digit and "src" does not, so no source volume shares a name with a record volume.
// It fails when the result would exceed maxNameLength.
func sourceVolumeName(deployment, source string) (string, error) {
	name := "speed-" + deployment + "-src-" + source
	if len(name) > maxNameLength {
		return "", fmt.Errorf("the volume name for mount source %q would be %d characters, over the limit of %d",
			source, len(name), maxNameLength)
	}
	return name, nil
}

// deploymentLabels are the labels of an object that belongs to the deployment and to no sandbox:
// a network, a mount source volume or the probe container of a sub-path.
func deploymentLabels(deployment string) map[string]string {
	return map[string]string{labelDeployment: deployment}
}

// sandboxLabels are the labels of a sandbox's container and record volume.
func sandboxLabels(deployment, sandboxID string) map[string]string {
	return map[string]string{labelDeployment: deployment, labelSandboxID: sandboxID}
}

// sandboxIDOf reads the sandbox identity back from an object's labels. It reports false for an
// object without one, such as a network or a mount source volume.
func sandboxIDOf(labels map[string]string) (string, bool) {
	id, ok := labels[labelSandboxID]
	return id, ok && id != ""
}

// deploymentFilter selects the objects of the deployment when listing containers, volumes or
// networks.
func deploymentFilter(deployment string) client.Filters {
	return make(client.Filters).Add("label", labelDeployment+"="+deployment)
}
