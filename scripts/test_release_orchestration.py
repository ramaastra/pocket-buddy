from __future__ import annotations

import subprocess
import tempfile
import unittest
from pathlib import Path

from release_orchestration import (
    active_release_branch,
    expected_api_revision,
    release_plan,
    release_sha_from_event,
    required_checks_state,
)


SHA_A = "a" * 40
SHA_B = "b" * 40
SHA_C = "c" * 40
BRANCH = "master"
REPOSITORY = "ramaastra/pocket-buddy"


class ReleaseOrchestrationTests(unittest.TestCase):
    def push_event(self, **overrides):
        event = {"ref": f"refs/heads/{BRANCH}", "after": SHA_A, "repository": {"full_name": REPOSITORY}}
        event.update(overrides)
        return event

    def passing_checks(self):
        return [
            {"id": 1, "name": "Quality gates", "status": "completed", "conclusion": "success"},
            {"id": 2, "name": "Secret scan", "status": "completed", "conclusion": "success"},
        ]

    def test_release_event_requires_protected_branch_push_from_this_repo(self):
        self.assertEqual(release_sha_from_event(self.push_event(), "push", REPOSITORY, BRANCH), SHA_A)
        with self.assertRaisesRegex(ValueError, "protected production branch"):
            release_sha_from_event(self.push_event(ref="refs/heads/feature/untrusted"), "push", REPOSITORY, BRANCH)
        with self.assertRaisesRegex(ValueError, "this repository"):
            release_sha_from_event(self.push_event(repository={"full_name": "fork/pocket-buddy"}), "push", REPOSITORY, BRANCH)
        with self.assertRaisesRegex(ValueError, "unsupported"):
            release_sha_from_event(self.push_event(), "workflow_run", REPOSITORY, BRANCH)

    def test_production_authorization_requires_explicit_master_value(self):
        self.assertEqual(active_release_branch("master"), "master")
        for configured in (None, "", "feat/production-deployment-readiness", "feature/untrusted"):
            with self.subTest(configured=configured), self.assertRaisesRegex(ValueError, "set to master"):
                active_release_branch(configured)
        self.assertEqual(
            release_sha_from_event(self.push_event(), "push", REPOSITORY, BRANCH, SHA_A), SHA_A
        )
        with self.assertRaisesRegex(ValueError, "match"):
            release_sha_from_event(self.push_event(), "push", REPOSITORY, BRANCH, SHA_B)

    def test_manual_dispatch_requires_the_selected_protected_branch_and_exact_sha(self):
        event = {"ref": "master", "repository": {"full_name": REPOSITORY}}
        self.assertEqual(release_sha_from_event(event, "workflow_dispatch", REPOSITORY, "master", SHA_A), SHA_A)
        with self.assertRaisesRegex(ValueError, "protected production branch"):
            release_sha_from_event({**event, "ref": "feat/production-deployment-readiness"}, "workflow_dispatch", REPOSITORY, "master", SHA_A)
        with self.assertRaisesRegex(ValueError, "full lowercase"):
            release_sha_from_event(event, "workflow_dispatch", REPOSITORY, "master", "bad")

    def test_successful_release_plan_requires_successful_gate_results(self):
        sha = release_sha_from_event(self.push_event(), "push", REPOSITORY, BRANCH)
        state, _ = required_checks_state(self.passing_checks())
        self.assertEqual(state, "pass")
        self.assertTrue(release_plan(sha, sha, SHA_C)["deploy"])

    def test_failed_or_missing_ci_checks_block_release(self):
        self.assertEqual(required_checks_state(self.passing_checks())[0], "pass")
        state, _ = required_checks_state(self.passing_checks()[:1])
        self.assertEqual(state, "pending")
        failed = self.passing_checks()
        failed[0] = {"id": 1, "name": "Quality gates", "status": "completed", "conclusion": "failure"}
        self.assertEqual(required_checks_state(failed)[0], "fail")

    def test_newer_rerun_check_supersedes_old_failed_attempt(self):
        checks = self.passing_checks() + [
            {"id": 3, "name": "Quality gates", "status": "completed", "conclusion": "failure", "completed_at": "2026-01-01T00:00:00Z"},
            {"id": 4, "name": "Quality gates", "status": "completed", "conclusion": "success", "completed_at": "2026-01-02T00:00:00Z"},
        ]
        self.assertEqual(required_checks_state(checks)[0], "pass")

    def test_stale_release_is_skipped_and_current_release_is_eligible(self):
        self.assertFalse(release_plan(SHA_A, SHA_B, SHA_A)["deploy"])
        self.assertTrue(release_plan(SHA_A, SHA_A, SHA_A)["deploy"])

    def test_frontend_only_release_keeps_previous_api_revision(self):
        with tempfile.TemporaryDirectory() as directory:
            repo = Path(directory)
            subprocess.run(["git", "init", "-q", str(repo)], check=True)
            subprocess.run(["git", "-C", str(repo), "config", "user.email", "ci@example.test"], check=True)
            subprocess.run(["git", "-C", str(repo), "config", "user.name", "CI test"], check=True)
            (repo / "services/api").mkdir(parents=True)
            (repo / "services/api/server.go").write_text("api v1")
            subprocess.run(["git", "-C", str(repo), "add", "."], check=True)
            subprocess.run(["git", "-C", str(repo), "commit", "-qm", "API release"], check=True)
            api_commit = subprocess.check_output(["git", "-C", str(repo), "rev-parse", "HEAD"], text=True).strip()
            (repo / "apps/web").mkdir(parents=True)
            (repo / "apps/web/page.tsx").write_text("frontend v2")
            subprocess.run(["git", "-C", str(repo), "add", "."], check=True)
            subprocess.run(["git", "-C", str(repo), "commit", "-qm", "frontend only"], check=True)
            release_commit = subprocess.check_output(["git", "-C", str(repo), "rev-parse", "HEAD"], text=True).strip()
            self.assertEqual(expected_api_revision(repo, release_commit), api_commit)
            self.assertEqual(release_plan(release_commit, release_commit, api_commit)["api_revision"], api_commit)


if __name__ == "__main__":
    unittest.main()
