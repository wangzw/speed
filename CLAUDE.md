# CLAUDE.md

This file orients an agent working in this repository: where things are,
which language to write in, how to run the checks, and which boundaries a
change must not cross. It is not a record of development status, and it
restates nothing another file already carries:

- The module roster is whatever `go.work` lists. That file is the
  membership authority, and the Makefile derives every module loop from
  it — no prose census here or anywhere else.
- What the architecture is, and why: `docs/design` and `docs/adr`. A
  design question is answered there, never from this file.
- What the product must do: `docs/prd`. A requirement is stated there,
  and a design document that restates one references its id instead.
- What a module's own contract is: that module's `AGENTS.md`, which
  travels with the code.
- What the checks are: the root `Makefile`. `make help` lists the entry
  points.

## Language Rule (read this first)

- **`docs/design/**`, `docs/adr/**`, `docs/prd/**`, `docs/glossary.md` and `docs/references.md` are written in Chinese.** They hold design documents, decision records, requirements documents, the shared glossary and the shared register of external sources.
- **Everything else is English**: code comments, godoc/TSDoc, module docs, per-module `AGENTS.md` files, package READMEs, the root `README.md`, `.claude/skills/**`, commit messages, and GitHub Issues (titles, bodies, and comments).
- User-facing product text is bilingual (zh-CN + en-US) and lives in i18n resources, never in code.

## Documentation

- design: docs/design
- requirements: docs/prd
- adr: docs/adr
- glossary: docs/glossary.md
- references: docs/references.md
- language: zh-CN

## Commit Convention

### Scopes

- **Go code under `pkg/`**: the scope is the capability directory name, never a subpackage — `pkg/tenant/catalog` commits under `tenant`. A change inside `pkg/internal/` commits under the shared unit it belongs to: `pkg/internal/pgpool/pgtest` under `pgpool`, and `pkg/internal/natstest` under `natstest`. The directories themselves are the membership authority; read them rather than a list here, which would go stale.
- **Frontend packages under `web/packages/<scope>/`**: the scope is the package directory name, and `web/pnpm-workspace.yaml` is the membership authority. `starters/demo/web` is a workspace member outside `web/` and commits under `starters`.
- `deps`: dependency updates.
- `ci`: CI workflows and their tooling.
- `starters`: the runnable skeletons under `starters/`, including the demo web host.
- `adr`: architecture decision records.
- `repo`: repository-level configuration, guidance and standards (`CLAUDE.md`, `.claude/skills/`, `.gitignore`, the Makefile).
- `site`: the documentation site under `docs/site/`, generated from the earlier implementation.

### Types

- `api`: an OpenAPI declaration change. Use it when the contract is the change.
- `i18n`: adding or updating zh-CN / en-US resources.

### Rules

1. **`main` always passes the gate; a commit inside a landing need not.** Every state `main` reaches, the tip after each landing, builds and passes the checks, so a branch cut from `main` at any moment never carries another task's partial, ungated work. A landing that brings several commits onto `main` at once is checked as a whole: the gate runs on its final commit, and an intermediate commit need not compile or pass on its own. A `git bisect` across such a landing may have to `git bisect skip` its intermediate commits.
2. **Any change to an exported signature is breaking**, even when the internal behaviour is unchanged. These are libraries consumed through `go get` and `npm install`, so a consumer sees the signature.
3. **Do not tag a release by hand.** How versions are cut is a design decision, settled in `docs/design` and `docs/adr`.
4. **An OpenAPI declaration change commits its regenerated artifacts together.** The merged contract and both generated clients land in the same commit (`make api-docs`, then `pnpm -C web run api:gen` for the platform client and `pnpm -C web --filter demo-web run api:gen` for the demo host). Use the `api` type when the contract is the change.
5. **New user-facing text is bilingual in the same commit** — zh-CN and en-US both, with matching key sets.
6. **Test helper directories are not scopes.** A change to `testutil` or `testdata` commits under the domain scope it serves, e.g. `test(billing): ...`.

## Workflow Convention

- Merge-group tiers: `make test-integration`, `make web-browser`, `make e2e`, each when the branch's plan requires it. No workflow runs them on a pull request or a merge group, and a developer host does not run them.

