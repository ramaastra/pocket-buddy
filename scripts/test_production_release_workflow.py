from pathlib import Path
import unittest


WORKFLOW = Path(__file__).parents[1] / ".github/workflows/deploy-production.yml"


class ProductionReleaseWorkflowTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.text = WORKFLOW.read_text()

    def test_workflow_is_inert_until_owner_enables_it_on_production_branch(self):
        self.assertIn("vars.ENABLE_PRODUCTION_DEPLOYMENT == 'true'", self.text)
        self.assertIn("github.ref == 'refs/heads/feat/production-deployment-readiness'", self.text)
        self.assertIn("feat/production-deployment-readiness", self.text)
        self.assertIn("workflow_dispatch:", self.text)

    def test_release_checks_precede_build_and_deploy_and_final_smoke_follows(self):
        preflight = self.text.index("Verify backend readiness and exact revision before frontend build")
        build = self.text.index("Build OpenNext Worker for the exact release")
        final_preflight = self.text.index("Recheck backend revision immediately before frontend deployment")
        deploy = self.text.index("- name: Deploy Worker")
        final_smoke = self.text.index("Verify deployed frontend, proxy, and release revision")
        self.assertLess(preflight, build)
        self.assertLess(build, final_preflight)
        self.assertLess(final_preflight, deploy)
        self.assertLess(deploy, final_smoke)
        self.assertIn("if: steps.release.outputs.deploy == 'true'", self.text[preflight:final_smoke])

    def test_second_backend_check_is_bounded_and_runs_before_deploy_credentials(self):
        second = self.text.index("Recheck backend revision immediately before frontend deployment")
        deploy = self.text.index("- name: Deploy Worker")
        step = self.text[second:deploy]
        self.assertIn("--stage backend", step)
        self.assertIn("--attempts 6 --interval-seconds 2", step)
        self.assertNotIn("CLOUDFLARE_API_TOKEN", step)

    def test_cloudflare_credentials_are_only_scoped_to_deploy_step(self):
        self.assertEqual(self.text.count("secrets.CLOUDFLARE_API_TOKEN"), 1)
        self.assertEqual(self.text.count("secrets.CLOUDFLARE_ACCOUNT_ID"), 1)
        deploy = self.text.index("- name: Deploy Worker")
        credentials = self.text.index("CLOUDFLARE_API_TOKEN:", deploy)
        next_step = self.text.find("\n      - name:", credentials)
        self.assertGreater(next_step, credentials)
        self.assertNotIn("CLOUDFLARE_API_TOKEN", self.text[:deploy])
        self.assertNotIn("CLOUDFLARE_API_TOKEN", self.text[next_step:])

    def test_no_render_deploy_trigger_or_production_database_secret_is_added(self):
        self.assertNotIn("RENDER_API_KEY", self.text)
        self.assertNotIn("DATABASE_URL", self.text)
        self.assertNotIn("deploy-hook", self.text.lower())

    def test_runbook_documents_non_default_dispatch_and_cross_provider_race(self):
        runbook = (WORKFLOW.parents[2] / "docs/operations.md").read_text()
        self.assertIn("default branch (`master`)", runbook)
        self.assertIn("cannot eliminate", runbook)
        self.assertIn("Re-run failed jobs", runbook)
        self.assertIn("Auto Sync", runbook)

    def test_render_blueprint_keeps_auto_deploy_disabled_by_default(self):
        blueprint = (WORKFLOW.parents[2] / "render.yaml").read_text()
        self.assertIn("autoDeployTrigger: off", blueprint)

    def test_first_release_documentation_matches_render_root_filter_and_owner_config(self):
        repository = WORKFLOW.parents[2]
        blueprint = (repository / "render.yaml").read_text()
        release_notes = (repository / "services/api/RELEASE_OPERATIONS.md").read_text()
        self.assertIn("rootDir: services/api", blueprint)
        self.assertIn("ENABLE_PRODUCTION_DEPLOYMENT=true", release_notes)
        self.assertIn("PUBLIC_REGISTRATION_ENABLED=false", release_notes)
        self.assertIn("Blueprint Auto Sync", release_notes)
        self.assertIn("root-directory\nfilter", release_notes)


if __name__ == "__main__":
    unittest.main()
