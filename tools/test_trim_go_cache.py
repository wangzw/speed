#!/usr/bin/env python3
"""Cases for tools/trim_go_cache.py, the Go build cache trimmer."""

from __future__ import annotations

import contextlib
import errno
import io
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile
import time
import unittest
from collections.abc import Callable
from unittest import mock

import tools_test_support as support
import trim_go_cache
from trim_go_cache import AGE_MARGIN_SECONDS, MARGIN_SECONDS

ROOT = pathlib.Path(__file__).resolve().parent.parent
TOOL = ROOT / "tools" / "trim_go_cache.py"
WORKFLOWS = ROOT / ".github" / "workflows"
CI = WORKFLOWS / "ci.yml"
INTEGRATION = WORKFLOWS / "integration.yml"
E2E = WORKFLOWS / "e2e.yml"

TRIM_STEP_NAME = "Trim the Go build cache to this run's entries"
AGE_STEP_NAME = "Age the restored Go build cache"
TRIM_CALL = "tools/trim_go_cache.py"
PRUNE_CALL = "tools/prune_github_caches.py"
GO_JOBS = ("go-race-demo", "go-race-pkg-1", "go-race-pkg-2", "go-test")
WRITER_JOBS = ("go-race-demo", "go-race-pkg-1", "go-race-pkg-2", "go-test")

JOB_KEY = re.compile(r"^  ([A-Za-z0-9_-]+):\s*$")
STEP_START = re.compile(r"^      - (?:name|uses|run):")

README_FIRST_LINE = "This directory holds cached build artifacts from the Go build system."

SUMMARY = re.compile(r"deleted (\d+) entries \((\d+) bytes\), kept (\d+) entries \((\d+) bytes\)")
AGE_SUMMARY = re.compile(r"aged (\d+) entries \((\d+) bytes\)")

STARTED = 1_700_000_000
NOW = STARTED + 600
CUTOFF = STARTED - 3600
OLD = STARTED - 7200
RECENT = STARTED - 1800
FUTURE = STARTED + 60

MODULE = """module {module}

go 1.21
"""

SOURCE = """package {package}

import (
\t"fmt"
\t"os"
)

func main() {{
\tfmt.Fprintln(os.Stdout, "{marker}")
}}
"""


def write_file(root: pathlib.Path, relative: str, mtime: int, content: str = "") -> pathlib.Path:
    path = root / relative
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(content, encoding="utf-8")
    os.utime(path, (mtime, mtime))
    return path


def write_directory_entry(
    root: pathlib.Path, relative: str, mtime: int, content: str = ""
) -> pathlib.Path:
    path = root / relative
    path.mkdir(parents=True, exist_ok=True)
    (path / "content").write_text(content, encoding="utf-8")
    os.utime(path, (mtime, mtime))
    return path


def write_readme(root: pathlib.Path, first_line: str = README_FIRST_LINE) -> pathlib.Path:
    path = root / "README"
    path.write_text(first_line + "\n", encoding="utf-8")
    return path


def action_entry(output_id: str) -> str:
    """A Go cache action entry, in the format Go writes its -a files in."""
    return f"v1 {'0' * 64} {output_id} {0:20d} {0:20d}\n"


def listing(root: pathlib.Path) -> list[str]:
    return sorted(str(path.relative_to(root)) for path in root.rglob("*"))


def run_tool(*arguments: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [sys.executable, str(TOOL), *arguments],
        capture_output=True,
        text=True,
        timeout=600,
    )


def summary(completed: subprocess.CompletedProcess[str]) -> tuple[int, int, int, int]:
    match = SUMMARY.search(completed.stdout)
    if match is None:
        raise AssertionError(f"the run printed no summary:\nstdout:\n{completed.stdout}\nstderr:\n{completed.stderr}")
    return tuple(int(group) for group in match.groups())


def age_summary(completed: subprocess.CompletedProcess[str]) -> tuple[int, int]:
    match = AGE_SUMMARY.search(completed.stdout)
    if match is None:
        raise AssertionError(
            f"the run printed no age summary:\nstdout:\n{completed.stdout}\nstderr:\n{completed.stderr}"
        )
    return int(match.group(1)), int(match.group(2))


def snapshot(root: pathlib.Path) -> list[tuple[str, int]]:
    return sorted(
        (str(path.relative_to(root)), os.lstat(path).st_mtime_ns)
        for path in root.rglob("*")
    )


class DeleteOldKeepNewTests(unittest.TestCase):
    def test_removes_entries_older_than_the_margin_and_keeps_the_rest(self) -> None:
        """Checks that entries before the cutoff go and the rest stay, with their sizes."""
        with tempfile.TemporaryDirectory() as scratch:
            cache = pathlib.Path(scratch) / "cache"
            cache.mkdir()
            write_readme(cache)
            old_index = write_file(cache, f"aa/{'1' * 32}-a", OLD, "0123456789")
            old_data = write_file(cache, f"aa/{'2' * 64}-d", OLD, "01234567890123456789")
            old_executable = write_directory_entry(cache, f"bb/{'3' * 64}-d", OLD, "1234567")
            recent_index = write_file(cache, f"cc/{'4' * 32}-a", RECENT, "abc")
            future_data = write_file(cache, f"dd/{'5' * 64}-d", FUTURE, "abcd")
            at_cutoff = write_file(cache, f"ee/{'6' * 32}-a", CUTOFF, "12345")

            completed = run_tool(
                "--cache-dir", str(cache), "--started", str(STARTED), "--now", str(NOW)
            )

            self.assertEqual(0, completed.returncode, completed.stderr)
            for removed in (old_index, old_data, old_executable):
                self.assertFalse(
                    removed.exists(),
                    f"{removed.relative_to(cache)} is older than the cutoff and should be gone",
                )
            for kept in (recent_index, future_data, at_cutoff):
                self.assertTrue(
                    kept.exists(),
                    f"{kept.relative_to(cache)} is not older than the cutoff and should stay",
                )
            self.assertTrue((cache / "README").exists())
            self.assertTrue((cache / "aa").is_dir(), "the trim removed an entry's subdirectory")
            self.assertEqual((3, 37, 3, 12), summary(completed))


class ReferencedOutputTests(unittest.TestCase):
    def test_keeps_the_outputs_a_kept_action_entry_names(self) -> None:
        """Checks an old output entry stays when a kept action entry records its ID."""
        with tempfile.TemporaryDirectory() as scratch:
            cache = pathlib.Path(scratch) / "cache"
            cache.mkdir()
            write_readme(cache)
            output_id = "a" * 64
            executable_id = "b" * 64
            unused_id = "e" * 64
            kept_output = write_file(cache, f"{output_id[:2]}/{output_id}-d", OLD, "0123456789")
            kept_executable = write_directory_entry(
                cache, f"{executable_id[:2]}/{executable_id}-d", OLD, "1234567"
            )
            kept_action = write_file(cache, f"cc/{'c' * 64}-a", RECENT, action_entry(output_id))
            kept_executable_action = write_file(
                cache, f"dd/{'d' * 64}-a", RECENT, action_entry(executable_id)
            )
            unused_output = write_file(cache, f"{unused_id[:2]}/{unused_id}-d", OLD, "payload")
            old_action = write_file(cache, f"ff/{'f' * 64}-a", OLD, action_entry(unused_id))

            completed = run_tool(
                "--cache-dir", str(cache), "--started", str(STARTED), "--now", str(NOW)
            )

            self.assertEqual(0, completed.returncode, completed.stderr)
            for kept in (kept_action, kept_output, kept_executable_action, kept_executable):
                self.assertTrue(
                    kept.exists(),
                    f"{kept.relative_to(cache)} is named by a kept action entry and should stay",
                )
            for removed in (old_action, unused_output):
                self.assertFalse(
                    removed.exists(),
                    f"{removed.relative_to(cache)} is older than the cutoff and should be gone",
                )
            entry_size = len(action_entry(output_id))
            self.assertEqual(
                (2, entry_size + len("payload"), 4, 2 * entry_size + 10 + 7),
                summary(completed),
            )


class AgeTests(unittest.TestCase):
    def test_ages_only_cache_entries_to_two_hours_before_the_start(self) -> None:
        """Checks --age moves every candidate entry and leaves everything else untouched."""
        with tempfile.TemporaryDirectory() as scratch:
            cache = pathlib.Path(scratch) / "cache"
            cache.mkdir()
            write_readme(cache)
            action = write_file(cache, f"aa/{'1' * 32}-a", OLD, "0123456789")
            output = write_file(cache, f"bb/{'2' * 64}-d", RECENT, "01234567890123456789")
            executable = write_directory_entry(cache, f"cc/{'3' * 64}-d", FUTURE, "1234567")
            untouched = {
                "README": cache / "README",
                "trim.txt": write_file(cache, "trim.txt", OLD, str(OLD)),
                "testexpire.txt": write_file(cache, "testexpire.txt", OLD, str(OLD)),
                "fuzz corpus": write_file(cache, "fuzz/deadbeef", OLD, "fuzz corpus"),
                "fuzz directory": cache / "fuzz",
                "notes": write_file(cache, "aa/notes.txt", OLD, "a note"),
                "backup": write_file(cache, f"bb/{'4' * 64}-a.bak", OLD, "a backup"),
                "too deep": write_file(cache, "cc/sub/" + f"{'5' * 32}-a", OLD, "too deep"),
                "not hex": write_file(cache, f"zz/{'6' * 64}-d", OLD, "not hex"),
                "outside subdirectory": write_file(cache, f"{'7' * 32}-a", OLD, "root"),
            }
            before = {name: os.lstat(path).st_mtime_ns for name, path in untouched.items()}
            target = STARTED - 2 * MARGIN_SECONDS

            completed = run_tool(
                "--cache-dir",
                str(cache),
                "--started",
                str(STARTED),
                "--age",
                "--now",
                str(NOW),
            )

            self.assertEqual(0, completed.returncode, completed.stderr)
            self.assertEqual(target, int(os.lstat(action).st_mtime))
            self.assertEqual(target, int(os.lstat(output).st_mtime))
            self.assertEqual(target, int(os.lstat(executable).st_mtime))
            for name, path in untouched.items():
                self.assertEqual(
                    before[name],
                    os.lstat(path).st_mtime_ns,
                    f"{name} is not a cache entry and should not be aged",
                )
            self.assertEqual(target, STARTED - AGE_MARGIN_SECONDS)
            self.assertEqual((3, 10 + 20 + 7), age_summary(completed))

    def test_ages_a_symlink_entry_without_touching_its_target(self) -> None:
        """Checks --age sets the symlink's own mtime and leaves an outside target unchanged."""
        with tempfile.TemporaryDirectory() as scratch:
            root = pathlib.Path(scratch)
            cache = root / "cache"
            cache.mkdir()
            write_readme(cache)
            outside = root / "outside"
            outside.write_text("outside payload", encoding="utf-8")
            outside_mtime = STARTED - 100_000
            os.utime(outside, (outside_mtime, outside_mtime))
            link = cache / f"aa/{'8' * 64}-d"
            link.parent.mkdir(parents=True, exist_ok=True)
            link.symlink_to(outside)

            completed = run_tool(
                "--cache-dir",
                str(cache),
                "--started",
                str(STARTED),
                "--age",
                "--now",
                str(NOW),
            )

            self.assertEqual(0, completed.returncode, completed.stderr)
            self.assertEqual(
                outside_mtime,
                int(os.lstat(outside).st_mtime),
                "aging a symlink entry changed its outside target's mtime",
            )
            self.assertEqual(
                STARTED - AGE_MARGIN_SECONDS,
                int(os.lstat(link).st_mtime),
                "the symlink entry itself was not aged",
            )


class NonEntryTests(unittest.TestCase):
    def test_leaves_everything_that_is_not_a_cache_entry(self) -> None:
        """Checks that only -a and -d entries in the 256 hex subdirectories are candidates."""
        with tempfile.TemporaryDirectory() as scratch:
            cache = pathlib.Path(scratch) / "cache"
            cache.mkdir()
            write_readme(cache)
            write_file(cache, "trim.txt", OLD, str(OLD))
            write_file(cache, "testexpire.txt", OLD, str(OLD))
            write_file(cache, "fuzz/deadbeef", OLD, "fuzz corpus")
            write_file(cache, f"aa/{'7' * 32}-a.bak", OLD, "a backup")
            write_file(cache, "aa/notes.txt", OLD, "a note")
            write_file(cache, "aa/sub/" + f"{'8' * 32}-a", OLD, "one level too deep")
            write_file(cache, f"zz/{'9' * 64}-d", OLD, "not a hex subdirectory")
            write_file(cache, f"{'a' * 32}-a", OLD, "not in a subdirectory")
            before = listing(cache)

            completed = run_tool(
                "--cache-dir", str(cache), "--started", str(STARTED), "--now", str(NOW)
            )

            self.assertEqual(0, completed.returncode, completed.stderr)
            self.assertEqual(before, listing(cache))
            self.assertEqual((0, 0, 0, 0), summary(completed))


