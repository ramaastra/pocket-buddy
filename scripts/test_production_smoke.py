from __future__ import annotations

import json
import subprocess
import sys
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


REVISION = "a" * 40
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
        self.wfile.write(body)

    def do_GET(self):
        owner: SmokeServer = self.server.owner
        owner.paths.append((self.command, self.path))
        if self.path == "/api/health":
            self._respond(200, b'{"status":"ok"}')
        elif self.path == "/api/version":
            revision = "b" * 40 if owner.mode == "api-mismatch" and owner.kind == "api" else REVISION
            if owner.mode == "proxy-mismatch" and owner.kind == "web" and self.path.startswith("/api/"):
                revision = "b" * 40
            self._respond(200, json.dumps({"revision": revision}).encode())
        elif self.path == "/api/auth/config":
            enabled = owner.mode == "registration-enabled"
            self._respond(200, json.dumps({"publicRegistrationEnabled": enabled}).encode())
        elif self.path == "/" and owner.kind == "web":
            self._respond(200, f'<html><head><meta name="pocket-buddy-release" content="{REVISION}"></head></html>'.encode(), "text/html")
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
        return subprocess.run(
            [sys.executable, str(SCRIPT), "--api-origin", api_origin or self.api.origin,
             "--web-origin", web_origin or self.web.origin, "--expected-revision", REVISION,
             "--stage", stage, "--attempts", "1", "--interval-seconds", "0"],
            text=True, capture_output=True, check=False,
        )

    def test_happy_path_checks_backend_and_same_origin_frontend(self):
        result = self.run_smoke()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.api.registration_posts, 1)
        self.assertEqual(self.web.registration_posts, 1)
        self.assertTrue(any(path == "/api/version" for _, path in self.web.paths))

    def test_wrong_backend_revision_blocks_frontend_checks(self):
        mismatched = SmokeServer("api", "api-mismatch")
        try:
            result = self.run_smoke(api_origin=mismatched.origin)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(self.web.paths, [])
            self.assertEqual(mismatched.registration_posts, 0)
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
        finally:
            failing.close()

    def test_backend_stage_does_not_require_or_contact_frontend(self):
        result = self.run_smoke(stage="backend")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.web.paths, [])


if __name__ == "__main__":
    unittest.main()
