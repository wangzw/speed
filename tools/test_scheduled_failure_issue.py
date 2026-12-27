#!/usr/bin/env python3
"""Cases for the failure-report job of the scheduled browser.yml and e2e.yml."""

from __future__ import annotations

import json
import os
import pathlib
import re
import stat
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
WORKFLOWS = ROOT / ".github" / "workflows"
REPORT_JOB = "report-failure"

CASES = {
    "browser.yml": ("browser", "Scheduled browser tier failed on main"),
    "e2e.yml": ("e2e", "Scheduled end-to-end tier failed on main"),
}
CONDITION = (
    "(failure() || cancelled())"
    " && (needs.{job}.result == 'failure' || needs.{job}.result == 'cancelled')"
    " && github.event_name == 'schedule'"
    " && github.ref == 'refs/heads/main'"
)
REPORT_TIMEOUT_MINUTES = 10
ISSUE_SEARCH = '--search "${ISSUE_TITLE} in:title"'
ISSUE_FILTER = "select(.title == env.ISSUE_TITLE)"
BODY_FIELDS = ("WORKFLOW_NAME", "JOB_NAME", "JOB_RESULT", "COMMIT_SHA", "RUN_URL")


def job_block(text: str, name: str) -> str:
    """The lines of one job under `jobs:`, from its key to the next job's."""
    lines = text.splitlines()
    start = next((i for i, line in enumerate(lines) if line == f"  {name}:"), None)
    if start is None:
        raise AssertionError(f"no job named {name!r}")
    end = next(
        (i for i in range(start + 1, len(lines)) if re.match(r"^  \S", lines[i])),
        len(lines),
    )
    return "\n".join(lines[start:end])


def job_names(text: str) -> list[str]:
    jobs = text.split("\njobs:\n", 1)[1]
    return re.findall(r"(?m)^  ([A-Za-z0-9_-]+):\s*$", jobs)


def permissions_of(block: str) -> dict[str, str] | None:
    """A job's `permissions:` mapping, or None when it declares none."""
    lines = block.splitlines()
    start = next((i for i, line in enumerate(lines) if line == "    permissions:"), None)
    if start is None:
        return None
    result: dict[str, str] = {}
    for line in lines[start + 1 :]:
        entry = re.match(r"^      ([A-Za-z0-9_-]+):\s*(\S+)\s*$", line)
        if entry is None:
            break
        result[entry.group(1)] = entry.group(2)
    return result


def condition_of(block: str) -> str:
    match = re.search(r"(?m)^    if: (.*)$", block)
    if match is None:
        raise AssertionError("the job has no if:")
    value = match.group(1).strip()
    return value.removeprefix("${{").removesuffix("}}").strip()


def env_of(block: str) -> dict[str, str]:
    lines = block.splitlines()
    start = next(i for i, line in enumerate(lines) if line == "        env:")
    result: dict[str, str] = {}
    for line in lines[start + 1 :]:
        entry = re.match(r"^          ([A-Z_]+):\s*(.*)$", line)
        if entry is None:
            break
        result[entry.group(1)] = entry.group(2).strip()
    return result


def script_of(block: str) -> str:
    lines = block.splitlines()
    start = next(i for i, line in enumerate(lines) if re.match(r"^        run: \|\s*$", line))
    body: list[str] = []
    for line in lines[start + 1 :]:
        if line.strip() and len(line) - len(line.lstrip()) <= 8:
            break
        body.append(line[10:] if line.strip() else "")
    return "\n".join(body) + "\n"


