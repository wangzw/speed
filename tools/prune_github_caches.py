#!/usr/bin/env python3
"""Delete the GitHub Actions cache entries whose keys match a prefix.

The command line, the matching rule and the exit codes are in tools/README.md.
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request

DEFAULT_API_URL = "https://api.github.com"
PER_PAGE = 100
API_VERSION = "2022-11-28"
TIMEOUT_SECONDS = 60


class ApiError(Exception):
    """An HTTP or JSON failure while listing or deleting a cache."""


def _refuse(reason: str) -> int:
    print(f"prune_github_caches: refusing to prune: {reason}", file=sys.stderr)
    return 2


def _headers(token: str) -> dict[str, str]:
    return {
        "Authorization": f"Bearer {token}",
        "Accept": "application/vnd.github+json",
        "X-GitHub-Api-Version": API_VERSION,
    }


def _http_error(method: str, url: str, error: urllib.error.HTTPError) -> ApiError:
    detail = ""
    try:
        detail = error.read().decode("utf-8", "replace").strip()
    except OSError:
        pass
    suffix = f": {detail}" if detail else ""
    return ApiError(f"{method} {url}: HTTP {error.code} {error.reason}{suffix}")


def _get_json(url: str, token: str) -> dict[str, object]:
    request = urllib.request.Request(url, headers=_headers(token), method="GET")
    try:
        with urllib.request.urlopen(request, timeout=TIMEOUT_SECONDS) as response:
            return json.load(response)
    except urllib.error.HTTPError as error:
        raise _http_error("GET", url, error) from error
    except urllib.error.URLError as error:
        raise ApiError(f"GET {url}: {error.reason}") from error
    except (OSError, ValueError) as error:
        raise ApiError(f"GET {url}: {error}") from error


def _delete(url: str, token: str) -> None:
    request = urllib.request.Request(url, headers=_headers(token), method="DELETE")
    try:
        with urllib.request.urlopen(request, timeout=TIMEOUT_SECONDS) as response:
            response.read()
    except urllib.error.HTTPError as error:
        raise _http_error("DELETE", url, error) from error
    except urllib.error.URLError as error:
        raise ApiError(f"DELETE {url}: {error.reason}") from error
    except OSError as error:
        raise ApiError(f"DELETE {url}: {error}") from error


def _list_matches(
    api_url: str, repository: str, prefixes: list[str], token: str
) -> list[tuple[int, str]]:
    matches: list[tuple[int, str]] = []
    seen_ids: set[int] = set()
    for prefix in prefixes:
        page = 1
        while True:
            query = urllib.parse.urlencode(
                {"key": prefix, "per_page": PER_PAGE, "page": page}
            )
            url = f"{api_url}/repos/{repository}/actions/caches?{query}"
            data = _get_json(url, token)
            if not isinstance(data, dict) or not isinstance(data.get("actions_caches"), list):
                raise ApiError(f"GET {url}: response has no actions_caches list")
            entries = data["actions_caches"]
            for entry in entries:
                if (
                    not isinstance(entry, dict)
                    or not isinstance(entry.get("id"), int)
                    or isinstance(entry.get("id"), bool)
                    or not isinstance(entry.get("key"), str)
                ):
                    raise ApiError(f"GET {url}: a cache entry lacks an integer id or string key")
                cache_id = entry["id"]
                key = entry["key"]
                if not key.startswith(prefix) or cache_id in seen_ids:
                    continue
                seen_ids.add(cache_id)
                matches.append((cache_id, key))
            if len(entries) < PER_PAGE:
                break
            page += 1
    return matches


def _report(deleted: list[str]) -> None:
    keys = ", ".join(deleted)
    print(f"prune_github_caches: deleted {len(deleted)} entries: {keys}".rstrip())


def prune(
    api_url: str,
    repository: str,
    prefixes: list[str],
    keep: str | None,
    token: str,
) -> int:
    """Delete every matching cache except the kept key; 0 done, 1 on an error."""
    try:
        matches = _list_matches(api_url, repository, prefixes, token)
    except ApiError as error:
        print(f"prune_github_caches: {error}", file=sys.stderr)
        return 1

    if keep is not None:
        matches = [(cache_id, key) for cache_id, key in matches if key != keep]

    deleted: list[str] = []
    for cache_id, key in matches:
        url = f"{api_url}/repos/{repository}/actions/caches/{cache_id}"
        try:
            _delete(url, token)
        except ApiError as error:
            print(f"prune_github_caches: {error}", file=sys.stderr)
            _report(deleted)
            return 1
        deleted.append(key)
    _report(deleted)
    return 0


def main(argv: list[str] | None = None) -> int:
    """Delete cache entries matching a prefix; 0 done, 2 refused, 1 on an error."""
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0], allow_abbrev=False)
    parser.add_argument(
        "--prefix",
        action="append",
        default=[],
        help="a cache-key prefix to delete (repeatable)",
    )
    parser.add_argument("--keep", help="a cache key to keep")
    args = parser.parse_args(argv)

    if not args.prefix:
        return _refuse("no --prefix was given")
    if any(not prefix for prefix in args.prefix):
        return _refuse("an empty --prefix was given")
    if args.keep is not None and not args.keep:
        return _refuse("--keep is empty")
    token = os.environ.get("GITHUB_TOKEN", "")
    if not token:
        return _refuse("GITHUB_TOKEN is not set")
    repository = os.environ.get("GITHUB_REPOSITORY", "")
    if not repository:
        return _refuse("GITHUB_REPOSITORY is not set")
    api_url = (os.environ.get("GITHUB_API_URL") or DEFAULT_API_URL).rstrip("/")
    return prune(api_url, repository, args.prefix, args.keep, token)


if __name__ == "__main__":
    raise SystemExit(main())
