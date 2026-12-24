from __future__ import annotations

import json
import subprocess
import sys
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


REVISION = "a" * 40
API_REVISION = "c" * 40
SCRIPT = Path(__file__).with_name("production-smoke.py")


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def _respond(self, status: int, body: bytes, content_type: str = "application/json") -> None:
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Cache-Control", "private, no-store")
        self.send_header("X-Content-Type-Options", "nosniff")
        self.send_header("X-Frame-Options", "DENY")
        self.send_header("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
        self.end_headers()
        try:
            self.wfile.write(body)
        except (BrokenPipeError, ConnectionResetError):
            pass

    def do_GET(self):
        owner: SmokeServer = self.server.owner
        owner.paths.append((self.command, self.path))
        owner.user_agents.append(self.headers.get("User-Agent", ""))
        if owner.mode == "web-flaky-root" and owner.kind == "web" and self.path == "/":
            owner.root_hits += 1
            if owner.root_hits == 1:
                self.send_response(503)
                self.send_header("Server", "cloudflare")
                self.send_header("CF-Ray", "test-ray-transient")
                self.end_headers()
                return
        if owner.mode in {"web-stale-root", "web-always-stale-root"} and owner.kind == "web" and self.path == "/":
            owner.root_hits += 1
        if owner.mode == "web-cloudflare-403" and owner.kind == "web" and self.path == "/":
            self.send_response(403)
            self.send_header("Server", "cloudflare")
            self.send_header("CF-Ray", "test-ray-1010")
            self.send_header("CF-Error-Type", "1010")
            self.send_header("Content-Type", "text/plain")
            self.end_headers()
            self.wfile.write(b"error code: 1010")
            return
        if owner.mode == "web-slow-root" and owner.kind == "web" and self.path == "/":
            owner.root_hits += 1
            time.sleep(2)
        if self.path == "/api/health":
            self._respond(200, b'{"status":"ok"}')
        elif self.path == "/api/version":
            if owner.mode == "slow-api" and owner.kind == "api":
                owner.version_hits += 1
                if owner.version_hits <= 2:
                    self._respond(404, b'{"error":"not found"}')
                    return
                revision = API_REVISION
            elif owner.mode == "api-timeout" and owner.kind == "api":
                owner.version_hits += 1
                self._respond(404, b'{"error":"not found"}')
                return
            elif owner.mode == "api-wake" and owner.kind == "api":
                owner.version_hits += 1
                if owner.version_hits <= 2:
                    self._respond(503, b'{"error":"starting"}')
                    return
                revision = API_REVISION
            else:
                revision = "b" * 40 if owner.mode == "api-mismatch" and owner.kind == "api" else API_REVISION
            if owner.mode == "proxy-mismatch" and owner.kind == "web" and self.path.startswith("/api/"):
                revision = "b" * 40
            self._respond(200, json.dumps({"revision": revision}).encode())
        elif self.path == "/api/auth/config":
            enabled = owner.mode == "registration-enabled"
            self._respond(200, json.dumps({"publicRegistrationEnabled": enabled}).encode())
        elif self.path == "/" and owner.kind == "web":
            stale = owner.mode == "web-always-stale-root" or (owner.mode == "web-stale-root" and owner.root_hits == 1)
            release = "b" * 40 if stale else REVISION
            self._respond(200, f'<html><head><meta name="pocket-buddy-release" content="{release}"></head></html>'.encode(), "text/html")
        elif owner.kind == "web" and self.path.startswith("/api/"):
            owner.proxy_hits += 1
            self._respond(404, b'{"error":"not found"}')
        elif owner.kind == "web":
            self._respond(200, b"<html></html>", "text/html")
        else:
            self._respond(404, b"{}")

    def do_POST(self):
        owner: SmokeServer = self.server.owner
        owner.paths.append((self.command, self.path))
        owner.registration_posts += 1
        status = 500 if owner.mode == "registration-error" else 403
        self._respond(status, b'{"error":"New account registration is temporarily unavailable"}')


class SmokeServer(ThreadingHTTPServer):
    def __init__(self, kind: str, mode: str = "healthy"):
        super().__init__(("127.0.0.1", 0), Handler)
        self.owner = self
        self.kind = kind
        self.mode = mode
        self.paths: list[tuple[str, str]] = []
        self.proxy_hits = 0
        self.registration_posts = 0
        self.version_hits = 0
        self.root_hits = 0
        self.user_agents: list[str] = []
        self.thread = threading.Thread(target=self.serve_forever, daemon=True)
        self.thread.start()

    @property
    def origin(self) -> str:
        return f"http://127.0.0.1:{self.server_port}"

    def close(self):
        self.shutdown()
        self.server_close()
        self.thread.join(timeout=2)


class ProductionSmokeTests(unittest.TestCase):
    def setUp(self):
        self.api = SmokeServer("api")
        self.web = SmokeServer("web")

    def tearDown(self):
        self.api.close()
        self.web.close()

    def run_smoke(self, api_origin: str | None = None, web_origin: str | None = None, stage: str = "full"):
        return self.run_smoke_revisions(api_origin, web_origin, stage, REVISION, API_REVISION)

    def run_smoke_revisions(self, api_origin=None, web_origin=None, stage="full", release_revision=REVISION, api_revision=API_REVISION, attempts=1, timeout_seconds=None, interval_seconds=0, frontend_attempts=3):
        timeout_args = [] if timeout_seconds is None else ["--timeout-seconds", str(timeout_seconds)]
        return subprocess.run(
            [sys.executable, str(SCRIPT), "--api-origin", api_origin or self.api.origin,
             "--web-origin", web_origin or self.web.origin, "--expected-revision", release_revision,
             "--expected-api-revision", api_revision,
             "--stage", stage, "--attempts", str(attempts), "--interval-seconds", str(interval_seconds),
             "--frontend-attempts", str(frontend_attempts), "--frontend-interval-seconds", "0", *timeout_args],
            text=True, capture_output=True, check=False,
        )

    def test_happy_path_checks_backend_and_same_origin_frontend(self):
        result = self.run_smoke()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.api.registration_posts, 1)
        self.assertEqual(self.web.registration_posts, 1)
        self.assertTrue(any(path == "/api/version" for _, path in self.web.paths))
        self.assertEqual(self.api.paths[0], ("GET", "/api/version"))
        self.assertEqual(self.api.paths[1], ("GET", "/api/health"))

    def test_frontend_revision_can_advance_without_an_api_deploy(self):
        result = self.run_smoke_revisions(release_revision=REVISION, api_revision=API_REVISION)
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_slow_backend_revision_becomes_ready_with_bounded_retries(self):
        delayed = SmokeServer("api", "slow-api")
        try:
            result = self.run_smoke_revisions(api_origin=delayed.origin, stage="backend", api_revision=API_REVISION, attempts=3)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(delayed.version_hits, 3)
        finally:
            delayed.close()

    def test_revision_stage_distinguishes_stale_or_missing_api_from_network_failure(self):
        old = SmokeServer("api", "api-mismatch")
        try:
            result = self.run_smoke_revisions(api_origin=old.origin, stage="revision", api_revision=API_REVISION)
            self.assertEqual(result.returncode, 2, result.stderr)
            self.assertEqual(old.paths, [("GET", "/api/version")])
        finally:
            old.close()
        missing = SmokeServer("api", "api-timeout")
        try:
            result = self.run_smoke_revisions(api_origin=missing.origin, stage="revision", api_revision=API_REVISION)
            self.assertEqual(result.returncode, 2, result.stderr)
            self.assertEqual(missing.paths, [("GET", "/api/version")])
        finally:
            missing.close()

    def test_revision_probe_retries_temporary_cold_start_errors(self):
        waking = SmokeServer("api", "api-wake")
        try:
            result = self.run_smoke_revisions(
                api_origin=waking.origin, stage="revision", api_revision=API_REVISION,
                attempts=3, interval_seconds=0,
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(waking.version_hits, 3)
        finally:
            waking.close()

    def test_backend_wait_stops_at_its_deadline_when_revision_never_appears(self):
        unavailable = SmokeServer("api", "api-timeout")
        try:
            result = self.run_smoke_revisions(
                api_origin=unavailable.origin, stage="backend", attempts=60,
                timeout_seconds=1, interval_seconds=0.05,
            )
            self.assertNotEqual(result.returncode, 0)
            self.assertGreater(unavailable.version_hits, 1)
            self.assertEqual(unavailable.registration_posts, 0)
        finally:
            unavailable.close()

    def test_wrong_backend_revision_blocks_frontend_checks(self):
        mismatched = SmokeServer("api", "api-mismatch")
        try:
            result = self.run_smoke_revisions(api_origin=mismatched.origin, api_revision=API_REVISION)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(self.web.paths, [])
            self.assertEqual(mismatched.registration_posts, 0)
            self.assertEqual(mismatched.paths, [("GET", "/api/version")])
        finally:
            mismatched.close()

    def test_wrong_proxied_revision_fails_after_backend_preflight(self):
        mismatched = SmokeServer("web", "proxy-mismatch")
        try:
            result = self.run_smoke(web_origin=mismatched.origin)
            self.assertNotEqual(result.returncode, 0)
        finally:
            mismatched.close()

    def test_registration_enabled_blocks_before_any_registration_post(self):
        enabled = SmokeServer("api", "registration-enabled")
        try:
            result = self.run_smoke(api_origin=enabled.origin)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(enabled.registration_posts, 0)
        finally:
            enabled.close()

    def test_registration_error_is_not_retried(self):
        failing = SmokeServer("api", "registration-error")
        try:
            result = self.run_smoke(api_origin=failing.origin)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(failing.registration_posts, 1)
            self.assertNotIn("PASS backend readiness", result.stdout)
        finally:
            failing.close()

    def test_backend_stage_does_not_require_or_contact_frontend(self):
        result = self.run_smoke(stage="backend")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.web.paths, [])

    def test_smoke_requests_use_a_descriptive_application_user_agent(self):
        result = self.run_smoke()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(self.web.user_agents)
        self.assertTrue(all(agent.startswith("PocketBuddy-ReleaseSmoke/") for agent in self.web.user_agents))
        self.assertTrue(all(agent.startswith("PocketBuddy-ReleaseSmoke/") for agent in self.api.user_agents))

    def test_transient_frontend_503_is_retried_with_a_bounded_get(self):
        warming = SmokeServer("web", "web-flaky-root")
        try:
            result = self.run_smoke(web_origin=warming.origin)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(warming.root_hits, 2)
            self.assertIn("status=503", result.stderr)
            self.assertIn("cf-ray=test-ray-transient", result.stderr)
        finally:
            warming.close()

    def test_stale_frontend_revision_is_retried_until_exact_release_is_served(self):
        warming = SmokeServer("web", "web-stale-root")
        try:
            result = self.run_smoke_revisions(web_origin=warming.origin, frontend_attempts=3)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertGreaterEqual(warming.root_hits, 2)
        finally:
            warming.close()

    def test_persistently_stale_frontend_revision_still_fails_closed(self):
        stale = SmokeServer("web", "web-always-stale-root")
        try:
            result = self.run_smoke_revisions(web_origin=stale.origin, frontend_attempts=2)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("frontend HTML does not identify the expected release revision", result.stderr)
            self.assertEqual(stale.root_hits, 2)
        finally:
            stale.close()

    def test_cloudflare_403_is_diagnosed_and_never_retried_or_accepted(self):
        blocked = SmokeServer("web", "web-cloudflare-403")
        try:
            result = self.run_smoke_revisions(web_origin=blocked.origin, frontend_attempts=5)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(blocked.root_hits, 0)
            self.assertEqual(blocked.paths.count(("GET", "/")), 1)
            self.assertIn("frontend root returned HTTP 403", result.stderr)
            self.assertIn("classification=cloudflare_error_1010", result.stderr)
            self.assertIn("cf-ray=test-ray-1010", result.stderr)
            self.assertNotIn("error code: 1010", result.stderr)
        finally:
            blocked.close()

    def test_frontend_timeout_bounds_transient_retries(self):
        delayed = SmokeServer("web", "web-slow-root")
        try:
            result = subprocess.run(
                [sys.executable, str(SCRIPT), "--api-origin", self.api.origin,
                 "--web-origin", delayed.origin, "--expected-revision", REVISION,
                 "--expected-api-revision", API_REVISION, "--stage", "full",
                 "--attempts", "1", "--interval-seconds", "0", "--frontend-timeout-seconds", "1",
                 "--frontend-attempts", "5", "--frontend-interval-seconds", "0"],
                text=True, capture_output=True, check=False,
            )
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("transport_TimeoutError", result.stderr)
            self.assertEqual(delayed.root_hits, 1)
        finally:
            delayed.close()


if __name__ == "__main__":
    unittest.main()