## Commands

Everything runs from the repository root through `make`, and the root
Makefile owns the entry points — this file only says which one a change
needs. `make help` lists them, one line each; the toolchain they need comes
from `mise install`, which reads `.mise.toml`. `.github/workflows/ci.yml`
runs the `check` segments as parallel jobs through `make`, with
`GOFLAGS=-count=1` and `GATE_JOBS` at the Makefile's default;
`tools/check_ci_jobs.py` holds the jobs' legs to `make check`'s segments and
to the module roster in `go.work`.
The browser, end-to-end and integration tiers are separate workflows with
targets of their own.

**Run only what the change touches.** A developer host runs the targeted
tests of the touched packages, plus lint, format and the generated-artifact
checks the change needs. It never runs a whole-side or full-suite target
(`make check`, `make test`, `make test-race`, `make test-integration`,
`make web-check` and its phases, `make web-browser`, `make e2e`) and never
runs `go test` or `vitest` over a whole module. Those run in CI, and the
merge train's required checks are the whole-side run.

- **Frontend only** (`web/`, `starters/demo/web/`): run the touched
  package's own `pnpm -C web/packages/<name> test` (or
  `pnpm -C web --filter demo-web ...` for the demo host), plus `lint` and
  `typecheck`. When geometry, focus order or focusability is the subject,
  run the single browser spec that covers it; when the change is
  user-visible (copy, layout, assembly, a default), run the single end-to-end
  spec that covers it.
- **Backend only** (`pkg/`, `starters/demo/server/`): run
  `go -C <module> test ./<package>/...` for the touched packages, plus
  lint and format of those packages. When the change reaches a backend
  `compose.yaml` provides, run the touched package's `integration`-tagged
  tests against it.
- **Contract change** (API schema, generated client): regenerate the
  artifacts and run the targeted tests of both sides, per the first item
  under "Before asking for review" below.
- **Docs, workflows, deployment files, the Makefile**: `make repo-check`
  and `make tools-test`. When the change touches a document, render every
  diagram in it.

`make build` also vets every module for each platform in `CROSS_PLATFORMS`
(default `windows/amd64 darwin/arm64`), so files and tests constrained away
from the Linux runner are still type-checked.

`GATE_TIME_SCALE` (a Make variable, read from the same-named environment
variable, default 1) multiplies the frontend suites' wait limits: Vitest's
test and hook budget, the browser tier's session connect timeout and the
test iframe's readiness timeout, Testing Library's async budget, and
`vi.waitFor` through the shared `waitForCondition` helper. `vi.waitUntil`
has no budget the setup reaches and is not wrapped: the workspace guard
rejects every member access to `vi.waitFor` or `vi.waitUntil` in a test
source — a call, a destructured alias, an argument, a property value, an
arrow's return or a reference kept uncalled — and every `vi.waitFor` goes
through `waitForCondition`. Testing Library's `waitFor` and `findBy*` queries wait
under the async budget instead, without going through the helper. A
normal run leaves it at 1; a run that shares the machine with other heavy
work raises it. It must be a
finite number of at least 1 — a typo, a non-number or a value that would
lower the limits fails the run rather than falling back to 1. No limit is
derived from the machine's load or core count. The Playwright end-to-end
tier and the Go test tiers read the same variable for their own wait
budgets. A Go case whose bound tells a right implementation from a wrong one
by elapsed time states the wrong implementation's time to
`coretest.DeclaredAgainst`, which fails that case explicitly, naming the
scale, the bound, the wrong implementation's time and the meeting point,
before the scale reaches that point rather than letting the case pass
silently.

A change that crosses the boundary is two changes: run each side's targeted
tests.

**The fold is checked.** `tools/check_fixup_commits.py`, which `make repo-check` and therefore `make check` run, fails while a `fixup!`, `squash!` or `amend!` commit sits between `origin/main` and HEAD. A draft pull request runs no check, so a branch may carry fixups until it is marked ready.

