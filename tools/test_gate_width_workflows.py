#!/usr/bin/env python3
"""Cases for the frontend installs the workflows run outside the Makefile."""

from __future__ import annotations

import os
import pathlib
import re
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
WORKFLOWS = ROOT / ".github" / "workflows"
SETUP_ACTION = ROOT / ".github" / "actions" / "setup" / "action.yml"

WORKSPACE_WIDTH = "--workspace-concurrency=1"


def step_block(text: str, name: str) -> str:
    """The lines of one step, from its `- name:` to the next step's key."""
    lines = text.splitlines()
    start = next(
        (i for i, line in enumerate(lines) if line.strip() == f"- name: {name}"),
        None,
    )
    if start is None:
        return ""
    end = next(
        (
            i
            for i in range(start + 1, len(lines))
            if re.match(r"^\s*- (?:name|uses|run):", lines[i])
        ),
        len(lines),
    )
    return "\n".join(lines[start:end])


def workflow_env(text: str) -> str:
    """The workflow-level env block, from `env:` to the next top-level key."""
    lines = text.splitlines()
    start = next((i for i, line in enumerate(lines) if line == "env:"), None)
    if start is None:
        return ""
    end = next(
        (i for i in range(start + 1, len(lines)) if re.match(r"^\S", lines[i])),
        len(lines),
    )
    return "\n".join(lines[start:end])


def input_block(text: str, name: str) -> str:
    """One input declaration, from its key to the next input or top-level key."""
    lines = text.splitlines()
    start = next(
        (i for i, line in enumerate(lines) if re.match(rf"^  {re.escape(name)}:\s*$", line)),
        None,
    )
    if start is None:
        return ""
    end = next(
        (i for i in range(start + 1, len(lines)) if re.match(r"^ {0,2}\S", lines[i])),
        len(lines),
    )
    return "\n".join(lines[start:end])


def workflow_steps(text: str) -> list[str]:
    """Each step in a workflow, from its item header to the next step's header."""
    lines = text.splitlines()
    starts = [
        i for i, line in enumerate(lines) if re.match(r"^\s+- (?:name|uses|run):", line)
    ]
    return [
        "\n".join(lines[start : starts[index + 1] if index + 1 < len(starts) else len(lines)])
        for index, start in enumerate(starts)
    ]


def run_script_of(block: str) -> str:
    """The body of the first block-scalar `run:` in a step block."""
    lines = block.splitlines()
    start = next(
        (i for i, line in enumerate(lines) if re.match(r"^\s+run:\s*[|>][+-]?\d*\s*$", line)),
        None,
    )
    if start is None:
        return ""
    header_indent = len(lines[start]) - len(lines[start].lstrip())
    body: list[str] = []
    for line in lines[start + 1 :]:
        if line.strip() and len(line) - len(line.lstrip()) <= header_indent:
            break
        body.append(line)
    margin = min((len(b) - len(b.lstrip()) for b in body if b.strip()), default=0)
    return "\n".join(b[margin:] if b.strip() else "" for b in body) + "\n"


class FrontendInstallWidthTests(unittest.TestCase):
    def test_the_check_workflow_installs_at_the_gate_width(self) -> None:
        """Test that the check workflow installs at the gate width."""
        block = step_block(
            (WORKFLOWS / "ci.yml").read_text(encoding="utf-8"),
            "Install the frontend dependencies",
        )
        self.assertIn(WORKSPACE_WIDTH, block, "ci.yml installs at a default width")
        self.assertIn(
            '--child-concurrency="${GATE_JOBS}"',
            block,
            "ci.yml install does not take its child width from GATE_JOBS",
        )

    def test_the_setup_action_installs_at_the_gate_width_and_requires_it(self) -> None:
        """Test that the setup action installs at the gate width and requires it."""
        block = step_block(
            SETUP_ACTION.read_text(encoding="utf-8"),
            "Install the frontend dependencies Playwright runs from",
        )
        self.assertIn(WORKSPACE_WIDTH, block, "the setup action installs at a default width")
        self.assertIn(
            '--child-concurrency="${GATE_JOBS:?',
            block,
            "the setup action must refuse to run without GATE_JOBS, not fall back",
        )

    def test_the_scheduled_workflows_declare_the_budget_they_pass(self) -> None:
        """Test that the scheduled workflows declare the budget they pass."""
        for workflow in ("e2e.yml", "browser.yml"):
            with self.subTest(workflow=workflow):
                env = workflow_env((WORKFLOWS / workflow).read_text(encoding="utf-8"))
                self.assertIn(
                    'GATE_JOBS: "4"',
                    env,
                    f"{workflow} declares no workflow-level GATE_JOBS",
                )


