#!/usr/bin/env python3
"""Cases for tools/web_browser_netns.sh, the loopback-only namespace wrapper."""

from __future__ import annotations

import os
import pathlib
import shutil
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
SCRIPT = ROOT / "tools" / "web_browser_netns.sh"

# The stub records the whole argument list, then runs the command it is
# handed. It finds the command as the first argument that is an executable
# file, so a wrong flag list still reaches the assertion below rather than
# failing earlier on the stub's own shift count.
BWRAP_SUCCEEDS = """\
#!/usr/bin/env bash
printf '%s\\n' "$@" > "$NETNS_BWRAP_LOG"
args=("$@")
for index in "${!args[@]}"; do
  if [ -f "${args[index]}" ] && [ -x "${args[index]}" ]; then
    exec "${args[@]:index}"
  fi
done
echo "stub bwrap: found no command argument to run" >&2
exit 127
"""

BWRAP_FAILS = """\
#!/usr/bin/env bash
echo "bwrap: setting up uid map: Permission denied" >&2
exit 1
"""

COMMAND = """\
#!/usr/bin/env bash
printf '%s\\n' "$@" > "$NETNS_REQUEST_LOG"
exit "${NETNS_REQUEST_EXIT:-0}"
"""


class Harness:
    """A scratch command that records its arguments plus a stub bwrap."""

    def __init__(self) -> None:
        self.directory = tempfile.TemporaryDirectory(prefix="web-browser-netns-")
        self.root = pathlib.Path(self.directory.name)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.command = self.root / "command"
        self.command.write_text(COMMAND, encoding="utf-8")
        self.command.chmod(0o755)
        self.log = self.root / "request.log"
        self.bwrap_log = self.root / "bwrap.log"

    def install_bwrap(self, source: str) -> None:
        path = self.bin / "bwrap"
        path.write_text(source, encoding="utf-8")
        path.chmod(0o755)

    def run(
        self, *args: str, extra_env: dict[str, str] | None = None
    ) -> subprocess.CompletedProcess[str]:
        env = os.environ.copy()
        env["PATH"] = str(self.bin) + os.pathsep + env.get("PATH", "")
        env["NETNS_REQUEST_LOG"] = str(self.log)
        env["NETNS_BWRAP_LOG"] = str(self.bwrap_log)
        env.update(extra_env or {})
        return subprocess.run(
            [str(SCRIPT), *args],
            capture_output=True,
            text=True,
            env=env,
            timeout=60,
            check=False,
        )

    def request(self) -> list[str] | None:
        if not self.log.exists():
            return None
        return self.log.read_text(encoding="utf-8").splitlines()

    def bwrap_request(self) -> list[str] | None:
        if not self.bwrap_log.exists():
            return None
        return self.bwrap_log.read_text(encoding="utf-8").splitlines()


class WrapperTests(unittest.TestCase):
    def setUp(self) -> None:
        self.harness = Harness()
        self.addCleanup(self.harness.directory.cleanup)

    def test_the_command_runs_inside_the_namespace_with_its_arguments_and_exit_code(
        self,
    ) -> None:
        self.harness.install_bwrap(BWRAP_SUCCEEDS)
        result = self.harness.run(
            str(self.harness.command),
            "alpha",
            "two words",
            extra_env={"NETNS_REQUEST_EXIT": "7"},
        )
        self.assertEqual(result.returncode, 7, result.stdout + result.stderr)
        self.assertEqual(self.harness.request(), ["alpha", "two words"])
        self.assertEqual(
            self.harness.bwrap_request(),
            [
                "--unshare-net",
                "--die-with-parent",
                "--dev-bind",
                "/",
                "/",
                str(self.harness.command),
                "alpha",
                "two words",
            ],
            "the wrapper no longer passes its fixed namespace flags before the command",
        )

    def test_a_failing_namespace_run_reports_and_never_runs_the_command(self) -> None:
        self.harness.install_bwrap(BWRAP_FAILS)
        result = self.harness.run(str(self.harness.command), "alpha")
        self.assertNotEqual(result.returncode, 0, "the wrapper fell back to a plain run")
        self.assertIn("Permission denied", result.stderr)
        self.assertIsNone(
            self.harness.request(), "the command ran outside the namespace"
        )

    def test_a_missing_bwrap_reports_and_never_runs_the_command(self) -> None:
        # The wrapper's shebang still needs bash, so the stripped PATH holds
        # a symlink to it and no bwrap at all.
        bare = self.harness.root / "bare-bin"
        bare.mkdir()
        (bare / "bash").symlink_to(shutil.which("bash") or "/bin/bash")
        result = self.harness.run(
            str(self.harness.command), "alpha", extra_env={"PATH": str(bare)}
        )
        self.assertNotEqual(result.returncode, 0, "the wrapper fell back to a plain run")
        self.assertIn("bwrap", result.stderr)
        self.assertIsNone(
            self.harness.request(), "the command ran without bwrap"
        )


if __name__ == "__main__":
    unittest.main()
