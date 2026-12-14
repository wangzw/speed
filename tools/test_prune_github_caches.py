#!/usr/bin/env python3
"""Cases for tools/prune_github_caches.py, the GitHub Actions cache pruner."""

from __future__ import annotations

import http.server
import json
import os
import pathlib
import subprocess
import sys
import threading
import unittest
import urllib.parse

ROOT = pathlib.Path(__file__).resolve().parent.parent
TOOL = ROOT / "tools" / "prune_github_caches.py"

TOKEN = "test-token"
REPOSITORY = "owner/repo"
CACHES_PATH = f"/repos/{REPOSITORY}/actions/caches"


class StubState:
    def __init__(self) -> None:
        self.caches: list[dict[str, object]] = []
        self.requests: list[dict[str, object]] = []
        self.ignore_key_filter = False
        self.get_error_page: int | None = None
        self.get_error_status = 500
        self.get_raw_body: str | None = None
        self.delete_error_status: int | None = None
        self.deleted_ids: list[int] = []


class StubHandler(http.server.BaseHTTPRequestHandler):
    def log_message(self, format: str, *args: object) -> None:
        pass

    @property
    def state(self) -> StubState:
        return self.server.state  # type: ignore[attr-defined]

    def record(self) -> urllib.parse.SplitResult:
        parsed = urllib.parse.urlsplit(self.path)
        self.state.requests.append(
            {
                "method": self.command,
                "path": parsed.path,
                "query": urllib.parse.parse_qs(parsed.query),
                "headers": {name.lower(): value for name, value in self.headers.items()},
            }
        )
        return parsed

    def send_raw(self, status: int, body: str) -> None:
        data = body.encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        if data:
            self.wfile.write(data)

    def send_json(self, status: int, payload: dict[str, object]) -> None:
        self.send_raw(status, json.dumps(payload))

    def do_GET(self) -> None:
        parsed = self.record()
        if parsed.path != CACHES_PATH:
            self.send_json(404, {"message": "not found"})
            return
        query = urllib.parse.parse_qs(parsed.query)
        prefix = query.get("key", [""])[0]
        per_page = int(query.get("per_page", ["30"])[0])
        page = int(query.get("page", ["1"])[0])
        if self.state.get_error_page == page:
            self.send_json(self.state.get_error_status, {"message": "stub failure"})
            return
        if self.state.get_raw_body is not None:
            self.send_raw(200, self.state.get_raw_body)
            return
        matching = [
            cache
            for cache in self.state.caches
            if self.state.ignore_key_filter or str(cache["key"]).startswith(prefix)
        ]
        start = (page - 1) * per_page
        entries = matching[start : start + per_page]
        self.send_json(200, {"total_count": len(matching), "actions_caches": entries})

    def do_DELETE(self) -> None:
        parsed = self.record()
        prefix = f"{CACHES_PATH}/"
        if not parsed.path.startswith(prefix):
            self.send_json(404, {"message": "not found"})
            return
        try:
            cache_id = int(parsed.path[len(prefix) :])
        except ValueError:
            self.send_json(404, {"message": "not found"})
            return
        if self.state.delete_error_status is not None:
            self.send_json(self.state.delete_error_status, {"message": "delete failed"})
            return
        self.state.caches = [cache for cache in self.state.caches if cache["id"] != cache_id]
        self.state.deleted_ids.append(cache_id)
        self.send_raw(204, "")


def cache(cache_id: int, key: str) -> dict[str, object]:
    return {"id": cache_id, "key": key, "size_in_bytes": 1}


