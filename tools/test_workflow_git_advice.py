#!/usr/bin/env python3
"""Cases for the git advice setting of the workflows that check out the repository."""

from __future__ import annotations

import pathlib
import re
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
WORKFLOWS = ROOT / ".github" / "workflows"

ADVICE = {
    "GIT_CONFIG_COUNT": '"1"',
    "GIT_CONFIG_KEY_0": "advice.defaultBranchName",
    "GIT_CONFIG_VALUE_0": '"false"',
}
GIT_CONFIG_VARIABLE = re.compile(r"\bGIT_CONFIG_(?:COUNT|KEY_\d+|VALUE_\d+)\b")
TOP_LEVEL_ENV = re.compile(r"(?ms)^env:\n(.*?)(?=^\S|\Z)")


def checkout_workflows() -> list[pathlib.Path]:
    """The workflows that contain an `actions/checkout` step."""
    return [
        path
        for path in sorted(WORKFLOWS.glob("*.yml"))
        if "actions/checkout@" in path.read_text(encoding="utf-8")
    ]


def top_level_env(text: str) -> dict[str, str]:
    """The `KEY: value` pairs of the workflow's top-level `env:` block."""
    block = TOP_LEVEL_ENV.search(text)
    if block is None:
        return {}
    pairs = {}
    for line in block.group(1).splitlines():
        match = re.match(r"^  ([A-Za-z_][A-Za-z0-9_]*):\s*(.*?)\s*$", line)
        if match:
            pairs[match.group(1)] = match.group(2)
    return pairs


class TestCheckoutWorkflowsSilenceTheDefaultBranchHint(unittest.TestCase):
    def test_some_workflow_checks_out_the_repository(self) -> None:
        """Test that the cases below have workflows to look at."""
        self.assertTrue(checkout_workflows(), "no workflow contains actions/checkout")

    def test_the_top_level_env_turns_off_the_default_branch_advice(self) -> None:
        """Test that every checkout workflow turns off advice.defaultBranchName at the top level."""
        for path in checkout_workflows():
            with self.subTest(workflow=path.name):
                env = top_level_env(path.read_text(encoding="utf-8"))
                missing = {
                    key: value for key, value in ADVICE.items() if env.get(key) != value
                }
                self.assertEqual(
                    {},
                    missing,
                    f"{path.name} top-level env lacks {missing}; it has {sorted(env)}",
                )

    def test_no_job_or_step_sets_the_git_config_variables(self) -> None:
        """Test that no job or step of a checkout workflow sets the git config variables."""
        for path in checkout_workflows():
            with self.subTest(workflow=path.name):
                text = path.read_text(encoding="utf-8")
                below_top_level = TOP_LEVEL_ENV.sub("", text, count=1)
                self.assertEqual(
                    [],
                    GIT_CONFIG_VARIABLE.findall(below_top_level),
                    f"{path.name} sets GIT_CONFIG_* outside its top-level env",
                )


if __name__ == "__main__":
    unittest.main()
