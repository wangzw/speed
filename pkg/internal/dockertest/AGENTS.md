# pkg/internal/dockertest

The Docker daemon of the host for tests to run containers against: a client
connected to the daemon `DOCKER_HOST` names (the local unix socket when it is
unset), a deployment name whose labelled objects are removed when the test ends,
the architecture the daemon runs, and a statically linked Linux executable built
for it.

It registers no module and delivers no capability. It is a shared test fixture,
neither a capability directory nor a program, and it exists because the Docker
backend's integration tests and the tests of whatever drives that backend, in
`pkg/sandbox` and in other modules, would otherwise each carry their own copy of
"where is the daemon, which architecture is it, and what did the last run leave
behind" — copies that would differ in nothing, cannot cover each other, and
drift into cleaning up differently. The cost of that sharing is one unit whose
changes reach every module that tests against Docker; `pkg/internal/natstest`
shares the same arrangement.

## Boundaries

- **It is reachable only from inside the `pkg` module, and only from tests.**
  It sits directly under that module's `internal/`, and nothing but a
  `_test.go` file imports it.
- **The Docker client (`github.com/moby/`) is imported here and by
  `pkg/sandbox/docker` only** in non-test code. `pkg/sandbox/docker/deps_test.go`
  holds this, with this package named in its list of allowed importers.
- **A daemon that cannot be reached fails the case, and never skips it.** An
  integration run that quietly dropped its Docker cases would be running less
  than it says, and a gate that skips wherever it is meant to run is not a gate.
  The failure names `DOCKER_HOST`.
- **It starts no container and manages no daemon.** Running containers is the
  calling test's business, through the backend under test; the daemon's version,
  configuration and restarts are the host's. This unit reports where the daemon
  is and which architecture it runs, and removes what a test left behind.
- **Cleanup is by label.** `Deployment` returns a name that belongs to one test
  and registers its removal: when the test ends, every container, volume and
  network that carries `DeploymentLabel` with that name is force-removed, and
  nothing else. Every name opens with `DeploymentPrefix`, so objects a killed run
  left behind can be found by it.
- **The test image is pinned by digest.** `Image` is a multi-architecture
  image named by the digest of its index, so a run does not depend on a tag that
  moves.

## Running it

The package holds cases of its own, and the packages whose tests import it
exercise it too; `grep -rl --include='*_test.go' pkg/internal/dockertest pkg`
lists them. Run its own cases by name:

```
go -C pkg test ./internal/dockertest/ -run '^(TestDeploymentNamesAreValidAndDistinct|TestBuildLinuxProducesALinuxExecutable|TestGoArchSpellings)$'
go -C pkg test -count=1 -tags=integration ./internal/dockertest/ -run '^(TestArchIsAGOARCH|TestDeploymentCleanupRemovesLabelledObjects)$'
```

The first command needs nothing but the Go toolchain. The second carries the
`integration` tag and connects to the host's daemon; it pulls the test image
when the daemon does not hold it. Neither starts the repository's compose stack.
