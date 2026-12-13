# /// script
# requires-python = ">=3.11"
# dependencies = []
# ///
import io
import json
import os
import runpy
import sys
import unittest
from contextlib import redirect_stderr, redirect_stdout
from unittest import mock

from test_websearch_keenable import FakeResponse, ws


class Monid(unittest.TestCase):
    def setUp(self):
        requests = mock.Mock()
        self.post, self.get = requests.post, requests.get
        modules = mock.patch.dict(sys.modules, {"requests": requests})
        modules.start()
        self.addCleanup(modules.stop)
        env = mock.patch.dict(os.environ, {"MONID_API_KEY": "monid-test"}, clear=True)
        env.start()
        self.addCleanup(env.stop)

    def test_search_with_only_monid_key(self):
        self.post.return_value = FakeResponse(200, {"status": "COMPLETED", "output": {"results": [
            {"title": "Release", "url": "https://a.example/", "text": "line one\n\nline two", "rank": 1},
        ]}})
        self.assertEqual(ws.search("Python 发布", 15, "monid"), [
            {"title": "Release", "url": "https://a.example/", "snippet": "line one line two", "engine": "monid"},
        ])
        self.post.assert_called_once_with(
            "https://api.monid.ai/v1/run",
            json={"provider": "everyinfra", "endpoint": "/web/search",
                  "input": {"body": {"keyword": "Python 发布", "limit": 10}}},
            headers={"Authorization": "Bearer monid-test"},
            timeout=20,
        )
        self.get.assert_not_called()

    def test_default_uses_ddgs_with_or_without_key(self):
        for key in ("monid-test", ""):
            with self.subTest(key_present=bool(key)):
                if not key:
                    del os.environ["MONID_API_KEY"]

                def ddgs(q, n, px=None):
                    return [{"title": "Default", "url": "https://a.example/", "snippet": ""}]

                with mock.patch.object(ws, "ddgs", ddgs):
                    self.assertEqual(ws.search("query")[0]["engine"], "ddgs")
        self.post.assert_not_called()

    def test_provider_and_monid_errors_follow_search_error_handling(self):
        for status, payload, message in [
            (200, {"status": "COMPLETED", "providerResponse": {"httpStatus": 404,
                   "error": {"message": "no match"}}}, "EveryInfra HTTP 404"),
            (429, {"code": 429, "message": "rate limited"}, "monid HTTP 429"),
        ]:
            with self.subTest(status=status):
                self.post.return_value = FakeResponse(status, payload)
                err = io.StringIO()
                with redirect_stderr(err):
                    self.assertEqual(ws.search("q", 3, "monid"), [])
                self.assertIn(f"[websearch] monid: {message}", err.getvalue())

    def test_accepted_run_polls_with_authorization(self):
        self.post.return_value = FakeResponse(202, {"runId": "run-1"})
        self.get.side_effect = [
            FakeResponse(200, {"status": "RUNNING"}),
            FakeResponse(200, {"status": "COMPLETED", "output": [
                {"title": "T", "url": "https://a.example/", "text": "S"},
            ]}),
        ]
        with mock.patch("time.sleep"):
            self.assertEqual(ws.search("query", 3, "monid")[0]["snippet"], "S")
        self.assertEqual(self.get.call_args_list, [
            mock.call("https://api.monid.ai/v1/runs/run-1",
                      headers={"Authorization": "Bearer monid-test"}, timeout=mock.ANY),
        ] * 2)

    def test_terminal_run_failure(self):
        self.post.return_value = FakeResponse(202, {"runId": "run-1"})
        self.get.return_value = FakeResponse(200, {"status": "FAILED"})
        err = io.StringIO()
        with mock.patch("time.sleep"), redirect_stderr(err):
            self.assertEqual(ws.search("query", 3, "monid"), [])
        self.assertIn("monid run FAILED", err.getvalue())

    def test_cli_search(self):
        self.post.return_value = FakeResponse(200, {"output": [
            {"title": "T", "url": "https://a.example/", "text": "S"},
        ]})
        out = io.StringIO()
        with mock.patch.object(sys, "argv", [ws.__file__, "search", "query", "5", "monid"]), redirect_stdout(out):
            runpy.run_path(ws.__file__, run_name="__main__")
        self.assertEqual(json.loads(out.getvalue()), [
            {"title": "T", "url": "https://a.example/", "snippet": "S", "engine": "monid"},
        ])


if __name__ == "__main__":
    unittest.main()
