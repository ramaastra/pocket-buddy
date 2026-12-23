#!/usr/bin/env python3
"""Read-only (apart from disabled-registration probes) release smoke checks."""

from __future__ import annotations

import argparse
import json
import re
import sys
import time
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen


def request(url: str, method: str = "GET", body: bytes | None = None, headers: dict[str, str] | None = None, timeout: float = 12):
    req = Request(url, data=body, method=method, headers=headers or {})
    try:
        response = urlopen(req, timeout=timeout)
    except HTTPError as error:
        response = error
    with response:
        return response.status, {key.lower(): value for key, value in response.headers.items()}, response.read(2_000_000)


def require(condition: bool, message: str) -> None:
    if not condition:
        raise RuntimeError(message)


def get_json(url: str, timeout: float = 12):
    status, headers, body = request(url, timeout=timeout)
    require(status == 200, f"GET {url} returned HTTP {status}")
    try:
        return json.loads(body), headers
    except (UnicodeDecodeError, json.JSONDecodeError) as error:
        raise RuntimeError(f"GET {url} returned invalid JSON") from error


def require_security_headers(headers: dict[str, str], label: str, https: bool) -> None:
    require("no-store" in headers.get("cache-control", "").lower(), f"{label} is missing Cache-Control: no-store")
    require(headers.get("x-content-type-options", "").lower() == "nosniff", f"{label} is missing nosniff")
    require(headers.get("x-frame-options", "").lower() == "deny", f"{label} is missing frame protection")
    require("frame-ancestors 'none'" in headers.get("content-security-policy", ""), f"{label} is missing CSP frame protection")
    if https:
        require("max-age=" in headers.get("strict-transport-security", ""), f"{label} is missing HSTS")


def backend_ready_check(api_origin: str, revision: str, request_timeout: float) -> None:
    # Check the revision before health so an old backend does not wake the
    # database while Render is still building the intended API revision.
    version, version_headers = get_json(f"{api_origin}/api/version", request_timeout)
    require_security_headers(version_headers, "backend version", api_origin.startswith("https://"))
    require(version.get("revision") == revision, "backend is not running the expected release revision")
    status, headers, _ = request(f"{api_origin}/api/health", timeout=request_timeout)
    require(status == 200, f"backend readiness returned HTTP {status}")
    require_security_headers(headers, "backend readiness", api_origin.startswith("https://"))


def revision_check(api_origin: str, revision: str, request_timeout: float) -> int:
    """Return 2 only when a reachable API is on a different/older revision."""
    try:
        status, headers, body = request(f"{api_origin}/api/version", timeout=request_timeout)
    except (OSError, URLError):
        print("FAIL API version endpoint could not be reached", file=sys.stderr)
        return 1
    if status == 404:
        print("API version endpoint is unavailable; the API revision needs deployment.")
        return 2
    if status != 200:
        print(f"FAIL API version endpoint returned HTTP {status}", file=sys.stderr)
        return 1
    require_security_headers(headers, "backend version", api_origin.startswith("https://"))
    try:
        current = json.loads(body).get("revision")
    except (UnicodeDecodeError, json.JSONDecodeError, AttributeError):
        print("FAIL API version endpoint returned invalid JSON", file=sys.stderr)
        return 1
    if current == revision:
        print(f"PASS API already runs expected revision {revision}")
        return 0
    print("API reports another revision; an exact API deploy is required.")
    return 2


def registration_check(origin: str, label: str, https: bool, web_origin: str) -> None:
    config, config_headers = get_json(f"{origin}/api/auth/config")
    require_security_headers(config_headers, f"{label} auth config", https)
    require(config.get("publicRegistrationEnabled") is False, f"{label} reports public registration enabled or unknown")
    payload = json.dumps({"email": "release-smoke@example.test", "name": "Synthetic release smoke"}).encode()
    # This is a non-idempotent endpoint in general. The expected disabled path
    # is checked exactly once and is never included in the backend retry loop.
    status, headers, _ = request(
        f"{origin}/api/auth/register",
        method="POST",
        body=payload,
        headers={"Content-Type": "application/json", "Origin": web_origin},
    )
    require(status == 403, f"{label} registration probe returned HTTP {status}, expected 403")
    require_security_headers(headers, f"{label} registration rejection", https)


def backend_policy_check(api_origin: str, web_origin: str) -> None:
    registration_check(api_origin, "direct backend", api_origin.startswith("https://"), web_origin)


