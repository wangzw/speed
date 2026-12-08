#!/usr/bin/env python3
"""Unit tests for repository_files.py, the checks' one file selection."""

from __future__ import annotations

import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
import unittest

HERE = pathlib.Path(__file__).resolve().parent

sys.path.insert(0, str(HERE))

import repository_files as m  # noqa: E402
import tools_test_support as support  # noqa: E402


class HelperCase(unittest.TestCase):
    def setUp(self) -> None:
        self.root = tempfile.mkdtemp(prefix="repository-files-")
        self.addCleanup(shutil.rmtree, self.root, ignore_errors=True)
        support.init_repository(self.root)

    def write(self, relative: str, text: str = "x\n") -> str:
        path = os.path.join(self.root, relative)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as handle:
            handle.write(text)
        return path

    def selected(self) -> list[str]:
        return m.repository_files(self.root)


class TestSelection(HelperCase):
    def test_it_lists_what_git_tracks_or_would_add(self) -> None:
        """A tracked file and an untracked one are candidates; an ignored one is not."""
        tracked = self.write("tracked.txt")
        untracked = self.write("untracked.txt")
        gitignore = self.write(".gitignore", "ignored/\n")
        self.write("ignored/ignored.txt")
        support.git(self.root, "add", "tracked.txt", ".gitignore")
        self.assertEqual(self.selected(), sorted([gitignore, tracked, untracked]))

    def test_paths_with_newlines_and_spaces_survive_the_z_listing(self) -> None:
        """The -z listing keeps a name a newline would split."""
        names = ["line\nbreak.txt", "with space.txt"]
        for name in names:
            self.write(name)
        support.commit_all(self.root)
        expected = sorted(os.path.join(self.root, name) for name in names)
        self.assertEqual(self.selected(), expected)

    def test_a_nested_worktree_contributes_nothing(self) -> None:
        """A nested worktree's files belong to another checkout."""
        kept = self.write("kept.txt")
        support.add_nested_worktree(
            self.root, "nested", {"inner.txt": "x\n"}
        )
        self.assertEqual(self.selected(), [kept])

    def test_a_directory_symlink_and_a_gitlink_are_dropped(self) -> None:
        """Only a file-shaped entry is a candidate."""
        kept = self.write("real/kept.txt")
        os.symlink("real", os.path.join(self.root, "dirlink"))
        support.commit_all(self.root)
        head = support.git(self.root, "rev-parse", "HEAD").stdout.decode().strip()
        support.git(
            self.root, "update-index", "--add", "--cacheinfo", f"160000,{head},gitsub"
        )
        self.assertEqual(self.selected(), [kept])

    def test_a_tracked_file_deleted_from_the_working_tree_is_dropped(self) -> None:
        """A tracked file git still lists but the working tree no longer holds is not a file."""
        self.write("gone.txt")
        kept = self.write("kept.txt")
        support.commit_all(self.root)
        os.remove(os.path.join(self.root, "gone.txt"))
        self.assertEqual(self.selected(), [kept])

    def test_a_conflicted_file_is_listed_once(self) -> None:
        """An unmerged path is listed at each stage; a candidate is still one file."""
        self.write("conflict.txt", "base\n")
        support.commit_all(self.root)
        support.git(self.root, "checkout", "-q", "-b", "other")
        self.write("conflict.txt", "other\n")
        support.commit_all(self.root)
        support.git(self.root, "checkout", "-q", "main")
        self.write("conflict.txt", "main\n")
        support.commit_all(self.root)
        with self.assertRaises(subprocess.CalledProcessError):
            support.git(self.root, "merge", "--no-ff", "other")
        self.assertEqual(self.selected(), [os.path.join(self.root, "conflict.txt")])


class TestRefusals(unittest.TestCase):
    def test_a_root_outside_a_work_tree_is_refused(self) -> None:
        """A check outside git fails rather than falling back to walking."""
        plain = tempfile.mkdtemp(prefix="repository-files-plain-")
        self.addCleanup(shutil.rmtree, plain, ignore_errors=True)
        with self.assertRaises(m.RepositoryError) as caught:
            m.repository_files(plain)
        self.assertIn("not a git work tree", str(caught.exception))

    def test_a_root_an_enclosing_repository_ignores_is_refused(self) -> None:
        """An ignored root lists no file, so an empty set must not read as clean."""
        root, outer = support.ignored_root("repository-files")
        self.addCleanup(shutil.rmtree, outer, ignore_errors=True)
        with open(os.path.join(root, "file.txt"), "w", encoding="utf-8") as handle:
            handle.write("x\n")
        with self.assertRaises(m.RepositoryError) as caught:
            m.repository_files(root)
        self.assertIn("is ignored by the git work tree at", str(caught.exception))


if __name__ == "__main__":
    unittest.main()
