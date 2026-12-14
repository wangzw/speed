#!/usr/bin/env python3
"""Cases for tools/backends.py, the per-checkout integration stack."""

from __future__ import annotations

import contextlib
import io
import json
import os
import pathlib
import re
import socket
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

import backends

ROOT = pathlib.Path(__file__).resolve().parent.parent
PORT_VARIABLES = backends.PORT_VARIABLES
ADDRESS_VARIABLES = [address for _, _, address, _ in backends.SERVICES]

FAKE_DOCKER = """\
#!{python}
import json, os, sys, time

args = sys.argv[1:]
kind = next((argument for argument in args if argument in ("up", "down", "ps")), "")
with open(os.environ["FAKE_DOCKER_LOG"], "a", encoding="utf-8") as log:
    log.write(json.dumps({{
        "args": args,
        "ports": {{
            name: os.environ.get(name)
            for name in os.environ
            if name.startswith("SPEED_TEST_") and name.endswith("_PORT")
        }},
    }}) + "\\n")

delay = float(os.environ.get("FAKE_DOCKER_SLEEP_" + kind.upper(), "0") or "0")
message = os.environ.get("FAKE_DOCKER_MESSAGE_" + kind.upper(), "")
if os.environ.get("FAKE_DOCKER_CLOSE_STREAMS_" + kind.upper()):
    if message:
        print(message, flush=True)
    sys.stdout.flush()
    sys.stderr.flush()
    sys.stdout.close()
    sys.stderr.close()
    for stream_fd in (1, 2):
        try:
            os.close(stream_fd)
        except OSError:
            pass
elif delay and message:
    print(message, flush=True)
if delay:
    time.sleep(delay)

if kind == "ps":
    with open(os.environ["FAKE_DOCKER_PS"], encoding="utf-8") as output:
        sys.stdout.write(output.read())
    sys.exit(0)

if kind == "up":
    count_path = os.environ["FAKE_DOCKER_COUNT"]
    count = int(open(count_path, encoding="utf-8").read() or "0") if os.path.exists(count_path) else 0
    count += 1
    with open(count_path, "w", encoding="utf-8") as counter:
        counter.write(str(count))
    if count <= int(os.environ.get("FAKE_DOCKER_UP_FAILURES", "0")):
        print("bind: address already in use")
        sys.exit(1)
    sys.exit(0)

if kind == "down" and os.environ.get("FAKE_DOCKER_DOWN_FAILS"):
    print("cannot stop container")
    sys.exit(1)

sys.exit(0)
"""


def healthy_stack_output() -> str:
    return "\n".join(
        json.dumps({"Service": service, "State": "running", "Health": "healthy"})
        for service in backends.EXPECTED_SERVICES
    )


def call_kind(record: dict) -> str:
    """Return the compose subcommand of one logged call."""
    return next(
        (argument for argument in record["args"] if argument in ("up", "down", "ps")),
        "",
    )


def compose_images(text: str) -> dict[str, str]:
    """Map each service in compose.yaml text to its image reference."""
    images: dict[str, str] = {}
    current: str | None = None
    for line in text.splitlines():
        service = re.match(r"^  ([a-z0-9_-]+):\s*$", line)
        if service:
            current = service.group(1)
            continue
        image = re.match(r"^    image:\s*(\S+)\s*$", line)
        if image and current:
            images[current] = image.group(1)
    return images


def dependabot_update_block(text: str, ecosystem: str) -> str | None:
    """Return the update block for one package ecosystem in dependabot.yml."""
    lines = text.splitlines()
    start = next(
        (
            i
            for i, line in enumerate(lines)
            if line.strip() == f"- package-ecosystem: {ecosystem}"
        ),
        None,
    )
    if start is None:
        return None
    end = next(
        (i for i in range(start + 1, len(lines)) if re.match(r"^  - ", lines[i])),
        len(lines),
    )
    return "\n".join(lines[start:end])