class RefusalTests(unittest.TestCase):
    @staticmethod
    def populated(root: pathlib.Path) -> pathlib.Path:
        cache = root / "cache"
        cache.mkdir()
        write_readme(cache)
        write_file(cache, f"aa/{'b' * 32}-a", OLD, "payload")
        write_file(cache, f"aa/{'c' * 64}-d", OLD, "payload")
        write_directory_entry(cache, f"bb/{'d' * 64}-d", OLD, "payload")
        write_file(cache, "trim.txt", OLD, str(OLD))
        write_file(cache, "fuzz/corpus", OLD, "payload")
        return cache

    @staticmethod
    def without_readme(root: pathlib.Path) -> pathlib.Path:
        cache = RefusalTests.populated(root)
        (cache / "README").unlink()
        return cache

    @staticmethod
    def with_foreign_readme(root: pathlib.Path) -> pathlib.Path:
        cache = RefusalTests.populated(root)
        write_readme(cache, "Some other directory entirely.")
        return cache

    def test_refuses_and_touches_nothing(self) -> None:
        """Checks that both modes refuse every invalid input, exit 2 and leave the tree unchanged."""
        scenarios = {
            "missing cache directory": (
                self.populated,
                lambda cache: ["--started", str(STARTED), "--now", str(NOW)],
            ),
            "missing timestamp": (
                self.populated,
                lambda cache: ["--cache-dir", str(cache)],
            ),
            "timestamp is not an integer": (
                self.populated,
                lambda cache: ["--cache-dir", str(cache), "--started", "soon"],
            ),
            "timestamp is later than the current time": (
                self.populated,
                lambda cache: [
                    "--cache-dir", str(cache), "--started", str(STARTED), "--now", str(STARTED - 1),
                ],
            ),
            "directory does not exist": (
                self.populated,
                lambda cache: [
                    "--cache-dir", str(cache.parent / "absent"), "--started", str(STARTED), "--now", str(NOW),
                ],
            ),
            "directory has no README": (
                self.without_readme,
                lambda cache: ["--cache-dir", str(cache), "--started", str(STARTED), "--now", str(NOW)],
            ),
            "README is not the Go one": (
                self.with_foreign_readme,
                lambda cache: ["--cache-dir", str(cache), "--started", str(STARTED), "--now", str(NOW)],
            ),
        }
        for mode in ("trim", "age"):
            for name, (build, arguments) in scenarios.items():
                with self.subTest(mode=mode, name=name), tempfile.TemporaryDirectory() as scratch:
                    root = pathlib.Path(scratch)
                    cache = build(root)
                    before = snapshot(root)
                    flags = [*arguments(cache)]
                    if mode == "age":
                        flags.append("--age")
                    completed = run_tool(*flags)
                    self.assertEqual(
                        2, completed.returncode, f"{mode} {name}: expected a refusal, got "
                        f"{completed.returncode}:\nstdout:\n{completed.stdout}\nstderr:\n{completed.stderr}",
                    )
                    self.assertIn(
                        "refus", completed.stderr.lower(), f"{mode} {name}: the refusal said no reason"
                    )
                    self.assertEqual(
                        before, snapshot(root), f"{mode} {name}: the refusal changed the tree"
                    )


class ErrorTests(unittest.TestCase):
    def test_a_scan_error_changes_nothing_and_exits_one(self) -> None:
        """Checks both modes abort before changing anything when a subdirectory cannot be read."""
        for mode in ("trim", "age"):
            with self.subTest(mode), tempfile.TemporaryDirectory() as scratch:
                cache = pathlib.Path(scratch) / "cache"
                cache.mkdir()
                write_readme(cache)
                write_file(cache, "00", OLD, "not a subdirectory")
                write_file(cache, f"aa/{'1' * 32}-a", OLD, "payload")
                before = snapshot(cache)

                flags = ["--cache-dir", str(cache), "--started", str(STARTED), "--now", str(NOW)]
                if mode == "age":
                    flags.append("--age")
                completed = run_tool(*flags)

                self.assertEqual(1, completed.returncode, f"{mode}:\n{completed.stderr}")
                self.assertIn("cannot read", completed.stderr)
                self.assertEqual(
                    before,
                    snapshot(cache),
                    f"{mode}: a scan error changed entries instead of stopping",
                )

    def test_an_action_entry_it_cannot_read_deletes_nothing_and_exits_one(self) -> None:
        """Checks that an -a entry it cannot open aborts before anything is deleted."""
        with tempfile.TemporaryDirectory() as scratch:
            cache = pathlib.Path(scratch) / "cache"
            cache.mkdir()
            write_readme(cache)
            unreadable = cache / f"aa/{'2' * 64}-a"
            unreadable.parent.mkdir()
            unreadable.symlink_to(unreadable.parent / "absent")
            os.utime(unreadable, (RECENT, RECENT), follow_symlinks=False)
            write_file(cache, f"bb/{'3' * 64}-d", OLD, "payload")
            before = snapshot(cache)

            completed = run_tool(
                "--cache-dir", str(cache), "--started", str(STARTED), "--now", str(NOW)
            )

            self.assertEqual(1, completed.returncode, f"stderr:\n{completed.stderr}")
            self.assertIn("cannot read", completed.stderr)
            self.assertEqual(
                before, snapshot(cache), "an unreadable entry did not stop the trim"
            )

    def test_an_entry_it_cannot_age_is_reported_and_the_rest_are_aged(self) -> None:
        """Checks an entry whose mtime cannot be set is reported, the rest aged and exit 1."""
        with tempfile.TemporaryDirectory() as scratch:
            cache = pathlib.Path(scratch) / "cache"
            cache.mkdir()
            write_readme(cache)
            entry = write_file(cache, f"aa/{'2' * 64}-d", OLD, "payload")
            other = write_file(cache, f"bb/{'3' * 32}-a", OLD, "payload")
            real_utime = os.utime

            def refuse_one(path: object, times: object, **kwargs: object) -> None:
                if pathlib.Path(os.fspath(path)).name == entry.name:
                    raise OSError(errno.EACCES, "Permission denied")
                real_utime(path, times, **kwargs)

            out, err = io.StringIO(), io.StringIO()
            with mock.patch.object(trim_go_cache.os, "utime", side_effect=refuse_one):
                with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                    code = trim_go_cache.age(cache, STARTED)

            self.assertEqual(1, code, f"stderr:\n{err.getvalue()}")
            self.assertIn("cannot age", err.getvalue())
            self.assertEqual(
                (1, len("payload")),
                tuple(int(group) for group in AGE_SUMMARY.search(out.getvalue()).groups()),
            )
            self.assertEqual(STARTED - 2 * MARGIN_SECONDS, int(os.lstat(other).st_mtime))
            self.assertTrue(entry.exists(), "the entry that could not be aged was removed")

    def test_an_out_of_range_start_time_reports_cannot_age(self) -> None:
        """Checks an extreme --started makes age report the entry and exit 1 without a traceback."""
        with tempfile.TemporaryDirectory() as scratch:
            cache = pathlib.Path(scratch) / "cache"
            cache.mkdir()
            write_readme(cache)
            entry = write_file(cache, f"aa/{'2' * 64}-d", OLD, "payload")
            other = write_file(cache, f"bb/{'3' * 32}-a", OLD, "payload")

            huge = str(100_000_000_000_000_000_000)
            completed = run_tool(
                "--cache-dir",
                str(cache),
                "--started",
                huge,
                "--age",
                "--now",
                huge,
            )

            self.assertEqual(1, completed.returncode, f"stderr:\n{completed.stderr}")
            self.assertIn("cannot age", completed.stderr)
            self.assertNotIn("Traceback", completed.stderr)
            self.assertIn("aged 0 entries", completed.stdout)
            self.assertTrue(entry.exists(), "the entry that could not be aged was removed")
            self.assertEqual(OLD, int(os.lstat(other).st_mtime))

    def test_an_entry_it_cannot_remove_is_reported_and_the_rest_are_removed(self) -> None:
        """Checks an entry that cannot be removed is reported, the rest removed and exit 1."""
        with tempfile.TemporaryDirectory() as scratch:
            cache = pathlib.Path(scratch) / "cache"
            cache.mkdir()
            write_readme(cache)
            locked = cache / "aa"
            locked.mkdir()
            stuck = write_file(cache, f"aa/{'1' * 32}-a", OLD, "payload")
            removable = write_file(cache, f"bb/{'2' * 32}-a", OLD, "payload")
            os.chmod(locked, 0o555)
            try:
                completed = run_tool(
                    "--cache-dir", str(cache), "--started", str(STARTED), "--now", str(NOW)
                )
            finally:
                os.chmod(locked, 0o755)

            self.assertEqual(1, completed.returncode, f"stderr:\n{completed.stderr}")
            self.assertIn("cannot remove", completed.stderr)
            self.assertTrue(stuck.exists(), "the locked entry was removed")
            self.assertFalse(removable.exists(), "the removable entry was kept")
            self.assertEqual((1, len("payload")), summary(completed)[:2])


class RealToolchainTests(unittest.TestCase):
    def test_the_rebuilt_package_hits_the_cache_after_trimming(self) -> None:
        """Checks that a rebuild refreshes the entries it uses and the trim keeps them."""
        if shutil.which("go") is None:
            self.skipTest("go is not on PATH")
        with tempfile.TemporaryDirectory() as scratch:
            scratch_path = pathlib.Path(scratch)
            cache = scratch_path / "cache"
            cache.mkdir()
            modules = {}
            for name in ("a", "b"):
                module = scratch_path / name
                module.mkdir()
                (module / "go.mod").write_text(
                    MODULE.format(module=name), encoding="utf-8"
                )
                (module / "main.go").write_text(
                    SOURCE.format(package=name, marker=f"{name}-only"),
                    encoding="utf-8",
                )
                modules[name] = module
            self.env = self.go_env(cache, scratch_path / "gopath")

            for name in modules:
                self.go("build", "./...", cwd=modules[name])
            a_export = self.export_of(modules["a"])
            b_export = self.export_of(modules["b"])
            self.assertNotEqual(a_export, b_export)

            # Go refreshes an entry's mtime only once it is an hour old, so age
            # just past the margin: a smaller margin stops the rebuild below
            # from refreshing what it uses, and the case then fails.
            aged = time.time() - (MARGIN_SECONDS + 300)
            for directory, directories, files in os.walk(cache):
                for name in files:
                    os.utime(os.path.join(directory, name), (aged, aged))
                for name in directories:
                    os.utime(os.path.join(directory, name), (aged, aged))

            started = int(time.time())
            self.go("build", "./...", cwd=modules["a"])
            completed = run_tool(
                "--cache-dir", str(cache), "--started", str(started), "--now", str(int(time.time()))
            )
            self.assertEqual(0, completed.returncode, completed.stderr)

            self.assertTrue(
                os.path.exists(a_export),
                "the trim removed an entry the rebuild of a just used",
            )
            self.assertFalse(
                os.path.exists(b_export),
                "b's own entry was not deleted; the rebuild of a did not refresh every entry "
                f"it used, or the cutoff kept entries older than the margin:\n{completed.stdout}",
            )
            self.assertLess(0, summary(completed)[0], "the trim deleted nothing")

            rebuilt = self.go("build", "-x", "./...", cwd=modules["a"])
            calls = compile_calls(rebuilt.stdout + rebuilt.stderr)
            self.assertEqual(
                [],
                calls,
                "the rebuild after the trim compiled something, so the cache did not keep "
                "what the run used:\n" + "\n".join(calls),
            )

    def test_a_recent_mtime_cache_is_aged_then_rebuilt_and_trimmed(self) -> None:
        """Checks --age lets a fresh-mtime cache keep what a rebuild uses and drop the rest."""
        if shutil.which("go") is None:
            self.skipTest("go is not on PATH")
        with tempfile.TemporaryDirectory() as scratch:
            scratch_path = pathlib.Path(scratch)
            cache = scratch_path / "cache"
            cache.mkdir()
            modules = {}
            for name in ("a", "b"):
                module = scratch_path / name
                module.mkdir()
                (module / "go.mod").write_text(
                    MODULE.format(module=name), encoding="utf-8"
                )
                (module / "main.go").write_text(
                    SOURCE.format(package=name, marker=f"{name}-only"),
                    encoding="utf-8",
                )
                modules[name] = module
            self.env = self.go_env(cache, scratch_path / "gopath")
            for module in modules.values():
                self.go("build", "./...", cwd=module)
            a_export = self.export_of(modules["a"])
            b_export = self.export_of(modules["b"])
            self.assertNotEqual(a_export, b_export)

            # A recent archive preserves recent mtimes: actions/cache v6.1.0 restores
            # entries with the mtimes stored in the archive, and Go's own five-day
            # trim has already dropped anything older. Give every entry the current
            # time to model that fresh cache.
            restored = int(time.time())
            for directory, directories, files in os.walk(cache):
                for name in files:
                    os.utime(os.path.join(directory, name), (restored, restored))
                for name in directories:
                    os.utime(os.path.join(directory, name), (restored, restored))

            started = int(time.time())
            direct = run_tool(
                "--cache-dir",
                str(cache),
                "--started",
                str(started),
                "--now",
                str(int(time.time())),
            )
            self.assertEqual(0, direct.returncode, direct.stderr)
            self.assertEqual(
                (0, 0),
                summary(direct)[:2],
                "trim on a recent-mtime cache deleted entries; the premise did not hold:\n"
                + direct.stdout,
            )

            aged = run_tool(
                "--cache-dir",
                str(cache),
                "--started",
                str(started),
                "--age",
                "--now",
                str(int(time.time())),
            )
            self.assertEqual(
                0,
                aged.returncode,
                f"the age pass failed:\nstdout:\n{aged.stdout}\nstderr:\n{aged.stderr}",
            )

            self.go("build", "./...", cwd=modules["a"])
            trimmed = run_tool(
                "--cache-dir",
                str(cache),
                "--started",
                str(started),
                "--now",
                str(int(time.time())),
            )
            self.assertEqual(0, trimmed.returncode, trimmed.stderr)
            self.assertTrue(
                os.path.exists(a_export),
                "the trim removed the rebuilt module's export",
            )
            self.assertFalse(
                os.path.exists(b_export),
                "the trim kept the untouched module's export:\n" + trimmed.stdout,
            )
            self.assertLess(0, summary(trimmed)[0], "the trim deleted nothing after aging")

            rebuilt = self.go("build", "-x", "./...", cwd=modules["a"])
            calls = compile_calls(rebuilt.stdout + rebuilt.stderr)
            self.assertEqual(
                [],
                calls,
                "the rebuild after the trim compiled something:\n" + "\n".join(calls),
            )

    def go_env(self, cache: pathlib.Path, gopath: pathlib.Path) -> dict[str, str]:
        env = dict(os.environ)
        flags = [
            flag
            for flag in env.get("GOFLAGS", "").split()
            if not flag.startswith("-count=")
        ]
        env.update(
            {
                "GOCACHE": str(cache),
                "GOPATH": str(gopath),
                "GOWORK": "off",
                "GOTOOLCHAIN": "local",
                "GOPROXY": "off",
                "GOFLAGS": " ".join(flags),
            }
        )
        return env

    def go(self, *arguments: str, cwd: pathlib.Path) -> subprocess.CompletedProcess[str]:
        completed = subprocess.run(
            ["go", *arguments],
            cwd=cwd,
            env=self.env,
            capture_output=True,
            text=True,
            timeout=600,
        )
        self.assertEqual(
            0,
            completed.returncode,
            f"go {' '.join(arguments)} failed:\n{completed.stdout}\n{completed.stderr}",
        )
        return completed

    def export_of(self, module: pathlib.Path) -> str:
        return self.go("list", "-export", "-f", "{{.Export}}", ".", cwd=module).stdout.strip()