class ScheduledFailureIssueTests(unittest.TestCase):
    def workflow(self, filename: str) -> str:
        return (WORKFLOWS / filename).read_text(encoding="utf-8")

    def test_each_workflow_has_a_report_job_after_its_test_job(self) -> None:
        """Test that each scheduled workflow ends with the report job."""
        for filename, (test_job, _) in CASES.items():
            with self.subTest(workflow=filename):
                names = job_names(self.workflow(filename))
                self.assertEqual([test_job, REPORT_JOB], names)
                block = job_block(self.workflow(filename), REPORT_JOB)
                self.assertRegex(block, rf"(?m)^    needs: {test_job}$")

    def test_the_report_runs_only_for_a_failed_or_cancelled_scheduled_run_on_main(
        self,
    ) -> None:
        """Test that the condition covers a failed or timed-out job on schedule and main."""
        for filename, (test_job, _) in CASES.items():
            with self.subTest(workflow=filename):
                block = job_block(self.workflow(filename), REPORT_JOB)
                self.assertEqual(CONDITION.format(job=test_job), condition_of(block))

    def test_the_report_job_is_bounded(self) -> None:
        """Test that the report job declares its own timeout."""
        for filename in CASES:
            with self.subTest(workflow=filename):
                block = job_block(self.workflow(filename), REPORT_JOB)
                self.assertRegex(
                    block, rf"(?m)^    timeout-minutes: {REPORT_TIMEOUT_MINUTES}$"
                )

    def test_only_the_report_job_may_write_issues(self) -> None:
        """Test that issues: write is granted to the report job alone."""
        for filename, (test_job, _) in CASES.items():
            with self.subTest(workflow=filename):
                text = self.workflow(filename)
                top = text.split("\njobs:\n", 1)[0]
                self.assertRegex(top, r"(?m)^permissions:\n  contents: read\n(?!  )")
                self.assertNotIn("issues", top)
                self.assertEqual(
                    {"issues": "write"}, permissions_of(job_block(text, REPORT_JOB))
                )
                granted = permissions_of(job_block(text, test_job)) or {}
                self.assertNotIn("issues", granted)
                self.assertEqual(1, text.count("issues: write"))

    def test_the_report_script_takes_untrusted_values_from_the_environment(self) -> None:
        """Test that the run script expands no workflow expression."""
        for filename, (test_job, title) in CASES.items():
            with self.subTest(workflow=filename):
                block = job_block(self.workflow(filename), REPORT_JOB)
                self.assertNotIn("${{", script_of(block))
                env = env_of(block)
                self.assertEqual(title, env["ISSUE_TITLE"])
                self.assertEqual("${{ github.sha }}", env["COMMIT_SHA"])
                self.assertEqual("${{ github.token }}", env["GH_TOKEN"])
                self.assertIn("github.run_id", env["RUN_URL"])
                self.assertEqual("${{ github.workflow }}", env["WORKFLOW_NAME"])
                self.assertEqual(test_job, env["JOB_NAME"])
                self.assertEqual(f"${{{{ needs.{test_job}.result }}}}", env["JOB_RESULT"])

    def test_the_body_names_workflow_job_result_commit_and_run(self) -> None:
        """Test that the issue body carries every field the report promises."""
        for filename in CASES:
            with self.subTest(workflow=filename):
                script = script_of(job_block(self.workflow(filename), REPORT_JOB))
                for field in BODY_FIELDS:
                    self.assertIn("${" + field + "}", script)

    def test_the_duplicate_lookup_matches_the_exact_title(self) -> None:
        """Test that the lookup searches by title and keeps only an equal title."""
        for filename in CASES:
            with self.subTest(workflow=filename):
                script = script_of(job_block(self.workflow(filename), REPORT_JOB))
                self.assertIn(ISSUE_SEARCH, script)
                self.assertIn(ISSUE_FILTER, script)

    def run_script(
        self, filename: str, open_issues: list[dict[str, object]]
    ) -> list[str]:
        """Run the report script against a stub gh and return the gh calls.

        The stub answers `issue list` by applying the script's own --jq filter
        to the given issues, as GitHub search would hand back near matches too.
        """
        block = job_block(self.workflow(filename), REPORT_JOB)
        with tempfile.TemporaryDirectory() as directory:
            bin_dir = pathlib.Path(directory)
            log = bin_dir / "calls.log"
            stub = bin_dir / "gh"
            stub.write_text(
                "#!/usr/bin/env bash\n"
                'args="$*"\n'
                f'printf "%s\\n" "${{args//$\'\\n\'/ }}" >> "{log}"\n'
                'if [ "$1 $2" = "issue list" ]; then\n'
                '  while [ "$#" -gt 0 ]; do\n'
                '    if [ "$1" = "--jq" ]; then jq_filter="$2"; fi\n'
                "    shift\n"
                "  done\n"
                '  printf "%s" "$OPEN_ISSUES" | jq -r "$jq_filter"\n'
                "fi\n",
                encoding="utf-8",
            )
            stub.chmod(stub.stat().st_mode | stat.S_IEXEC)
            env = {
                **os.environ,
                **{
                    key: value
                    for key, value in env_of(block).items()
                    if "${{" not in value
                },
                "COMMIT_SHA": "0123abc",
                "RUN_URL": "https://example.test/run/1",
                "WORKFLOW_NAME": "wf",
                "JOB_NAME": "tier",
                "JOB_RESULT": "cancelled",
                "PATH": f"{bin_dir}{os.pathsep}{os.environ['PATH']}",
                "OPEN_ISSUES": json.dumps(open_issues),
            }
            subprocess.run(
                ["bash", "-euo", "pipefail", "-c", script_of(block)],
                env=env,
                check=True,
                capture_output=True,
            )
            return log.read_text(encoding="utf-8").splitlines()

    def test_a_missing_issue_is_opened(self) -> None:
        """Test that no open issue with the title leads to a new issue."""
        for filename, (_, title) in CASES.items():
            with self.subTest(workflow=filename):
                calls = self.run_script(filename, [])
                self.assertEqual(
                    ["issue list", "issue create"],
                    [" ".join(c.split()[:2]) for c in calls],
                )
                self.assertIn(title, calls[1])
                self.assertIn("0123abc", calls[1])
                self.assertIn("cancelled", calls[1])

    def test_an_open_issue_gets_a_comment(self) -> None:
        """Test that an open issue with the title gets a comment, not a duplicate."""
        for filename, (_, title) in CASES.items():
            with self.subTest(workflow=filename):
                calls = self.run_script(filename, [{"number": 42, "title": title}])
                self.assertEqual(2, len(calls))
                self.assertTrue(calls[1].startswith("issue comment 42 "))
                self.assertIn("https://example.test/run/1", calls[1])

    def test_a_similar_title_is_not_taken_for_the_issue(self) -> None:
        """Test that near-miss titles are ignored and only the exact one is commented."""
        for filename, (_, title) in CASES.items():
            with self.subTest(workflow=filename):
                decoys = [
                    {"number": 7, "title": f"{title} again"},
                    {"number": 8, "title": f"Re: {title}"},
                ]
                calls = self.run_script(filename, decoys)
                self.assertEqual("issue create", " ".join(calls[1].split()[:2]))
                calls = self.run_script(filename, [*decoys, {"number": 42, "title": title}])
                self.assertTrue(calls[1].startswith("issue comment 42 "))


if __name__ == "__main__":
    unittest.main()
