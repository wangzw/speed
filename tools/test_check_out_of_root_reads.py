#!/usr/bin/env python3
"""Unit tests for check_out_of_root_reads.py's criterion and exit codes."""

from __future__ import annotations

import contextlib
import io
import os
import pathlib
import shutil
import sys
import tempfile
import unittest

HERE = pathlib.Path(__file__).resolve().parent

sys.path.insert(0, str(HERE))

import check_out_of_root_reads as m  # noqa: E402
import tools_test_support as support  # noqa: E402


class GateCase(unittest.TestCase):
    def setUp(self) -> None:
        self.root = tempfile.mkdtemp(prefix="out-of-root-reads-")
        self.addCleanup(shutil.rmtree, self.root, ignore_errors=True)
        self.makefile()
        self.write("starters/demo/server/clean_test.go", "package server\n")
        support.init_repository(self.root)

    def write(self, name: str, text: str) -> pathlib.Path:
        path = pathlib.Path(self.root) / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text, encoding="utf-8")
        return path

    def makefile(self, uncached: tuple[str, ...] = ()) -> None:
        self.write("Makefile", f"UNCACHED_PACKAGES ?= {' '.join(uncached)}\n")

    def go(self, name: str, body: str) -> None:
        self.write(f"starters/demo/server/{name}", f"package server\n\n{body}\n")

    def run_gate(self, root: str | None = None) -> tuple[int, str, str]:
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            code = m.main(["--root", root or self.root])
        return code, out.getvalue(), err.getvalue()


class TestCriterion(GateCase):
    def test_a_clean_tree_passes(self) -> None:
        """Check that a tree with no relative escape passes."""
        code, out, _ = self.run_gate()
        self.assertEqual(code, 0)
        self.assertEqual(out, "")

    def test_a_relative_literal_that_leaves_the_module_root_is_reported(self) -> None:
        """Check that a relative literal climbing out of the module root is a finding."""
        self.go("read_test.go", 'const p = "../../../contracts/api.json"')
        code, out, _ = self.run_gate()
        self.assertEqual(code, 1)
        self.assertIn("starters/demo/server/read_test.go:3:", out)

    def test_a_join_of_literals_that_leaves_the_module_root_is_reported(self) -> None:
        """Check that an all-literal filepath.Join climbing out is a finding."""
        self.go("read_test.go", 'var _ = filepath.Join("..", "deploy", "x")')
        code, out, _ = self.run_gate()
        self.assertEqual(code, 1)
        self.assertIn("starters/demo/server/read_test.go:3:", out)

    def test_a_dot_slash_relative_literal_that_leaves_the_root_is_reported(self) -> None:
        """Check that a ./../ literal climbing out is a finding."""
        self.go("read_test.go", 'const p = "./../web/backend-prefixes.json"')
        code, out, _ = self.run_gate()
        self.assertEqual(code, 1)
        self.assertIn("starters/demo/server/read_test.go:3:", out)

    def test_a_join_starting_with_a_dot_that_leaves_the_root_is_reported(self) -> None:
        """Check that a filepath.Join starting with "." and climbing out is a finding."""
        self.go("read_test.go", 'var _ = filepath.Join(".", "..", "web", "x")')
        code, out, _ = self.run_gate()
        self.assertEqual(code, 1)
        self.assertIn("starters/demo/server/read_test.go:3:", out)

    def test_a_join_climbing_out_through_a_sibling_is_reported(self) -> None:
        """Check that a filepath.Join climbing out through a sibling directory is a finding."""
        self.go(
            "read_test.go", 'var _ = filepath.Join("testdata", "..", "..", "web", "x")'
        )
        code, out, _ = self.run_gate()
        self.assertEqual(code, 1)
        self.assertIn("starters/demo/server/read_test.go:3:", out)

    def test_a_join_is_resolved_from_the_package_directory(self) -> None:
        """Check that a Join is resolved from its package directory, not the module root."""
        self.write(
            "starters/demo/server/a/b/read_test.go",
            "package b\n\n"
            'var _ = filepath.Join("..", "config.yaml")\n'
            'var _ = filepath.Join("..", "..", "..", "x")\n',
        )
        code, out, _ = self.run_gate()
        self.assertEqual(code, 1)
        self.assertNotIn("read_test.go:3:", out)
        self.assertIn("read_test.go:4:", out)

    def test_a_join_with_a_non_literal_argument_still_reports_its_escapes(self) -> None:
        """Check that a Join with a computed argument still reports its literal escapes."""
        self.go(
            "read_test.go",
            'var _ = filepath.Join("..", "..", "..", "pkg", name+".json")',
        )
        code, out, _ = self.run_gate()
        self.assertEqual(code, 1)
        self.assertIn("starters/demo/server/read_test.go:3:", out)

    def test_an_absolute_path_and_a_comment_are_not_reads(self) -> None:
        """Check that an absolute path and a literal inside a comment are not findings."""
        self.write(
            "starters/demo/server/read_test.go",
            'package server\n\nvar _ = "/../index.html"\n// "../x"\n',
        )
        code, out, _ = self.run_gate()
        self.assertEqual(code, 0)
        self.assertEqual(out, "")

    def test_a_literal_that_only_starts_with_dots_is_not_a_path(self) -> None:
        """Check that a literal beginning with a third dot is not read as a path."""
        self.go("read_test.go", 'var _ = "... and %d more"')
        code, out, _ = self.run_gate()
        self.assertEqual(code, 0)
        self.assertEqual(out, "")

    def test_a_listed_package_is_skipped_but_its_subdirectories_are_not(self) -> None:
        """Check that a listed package is exempt while its subdirectories are not."""
        self.makefile(("./starters/demo/server/uncached",))
        self.write(
            "starters/demo/server/uncached/read_test.go",
            'package uncached\n\nconst p = "../../../contracts/api.json"\n',
        )
        self.write(
            "starters/demo/server/uncached/sub/read_test.go",
            'package sub\n\nconst p = "../../../../contracts/api.json"\n',
        )
        code, out, _ = self.run_gate()
        self.assertEqual(code, 1)
        self.assertNotIn("uncached/read_test.go:", out)
        self.assertIn("uncached/sub/read_test.go:", out)