def compile_calls(output: str) -> list[str]:
    """Every compile invocation in a `go build -x` transcript."""
    calls = []
    for line in output.splitlines():
        tokens = line.split()
        if tokens and os.path.basename(tokens[0]) == "compile":
            calls.append(line)
    return calls


def job_sections(text: str) -> list[tuple[str, int, int]]:
    """Each job's name and line range under `jobs:`, its header line excluded."""
    lines = text.splitlines()
    jobs_line = next(index for index, line in enumerate(lines) if line.rstrip() == "jobs:")
    headers = [
        (index, match.group(1))
        for index, line in enumerate(lines)
        if index > jobs_line and (match := JOB_KEY.match(line))
    ]
    sections = []
    for position, (start, name) in enumerate(headers):
        end = headers[position + 1][0] if position + 1 < len(headers) else len(lines)
        sections.append((name, start + 1, end))
    return sections


def step_spans(lines: list[str], start: int, end: int) -> list[tuple[int, int]]:
    """The line span of every step in a job section, a step's own keys included."""
    starts = [index for index in range(start, end) if STEP_START.match(lines[index])]
    return [
        (first, starts[position + 1] if position + 1 < len(starts) else end)
        for position, first in enumerate(starts)
    ]


def job_steps(text: str) -> dict[str, list[str]]:
    """The step blocks of every job, in file order."""
    lines = text.splitlines()
    return {
        name: ["\n".join(lines[first:end]) for first, end in step_spans(lines, start, stop)]
        for name, start, stop in job_sections(text)
    }


def step_name(block: str) -> str:
    match = re.match(r"^\s*- name: (.+)$", block.splitlines()[0])
    return match.group(1).strip() if match else ""


def condition(block: str) -> str:
    return next(
        (line.strip() for line in block.splitlines() if line.strip().startswith("if:")),
        "",
    )


def run_script(block: str) -> str:
    """The body of a step's run: script, inline or block scalar."""
    lines = block.splitlines()
    for index, line in enumerate(lines):
        match = re.match(r"^(\s*)run:\s*(.*)$", line)
        if match is None:
            continue
        value = match.group(2).strip()
        if re.fullmatch(r"[|>][+-]?\d*", value):
            indent = len(match.group(1))
            body = []
            for following in lines[index + 1 :]:
                if following.strip() and len(following) - len(following.lstrip()) <= indent:
                    break
                body.append(following)
            return "\n".join(body)
        if value and not value.startswith("#"):
            return value
        return ""
    return ""


CACHE_PIN = "55cc8345863c7cc4c66a329aec7e433d2d1c52a9"
MODULE_KEY = "go-mod-${{ runner.os }}-${{ hashFiles('go.work', '**/go.sum', '.mise.toml') }}"
MODULE_RESTORE_KEY = "go-mod-${{ runner.os }}-"
MODULE_PATH = "${{ steps.go-cache.outputs.modcache }}"
BUILD_PATH = "${{ steps.go-cache.outputs.buildcache }}"
BUILD_JOBS = ("go-test", "go-race-pkg-1", "go-race-pkg-2", "go-race-demo")
BUILD_KEY = {
    "go-test": "go-build-go-test-${{ runner.os }}-v1",
    "go-race-pkg-1": "go-build-go-race-pkg-${{ runner.os }}-v2-1",
    "go-race-pkg-2": "go-build-go-race-pkg-${{ runner.os }}-v2-2",
    "go-race-demo": "go-build-go-race-demo-${{ runner.os }}-v1",
}
LEGACY_RACE_PKG_KEY = "go-build-go-race-pkg-${{ runner.os }}-v1"
LEGACY_RACE_PKG_RESTORE_KEY = "go-build-go-race-pkg-${{ runner.os }}-"
BUILD_RESTORE_KEYS = {
    "go-test": ["go-build-go-test-${{ runner.os }}-"],
    "go-race-pkg-1": [
        "go-build-go-race-pkg-${{ runner.os }}-v2-1",
        LEGACY_RACE_PKG_KEY,
    ],
    "go-race-pkg-2": [
        "go-build-go-race-pkg-${{ runner.os }}-v2-2",
        LEGACY_RACE_PKG_KEY,
    ],
    "go-race-demo": ["go-build-go-race-demo-${{ runner.os }}-"],
}
RESTORE_KEY_TO_BUILD = {value: job for job, value in BUILD_KEY.items()}
BUILD_STEP_ID = {
    "go-test": "build-test",
    "go-race-pkg-1": "test-race",
    "go-race-pkg-2": "test-race",
    "go-race-demo": "test-race",
}
RACE_PKG_COMMAND = (
    f"make test-race MODULES=./pkg PACKAGES='{support.PACKAGES_PLACEHOLDER}'"
)
INTEGRATION_JOBS = (
    "integration-pkg",
    "integration-demo",
    "integration-race-pkg",
    "integration-race-demo",
)
INTEGRATION_TIMEOUT_MINUTES = 240
EXPECTED_INTEGRATION_COMMANDS = {
    "integration-pkg": "make test-integration MODULES=./pkg",
    "integration-demo": "make test-integration MODULES=./starters/demo/server",
    "integration-race-pkg": "make test-integration-race MODULES=./pkg",
    "integration-race-demo": "make test-integration-race MODULES=./starters/demo/server",
}
INTEGRATION_RESTORE_IDS = {
    "go-race-pkg-1": "race-pkg-1-build-cache-restore",
    "go-race-pkg-2": "race-pkg-2-build-cache-restore",
}
MODULE_RESTORE_ID = "mod-cache-restore"
MODULE_PRUNE_ID = "mod-cache-prune"
MAIN_ONLY = "github.event_name == 'workflow_dispatch' && github.ref == 'refs/heads/main'"
BUILD_SAVE_IF = f"always() && {MAIN_ONLY} && steps.build-cache-restore.outcome == 'success'"
MODULE_BASE_IF = (
    f"always() && {MAIN_ONLY} && steps.mod-cache-restore.outcome == 'success' "
    "&& steps.mod-cache-restore.outputs.cache-hit != 'true'"
)
MODULE_PRUNE_IF = f"{MODULE_BASE_IF} && steps.build-test.outcome == 'success'"
MODULE_SAVE_IF = f"{MODULE_PRUNE_IF} && steps.mod-cache-prune.outcome == 'success'"
TRIM_COMMAND = (
    'python tools/trim_go_cache.py --cache-dir "${GOCACHE_DIR}" --started "${STARTED}"'
)
AGE_COMMAND = f"{TRIM_COMMAND} --age"
JOB_IF = "${{ github.event_name != 'pull_request' || !github.event.pull_request.draft }}"
EXPECTED_PRUNES = {
    ("go-test", "build"): (
        'python tools/prune_github_caches.py --prefix "go-build-go-test-${CACHE_OS}-" '
        '--prefix "go-${CACHE_OS}-"'
    ),
    ("go-test", "module"): (
        'python tools/prune_github_caches.py --prefix "go-mod-${CACHE_OS}-" '
        '--keep "${MODULE_KEY}"'
    ),
    ("go-race-pkg-1", "build"): (
        'python tools/prune_github_caches.py '
        '--prefix "go-build-go-race-pkg-${CACHE_OS}-v2-1" '
        '--prefix "go-build-go-race-pkg-${CACHE_OS}-v1" '
        '--prefix "go-race-pkg-${CACHE_OS}-"'
    ),
    ("go-race-pkg-2", "build"): (
        'python tools/prune_github_caches.py '
        '--prefix "go-build-go-race-pkg-${CACHE_OS}-v2-2"'
    ),
    ("go-race-demo", "build"): (
        'python tools/prune_github_caches.py --prefix "go-build-go-race-demo-${CACHE_OS}-" '
        '--prefix "go-race-demo-${CACHE_OS}-"'
    ),
}
EXPECTED_BUILD_RESTORES = {
    ("ci.yml", "static"): ("go-test",),
    ("ci.yml", "go-test"): ("go-test",),
    ("ci.yml", "go-race-pkg-1"): ("go-race-pkg-1",),
    ("ci.yml", "go-race-pkg-2"): ("go-race-pkg-2",),
    ("ci.yml", "go-race-demo"): ("go-race-demo",),
    ("integration.yml", "integration-pkg"): ("go-test",),
    ("integration.yml", "integration-demo"): ("go-test",),
    ("integration.yml", "integration-race-pkg"): ("go-race-pkg-1", "go-race-pkg-2"),
    ("integration.yml", "integration-race-demo"): ("go-race-demo",),
    ("e2e.yml", "e2e"): ("go-test",),
}
EXPECTED_CI_JOBS = (
    ("static", 60),
    ("go-test", 90),
    ("go-race-pkg-1", 120),
    ("go-race-pkg-2", 120),
    ("go-race-demo", 150),
    ("web-static-build", 60),
    ("web-test", 60),
)
EXPECTED_GATE_COMMANDS = {
    "static": "make lint tidy-check repo-check tools-test vet-web-bundle vet-integration",
    "go-test": "make build test",
    "go-race-pkg-1": RACE_PKG_COMMAND,
    "go-race-pkg-2": RACE_PKG_COMMAND,
    "go-race-demo": "make test-race MODULES=./starters/demo/server",
    "web-static-build": "make web-check-static web-check-build",
    "web-test": "make web-check-test",
}
EXPECTED_GATE_STEP_NAMES = {
    "go-race-pkg-1": "Run the pkg race detector (group 1)",
    "go-race-pkg-2": "Run the pkg race detector (group 2)",
}


def step_uses(block: str) -> str:
    for line in block.splitlines():
        stripped = line.strip()
        if stripped.startswith("uses:"):
            value = stripped.split(":", 1)[1].strip()
            return value.split()[0] if value else ""
    return ""


def cache_action(block: str) -> str:
    uses = step_uses(block)
    if uses.startswith("actions/cache/restore@"):
        return "restore"
    if uses.startswith("actions/cache/save@"):
        return "save"
    return ""


def mapping(block: str, section: str) -> dict[str, list[str]]:
    """The keys of a step's `with:` or `env:` block, block scalars as line lists."""
    lines = block.splitlines()
    start = next((i for i, line in enumerate(lines) if line.strip() == f"{section}:"), None)
    if start is None:
        return {}
    base = len(lines[start]) - len(lines[start].lstrip())
    result: dict[str, list[str]] = {}
    key_indent: int | None = None
    index = start + 1
    while index < len(lines):
        line = lines[index]
        if not line.strip():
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
                if (
                    following.strip()
                    and (len(following) - len(following.lstrip())) <= key_indent
                ):
                    break
                if following.strip():
                    body.append(following.strip())
                index += 1
            result[name] = body
            continue
        result[name] = [value.strip("\"'")] if value else []
        index += 1
    return result


def if_value(block: str) -> str:
    for line in block.splitlines():
        stripped = line.strip()
        if stripped.startswith("if:"):
            return stripped.split(":", 1)[1].strip()
    return ""


def step_attribute(block: str, name: str) -> str | None:
    """A step-level key's value, ignoring keys nested in `with:` or `env:`."""
    for line in block.splitlines():
        match = re.match(r"^ {6}(?:- )?" + re.escape(name) + r":\s*(.*)$", line)
        if match is None:
            match = re.match(r"^ {8}" + re.escape(name) + r":\s*(.*)$", line)
        if match is not None:
            return match.group(1).strip().strip("\"'")
    return None


def step_id(block: str) -> str:
    return step_attribute(block, "id") or ""


def normalized_script(block: str) -> str:
    return " ".join(run_script(block).split())


def normalized_script_lines(block: str) -> list[str]:
    return [" ".join(line.split()) for line in run_script(block).splitlines() if line.strip()]


def restore_id_for(label: str, build_job: str) -> str:
    if label == "integration.yml":
        if build_job in INTEGRATION_RESTORE_IDS:
            return INTEGRATION_RESTORE_IDS[build_job]
        if build_job == "go-race-demo":
            return "race-build-cache-restore"
    return "build-cache-restore"


def restore_continue_on_error_problems(
    label: str, job: str, step: str, kind: str
) -> list[str]:
    value = step_attribute(step, "continue-on-error")
    if label in ("integration.yml", "e2e.yml"):
        if (value or "").lower() != "true":
            return [
                f"{label} {job}: {kind} restore does not set continue-on-error: true, "
                "so a cache service error fails the run"
            ]
    elif value is not None and value.lower() != "false":
        return [
            f"{label} {job}: {kind} restore sets continue-on-error: {value}, "
            "so a cache error would not fail the run"
        ]
    return []


def sha_problems(workflows: tuple[tuple[str, str], ...]) -> list[str]:
    problems: list[str] = []
    for label, text in workflows:
        for job, steps in job_steps(text).items():
            for step in steps:
                if any(
                    "github.sha" in line
                    for line in step.splitlines()
                    if not line.strip().startswith("#")
                ):
                    problems.append(
                        f"{label} {job}: a cache step names github.sha in {step_name(step)!r}"
                    )
    return problems


def resolve_problems(text: str, label: str, job_names: tuple[str, ...]) -> list[str]:
    problems: list[str] = []
    jobs = job_steps(text)
    for job in job_names:
        if job not in jobs:
            problems.append(f"{label} {job}: the job is missing")
            continue
        steps = jobs[job]
        resolves = [
            (index, step)
            for index, step in enumerate(steps)
            if step_name(step) == "Resolve the Go cache directories"
        ]
        if len(resolves) != 1:
            problems.append(f"{label} {job}: {len(resolves)} resolve steps, not one")
            continue
        index, step = resolves[0]
        if "id: go-cache" not in step:
            problems.append(f"{label} {job}: the resolve step is not id go-cache")
        script = normalized_script(step)
        for output in ("modcache=$(go env GOMODCACHE)", "buildcache=$(go env GOCACHE)"):
            if output not in script:
                problems.append(
                    f"{label} {job}: the resolve step does not write {output.split('=')[0]}"
                )
        if job in WRITER_JOBS and "started=$(date +%s)" not in script:
            problems.append(f"{label} {job}: the resolve step does not write started")
        restores = [
            step_index
            for step_index, candidate in enumerate(steps)
            if cache_action(candidate) == "restore"
            and mapping(candidate, "with").get("key", [""])[0].startswith("go-")
        ]
        if restores and index >= restores[0]:
            problems.append(f"{label} {job}: the resolve step does not precede the cache restore")
    return problems


