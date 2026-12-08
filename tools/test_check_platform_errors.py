#!/usr/bin/env python3
"""Unit tests for check_platform_errors.py's derivation and exit codes."""

from __future__ import annotations

import contextlib
import io
import json
import os
import pathlib
import shutil
import sys
import tempfile
import unittest

HERE = pathlib.Path(__file__).resolve().parent

sys.path.insert(0, str(HERE))

import check_platform_errors as m  # noqa: E402
import tools_test_support as support  # noqa: E402

CATALOG = os.path.join(m.LOCALE_DIR, "en-US.json")
CATALOG_ZH = os.path.join(m.LOCALE_DIR, "zh-CN.json")

ALPHA = """package alpha

import "github.com/vislake/speed/pkg/mount"

const (
\ttypePrefix   = "urn:speed:alpha:"
\tconflictCode = "conflict"
\tnotACode     = "not-a-code"
)

const whole = "urn:speed:alpha:literal-code"

func fail(code string) error { return Fault{Status: 400, Type: typePrefix + code} }

var (
\tinline   = Fault{Type: typePrefix + "inline-code"}
\tconflict = Fault{Type: typePrefix + conflictCode}
\timported = Fault{Type: typePrefix + mount.CodeThrottled}
)

func handlers() {
\t_ = fail(mount.CodeBadRequest)
\t_ = fail("arg-code")
}
"""

BETA = """package beta

const (
\ttypePrefix = "urn:speed:beta:"
\tCodeAlpha  = "alpha-code"
\tCodeBeta   = "beta-code"
)
"""

MOUNT = """package mount

const (
\tCodeBadRequest = "bad-request"
\tCodeThrottled  = "throttled"
)
"""


def write(path: pathlib.Path, text: str) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8")


def write_bundle(root: pathlib.Path, language: str, keys: list[str]) -> None:
    write(
        root / m.LOCALE_DIR / f"{language}.json",
        json.dumps({"errors": {key: f"{language}:{key}" for key in keys}}, indent=2),
    )


def run(root: pathlib.Path, *args: str) -> tuple[int, str, str]:
    """Run main over a scratch root, returning (exit code, stdout, stderr)."""
    out, err = io.StringIO(), io.StringIO()
    with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
        try:
            code = m.main(["--root", str(root), *args])
        except SystemExit as exc:
            code = exc.code if isinstance(exc.code, int) else 1
    return code, out.getvalue(), err.getvalue()


class DerivationTest(unittest.TestCase):
    def setUp(self) -> None:
        self.root = pathlib.Path(tempfile.mkdtemp(prefix="platform-errors-"))
        write(self.root / "pkg" / "alpha" / "alpha.go", ALPHA)
        write(self.root / "pkg" / "beta" / "beta.go", BETA)
        write(self.root / "pkg" / "mount" / "mount.go", MOUNT)
        (self.root / "starters").mkdir()
        support.init_repository(self.root)

    def tearDown(self) -> None:
        shutil.rmtree(self.root)

    def test_reads_every_construction(self) -> None:
        """Test that reads every construction."""
        derived, unresolved, _ = m.derive(str(self.root))
        self.assertEqual(
            derived,
            {
                "alpha.literal_code",
                "alpha.inline_code",
                "alpha.conflict",
                "alpha.throttled",
                "alpha.bad_request",
                "alpha.arg_code",
                "beta.alpha_code",
                "beta.beta_code",
            },
        )
        self.assertEqual(len(unresolved), 1)

    def test_reads_a_literal_prefix_plus_constant(self) -> None:
        """Test that reads a literal prefix plus constant."""
        root = pathlib.Path(tempfile.mkdtemp(prefix="platform-errors-"))
        try:
            write(
                root / "pkg" / "gamma" / "gamma.go",
                'package gamma\n\nconst (\n'
                '\tunavailable = "urn:speed:gamma:" + goneCode\n'
                '\tgoneCode    = "gone-code"\n'
                ")\n",
            )
            (root / "starters").mkdir()
            support.init_repository(root)
            derived, _, _ = m.derive(str(root))
            self.assertEqual(derived, {"gamma.gone_code"})
        finally:
            shutil.rmtree(root)

    def test_a_tree_with_no_go_file_is_infrastructure(self) -> None:
        """Test that a tree with no go file is infrastructure."""
        empty = pathlib.Path(tempfile.mkdtemp(prefix="platform-errors-empty-"))
        try:
            (empty / "pkg").mkdir()
            (empty / "starters").mkdir()
            support.init_repository(empty)
            code, _, err = run(empty)
            self.assertEqual(code, 2)
            self.assertIn("no Go file", err)
        finally:
            shutil.rmtree(empty)

    def test_a_missing_backend_root_is_infrastructure(self) -> None:
        """Test that a missing backend root is infrastructure."""
        root = pathlib.Path(tempfile.mkdtemp(prefix="platform-errors-missing-"))
        try:
            write(root / "pkg" / "alpha" / "alpha.go", ALPHA)
            support.init_repository(root)
            code, _, err = run(root)
            self.assertEqual(code, 2)
            self.assertIn("backend root starters/ is missing", err)
        finally:
            shutil.rmtree(root)

    def test_an_unreadable_go_file_is_infrastructure(self) -> None:
        """Test that an unreadable go file is infrastructure."""
        root = pathlib.Path(tempfile.mkdtemp(prefix="platform-errors-unreadable-"))
        try:
            write(root / "pkg" / "alpha" / "alpha.go", ALPHA)
            (root / "starters").mkdir()
            (root / "pkg" / "alpha" / "broken.go").symlink_to(
                root / "pkg" / "alpha" / "absent.go"
            )
            support.init_repository(root)
            code, _, err = run(root)
            self.assertEqual(code, 2)
            self.assertIn("could not be read", err)
        finally:
            shutil.rmtree(root)