BAD_READ = 'package bad\n\nconst p = "../../../contracts/api.json"\n'


class TestFileSelection(GateCase):
    def test_a_finding_in_an_ignored_directory_is_not_reported(self) -> None:
        """Only what git tracks or would add is read; an ignored file is neither."""
        self.write(".gitignore", "starters/demo/server/ignored/\n")
        self.write("starters/demo/server/ignored/bad_test.go", BAD_READ)
        code, out, _ = self.run_gate()
        self.assertEqual(code, 0, out)
        self.assertEqual(out, "")

    def test_a_finding_in_a_nested_worktree_is_not_reported(self) -> None:
        """A nested worktree is another checkout, not this repository's files."""
        support.add_nested_worktree(
            self.root,
            "starters/demo/server/nested",
            {"bad_test.go": BAD_READ},
        )
        code, out, _ = self.run_gate()
        self.assertEqual(code, 0, out)
        self.assertEqual(out, "")

    def test_a_finding_in_an_untracked_file_is_reported(self) -> None:
        """An untracked file git would add is part of the repository."""
        self.write("starters/demo/server/sub/bad_test.go", BAD_READ)
        code, out, _ = self.run_gate()
        self.assertEqual(code, 1)
        self.assertIn("starters/demo/server/sub/bad_test.go:3:", out)

    def test_a_root_outside_a_git_repository_is_an_infrastructure_error(self) -> None:
        """A check outside git fails rather than falling back to walking."""
        plain = tempfile.mkdtemp(prefix="out-of-root-reads-plain-")
        self.addCleanup(shutil.rmtree, plain, ignore_errors=True)
        with open(os.path.join(plain, "Makefile"), "w", encoding="utf-8") as fh:
            fh.write("UNCACHED_PACKAGES ?=\n")
        os.makedirs(os.path.join(plain, "starters", "demo", "server"))
        with open(
            os.path.join(plain, "starters", "demo", "server", "clean_test.go"),
            "w",
            encoding="utf-8",
        ) as fh:
            fh.write("package server\n")
        code, _, err = self.run_gate(plain)
        self.assertEqual(2, code)
        self.assertIn("is not a git work tree", err)

    def test_a_tracked_file_deleted_without_git_rm_is_not_read(self) -> None:
        """A file deleted from the working tree is not a candidate, so nothing changes."""
        self.write("starters/demo/server/extra_test.go", "package server\n")
        support.commit_all(self.root)
        before = self.run_gate()
        os.remove(os.path.join(self.root, "starters/demo/server/extra_test.go"))
        after = self.run_gate()
        self.assertEqual(after, before)

    def test_a_root_inside_an_ignored_directory_is_an_infrastructure_error(self) -> None:
        """A root its enclosing repository ignores lists no file, so the check refuses it."""
        plain, outer = support.ignored_root("out-of-root-reads")
        self.addCleanup(shutil.rmtree, outer, ignore_errors=True)
        with open(os.path.join(plain, "Makefile"), "w", encoding="utf-8") as fh:
            fh.write("UNCACHED_PACKAGES ?=\n")
        os.makedirs(os.path.join(plain, "starters", "demo", "server"))
        with open(
            os.path.join(plain, "starters", "demo", "server", "clean_test.go"),
            "w",
            encoding="utf-8",
        ) as fh:
            fh.write("package server\n")
        code, _, err = self.run_gate(plain)
        self.assertEqual(2, code)
        self.assertIn("is ignored by the git work tree at", err)


class TestExitCodes(GateCase):
    def test_a_makefile_without_the_variable_is_an_infrastructure_error(self) -> None:
        """Check that a Makefile without the UNCACHED_PACKAGES line exits 2."""
        self.write("Makefile", "all:\n")
        code, _, err = self.run_gate()
        self.assertEqual(code, 2)
        self.assertIn("UNCACHED_PACKAGES", err)

    def test_a_listed_directory_that_does_not_exist_is_a_finding(self) -> None:
        """Check that a listed entry that is not a directory is a finding."""
        self.makefile(("./starters/demo/server/gone",))
        code, out, _ = self.run_gate()
        self.assertEqual(code, 1)
        self.assertIn("gone", out)

    def test_a_listed_directory_without_go_files_is_a_finding(self) -> None:
        """Check that a listed directory carrying no Go file is a finding."""
        self.makefile(("./starters/demo/server/empty",))
        (pathlib.Path(self.root) / "starters/demo/server/empty").mkdir(parents=True)
        code, out, _ = self.run_gate()
        self.assertEqual(code, 1)
        self.assertIn("empty", out)


if __name__ == "__main__":
    unittest.main()
