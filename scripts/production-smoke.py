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


def request(url: str, method: str = "GET", body: bytes | None = None, headers: dict[str, str] | None = None):
    req = Request(url, data=body, method=method, headers=headers or {})
    try:
        response = urlopen(req, timeout=12)
    except HTTPError as error:
        response = error
    with response:
        return response.status, {key.lower(): value for key, value in response.headers.items()}, response.read(2_000_000)


def require(condition: bool, message: str) -> None:
    if not condition:
        raise RuntimeError(message)


def get_json(url: str):
    status, headers, body = request(url)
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


def backend_ready_check(api_origin: str, revision: str) -> None:
    status, headers, _ = request(f"{api_origin}/api/health")
    require(status == 200, f"backend readiness returned HTTP {status}")
    require_security_headers(headers, "backend readiness", api_origin.startswith("https://"))
    version, version_headers = get_json(f"{api_origin}/api/version")
    require_security_headers(version_headers, "backend version", api_origin.startswith("https://"))
    require(version.get("revision") == revision, "backend is not running the expected release revision")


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


def full_check(web_origin: str, api_origin: str, revision: str) -> None:
    https = web_origin.startswith("https://")
    status, headers, html = request(f"{web_origin}/")
    require(status == 200, f"frontend root returned HTTP {status}")
    require_security_headers(headers, "frontend root", https)
    meta = re.search(rb'<meta\s+name="pocket-buddy-release"\s+content="([0-9a-f]{40})"', html)
    require(meta is not None and meta.group(1).decode() == revision, "frontend HTML does not identify the expected release revision")
    for path in ("/sign-in", "/sign-up", "/forgot-password", "/transactions", "/budgets", "/categories", "/recurring"):
        route_status, route_headers, _ = request(f"{web_origin}{path}")
        require(route_status == 200, f"frontend route {path} returned HTTP {route_status}")
        require_security_headers(route_headers, f"frontend route {path}", https)

    health, proxy_headers = get_json(f"{web_origin}/api/health")
    require_security_headers(proxy_headers, "same-origin health proxy", https)
    require(health.get("status") == "ok", "same-origin API health proxy did not return ready")
    version, proxy_headers = get_json(f"{web_origin}/api/version")
    require_security_headers(proxy_headers, "same-origin version proxy", https)
    require(version.get("revision") == revision, "same-origin API proxy returned a different backend revision")
    registration_check(web_origin, "same-origin API", https, web_origin)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--web-origin", required=True)
    parser.add_argument("--api-origin", required=True)
    parser.add_argument("--expected-revision", required=True)
    parser.add_argument("--stage", choices=("backend", "full"), default="full")
    parser.add_argument("--attempts", type=int, default=30)
    parser.add_argument("--interval-seconds", type=float, default=5)
    args = parser.parse_args(argv)
    if not re.fullmatch(r"[0-9a-f]{40}", args.expected_revision):
        parser.error("--expected-revision must be a full lowercase Git SHA")
    if not 1 <= args.attempts <= 60 or not 0 <= args.interval_seconds <= 30:
        parser.error("retry bounds are invalid")
    for origin in (args.web_origin, args.api_origin):
        if not re.fullmatch(r"https?://[^/]+", origin):
            parser.error("origins must be scheme and host only")
    error = None
    for attempt in range(args.attempts):
        try:
            backend_ready_check(args.api_origin, args.expected_revision)
            error = None
            break
        except (OSError, URLError, RuntimeError) as caught:
            error = caught
            if attempt + 1 < args.attempts:
                time.sleep(args.interval_seconds)
    if error is not None:
        print(f"FAIL backend release preflight: {error}", file=sys.stderr)
        return 1
    print(f"PASS backend readiness, revision {args.expected_revision}, registration disabled")
    try:
        backend_policy_check(args.api_origin, args.web_origin)
    except (OSError, URLError, RuntimeError) as error:
        print(f"FAIL backend registration policy: {error}", file=sys.stderr)
        return 1
    if args.stage == "full":
        try:
            full_check(args.web_origin, args.api_origin, args.expected_revision)
        except (OSError, URLError, RuntimeError) as error:
            print(f"FAIL frontend release smoke: {error}", file=sys.stderr)
            return 1
        print("PASS frontend routes, same-origin API proxy, security headers, cache controls, registration rejection")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
