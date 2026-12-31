# pkg/credential/internal/gittest

A git hosting service for tests: plain HTTP on a listener of the test's
choosing, basic authentication decided by a function the test supplies, and
the host's `git http-backend` behind it through `net/http/cgi`. `New` starts
it, `InitRepo` creates a bare repository holding one commit, and `Head`
reports where a repository's current branch points, so a test can check that
a push arrived.

It registers no module and delivers no capability. It is a test fixture for
the credential delivery tests that drive a real git client against a server
that asks for credentials.

## Boundaries

- **Only tests import it.** It sits under `pkg/credential/internal/`, and
  nothing but a `_test.go` file imports it.
- **Authentication happens before the CGI.** `git http-backend` does none of
  its own, so every request goes through `Options.Check` first; a request
  without basic authentication, or with credentials `Check` refuses, is
  answered 401 with a `WWW-Authenticate: Basic` challenge, which is what makes
  git ask its credential helper. A nil `Check` refuses everything.
- **The request body is read in full before the CGI.** `net/http/cgi`
  refuses a chunked request body, and git sends one for a push larger than
  `http.postBuffer` (1 MiB by default). The server buffers the body, up to
  64 MiB, sets its length and drops the transfer encoding, then hands the
  request on.
- **`REMOTE_USER` enables pushing.** The user name `Check` accepted reaches
  `git http-backend` as `REMOTE_USER`, which is what lets it serve
  `git-receive-pack`. The repositories' configuration is never changed for
  that.
- **`Options.Addr` is for clients outside the host's loopback.** A case on
  the host leaves it empty and gets `127.0.0.1:0`. A case whose git client
  runs in a sandbox container binds the gateway address of the sandbox
  network, which is the only host address such a container reaches.
- **Every git process gets an explicit environment.** The server's own git
  commands and `git http-backend` run without the host's `GIT_*`, `*_proxy`,
  `*_PROXY` and `SSL_CERT*` variables, with `GIT_CONFIG_NOSYSTEM=1`, and with
  `GIT_CONFIG_GLOBAL` and `HOME` inside the test's directory. Each command
  also starts in that directory, with `GIT_CEILING_DIRECTORIES` set to its
  parent, so git never discovers a repository enclosing the test's temporary
  directory, as it would when `TMPDIR` lies inside a checkout, and never
  reads that repository's configuration. A test that runs git as a client
  builds an environment for it in the same way, without the host's `GIT_*`,
  proxy and `SSL_CERT*` variables, with `GIT_CONFIG_NOSYSTEM=1`, a global
  configuration file and `HOME` of its own and `GIT_TERMINAL_PROMPT=0`; it
  sets no current directory and no `GIT_CEILING_DIRECTORIES`, so that client
  can still read the configuration of a repository enclosing the directory it
  runs in. This package exports no helper for that.
- **Missing git fails the case, and never skips it.** The failure says that
  git is not on `PATH`.

## Running it

The untagged cases check the authentication layer and start no git process
behind it; the `integration` cases clone from and push to the server with the
host's git client:

```
go -C pkg test ./credential/internal/gittest/ -run '^(TestRejectsMissingCredentials|TestRejectsWrongPassword)$'
go -C pkg test -count=1 -tags=integration ./credential/internal/gittest/ -run '^(TestCloneWithBasicAuth|TestPushLargerThanPostBuffer|TestHeadFollowsPush|TestListensOnGivenAddr|TestInitRepoHasOneCommit|TestServerGitIgnoresEnclosingRepository)$'
env -C pkg golangci-lint run ./credential/...
```

Both need git on `PATH`, `git http-backend` included, and the loopback
network; neither needs the repository's compose stack. Run `golangci-lint`
from inside `pkg`: handed an absolute path from outside the module it prints
zero issues without loading the packages.
