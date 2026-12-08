#!/usr/bin/env python3
"""Select the files a repository check may read.

A check reads what git tracks or would add: `git ls-files --cached --others
--exclude-standard` under the root. An ignored file is not the repository's
source, and a nested worktree is another checkout whose files git does not
list here. Selecting through git keeps every walking check to the same set.
"""

from __future__ import annotations

import os
import subprocess


class RepositoryError(Exception):
    """The root cannot stand as a repository's file selection."""


def _git(base: str, *args: str) -> subprocess.CompletedProcess[bytes]:
    try:
        return subprocess.run(
            ["git", "-C", base, *args], capture_output=True, check=False
        )
    except OSError as exc:
        raise RepositoryError(f"{base}: git could not be run ({exc})") from exc


def _require_work_tree(base: str) -> None:
    """Refuse a root git would answer about as if it held the repository.

    A root outside any work tree has no source to list. A root inside one but
    ignored by it lists nothing either: a plain copy under an ignored
    directory resolves to the enclosing repository, and an empty listing
    there reads as a clean tree.
    """
    inside = _git(base, "rev-parse", "--is-inside-work-tree")
    if inside.returncode != 0 or inside.stdout.strip() != b"true":
        detail = inside.stderr.decode("utf-8", "replace").strip()
        raise RepositoryError(
            f"{base} is not a git work tree" + (f": {detail}" if detail else "")
        )

    ignored = _git(base, "check-ignore", "-q", "--", ".")
    if ignored.returncode == 0:
        top = _git(base, "rev-parse", "--show-toplevel")
        where = (
            os.fsdecode(top.stdout.strip())
            if top.returncode == 0 and top.stdout.strip()
            else "the enclosing repository"
        )
        raise RepositoryError(
            f"{base} is ignored by the git work tree at {where}, so git lists "
            "none of its files"
        )
    if ignored.returncode != 1:
        detail = ignored.stderr.decode("utf-8", "replace").strip()
        raise RepositoryError(
            f"{base}: git could not decide whether it is ignored"
            + (f": {detail}" if detail else "")
        )


def repository_files(root: str) -> list[str]:
    """Absolute paths under root that git tracks or would add, sorted.

    Only a path still present on disk is returned: `--cached` also lists a
    tracked file deleted from the working tree, which no check can read. A
    nested worktree appears only as a directory entry, and a gitlink or a
    symlink to a directory is not a file-shaped path either. An unmerged path
    is listed at each stage and returned once.

    Raises RepositoryError when git cannot answer for root: outside a work
    tree, or inside a directory its enclosing repository ignores.
    """
    base = os.path.abspath(root)
    _require_work_tree(base)

    proc = _git(
        base,
        "ls-files",
        "-z",
        "--cached",
        "--others",
        "--exclude-standard",
    )
    if proc.returncode != 0:
        detail = proc.stderr.decode("utf-8", "replace").strip()
        raise RepositoryError(
            f"{base} is not a git work tree" + (f": {detail}" if detail else "")
        )

    found: list[str] = []
    for raw in proc.stdout.split(b"\0"):
        if not raw or raw.endswith(b"/"):
            continue
        path = os.path.join(base, os.fsdecode(raw))
        if not os.path.lexists(path) or os.path.isdir(path):
            continue
        found.append(path)
    return sorted(set(found))