def module_restore_problems(
    text: str, label: str, job_names: tuple[str, ...]
) -> list[str]:
    problems: list[str] = []
    jobs = job_steps(text)
    for job in job_names:
        if job not in jobs:
            continue
        found = []
        for step in jobs[job]:
            if cache_action(step) != "restore":
                continue
            values = mapping(step, "with")
            keys = values.get("key", [])
            if keys and keys[0] == MODULE_KEY:
                found.append((step, values))
            elif keys and keys[0].startswith("go-mod-"):
                problems.append(
                    f"{label} {job}: a module restore has an unexpected key {keys[0]!r}"
                )
        if len(found) != 1:
            problems.append(f"{label} {job}: {len(found)} module cache restore steps, not one")
            continue
        step, values = found[0]
        if step_uses(step) != f"actions/cache/restore@{CACHE_PIN}":
            problems.append(
                f"{label} {job}: module restore does not use the pinned cache restore action"
            )
        if step_id(step) != MODULE_RESTORE_ID:
            problems.append(
                f"{label} {job}: module restore id is {step_id(step)!r}, "
                f"not {MODULE_RESTORE_ID!r}"
            )
        if values.get("path") != [MODULE_PATH]:
            problems.append(
                f"{label} {job}: module restore path is {values.get('path')!r}, not only modcache"
            )
        if values.get("restore-keys") != [MODULE_RESTORE_KEY]:
            problems.append(
                f"{label} {job}: module restore-keys are {values.get('restore-keys')!r}"
            )
        problems.extend(restore_continue_on_error_problems(label, job, step, "module"))
    return problems


def build_restore_problems(
    workflows: tuple[tuple[str, str, tuple[str, ...]], ...]
) -> list[str]:
    problems: list[str] = []
    for label, text, job_names in workflows:
        jobs = job_steps(text)
        for job in job_names:
            if job not in jobs:
                continue
            expected = EXPECTED_BUILD_RESTORES[(label, job)]
            found: dict[str, list[tuple[str, dict[str, list[str]]]]] = {}
            order: list[str] = []
            unexpected: list[str] = []
            for step in jobs[job]:
                if cache_action(step) != "restore":
                    continue
                values = mapping(step, "with")
                keys = values.get("key", [])
                key = keys[0] if keys else ""
                if key in RESTORE_KEY_TO_BUILD:
                    build_job = RESTORE_KEY_TO_BUILD[key]
                    found.setdefault(build_job, []).append((step, values))
                    order.append(build_job)
                elif key.startswith("go-") and not key.startswith("go-mod-"):
                    unexpected.append(key)
            if sorted(found) != sorted(expected) or any(
                len(entries) != 1 for entries in found.values()
            ):
                problems.append(
                    f"{label} {job}: build cache restores are "
                    f"{sorted((name, len(entries)) for name, entries in found.items())}, "
                    f"not one each of {list(expected)}"
                )
            elif order != list(expected):
                problems.append(
                    f"{label} {job}: build cache restore steps are ordered {order}, "
                    f"not {list(expected)}"
                )
            if unexpected:
                problems.append(f"{label} {job}: unexpected Go cache restore keys {unexpected}")
            for build_job in expected:
                entries = found.get(build_job, [])
                if len(entries) != 1:
                    continue
                step, values = entries[0]
                if step_uses(step) != f"actions/cache/restore@{CACHE_PIN}":
                    problems.append(
                        f"{label} {job}: {build_job} build restore does not use the pinned "
                        "cache restore action"
                    )
                expected_id = restore_id_for(label, build_job)
                if step_id(step) != expected_id:
                    problems.append(
                        f"{label} {job}: {build_job} build restore id is "
                        f"{step_id(step)!r}, not {expected_id!r}"
                    )
                if values.get("path") != [BUILD_PATH]:
                    problems.append(
                        f"{label} {job}: {build_job} build restore path is "
                        f"{values.get('path')!r}, not only buildcache"
                    )
                if values.get("restore-keys") != BUILD_RESTORE_KEYS[build_job]:
                    problems.append(
                        f"{label} {job}: {build_job} build restore-keys are "
                        f"{values.get('restore-keys')!r}"
                    )
                problems.extend(
                    restore_continue_on_error_problems(label, job, step, "build")
                )
    return problems


def prune_step_problems(step: str, job: str, kind: str) -> list[str]:
    problems: list[str] = []
    expected = EXPECTED_PRUNES[(job, kind)]
    script = normalized_script(step)
    if script != expected:
        problems.append(
            f"{job}: {kind} prune runs {script!r}, not exactly {expected!r}"
        )
    if "${{" in run_script(step):
        problems.append(f"{job}: {kind} prune expands a workflow expression in its run script")
    env = mapping(step, "env")
    if env.get("GITHUB_TOKEN") != ["${{ github.token }}"]:
        problems.append(f"{job}: {kind} prune does not set GITHUB_TOKEN from github.token")
    if env.get("CACHE_OS") != ["${{ runner.os }}"]:
        problems.append(f"{job}: {kind} prune does not set CACHE_OS from runner.os")
    if kind == "module" and env.get("MODULE_KEY") != [MODULE_KEY]:
        problems.append(f"{job}: module prune does not set MODULE_KEY to the module cache key")
    if "continue-on-error" in step:
        problems.append(f"{job}: {kind} prune can fail without failing the run")
    return problems


def trim_step_problems(step: str, job: str, expected_if: str) -> list[str]:
    problems: list[str] = []
    if step_name(step) != TRIM_STEP_NAME:
        problems.append(
            f"{job}: the trim step is {step_name(step)!r}, not {TRIM_STEP_NAME!r}"
        )
    if if_value(step) != expected_if:
        problems.append(f"{job}: the trim step's if: is {if_value(step)!r}, not {expected_if!r}")
    script = run_script(step)
    commands = [line for line in normalized_script_lines(step) if TRIM_CALL in line]
    if commands != [TRIM_COMMAND]:
        problems.append(
            f"{job}: the trim command is {commands!r}, not {[TRIM_COMMAND]!r}"
        )
    if "${{" in script:
        problems.append(f"{job}: the trim step expands a workflow expression in its run script")
    if "continue-on-error" in step:
        problems.append(f"{job}: the trim step can fail without failing the run")
    env = mapping(step, "env")
    if env.get("STARTED") != ["${{ steps.go-cache.outputs.started }}"]:
        problems.append(f"{job}: the trim step does not take STARTED from the go-cache step")
    if env.get("GOCACHE_DIR") != [BUILD_PATH]:
        problems.append(f"{job}: the trim step does not take GOCACHE_DIR from buildcache")
    if env.get("GOMODCACHE_DIR") != [MODULE_PATH]:
        problems.append(f"{job}: the trim step does not take GOMODCACHE_DIR from modcache")
    return problems


def save_problems(text: str, label: str = "ci.yml") -> list[str]:
    """Every way a Go cache save, its prune step or its trim step is missing or wrong."""
    problems: list[str] = []
    saves: list[tuple[str, str]] = []
    for job, steps in job_steps(text).items():
        for index, step in enumerate(steps):
            if cache_action(step) != "save":
                continue
            values = mapping(step, "with")
            paths = values.get("path", [])
            keys = values.get("key", [])
            key = keys[0] if keys else ""
            if not key.startswith("go-") and paths not in ([MODULE_PATH], [BUILD_PATH]):
                continue
            uses = step_uses(step)
            if uses != f"actions/cache/save@{CACHE_PIN}":
                problems.append(
                    f"{label} {job}: a cache save uses {uses!r}, not the pinned save action"
                )
            if paths == [MODULE_PATH]:
                kind = "module"
                expected_if = MODULE_SAVE_IF
                expected_prune_if = MODULE_PRUNE_IF
                if key != MODULE_KEY:
                    problems.append(f"{label} {job}: module save key is {key!r}")
                if job != "go-test":
                    problems.append(f"{label} {job}: module cache is saved outside go-test")
            elif paths == [BUILD_PATH]:
                kind = "build"
                expected_if = BUILD_SAVE_IF
                expected_prune_if = BUILD_SAVE_IF
                expected_key = BUILD_KEY.get(job, "")
                if key != expected_key:
                    problems.append(
                        f"{label} {job}: build save key is {key!r}, not {expected_key!r}"
                    )
                if job not in WRITER_JOBS:
                    problems.append(f"{label} {job}: build cache is saved outside the writer jobs")
            else:
                problems.append(
                    f"{label} {job}: cache save path is {paths!r}, "
                    "neither only modcache nor only buildcache"
                )
                continue
            saves.append((job, kind))
            if if_value(step) != expected_if:
                problems.append(
                    f"{label} {job}: {kind} save if: is {if_value(step)!r}, not {expected_if!r}"
                )
            if "continue-on-error" in step:
                problems.append(f"{label} {job}: {kind} save can fail without failing the run")
            if index == 0:
                problems.append(f"{label} {job}: {kind} save has no step before it")
                continue
            prune = steps[index - 1]
            if cache_action(prune) or "actions/cache" in prune:
                problems.append(
                    f"{label} {job}: the step before {kind} save is a cache action, not its prune"
                )
                continue
            if if_value(prune) != expected_prune_if:
                problems.append(
                    f"{label} {job}: {kind} prune if: is {if_value(prune)!r}, "
                    f"not {expected_prune_if!r}"
                )
            if kind == "module" and step_id(prune) != MODULE_PRUNE_ID:
                problems.append(
                    f"{label} {job}: module prune id is {step_id(prune)!r}, "
                    f"not {MODULE_PRUNE_ID!r}"
                )
            problems.extend(prune_step_problems(prune, job, kind))
            if kind == "build":
                if index < 2:
                    problems.append(f"{label} {job}: build save has no trim step before its prune")
                    continue
                trim = steps[index - 2]
                problems.extend(trim_step_problems(trim, job, expected_if))
    expected_saves = [
        ("go-test", "build"),
        ("go-test", "module"),
        ("go-race-pkg-1", "build"),
        ("go-race-pkg-2", "build"),
        ("go-race-demo", "build"),
    ]
    if sorted(saves) != sorted(expected_saves):
        problems.append(
            f"{label}: cache saves are {sorted(saves)}, not {sorted(expected_saves)}"
        )
    return problems


def age_problems(text: str, label: str = "ci.yml") -> list[str]:
    """Every way a writer job's age step is missing, misplaced or misconfigured."""
    problems: list[str] = []
    jobs = job_steps(text)
    for job in WRITER_JOBS:
        if job not in jobs:
            continue
        steps = jobs[job]
        restore_indexes = [
            index
            for index, step in enumerate(steps)
            if cache_action(step) == "restore"
            and mapping(step, "with").get("key") == [BUILD_KEY[job]]
        ]
        ages = [
            (index, step)
            for index, step in enumerate(steps)
            if step_name(step) == AGE_STEP_NAME
        ]
        if len(ages) != 1:
            problems.append(f"{label} {job}: {len(ages)} age steps, not one")
            continue
        age_index, age_step = ages[0]
        if len(restore_indexes) != 1:
            problems.append(f"{label} {job}: cannot place the age step against one build restore")
        elif age_index != restore_indexes[0] + 1:
            problems.append(
                f"{label} {job}: the age step is not immediately after the build restore"
            )
        build_step = next(
            (
                index
                for index, step in enumerate(steps)
                if re.search(r"(?<![\w./-])make\s+(build test|test-race)\b", run_script(step))
            ),
            None,
        )
        if build_step is None:
            problems.append(f"{label} {job}: the job runs no build or race step")
        elif age_index >= build_step:
            problems.append(f"{label} {job}: the age step is not before the build or test step")
        if if_value(age_step) != BUILD_SAVE_IF:
            problems.append(
                f"{label} {job}: the age step's if: is {if_value(age_step)!r}, "
                f"not {BUILD_SAVE_IF!r}"
            )
        env = mapping(age_step, "env")
        if env.get("STARTED") != ["${{ steps.go-cache.outputs.started }}"]:
            problems.append(f"{label} {job}: the age step does not take STARTED from the go-cache step")
        if env.get("GOCACHE_DIR") != [BUILD_PATH]:
            problems.append(f"{label} {job}: the age step does not take GOCACHE_DIR from buildcache")
        script = run_script(age_step)
        normalized = " ".join(script.split())
        if "${{" in script:
            problems.append(f"{label} {job}: the age step expands a workflow expression in its run script")
        commands = [line for line in normalized_script_lines(age_step) if TRIM_CALL in line]
        if commands != [AGE_COMMAND]:
            problems.append(
                f"{label} {job}: the age command is {commands!r}, not {[AGE_COMMAND]!r}"
            )
        if '[ -d "${GOCACHE_DIR}" ]' not in normalized:
            problems.append(
                f"{label} {job}: the age step does not guard on the cache directory existing"
            )
        if "continue-on-error" in age_step:
            problems.append(f"{label} {job}: the age step can fail without failing the run")
    return problems


def build_step_problems(text: str, label: str = "ci.yml") -> list[str]:
    """Every way a writer job's build or test step lacks its expected id."""
    problems: list[str] = []
    jobs = job_steps(text)
    for job in WRITER_JOBS:
        if job not in jobs:
            problems.append(f"{label} {job}: the job is missing")
            continue
        build_steps = [
            step
            for step in jobs[job]
            if re.search(r"(?<![\w./-])make\s+(build test|test-race)\b", run_script(step))
        ]
        if len(build_steps) != 1:
            problems.append(
                f"{label} {job}: {len(build_steps)} build or race steps, not one"
            )
            continue
        expected_id = BUILD_STEP_ID[job]
        if step_id(build_steps[0]) != expected_id:
            problems.append(
                f"{label} {job}: build step id is {step_id(build_steps[0])!r}, "
                f"not {expected_id!r}"
            )
    return problems


