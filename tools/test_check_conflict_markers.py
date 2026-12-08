#!/usr/bin/env python3
"""Unit tests for check_conflict_markers.py's criterion and exit codes."""

from __future__ import annotations

import contextlib
import io
import pathlib
import shutil
import sys
import tempfile
import unittest

HERE = pathlib.Path(__file__).resolve().parent
REPO = HERE.parent

sys.path.insert(0, str(HERE))

import check_conflict_markers as m  # noqa: E402
import tools_test_support as support  # noqa: E402

LT, EQ, GT, PIPE = "<" * 7, "=" * 7, ">" * 7, "|" * 7

BLOCK = "\n".join(
    [
        "before",
        f"{LT} HEAD",
        "ours",
        EQ,
        "theirs",
        f"{GT} feature",
        "after",
        "",
    ]
)


class GateCase(unittest.TestCase):
    def setUp(self) -> None:
        self.root = tempfile.mkdtemp(prefix="conflict-markers-")
        self.addCleanup(shutil.rmtree, self.root, ignore_errors=True)
        support.init_repository(self.root)

    def write(self, name: str, text: str | bytes) -> str:
        path = pathlib.Path(self.root) / name
        path.parent.mkdir(parents=True, exist_ok=True)
        if isinstance(text, bytes):
            path.write_bytes(text)
        else:
            path.write_text(text, encoding="utf-8")
        return str(path)

    def run_gate(self) -> tuple[int, str, str]:
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            code = m.main(["--root", self.root])
        return code, out.getvalue(), err.getvalue()


class TestCriterion(GateCase):
    def test_a_clean_tree_passes(self) -> None:
        """Test that a clean tree passes."""
        self.write("README.md", "# title\n\ntext\n")
        code, out, _ = self.run_gate()
        self.assertEqual(code, 0)
        self.assertEqual(out, "")

    def test_a_conflict_block_is_reported_line_by_line(self) -> None:
        """Test that a conflict block is reported line by line."""
        self.write("doc.md", BLOCK)
        code, out, err = self.run_gate()
        self.assertEqual(code, 1)
        self.assertIn("doc.md:2: <<<<<<< HEAD", out)
        self.assertIn("doc.md:4: =======", out)
        self.assertIn("doc.md:6: >>>>>>> feature", out)
        self.assertIn("3 marker line(s)", err)

    def test_a_bare_middle_marker_alone_is_not_a_marker(self) -> None:
        """Test that a bare middle marker alone is not a marker."""
        self.write("heading.md", "# title\n\n=======\n\nsubtitle\n")
        code, out, _ = self.run_gate()
        self.assertEqual(code, 0)
        self.assertEqual(out, "")

    def test_a_bare_middle_marker_beside_a_labeled_one_is_reported(self) -> None:
        """Test that a bare middle marker beside a labeled one is reported."""
        self.write("doc.md", "a\n<<<<<<< HEAD\n=======\n")
        code, out, _ = self.run_gate()
        self.assertEqual(code, 1)
        self.assertIn("doc.md:3: =======", out)

    def test_each_labeled_marker_is_a_finding_on_its_own(self) -> None:
        """Test that each labeled marker is a finding on its own."""
        for name, line in (
            ("closing.md", ">>>>>>> feature\n"),
            ("base.md", "||||||| merged common ancestors\n"),
            ("opening.md", "<<<<<<< HEAD\n"),
        ):
            with self.subTest(name=name):
                self.write(name, line)
                code, out, _ = self.run_gate()
                self.assertEqual(code, 1)
                self.assertIn(name, out)
                pathlib.Path(self.root, name).unlink()

    def test_a_marker_indented_or_without_a_label_is_not_a_marker(self) -> None:
        """Test that a marker indented or without a label is not a marker."""
        self.write("prose.md", "  <<<<<<< HEAD\n<<<<<<<\n>>>>>>>\n")
        code, _, _ = self.run_gate()
        self.assertEqual(code, 0)

    def test_a_binary_file_is_not_read(self) -> None:
        """Test that a binary file is not read."""
        self.write("blob.bin", (f"{LT} HEAD\n").encode() + b"\x00\x01\x02\n")
        self.write("keep.md", "text\n")
        code, out, _ = self.run_gate()
        self.assertEqual(code, 0)
        self.assertEqual(out, "")

    def test_node_modules_is_skipped(self) -> None:
        """Test that node modules is skipped."""
        self.write("node_modules/pkg/README.md", BLOCK)
        self.write("keep.md", "text\n")
        code, out, _ = self.run_gate()
        self.assertEqual(code, 0)
        self.assertEqual(out, "")

    def test_a_marker_in_an_ignored_directory_is_not_reported(self) -> None:
        """Only what git tracks or would add is read; an ignored file is neither."""
        self.write(".gitignore", "ignored/\n")
        self.write("ignored/doc.md", BLOCK)
        self.write("keep.md", "text\n")
        code, out, _ = self.run_gate()
        self.assertEqual(code, 0, out)
        self.assertEqual(out, "")

    def test_a_marker_in_a_nested_worktree_is_not_reported(self) -> None:
        """A nested worktree is another checkout, not this repository's files."""
        self.write("keep.md", "text\n")
        support.add_nested_worktree(self.root, "nested", {"doc.md": BLOCK})
        code, out, _ = self.run_gate()
        self.assertEqual(code, 0, out)
        self.assertEqual(out, "")

    def test_a_marker_in_an_untracked_file_is_reported(self) -> None:
        """An untracked file git would add is part of the repository."""
        self.write("keep.md", "text\n")
        self.write("plain.md", BLOCK)
        code, out, _ = self.run_gate()
        self.assertEqual(code, 1)
        self.assertIn("plain.md:2: <<<<<<< HEAD", out)

    def test_a_tracked_file_deleted_without_git_rm_is_not_read(self) -> None:
        """A file deleted from the working tree is not a candidate, so nothing changes."""
        self.write("keep.md", "text\n")
        self.write("extra.md", "text\n")
        support.commit_all(self.root)
        before = self.run_gate()
        pathlib.Path(self.root, "extra.md").unlink()
        after = self.run_gate()
        self.assertEqual(after, before)


