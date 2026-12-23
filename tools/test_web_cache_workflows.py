#!/usr/bin/env python3
"""Cases for the frontend cache wiring in ci.yml, e2e.yml, the Makefile and demo-web."""

from __future__ import annotations

import json
import pathlib
import re
import unittest
from collections.abc import Callable
from dataclasses import dataclass

import tools_test_support as support

ROOT = pathlib.Path(__file__).resolve().parent.parent
CI = ROOT / ".github" / "workflows" / "ci.yml"
E2E = ROOT / ".github" / "workflows" / "e2e.yml"
MAKEFILE = ROOT / "Makefile"
DEMO_PACKAGE = ROOT / "starters" / "demo" / "web" / "package.json"

CACHE_PIN = "55cc8345863c7cc4c66a329aec7e433d2d1c52a9"
RESTORE_ACTION = f"actions/cache/restore@{CACHE_PIN}"
SAVE_ACTION = f"actions/cache/save@{CACHE_PIN}"

ESLINT_PREFIX = "web-eslint"
TYPECHECK_PREFIX = "web-typecheck"
E2E_TSC_PREFIX = "web-e2e-tsc"

ESLINT_HASH_INPUTS = (
    "web/pnpm-lock.yaml",
    "web/pnpm-workspace.yaml",
    "web/package.json",
    "web/packages/*/package.json",
    "web/test-utils/package.json",
    "starters/demo/web/package.json",
    "web/eslint.config.mjs",
    "starters/demo/web/eslint.config.mjs",
    "web/eslint-rules/**",
    "web/scripts/eslint-cache-version.mjs",
    ".mise.toml",
)
TYPECHECK_HASH_INPUTS = (
    "web/pnpm-lock.yaml",
    "web/pnpm-workspace.yaml",
    "web/package.json",
    "web/packages/*/package.json",
    "web/test-utils/package.json",
    "starters/demo/web/package.json",
    "web/tsconfig.base.json",
    "web/packages/*/tsconfig*.json",
    "web/test-utils/tsconfig.json",
    "starters/demo/web/tsconfig.json",
    "web/scripts/typecheck-each.mjs",
    ".mise.toml",
)
E2E_TSC_HASH_INPUTS = (
    "web/pnpm-lock.yaml",
    "web/pnpm-workspace.yaml",
    "web/package.json",
    "starters/demo/web/package.json",
    "web/tsconfig.base.json",
    "starters/demo/web/tsconfig.json",
    "starters/demo/web/e2e/tsconfig.json",
    ".mise.toml",
)

ESLINT_PATHS = (".cache/eslint/",)
TYPECHECK_PATHS = (
    "web/packages/*/tsconfig*.tsbuildinfo",
    "web/test-utils/tsconfig.tsbuildinfo",
    "starters/demo/web/tsconfig.tsbuildinfo",
)
E2E_TSC_PATHS = (
    "starters/demo/web/e2e/tsconfig.tsbuildinfo",
    "starters/demo/web/tsconfig.tsbuildinfo",
)

EXPECTED_CI_JOBS = (
    ("static", 60),
    ("go-test", 90),
    ("go-race-pkg-1", 120),
    ("go-race-pkg-2", 120),
    ("go-race-demo", 150),
    ("web-static-build", 60),
    ("web-test", 60),
)
EXPECTED_E2E_JOBS = (("e2e", 90),)
RACE_PKG_COMMAND = (
    f"make test-race MODULES=./pkg PACKAGES='{support.PACKAGES_PLACEHOLDER}'"
)
EXPECTED_CI_GATE_COMMANDS = {
    "static": "make lint tidy-check repo-check tools-test vet-web-bundle vet-integration",
    "go-test": "make build test",
    "go-race-pkg-1": RACE_PKG_COMMAND,
    "go-race-pkg-2": RACE_PKG_COMMAND,
    "go-race-demo": "make test-race MODULES=./starters/demo/server",
    "web-static-build": "make web-check-static web-check-build",
    "web-test": "make web-check-test",
}
EXPECTED_ACTIONS_WRITE = {
    ("ci.yml", "go-test"),
    ("ci.yml", "go-race-pkg-1"),
    ("ci.yml", "go-race-pkg-2"),
    ("ci.yml", "go-race-demo"),
    ("ci.yml", "web-static-build"),
    ("e2e.yml", "e2e"),
}
EXPECTED_MAKEFILE_LINT_ARGS = (
    "WEB_CACHE_LINT_ARGS := $(if $(filter on,$(WEB_CACHE)),"
    "--cache --cache-strategy content --cache-location $(REPO_ROOT)/.cache/eslint/)"
)
EXPECTED_MAKEFILE_TYPECHECK_ARGS = (
    "WEB_CACHE_TYPECHECK_ARGS := $(if $(filter on,$(WEB_CACHE)),--incremental)"
)

MAKE_COMMAND_RE = re.compile(r"(?<![\w./-])make\s+")
JOB_HEADER_RE = re.compile(r"^  ([A-Za-z0-9_-]+):\s*$")
STEP_START_RE = re.compile(r"^      - (?:name|uses|run):")


def cache_key(prefix: str, inputs: tuple[str, ...]) -> str:
    """The content-hash cache key for one cache prefix and its hash inputs."""
    quoted = ", ".join(f"'{item}'" for item in inputs)
    return f"{prefix}-${{{{ runner.os }}}}-${{{{ hashFiles({quoted}) }}}}"


@dataclass(frozen=True)
class CacheSpec:
    label: str
    restore_name: str
    restore_id: str
    delete_name: str
    save_name: str
    prefix: str
    paths: tuple[str, ...]
    hash_inputs: tuple[str, ...]

    @property
    def key(self) -> str:
        return cache_key(self.prefix, self.hash_inputs)

    @property
    def save_condition(self) -> str:
        return (
            "success() && github.event_name == 'workflow_dispatch' && "
            "github.ref == 'refs/heads/main' && "
            f"steps.{self.restore_id}.outcome == 'success'"
        )

    @property
    def prune_command(self) -> str:
        prefix = f"{self.prefix}-${{CACHE_OS}}-"
        return f'python tools/prune_github_caches.py --prefix "{prefix}"'


