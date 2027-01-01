# pkg/sandbox/docker

The Docker backend of the agent sandbox capability: it implements
`sandbox.Runtime` by running each sandbox as a container on a Docker daemon.
Read `pkg/sandbox/AGENTS.md` for the contract it implements and
`docs/design/modules/design-sandbox.md` for the design.

## What the package delivers

- **The module `sandbox.docker`** (`docker.ModuleName`). It is built with
  `sandbox.NewModule`, registers itself in `core.ProcessRegistry` from an
  `init` function, and delivers `sandbox.Runtime` exclusively. Importing the
  package is what registers it.
- **Thirteen configuration items** under the namespace of the same name:
  `host`, `tls-ca`, `tls-cert`, `tls-key`, `deployment`, `mount-sources`,
  `network`, `isolation`, `isolated-network`, `publish-address`, `registries`,
  `pull` and `disk-limit`. Their keys, defaults and domains are in the design
  (the configuration of `sandbox.docker` under "Interfaces visible to the
  host", and its domain paragraph); this file does not repeat them. Two checks
  go beyond the design: the three TLS items are given all together or not at
  all, and then `host` must be a TCP address and the files readable; `network`
  and `isolated-network` must differ. Every refusal wraps
  `sandbox.ErrInvalidConfig` and names the item.
- **The start** (`Open`): the daemon client is built from the configuration
  alone and never from the environment, so `DOCKER_API_VERSION` cannot switch
  version negotiation off. Then the `network` network and the
  `isolated-network` network are made when missing (the isolated one with
  inter-container communication off), and one volume per mount source is made
  and bound to the source's root directory. The first daemon call is the
  connectivity check; a transport failure ends the start with an error
  wrapping `sandbox.ErrRuntimeUnavailable`. An existing isolated network whose
  `com.docker.network.bridge.enable_icc` option is not `false` fails the start
  naming `isolated-network`. An existing source volume bound to another
  directory is removed and made again; one a container still uses cannot be
  removed, and the start fails naming the source and the volume.
- **The call program at `sandbox.CallPath`.** Every `Ensure` puts the
  supervisor program for the image's architecture there, in all three cases: a
  container just made, one started again and one that is running. A copy that
  is a regular file owned by root that others can read and execute, that the
  run identity cannot write (not checked for uid 0) and that equals the program
  in content is left alone; any other regular file is replaced by the same
  program, put with mode `0755`. A path that holds something other than a
  regular file fails `Ensure` with `sandbox.ErrImageUnusable`.
- **The scratch directory at `sandbox.ScratchDir`.** Before each start, for a
  container just made and one started again, `Ensure` puts the directory owned
  by the run identity with mode `0700` and keeps its content when it already
  exists. A running container does not get it until its next start. A path that
  holds something other than a directory fails `Ensure` with
  `sandbox.ErrImageUnusable`, before anything is put into the container. A
  mount target that resolves to `sandbox.ScratchDir`, inside it or above it is
  refused with `sandbox.ErrMountNotAllowed`.
- **The preparation items.** `Capabilities().Preparation` is always true.
  Before each start, for a container just made and one started again, `Ensure`
  reads `/etc/passwd` and the levels of `/etc` and `sandbox.LinkDir` through
  the archive endpoint and, after everything else is put, appends the passwd
  entry to a copy that keeps the file's owner, group and mode, and puts the
  links owned by root, making only the levels that are missing. An entry for
  the uid, whatever its name, and a link already pointing at its target are
  left alone; a running container gets nothing. A level that is not a
  directory, an `/etc/passwd` that is not a regular file or holds more than
  1 MiB, a passwd name another uid holds and a link path that holds anything
  else fail `Ensure` with `sandbox.ErrImageUnusable` naming it, before anything
  is put. A mount target that resolves to one of the written paths, inside it
  or above it is refused with `sandbox.ErrMountNotAllowed`, and a new parent of
  a mount target that lies above one of them stays with root.
- **A long `Exec`.** One call may stay open for as long as the container runs.
  The backend sets no time limit on it and sends nothing to keep the
  connection alive. When the container is stopped or removed the stream ends
  and `Exec` returns, with the exit code when the daemon can still report one
  and otherwise with an error wrapping `sandbox.ErrRuntimeUnavailable`.
- **`Ping`.** One probe of the daemon's `/_ping` endpoint: the client sends a
  HEAD request and, when it does not get a 200, a GET, so at most two requests.
  It negotiates no version, so the client's state does not change; it touches
  no container or volume and is not retried. The start does not ping: its first
  call is still the connectivity check.
- **Sub-path probes.** When an instance has at least two mounts and one has a
  sub-path, `Ensure` tries each mount with a sub-path alone before it first
  reads the sandbox's container: a container of the image with that mount only
  (read-only, not pre-filled, network `none`, never started) is made, read once
  through the archive endpoint and force-removed. The daemon keeps the mounts it
  laid for an archive call it refuses partway, and the source volume then
  answers "volume has active mounts" until the daemon restarts; a single mount
  has nothing laid before it. A refused probe fails `Ensure` with
  `sandbox.ErrMountNotAllowed` carrying that mount's `Source`, `SubPath` and
  `Target`, and the sandbox's container is not read; a probe that cannot be
  removed adds that failure, wrapping `sandbox.ErrRuntimeUnavailable`, so a
  refused one that cannot be removed carries both sentinels. A probe carries
  the deployment label and no sandbox identity, so `Observe` does not list it.
  Each probed mount costs three daemon calls, on a new container and on a
  restart alike.
- **Mount refusals that carry the mount.** Every error `Ensure` returns
  wrapping `sandbox.ErrMountNotAllowed` is inside a
  `sandbox.MountNotAllowedError`. An undeclared source carries the mount's
  `Source`, `SubPath` and `Target`; a missing or misbound source volume carries
  `Source` alone; a refusal of a mount target gets `Source` and `SubPath` from
  the mount declared with that target. The daemon's "cannot access path <p>"
  answer to a missing sub-path names the source volume's mountpoint joined with
  the sub-path, so the backend joins the mountpoints it read while checking the
  mount sources with each mount's sub-path: exactly one match fills all three,
  several mounts of one source and sub-path fill `Source` and `SubPath`, and no
  match fills none. This is the second place the backend reads the text of a
  daemon answer, beside telling a sub-path refusal from other failures. The
  other sub-path answers name no path, and a missing or unusable mount target
  record names no mount, so those refusals carry none.

## Boundaries

- **The Docker client (`github.com/moby/`) and the error categories
  (`github.com/containerd/errdefs`) are imported by this package and by
  `pkg/internal/dockertest` only.** No type of either appears in the
  types of `sandbox.Runtime`. `deps_test.go` holds this.
- **Names, labels and the mount resolution record are a persistent format**:
  containers and volumes made by an earlier release are found by them. They do
  not change between versions.
- **The backend calls the twenty operations of the call record and nothing
  else**, `ping` among them and `Info` not. Every call goes through `calls`,
  which writes one record for it; a `ping` record is written at Debug whether
  it succeeds or fails. A log line or a record holds no environment value,
  command line, standard input, command output, image name, mount source root
  or registry credential.
- **Mount source roots are compared as written.** Two roots count as the same
  or as nested by their cleaned paths only. The daemon may be on another host,
  so no symbolic link is resolved, and two roots that reach the same directory
  through a link are not found.
- **Mount source roots on macOS must lie inside the directories the runtime
  shares with its virtual machine.** The Docker engine runs in that machine,
  and a root outside the shared directories (for example the file sharing list
  of Docker Desktop or the mount configuration of Colima) is mounted into the
  container as an empty directory. The design states this under "Assembly
  contract".
- **Symbolic links on the sub-path of a mount.** The daemon joins the sub-path
  to the volume's root at every start. A link that is relative and still lands
  inside the root is followed as usual. An absolute link is refused even when,
  read as a path on the host, it points inside the root, and a link that
  leaves the root is refused. All of these answer `sandbox.ErrMountNotAllowed`.
- **The backend does not read `/info`.** `Capabilities().Isolation` is the
  configuration item `isolation`, because the daemon does not show whether it
  manages the host's firewall.
- **The assembly contract** is in the design, under "Assembly contract" (items
  2 to 15 concern this backend).

## Running the checks

From the repository root, for the files of this package:

- `go -C pkg test ./sandbox/docker/...` runs the unit tests, which use the
  daemon double of `fakes_test.go` and connect to no daemon. When running only
  the cases a change touches, name them with `-run`.
- `go -C pkg test -tags=integration ./sandbox/docker/...` runs the
  `integration` cases. They connect to the daemon `DOCKER_HOST` names (the
  local unix socket when it is unset) and do not go through `compose.yaml`. A
  daemon that cannot be reached fails the case, naming `DOCKER_HOST`; no case
  is ever skipped. Each case takes its own deployment name from
  `dockertest.Deployment` and random network names, and the objects it made are
  removed by the label of that deployment name when the case ends. A case that
  writes to the host uses the uid and gid of the test process and a
  `t.TempDir()` directory.
- `env -C pkg golangci-lint run ./sandbox/...` is the lint check.