def full_check(web_origin: str, api_origin: str, release_revision: str, api_revision: str, request_timeout: float) -> None:
    https = web_origin.startswith("https://")
    status, headers, html = request(f"{web_origin}/")
    require(status == 200, f"frontend root returned HTTP {status}")
    require_security_headers(headers, "frontend root", https)
    meta = re.search(rb'<meta\s+name="pocket-buddy-release"\s+content="([0-9a-f]{40})"', html)
    require(meta is not None and meta.group(1).decode() == release_revision, "frontend HTML does not identify the expected release revision")
    for path in ("/sign-in", "/sign-up", "/forgot-password", "/transactions", "/budgets", "/categories", "/recurring"):
        route_status, route_headers, _ = request(f"{web_origin}{path}")
        require(route_status == 200, f"frontend route {path} returned HTTP {route_status}")
        require_security_headers(route_headers, f"frontend route {path}", https)

    version, proxy_headers = get_json(f"{web_origin}/api/version", request_timeout)
    require_security_headers(proxy_headers, "same-origin version proxy", https)
    require(version.get("revision") == api_revision, "same-origin API proxy returned a different backend revision")
    health, proxy_headers = get_json(f"{web_origin}/api/health", request_timeout)
    require_security_headers(proxy_headers, "same-origin health proxy", https)
    require(health.get("status") == "ok", "same-origin API health proxy did not return ready")
    registration_check(web_origin, "same-origin API", https, web_origin)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--web-origin", required=True)
    parser.add_argument("--api-origin", required=True)
    parser.add_argument("--expected-revision", required=True)
    parser.add_argument("--expected-api-revision", help="Exact API commit; defaults to --expected-revision")
    parser.add_argument("--stage", choices=("revision", "backend", "full"), default="full")
    parser.add_argument("--attempts", type=int, default=30)
    parser.add_argument("--interval-seconds", type=float, default=5)
    parser.add_argument("--timeout-seconds", type=float, help="Overall bounded backend readiness timeout")
    parser.add_argument("--request-timeout-seconds", type=float, default=12)
    args = parser.parse_args(argv)
    api_revision = args.expected_api_revision or args.expected_revision
    if not re.fullmatch(r"[0-9a-f]{40}", args.expected_revision) or not re.fullmatch(r"[0-9a-f]{40}", api_revision):
        parser.error("release and API revisions must be full lowercase Git SHAs")
    if not 1 <= args.attempts <= 60 or not 0 <= args.interval_seconds <= 30:
        parser.error("retry bounds are invalid")
    if args.timeout_seconds is not None and not 1 <= args.timeout_seconds <= 1800:
        parser.error("--timeout-seconds must be between 1 and 1800")
    if not 1 <= args.request_timeout_seconds <= 30:
        parser.error("--request-timeout-seconds must be between 1 and 30")
    for origin in (args.web_origin, args.api_origin):
        if not re.fullmatch(r"https?://[^/]+", origin):
            parser.error("origins must be scheme and host only")
    if args.stage == "revision":
        for attempt in range(args.attempts):
            try:
                result = revision_check(args.api_origin, api_revision, args.request_timeout_seconds)
            except RuntimeError as error:
                print(f"FAIL API revision check: {error}", file=sys.stderr)
                return 1
            if result != 1 or attempt + 1 == args.attempts:
                return result
            time.sleep(args.interval_seconds)
    error = None
    deadline = time.monotonic() + args.timeout_seconds if args.timeout_seconds is not None else None
    attempts = 0
    while attempts < args.attempts and (deadline is None or time.monotonic() < deadline):
        attempts += 1
        try:
            backend_ready_check(args.api_origin, api_revision, args.request_timeout_seconds)
            error = None
            break
        except (OSError, URLError, RuntimeError) as caught:
            error = caught
            if attempts < args.attempts and (deadline is None or time.monotonic() < deadline):
                sleep_for = args.interval_seconds
                if deadline is not None:
                    sleep_for = min(sleep_for, max(0, deadline - time.monotonic()))
                time.sleep(sleep_for)
    if error is not None:
        print(f"FAIL backend release preflight: {error}", file=sys.stderr)
        return 1
    print(f"PASS backend readiness, API revision {api_revision}, registration disabled")
    try:
        backend_policy_check(args.api_origin, args.web_origin)
    except (OSError, URLError, RuntimeError) as error:
        print(f"FAIL backend registration policy: {error}", file=sys.stderr)
        return 1
    if args.stage == "full":
        try:
            full_check(args.web_origin, args.api_origin, args.expected_revision, api_revision, args.request_timeout_seconds)
        except (OSError, URLError, RuntimeError) as error:
            print(f"FAIL frontend release smoke: {error}", file=sys.stderr)
            return 1
        print("PASS frontend routes, same-origin API proxy, security headers, cache controls, registration rejection")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