ESLINT_SPEC = CacheSpec(
    label="ESLint",
    restore_name="Restore the ESLint cache",
    restore_id="eslint-cache-restore",
    delete_name="Delete the superseded ESLint cache entries",
    save_name="Save the ESLint cache",
    prefix=ESLINT_PREFIX,
    paths=ESLINT_PATHS,
    hash_inputs=ESLINT_HASH_INPUTS,
)
TYPECHECK_SPEC = CacheSpec(
    label="typecheck",
    restore_name="Restore the typecheck cache",
    restore_id="typecheck-cache-restore",
    delete_name="Delete the superseded typecheck cache entries",
    save_name="Save the typecheck cache",
    prefix=TYPECHECK_PREFIX,
    paths=TYPECHECK_PATHS,
    hash_inputs=TYPECHECK_HASH_INPUTS,
)
E2E_TSC_SPEC = CacheSpec(
    label="TypeScript",
    restore_name="Restore the TypeScript incremental cache",
    restore_id="e2e-tsc-cache-restore",
    delete_name="Delete the superseded TypeScript cache entries",
    save_name="Save the TypeScript incremental cache",
    prefix=E2E_TSC_PREFIX,
    paths=E2E_TSC_PATHS,
    hash_inputs=E2E_TSC_HASH_INPUTS,
)


def job_sections(text: str) -> list[tuple[str, int, int]]:
    """Each job's name and body line range, its header line excluded."""
    lines = text.splitlines()
    jobs_line = next(index for index, line in enumerate(lines) if line.rstrip() == "jobs:")
    headers = [
        (index, match.group(1))
        for index, line in enumerate(lines)
        if index > jobs_line and (match := JOB_HEADER_RE.match(line))
    ]
    sections = []
    for position, (index, name) in enumerate(headers):
        end = headers[position + 1][0] if position + 1 < len(headers) else len(lines)
        sections.append((name, index + 1, end))
    return sections


def step_spans(section: list[str]) -> list[tuple[int, int]]:
    """The line span of every step in a job section, a step's own keys included."""
    starts = [index for index, line in enumerate(section) if STEP_START_RE.match(line)]
    return [
        (first, starts[position + 1] if position + 1 < len(starts) else len(section))
        for position, first in enumerate(starts)
    ]


def normalized_step_block(block_lines: list[str]) -> str:
    """A step block with its dash line indented like the other step keys."""
    lines = list(block_lines)
    if lines and lines[0].startswith("      - "):
        lines[0] = "        " + lines[0][8:]
    return "\n".join(lines)


def attribute(block: str, name: str) -> str | None:
    """A step-level key's value, ignoring keys nested in `with:` or `env:`."""
    match = re.search(rf"(?m)^        {re.escape(name)}:\s*(.*)$", block)
    if match is None:
        return None
    return match.group(1).strip()


def step_mapping(block: str, section: str) -> dict[str, list[str]]:
    """The keys of a step's `with:` or `env:` block, block scalars as line lists."""
    lines = block.splitlines()
    start = next((index for index, line in enumerate(lines) if line.strip() == f"{section}:"), None)
    if start is None:
        return {}
    base = len(lines[start]) - len(lines[start].lstrip())
    result: dict[str, list[str]] = {}
    key_indent: int | None = None
    index = start + 1
    while index < len(lines):
        line = lines[index]
        if not line.strip() or line.lstrip().startswith("#"):
            index += 1
            continue
        indent = len(line) - len(line.lstrip())
        if indent <= base:
            break
        if key_indent is None:
            key_indent = indent
        if indent < key_indent:
            break
        if indent > key_indent:
            index += 1
            continue
        match = re.match(r"^\s*([A-Za-z0-9_-]+):\s*(.*)$", line)
        if match is None:
            index += 1
            continue
        name, value = match.group(1), match.group(2).strip()
        if value in ("|", ">", "|-", ">-"):
            body = []
            index += 1
            while index < len(lines):
                following = lines[index]
                if following.strip() and (
                    len(following) - len(following.lstrip())
                ) <= key_indent:
                    break
                if following.strip():
                    body.append(following.strip())
                index += 1
            result[name] = body
            continue
        result[name] = [value.strip("\"'")] if value else []
        index += 1
    return result


def step_run(block: str) -> str:
    """The body of a step's `run:`, inline or block scalar."""
    lines = block.splitlines()
    for index, line in enumerate(lines):
        match = re.match(r"^        run:\s*(.*)$", line)
        if match is None:
            continue
        value = match.group(1).strip()
        if value in ("|", ">", "|-", ">-"):
            body = []
            for following in lines[index + 1 :]:
                if following.strip() and (
                    len(following) - len(following.lstrip())
                ) <= 8:
                    break
                body.append(following.strip())
            return "\n".join(body)
        return value
    return ""


@dataclass
class Step:
    name: str
    id: str
    uses: str
    uses_line: str
    if_value: str
    continue_on_error: str | None
    env: dict[str, list[str]]
    with_: dict[str, list[str]]
    run: str
    raw: str


def parse_step(block_lines: list[str]) -> Step:
    raw = "\n".join(block_lines)
    block = normalized_step_block(block_lines)
    uses_line = attribute(block, "uses") or ""
    uses = uses_line.split()[0].strip("\"'") if uses_line else ""
    return Step(
        name=(attribute(block, "name") or "").strip("\"'"),
        id=attribute(block, "id") or "",
        uses=uses,
        uses_line=uses_line,
        if_value=attribute(block, "if") or "",
        continue_on_error=attribute(block, "continue-on-error"),
        env=step_mapping(block, "env"),
        with_=step_mapping(block, "with"),
        run=step_run(block),
        raw=raw,
    )


@dataclass
class Job:
    name: str
    timeout: int | None
    permissions: dict[str, str] | str | None
    steps: list[Step]


@dataclass
class Workflow:
    permissions: dict[str, str]
    env: dict[str, str]
    jobs: dict[str, Job]
    job_order: list[str]


