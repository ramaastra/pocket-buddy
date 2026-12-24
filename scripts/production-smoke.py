#!/usr/bin/env python3
"""Read-only (apart from disabled-registration probes) release smoke checks."""

from __future__ import annotations

import argparse
import json
import re
import sys
import time
from urllib.parse import urlsplit
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen

USER_AGENT = "PocketBuddy-ReleaseSmoke/1.0 (+https://github.com/ramaastra/pocket-buddy)"
TRANSIENT_FRONTEND_STATUSES = {404, 502, 503, 504}
DIAGNOSTIC_HEADERS = ("server", "cf-ray", "cf-error-type", "cf-mitigated", "cf-cache-status", "retry-after")


def request(
    url: str,
    method: str = "GET",
    body: bytes | None = None,
    headers: dict[str, str] | None = None,
    timeout: float = 12,
    expected_statuses: set[int] | None = None,
):
    request_headers = {"User-Agent": USER_AGENT, **(headers or {})}
    req = Request(url, data=body, method=method, headers=request_headers)
    parts = urlsplit(url)
    safe_target = f"{parts.hostname or 'unknown'}{parts.path or '/'}"
    try:
        try:
            response = urlopen(req, timeout=timeout)
        except HTTPError as error:
            response = error
    except (OSError, URLError, TimeoutError) as error:
        print(
            f"HTTP request failure: method={method} target={safe_target} classification=transport_{type(error).__name__}",
            file=sys.stderr,
        )
        raise
    with response:
        status = response.status
        response_headers = {key.lower(): value for key, value in response.headers.items()}
        response_body = response.read(2_000_000)
    if status >= 400 and status not in (expected_statuses or set()):
        classification = f"http_{status}"
        cloudflare_code = re.search(rb"error code:\s*(\d{4})", response_body[:4096], re.IGNORECASE)
        if response_headers.get("server", "").lower() == "cloudflare" and cloudflare_code:
            classification = f"cloudflare_error_{cloudflare_code.group(1).decode()}"
        details = " ".join(
            f"{name}={re.sub(r'[^A-Za-z0-9._:/ -]', '?', response_headers[name])[:120]}"
            for name in DIAGNOSTIC_HEADERS
            if name in response_headers
        )
        print(
            f"HTTP request failure: method={method} target={safe_target} status={status} classification={classification}"
            + (f" {details}" if details else ""),
            file=sys.stderr,
        )
    return status, response_headers, response_body


def frontend_get(
    url: str,
    request_timeout: float,
    deadline: float,
    attempts: int,
    interval_seconds: float,
    expected_release_revision: str | None = None,
):
    """Retry bounded, read-only frontend GETs until the expected release is served."""
    for attempt in range(attempts):
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise RuntimeError("frontend smoke deadline expired")
        try:
            status, headers, body = request(url, timeout=min(request_timeout, remaining))
        except (OSError, URLError, TimeoutError):
            if attempt + 1 >= attempts or time.monotonic() >= deadline:
                raise
        else:
            if status not in TRANSIENT_FRONTEND_STATUSES:
                if status != 200 or expected_release_revision is None:
                    return status, headers, body
                meta = re.search(rb'<meta\s+name="pocket-buddy-release"\s+content="([0-9a-f]{40})"', body)
                if meta is not None and meta.group(1).decode() == expected_release_revision:
                    return status, headers, body
            if attempt + 1 >= attempts or time.monotonic() >= deadline:
                return status, headers, body
        sleep_for = min(interval_seconds, max(0, deadline - time.monotonic()))
        if time.monotonic() >= deadline:
            break
        if sleep_for > 0:
            time.sleep(sleep_for)
    raise RuntimeError("frontend smoke deadline expired")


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


def backend_ready_check(api_origin: str, revision: str, request_timeout: float, deadline: float | None = None) -> None:
    # Check the revision before health so an old backend does not wake the
    # database while Render is still building the intended API revision.
    if deadline is not None and time.monotonic() >= deadline:
        raise RuntimeError("backend readiness deadline expired")
    per_request_timeout = min(request_timeout, deadline - time.monotonic()) if deadline is not None else request_timeout
    version, version_headers = get_json(f"{api_origin}/api/version", per_request_timeout)
    require_security_headers(version_headers, "backend version", api_origin.startswith("https://"))
    require(version.get("revision") == revision, "backend is not running the expected release revision")
    if deadline is not None and time.monotonic() >= deadline:
        raise RuntimeError("backend readiness deadline expired")
    per_request_timeout = min(request_timeout, deadline - time.monotonic()) if deadline is not None else request_timeout
    status, headers, _ = request(f"{api_origin}/api/health", timeout=per_request_timeout)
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


def registration_check(origin: str, label: str, https: bool, web_origin: str, request_timeout: float) -> None:
    config, config_headers = get_json(f"{origin}/api/auth/config", request_timeout)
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
        timeout=request_timeout,
        expected_statuses={403},
    )
    require(status == 403, f"{label} registration probe returned HTTP {status}, expected 403")
    require_security_headers(headers, f"{label} registration rejection", https)


def backend_policy_check(api_origin: str, web_origin: str, request_timeout: float) -> None:
    registration_check(api_origin, "direct backend", api_origin.startswith("https://"), web_origin, request_timeout)