def top_level_permissions(text: str) -> dict[str, str]:
    lines = text.splitlines()
    start = next((i for i, line in enumerate(lines) if line.rstrip() == "permissions:"), None)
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
            perms[match.group(1)] = match.group(2).strip().strip("\"'")
    return perms


def job_permissions(text: str) -> dict[str, dict[str, str] | str]:
    lines = text.splitlines()
    perms: dict[str, dict[str, str] | str] = {}
    for name, start, end in job_sections(text):
        job_block = lines[start:end]
        job_perms: dict[str, str] | str = {}
        for index, line in enumerate(job_block):
            match = re.match(r"^    permissions:\s*(.*)$", line)
            if match is None:
                continue
            inline = match.group(1).split("#", 1)[0].strip().strip("\"'")
            if inline:
                job_perms = inline
                break
            mapping_perms: dict[str, str] = {}
            for following in job_block[index + 1 :]:
                if not following.strip() or following.lstrip().startswith("#"):
                    continue
                if not following.startswith("      "):
                    break
                entry = re.match(r"^      ([A-Za-z0-9_-]+):\s*(.*)$", following)
                if entry:
                    mapping_perms[entry.group(1)] = (
                        entry.group(2).strip().strip("\"'")
                    )
            job_perms = mapping_perms
            break
        perms[name] = job_perms
    return perms


FRONTEND_WRITER_JOBS = {("ci.yml", "web-static-build"), ("e2e.yml", "e2e")}


def permission_problems(workflows: tuple[tuple[str, str], ...]) -> list[str]:
    problems: list[str] = []
    for label, text in workflows:
        workflow_perms = top_level_permissions(text)
        if workflow_perms != {"contents": "read"}:
            problems.append(
                f"{label}: workflow permissions are {workflow_perms}, not exactly contents: read"
            )
        for job, perms in job_permissions(text).items():
            if isinstance(perms, str):
                problems.append(
                    f"{label} {job}: job permissions shorthand {perms!r} is not a mapping"
                )
                continue
            if label == "ci.yml" and job in WRITER_JOBS:
                if perms != {"contents": "read", "actions": "write"}:
                    problems.append(
                        f"{label} {job}: job permissions are {perms}, "
                        "not contents: read and actions: write"
                    )
            elif (label, job) in FRONTEND_WRITER_JOBS:
                if perms not in (
                    {},
                    {"contents": "read"},
                    {"contents": "read", "actions": "write"},
                ):
                    problems.append(
                        f"{label} {job}: job permissions are {perms}, "
                        "not contents: read with optional actions: write"
                    )
            elif perms:
                problems.append(
                    f"{label} {job}: job has permissions {perms}, not only workflow-level"
                )
    return problems


def restore_only_problems(text: str, label: str) -> list[str]:
    """Every Go cache step in a restore-only workflow must be a guarded restore."""
    problems: list[str] = []
    for job, steps in job_steps(text).items():
        for step in steps:
            uses = step_uses(step)
            action = cache_action(step)
            values = mapping(step, "with")
            keys = values.get("key", [])
            key = keys[0] if keys else ""
            paths = values.get("path")
            is_go = key.startswith("go-") or paths in ([MODULE_PATH], [BUILD_PATH])
            if action == "save" and is_go:
                problems.append(
                    f"{label} {job}: restore-only workflow saves Go cache {key!r}"
                )
            elif (
                uses.startswith("actions/cache@")
                and not action
                and is_go
            ):
                problems.append(
                    f"{label} {job}: restore-only workflow uses a combined cache "
                    f"action on Go cache {key!r}"
                )
            elif action == "restore" and is_go:
                if key != MODULE_KEY and key not in RESTORE_KEY_TO_BUILD:
                    problems.append(f"{label} {job}: unexpected Go restore key {key!r}")
                if paths not in ([MODULE_PATH], [BUILD_PATH]):
                    problems.append(
                        f"{label} {job}: restore path is {paths!r}, not only a Go cache"
                    )
            script = run_script(step)
            if TRIM_CALL in script or re.search(r"--age\b", script):
                problems.append(
                    f"{label} {job}: restore-only workflow runs the Go cache trimmer"
                )
            for line in script.splitlines():
                if PRUNE_CALL in line and re.search(r"--prefix\s+[\"']?go-", line):
                    problems.append(
                        f"{label} {job}: restore-only workflow prunes Go cache entries"
                    )
    return problems


def yaml_mapping_keys(block: list[str]) -> list[tuple[int, str]]:
    """Each mapping key in a YAML block with its indentation, skipping block scalar bodies."""
    keys: list[tuple[int, str]] = []
    scalar_indent: int | None = None
    for line in block:
        if not line.strip():
            continue
        indent = len(line) - len(line.lstrip())
        if scalar_indent is not None:
            if indent > scalar_indent:
                continue
            scalar_indent = None
        if line.lstrip().startswith("#"):
            continue
        match = re.match(
            r"^(\s*)(?:-\s+)?[\"']?([A-Za-z0-9_-]+)[\"']?:\s*(.*)$", line
        )
        if match is None:
            continue
        key = match.group(2)
        keys.append((indent, key))
        value = match.group(3).strip()
        if re.fullmatch(r"[|>][+-]?\d*(?:\s+#.*)?", value):
            scalar_indent = indent
    return keys


def integration_invariant_problems(text: str) -> list[str]:
    """Checks integration.yml's job set, step ordering and restore-only constraints."""
    problems: list[str] = []
    sections = job_sections(text)
    names = [name for name, _, _ in sections]
    if names != list(INTEGRATION_JOBS):
        problems.append(
            f"integration.yml: job names are {names}, not {list(INTEGRATION_JOBS)}"
        )
    lines = text.splitlines()
    jobs = job_steps(text)
    for name, start, end in sections:
        if name not in EXPECTED_INTEGRATION_COMMANDS:
            continue
        block = lines[start:end]
        for indent, key in yaml_mapping_keys(block):
            if indent == 4 and key in ("needs", "strategy", "matrix"):
                problems.append(f"integration.yml {name}: job sets {key}:")
            elif indent == 6 and key == "matrix":
                problems.append(f"integration.yml {name}: job sets matrix:")
        timeouts = [
            int(match.group(1))
            for line in block
            if (match := re.match(r"^    timeout-minutes:\s*(\d+)\s*$", line))
        ]
        if timeouts != [INTEGRATION_TIMEOUT_MINUTES]:
            problems.append(
                f"integration.yml {name}: timeout-minutes is {timeouts}, "
                f"not {INTEGRATION_TIMEOUT_MINUTES}"
            )
        if any(re.match(r"^    continue-on-error:", line) for line in block):
            problems.append(f"integration.yml {name}: job sets continue-on-error")
        steps = jobs[name]
        tests = [
            (index, step)
            for index, step in enumerate(steps)
            if re.search(r"(?<![\w./-])make\s+test-", run_script(step))
        ]
        expected_command = EXPECTED_INTEGRATION_COMMANDS[name]
        if len(tests) != 1:
            problems.append(
                f"integration.yml {name}: {len(tests)} make test steps, not one"
            )
        elif normalized_script(tests[0][1]) != expected_command:
            problems.append(
                f"integration.yml {name}: test command is "
                f"{normalized_script(tests[0][1])!r}, not {expected_command!r}"
            )
        resolves = [
            index
            for index, step in enumerate(steps)
            if step_name(step) == "Resolve the Go cache directories"
        ]
        resolve_index = resolves[0] if len(resolves) == 1 else None
        test_index = tests[0][0] if len(tests) == 1 else None
        for index, step in enumerate(steps):
            if cache_action(step) != "restore":
                continue
            if resolve_index is not None and index <= resolve_index:
                problems.append(
                    f"integration.yml {name}: a restore step is before the go-cache step"
                )
            if test_index is not None and index >= test_index:
                problems.append(
                    f"integration.yml {name}: a restore step is not before the test step"
                )
        for step in steps:
            if cache_action(step) != "restore" and step_attribute(
                step, "continue-on-error"
            ) is not None:
                problems.append(
                    f"integration.yml {name}: step {step_name(step)!r} sets continue-on-error"
                )
    if re.search(r"(?<![\w-])actions:\s*['\"]?write\b", text):
        problems.append("integration.yml: the workflow requests actions: write")
    if "GITHUB_TOKEN" in text:
        problems.append("integration.yml: the workflow references GITHUB_TOKEN")
    return problems


def workflow_env_values(text: str) -> dict[str, str]:
    lines = text.splitlines()
    start = next((i for i, line in enumerate(lines) if line.rstrip() == "env:"), None)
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
            values[match.group(1)] = match.group(2).strip().strip("\"'")
    return values


def ci_invariant_problems(text: str, label: str = "ci.yml") -> list[str]:
    problems: list[str] = []
    sections = job_sections(text)
    names = [name for name, _, _ in sections]
    expected_names = [name for name, _ in EXPECTED_CI_JOBS]
    if names != expected_names:
        problems.append(f"{label}: job names are {names}, not {expected_names}")
    lines = text.splitlines()
    for name, start, end in sections:
        expected_timeout = dict(EXPECTED_CI_JOBS).get(name)
        if expected_timeout is None:
            continue
        block = lines[start:end]
        timeouts = [
            int(match.group(1))
            for line in block
            if (match := re.match(r"^    timeout-minutes:\s*(\d+)\s*$", line))
        ]
        job_ifs = [
            match.group(1).strip()
            for line in block
            if (match := re.match(r"^    if:\s*(.*)$", line))
        ]
        if timeouts != [expected_timeout]:
            problems.append(
                f"{label} {name}: timeout-minutes is {timeouts}, not {expected_timeout}"
            )
        if job_ifs != [JOB_IF]:
            problems.append(f"{label} {name}: job if is {job_ifs}, not {JOB_IF!r}")
        job_continue = [
            line.strip()
            for line in block
            if re.match(r"^    continue-on-error:", line)
        ]
        if job_continue:
            problems.append(
                f"{label} {name}: job sets {', '.join(job_continue)}, so its failure would not fail the run"
            )
        gate_steps = [
            step
            for step in job_steps(text).get(name, [])
            if re.search(r"(?<![\w./-])make\s+", run_script(step))
        ]
        expected_command = EXPECTED_GATE_COMMANDS[name]
        if len(gate_steps) != 1:
            problems.append(f"{label} {name}: {len(gate_steps)} gate steps, not one")
            continue
        gate = gate_steps[0]
        actual_command = normalized_script(gate)
        if support.mask_packages_list(actual_command) != support.mask_packages_list(
            expected_command
        ):
            problems.append(
                f"{label} {name}: gate command is {actual_command!r}, "
                f"not {expected_command!r}"
            )
        if if_value(gate):
            problems.append(f"{label} {name}: gate step has if: {if_value(gate)!r}, not none")
        if name in EXPECTED_GATE_STEP_NAMES and step_name(gate) != EXPECTED_GATE_STEP_NAMES[name]:
            problems.append(
                f"{label} {name}: gate step name is {step_name(gate)!r}, "
                f"not {EXPECTED_GATE_STEP_NAMES[name]!r}"
            )
        if "continue-on-error" in gate:
            problems.append(f"{label} {name}: gate step can fail without failing the run")
    env = workflow_env_values(text)
    if env.get("GATE_JOBS") != "4":
        problems.append(f"{label}: GATE_JOBS is {env.get('GATE_JOBS')!r}, not '4'")
    if env.get("GOFLAGS") != "-count=1":
        problems.append(f"{label}: GOFLAGS is {env.get('GOFLAGS')!r}, not '-count=1'")
    return problems


def policy_problems(ci_text: str, integration_text: str, e2e_text: str) -> list[str]:
    """Every way the Go cache policy across the three workflows is broken."""
    workflows = (
        ("ci.yml", ci_text),
        ("integration.yml", integration_text),
        ("e2e.yml", e2e_text),
    )
    problems: list[str] = []
    problems.extend(sha_problems(workflows))
    problems.extend(permission_problems(workflows))
    problems.extend(ci_invariant_problems(ci_text))
    ci_go_jobs = (
        "static",
        "go-test",
        "go-race-pkg-1",
        "go-race-pkg-2",
        "go-race-demo",
    )
    job_map = (
        ("ci.yml", ci_text, ci_go_jobs),
        ("integration.yml", integration_text, INTEGRATION_JOBS),
        ("e2e.yml", e2e_text, ("e2e",)),
    )
    build_workflows = (
        ("ci.yml", ci_text, ci_go_jobs),
        ("integration.yml", integration_text, INTEGRATION_JOBS),
        ("e2e.yml", e2e_text, ("e2e",)),
    )
    for label, text, job_names in job_map:
        problems.extend(resolve_problems(text, label, job_names))
        problems.extend(module_restore_problems(text, label, job_names))
    problems.extend(build_restore_problems(build_workflows))
    problems.extend(save_problems(ci_text))
    problems.extend(age_problems(ci_text))
    problems.extend(build_step_problems(ci_text))
    problems.extend(timestamp_problems(ci_text))
    problems.extend(reporting_problems(ci_text))
    problems.extend(restore_only_problems(integration_text, "integration.yml"))
    problems.extend(restore_only_problems(e2e_text, "e2e.yml"))
    problems.extend(integration_invariant_problems(integration_text))
    return problems


def timestamp_problems(text: str) -> list[str]:
    """Every way the run's start time is recorded or read in the wrong place."""
    problems: list[str] = []
    for job, steps in job_steps(text).items():
        trims = [step for step in steps if step_name(step) == TRIM_STEP_NAME]
        if not trims:
            continue
        restores = [index for index, step in enumerate(steps) if "actions/cache/restore" in step]
        recorded = [
            index
            for index, step in enumerate(steps)
            if "started=" in step and "GITHUB_OUTPUT" in step
        ]
        if not restores:
            problems.append(f"{job}: there is no cache restore step")
            continue
        if len(recorded) != 1:
            problems.append(f"{job}: {len(recorded)} steps write a started output, not one")
            continue
        if recorded[0] >= restores[0]:
            problems.append(f"{job}: the started output is written after the cache restore")
        if "id: go-cache" not in steps[recorded[0]]:
            problems.append(f"{job}: the started output is not an output of the go-cache step")
        for trim in trims:
            if "steps.go-cache.outputs.started" not in trim:
                problems.append(f"{job}: the trim step does not read steps.go-cache.outputs.started")
    return problems