def top_permissions(text: str) -> dict[str, str]:
    lines = text.splitlines()
    start = next((index for index, line in enumerate(lines) if line.rstrip() == "permissions:"), None)
    if start is None:
        return {}
    perms: dict[str, str] = {}
    for line in lines[start + 1 :]:
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        if not line.startswith(" "):
            break
        match = re.match(r"^  ([A-Za-z0-9_-]+):\s*(.*)$", line)
        if match:
            perms[match.group(1)] = match.group(2).split("#", 1)[0].strip().strip("\"'")
    return perms


def workflow_env(text: str) -> dict[str, str]:
    lines = text.splitlines()
    start = next((index for index, line in enumerate(lines) if line.rstrip() == "env:"), None)
    if start is None:
        return {}
    values: dict[str, str] = {}
    for line in lines[start + 1 :]:
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        if not line.startswith(" "):
            break
        match = re.match(r"^  ([A-Za-z_][A-Za-z0-9_]*):\s*(.*)$", line)
        if match:
            values[match.group(1)] = match.group(2).split("#", 1)[0].strip().strip("\"'")
    return values


def job_timeout(section: list[str]) -> int | None:
    for line in section:
        match = re.match(r"^    timeout-minutes:\s*(\d+)\s*$", line)
        if match:
            return int(match.group(1))
    return None


def job_permissions(section: list[str]) -> dict[str, str] | str | None:
    for index, line in enumerate(section):
        match = re.match(r"^    permissions:\s*(.*)$", line)
        if match is None:
            continue
        inline = match.group(1).split("#", 1)[0].strip().strip("\"'")
        if inline:
            return inline
        perms: dict[str, str] = {}
        for following in section[index + 1 :]:
            if not following.strip() or following.lstrip().startswith("#"):
                continue
            if not following.startswith("      "):
                break
            entry = re.match(r"^      ([A-Za-z0-9_-]+):\s*(.*)$", following)
            if entry:
                perms[entry.group(1)] = entry.group(2).split("#", 1)[0].strip().strip("\"'")
        return perms
    return None


def parse_workflow(text: str) -> Workflow:
    lines = text.splitlines()
    jobs: dict[str, Job] = {}
    order: list[str] = []
    for name, start, end in job_sections(text):
        section = lines[start:end]
        steps = [
            parse_step(section[first:stop]) for first, stop in step_spans(section)
        ]
        jobs[name] = Job(
            name=name,
            timeout=job_timeout(section),
            permissions=job_permissions(section),
            steps=steps,
        )
        order.append(name)
    return Workflow(
        permissions=top_permissions(text),
        env=workflow_env(text),
        jobs=jobs,
        job_order=order,
    )


def values_of(step: Step, section: str, key: str) -> tuple[str, ...]:
    source = step.with_ if section == "with" else step.env
    return tuple(source.get(key, []))


def check_action(problems: list[str], where: str, step: Step, expected: str) -> None:
    if step.uses != expected:
        problems.append(
            f"{where}: uses {step.uses!r}, not the pinned action {expected!r}"
        )
    elif "# v6.1.0" not in step.uses_line:
        problems.append(f"{where}: the pinned action line does not record # v6.1.0")


def check_paths(problems: list[str], where: str, step: Step, spec: CacheSpec) -> None:
    paths = values_of(step, "with", "path")
    if paths != spec.paths:
        problems.append(
            f"{where}: path is {list(paths)}, not {list(spec.paths)}"
        )
    for path in paths:
        if "node_modules" in path:
            problems.append(f"{where}: cache path {path!r} is inside node_modules")


def check_key(problems: list[str], where: str, spec: CacheSpec, actual: str) -> None:
    expected = spec.key
    if actual != expected:
        problems.append(f"{where}: cache key is {actual!r}, not {expected!r}")
        match = re.search(r"hashFiles\((.*)\)", actual)
        if match:
            present = re.findall(r"'([^']*)'", match.group(1))
            for item in spec.hash_inputs:
                if item not in present:
                    problems.append(
                        f"{where}: cache key omits hashFiles input {item!r}"
                    )
    if "github.sha" in actual:
        problems.append(f"{where}: cache key names github.sha")


def find_step(
    problems: list[str],
    label: str,
    job: str,
    steps: list[Step],
    name: str,
) -> int | None:
    matches = [index for index, step in enumerate(steps) if step.name == name]
    if len(matches) != 1:
        problems.append(
            f"{label} {job}: {len(matches)} steps named {name!r}, not one"
        )
        return None
    return matches[0]


def check_restore(
    problems: list[str],
    label: str,
    job: str,
    steps: list[Step],
    spec: CacheSpec,
) -> int | None:
    matches = [
        (index, step)
        for index, step in enumerate(steps)
        if step.name == spec.restore_name
    ]
    if len(matches) != 1:
        problems.append(
            f"{label} {job}: {len(matches)} steps named {spec.restore_name!r}, not one"
        )
        return None
    index, step = matches[0]
    where = f"{label} {job} {spec.restore_name!r}"
    if step.id != spec.restore_id:
        problems.append(f"{where}: id is {step.id!r}, not {spec.restore_id!r}")
    if step.if_value:
        problems.append(
            f"{where}: restore step sets if: {step.if_value!r}, but frontend cache "
            "restores must run unconditionally on pull_request and merge_group"
        )
    if step.continue_on_error is not None:
        problems.append(
            f"{where}: restore step sets continue-on-error: {step.continue_on_error}"
        )
    check_action(problems, where, step, RESTORE_ACTION)
    check_paths(problems, where, step, spec)
    check_key(problems, where, spec, (step.with_.get("key") or [""])[0])
    if "restore-keys" in step.with_:
        problems.append(
            f"{where}: sets restore-keys, so a miss can restore another configuration"
        )
    return index


