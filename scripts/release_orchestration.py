#!/usr/bin/env python3
"""Small, testable decisions used by the protected production release workflow."""

from __future__ import annotations

import argparse
import json
import re
import subprocess
import sys
from pathlib import Path
from typing import Any


SHA_RE = re.compile(r"[0-9a-f]{40}")
REQUIRED_CHECKS = ("Quality gates", "Secret scan")
LEGACY_PRODUCTION_BRANCH = "feat/production-deployment-readiness"
RELEASE_BRANCHES = (LEGACY_PRODUCTION_BRANCH, "master")


def active_release_branch(configured_branch: str | None) -> str:
    """Resolve the one authorized production branch, defaulting to today's branch."""
    branch = configured_branch or LEGACY_PRODUCTION_BRANCH
    if branch not in RELEASE_BRANCHES:
        raise ValueError("production release branch must be master or the current production branch")
    return branch


def release_sha_from_event(
    payload: dict[str, Any], event_name: str, repository: str, branch: str, release_sha: str | None = None
) -> str:
    if event_name not in ("push", "workflow_dispatch"):
        raise ValueError(f"unsupported release event: {event_name}")
    event_repository = (payload.get("repository") or {}).get("full_name")
    event_ref = payload.get("ref")
    valid_refs = (f"refs/heads/{branch}", branch) if event_name == "workflow_dispatch" else (f"refs/heads/{branch}",)
    if event_ref not in valid_refs or event_repository != repository:
        raise ValueError("release source must be a push from this repository's protected production branch")
    sha = payload.get("after", "") if event_name == "push" else release_sha
    if event_name == "push" and release_sha is not None and sha != release_sha:
        raise ValueError("release revision must match the protected-branch push event")
    if not isinstance(sha, str) or not SHA_RE.fullmatch(sha):
        raise ValueError("release revision must be a full lowercase 40-character SHA")
    return sha


def required_checks_state(check_runs: list[dict[str, Any]]) -> tuple[str, str]:
    """Return pass, pending, or fail using the latest run of each required job."""
    for name in REQUIRED_CHECKS:
        matching = [check for check in check_runs if check.get("name") == name]
        if not matching:
            return "pending", f"waiting for required check: {name}"
        latest = max(
            matching,
            key=lambda check: (
                check.get("completed_at") or check.get("started_at") or check.get("created_at") or "",
                check.get("id", 0),
            ),
        )
        if latest.get("status") != "completed":
            return "pending", f"required check is still running: {name}"
        if latest.get("conclusion") != "success":
            return "fail", f"required check did not pass: {name} ({latest.get('conclusion')})"
    return "pass", "Quality gates and Secret scan passed for the release revision"


def expected_api_revision(repository: Path, release_sha: str) -> str:
    if not SHA_RE.fullmatch(release_sha):
        raise ValueError("release revision must be a full lowercase 40-character SHA")
    result = subprocess.run(
        ["git", "-C", str(repository), "log", "-1", "--format=%H", release_sha, "--", "services/api"],
        check=True,
        capture_output=True,
        text=True,
    )
    revision = result.stdout.strip()
    if not SHA_RE.fullmatch(revision):
        raise ValueError("could not resolve the latest API-root revision")
    return revision


def release_plan(release_sha: str, branch_tip: str, api_revision: str) -> dict[str, Any]:
    if not SHA_RE.fullmatch(release_sha) or not SHA_RE.fullmatch(branch_tip) or not SHA_RE.fullmatch(api_revision):
        raise ValueError("release, branch tip, and API revisions must be full lowercase Git SHAs")
    if release_sha != branch_tip:
        return {"deploy": False, "reason": "a newer production revision superseded this release"}
    return {"deploy": True, "release_sha": release_sha, "api_revision": api_revision}


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    event_parser = commands.add_parser("event")
    event_parser.add_argument("--event-path", required=True)
    event_parser.add_argument("--event-name", required=True)
    event_parser.add_argument("--repository", required=True)
    event_parser.add_argument("--branch", required=True)
    event_parser.add_argument("--release-sha")
    checks_parser = commands.add_parser("checks")
    checks_parser.add_argument("--file", required=True)
    plan_parser = commands.add_parser("plan")
    plan_parser.add_argument("--release-sha", required=True)
    plan_parser.add_argument("--branch-tip", required=True)
    plan_parser.add_argument("--repository", default=".")
    args = parser.parse_args()

    try:
        if args.command == "event":
            payload = json.loads(Path(args.event_path).read_text())
            branch = active_release_branch(args.branch)
            print(f"release_sha={release_sha_from_event(payload, args.event_name, args.repository, branch, args.release_sha)}")
        elif args.command == "checks":
            payload = json.loads(Path(args.file).read_text())
            state, message = required_checks_state(payload.get("check_runs", []))
            print(message)
            return {"pass": 0, "pending": 2, "fail": 1}[state]
        else:
            api_revision = expected_api_revision(Path(args.repository), args.release_sha)
            plan = release_plan(args.release_sha, args.branch_tip, api_revision)
            print(f"deploy={'true' if plan['deploy'] else 'false'}")
            print(f"release_sha={args.release_sha}")
            print(f"api_revision={api_revision}")
            if not plan["deploy"]:
                print(plan["reason"])
    except (OSError, ValueError, subprocess.CalledProcessError, json.JSONDecodeError) as error:
        print(f"release validation failed: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