def full_check(
    web_origin: str,
    api_origin: str,
    release_revision: str,
    api_revision: str,
    request_timeout: float,
    frontend_timeout: float,
    frontend_attempts: int,
    frontend_interval: float,
) -> None:
    https = web_origin.startswith("https://")
    deadline = time.monotonic() + frontend_timeout
    status, headers, html = frontend_get(
        f"{web_origin}/", request_timeout, deadline, frontend_attempts, frontend_interval,
        expected_release_revision=release_revision,
    )
    require(status == 200, f"frontend root returned HTTP {status}")
    require_security_headers(headers, "frontend root", https)
    meta = re.search(rb'<meta\s+name="pocket-buddy-release"\s+content="([0-9a-f]{40})"', html)
    require(meta is not None and meta.group(1).decode() == release_revision, "frontend HTML does not identify the expected release revision")
    for path in ("/sign-in", "/sign-up", "/forgot-password", "/transactions", "/budgets", "/categories", "/recurring"):
        route_status, route_headers, _ = frontend_get(
            f"{web_origin}{path}", request_timeout, deadline, frontend_attempts, frontend_interval
        )
        require(route_status == 200, f"frontend route {path} returned HTTP {route_status}")
        require_security_headers(route_headers, f"frontend route {path}", https)

    version_status, proxy_headers, version_body = frontend_get(
        f"{web_origin}/api/version", request_timeout, deadline, frontend_attempts, frontend_interval
    )
    require(version_status == 200, f"GET {web_origin}/api/version returned HTTP {version_status}")
    try:
        version = json.loads(version_body)
    except (UnicodeDecodeError, json.JSONDecodeError) as error:
        raise RuntimeError("same-origin version proxy returned invalid JSON") from error
    require_security_headers(proxy_headers, "same-origin version proxy", https)
    require(version.get("revision") == api_revision, "same-origin API proxy returned a different backend revision")
    health_status, proxy_headers, health_body = frontend_get(
        f"{web_origin}/api/health", request_timeout, deadline, frontend_attempts, frontend_interval
    )
    require(health_status == 200, f"GET {web_origin}/api/health returned HTTP {health_status}")
    try:
        health = json.loads(health_body)
    except (UnicodeDecodeError, json.JSONDecodeError) as error:
        raise RuntimeError("same-origin health proxy returned invalid JSON") from error
    require_security_headers(proxy_headers, "same-origin health proxy", https)
    require(health.get("status") == "ok", "same-origin API health proxy did not return ready")
    registration_check(web_origin, "same-origin API", https, web_origin, request_timeout)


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
    parser.add_argument("--frontend-timeout-seconds", type=float, default=45)
    parser.add_argument("--frontend-attempts", type=int, default=3)
    parser.add_argument("--frontend-interval-seconds", type=float, default=2)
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
    if not 1 <= args.frontend_timeout_seconds <= 180 or not 1 <= args.frontend_attempts <= 60:
        parser.error("frontend retry bounds are invalid")
    if not 0 <= args.frontend_interval_seconds <= 10:
        parser.error("--frontend-interval-seconds must be between 0 and 10")
    for origin in (args.web_origin, args.api_origin):
        if not re.fullmatch(r"https?://[^/]+", origin):
            parser.error("origins must be scheme and host only")
    if args.stage == "revision":
        revision_deadline = time.monotonic() + args.timeout_seconds if args.timeout_seconds is not None else None
        for attempt in range(args.attempts):
            if revision_deadline is not None and time.monotonic() >= revision_deadline:
                print("FAIL API revision check exceeded its deadline", file=sys.stderr)
                return 1
            try:
                revision_timeout = min(
                    args.request_timeout_seconds,
                    max(0.001, revision_deadline - time.monotonic()) if revision_deadline is not None else args.request_timeout_seconds,
                )
                result = revision_check(args.api_origin, api_revision, revision_timeout)
            except RuntimeError as error:
                print(f"FAIL API revision check: {error}", file=sys.stderr)
                return 1
            if result != 1 or attempt + 1 == args.attempts:
                return result
            sleep_for = args.interval_seconds
            if revision_deadline is not None:
                sleep_for = min(sleep_for, max(0, revision_deadline - time.monotonic()))
            time.sleep(sleep_for)
    error = None
    deadline = time.monotonic() + args.timeout_seconds if args.timeout_seconds is not None else None
    attempts = 0
    while attempts < args.attempts and (deadline is None or time.monotonic() < deadline):
        attempts += 1
        try:
            backend_ready_check(args.api_origin, api_revision, args.request_timeout_seconds, deadline)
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
    try:
        backend_policy_check(args.api_origin, args.web_origin, args.request_timeout_seconds)
    except (OSError, URLError, RuntimeError) as error:
        print(f"FAIL backend registration policy: {error}", file=sys.stderr)
        return 1
    print(f"PASS backend readiness and registration policy, API revision {api_revision}")
    if args.stage == "full":
        try:
            full_check(
                args.web_origin,
                args.api_origin,
                args.expected_revision,
                api_revision,
                args.request_timeout_seconds,
                args.frontend_timeout_seconds,
                args.frontend_attempts,
                args.frontend_interval_seconds,
            )
        except (OSError, URLError, RuntimeError) as error:
            print(f"FAIL frontend release smoke: {error}", file=sys.stderr)
            return 1
        print("PASS frontend routes, same-origin API proxy, security headers, cache controls, registration rejection")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
