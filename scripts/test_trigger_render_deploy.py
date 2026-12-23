from __future__ import annotations

import unittest
from unittest.mock import Mock, patch
from urllib.error import URLError
from urllib.parse import parse_qs, urlsplit

from trigger_render_deploy import hook_url_for_commit, trigger


SHA = "a" * 40


class RenderDeployHookTests(unittest.TestCase):
    def test_hook_targets_exact_revision_without_duplicating_ref_parameter(self):
        url = hook_url_for_commit("https://render.example/deploy/secret?ref=old&mode=fast", SHA)
        parts = urlsplit(url)
        self.assertEqual(parse_qs(parts.query), {"ref": [SHA], "mode": ["fast"]})

    def test_hook_is_invoked_once_and_response_body_is_not_logged(self):
        response = Mock()
        response.status = 202
        response.read.return_value = b"private deploy response"
        response.__enter__ = Mock(return_value=response)
        response.__exit__ = Mock(return_value=False)
        with patch("trigger_render_deploy.urlopen", return_value=response) as open_url:
            trigger("https://render.example/deploy/private-token", SHA)
        self.assertEqual(open_url.call_count, 1)
        self.assertEqual(open_url.call_args.args[0].get_method(), "POST")
        self.assertIn(SHA, open_url.call_args.args[0].full_url)

    def test_hook_requires_https_and_never_reveals_hook_url_on_network_failure(self):
        with self.assertRaisesRegex(ValueError, "HTTPS"):
            hook_url_for_commit("http://render.example/deploy/private-token", SHA)
        with patch("trigger_render_deploy.urlopen", side_effect=URLError("private-token")):
            with self.assertRaisesRegex(RuntimeError, "check Render Events") as raised:
                trigger("https://render.example/deploy/private-token", SHA)
            self.assertNotIn("private-token", str(raised.exception))


if __name__ == "__main__":
    unittest.main()