class TestFileSelection(unittest.TestCase):
    KEYS = [
        "alpha.literal_code",
        "alpha.inline_code",
        "alpha.conflict",
        "alpha.throttled",
        "alpha.bad_request",
        "alpha.arg_code",
    ]
    BAD_GO = 'package bad\n\nconst extra = "urn:speed:alpha:unlisted"\n'

    def setUp(self) -> None:
        self.root = pathlib.Path(tempfile.mkdtemp(prefix="platform-errors-select-"))
        write(self.root / "pkg" / "alpha" / "alpha.go", ALPHA)
        write(self.root / "pkg" / "mount" / "mount.go", MOUNT)
        (self.root / "starters").mkdir()
        write_bundle(self.root, "en-US", self.KEYS)
        write_bundle(self.root, "zh-CN", self.KEYS)
        support.init_repository(self.root)
        self.saved_kept = dict(m.KEPT)
        self.saved_duplicates = dict(m.DUPLICATES)
        m.KEPT = {}
        m.DUPLICATES = {}

    def tearDown(self) -> None:
        m.KEPT = self.saved_kept
        m.DUPLICATES = self.saved_duplicates
        shutil.rmtree(self.root)

    def test_a_finding_in_an_ignored_directory_is_not_reported(self) -> None:
        """Only what git tracks or would add is read; an ignored file is neither."""
        write(self.root / ".gitignore", "pkg/ignored/\n")
        write(self.root / "pkg" / "ignored" / "bad.go", self.BAD_GO)
        code, out, err = run(self.root)
        self.assertEqual(0, code, out + err)

    def test_a_finding_in_a_nested_worktree_is_not_reported(self) -> None:
        """A nested worktree is another checkout, not this repository's files."""
        support.add_nested_worktree(
            self.root, "pkg/nested", {"bad.go": self.BAD_GO}
        )
        code, out, err = run(self.root)
        self.assertEqual(0, code, out + err)

    def test_a_finding_in_an_untracked_file_is_reported(self) -> None:
        """An untracked file git would add is part of the repository."""
        write(self.root / "pkg" / "extra" / "bad.go", self.BAD_GO)
        code, out, _ = run(self.root)
        self.assertEqual(1, code)
        self.assertIn("alpha.unlisted", out)

    def test_a_root_outside_a_git_repository_is_an_infrastructure_error(self) -> None:
        """A check outside git fails rather than falling back to walking."""
        plain = pathlib.Path(tempfile.mkdtemp(prefix="platform-errors-plain-"))
        try:
            write(plain / "pkg" / "alpha" / "alpha.go", ALPHA)
            (plain / "starters").mkdir()
            code, _, err = run(plain)
            self.assertEqual(2, code)
            self.assertIn("is not a git work tree", err)
        finally:
            shutil.rmtree(plain)

    def test_a_tracked_file_deleted_without_git_rm_is_not_read(self) -> None:
        """A file deleted from the working tree is not a candidate, so nothing changes."""
        write(self.root / "pkg" / "alpha" / "extra.go", "package alpha\n")
        support.commit_all(self.root)
        before = run(self.root)
        (self.root / "pkg" / "alpha" / "extra.go").unlink()
        after = run(self.root)
        self.assertEqual(after, before)

    def test_a_root_inside_an_ignored_directory_is_an_infrastructure_error(self) -> None:
        """A root its enclosing repository ignores lists no file, so the check refuses it."""
        plain, outer = support.ignored_root("platform-errors")
        try:
            root = pathlib.Path(plain)
            write(root / "pkg" / "alpha" / "alpha.go", ALPHA)
            (root / "starters").mkdir()
            code, _, err = run(root)
        finally:
            shutil.rmtree(outer, ignore_errors=True)
        self.assertEqual(2, code)
        self.assertIn("is ignored by the git work tree at", err)


