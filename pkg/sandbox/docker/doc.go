// Package docker is the sandbox backend that runs a sandbox as a container on a Docker daemon.
// It implements sandbox.Runtime and is the only non-test package besides its test fixture that
// imports the Docker client.
package docker
