"""The devin engine: a JSON reply passes the schema, an account-wide rate limit is waited out once or stops the
round uncounted, a reply off the schema is the model's failure. A stand-in script plays `devin -p`."""
import json
import os
from pathlib import Path
import stat
import sys
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(tempfile.mkdtemp(prefix="devin-engine-"))
os.environ.update(WIKI_DIR=str(ROOT), WIKI_BRIDGE_CONFIG=str(ROOT / "absent.toml"),
                  AGENT_SESSIONS_DIR=str(ROOT / "sessions"))
sys.path.insert(0, os.environ.get("WIKI_PROPOSAL_SOURCE", str(Path(__file__).resolve().parent)))
import ingest as I

SCHEMA = {"type": "object", "properties": {"facts": {"type": "array", "items": {"type": "string"}}}}
# source: #931 measurement 2026-11-21, the CLI's refusal verbatim
LIMIT = ("Error: Agent error: Reached request rate limit. Please switch to a different model or contact support. "
         "Your limit will reset in 3 seconds (at 06:15 UTC).: {\n  \"cognition.ai/errorKind\": \"unavailable\"\n}")


def fake(replies):
    """A devin stand-in that prints the next reply of `replies` per call and records its argv."""
    state = ROOT / f"state-{len(list(ROOT.glob('state-*')))}"
    state.mkdir()
    for n, (out, rc) in enumerate(replies):
        (state / f"{n}.out").write_text(out)
        (state / f"{n}.rc").write_text(str(rc))
    bin_ = state / "devin"
    bin_.write_text(f"""#!/bin/sh
n=$(ls {state}/*.argv 2>/dev/null | wc -l | tr -d ' ')
echo "$@" > {state}/$n.argv
cat prompt.txt > {state}/$n.prompt
cat {state}/$n.out
exit $(cat {state}/$n.rc)
""")
    bin_.chmod(bin_.stat().st_mode | stat.S_IEXEC)
    return state, str(bin_)