**The gate's CPU budget is `GATE_JOBS`**, defaulted by the Makefile. Every
tool a gate leg calls that takes a width setting is told that width
explicitly — go build, go test and go vet (`-p` and `GOMAXPROCS`; tests also
`-parallel`), go mod tidy, `golangci-lint fmt` and actionlint (`GOMAXPROCS`),
golangci-lint run (`--concurrency`), vitest (`--maxWorkers`), Playwright
(`--workers`), pnpm -r (`--workspace-concurrency`), pnpm install
(`--workspace-concurrency` and `--child-concurrency`) and ESLint
(`--concurrency`) — so none of them probes the host's core count, which is
wrong inside a container because the process sees the node's cores rather than
the share it was given. The gate scripts in `tools/` run under the same
`GOMAXPROCS` and a `GOFLAGS` carrying `-p`, and hand both to the go commands
they start. Four carry no width this repository can set and run at whatever
their runtime decides: tsc, the rolldown thread pool behind `vite build`, the
shellcheck processes actionlint starts (one per CPU it sees), and the threads
pnpm install links packages with.
Set it to the CPU share this run may use. The default is 4, so a local caller
with a larger share passes it explicitly, as in `make check GATE_JOBS=16`; on
a rerun Go's test cache already replays the packages whose inputs did not
change, so the gain there is smaller than on a cold run. A leg that nests two
of those widths keeps the product within the budget, not just each factor.
The lint leg is one: pnpm -r runs `GATE_JOBS` packages at once and each ESLint
process lints on one thread (`--concurrency=off`). pnpm install installs the
workspace in one pass under its shared lockfile, so `--child-concurrency` caps
the lifecycle scripts of the whole install at `GATE_JOBS`, and
`--workspace-concurrency=1` takes no effect there and only keeps that width
from being left to a default. The frontend unit tests nest no width: one
vitest process runs every workspace member's suite as a project of
`web/vitest.unit.config.ts`, so its `--maxWorkers` is the budget, and
`web-a11y` and `web-browser` likewise start a single vitest process each.
`make -j N check` multiplies it: up to N segments run at once, each able to use
`GATE_JOBS` cores, so a caller running segments in parallel divides its budget
between the two.

**Frontend caches are restored in CI; only a manual `main` dispatch saves
them.** `WEB_CACHE` (a Make variable, read from the same-named environment
variable) is `off` when `CI` is set to anything but `false` and `on`
otherwise; any other value fails the leg, and `WEB_CACHE=off` gives a cold
run. When it is `on`, `web-check-static` runs ESLint with a content-hashed
cache in the repository root's `.cache/eslint/` directory (ESLint names one
`.cache_<hash>` file per member working directory) and tsc with
`--incremental`, which writes a `tsconfig*.tsbuildinfo` beside each config.
The local ESLint plugin's `meta.version` hashes the rule sources and
`web/pnpm-lock.yaml`, so a rule or dependency change invalidates the lint
cache; the per-file cache stays sound only while no lint rule reads type
information or another file. The `web-static-build` job restores the ESLint
and typecheck caches under keys hashing the lockfile, tsconfigs, ESLint
config, rules, scripts and `.mise.toml`, and `e2e` restores and saves the
`typecheck:e2e` and demo build buildinfo under the same rule; in both
workflows only a `workflow_dispatch` on `main` deletes the old key prefix
and saves the refreshed cache, while pull-request, merge-group, scheduled
and off-main runs restore only.

**The browser tier can run off the host's network.** `WEB_BROWSER_NETNS` (a
Make variable, read from the same-named environment variable) is `off` by
default and `on` to run each `web-browser` command in a loopback-only
network namespace through `tools/web_browser_netns.sh`, which keeps host
interface churn from aborting Chromium with `ERR_NETWORK_CHANGED`; any other
value fails the leg. The choice is the caller's: the Makefile neither
detects the host nor falls back to a plain run, and the wrapper exits
non-zero with the reason when `bwrap` is missing or the namespace cannot be
created. The train on this host sets `WEB_BROWSER_NETNS=on` for
`make web-browser`; that is the engineer's process, not a gate default.