class CatalogTest(unittest.TestCase):
    def setUp(self) -> None:
        self.root = pathlib.Path(tempfile.mkdtemp(prefix="platform-errors-"))
        write(self.root / "pkg" / "alpha" / "alpha.go", ALPHA)
        write(self.root / "pkg" / "mount" / "mount.go", MOUNT)
        (self.root / "starters").mkdir()
        support.init_repository(self.root)
        self.saved_kept = dict(m.KEPT)
        self.saved_duplicates = dict(m.DUPLICATES)
        m.KEPT = {}
        m.DUPLICATES = {}

    def tearDown(self) -> None:
        m.KEPT = self.saved_kept
        m.DUPLICATES = self.saved_duplicates
        shutil.rmtree(self.root)

    def test_matching_catalogs_pass(self) -> None:
        """Test that matching catalogs pass."""
        keys = [
            "alpha.literal_code",
            "alpha.inline_code",
            "alpha.conflict",
            "alpha.throttled",
            "alpha.bad_request",
            "alpha.arg_code",
        ]
        write_bundle(self.root, "en-US", keys)
        write_bundle(self.root, "zh-CN", keys)
        code, out, err = run(self.root)
        self.assertEqual(code, 0, out + err)
        self.assertIn("6 backend code(s)", out)

    def test_a_backend_code_without_copy_is_a_finding(self) -> None:
        """Test that a backend code without copy is a finding."""
        keys = [
            "alpha.literal_code",
            "alpha.inline_code",
            "alpha.conflict",
            "alpha.throttled",
            "alpha.bad_request",
        ]
        write_bundle(self.root, "en-US", keys)
        write_bundle(self.root, "zh-CN", keys)
        code, out, _ = run(self.root)
        self.assertEqual(code, 1)
        self.assertIn("alpha.arg_code: the backend writes this code", out)

    def test_an_unwritten_catalog_entry_is_a_finding(self) -> None:
        """Test that an unwritten catalog entry is a finding."""
        keys = [
            "alpha.literal_code",
            "alpha.inline_code",
            "alpha.conflict",
            "alpha.throttled",
            "alpha.bad_request",
            "alpha.arg_code",
            "dead.code",
        ]
        write_bundle(self.root, "en-US", keys)
        write_bundle(self.root, "zh-CN", keys)
        code, out, _ = run(self.root)
        self.assertEqual(code, 1)
        self.assertIn("dead.code: the catalog carries this code", out)

    def test_a_kept_entry_is_exempt_and_a_stale_reason_is_a_finding(self) -> None:
        """Test that a kept entry is exempt and a stale reason is a finding."""
        keys = [
            "alpha.literal_code",
            "alpha.inline_code",
            "alpha.conflict",
            "alpha.throttled",
            "alpha.bad_request",
            "alpha.arg_code",
            "legacy.kept",
        ]
        write_bundle(self.root, "en-US", keys)
        write_bundle(self.root, "zh-CN", keys)
        m.KEPT = {"legacy.kept": "referenced by a frontend test"}

        code, out, _ = run(self.root)
        self.assertEqual(code, 1)
        self.assertIn("legacy.kept: KEPT says", out)

        write(
            self.root / "web" / "packages" / "x" / "x.test.ts",
            "const code = 'legacy.kept'\n",
        )
        code, out, err = run(self.root)
        self.assertEqual(code, 0, out + err)

    def test_a_language_gap_is_a_finding(self) -> None:
        """Test that a language gap is a finding."""
        keys = [
            "alpha.literal_code",
            "alpha.inline_code",
            "alpha.conflict",
            "alpha.throttled",
            "alpha.bad_request",
            "alpha.arg_code",
        ]
        write_bundle(self.root, "en-US", keys)
        write_bundle(self.root, "zh-CN", keys[:-1])
        code, out, _ = run(self.root)
        self.assertEqual(code, 1)
        self.assertIn("alpha.arg_code", out)
        self.assertIn("missing", out)

    def test_a_duplicate_key_is_a_finding_unless_declared(self) -> None:
        """Test that a duplicate key is a finding unless declared."""
        keys = [
            "alpha.literal_code",
            "alpha.inline_code",
            "alpha.conflict",
            "alpha.throttled",
            "alpha.bad_request",
            "alpha.arg_code",
        ]
        write_bundle(self.root, "en-US", keys)
        write_bundle(self.root, "zh-CN", keys)
        path = self.root / CATALOG
        document = path.read_text(encoding="utf-8")
        document = document.replace(
            '"alpha.literal_code": "en-US:alpha.literal_code"',
            '"alpha.literal_code": "first",\n    "alpha.literal_code": "second"',
        )
        path.write_text(document, encoding="utf-8")
        path = self.root / CATALOG_ZH
        document = path.read_text(encoding="utf-8").replace(
            '"alpha.literal_code": "zh-CN:alpha.literal_code"',
            '"alpha.literal_code": "first",\n    "alpha.literal_code": "second"',
        )
        path.write_text(document, encoding="utf-8")

        code, out, _ = run(self.root)
        self.assertEqual(code, 1)
        self.assertIn("errors.alpha.literal_code is declared twice", out)

        m.DUPLICATES = {"errors.alpha.literal_code": "deliberate"}
        code, _, err = run(self.root)
        self.assertEqual(code, 0, err)

    def test_a_missing_catalog_is_infrastructure(self) -> None:
        """Test that a missing catalog is infrastructure."""
        code, _, err = run(self.root)
        self.assertEqual(code, 2)
        self.assertIn("is missing", err)


if __name__ == "__main__":
    unittest.main()
