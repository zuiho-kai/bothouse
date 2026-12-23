"""Unit tests for backtest_search.py externalized question loading."""
import importlib.util
import io
import json
import os
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path

SCRIPT_PATH = Path(__file__).resolve().with_name("backtest_search.py")


def load_mod():
    spec = importlib.util.spec_from_file_location("backtest_search", SCRIPT_PATH)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class BacktestSearchTests(unittest.TestCase):
    def setUp(self):
        self.mod = load_mod()
        self.td = tempfile.TemporaryDirectory()
        self.root = Path(self.td.name)
        self.fake_search = self.root / "fake_search.py"
        self.fake_search.write_text(
            "import sys\n"
            "q = sys.argv[-1]\n"
            "if 'deploy' in q:\n"
            "    print('ops/deploy.md:10  deploy guide')\n"
            "    print('misc/other.md:1  other')\n"
            "else:\n"
            "    print('misc/unrelated.md:1  unrelated')\n"
            "print('──')\n"
            "print('body snippet')\n",
            encoding="utf-8",
        )

    def tearDown(self):
        self.td.cleanup()

    def test_no_embedded_questions_and_missing_path_fails(self):
        self.assertFalse(hasattr(self.mod, "QUESTIONS"))
        old_env = os.environ.pop("WIKI_BACKTEST_QUESTIONS", None)
        err = io.StringIO()
        try:
            with redirect_stderr(err):
                rc = self.mod.main(["--search", str(self.fake_search), "--root", str(self.root)])
        finally:
            if old_env is not None:
                os.environ["WIKI_BACKTEST_QUESTIONS"] = old_env
        self.assertEqual(rc, 2)
        self.assertIn("--questions", err.getvalue())

    def test_loads_object_and_pair_formats_and_scores(self):
        qfile = self.root / "questions.json"
        qfile.write_text(
            json.dumps(
                [
                    {"question": "how to deploy", "expected": ["ops/deploy.md"]},
                    ["unknown topic", ["docs/missing.md"]],
                ],
                ensure_ascii=False,
            ),
            encoding="utf-8",
        )
        out = io.StringIO()
        with redirect_stdout(out):
            rc = self.mod.main(
                ["--search", str(self.fake_search), "--root", str(self.root), "--questions", str(qfile)]
            )
        self.assertEqual(rc, 0)
        text = out.getvalue()
        self.assertIn("HIT  rank=1", text)
        self.assertIn("miss rank=-", text)
        self.assertIn("top5 hits 1/2", text)

    def test_env_var_provides_questions_file(self):
        qfile = self.root / "env_questions.json"
        qfile.write_text(json.dumps([{"question": "deploy flow", "expected": ["ops/deploy.md"]}]), encoding="utf-8")
        old_env = os.environ.get("WIKI_BACKTEST_QUESTIONS")
        os.environ["WIKI_BACKTEST_QUESTIONS"] = str(qfile)
        out = io.StringIO()
        try:
            with redirect_stdout(out):
                rc = self.mod.main(["--search", str(self.fake_search), "--root", str(self.root)])
        finally:
            if old_env is None:
                os.environ.pop("WIKI_BACKTEST_QUESTIONS", None)
            else:
                os.environ["WIKI_BACKTEST_QUESTIONS"] = old_env
        self.assertEqual(rc, 0)
        self.assertIn("top5 hits 1/1", out.getvalue())

    def test_rejects_empty_or_invalid_questions_file(self):
        qfile = self.root / "empty.json"
        qfile.write_text("[]", encoding="utf-8")
        err = io.StringIO()
        with redirect_stderr(err):
            rc = self.mod.main(["--search", str(self.fake_search), "--root", str(self.root), "--questions", str(qfile)])
        self.assertEqual(rc, 2)


if __name__ == "__main__":
    unittest.main()