**The test reporter is pinned, not selected by the runner**, so a warning a
passing case prints is in the log whichever way the gate was started. Under
GitHub Actions the pinned `default` is followed by the `github-actions`
reporter, which adds failure annotations and no test output of its own;
Vitest appends that reporter itself only when no reporter is configured, so
the shared preset appends it explicitly.

**Gate stages.** Every round, a fix round included, re-runs only the touched
packages' tests and the generated-artifact checks below. What a change sends
for review carries those targeted runs, not a whole-side run. Once review
approves a change, the folded head lands through the merge train with no
local whole-side gate: the train's required checks are the whole-side run,
and the heavy targets (`make test-integration`, `make web-browser`,
`make e2e`) run in their own workflows. A developer host runs at most the
single spec or the package's `integration`-tagged tests a change needs.

**Before asking for review**, also check:
- A change to an OpenAPI declaration or fragment regenerates all three
  artifacts in the same commit (`make api-docs`, then
  `pnpm -C web run api:gen` for the platform client and
  `pnpm -C web --filter demo-web run api:gen` for the demo host) and runs the
  demo server's `TestCommittedMergedDocument`, which compares the merged
  contract byte for byte.

`starters/demo` carries a Makefile of its own. That one is the copyable
skeleton's entry point — what a tree lifted out of this repository runs —
and not a second entry point here: the root `make check` covers that module
through `go.work` like every other.

## Where things are

| Path | What it is |
|---|---|
| `go.work` | The module roster. Adding a module here registers it everywhere. |
| `pkg/` | The implementation: one Go module. Each top-level directory under it is a capability directory, and each carries its own `AGENTS.md`. The shared units and their test fixtures live under `pkg/internal/`, each shared unit with an `AGENTS.md` of its own. |
| `starters/` | Runnable, copyable product skeletons that assemble the modules into a running program; `starters/demo` is the starting point. |
| `web/` | The frontend package library: the platform's deliverable npm packages, a pnpm workspace of its own. |
| `docs/design` | What the architecture is: the whole picture in `architecture.md`, one document per module under `modules/`. Chinese, per the language rule. |
| `docs/prd` | What the product must do: one document per capability under `features/`, one per business process under `journeys/`. Chinese. |
| `docs/adr` | Why it is that way: one decision per file, alternatives included. Chinese. |
| `docs/glossary.md`, `docs/references.md` | The shared vocabulary and the register of external sources; a `REF-<slug>` cited in any document names an entry of the latter. Chinese. |
| `<module>/AGENTS.md` | A module's own contract: its boundaries and how to run it. |
| `tools/` | Repository self-checks. `tools/README.md` says what each one does. |
| `Makefile`, `.mise.toml`, `.golangci.yml`, `.github/` | The engineering machinery: entry points, toolchain pins, lint configuration, CI workflows with their toolchain action, dependency updates. |
| `compose.yaml` | The external backends the `integration`-tagged cases run against: PostgreSQL, Redis, NATS and memcached. The tests connect to it; it is the only thing that starts it. |
| `.claude/skills/` | How the work is done: `frontend-coding-standards` for `web/`, and `browser-review` before opening a headed browser against the demo (every command carries `-s=speed-review`, and `open` carries the fixed profile). |
| `docs/site/` | Documentation generated for the earlier implementation. No gate builds or validates its content, though the repository-wide hygiene gates still traverse the tree. |

**`docs/site/` is legacy and out of scope by default.** It was generated from the implementation this repository superseded and describes an assembly API this repository no longer has, so it is not a second opinion on anything `docs/design` settles. Do not extend the language rule, the boundaries below, or `docs/design`/`docs/adr` authority to it, and do not read it for ordinary work here.

## Boundaries

- **New code goes under `pkg/`; a frontend package goes under
  `web/packages/`; a program that assembles modules goes under
  `starters/`.** The `pkg` module owns its `go.mod`; each capability
  directory owns its `AGENTS.md` and its tests, and each shared unit under
  `pkg/internal/` owns its `AGENTS.md`.
- **Read the design before changing a public signature.** The design
  document is where a shape is decided; code that contradicts it is the
  thing to fix, in one direction or the other, before the change lands.
- **A module's own `AGENTS.md` carries boundaries this file does not.**
  Read it before editing inside that module.
