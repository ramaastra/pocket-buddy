from pathlib import Path
import unittest


ROOT = Path(__file__).parents[1]
WORKFLOW = ROOT / ".github/workflows/deploy-production.yml"


class ProductionReleaseWorkflowTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.text = WORKFLOW.read_text()
        cls.runbook = (ROOT / "docs/operations.md").read_text()

    def test_deployment_waits_for_required_ci_checks_without_render_check_cycle(self):
        self.assertIn("  push:", self.text)
        self.assertNotIn("workflow_run:", self.text)
        self.assertIn("  workflow_dispatch:", self.text)
        self.assertIn("vars.ENABLE_PRODUCTION_DEPLOYMENT == 'true'", self.text)
        self.assertIn("vars.ENABLE_RENDER_DEPLOY_HOOK == 'true'", self.text)
        self.assertIn("github.ref == 'refs/heads/master'", self.text)
        self.assertNotIn("feat/production-deployment-readiness", self.text)
        self.assertIn("checks: read", self.text)

    def test_master_requires_explicit_branch_authorization(self):
        self.assertIn("workflow_dispatch:", self.text)
        self.assertIn("Fail closed unless master is explicitly authorized", self.text)
        self.assertIn("PRODUCTION_RELEASE_BRANCH: ${{ vars.PRODUCTION_RELEASE_BRANCH }}", self.text)
        self.assertIn("PRODUCTION_RELEASE_BRANCH must be set to master", self.text)
        self.assertIn("any value other than `master` fails", self.runbook)

    def test_ci_push_trigger_and_deploy_workflow_are_master_only(self):
        ci = (ROOT / ".github/workflows/ci.yml").read_text()
        self.assertIn("  pull_request:", ci)
        self.assertIn("      - master", ci)
        self.assertNotIn("feat/production-deployment-readiness", ci)
        authorization = self.text.index("Fail closed unless master is explicitly authorized")
        checkout = self.text.index("Check out the exact protected release")
        render_secret = self.text.index("secrets.RENDER_DEPLOY_HOOK_URL")
        self.assertLess(authorization, checkout)
        self.assertLess(authorization, render_secret)

    def test_successful_ci_gates_precede_single_render_trigger_and_cloudflare(self):
        gates = self.text.index("Verify Quality gates and Secret scan")
        current = self.text.index("Recheck that this release is still the production branch tip")
        hook_decision = self.text.index("Check whether the expected API revision needs deployment")
        stale = self.text.index("Recheck branch tip before any Render trigger")
        hook = self.text.index("Trigger one exact-commit Render API deploy")
        backend = self.text.index("Wait for exact API revision and database readiness")
        build = self.text.index("Build OpenNext Worker for the exact frontend release")
        predeploy = self.text.index("Recheck branch tip and exact API revision immediately before deployment")
        worker = self.text.index("- name: Deploy Worker")
        final_smoke = self.text.index("Verify deployed frontend, proxy, and separate API revision")
        self.assertLess(gates, current)
        self.assertLess(current, hook_decision)
        self.assertLess(hook_decision, stale)
        self.assertLess(stale, hook)
        self.assertLess(hook, backend)
        self.assertLess(backend, build)
        self.assertLess(build, predeploy)
        self.assertLess(predeploy, worker)
        self.assertLess(worker, final_smoke)
        self.assertEqual(self.text.count("Trigger one exact-commit Render API deploy"), 1)

    def test_backend_and_frontend_revisions_are_separate_and_frontend_only_is_supported(self):
        self.assertIn("--expected-api-revision", self.text)
        self.assertIn("release_orchestration.py plan", self.text)
        self.assertIn('"log"', (ROOT / "scripts/release_orchestration.py").read_text())
        self.assertIn("services/api", (ROOT / "scripts/release_orchestration.py").read_text())
        self.assertIn("NEXT_PUBLIC_RELEASE_REVISION", self.text)
        self.assertIn("Check whether the expected API revision needs deployment", self.text)

    def test_slow_backend_wait_is_bounded_and_backend_is_rechecked(self):
        self.assertIn("timeout-minutes: 45", self.text)
        self.assertIn("--attempts 60 --timeout-seconds 900", self.text)
        self.assertIn("--attempts 6 --interval-seconds 10 --request-timeout-seconds 8", self.text)
        self.assertIn("--timeout-seconds 120 --interval-seconds 5 --request-timeout-seconds 5", self.text)
        self.assertIn("check_branch_tip", self.text)

    def test_render_and_cloudflare_credentials_are_scoped_to_one_conditional_step_each(self):
        self.assertEqual(self.text.count("secrets.RENDER_DEPLOY_HOOK_URL"), 1)
        self.assertEqual(self.text.count("secrets.CLOUDFLARE_API_TOKEN"), 1)
        self.assertEqual(self.text.count("secrets.CLOUDFLARE_ACCOUNT_ID"), 1)
        self.assertIn("if: steps.api-deploy.outputs.required == 'true'", self.text)
        self.assertIn("if: steps.predeploy.outputs.deploy_frontend == 'true'", self.text)
        self.assertNotIn("RENDER_API_KEY", self.text)
        self.assertNotIn("DATABASE_URL", self.text)

    def test_failed_gates_or_api_or_build_cannot_reach_worker_upload(self):
        deploy = self.text[self.text.index("- name: Deploy Worker"):]
        self.assertNotIn("continue-on-error", self.text)
        self.assertNotIn("|| true", self.text)
        self.assertIn("steps.predeploy.outputs.deploy_frontend == 'true'", deploy)
        self.assertLess(deploy.index("- name: Deploy Worker"), deploy.index("- name: Verify deployed frontend"))

    def test_runbook_documents_hook_configuration_order_and_recovery(self):
        for phrase in ("Render deploy hook", "ENABLE_RENDER_DEPLOY_HOOK", "RENDER_DEPLOY_HOOK_URL", "frontend-only", "b78e1f8", "15 minutes"):
            self.assertIn(phrase, self.runbook)

    def test_blueprint_default_is_off_and_render_root_is_explicit(self):
        blueprint = (ROOT / "render.yaml").read_text()
        self.assertIn("autoDeployTrigger: off", blueprint)
        self.assertIn("rootDir: services/api", blueprint)


if __name__ == "__main__":
    unittest.main()