class PortAndNameTests(unittest.TestCase):
    def test_allocates_four_distinct_ports_that_bind(self) -> None:
        """Test that allocates four distinct ports that bind."""
        ports = backends.allocate_ports()
        self.assertEqual(len(ports), 4)
        self.assertEqual(len(set(ports)), 4, f"allocate_ports returned a duplicate: {ports}")
        for port in ports:
            with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
                sock.bind(("127.0.0.1", port))

    def test_project_name_is_stable_for_one_root_and_distinct_for_another(self) -> None:
        """Test that project name is stable for one root and distinct for another."""
        with tempfile.TemporaryDirectory() as first, tempfile.TemporaryDirectory() as second:
            name = backends.project_name(first)
            self.assertRegex(name, r"^speed-test-[0-9a-f]{12}$")
            self.assertEqual(name, backends.project_name(first))
            self.assertNotEqual(name, backends.project_name(second))

    def test_state_file_round_trips_only_the_project_and_ports(self) -> None:
        """Test that state file round trips only the project and ports."""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            state_path = root / "state.env"
            ports = backends.allocate_ports()
            project = backends.project_name(root)
            backends.write_state(state_path, project, ports)

            state = backends.read_state(state_path, root)
            self.assertIsNotNone(state)
            self.assertEqual(state.project, project)
            self.assertEqual(
                [state.ports[variable] for variable in PORT_VARIABLES],
                ports,
            )
            keys = [
                line.split("=", 1)[0]
                for line in state_path.read_text(encoding="utf-8").splitlines()
                if line
            ]
            self.assertEqual(sorted(keys), sorted([backends.PROJECT_KEY, *PORT_VARIABLES]))

    def test_a_state_file_for_another_root_is_not_read(self) -> None:
        """Test that a state file for another root is not read."""
        with tempfile.TemporaryDirectory() as first, tempfile.TemporaryDirectory() as second:
            state_path = pathlib.Path(first) / "state.env"
            ports = backends.allocate_ports()
            backends.write_state(state_path, backends.project_name(first), ports)
            self.assertIsNone(backends.read_state(state_path, second))

    def test_env_lines_carry_every_variable_the_fixtures_read(self) -> None:
        """Test that env lines carry every variable the fixtures read."""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            state_path = root / "state.env"
            ports = [15432, 16379, 14222, 11222]
            backends.write_state(state_path, backends.project_name(root), ports)
            state = backends.read_state(state_path, root)
            self.assertIsNotNone(state)
            lines = backends.env_lines(state)
            self.assertEqual(
                lines,
                [
                    "SPEED_TEST_PG_ADDR=127.0.0.1:15432",
                    "SPEED_TEST_REDIS_ADDR=127.0.0.1:16379",
                    "SPEED_TEST_NATS_URL=nats://127.0.0.1:14222",
                    "SPEED_TEST_MEMCACHED_ADDR=127.0.0.1:11222",
                ],
            )
            self.assertEqual(
                [line.split("=", 1)[0] for line in lines],
                ADDRESS_VARIABLES,
            )

    def test_env_fails_loudly_without_a_state_file(self) -> None:
        """Test that env fails loudly without a state file."""
        with tempfile.TemporaryDirectory() as directory:
            missing = pathlib.Path(directory) / "absent.env"
            stderr = io.StringIO()
            with contextlib.redirect_stderr(stderr):
                code = backends.print_env(missing, pathlib.Path(directory))
            self.assertNotEqual(code, 0)
            self.assertIn("make deps-up", stderr.getvalue())


