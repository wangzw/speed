#!/usr/bin/env python3
"""Shared helpers for the tools tests: scratch git trees and gate-command masks.

The gates select their files with `git ls-files`, so a scratch tree is only a
subject once it is a git work tree. These helpers keep that setup out of the
individual suites; they are not a gate and are not named ``test_*``.

A file written but never added is still a candidate: ``--others`` lists what
git would add. An ignored file and a nested worktree's files are not.
"""

from __future__ import annotations

import os
import re
import subprocess
import tempfile

_PACKAGES_LIST = re.compile(r"PACKAGES='[^']*'")
PACKAGES_PLACEHOLDER = "<packages>"


def mask_packages_list(command: str) -> str:
    """Replace a command's quoted PACKAGES list with a placeholder."""
    return _PACKAGES_LIST.sub(f"PACKAGES='{PACKAGES_PLACEHOLDER}'", command)


# What a scratch repository supplies itself, so neither the caller's
# environment nor its global configuration decides what a case observes. A
# global excludes file would otherwise choose which test files git lists.
_GIT = (
    "git",
    "-c",
    "user.email=tools-test@example.invalid",
    "-c",
    "user.name=tools test",
    "-c",
    "commit.gpgsign=false",
    "-c",
    "init.defaultBranch=main",
    "-c",
    "merge.ff=true",
)


def git_env() -> dict[str, str]:
    """The environment a scratch git command runs with.

    The caller's ``GIT_*`` variables are dropped, and global and system
    configuration are read from ``/dev/null`` rather than the machine's.
    """
    env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
    env["GIT_CONFIG_GLOBAL"] = os.devnull
    env["GIT_CONFIG_SYSTEM"] = os.devnull
    return env


def git(
    root: str | os.PathLike[str], *args: str
) -> subprocess.CompletedProcess[bytes]:
    """Run one git command against root under git_env."""
    return subprocess.run(
        [*_GIT, "-C", str(root), *args],
        check=True,
        capture_output=True,
        env=git_env(),
    )


def init_repository(root: str | os.PathLike[str]) -> None:
    """Make root a git work tree over the files it already holds."""
    git(root, "init", "-q")


def commit_all(root: str | os.PathLike[str]) -> None:
    """Commit every file under root as one baseline commit."""
    git(root, "add", "-A")
    git(root, "commit", "-q", "-m", "baseline")


def add_nested_worktree(
    root: str | os.PathLike[str],
    name: str,
    files: dict[str, str],
) -> str:
    """Commit root, add a worktree at root/name, and write files into it.

    The nested worktree needs its base commit to be created at all. Its files
    are outside what the outer repository lists, which is the case under test.
    Returns the worktree's path.
    """
    base = str(root)
    commit_all(base)
    path = os.path.join(base, name)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    git(base, "worktree", "add", "-q", path, "-b", name.replace("/", "-"))
    for relative, text in files.items():
        target = os.path.join(path, relative)
        os.makedirs(os.path.dirname(target), exist_ok=True)
        with open(target, "w", encoding="utf-8") as handle:
            handle.write(text)
    return path


def ignored_root(prefix: str) -> tuple[str, str]:
    """Return an empty directory an enclosing repository ignores, and that repository.

    The directory is not itself a work tree: a git command inside it resolves
    to the enclosing repository, which ignores it, so git lists none of its
    files. A check that reads such a root has checked nothing.
    """
    outer = tempfile.mkdtemp(prefix=f"{prefix}-outer-")
    root = os.path.join(outer, "ignored", "copy")
    os.makedirs(root)
    with open(os.path.join(outer, ".gitignore"), "w", encoding="utf-8") as handle:
        handle.write("ignored/\n")
    init_repository(outer)
    commit_all(outer)
    return root, outer