def reporting_problems(text: str) -> list[str]:
    """Every way a trim step fails to report the caches' sizes on both sides."""
    problems: list[str] = []
    for job, steps in job_steps(text).items():
        for step in steps:
            if step_name(step) != TRIM_STEP_NAME:
                continue
            lines = step.splitlines()
            du = [index for index, line in enumerate(lines) if "du -sh" in line]
            calls = [index for index, line in enumerate(lines) if TRIM_CALL in line]
            if len(du) != 2:
                problems.append(
                    f"{job}: the trim step prints du -sh {len(du)} times, "
                    "not once before and once after"
                )
                continue
            if calls and not du[0] < calls[0] < du[1]:
                problems.append(f"{job}: the trim step does not print du -sh on both sides of the trim")
            for index in du:
                for directory in ("GOCACHE", "GOMODCACHE"):
                    if directory not in lines[index]:
                        problems.append(
                            f"{job}: the du -sh line at {index + 1} does not cover {directory}"
                        )
            for output in ("buildcache", "modcache"):
                if f"steps.go-cache.outputs.{output}" not in step:
                    problems.append(f"{job}: the trim step does not take {output} from the go-cache step")
    return problems


def mutate_first_step(
    text: str,
    matches: Callable[[str], bool],
    mutate: Callable[[str], str | None],
) -> str:
    """Apply mutate to the first step matching the predicate; None deletes it."""
    lines = text.splitlines()
    for _, start, end in job_sections(text):
        for first, stop in step_spans(lines, start, end):
            block = "\n".join(lines[first:stop])
            if not matches(block):
                continue
            replacement = mutate(block)
            if replacement is None:
                del lines[first:stop]
            else:
                lines[first:stop] = replacement.splitlines()
            return "\n".join(lines) + "\n"
    raise AssertionError("ci.yml has no matching step")


def mutate_first_trim_step(text: str, mutate: Callable[[str], str | None]) -> str:
    """Apply mutate to the first trim step; None deletes it."""
    return mutate_first_step(text, lambda block: step_name(block) == TRIM_STEP_NAME, mutate)


def mutate_step_in_job(
    text: str,
    job: str,
    matches: Callable[[str], bool],
    mutate: Callable[[str], str | None],
) -> str:
    """Apply mutate to the first matching step in one job; None deletes it."""
    lines = text.splitlines()
    for name, start, end in job_sections(text):
        if name != job:
            continue
        for first, stop in step_spans(lines, start, end):
            block = "\n".join(lines[first:stop])
            if not matches(block):
                continue
            replacement = mutate(block)
            if replacement is None:
                del lines[first:stop]
            else:
                lines[first:stop] = replacement.splitlines()
            return "\n".join(lines) + "\n"
    raise AssertionError(f"ci.yml job {job} has no matching step")


def mutate_job(text: str, job: str, mutate: Callable[[str], str]) -> str:
    """Apply mutate to one job's text block."""
    lines = text.splitlines()
    for name, start, end in job_sections(text):
        if name != job:
            continue
        block = "\n".join(lines[start:end])
        replacement = mutate(block)
        if replacement == block:
            raise AssertionError(f"mutation changed nothing in job {job}")
        lines[start:end] = replacement.splitlines()
        return "\n".join(lines) + "\n"
    raise AssertionError(f"ci.yml has no job {job}")


def move_started_after_restore(text: str) -> str:
    """Swap a job's resolve and restore steps, so its start time is recorded late."""
    lines = text.splitlines()
    for _, start, end in job_sections(text):
        spans = step_spans(lines, start, end)
        blocks = ["\n".join(lines[first:stop]) for first, stop in spans]
        if not any(step_name(block) == TRIM_STEP_NAME for block in blocks):
            continue
        for index in range(len(blocks) - 1):
            if "started=" in blocks[index] and "actions/cache/restore" in blocks[index + 1]:
                (first, stop), (later, last) = spans[index], spans[index + 1]
                lines[first:last] = lines[later:last] + lines[first:stop]
                return "\n".join(lines) + "\n"
    raise AssertionError("ci.yml records the start time after restoring the caches")


def move_test_before_restores(text: str, job: str) -> str:
    """Move a job's make test step before its first cache restore step."""
    lines = text.splitlines()
    for name, start, end in job_sections(text):
        if name != job:
            continue
        spans = step_spans(lines, start, end)
        blocks = ["\n".join(lines[first:stop]) for first, stop in spans]
        test_index = next(
            (
                index
                for index, block in enumerate(blocks)
                if re.search(r"(?<![\w./-])make\s+test-", run_script(block))
            ),
            None,
        )
        restore_index = next(
            (
                index
                for index, block in enumerate(blocks)
                if cache_action(block) == "restore"
            ),
            None,
        )
        if test_index is None or restore_index is None or test_index <= restore_index:
            raise AssertionError("the job does not run its test step after its restores")
        test_first, test_stop = spans[test_index]
        test_lines = lines[test_first:test_stop]
        del lines[test_first:test_stop]
        restore_first = spans[restore_index][0]
        if restore_first > test_first:
            restore_first -= test_stop - test_first
        lines[restore_first:restore_first] = test_lines
        return "\n".join(lines) + "\n"
    raise AssertionError(f"workflow has no job {job}")


def move_resolve_after_restore(text: str, job: str) -> str:
    """Move a job's go-cache resolve step after its cache restore steps."""
    lines = text.splitlines()
    for name, start, end in job_sections(text):
        if name != job:
            continue
        spans = step_spans(lines, start, end)
        blocks = ["\n".join(lines[first:stop]) for first, stop in spans]
        resolve_index = next(
            (
                index
                for index, block in enumerate(blocks)
                if step_name(block) == "Resolve the Go cache directories"
            ),
            None,
        )
        restore_indexes = [
            index
            for index, block in enumerate(blocks)
            if cache_action(block) == "restore"
        ]
        if (
            resolve_index is None
            or not restore_indexes
            or resolve_index > max(restore_indexes)
        ):
            raise AssertionError("the resolve step does not precede the restores")
        resolve_first, resolve_stop = spans[resolve_index]
        resolve_lines = lines[resolve_first:resolve_stop]
        del lines[resolve_first:resolve_stop]
        shift = resolve_stop - resolve_first
        insert_at = spans[max(restore_indexes)][1] - shift
        lines[insert_at:insert_at] = resolve_lines
        return "\n".join(lines) + "\n"
    raise AssertionError(f"workflow has no job {job}")