class ComposeTests(unittest.TestCase):
    def setUp(self) -> None:
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.scratch = pathlib.Path(temporary.name)
        self.root = self.scratch / "checkout"
        self.root.mkdir()
        self.state = self.scratch / "state.env"
        self.log = self.scratch / "calls.jsonl"
        self.count = self.scratch / "count"
        self.ps_output = self.scratch / "ps.json"
        self.docker = self.scratch / "fake-docker"
        self.docker.write_text(FAKE_DOCKER.format(python=sys.executable), encoding="utf-8")
        self.docker.chmod(0o755)

    def run_with(
        self,
        action: str,
        *,
        up_failures: int = 0,
        down_fails: bool = False,
        ps_output: str = "",
        sleep_seconds: dict[str, float] | None = None,
        messages: dict[str, str] | None = None,
        close_streams: set[str] | None = None,
    ) -> tuple[int, str, str]:
        self.ps_output.write_text(ps_output, encoding="utf-8")
        sleep_seconds = sleep_seconds or {}
        messages = messages or {}
        close_streams = close_streams or set()
        environment = {
            "FAKE_DOCKER_LOG": str(self.log),
            "FAKE_DOCKER_COUNT": str(self.count),
            "FAKE_DOCKER_UP_FAILURES": str(up_failures),
            "FAKE_DOCKER_DOWN_FAILS": "1" if down_fails else "",
            "FAKE_DOCKER_PS": str(self.ps_output),
        }
        for kind in ("up", "down", "ps"):
            suffix = kind.upper()
            environment[f"FAKE_DOCKER_SLEEP_{suffix}"] = str(sleep_seconds.get(kind, 0))
            environment[f"FAKE_DOCKER_MESSAGE_{suffix}"] = messages.get(kind, "")
            environment[f"FAKE_DOCKER_CLOSE_STREAMS_{suffix}"] = (
                "1" if kind in close_streams else ""
            )

        def record_sleep(seconds: float) -> None:
            with self.log.open("a", encoding="utf-8") as log:
                log.write(json.dumps({"sleep": seconds}) + "\n")

        time_double = mock.Mock()
        time_double.sleep.side_effect = record_sleep
        stdout, stderr = io.StringIO(), io.StringIO()
        with mock.patch.object(backends, "time", time_double), mock.patch.dict(
            os.environ, environment
        ), contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            if action == "up":
                code = backends.up(self.state, root=self.root, docker=str(self.docker))
            elif action == "down":
                code = backends.down(self.state, root=self.root, docker=str(self.docker))
            else:
                raise AssertionError(action)
        self.backoffs = [call.args[0] for call in time_double.sleep.call_args_list]
        return code, stdout.getvalue(), stderr.getvalue()

    def records(self) -> list[dict]:
        if not self.log.exists():
            return []
        return [
            json.loads(line)
            for line in self.log.read_text(encoding="utf-8").splitlines()
            if line
        ]

    def calls(self, kind: str | None = None) -> list[dict]:
        records = [record for record in self.records() if "args" in record]
        if kind is None:
            return records
        return [record for record in records if kind in record["args"]]

    def events(self) -> list[str]:
        return [
            f"sleep({record['sleep']})" if "sleep" in record else call_kind(record)
            for record in self.records()
        ]

    def write_stack(self) -> list[int]:
        ports = [15432, 16379, 14222, 11222]
        backends.write_state(self.state, backends.project_name(self.root), ports)
        return ports

    def test_up_retries_a_failed_start_and_keeps_the_successful_allocation(self) -> None:
        """Test that up retries a failed start and keeps the successful allocation."""
        code, stdout, stderr = self.run_with("up", up_failures=2)
        self.assertEqual(code, 0, stdout + stderr)
        attempts = self.calls("up")
        self.assertEqual(len(attempts), 3, stderr)
        for attempt in attempts:
            self.assertEqual(sorted(attempt["ports"]), sorted(PORT_VARIABLES))
            self.assertTrue(all(value.isdigit() for value in attempt["ports"].values()))
        self.assertTrue(self.state.exists())
        state = backends.read_state(self.state, self.root)
        self.assertIsNotNone(state)
        self.assertEqual(
            [state.ports[variable] for variable in PORT_VARIABLES],
            [int(attempts[-1]["ports"][variable]) for variable in PORT_VARIABLES],
            "the state file does not record the allocation the successful attempt used",
        )
        self.assertIn("started", stdout)
        self.assertEqual(len(self.calls("down")), 2, stderr)
        self.assertEqual(
            [call_kind(record) for record in self.calls()],
            ["up", "down", "up", "down", "up"],
        )

    def test_each_retry_uses_fresh_ports_and_the_state_keeps_the_last_ones(self) -> None:
        """Test that each retry uses fresh ports and the state keeps the last ones."""
        allocations = [
            [15432, 16379, 14222, 11222],
            [25432, 26379, 24222, 21222],
            [35432, 36379, 34222, 31222],
        ]
        with mock.patch.object(
            backends, "allocate_ports", side_effect=allocations
        ) as allocate:
            code, stdout, stderr = self.run_with("up", up_failures=2)
        self.assertEqual(code, 0, stdout + stderr)
        self.assertEqual(allocate.call_count, len(allocations))
        attempts = self.calls("up")
        self.assertEqual(len(attempts), len(allocations), stderr)
        for attempt, expected in zip(attempts, allocations):
            self.assertEqual(
                [int(attempt["ports"][variable]) for variable in PORT_VARIABLES],
                expected,
            )
        state = backends.read_state(self.state, self.root)
        self.assertIsNotNone(state)
        self.assertEqual(
            [state.ports[variable] for variable in PORT_VARIABLES],
            allocations[-1],
            "the state file does not record the last allocation",
        )

    def test_the_timeout_constants_keep_their_specified_defaults(self) -> None:
        """Test that the timeout constants keep their specified defaults."""
        expected = {
            "UP_WAIT_TIMEOUT_SECONDS": 180,
            "UP_TIMEOUT_SECONDS": 600,
            "DOWN_TIMEOUT_SECONDS": 120,
            "PS_TIMEOUT_SECONDS": 60,
            "BACKOFF_SECONDS": (5, 15),
        }
        for name, value in expected.items():
            with self.subTest(constant=name):
                self.assertEqual(
                    getattr(backends, name, None),
                    value,
                    f"backends.{name} is not {value!r}",
                )

    def test_the_final_failure_removes_the_state_and_reports_the_last_output(self) -> None:
        """Test that the final failure removes the state and reports the last output."""
        code, _, stderr = self.run_with("up", up_failures=99)
        self.assertNotEqual(code, 0)
        self.assertEqual(len(self.calls("up")), backends.ATTEMPTS)
        self.assertFalse(self.state.exists(), "a failed allocation left its state file behind")
        self.assertEqual(
            len(self.calls("down")),
            backends.ATTEMPTS,
            "every failed attempt and the final failure must clean up the project",
        )
        self.assertEqual(
            [call_kind(record) for record in self.calls()],
            ["up", "down"] * backends.ATTEMPTS,
        )
        self.assertIn("bind: address already in use", stderr)
        self.assertIn("last output", stderr)

    def test_a_failed_cleanup_keeps_the_state_file_for_deps_down(self) -> None:
        """Test that a failed cleanup keeps the state file for deps down."""
        code, _, stderr = self.run_with("up", up_failures=99, down_fails=True)
        self.assertNotEqual(code, 0)
        self.assertEqual(len(self.calls("down")), backends.ATTEMPTS)
        self.assertTrue(self.calls("down"), "the failed project was not taken down")
        self.assertTrue(
            self.state.exists(),
            "a failed teardown deleted the state file 'make deps-down' needs to finish the job",
        )
        self.assertIsNotNone(backends.read_state(self.state, self.root))
        self.assertIn("cannot stop container", stderr)
        self.assertIn("make deps-down", stderr)
        self.assertIn("last output", stderr)

    def test_every_up_invocation_passes_the_wait_timeout(self) -> None:
        """Test that every up invocation passes the wait timeout."""
        code, _, stderr = self.run_with("up", up_failures=2)
        self.assertEqual(code, 0, stderr)
        attempts = self.calls("up")
        self.assertEqual(len(attempts), backends.ATTEMPTS)
        for attempt in attempts:
            arguments = attempt["args"]
            index = arguments.index("-p")
            self.assertEqual(
                arguments[index + 2 :],
                ["up", "-d", "--wait", "--wait-timeout", "180"],
            )
        self.assertEqual(backends.UP_WAIT_TIMEOUT_SECONDS, 180)

    def test_retries_back_off_five_then_fifteen_seconds(self) -> None:
        """Test that retries back off five then fifteen seconds."""
        code, _, stderr = self.run_with("up", up_failures=2)
        self.assertEqual(code, 0, stderr)
        self.assertEqual(self.backoffs, [5, 15])
        self.assertEqual(
            self.events(),
            ["up", "down", "sleep(5)", "up", "down", "sleep(15)", "up"],
        )

    def test_the_final_failure_does_not_sleep_after_the_last_attempt(self) -> None:
        """Test that the final failure does not sleep after the last attempt."""
        code, _, _ = self.run_with("up", up_failures=99)
        self.assertNotEqual(code, 0)
        self.assertEqual(self.backoffs, [5, 15])
        self.assertEqual(
            self.events(),
            [
                "up",
                "down",
                "sleep(5)",
                "up",
                "down",
                "sleep(15)",
                "up",
                "down",
            ],
        )

    def test_polling_a_slow_child_exit_does_not_enter_the_backoff_record(self) -> None:
        """Test that polling a slow child exit does not enter the backoff record."""
        with mock.patch.object(backends, "BACKOFF_SECONDS", (0.05, 15)):
            code, _, _ = self.run_with(
                "up",
                up_failures=99,
                sleep_seconds={"down": 0.05},
                close_streams={"down"},
            )
        self.assertNotEqual(code, 0)
        self.assertEqual(self.backoffs, [0.05, 15])
        self.assertEqual(
            self.events(),
            [
                "up",
                "down",
                "sleep(0.05)",
                "up",
                "down",
                "sleep(15)",
                "up",
                "down",
            ],
        )

    def test_an_up_timeout_is_reported_cleaned_up_and_retried(self) -> None:
        """Test that an up timeout is reported cleaned up and retried."""
        with mock.patch.object(backends, "UP_TIMEOUT_SECONDS", 1, create=True):
            code, _, stderr = self.run_with(
                "up",
                sleep_seconds={"up": 5},
                messages={"up": "pulling image slowly"},
            )
        self.assertNotEqual(code, 0)
        self.assertEqual(len(self.calls("up")), backends.ATTEMPTS)
        self.assertEqual(len(self.calls("down")), backends.ATTEMPTS)
        self.assertEqual(
            [call_kind(record) for record in self.calls()],
            ["up", "down"] * backends.ATTEMPTS,
        )
        self.assertIn("timed out after 1 seconds", stderr)
        self.assertIn("pulling image slowly", stderr)
        self.assertIn("last output", stderr)
        self.assertFalse(self.state.exists())
        self.assertEqual(self.backoffs, [5, 15])

    def test_a_cleanup_failure_before_a_retry_is_reported_and_the_retry_runs(self) -> None:
        """Test that a cleanup failure before a retry is reported and the retry runs."""
        code, stdout, stderr = self.run_with("up", up_failures=2, down_fails=True)
        self.assertEqual(code, 0, stdout + stderr)
        self.assertEqual(len(self.calls("up")), 3)
        self.assertEqual(len(self.calls("down")), 2)
        self.assertIn("cannot stop container", stderr)
        self.assertIn("cleanup", stderr)
        self.assertIn("started", stdout)

    def test_a_cleanup_timeout_before_a_retry_is_reported_and_the_retry_runs(self) -> None:
        """Test that a cleanup timeout before a retry is reported and the retry runs."""
        with mock.patch.object(backends, "DOWN_TIMEOUT_SECONDS", 1, create=True):
            code, stdout, stderr = self.run_with(
                "up",
                up_failures=1,
                sleep_seconds={"down": 5},
                messages={"down": "stopping containers"},
            )
        self.assertEqual(code, 0, stdout + stderr)
        self.assertEqual(len(self.calls("up")), 2)
        self.assertEqual(len(self.calls("down")), 1)
        self.assertIn("timed out after 1 seconds", stderr)
        self.assertIn("stopping containers", stderr)
        self.assertIn("cleanup after attempt 1 failed", stderr)
        self.assertIn("started", stdout)
        self.assertTrue(self.state.exists())
        self.assertIsNotNone(backends.read_state(self.state, self.root))

    def test_a_final_cleanup_timeout_keeps_the_state_file_and_reports_it(self) -> None:
        """Test that a final cleanup timeout keeps the state file and reports it."""
        with mock.patch.object(backends, "DOWN_TIMEOUT_SECONDS", 1, create=True):
            code, _, stderr = self.run_with(
                "up",
                up_failures=99,
                sleep_seconds={"down": 5},
                messages={"down": "stopping containers"},
            )
        self.assertNotEqual(code, 0)
        self.assertEqual(len(self.calls("up")), backends.ATTEMPTS)
        self.assertEqual(len(self.calls("down")), backends.ATTEMPTS)
        self.assertTrue(self.state.exists())
        self.assertIsNotNone(backends.read_state(self.state, self.root))
        self.assertIn("timed out after 1 seconds", stderr)
        self.assertIn("stopping containers", stderr)
        self.assertIn("taking the project down failed", stderr)
        self.assertIn("make deps-down", stderr)
        self.assertIn("last output", stderr)

    def test_a_ps_timeout_is_not_treated_as_healthy(self) -> None:
        """Test that a ps timeout is not treated as healthy."""
        self.write_stack()
        with mock.patch.object(backends, "PS_TIMEOUT_SECONDS", 1, create=True):
            code, stdout, stderr = self.run_with(
                "up",
                ps_output=healthy_stack_output(),
                sleep_seconds={"ps": 5},
            )
        self.assertEqual(code, 0, stdout + stderr)
        self.assertEqual(len(self.calls("ps")), 1)
        self.assertTrue(self.calls("up"), "a stack whose ps timed out was reused")
        self.assertNotIn("reusing", stdout)

    def test_a_down_timeout_fails_and_keeps_the_state_file(self) -> None:
        """Test that a down timeout fails and keeps the state file."""
        self.write_stack()
        with mock.patch.object(backends, "DOWN_TIMEOUT_SECONDS", 1, create=True):
            code, _, stderr = self.run_with(
                "down",
                sleep_seconds={"down": 5},
                messages={"down": "stopping containers"},
            )
        self.assertNotEqual(code, 0)
        self.assertTrue(self.state.exists())
        self.assertIsNotNone(backends.read_state(self.state, self.root))
        self.assertIn("timed out after 1 seconds", stderr)
        self.assertIn("stopping containers", stderr)

    def test_compose_requires_a_keyword_only_timeout(self) -> None:
        """Test that compose requires a keyword only timeout."""
        with self.assertRaises(TypeError):
            backends.compose(str(self.docker), self.root, "project", "ps", 60)

    def test_compose_passes_its_timeout_to_subprocess(self) -> None:
        """Test that compose passes its timeout to subprocess."""
        result = subprocess.CompletedProcess([], 0, "", "")
        with mock.patch.object(backends.subprocess, "run", return_value=result) as run:
            backends.compose("docker", self.root, "project", "ps", timeout=7)
        self.assertEqual(run.call_args.kwargs["timeout"], 7)

    def test_a_stale_state_file_is_not_reused(self) -> None:
        """Test that a stale state file is not reused."""
        self.write_stack()
        code, _, stderr = self.run_with("up", ps_output="")
        self.assertEqual(code, 0, stderr)
        self.assertTrue(self.calls("ps"), "the existing state was reused without checking the containers")
        self.assertTrue(self.calls("up"), "a stack whose containers are gone was reused")

    def test_a_healthy_stack_is_reused(self) -> None:
        """Test that a healthy stack is reused."""
        ports = self.write_stack()
        code, stdout, stderr = self.run_with("up", ps_output=healthy_stack_output())
        self.assertEqual(code, 0, stderr)
        self.assertEqual(self.calls("up"), [], "a healthy stack was started again")
        self.assertEqual(len(self.calls("ps")), 1)
        self.assertIn("reusing", stdout)
        state = backends.read_state(self.state, self.root)
        self.assertIsNotNone(state)
        self.assertEqual([state.ports[variable] for variable in PORT_VARIABLES], ports)

    def test_down_names_the_state_projects_project_and_removes_the_file(self) -> None:
        """Test that down names the state projects project and removes the file."""
        self.write_stack()
        project = backends.project_name(self.root)
        code, _, stderr = self.run_with("down")
        self.assertEqual(code, 0, stderr)
        calls = self.calls("down")
        self.assertEqual(len(calls), 1)
        arguments = calls[0]["args"]
        self.assertIn("-p", arguments)
        self.assertEqual(arguments[arguments.index("-p") + 1], project)
        self.assertFalse(self.state.exists())

    def test_down_without_a_state_file_touches_no_project(self) -> None:
        """Test that down without a state file touches no project."""
        code, _, _ = self.run_with("down")
        self.assertEqual(code, 0)
        self.assertEqual(self.calls(), [])

    def test_down_refuses_a_state_file_that_is_not_this_checkout(self) -> None:
        """Test that down refuses a state file that is not this checkout."""
        with tempfile.TemporaryDirectory() as other:
            backends.write_state(self.state, backends.project_name(other), [15432, 16379, 14222, 11222])
        code, _, stderr = self.run_with("down")
        self.assertNotEqual(code, 0)
        self.assertEqual(self.calls(), [])
        self.assertIn("refusing to guess", stderr)