def check_delete_and_save(
    problems: list[str],
    label: str,
    job: str,
    steps: list[Step],
    spec: CacheSpec,
) -> tuple[int | None, int | None]:
    deletes = [
        (index, step) for index, step in enumerate(steps) if step.name == spec.delete_name
    ]
    saves = [
        (index, step) for index, step in enumerate(steps) if step.name == spec.save_name
    ]
    if len(deletes) != 1:
        problems.append(
            f"{label} {job}: {len(deletes)} steps named {spec.delete_name!r}, not one"
        )
    if len(saves) != 1:
        problems.append(
            f"{label} {job}: {len(saves)} steps named {spec.save_name!r}, not one"
        )
    if len(deletes) != 1 or len(saves) != 1:
        return None, None
    delete_index, delete_step = deletes[0]
    save_index, save_step = saves[0]
    if save_index != delete_index + 1:
        problems.append(
            f"{label} {job}: {spec.save_name!r} does not immediately follow "
            f"{spec.delete_name!r}"
        )
    expected_if = spec.save_condition
    for kind, step in (("delete", delete_step), ("save", save_step)):
        where = f"{label} {job} {step.name!r}"
        if step.if_value != expected_if:
            problems.append(
                f"{where}: {spec.label} {kind} if: is {step.if_value!r}, not {expected_if!r}"
            )
        if "always()" in step.if_value:
            problems.append(f"{where}: if: uses always()")
        if step.continue_on_error is not None:
            problems.append(
                f"{where}: sets continue-on-error: {step.continue_on_error}"
            )
    if save_step.if_value != delete_step.if_value:
        problems.append(
            f"{label} {job}: {spec.label} save if: differs from its delete step's if:"
        )
    delete_where = f"{label} {job} {spec.delete_name!r}"
    if " ".join(delete_step.run.split()) != spec.prune_command:
        problems.append(
            f"{delete_where}: run script is {delete_step.run.strip()!r}, "
            f"not {spec.prune_command!r}"
        )
    if "${{" in delete_step.run:
        problems.append(f"{delete_where}: expands a workflow expression in its run script")
    if values_of(delete_step, "env", "GITHUB_TOKEN") != ("${{ github.token }}",):
        problems.append(f"{delete_where}: does not set GITHUB_TOKEN from github.token")
    if values_of(delete_step, "env", "CACHE_OS") != ("${{ runner.os }}",):
        problems.append(f"{delete_where}: does not set CACHE_OS from runner.os")
    save_where = f"{label} {job} {spec.save_name!r}"
    check_action(problems, save_where, save_step, SAVE_ACTION)
    check_paths(problems, save_where, save_step, spec)
    check_key(problems, save_where, spec, (save_step.with_.get("key") or [""])[0])
    if "restore-keys" in save_step.with_:
        problems.append(f"{save_where}: sets restore-keys")
    return delete_index, save_index


def check_workflow_policy(
    problems: list[str],
    label: str,
    workflow: Workflow,
    expected_jobs: tuple[tuple[str, int], ...],
    expected_commands: dict[str, str],
) -> None:
    expected_names = [name for name, _ in expected_jobs]
    if workflow.job_order != expected_names:
        problems.append(
            f"{label}: jobs are {workflow.job_order}, not {expected_names}"
        )
    for name, expected_timeout in expected_jobs:
        job = workflow.jobs.get(name)
        if job is None:
            continue
        if job.timeout != expected_timeout:
            problems.append(
                f"{label} {name}: timeout-minutes is {job.timeout}, not {expected_timeout}"
            )
    if workflow.env.get("GATE_JOBS") != "4":
        problems.append(
            f"{label}: GATE_JOBS is {workflow.env.get('GATE_JOBS')!r}, not '4'"
        )
    if label == "ci.yml" and workflow.env.get("GOFLAGS") != "-count=1":
        problems.append(
            f"{label}: GOFLAGS is {workflow.env.get('GOFLAGS')!r}, not '-count=1'"
        )
    for name in expected_names:
        job = workflow.jobs.get(name)
        if job is None or name not in expected_commands:
            continue
        raw_actual = [
            " ".join(step.run.split())
            for step in job.steps
            if MAKE_COMMAND_RE.search(step.run)
        ]
        actual = [support.mask_packages_list(command) for command in raw_actual]
        expected = [support.mask_packages_list(expected_commands[name])]
        if actual != expected:
            problems.append(
                f"{label} {name}: make invocations are {raw_actual}, "
                f"not {[expected_commands[name]]}"
            )


def check_ci_frontend(problems: list[str], workflow: Workflow) -> None:
    label, job_name = "ci.yml", "web-static-build"
    job = workflow.jobs.get(job_name)
    if job is None:
        problems.append(f"{label}: job {job_name} is missing")
        return
    steps = job.steps
    pnpm_index = find_step(
        problems, label, job_name, steps, "Restore and save the pnpm store"
    )
    gate_index = find_step(
        problems, label, job_name, steps, "Run the frontend static checks and build"
    )
    if gate_index is not None:
        gate = steps[gate_index]
        if values_of(gate, "env", "WEB_CACHE") != ("on",):
            problems.append(
                f"{label} {job_name}: the frontend static step sets WEB_CACHE to "
                f"{gate.env.get('WEB_CACHE')!r}, not 'on'"
            )
        if " ".join(gate.run.split()) != "make web-check-static web-check-build":
            problems.append(
                f"{label} {job_name}: the frontend static step runs {gate.run!r}, "
                "not 'make web-check-static web-check-build'"
            )
        if gate.if_value:
            problems.append(
                f"{label} {job_name}: the frontend static step has if: {gate.if_value!r}"
            )
        if gate.continue_on_error is not None:
            problems.append(
                f"{label} {job_name}: the frontend static step can fail without failing the run"
            )
    eslint_restore = check_restore(problems, label, job_name, steps, ESLINT_SPEC)
    typecheck_restore = check_restore(
        problems, label, job_name, steps, TYPECHECK_SPEC
    )
    eslint_delete, eslint_save = check_delete_and_save(
        problems, label, job_name, steps, ESLINT_SPEC
    )
    typecheck_delete, typecheck_save = check_delete_and_save(
        problems, label, job_name, steps, TYPECHECK_SPEC
    )
    if pnpm_index is not None:
        for name, index in (
            ("ESLint restore", eslint_restore),
            ("typecheck restore", typecheck_restore),
        ):
            if index is not None and index <= pnpm_index:
                problems.append(
                    f"{label} {job_name}: the {name} does not follow the pnpm store restore"
                )
    if (
        eslint_restore is not None
        and typecheck_restore is not None
        and eslint_restore >= typecheck_restore
    ):
        problems.append(
            f"{label} {job_name}: the ESLint restore does not precede the typecheck restore"
        )
    if gate_index is not None:
        for name, index in (
            ("ESLint restore", eslint_restore),
            ("typecheck restore", typecheck_restore),
        ):
            if index is not None and index >= gate_index:
                problems.append(
                    f"{label} {job_name}: the {name} does not precede the frontend static step"
                )
        for name, index in (
            ("ESLint delete", eslint_delete),
            ("ESLint save", eslint_save),
            ("typecheck delete", typecheck_delete),
            ("typecheck save", typecheck_save),
        ):
            if index is not None and index <= gate_index:
                problems.append(
                    f"{label} {job_name}: the {name} does not follow the frontend static step"
                )
    if None not in (
        eslint_delete,
        eslint_save,
        typecheck_delete,
        typecheck_save,
    ) and not (
        eslint_delete < eslint_save < typecheck_delete < typecheck_save
    ):
        problems.append(
            f"{label} {job_name}: the delete/save pairs are not ESLint delete, ESLint save, "
            "typecheck delete, typecheck save"
        )