class WorkflowGuardTests(unittest.TestCase):
    @staticmethod
    def workflows() -> tuple[str, str, str]:
        return (
            CI.read_text(encoding="utf-8"),
            INTEGRATION.read_text(encoding="utf-8"),
            E2E.read_text(encoding="utf-8"),
        )

    def test_each_go_cache_save_step_follows_its_trim_and_prune(self) -> None:
        """Checks the Go cache saves follow their gated prune and trim steps."""
        ci_text, _, _ = self.workflows()
        problems = save_problems(ci_text)
        self.assertEqual([], problems, "\n".join(problems))

    def test_the_start_time_precedes_the_restore_and_the_age_and_trim_read_it(self) -> None:
        """Checks each writer job records its start time before restoring and uses it."""
        ci_text, _, _ = self.workflows()
        problems = timestamp_problems(ci_text) + age_problems(ci_text)
        self.assertEqual([], problems, "\n".join(problems))

    def test_each_trim_step_reports_both_caches_before_and_after(self) -> None:
        """Checks each trim step prints both cache sizes on both sides of the trim."""
        ci_text, _, _ = self.workflows()
        problems = reporting_problems(ci_text)
        self.assertEqual([], problems, "\n".join(problems))

    def test_the_go_cache_policy_holds_across_the_three_workflows(self) -> None:
        """Checks cache keys, paths, age, prune, save, permissions and restore-only jobs."""
        ci_text, integration_text, e2e_text = self.workflows()
        problems = policy_problems(ci_text, integration_text, e2e_text)
        self.assertEqual([], problems, "\n".join(problems))

    def test_the_split_race_pkg_jobs_keep_independent_caches(self) -> None:
        """Checks both split jobs have independent save, restore, trim and prune wiring."""
        ci_text, _, _ = self.workflows()
        jobs = job_steps(ci_text)
        lines = ci_text.splitlines()
        for job, sibling in (
            ("go-race-pkg-1", "go-race-pkg-2"),
            ("go-race-pkg-2", "go-race-pkg-1"),
        ):
            with self.subTest(job=job):
                steps = jobs[job]
                saves = [step for step in steps if cache_action(step) == "save"]
                self.assertEqual(1, len(saves), saves)
                save = mapping(saves[0], "with")
                self.assertEqual([BUILD_KEY[job]], save.get("key"))
                self.assertEqual([BUILD_PATH], save.get("path"))
                restores = [
                    step
                    for step in steps
                    if cache_action(step) == "restore"
                    and mapping(step, "with").get("path") == [BUILD_PATH]
                ]
                self.assertEqual(1, len(restores), restores)
                restore = mapping(restores[0], "with")
                self.assertEqual([BUILD_KEY[job]], restore.get("key"))
                keys = restore.get("restore-keys", [])
                self.assertEqual(BUILD_RESTORE_KEYS[job], keys)
                self.assertIn(LEGACY_RACE_PKG_KEY, keys)
                self.assertNotIn(BUILD_KEY[sibling], keys)
                for step in steps:
                    self.assertNotIn("github.sha", step, step_name(step))
                prunes = [
                    step
                    for step in steps
                    if PRUNE_CALL in normalized_script(step)
                ]
                self.assertEqual(1, len(prunes), prunes)
                self.assertEqual(
                    EXPECTED_PRUNES[(job, "build")], normalized_script(prunes[0])
                )
                trims = [step for step in steps if step_name(step) == TRIM_STEP_NAME]
                self.assertEqual(1, len(trims), trims)
                self.assertEqual(BUILD_SAVE_IF, if_value(trims[0]))
                self.assertEqual(BUILD_SAVE_IF, if_value(saves[0]))
                save_index = steps.index(saves[0])
                self.assertEqual(BUILD_SAVE_IF, if_value(steps[save_index - 1]))
                gates = [
                    step
                    for step in steps
                    if re.search(r"(?<![\w./-])make\s+", run_script(step))
                ]
                self.assertEqual(1, len(gates), gates)
                self.assertEqual(EXPECTED_GATE_STEP_NAMES[job], step_name(gates[0]))
                self.assertEqual("", if_value(gates[0]))
                self.assertNotIn("continue-on-error", gates[0])
                job_block = ""
                for name, start, end in job_sections(ci_text):
                    if name == job:
                        job_block = "\n".join(lines[start:end])
                self.assertNotIn("continue-on-error", job_block)
        self.assertTrue(
            BUILD_KEY["go-race-pkg-1"].startswith(LEGACY_RACE_PKG_RESTORE_KEY)
        )
        self.assertTrue(
            BUILD_KEY["go-race-pkg-2"].startswith(LEGACY_RACE_PKG_RESTORE_KEY)
        )

    def test_a_new_package_in_a_race_shard_passes_the_gate_command_check(self) -> None:
        """Checks each race shard's PACKAGES list may grow without failing the gate command."""
        ci_text, integration_text, e2e_text = self.workflows()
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
                problems = policy_problems(mutated, integration_text, e2e_text)
                self.assertEqual([], problems, "\n".join(problems))

    def test_changed_race_modules_or_cache_keys_are_still_reported(self) -> None:
        """Checks changing a race job's MODULES or a build cache key is still reported."""
        ci_text, integration_text, e2e_text = self.workflows()
        mutations = {
            "MODULES": (
                mutate_job(
                    ci_text,
                    "go-race-pkg-1",
                    lambda block: block.replace(
                        "MODULES=./pkg PACKAGES=", "MODULES=./pkg/... PACKAGES=", 1
                    ),
                ),
                "gate command is",
            ),
            "cache key": (
                mutate_step_in_job(
                    ci_text,
                    "go-race-pkg-1",
                    lambda block: cache_action(block) == "save",
                    lambda block: block.replace(
                        BUILD_KEY["go-race-pkg-1"],
                        BUILD_KEY["go-race-pkg-1"] + "-changed",
                        1,
                    ),
                ),
                "build save key",
            ),
        }
        for label, (mutated, fragment) in mutations.items():
            with self.subTest(label):
                self.assertNotEqual(ci_text, mutated, f"{label}: the mutation changed nothing")
                problems = policy_problems(mutated, integration_text, e2e_text)
                self.assertTrue(
                    any(fragment in problem for problem in problems),
                    f"{label}: the guard did not report {fragment!r}:\n"
                    + "\n".join(problems),
                )

    def test_the_guard_reports_split_job_cache_breaks(self) -> None:
        """Checks removing or corrupting one split job's cache wiring is reported."""
        ci_text, integration_text, e2e_text = self.workflows()
        is_build_restore = (
            lambda block: cache_action(block) == "restore"
            and mapping(block, "with").get("path") == [BUILD_PATH]
        )
        fallback_line = f"            {LEGACY_RACE_PKG_KEY}\n"
        mutations: dict[str, tuple[str, str]] = {
            "group1 save removed": (
                mutate_step_in_job(
                    ci_text, "go-race-pkg-1", lambda b: cache_action(b) == "save", lambda b: None
                ),
                "cache saves are",
            ),
            "group2 save key corrupted": (
                mutate_step_in_job(
                    ci_text,
                    "go-race-pkg-2",
                    lambda b: cache_action(b) == "save",
                    lambda b: b.replace(
                        BUILD_KEY["go-race-pkg-2"], BUILD_KEY["go-race-pkg-1"], 1
                    ),
                ),
                "build save key",
            ),
            "group1 trim removed": (
                mutate_step_in_job(
                    ci_text,
                    "go-race-pkg-1",
                    lambda b: step_name(b) == TRIM_STEP_NAME,
                    lambda b: None,
                ),
                "the trim step is",
            ),
            "group2 trim condition changed": (
                mutate_step_in_job(
                    ci_text,
                    "go-race-pkg-2",
                    lambda b: step_name(b) == TRIM_STEP_NAME,
                    lambda b: b.replace("always() && ", "", 1),
                ),
                "trim step's if:",
            ),
            "group1 prune prefix corrupted": (
                mutate_step_in_job(
                    ci_text,
                    "go-race-pkg-1",
                    lambda b: PRUNE_CALL in normalized_script(b),
                    lambda b: b.replace(
                        '--prefix "go-build-go-race-pkg-${CACHE_OS}-v1"',
                        '--prefix "go-build-go-race-pkg-${CACHE_OS}-v2-1"',
                        1,
                    ),
                ),
                "prune runs",
            ),
            "group2 prune prefix corrupted": (
                mutate_step_in_job(
                    ci_text,
                    "go-race-pkg-2",
                    lambda b: PRUNE_CALL in normalized_script(b),
                    lambda b: b.replace(
                        '--prefix "go-build-go-race-pkg-${CACHE_OS}-v2-2"',
                        '--prefix "go-build-go-race-pkg-${CACHE_OS}-v1"',
                        1,
                    ),
                ),
                "prune runs",
            ),
            "group1 restore includes sibling": (
                mutate_step_in_job(
                    ci_text,
                    "go-race-pkg-1",
                    is_build_restore,
                    lambda b: b.replace(
                        fallback_line,
                        f"            {BUILD_KEY['go-race-pkg-2']}\n",
                        1,
                    ),
                ),
                "build restore-keys are",
            ),
            "group2 restore drops fallback": (
                mutate_step_in_job(
                    ci_text,
                    "go-race-pkg-2",
                    is_build_restore,
                    lambda b: b.replace(fallback_line, "", 1),
                ),
                "build restore-keys are",
            ),
            "group1 age removed": (
                mutate_step_in_job(
                    ci_text,
                    "go-race-pkg-1",
                    lambda b: step_name(b) == AGE_STEP_NAME,
                    lambda b: None,
                ),
                "age steps",
            ),
            "group1 gate continue-on-error": (
                mutate_step_in_job(
                    ci_text,
                    "go-race-pkg-1",
                    lambda b: re.search(r"(?<![\w./-])make\s+", run_script(b)) is not None,
                    lambda b: b.replace(
                        "\n        run: make test-race",
                        "\n        continue-on-error: true\n        run: make test-race",
                        1,
                    ),
                ),
                "gate step can fail without failing the run",
            ),
            "group2 gate condition": (
                mutate_step_in_job(
                    ci_text,
                    "go-race-pkg-2",
                    lambda b: re.search(r"(?<![\w./-])make\s+", run_script(b)) is not None,
                    lambda b: b.replace(
                        "\n        run: make test-race",
                        "\n        if: false\n        run: make test-race",
                        1,
                    ),
                ),
                "gate step has if:",
            ),
            "group1 loses actions write": (
                mutate_job(
                    ci_text,
                    "go-race-pkg-1",
                    lambda b: b.replace("      actions: write\n", "", 1),
                ),
                "go-race-pkg-1: job permissions are",
            ),
            "group2 job continue-on-error": (
                mutate_job(
                    ci_text,
                    "go-race-pkg-2",
                    lambda b: b.replace(
                        "    runs-on: ubuntu-26.04\n",
                        "    runs-on: ubuntu-26.04\n    continue-on-error: true\n",
                        1,
                    ),
                ),
                "job sets continue-on-error",
            ),
        }
        for label, (mutated_ci, fragment) in mutations.items():
            with self.subTest(label):
                self.assertNotEqual(ci_text, mutated_ci, f"{label}: the mutation changed nothing")
                problems = policy_problems(mutated_ci, integration_text, e2e_text)
                self.assertTrue(
                    any(fragment in problem for problem in problems),
                    f"{label}: the guard did not report {fragment!r}:\n"
                    + "\n".join(problems),
                )

    def test_the_guard_reports_each_way_the_policy_can_break(self) -> None:
        """Checks the guard flags each broken wiring, from a missing step to an altered key."""
        ci_text, integration_text, e2e_text = self.workflows()
        mutations = {
            "removed trim step": lambda: mutate_first_trim_step(ci_text, lambda block: None),
            "changed trim condition": lambda: mutate_first_trim_step(
                ci_text, lambda block: block.replace("always() && ", "", 1)
            ),
            "start time after the restore": lambda: move_started_after_restore(ci_text),
            "started not passed": lambda: mutate_first_trim_step(
                ci_text, lambda block: block.replace("--started", "--begin", 1)
            ),
            "trim allowed to fail": lambda: mutate_first_trim_step(
                ci_text,
                lambda block: block.replace(
                    "\n        run: |", "\n        continue-on-error: true\n        run: |", 1
                ),
            ),
            "expression expanded in the script": lambda: mutate_first_trim_step(
                ci_text,
                lambda block: block.replace(
                    '--started "${STARTED}"',
                    '--started "${{ steps.go-cache.outputs.started }}"',
                    1,
                ),
            ),
            "missing age step": lambda: mutate_first_step(
                ci_text,
                lambda block: step_name(block) == AGE_STEP_NAME,
                lambda block: None,
            ),
            "altered save condition": lambda: mutate_first_step(
                ci_text,
                lambda block: cache_action(block) == "save",
                lambda block: block.replace(
                    "github.event_name == 'workflow_dispatch'",
                    "github.event_name == 'push'",
                    1,
                ),
            ),
            "github.sha in a key": lambda: ci_text.replace(
                "key: go-build-go-test-${{ runner.os }}-v1",
                "key: go-build-go-test-${{ runner.os }}-v1-${{ github.sha }}",
            ),
            "module path inside a build save": lambda: mutate_first_step(
                ci_text,
                lambda block: cache_action(block) == "save"
                and mapping(block, "with").get("key") == [BUILD_KEY["go-test"]],
                lambda block: block.replace(
                    f"path: {BUILD_PATH}",
                    "path: |\n            " + MODULE_PATH + "\n            " + BUILD_PATH,
                    1,
                ),
            ),
        }
        for label, mutate in mutations.items():
            with self.subTest(label):
                mutated = mutate()
                self.assertNotEqual(ci_text, mutated, f"{label}: the mutation changed nothing")
                problems = policy_problems(mutated, integration_text, e2e_text)
                self.assertTrue(
                    any("go-test" in problem for problem in problems),
                    f"{label}: the guard did not report go-test:\n" + "\n".join(problems),
                )

    def test_the_guard_reports_the_new_cache_policy_breaks(self) -> None:
        """Checks every added condition, id, exact command and permission is enforced."""
        ci_text, integration_text, e2e_text = self.workflows()

        def mutate_module_save(
            ci: str, mutate: Callable[[str], str]
        ) -> str:
            return mutate_first_step(
                ci,
                lambda block: cache_action(block) == "save"
                and mapping(block, "with").get("path") == [MODULE_PATH],
                mutate,
            )

        mutations: dict[str, tuple[str, str]] = {
            "module prune loses build success": (
                ci_text.replace(
                    " && steps.build-test.outcome == 'success'", "", 1
                ),
                "module prune if:",
            ),
            "module save loses build success": (
                mutate_module_save(
                    ci_text,
                    lambda block: block.replace(
                        " && steps.build-test.outcome == 'success'", "", 1
                    ),
                ),
                "module save if:",
            ),
            "module save loses prune success": (
                mutate_module_save(
                    ci_text,
                    lambda block: block.replace(
                        " && steps.mod-cache-prune.outcome == 'success'", "", 1
                    ),
                ),
                "module save if:",
            ),
            "module prune id removed": (
                mutate_first_step(
                    ci_text,
                    lambda block: step_name(block) == "Delete superseded Go module cache entries",
                    lambda block: block.replace("        id: mod-cache-prune\n", "", 1),
                ),
                "module prune id",
            ),
            "build step id removed": (
                mutate_first_step(
                    ci_text,
                    lambda block: run_script(block).strip() == "make build test",
                    lambda block: block.replace("        id: build-test\n", "", 1),
                ),
                "build step id",
            ),
            "module restore id renamed": (
                ci_text.replace(
                    "        id: mod-cache-restore\n", "        id: module-cache-restore\n"
                ),
                "module restore id",
            ),
            "build restore id renamed": (
                ci_text.replace(
                    "        id: build-cache-restore\n", "        id: build-restore\n"
                ),
                "build restore id",
            ),
            "build prune extra prefix": (
                mutate_first_step(
                    ci_text,
                    lambda block: step_name(block) == "Delete superseded Go build cache entries",
                    lambda block: block.replace(
                        '--prefix "go-${CACHE_OS}-"',
                        '--prefix "go-${CACHE_OS}-" --prefix "go-extra-"',
                        1,
                    ),
                ),
                "prune runs",
            ),
            "trim extra argument": (
                mutate_first_trim_step(
                    ci_text,
                    lambda block: block.replace(
                        '--started "${STARTED}"',
                        '--started "${STARTED}" --now 0',
                        1,
                    ),
                ),
                "trim command",
            ),
            "age drops cache-dir": (
                mutate_first_step(
                    ci_text,
                    lambda block: step_name(block) == AGE_STEP_NAME,
                    lambda block: block.replace('--cache-dir "${GOCACHE_DIR}" ', "", 1),
                ),
                "age command",
            ),
            "age drops started": (
                mutate_first_step(
                    ci_text,
                    lambda block: step_name(block) == AGE_STEP_NAME,
                    lambda block: block.replace(' --started "${STARTED}"', "", 1),
                ),
                "age command",
            ),
            "age extra argument": (
                mutate_first_step(
                    ci_text,
                    lambda block: step_name(block) == AGE_STEP_NAME,
                    lambda block: block.replace("--age", "--age --now 0", 1),
                ),
                "age command",
            ),
            "static shorthand permissions": (
                ci_text.replace(
                    "  static:\n    if:",
                    "  static:\n    permissions: write-all\n    if:",
                    1,
                ),
                "static: job permissions shorthand",
            ),
            "static block permissions": (
                ci_text.replace(
                    "  static:\n    if:",
                    "  static:\n    permissions:\n      packages: write\n    if:",
                    1,
                ),
                "static: job has permissions",
            ),
            "web-static-build shorthand permissions": (
                ci_text.replace(
                    "  web-static-build:\n    if:",
                    "  web-static-build:\n    permissions: read-all\n    if:",
                ),
                "web-static-build: job permissions shorthand",
            ),
            "workflow extra permission": (
                ci_text.replace(
                    "permissions:\n  contents: read\n",
                    "permissions:\n  contents: read\n  packages: write\n",
                    1,
                ),
                "workflow permissions are",
            ),
        }
        for label, (mutated_ci, fragment) in mutations.items():
            with self.subTest(label):
                self.assertNotEqual(ci_text, mutated_ci, f"{label}: the mutation changed nothing")
                problems = policy_problems(mutated_ci, integration_text, e2e_text)
                self.assertTrue(
                    any(fragment in problem for problem in problems),
                    f"{label}: the guard did not report {fragment!r}:\n"
                    + "\n".join(problems),
                )

        with self.subTest("frontend cache steps stay outside the Go restore-only guard"):
            frontend_e2e = e2e_text.replace(
                "  e2e:\n    runs-on:",
                "  e2e:\n    permissions:\n      contents: read\n      actions: write\n    runs-on:",
                1,
            )
            frontend_e2e = frontend_e2e.replace(
                "      - name: Set up the toolchain, the frontend dependencies, Chromium and WebKit\n",
                "      - name: Restore the frontend cache\n"
                "        uses: actions/cache/restore@55cc8345863c7cc4c66a329aec7e433d2d1c52a9 # v6.1.0\n"
                "        with:\n"
                "          path: starters/demo/web/e2e/tsconfig.tsbuildinfo\n"
                "          key: web-e2e-tsc-${{ runner.os }}-v1\n"
                "      - name: Set up the toolchain, the frontend dependencies, Chromium and WebKit\n",
                1,
            )
            frontend_e2e = frontend_e2e.replace(
                "      - name: Upload the run's report and per-test output\n",
                "      - name: Delete superseded frontend cache entries\n"
                "        env:\n"
                "          GITHUB_TOKEN: ${{ github.token }}\n"
                "        run: python tools/prune_github_caches.py --prefix \"web-e2e-tsc-${CACHE_OS}-\"\n"
                "      - name: Save the frontend cache\n"
                "        uses: actions/cache/save@55cc8345863c7cc4c66a329aec7e433d2d1c52a9 # v6.1.0\n"
                "        with:\n"
                "          path: starters/demo/web/e2e/tsconfig.tsbuildinfo\n"
                "          key: web-e2e-tsc-${{ runner.os }}-v1\n"
                "      - name: Upload the run's report and per-test output\n",
                1,
            )
            self.assertNotEqual(e2e_text, frontend_e2e)
            problems = policy_problems(ci_text, integration_text, frontend_e2e)
            self.assertEqual([], problems, "\n".join(problems))

        with self.subTest("frontend cache steps stay outside the Go save guard"):
            frontend_ci = ci_text.replace(
                "  web-static-build:\n    if:",
                "  web-static-build:\n"
                "    permissions:\n"
                "      contents: read\n"
                "      actions: write\n"
                "    if:",
                1,
            )
            frontend_ci = frontend_ci.replace(
                "      - name: Run the frontend static checks and build\n",
                "      - name: Restore the frontend caches\n"
                "        uses: actions/cache/restore@55cc8345863c7cc4c66a329aec7e433d2d1c52a9 # v6.1.0\n"
                "        with:\n"
                "          path: |\n"
                "            web/.eslintcache\n"
                "            web/packages/*/tsconfig.tsbuildinfo\n"
                "          key: web-static-${{ runner.os }}-v1\n"
                "      - name: Run the frontend static checks and build\n",
                1,
            )
            frontend_ci = frontend_ci.replace(
                "        run: make web-check-static web-check-build\n",
                "        run: make web-check-static web-check-build\n"
                "      - name: Delete superseded frontend cache entries\n"
                "        env:\n"
                "          GITHUB_TOKEN: ${{ github.token }}\n"
                "          CACHE_OS: ${{ runner.os }}\n"
                "        run: |\n"
                "          python tools/prune_github_caches.py --prefix \"web-eslint-${CACHE_OS}-\"\n"
                "          python tools/prune_github_caches.py --prefix \"web-typecheck-${CACHE_OS}-\"\n"
                "      - name: Save the frontend ESLint cache\n"
                "        uses: actions/cache/save@55cc8345863c7cc4c66a329aec7e433d2d1c52a9 # v6.1.0\n"
                "        with:\n"
                "          path: web/.eslintcache\n"
                "          key: web-eslint-${{ runner.os }}-v1\n"
                "      - name: Save the frontend typecheck cache\n"
                "        uses: actions/cache/save@55cc8345863c7cc4c66a329aec7e433d2d1c52a9 # v6.1.0\n"
                "        with:\n"
                "          path: web/packages/*/tsconfig.tsbuildinfo\n"
                "          key: web-typecheck-${{ runner.os }}-v1\n",
                1,
            )
            self.assertNotEqual(ci_text, frontend_ci)
            problems = policy_problems(frontend_ci, integration_text, e2e_text)
            self.assertEqual([], problems, "\n".join(problems))

        with self.subTest("race build restore id renamed"):
            mutated_integration = integration_text.replace(
                "        id: race-build-cache-restore\n", "        id: race-build-restore\n"
            )
            self.assertNotEqual(integration_text, mutated_integration)
            problems = policy_problems(ci_text, mutated_integration, e2e_text)
            self.assertTrue(
                any("race-build-cache-restore" in problem for problem in problems),
                "race restore id mutation not reported:\n" + "\n".join(problems),
            )

        with self.subTest("restore-only loses continue-on-error"):
            mutated_integration = integration_text.replace(
                "        id: mod-cache-restore\n        continue-on-error: true\n",
                "        id: mod-cache-restore\n",
                1,
            )
            self.assertNotEqual(integration_text, mutated_integration)
            problems = policy_problems(ci_text, mutated_integration, e2e_text)
            self.assertTrue(
                any("continue-on-error: true" in problem for problem in problems),
                "restore-only mutation not reported:\n" + "\n".join(problems),
            )

        with self.subTest("writer restore sets continue-on-error"):
            mutated_ci = ci_text.replace(
                "        id: build-cache-restore\n",
                "        id: build-cache-restore\n        continue-on-error: true\n",
            )
            self.assertNotEqual(ci_text, mutated_ci)
            problems = policy_problems(mutated_ci, integration_text, e2e_text)
            self.assertTrue(
                any("build restore sets continue-on-error: true" in problem for problem in problems),
                "writer restore mutation not reported:\n" + "\n".join(problems),
            )


    def test_integration_jobs_restore_only_their_matching_build_cache(self) -> None:
        """Checks integration.yml's job invariants and each job's module and build restore keys."""
        _, integration_text, _ = self.workflows()
        problems = integration_invariant_problems(integration_text)
        self.assertEqual([], problems, "\n".join(problems))
        jobs = job_steps(integration_text)
        for job in INTEGRATION_JOBS:
            restores = [
                (
                    mapping(step, "with").get("key", [""])[0],
                    mapping(step, "with").get("path"),
                )
                for step in jobs[job]
                if cache_action(step) == "restore"
            ]
            expected = [(MODULE_KEY, [MODULE_PATH])] + [
                (BUILD_KEY[build_job], [BUILD_PATH])
                for build_job in EXPECTED_BUILD_RESTORES[("integration.yml", job)]
            ]
            self.assertEqual(expected, restores, job)

    def test_integration_restore_guard_reports_each_mismatch(self) -> None:
        """Checks the guard flags each broken State B restore or integration invariant."""
        ci_text, integration_text, e2e_text = self.workflows()

        def race_pkg_restore(key: str) -> Callable[[str], bool]:
            return lambda block: cache_action(block) == "restore" and mapping(
                block, "with"
            ).get("key") == [key]

        extra_restore = (
            "      - name: Restore an extra Go build cache\n"
            "        continue-on-error: true\n"
            "        uses: actions/cache/restore@55cc8345863c7cc4c66a329aec7e433d2d1c52a9 # v6.1.0\n"
            "        with:\n"
            "          path: ${{ steps.go-cache.outputs.buildcache }}\n"
            "          key: go-build-go-evil-${{ runner.os }}-v1\n"
            "          restore-keys: |\n"
            "            go-build-go-evil-${{ runner.os }}-\n\n"
        )
        race_pkg_into_plain = (
            "      - name: Restore an unused race build cache\n"
            "        continue-on-error: true\n"
            f"        uses: actions/cache/restore@{CACHE_PIN} # v6.1.0\n"
            "        with:\n"
            f"          path: {BUILD_PATH}\n"
            f"          key: {BUILD_KEY['go-race-pkg-1']}\n"
            "          restore-keys: |\n"
            f"            {BUILD_KEY['go-race-pkg-1']}\n"
            f"            {LEGACY_RACE_PKG_KEY}\n\n"
        )
        plain_into_race = (
            "      - name: Restore an unused plain build cache\n"
            "        continue-on-error: true\n"
            f"        uses: actions/cache/restore@{CACHE_PIN} # v6.1.0\n"
            "        with:\n"
            f"          path: {BUILD_PATH}\n"
            f"          key: {BUILD_KEY['go-test']}\n"
            "          restore-keys: |\n"
            f"            {BUILD_RESTORE_KEYS['go-test'][0]}\n\n"
        )
        mutations: dict[str, tuple[str, str]] = {
            "missing v2-2 restore": (
                mutate_step_in_job(
                    integration_text,
                    "integration-race-pkg",
                    race_pkg_restore(BUILD_KEY["go-race-pkg-2"]),
                    lambda block: None,
                ),
                "build cache restores are",
            ),
            "wrong v2-1 restore-keys order": (
                mutate_step_in_job(
                    integration_text,
                    "integration-race-pkg",
                    race_pkg_restore(BUILD_KEY["go-race-pkg-1"]),
                    lambda block: block.replace(
                        f"            {BUILD_KEY['go-race-pkg-1']}\n"
                        f"            {LEGACY_RACE_PKG_KEY}\n",
                        f"            {LEGACY_RACE_PKG_KEY}\n"
                        f"            {BUILD_KEY['go-race-pkg-1']}\n",
                        1,
                    ),
                ),
                "build restore-keys are",
            ),
            "missing v1 fallback": (
                mutate_step_in_job(
                    integration_text,
                    "integration-race-pkg",
                    race_pkg_restore(BUILD_KEY["go-race-pkg-1"]),
                    lambda block: block.replace(
                        f"            {LEGACY_RACE_PKG_KEY}\n", "", 1
                    ),
                ),
                "build restore-keys are",
            ),
            "split restore id renamed": (
                integration_text.replace(
                    "        id: race-pkg-1-build-cache-restore\n",
                    "        id: race-build-restore\n",
                    1,
                ),
                "race-pkg-1-build-cache-restore",
            ),
            "unexpected Go restore key": (
                integration_text.replace(
                    "      - name: Run the pkg integration cases\n",
                    extra_restore + "      - name: Run the pkg integration cases\n",
                    1,
                ),
                "unexpected Go",
            ),
            "build restore path uses modcache": (
                mutate_step_in_job(
                    integration_text,
                    "integration-pkg",
                    race_pkg_restore(BUILD_KEY["go-test"]),
                    lambda block: block.replace(
                        f"          path: {BUILD_PATH}\n",
                        f"          path: {MODULE_PATH}\n",
                        1,
                    ),
                ),
                "build restore path is",
            ),
            "wrong build restore key": (
                mutate_step_in_job(
                    integration_text,
                    "integration-demo",
                    race_pkg_restore(BUILD_KEY["go-test"]),
                    lambda block: block.replace(
                        f"          key: {BUILD_KEY['go-test']}\n",
                        f"          key: {BUILD_KEY['go-race-demo']}\n",
                        1,
                    ),
                ),
                "build cache restores are",
            ),
            "build restore action becomes save": (
                mutate_step_in_job(
                    integration_text,
                    "integration-demo",
                    race_pkg_restore(BUILD_KEY["go-test"]),
                    lambda block: block.replace(
                        f"uses: actions/cache/restore@{CACHE_PIN}",
                        f"uses: actions/cache/save@{CACHE_PIN}",
                        1,
                    ),
                ),
                "restore-only workflow saves Go cache",
            ),
            "build restore action pin changed": (
                mutate_step_in_job(
                    integration_text,
                    "integration-demo",
                    race_pkg_restore(BUILD_KEY["go-test"]),
                    lambda block: block.replace(
                        f"uses: actions/cache/restore@{CACHE_PIN}",
                        "uses: actions/cache/restore@" + "0" * 40,
                        1,
                    ),
                ),
                "build restore does not use the pinned cache restore action",
            ),
            "module restore deleted": (
                mutate_step_in_job(
                    integration_text,
                    "integration-demo",
                    lambda block: step_name(block) == "Restore the Go module cache",
                    lambda block: None,
                ),
                "0 module cache restore steps, not one",
            ),
            "race-pkg restore injected into plain job": (
                integration_text.replace(
                    "      - name: Run the pkg integration cases\n",
                    race_pkg_into_plain
                    + "      - name: Run the pkg integration cases\n",
                    1,
                ),
                "build cache restores are",
            ),
            "plain restore injected into race-pkg job": (
                integration_text.replace(
                    "      - name: Run the pkg integration cases under the race detector\n",
                    plain_into_race
                    + "      - name: Run the pkg integration cases under the race detector\n",
                    1,
                ),
                "build cache restores are",
            ),
            "extra job name": (
                integration_text.replace(
                    "  integration-demo:\n", "  integration-extra:\n", 1
                ),
                "job names are",
            ),
            "job needs another job": (
                mutate_job(
                    integration_text,
                    "integration-pkg",
                    lambda block: block.replace(
                        "    runs-on: ubuntu-26.04\n",
                        "    runs-on: ubuntu-26.04\n    needs: integration-demo\n",
                        1,
                    ),
                ),
                "job sets needs:",
            ),
            "job uses a strategy matrix": (
                mutate_job(
                    integration_text,
                    "integration-demo",
                    lambda block: block.replace(
                        "    runs-on: ubuntu-26.04\n",
                        "    runs-on: ubuntu-26.04\n    strategy:\n"
                        "      matrix:\n"
                        "        os: [ubuntu-26.04]\n",
                        1,
                    ),
                ),
                "job sets matrix:",
            ),
            "job sets strategy": (
                mutate_job(
                    integration_text,
                    "integration-demo",
                    lambda block: block.replace(
                        "    runs-on: ubuntu-26.04\n",
                        "    runs-on: ubuntu-26.04\n    strategy:\n"
                        "      fail-fast: false\n",
                        1,
                    ),
                ),
                "job sets strategy:",
            ),
            "timeout changed": (
                mutate_job(
                    integration_text,
                    "integration-race-pkg",
                    lambda block: block.replace(
                        "    timeout-minutes: 240\n", "    timeout-minutes: 200\n", 1
                    ),
                ),
                "timeout-minutes is",
            ),
            "test command changed": (
                mutate_job(
                    integration_text,
                    "integration-demo",
                    lambda block: block.replace(
                        "run: make test-integration MODULES=./starters/demo/server",
                        "run: make test-integration MODULES=./pkg",
                        1,
                    ),
                ),
                "test command is",
            ),
            "restore after the test step": (
                move_test_before_restores(integration_text, "integration-pkg"),
                "a restore step is not before the test step",
            ),
            "resolve after the restores": (
                move_resolve_after_restore(integration_text, "integration-demo"),
                "a restore step is before the go-cache step",
            ),
            "test step continue-on-error": (
                mutate_step_in_job(
                    integration_text,
                    "integration-pkg",
                    lambda block: "make test-integration MODULES=./pkg"
                    in run_script(block),
                    lambda block: block.replace(
                        "        run: make test-integration MODULES=./pkg",
                        "        continue-on-error: true\n"
                        "        run: make test-integration MODULES=./pkg",
                        1,
                    ),
                ),
                "sets continue-on-error",
            ),
            "workflow requests actions write": (
                mutate_job(
                    integration_text,
                    "integration-race-demo",
                    lambda block: block.replace(
                        "    runs-on: ubuntu-26.04\n",
                        "    runs-on: ubuntu-26.04\n    permissions:\n"
                        "      actions: write\n",
                        1,
                    ),
                ),
                "actions: write",
            ),
            "workflow references GITHUB_TOKEN": (
                mutate_step_in_job(
                    integration_text,
                    "integration-pkg",
                    lambda block: "make test-integration MODULES=./pkg"
                    in run_script(block),
                    lambda block: block.replace(
                        "        run: make test-integration MODULES=./pkg",
                        "        env:\n          GITHUB_TOKEN: ${{ github.token }}\n"
                        "        run: make test-integration MODULES=./pkg",
                        1,
                    ),
                ),
                "references GITHUB_TOKEN",
            ),
        }
        for label, (mutated_integration, fragment) in mutations.items():
            with self.subTest(label):
                self.assertNotEqual(
                    integration_text, mutated_integration,
                    f"{label}: the mutation changed nothing",
                )
                problems = policy_problems(ci_text, mutated_integration, e2e_text)
                self.assertTrue(
                    any(fragment in problem for problem in problems),
                    f"{label}: the guard did not report {fragment!r}:\n"
                    + "\n".join(problems),
                )

        with self.subTest("run script mentions matrix and strategy"):
            mutated_integration = mutate_step_in_job(
                integration_text,
                "integration-pkg",
                lambda block: "state=.cache/test-backends.env" in run_script(block),
                lambda block: block.replace(
                    "          state=.cache/test-backends.env\n",
                    "          state=.cache/test-backends.env\n"
                    "          echo \"matrix: not a job key\"\n"
                    "          strategy:\n",
                    1,
                ),
            )
            self.assertNotEqual(integration_text, mutated_integration)
            problems = integration_invariant_problems(mutated_integration)
            self.assertEqual([], problems, "\n".join(problems))


if __name__ == "__main__":
    unittest.main()