class PinnedBackendImageTests(unittest.TestCase):
    def test_root_compose_pins_every_service_image_to_a_tag_and_digest(self) -> None:
        """Test that root compose pins every service image to a tag and digest."""
        images = compose_images((ROOT / "compose.yaml").read_text(encoding="utf-8"))
        self.assertEqual(set(images), set(backends.EXPECTED_SERVICES))
        tag_prefixes = {
            "postgres": "postgres:19.",
            "redis": "redis:8.",
            "nats": "nats:2.",
            "memcached": "memcached:1.6.",
        }
        for service, image in images.items():
            with self.subTest(service=service):
                self.assertTrue(
                    image.startswith(tag_prefixes[service]),
                    f"{service} image {image} is not on the allowed release line "
                    f"{tag_prefixes[service]}",
                )
                match = re.fullmatch(
                    r"(?P<name>[a-z0-9._/-]+):(?P<version>\d+(?:\.\d+)+)-alpine"
                    r"@sha256:(?P<digest>[0-9a-f]{64})",
                    image,
                )
                self.assertIsNotNone(
                    match,
                    f"{service} image is not an exact tag with a digest: {image}",
                )
                assert match is not None
                self.assertEqual(match.group("name"), service)

    def test_dependabot_covers_the_root_compose_file_weekly(self) -> None:
        """Test that dependabot covers the root compose file weekly."""
        dependabot = (ROOT / ".github" / "dependabot.yml").read_text(encoding="utf-8")
        block = dependabot_update_block(dependabot, "docker-compose")
        self.assertIsNotNone(block, "no docker-compose update entry")
        assert block is not None
        self.assertRegex(block, r"(?m)^\s+directory: /\s*$")
        self.assertRegex(block, r"(?m)^\s+interval: weekly\s*$")
        self.assertRegex(block, r'(?m)^\s+prefix: "chore\(deps\)"\s*$')
        self.assertIn("docker-compose-minor-patch:", block)
        self.assertRegex(block, r'(?m)^\s+patterns: \["\*"\]\s*$')
        self.assertRegex(block, r"(?m)^\s+update-types: \[minor, patch\]\s*$")
        docker = dependabot_update_block(dependabot, "docker")
        self.assertIsNotNone(docker, "the existing docker entry for starters/demo was removed")
        assert docker is not None
        self.assertRegex(docker, r"(?m)^\s+directory: /starters/demo\s*$")


if __name__ == "__main__":
    unittest.main()