class PlaywrightBrowserSelectionTests(unittest.TestCase):
    def setUp(self) -> None:
        self.action = SETUP_ACTION.read_text(encoding="utf-8")
        self.validate = step_block(self.action, "Validate the Playwright browser selection")
        self.install_deps = step_block(
            self.action, "Install the system libraries the Playwright browsers need"
        )
        self.install = step_block(self.action, "Install the Playwright browsers")

    def drive_validation(
        self, browsers: str, env_path: pathlib.Path, cwd: pathlib.Path | None = None
    ) -> subprocess.CompletedProcess[str]:
        """Run the validation step's script with a temporary GITHUB_ENV."""
        return subprocess.run(
            ["bash", "-e", "-c", run_script_of(self.validate)],
            env={
                "PATH": os.environ["PATH"],
                "BROWSERS": browsers,
                "GITHUB_ENV": str(env_path),
            },
            cwd=str(cwd) if cwd is not None else None,
            capture_output=True,
            text=True,
            check=False,
        )

    def test_the_action_declares_an_optional_browsers_input(self) -> None:
        """Test that the setup action declares an optional browsers input."""
        block = input_block(self.action, "browsers")
        self.assertTrue(block, "the setup action declares no browsers input")
        self.assertRegex(block, r"(?m)^\s+required: false$")
        self.assertRegex(block, r'(?m)^\s+default: "chromium webkit"$')
        description = block.split("required:", 1)[0]
        for name in ("chromium", "webkit", "firefox"):
            self.assertIn(
                name,
                description,
                f"the browsers input description does not name {name}",
            )

    def test_the_validation_step_precedes_the_install_steps_and_uses_env(self) -> None:
        """Test that the validation step precedes the installs and passes the input through env."""
        self.assertTrue(self.validate, "the setup action has no browser validation step")
        validation = self.action.index("Validate the Playwright browser selection")
        self.assertLess(
            self.action.index("Install the frontend dependencies Playwright runs from"),
            validation,
        )
        self.assertLess(
            validation,
            self.action.index("Install the system libraries the Playwright browsers need"),
        )
        self.assertLess(validation, self.action.index("Install the Playwright browsers"))
        self.assertIn("if: inputs.playwright == 'true'", self.validate)
        self.assertIn("shell: bash", self.validate)
        self.assertIn("BROWSERS: ${{ inputs.browsers }}", self.validate)
        script = run_script_of(self.validate)
        self.assertNotIn("${{", script)
        self.assertIn("PLAYWRIGHT_BROWSERS", script)
        self.assertIn('>> "${GITHUB_ENV}"', script)

    def test_the_install_steps_consume_the_validated_selection(self) -> None:
        """Test that both Playwright install steps expand the validated browser list."""
        for step, command in (
            (self.install_deps, 'pnpm -C web exec playwright install-deps "${browsers[@]}"'),
            (self.install, 'pnpm -C web exec playwright install "${browsers[@]}"'),
        ):
            with self.subTest(command=command):
                self.assertTrue(step, f"the setup action has no install step for {command}")
                self.assertIn("if: inputs.playwright == 'true'", step)
                self.assertIn("shell: bash", step)
                script = run_script_of(step)
                self.assertIn('read -r -a browsers <<< "${PLAYWRIGHT_BROWSERS:', script)
                self.assertIn(command, script)
                self.assertNotIn("chromium webkit", script)
                self.assertNotIn("make e2e-install", script)

    def test_the_validation_normalizes_accepted_selections(self) -> None:
        """Test that the validation step writes each accepted selection to GITHUB_ENV."""
        for browsers in ("chromium webkit", "chromium", "webkit firefox"):
            with self.subTest(browsers=browsers), tempfile.TemporaryDirectory() as scratch:
                env_path = pathlib.Path(scratch) / "github_env"
                env_path.write_text("", encoding="utf-8")
                result = self.drive_validation(browsers, env_path)
                self.assertEqual(0, result.returncode, result.stdout + result.stderr)
                self.assertEqual(
                    f"PLAYWRIGHT_BROWSERS={browsers}\n",
                    env_path.read_text(encoding="utf-8"),
                )

    def test_the_validation_rejects_an_empty_selection(self) -> None:
        """Test that the validation step rejects empty and whitespace-only selections."""
        for browsers in ("", "   "):
            with self.subTest(browsers=browsers), tempfile.TemporaryDirectory() as scratch:
                env_path = pathlib.Path(scratch) / "github_env"
                env_path.write_text("", encoding="utf-8")
                result = self.drive_validation(browsers, env_path)
                self.assertNotEqual(0, result.returncode, result.stdout + result.stderr)
                self.assertEqual("", env_path.read_text(encoding="utf-8"))
                for name in ("chromium", "webkit", "firefox"):
                    self.assertIn(name, result.stderr)

    def test_the_validation_rejects_unsupported_names(self) -> None:
        """Test that the validation step rejects names outside the allowlist."""
        for browsers, offending in (
            ("chromium chrome", "chrome"),
            ("Chromium", "Chromium"),
            ("chromium;echo pwned", "chromium;echo"),
        ):
            with self.subTest(browsers=browsers), tempfile.TemporaryDirectory() as scratch:
                env_path = pathlib.Path(scratch) / "github_env"
                env_path.write_text("", encoding="utf-8")
                result = self.drive_validation(browsers, env_path)
                self.assertNotEqual(0, result.returncode, result.stdout + result.stderr)
                self.assertEqual("", env_path.read_text(encoding="utf-8"))
                self.assertIn(offending, result.stderr)
                for name in ("chromium", "webkit", "firefox"):
                    self.assertIn(name, result.stderr)

    def test_the_validation_rejects_multiline_values(self) -> None:
        """Test that the validation step rejects values containing a newline or CR."""
        for browsers in ("chromium\nwebkit", "chromium\rwebkit"):
            with self.subTest(browsers=browsers), tempfile.TemporaryDirectory() as scratch:
                env_path = pathlib.Path(scratch) / "github_env"
                env_path.write_text("", encoding="utf-8")
                result = self.drive_validation(browsers, env_path)
                self.assertNotEqual(0, result.returncode, result.stdout + result.stderr)
                self.assertEqual("", env_path.read_text(encoding="utf-8"))
                self.assertIn("single line", result.stderr)

    def test_a_rejected_metacharacter_has_no_side_effect(self) -> None:
        """Test that a rejected shell metacharacter runs no command and writes no file."""
        with tempfile.TemporaryDirectory() as scratch:
            base = pathlib.Path(scratch)
            env_path = base / "github_env"
            env_path.write_text("", encoding="utf-8")
            work = base / "work"
            work.mkdir()
            result = self.drive_validation("chromium;touch pwned", env_path, cwd=work)
            self.assertNotEqual(0, result.returncode, result.stdout + result.stderr)
            self.assertEqual("", env_path.read_text(encoding="utf-8"))
            self.assertEqual([], list(work.iterdir()))

    def test_the_install_steps_pass_the_validated_browsers_to_pnpm(self) -> None:
        """Test that the install steps hand the validated browser names to pnpm."""
        for browsers, expected in (
            (
                "chromium",
                [
                    "-C web exec playwright install-deps chromium",
                    "-C web exec playwright install chromium",
                ],
            ),
            (
                "chromium webkit",
                [
                    "-C web exec playwright install-deps chromium webkit",
                    "-C web exec playwright install chromium webkit",
                ],
            ),
        ):
            with self.subTest(browsers=browsers), tempfile.TemporaryDirectory() as scratch:
                root = pathlib.Path(scratch)
                stub = root / "bin"
                stub.mkdir()
                log = root / "pnpm.log"
                pnpm = stub / "pnpm"
                pnpm.write_text(
                    '#!/bin/sh\nprintf \'%s\\n\' "$*" >> "${PNPM_LOG}"\n',
                    encoding="utf-8",
                )
                pnpm.chmod(0o755)
                env_path = root / "github_env"
                env_path.write_text("", encoding="utf-8")
                path = f"{stub}{os.pathsep}{os.environ['PATH']}"
                validated = subprocess.run(
                    ["bash", "-e", "-c", run_script_of(self.validate)],
                    env={
                        "PATH": path,
                        "BROWSERS": browsers,
                        "GITHUB_ENV": str(env_path),
                        "PNPM_LOG": str(log),
                    },
                    capture_output=True,
                    text=True,
                    check=False,
                )
                self.assertEqual(0, validated.returncode, validated.stdout + validated.stderr)
                env_text = env_path.read_text(encoding="utf-8")
                self.assertEqual(f"PLAYWRIGHT_BROWSERS={browsers}\n", env_text)
                selected = env_text.splitlines()[0].split("=", 1)[1]
                for script in (
                    run_script_of(self.install_deps),
                    run_script_of(self.install),
                ):
                    result = subprocess.run(
                        ["bash", "-e", "-c", script],
                        env={
                            "PATH": path,
                            "PLAYWRIGHT_BROWSERS": selected,
                            "PNPM_LOG": str(log),
                        },
                        capture_output=True,
                        text=True,
                        check=False,
                    )
                    self.assertEqual(0, result.returncode, result.stdout + result.stderr)
                self.assertEqual(expected, log.read_text(encoding="utf-8").splitlines())

    def test_the_browser_workflow_asks_for_chromium_alone(self) -> None:
        """Test that browser.yml requests Chromium only from the setup action."""
        text = (WORKFLOWS / "browser.yml").read_text(encoding="utf-8")
        block = step_block(text, "Set up the toolchain and Chromium")
        self.assertTrue(block, "browser.yml no longer has its setup step")
        self.assertIn("uses: ./.github/actions/setup", block)
        self.assertIn('playwright: "true"', block)
        self.assertIn('browsers: "chromium"', block)

    def test_the_end_to_end_workflow_keeps_the_default_browsers(self) -> None:
        """Test that e2e.yml relies on the setup action's default browsers."""
        text = (WORKFLOWS / "e2e.yml").read_text(encoding="utf-8")
        block = step_block(
            text,
            "Set up the toolchain, the frontend dependencies, Chromium and WebKit",
        )
        self.assertTrue(block, "e2e.yml no longer has its setup step")
        self.assertIn("uses: ./.github/actions/setup", block)
        self.assertIn('playwright: "true"', block)
        self.assertNotIn("browsers:", block)

    def test_non_playwright_workflows_do_not_enable_playwright(self) -> None:
        """Test that the non-Playwright workflows still call setup without Playwright."""
        for workflow in ("ci.yml", "deploy.yml", "integration.yml"):
            text = (WORKFLOWS / workflow).read_text(encoding="utf-8")
            calls = [
                step for step in workflow_steps(text) if "uses: ./.github/actions/setup" in step
            ]
            with self.subTest(workflow=workflow):
                self.assertTrue(calls, f"{workflow} no longer calls the setup action")
                for step in calls:
                    self.assertNotIn('playwright: "true"', step)


if __name__ == "__main__":
    unittest.main()