def check_e2e_frontend(problems: list[str], workflow: Workflow) -> None:
    label, job_name = "e2e.yml", "e2e"
    job = workflow.jobs.get(job_name)
    if job is None:
        problems.append(f"{label}: job {job_name} is missing")
        return
    steps = job.steps
    restore_index = check_restore(problems, label, job_name, steps, E2E_TSC_SPEC)
    delete_index, save_index = check_delete_and_save(
        problems, label, job_name, steps, E2E_TSC_SPEC
    )
    checkout_index = find_step(
        problems, label, job_name, steps, "Check out the repository"
    )
    setup_index = find_step(
        problems,
        label,
        job_name,
        steps,
        "Set up the toolchain, the frontend dependencies, Chromium and WebKit",
    )
    run_index = find_step(
        problems, label, job_name, steps, "Run the end-to-end journeys"
    )
    upload_index = find_step(
        problems, label, job_name, steps, "Upload the run's report and per-test output"
    )
    if setup_index is not None:
        setup = steps[setup_index]
        if setup.uses != "./.github/actions/setup":
            problems.append(
                f"{label} {job_name}: the setup step uses {setup.uses!r}, "
                "not ./.github/actions/setup"
            )
        if values_of(setup, "with", "playwright") != ("true",):
            problems.append(
                f"{label} {job_name}: the setup step sets playwright to "
                f"{setup.with_.get('playwright')!r}, not 'true'"
            )
        if "browsers" in setup.with_:
            problems.append(
                f"{label} {job_name}: the setup step overrides browsers: "
                f"{setup.with_.get('browsers')!r}"
            )
    if run_index is not None:
        run_step = steps[run_index]
        if " ".join(run_step.run.split()) != "make e2e":
            problems.append(
                f"{label} {job_name}: the end-to-end run step runs {run_step.run!r}, "
                "not 'make e2e'"
            )
        if run_step.if_value:
            problems.append(
                f"{label} {job_name}: the end-to-end run step has if: {run_step.if_value!r}"
            )
        if run_step.continue_on_error is not None:
            problems.append(
                f"{label} {job_name}: the end-to-end run step can fail without failing the run"
            )
    if None not in (checkout_index, restore_index, setup_index):
        if not (checkout_index < restore_index < setup_index):
            problems.append(
                f"{label} {job_name}: the TypeScript cache restore does not sit "
                "between checkout and setup"
            )
    for name in (
        "Resolve the Go cache directories",
        "Restore the Go module cache",
        "Restore the Go build cache",
    ):
        index = find_step(problems, label, job_name, steps, name)
        if index is not None and setup_index is not None and index <= setup_index:
            problems.append(f"{label} {job_name}: {name!r} does not follow setup")
    if None not in (setup_index, run_index, delete_index, save_index, upload_index):
        if not (
            setup_index < run_index < delete_index < save_index < upload_index
        ):
            problems.append(
                f"{label} {job_name}: the TypeScript cache delete and save do not "
                "sit between the run step and the upload step"
            )


def check_global_cache_keys(
    problems: list[str], workflow: Workflow, label: str
) -> None:
    for job_name in workflow.job_order:
        for step in workflow.jobs[job_name].steps:
            for key in step.with_.get("key", []):
                if "github.sha" in key:
                    problems.append(
                        f"{label} {job_name} {step.name!r}: cache key names github.sha"
                    )


def check_permissions(
    problems: list[str], ci: Workflow, e2e: Workflow
) -> None:
    for label, workflow in (("ci.yml", ci), ("e2e.yml", e2e)):
        if workflow.permissions != {"contents": "read"}:
            problems.append(
                f"{label}: workflow permissions are {workflow.permissions}, "
                "not exactly contents: read"
            )
    actual_actions_write: set[tuple[str, str]] = set()
    for label, workflow in (("ci.yml", ci), ("e2e.yml", e2e)):
        for job_name in workflow.job_order:
            perms = workflow.jobs[job_name].permissions
            if isinstance(perms, str):
                problems.append(
                    f"{label} {job_name}: job permissions shorthand {perms!r} is not a mapping"
                )
                continue
            effective = perms or {}
            if effective.get("actions") == "write":
                actual_actions_write.add((label, job_name))
            if (label, job_name) in EXPECTED_ACTIONS_WRITE:
                if effective != {"contents": "read", "actions": "write"}:
                    problems.append(
                        f"{label} {job_name}: job permissions are {effective}, "
                        "not contents: read and actions: write"
                    )
            elif "actions" in effective:
                problems.append(
                    f"{label} {job_name}: job permissions grant {effective}, "
                    "but only cache writer jobs may have actions: write"
                )
    if actual_actions_write != EXPECTED_ACTIONS_WRITE:
        problems.append(
            f"jobs with actions: write are {sorted(actual_actions_write)}, "
            f"not {sorted(EXPECTED_ACTIONS_WRITE)}"
        )


def check_demo_scripts(problems: list[str], package_text: str) -> None:
    try:
        data = json.loads(package_text)
    except json.JSONDecodeError as error:
        problems.append(f"demo-web package.json is invalid JSON: {error}")
        return
    scripts = data.get("scripts") if isinstance(data, dict) else None
    if not isinstance(scripts, dict):
        problems.append("demo-web package.json has no scripts mapping")
        return
    expected = {
        "build": "tsc -p tsconfig.json --incremental && vite build",
        "typecheck:e2e": "tsc -p e2e/tsconfig.json --incremental",
        "typecheck": "tsc -p tsconfig.json",
    }
    for name, command in expected.items():
        actual = scripts.get(name)
        if actual != command:
            problems.append(
                f"demo-web script {name!r} is {actual!r}, not {command!r}"
            )