class TestExitCodes(GateCase):
    def test_a_root_that_is_not_a_directory_is_an_infrastructure_error(self) -> None:
        """Test that a root that is not a directory is an infrastructure error."""
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            code = m.main(["--root", str(pathlib.Path(self.root, "absent"))])
        self.assertEqual(code, 2)
        self.assertIn("not a directory", err.getvalue())

    def test_a_tree_with_nothing_to_read_is_an_infrastructure_error(self) -> None:
        """Test that a tree with nothing to read is an infrastructure error."""
        self.write("blob.bin", b"\x00\x01")
        code, _, err = self.run_gate()
        self.assertEqual(code, 2)
        self.assertIn("read nothing", err)

    def test_a_root_outside_a_git_repository_is_an_infrastructure_error(self) -> None:
        """A check outside git fails rather than falling back to walking."""
        plain = tempfile.mkdtemp(prefix="conflict-markers-plain-")
        self.addCleanup(shutil.rmtree, plain, ignore_errors=True)
        pathlib.Path(plain, "doc.md").write_text(BLOCK, encoding="utf-8")
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            code = m.main(["--root", plain])
        self.assertEqual(code, 2)
        self.assertIn("is not a git work tree", err.getvalue())

    def test_a_root_inside_an_ignored_directory_is_an_infrastructure_error(self) -> None:
        """A root its enclosing repository ignores lists no file, so the check refuses it."""
        plain, outer = support.ignored_root("conflict-markers")
        self.addCleanup(shutil.rmtree, outer, ignore_errors=True)
        pathlib.Path(plain, "doc.md").write_text(BLOCK, encoding="utf-8")
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            code = m.main(["--root", plain])
        self.assertEqual(code, 2)
        self.assertIn("is ignored by the git work tree at", err.getvalue())


class TestTheRepositoryItself(unittest.TestCase):
    def test_the_repository_carries_no_conflict_marker(self) -> None:
        """The end-to-end case: this gate's own subject is this tree."""
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            code = m.main(["--root", str(REPO)])
        self.assertEqual(code, 0, f"{out.getvalue()}{err.getvalue()}")


if __name__ == "__main__":
    unittest.main()