class DevinEngine(unittest.TestCase):
    def setUp(self):
        I.USAGE = ROOT / "usage.tsv"

    def run_json(self, replies, remaining=None):
        state, bin_ = fake(replies)
        with patch.object(I, "DEVIN", bin_), patch.object(I.time, "sleep") as sleep, \
                patch.object(I.budget, "remaining", return_value=remaining):
            ok, out = I.devin_json("提取事实", SCHEMA, "ingest abcd1234 facts", "swe-2-flash-high")
        return ok, out, state, sleep

    def test_reply_wrapped_in_prose_and_fence_is_parsed_and_checked(self):
        ok, out, state, _ = self.run_json([("I'll answer.\n```json\n{\"facts\": [\"a\", \"b\"]}\n```\n", 0)])
        self.assertTrue(ok)
        self.assertEqual(out, {"facts": ["a", "b"]})
        argv = (state / "0.argv").read_text()
        for part in ("--process-model in-process", "--model swe-2-flash-high", "--prompt-file prompt.txt", "-p"):
            self.assertIn(part, argv)
        self.assertIn("JSON Schema", (state / "0.prompt").read_text())

    def test_rate_limit_is_waited_out_once_by_the_refusal_time(self):
        ok, out, state, sleep = self.run_json([(LIMIT, 1), ('{"facts": []}', 0)])
        self.assertTrue(ok)
        sleep.assert_called_once_with(8)  # 3 s from the refusal + 5 s skew

    def test_second_rate_limit_stops_the_round_uncounted(self):
        ok, out, _, _ = self.run_json([(LIMIT, 1), (LIMIT, 1)])
        self.assertFalse(ok)
        self.assertTrue(out.provider_down)

    def test_rate_limit_without_room_for_the_wait_is_not_waited(self):
        ok, out, _, sleep = self.run_json([(LIMIT, 1)], remaining=60)
        self.assertFalse(ok)
        self.assertTrue(out.provider_down)
        sleep.assert_not_called()

    def test_reply_off_the_schema_is_a_model_failure_not_an_outage(self):
        for reply in ('{"facts": "a"}', '{"other": []}', "no json here"):
            with self.subTest(reply=reply):
                ok, out, _, _ = self.run_json([(reply, 0)])
                self.assertFalse(ok)
                self.assertFalse(out.provider_down)

    def test_quota_refusal_is_an_outage(self):
        ok, out, _, _ = self.run_json([("Quota exhausted\nPurchase on-demand usage", 1)])
        self.assertFalse(ok)
        self.assertTrue(out.provider_down)

    def test_devin_is_a_proposal_route_and_not_claude(self):
        self.assertEqual(I.family("devin:synthetic-high"), "devin")
        self.assertFalse(I.is_claude("devin:synthetic-high"))
        self.assertFalse(I.openai_route(["devin:synthetic-high"]))
        self.assertEqual(I.MODELS["devin"], "")
        self.assertEqual(I.model_for_engine("devin"), "devin")
        self.assertEqual(I.model_for_engine("devin:synthetic-high"), "synthetic-high")

    def test_empty_devin_model_omits_model_flag(self):
        state, bin_ = fake([('{"facts": ["x"]}', 0)])
        with patch.object(I, "DEVIN", bin_), patch.object(I.budget, "remaining", return_value=None):
            ok, out = I.devin_json("提取事实", SCHEMA, "ingest abcd1234 facts", "")
        self.assertTrue(ok)
        self.assertEqual(out, {"facts": ["x"]})
        self.assertNotIn("--model", (state / "0.argv").read_text())

    def _fake_devin_cwd_aware(self, replies):
        state = ROOT / f"state-{len(list(ROOT.glob('state-*')))}"
        state.mkdir()
        for n, (out, rc) in enumerate(replies):
            (state / f"{n}.out").write_text(out)
            (state / f"{n}.rc").write_text(str(rc))
        bin_ = state / "devin"
        bin_.write_text(f"""#!/bin/sh
n=$(ls {state}/*.argv 2>/dev/null | wc -l | tr -d ' ')
echo "$@" > {state}/$n.argv
pwd > {state}/$n.cwd
pf=""
prev=""
for a in "$@"; do
  if [ "$prev" = "--prompt-file" ]; then pf="$a"; break; fi
  prev="$a"
done
echo "$pf" > {state}/$n.pfile
cat "$pf" > {state}/$n.prompt
cat {state}/$n.out
exit $(cat {state}/$n.rc)
""")
        bin_.chmod(bin_.stat().st_mode | stat.S_IEXEC)
        return state, str(bin_)

    def test_runner_devin_runs_in_wiki_without_calling_claude(self):
        wiki = ROOT / f"wiki-{len(list(ROOT.glob('wiki-*')))}"
        wiki.mkdir()
        state, bin_ = self._fake_devin_cwd_aware([("split output", 0), ("custom output", 0)])
        with patch.object(I, "DEVIN", bin_), patch.object(I, "WIKI", wiki), \
                patch.dict(I.MODELS, devin="swe-2-flash-high"), \
                patch.object(I, "claude", side_effect=AssertionError("must not route devin to claude")):
            ok, out, cost = I.runner("devin")("do split", stdin="extra", label="split-plan a.md", context="ctx")
            ok2, out2, _ = I.runner("devin:swe-2-high")("do domain", label="split-domain d")
        self.assertTrue(ok)
        self.assertEqual(out, "split output")
        self.assertEqual(cost, 0)
        self.assertTrue(ok2)
        self.assertEqual(out2, "custom output")
        self.assertEqual(Path((state / "0.cwd").read_text().strip()).resolve(), wiki.resolve())
        self.assertIn("--model swe-2-flash-high", (state / "0.argv").read_text())
        self.assertIn("--model swe-2-high", (state / "1.argv").read_text())
        pfile = Path((state / "0.pfile").read_text().strip())
        self.assertFalse(pfile.is_relative_to(wiki))
        self.assertFalse((wiki / "prompt.txt").exists())
        prompt0 = (state / "0.prompt").read_text()
        self.assertIn("=== TRANSCRIPT ===", prompt0)
        self.assertIn("do split", prompt0)
        self.assertIn("extra", prompt0)

    def test_runner_devin_classifies_outage_and_empty_output(self):
        _, bin_ = self._fake_devin_cwd_aware([
            ("Quota exhausted\nPurchase on-demand usage", 1),
            ("   \n", 0),
        ])
        with patch.object(I, "DEVIN", bin_), patch.object(I, "WIKI", ROOT):
            ok1, out1, _ = I.runner("devin")("hi", label="split-plan p")
            ok2, out2, _ = I.runner("devin")("hi", label="split-plan p")
        self.assertFalse(ok1)
        self.assertTrue(out1.provider_down)
        self.assertFalse(ok2)
        self.assertIsInstance(out2, I.codex_retry.Failure)
        self.assertFalse(out2.provider_down)

    def test_model_pass_split_engine_devin_avoids_claude_model_error(self):
        import subprocess
        n = len(list(ROOT.glob("wiki-*")))
        wiki = ROOT / f"wiki-{n}"
        work = ROOT / f"work-{n}"
        wiki.mkdir()
        (wiki / "README.md").write_text("# Wiki\n")
        (wiki / "log.md").write_text("# Log\n")
        env = {**os.environ, "GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t",
               "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t", "GIT_CONFIG_GLOBAL": os.devnull}
        subprocess.run(["git", "init", "-q", str(wiki)], check=True, env=env)
        subprocess.run(["git", "-C", str(wiki), "add", "README.md", "log.md"], check=True, env=env)
        subprocess.run(["git", "-C", str(wiki), "commit", "-qm", "init"], check=True, env=env)
        subprocess.run(["git", "-C", str(wiki), "worktree", "add", "-q", "--detach", str(work), "HEAD"],
                       check=True, env=env)
        state, bin_ = self._fake_devin_cwd_aware([("plan answer", 0), ("model answer", 0)])
        applied = []
        with patch.dict(os.environ, env), \
                patch.object(I, "DEVIN", bin_), patch.object(I, "WORK", work), patch.object(I, "REPO", wiki), \
                patch.object(I, "STATE", ROOT / "state.sqlite"), \
                patch.dict(I.MODELS, devin="swe-2-flash-high"), \
                patch.object(I, "round_ready", return_value=True), \
                patch.object(I, "activate_block_candidate", return_value=None), \
                patch.object(I, "home_state", return_value=None), \
                patch.object(I, "acceptance", return_value=""), \
                patch.object(I, "claude", side_effect=AssertionError("must not call claude")):
            res1 = I.model_pass("split-plan p.md", "split it", engine="devin", kind="restructure",
                                apply=lambda ans: applied.append(ans) or "")
            res2 = I.model_pass("split-domain d", "split domain", engine="devin:swe-2-high", kind="restructure",
                                apply=lambda ans: applied.append(ans) or "")
        self.assertIs(res1, True)
        self.assertIs(res2, True)
        self.assertEqual(applied, ["plan answer", "model answer"])
        self.assertIn("--model swe-2-flash-high", (state / "0.argv").read_text())
        self.assertIn("--model swe-2-high", (state / "1.argv").read_text())


if __name__ == "__main__":
    unittest.main()