def check_makefile(problems: list[str], text: str) -> None:
    lines = text.splitlines()
    lint = [
        line.strip()
        for line in lines
        if line.strip().startswith("WEB_CACHE_LINT_ARGS")
    ]
    if lint != [EXPECTED_MAKEFILE_LINT_ARGS]:
        problems.append(
            f"Makefile WEB_CACHE_LINT_ARGS is {lint!r}, not {EXPECTED_MAKEFILE_LINT_ARGS!r}"
        )
    for line in lint:
        match = re.search(r"--cache-location\s+(\S+)\)", line)
        if match is None:
            continue
        location = match.group(1)
        if not location.endswith("/"):
            problems.append(
                f"Makefile ESLint cache location {location!r} lacks a trailing slash"
            )
        if "node_modules" in location:
            problems.append(
                f"Makefile ESLint cache location {location!r} is inside node_modules"
            )
    typecheck = [
        line.strip()
        for line in lines
        if line.strip().startswith("WEB_CACHE_TYPECHECK_ARGS")
    ]
    if typecheck != [EXPECTED_MAKEFILE_TYPECHECK_ARGS]:
        problems.append(
            f"Makefile WEB_CACHE_TYPECHECK_ARGS is {typecheck!r}, "
            f"not {EXPECTED_MAKEFILE_TYPECHECK_ARGS!r}"
        )


def policy_problems(
    ci_text: str, e2e_text: str, makefile_text: str, package_text: str
) -> list[str]:
    problems: list[str] = []
    ci = parse_workflow(ci_text)
    e2e = parse_workflow(e2e_text)
    check_workflow_policy(
        problems, "ci.yml", ci, EXPECTED_CI_JOBS, EXPECTED_CI_GATE_COMMANDS
    )
    check_workflow_policy(
        problems, "e2e.yml", e2e, EXPECTED_E2E_JOBS, {"e2e": "make e2e"}
    )
    check_ci_frontend(problems, ci)
    check_e2e_frontend(problems, e2e)
    check_global_cache_keys(problems, ci, "ci.yml")
    check_global_cache_keys(problems, e2e, "e2e.yml")
    check_permissions(problems, ci, e2e)
    check_demo_scripts(problems, package_text)
    check_makefile(problems, makefile_text)
    return problems


def mutate_step(
    text: str,
    job_name: str,
    step_name: str,
    mutate: Callable[[str], str | None],
) -> str:
    """Apply mutate to one named step's raw block; None deletes the step."""
    lines = text.splitlines()
    for name, start, end in job_sections(text):
        if name != job_name:
            continue
        section = lines[start:end]
        for first, stop in step_spans(section):
            block_lines = section[first:stop]
            match = re.match(r"^      - name:\s*(.+)$", block_lines[0])
            if match is None or match.group(1).strip() != step_name:
                continue
            replacement = mutate("\n".join(block_lines))
            absolute_first = start + first
            absolute_stop = start + stop
            if replacement is None:
                del lines[absolute_first:absolute_stop]
            else:
                lines[absolute_first:absolute_stop] = replacement.splitlines()
            return "\n".join(lines) + "\n"
    raise AssertionError(f"{job_name} has no step named {step_name!r}")


def mutate_job(
    text: str, job_name: str, mutate: Callable[[str], str]
) -> str:
    """Apply mutate to one job's raw section in the workflow text."""
    lines = text.splitlines()
    for name, start, end in job_sections(text):
        if name != job_name:
            continue
        block = "\n".join(lines[start:end])
        mutated = mutate(block)
        if mutated == block:
            raise AssertionError(f"mutation changed nothing in job {job_name}")
        lines[start:end] = mutated.splitlines()
        return "\n".join(lines) + "\n"
    raise AssertionError(f"workflow has no job {job_name}")


def swap_steps(
    text: str, job_name: str, first_name: str, second_name: str
) -> str:
    """Swap two named steps of a job in the raw workflow text."""
    lines = text.splitlines()
    for name, start, end in job_sections(text):
        if name != job_name:
            continue
        section = lines[start:end]
        found: dict[str, tuple[int, int]] = {}
        for first, stop in step_spans(section):
            block = "\n".join(section[first:stop])
            match = re.match(r"^      - name:\s*(.+)$", block.splitlines()[0])
            if match and match.group(1).strip() in (first_name, second_name):
                found[match.group(1).strip()] = (start + first, start + stop)
        if len(found) == 2:
            first_span, second_span = sorted(
                [found[first_name], found[second_name]]
            )
            first_lines = lines[first_span[0] : first_span[1]]
            middle = lines[first_span[1] : second_span[0]]
            second_lines = lines[second_span[0] : second_span[1]]
            lines[first_span[0] : second_span[1]] = (
                second_lines + middle + first_lines
            )
            return "\n".join(lines) + "\n"
    raise AssertionError(f"{job_name} has no steps named {first_name!r} and {second_name!r}")