class PruneTests(unittest.TestCase):
    def setUp(self) -> None:
        self.state = StubState()
        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), StubHandler)
        self.server.state = self.state  # type: ignore[attr-defined]
        self.server.daemon_threads = True
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()
        host, port = self.server.server_address[:2]
        self.base_url = f"http://{host}:{port}"

    def tearDown(self) -> None:
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=5)

    def run_tool(
        self,
        *arguments: str,
        env: dict[str, str | None] | None = None,
    ) -> subprocess.CompletedProcess[str]:
        process_env: dict[str, str] = {
            "PATH": os.environ.get("PATH", ""),
            "GITHUB_TOKEN": TOKEN,
            "GITHUB_REPOSITORY": REPOSITORY,
            "GITHUB_API_URL": self.base_url,
        }
        for key, value in (env or {}).items():
            if value is None:
                process_env.pop(key, None)
            else:
                process_env[key] = value
        return subprocess.run(
            [sys.executable, str(TOOL), *arguments],
            capture_output=True,
            text=True,
            timeout=60,
            env=process_env,
        )

    def reported_keys(self, completed: subprocess.CompletedProcess[str]) -> list[str]:
        marker = "entries:"
        index = completed.stdout.find(marker)
        self.assertNotEqual(-1, index, f"the run printed no summary:\n{completed.stdout}")
        keys = completed.stdout[index + len(marker) :].strip()
        return [] if not keys else [key.strip() for key in keys.split(",")]

    def get_requests(self) -> list[dict[str, object]]:
        return [r for r in self.state.requests if r["method"] == "GET"]

    def delete_requests(self) -> list[dict[str, object]]:
        return [r for r in self.state.requests if r["method"] == "DELETE"]

    def test_paginates_and_deletes_every_match(self) -> None:
        """Checks every page of a prefix is listed and each match deleted by its id."""
        self.state.caches = [
            cache(index, f"go-build-go-test-Linux-{index:03d}") for index in range(1, 206)
        ]
        completed = self.run_tool("--prefix", "go-build-go-test-Linux-")

        self.assertEqual(0, completed.returncode, completed.stderr)
        self.assertEqual(set(range(1, 206)), set(self.state.deleted_ids))
        gets = self.get_requests()
        self.assertEqual(["1", "2", "3"], [r["query"]["page"][0] for r in gets])
        self.assertEqual(["go-build-go-test-Linux-"] * 3, [r["query"]["key"][0] for r in gets])
        self.assertEqual([CACHES_PATH] * 3, [r["path"] for r in gets])
        self.assertEqual(["100"] * 3, [r["query"]["per_page"][0] for r in gets])
        deletes = self.delete_requests()
        self.assertEqual(205, len(deletes))
        self.assertEqual(
            {f"{CACHES_PATH}/{index}" for index in range(1, 206)},
            {str(r["path"]) for r in deletes},
        )
        for request in self.state.requests:
            self.assertEqual(f"Bearer {TOKEN}", request["headers"]["authorization"])
        self.assertIn("prune_github_caches: deleted 205 entries:", completed.stdout)
        self.assertEqual(
            {f"go-build-go-test-Linux-{index:03d}" for index in range(1, 206)},
            set(self.reported_keys(completed)),
        )

    def test_multiple_prefixes_deduplicate_ids_and_filter_client_side(self) -> None:
        """Checks overlapping prefixes delete a matching id once and non-matching keys stay."""
        self.state.ignore_key_filter = True
        self.state.caches = [
            cache(1, "go-mod-Linux-current"),
            cache(2, "go-Linux-legacy"),
            cache(3, "go-build-go-race-pkg-Linux-xyz"),
            cache(4, "other"),
        ]
        completed = self.run_tool(
            "--prefix",
            "go-",
            "--prefix",
            "go-mod-Linux-",
        )

        self.assertEqual(0, completed.returncode, completed.stderr)
        # id 1 matches both prefixes but is deleted once; 4 matches neither.
        self.assertEqual([1, 2, 3], self.state.deleted_ids)
        self.assertEqual(
            ["go-mod-Linux-current", "go-Linux-legacy", "go-build-go-race-pkg-Linux-xyz"],
            self.reported_keys(completed),
        )
        deletes = self.delete_requests()
        self.assertEqual(3, len(deletes))
        self.assertEqual(
            [f"{CACHES_PATH}/1", f"{CACHES_PATH}/2", f"{CACHES_PATH}/3"],
            [str(r["path"]) for r in deletes],
        )
        self.assertEqual(
            ["go-", "go-mod-Linux-"],
            [r["query"]["key"][0] for r in self.get_requests()],
        )

    def test_keep_skips_only_its_key(self) -> None:
        """Checks --keep leaves the named key in place and deletes the other matches."""
        self.state.caches = [
            cache(10, "go-mod-Linux-current"),
            cache(11, "go-mod-Linux-old"),
        ]
        completed = self.run_tool(
            "--prefix",
            "go-mod-Linux-",
            "--keep",
            "go-mod-Linux-current",
        )

        self.assertEqual(0, completed.returncode, completed.stderr)
        self.assertEqual([11], self.state.deleted_ids)
        self.assertEqual(["go-mod-Linux-old"], self.reported_keys(completed))
        self.assertEqual("go-mod-Linux-", self.get_requests()[0]["query"]["key"][0])
        self.assertEqual(1, len(self.delete_requests()))

    def test_no_matches_exits_zero(self) -> None:
        """Checks a prefix matching nothing makes no deletion and exits zero."""
        self.state.caches = [cache(99, "other")]
        completed = self.run_tool("--prefix", "go-mod-Linux-")

        self.assertEqual(0, completed.returncode, completed.stderr)
        self.assertEqual([], self.delete_requests())
        self.assertIn("prune_github_caches: deleted 0 entries:", completed.stdout)

    def test_refuses_missing_and_malformed_inputs_without_a_request(self) -> None:
        """Checks each invalid flag or missing environment value exits 2 with no API call."""
        self.state.caches = [cache(1, "go-Linux-x")]
        scenarios = {
            "missing prefix": ((), {}, "refus"),
            "empty prefix": (("--prefix", ""), {}, "refus"),
            "empty keep": (("--prefix", "go-", "--keep", ""), {}, "refus"),
            "missing token": (("--prefix", "go-"), {"GITHUB_TOKEN": None}, "refus"),
            "empty token": (("--prefix", "go-"), {"GITHUB_TOKEN": ""}, "refus"),
            "missing repository": (
                ("--prefix", "go-"),
                {"GITHUB_REPOSITORY": None},
                "refus",
            ),
            "empty repository": (("--prefix", "go-"), {"GITHUB_REPOSITORY": ""}, "refus"),
            "unknown flag": (("--prefix", "go-", "--bogus"), {}, "error"),
            "abbreviated flag": (("--pref", "go-"), {}, "error"),
            "prefix without value": (("--prefix",), {}, "error"),
            "keep without value": (("--prefix", "go-", "--keep"), {}, "error"),
        }
        for name, (arguments, env, expected) in scenarios.items():
            with self.subTest(name):
                before = len(self.state.requests)
                completed = self.run_tool(*arguments, env=env)
                self.assertEqual(
                    2,
                    completed.returncode,
                    f"{name}: expected a refusal:\nstdout:\n{completed.stdout}\n"
                    f"stderr:\n{completed.stderr}",
                )
                self.assertIn(expected, completed.stderr.lower(), name)
                self.assertEqual(before, len(self.state.requests), f"{name}: made an API call")
                self.assertEqual([], self.state.deleted_ids)

    def test_an_http_error_on_a_later_page_deletes_nothing(self) -> None:
        """Checks an HTTP error while listing stops with exit 1 before any deletion."""
        self.state.caches = [
            cache(index, f"go-build-go-test-Linux-{index:03d}") for index in range(1, 102)
        ]
        self.state.get_error_page = 2
        completed = self.run_tool("--prefix", "go-build-go-test-Linux-")

        self.assertEqual(1, completed.returncode, completed.stderr)
        self.assertIn("GET", completed.stderr)
        self.assertIn("HTTP 500", completed.stderr)
        self.assertEqual([], self.delete_requests())
        self.assertEqual([], self.state.deleted_ids)

    def test_a_json_error_exits_one_without_deleting(self) -> None:
        """Checks malformed JSON or a bad list stops with exit 1 and the script's own error."""
        bodies = {
            "invalid json": ("{not json", "GET"),
            "missing cache list": (
                json.dumps({"total_count": 0}),
                "response has no actions_caches list",
            ),
            "non-list cache list": (
                json.dumps({"actions_caches": {"id": 1}}),
                "response has no actions_caches list",
            ),
            "entry missing id": (
                json.dumps({"actions_caches": [{"key": "go-Linux-x"}]}),
                "lacks an integer id",
            ),
        }
        for name, (body, expected) in bodies.items():
            with self.subTest(name):
                self.state.caches = [cache(1, "go-Linux-x")]
                self.state.get_raw_body = body
                before = len(self.delete_requests())
                completed = self.run_tool("--prefix", "go-Linux-")
                self.assertEqual(1, completed.returncode, f"{name}:\n{completed.stderr}")
                self.assertIn("prune_github_caches:", completed.stderr, name)
                self.assertIn(expected, completed.stderr, name)
                self.assertNotIn("Traceback", completed.stderr, name)
                self.assertEqual(before, len(self.delete_requests()), name)
                self.assertEqual([], self.state.deleted_ids)

    def test_a_delete_http_error_exits_one_and_stops(self) -> None:
        """Checks a failed deletion reports the HTTP error, exits 1 and deletes no further."""
        self.state.caches = [
            cache(1, "go-Linux-one"),
            cache(2, "go-Linux-two"),
        ]
        self.state.delete_error_status = 500
        completed = self.run_tool("--prefix", "go-Linux-")

        self.assertEqual(1, completed.returncode, completed.stderr)
        self.assertIn("DELETE", completed.stderr)
        self.assertIn("HTTP 500", completed.stderr)
        self.assertEqual(1, len(self.delete_requests()))
        self.assertEqual([], self.state.deleted_ids)


if __name__ == "__main__":
    unittest.main()