class WebCacheWorkflowTests(unittest.TestCase):
    @staticmethod
    def inputs() -> tuple[str, str, str, str]:
        return (
            CI.read_text(encoding="utf-8"),
            E2E.read_text(encoding="utf-8"),
            MAKEFILE.read_text(encoding="utf-8"),
            DEMO_PACKAGE.read_text(encoding="utf-8"),
        )

    def assert_mutations_reported(
        self, mutations: dict[str, tuple[str, Callable[[str], str], str]]
    ) -> None:
        texts = {
            "ci": CI.read_text(encoding="utf-8"),
            "e2e": E2E.read_text(encoding="utf-8"),
            "makefile": MAKEFILE.read_text(encoding="utf-8"),
            "package": DEMO_PACKAGE.read_text(encoding="utf-8"),
        }
        for label, (target, mutate, fragment) in mutations.items():
            with self.subTest(label):
                mutated = dict(texts)
                mutated[target] = mutate(texts[target])
                self.assertNotEqual(
                    texts[target], mutated[target], f"{label}: the mutation changed nothing"
                )
                problems = policy_problems(
                    mutated["ci"], mutated["e2e"], mutated["makefile"], mutated["package"]
                )
                self.assertTrue(
                    problems,
                    f"{label}: the guard accepted the broken frontend cache wiring",
                )
                self.assertTrue(
                    any(fragment in problem for problem in problems),
                    f"{label}: the guard did not mention {fragment!r}:\n"
                    + "\n".join(problems),
                )

    def test_the_frontend_cache_policy_holds(self) -> None:
        """Checks the frontend cache steps, keys, paths, guards, permissions and scripts."""
        problems = policy_problems(*self.inputs())
        self.assertEqual([], problems, "\n".join(problems))

    def test_a_new_package_in_a_race_shard_passes_the_gate_command_check(self) -> None:
        """Checks each race shard's PACKAGES list may grow without failing the policy."""
        ci_text, e2e_text, makefile_text, package_text = self.inputs()
        for job in ("go-race-pkg-1", "go-race-pkg-2"):
            with self.subTest(job):
                mutated = mutate_job(
                    ci_text,
                    job,
                    lambda block: re.sub(
                        r"PACKAGES='([^']*)'",
                        lambda match: f"PACKAGES='{match.group(1)} ./extra/...'",
                        block,
                        count=1,
                    ),
                )
                problems = policy_problems(
                    mutated, e2e_text, makefile_text, package_text
                )
                self.assertEqual([], problems, "\n".join(problems))

    def test_changed_race_modules_or_cache_keys_are_still_reported(self) -> None:
        """Checks changing a race job's MODULES or a cache key is still reported."""
        ci_text, e2e_text, makefile_text, package_text = self.inputs()
        mutations = {
            "MODULES": (
                mutate_job(
                    ci_text,
                    "go-race-pkg-2",
                    lambda block: block.replace(
                        "MODULES=./pkg PACKAGES=", "MODULES=./pkg/... PACKAGES=", 1
                    ),
                ),
                "make invocations are",
            ),
            "cache key": (
                mutate_step(
                    ci_text,
                    "web-static-build",
                    ESLINT_SPEC.restore_name,
                    lambda block: block.replace(
                        ESLINT_SPEC.key, ESLINT_SPEC.key + "-changed", 1
                    ),
                ),
                "cache key is",
            ),
        }
        for label, (mutated, fragment) in mutations.items():
            with self.subTest(label):
                self.assertNotEqual(ci_text, mutated, f"{label}: the mutation changed nothing")
                problems = policy_problems(
                    mutated, e2e_text, makefile_text, package_text
                )
                self.assertTrue(
                    any(fragment in problem for problem in problems),
                    f"{label}: the guard did not report {fragment!r}:\n"
                    + "\n".join(problems),
                )

    def test_the_guard_reports_changed_keys_and_paths(self) -> None:
        """Checks the guard flags a missing hash input, a wrong pin, github.sha, restore-keys and node_modules."""
        def add_restore_keys(text: str) -> str:
            return mutate_step(
                text,
                "web-static-build",
                ESLINT_SPEC.restore_name,
                lambda block: block.replace(
                    ESLINT_SPEC.key,
                    ESLINT_SPEC.key
                    + "\n          restore-keys: |\n            web-eslint-",
                    1,
                ),
            )

        self.assert_mutations_reported(
            {
                "drop a required ESLint hash input": (
                    "ci",
                    lambda text: text.replace("'web/eslint.config.mjs', ", ""),
                    "web/eslint.config.mjs",
                ),
                "drop a required e2e hash input": (
                    "e2e",
                    lambda text: text.replace(
                        "'starters/demo/web/e2e/tsconfig.json', ", ""
                    ),
                    "starters/demo/web/e2e/tsconfig.json",
                ),
                "wrong restore action pin": (
                    "ci",
                    lambda text: text.replace(
                        RESTORE_ACTION, "actions/cache/restore@" + "0" * 40
                    ),
                    "actions/cache/restore",
                ),
                "restore-keys added to a restore": ("ci", add_restore_keys, "restore-keys"),
                "github.sha in a key": (
                    "ci",
                    lambda text: text.replace(
                        ESLINT_SPEC.key, ESLINT_SPEC.key + "-${{ github.sha }}"
                    ),
                    "github.sha",
                ),
                "node_modules in the ESLint path": (
                    "ci",
                    lambda text: text.replace(
                        "path: .cache/eslint/", "path: web/node_modules/.cache/eslint/"
                    ),
                    "node_modules",
                ),
                "drop a typecheck buildinfo path": (
                    "ci",
                    lambda text: text.replace(
                        "            web/test-utils/tsconfig.tsbuildinfo\n", ""
                    ),
                    "web/test-utils/tsconfig.tsbuildinfo",
                ),
            }
        )

    def test_the_guard_reports_changed_steps_and_conditions(self) -> None:
        """Checks the guard flags missing steps, altered or conditional restores and save-step relaxations."""
        self.assert_mutations_reported(
            {
                "ESLint restore made main-only": (
                    "ci",
                    lambda text: mutate_step(
                        text,
                        "web-static-build",
                        ESLINT_SPEC.restore_name,
                        lambda block: block.replace(
                            "        uses: ",
                            "        if: github.event_name == 'workflow_dispatch' && github.ref == 'refs/heads/main'\n        uses: ",
                            1,
                        ),
                    ),
                    "restore step sets if:",
                ),
                "e2e restore made main-only": (
                    "e2e",
                    lambda text: mutate_step(
                        text,
                        "e2e",
                        E2E_TSC_SPEC.restore_name,
                        lambda block: block.replace(
                            "        uses: ",
                            "        if: github.event_name == 'workflow_dispatch' && github.ref == 'refs/heads/main'\n        uses: ",
                            1,
                        ),
                    ),
                    "restore step sets if:",
                ),
                "typecheck restore permits continue-on-error": (
                    "ci",
                    lambda text: mutate_step(
                        text,
                        "web-static-build",
                        TYPECHECK_SPEC.restore_name,
                        lambda block: block.replace(
                            "        uses: ",
                            "        continue-on-error: true\n        uses: ",
                            1,
                        ),
                    ),
                    "restore step sets continue-on-error",
                ),
                "workflow_dispatch replaced by push": (
                    "e2e",
                    lambda text: text.replace(
                        "github.event_name == 'workflow_dispatch'",
                        "github.event_name == 'push'",
                    ),
                    "workflow_dispatch",
                ),
                "ESLint delete step removed": (
                    "ci",
                    lambda text: mutate_step(
                        text,
                        "web-static-build",
                        ESLINT_SPEC.delete_name,
                        lambda block: None,
                    ),
                    ESLINT_SPEC.delete_name,
                ),
                "e2e delete step removed": (
                    "e2e",
                    lambda text: mutate_step(
                        text,
                        "e2e",
                        E2E_TSC_SPEC.delete_name,
                        lambda block: None,
                    ),
                    E2E_TSC_SPEC.delete_name,
                ),
                "typecheck save step removed": (
                    "ci",
                    lambda text: mutate_step(
                        text,
                        "web-static-build",
                        TYPECHECK_SPEC.save_name,
                        lambda block: None,
                    ),
                    TYPECHECK_SPEC.save_name,
                ),
                "e2e restore step removed": (
                    "e2e",
                    lambda text: mutate_step(
                        text,
                        "e2e",
                        E2E_TSC_SPEC.restore_name,
                        lambda block: None,
                    ),
                    E2E_TSC_SPEC.restore_name,
                ),
                "ESLint restore id renamed": (
                    "ci",
                    lambda text: text.replace(
                        "        id: eslint-cache-restore\n",
                        "        id: eslint-restore\n",
                        1,
                    ),
                    "eslint-cache-restore",
                ),
                "save condition uses always": (
                    "ci",
                    lambda text: mutate_step(
                        text,
                        "web-static-build",
                        ESLINT_SPEC.save_name,
                        lambda block: block.replace(
                            "if: success()", "if: always()", 1
                        ),
                    ),
                    "always()",
                ),
                "save permits continue-on-error": (
                    "ci",
                    lambda text: mutate_step(
                        text,
                        "web-static-build",
                        ESLINT_SPEC.save_name,
                        lambda block: block.replace(
                            "        uses: ",
                            "        continue-on-error: true\n        uses: ",
                            1,
                        ),
                    ),
                    "continue-on-error",
                ),
            }
        )

    def test_the_guard_reports_changed_commands_and_budgets(self) -> None:
        """Checks the guard flags changed gate commands, make invocations, budgets and timeouts."""
        self.assert_mutations_reported(
            {
                "WEB_CACHE turned off": (
                    "ci",
                    lambda text: text.replace('WEB_CACHE: "on"', 'WEB_CACHE: "off"'),
                    "WEB_CACHE",
                ),
                "frontend gate command narrowed": (
                    "ci",
                    lambda text: text.replace(
                        "run: make web-check-static web-check-build",
                        "run: make web-check-static",
                    ),
                    "web-check-build",
                ),
                "GATE_JOBS changed": (
                    "ci",
                    lambda text: text.replace('GATE_JOBS: "4"', 'GATE_JOBS: "8"', 1),
                    "GATE_JOBS",
                ),
                "GOFLAGS changed": (
                    "ci",
                    lambda text: text.replace(
                        "GOFLAGS: -count=1", "GOFLAGS: -mod=readonly", 1
                    ),
                    "GOFLAGS",
                ),
                "e2e timeout changed": (
                    "e2e",
                    lambda text: text.replace(
                        "timeout-minutes: 90", "timeout-minutes: 91", 1
                    ),
                    "timeout-minutes",
                ),
                "e2e run command changed": (
                    "e2e",
                    lambda text: text.replace(
                        "run: make e2e", "run: make e2e-other", 1
                    ),
                    "make e2e",
                ),
            }
        )

    def test_the_guard_reports_changed_permissions_order_and_scripts(self) -> None:
        """Checks the guard flags frontend permission drift, step order, scripts and Makefile cache flags."""
        self.assert_mutations_reported(
            {
                "static granted actions write": (
                    "ci",
                    lambda text: text.replace(
                        "  static:\n    if:",
                        "  static:\n    permissions:\n      contents: read\n"
                        "      actions: write\n    if:",
                        1,
                    ),
                    "static",
                ),
                "e2e loses actions write": (
                    "e2e",
                    lambda text: text.replace("      actions: write\n", "", 1),
                    "actions: write",
                ),
                "e2e restore moved after setup": (
                    "e2e",
                    lambda text: swap_steps(
                        text,
                        "e2e",
                        E2E_TSC_SPEC.restore_name,
                        "Set up the toolchain, the frontend dependencies, Chromium and WebKit",
                    ),
                    "between checkout and setup",
                ),
                "e2e setup overrides browsers": (
                    "e2e",
                    lambda text: text.replace(
                        '          playwright: "true"\n',
                        '          playwright: "true"\n          browsers: "chromium"\n',
                        1,
                    ),
                    "browsers",
                ),
                "demo build drops --incremental": (
                    "package",
                    lambda text: text.replace(
                        "tsc -p tsconfig.json --incremental && vite build",
                        "tsc -p tsconfig.json && vite build",
                    ),
                    "--incremental",
                ),
                "typecheck:e2e drops --incremental": (
                    "package",
                    lambda text: text.replace(
                        '"typecheck:e2e": "tsc -p e2e/tsconfig.json --incremental"',
                        '"typecheck:e2e": "tsc -p e2e/tsconfig.json"',
                    ),
                    "typecheck:e2e",
                ),
                "Makefile cache location loses trailing slash": (
                    "makefile",
                    lambda text: text.replace(
                        "--cache-location $(REPO_ROOT)/.cache/eslint/)",
                        "--cache-location $(REPO_ROOT)/.cache/eslint)",
                    ),
                    "trailing slash",
                ),
                "Makefile cache location inside node_modules": (
                    "makefile",
                    lambda text: text.replace(
                        "$(REPO_ROOT)/.cache/eslint/", "node_modules/.cache/eslint/"
                    ),
                    "node_modules",
                ),
            }
        )


if __name__ == "__main__":
    unittest.main()
