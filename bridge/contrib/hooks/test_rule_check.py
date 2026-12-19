"""rule-check.py: python3 -I bridge/contrib/hooks/test_rule_check.py
Synthetic replies and transcripts: test claims need a test run in the same turn, report layouts and claim rules come
only from config (none ship by default), and through run.py a new check only logs until its replay is recorded."""
import importlib.util
import json
import os
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("rc", os.path.join(HERE, "rule-check.py"))
rc = importlib.util.module_from_spec(spec)
spec.loader.exec_module(rc)

DEFAULT = {"test_evidence": True, "reports": [], "claims": []}


def turn(d, reply, commands=(), outputs=(), earlier_command=None):
    path = os.path.join(d, "t.jsonl")
    rows = []
    if earlier_command:  # a test run in an earlier turn does not count for this one
        rows += [{"type": "user", "message": {"content": "run the tests"}},
                 {"type": "assistant", "message": {"content": [{"type": "tool_use", "name": "Bash",
                                                                "input": {"command": earlier_command}}]}}]
    rows.append({"type": "user", "message": {"content": "fix it"}})
    for c in commands:
        rows.append({"type": "assistant", "message": {"content": [{"type": "tool_use", "name": "Bash",
                                                                   "input": {"command": c}}]}})
    for o in outputs:
        rows.append({"type": "user", "message": {"content": [{"type": "tool_result", "content": o}]}})
    rows.append({"type": "assistant", "message": {"content": [{"type": "text", "text": reply}]}})
    with open(path, "w", encoding="utf-8") as f:
        for r in rows:
            f.write(json.dumps(r, ensure_ascii=False) + "\n")
    return path


class Rules(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.d = self.tmp.name

    def tearDown(self):
        self.tmp.cleanup()

    def hits(self, reply, cfg=DEFAULT, **kw):
        r, cmds, outs = rc.last_turn(turn(self.d, reply, **kw))
        return dict(rc.run(cfg, r, cmds, outs))

    def test_test_claim_without_evidence(self):
        self.assertIn("test-evidence", self.hits("Fixed the parser. All tests pass."))
        self.assertIn("test-evidence", self.hits("改好了，测试都通过了。"))
        self.assertIn("test-evidence", self.hits("Done, CI is green.", earlier_command="go test ./..."))

    def test_test_claim_with_evidence_or_honest_status(self):
        self.assertEqual(self.hits("All tests pass.", commands=["cd bridge && go test ./core -run X"]), {})
        self.assertEqual(self.hits("测试都通过了。", commands=["python3 -I contrib/hooks/test_hooks.py"]), {})
        self.assertEqual(self.hits("CI is green.", commands=["gh pr checks 12"]), {})
        self.assertEqual(self.hits("Tests passed (subagent ran them).", outputs=["Ran 12 tests in 0.3s\n\nOK"]), {})
        self.assertEqual(self.hits("Fixed. Tests not run yet, CI will run them."), {})
        self.assertEqual(self.hits("改好了，单测未跑。"), {})
        self.assertEqual(self.hits("Fixed the parser; no test claim here."), {})
        self.assertEqual(self.hits("If the tests pass we merge."), {})

    def test_no_report_style_by_default(self):
        self.assertEqual(self.hits("【结论】好了\n| a | b |\n见 /tmp/x.py"), {})

    def test_configured_report_layout(self):
        cfg = dict(DEFAULT, reports=[{"name": "status-report", "starts_with": "Summary:",
                                      "sections": ["Summary:", "Impact:", "Next:"], "max_sentences": 2,
                                      "max_numbers": 2, "forbid": ["path", "code", "table"]}])
        good = "Summary: login fixed.\nImpact: users can sign in again.\nNext: nothing."
        self.assertEqual(self.hits(good, cfg), {})
        bad = ("Summary: login fixed. It was the cookie. It took long.\nImpact: see /tmp/run.log and `parse_cookie`, "
               "3 of 4 users, 75%, 2 hours.")
        why = self.hits(bad, cfg)["status-report"]
        for part in ("missing Next:", "Summary: has 3 sentences", "numbers", "path:", "code:"):
            self.assertIn(part, why)
        self.assertEqual(self.hits("Quick note: " + bad, cfg), {})  # only replies that start with the marker

    def test_configured_claim_rule(self):
        cfg = dict(DEFAULT, claims=[{"name": "merge-needs-test-status", "claim": r"\bmerged\b",
                                     "unless_text": r"tests: (?:run|not run)"}])
        self.assertIn("merge-needs-test-status", self.hits("PR merged into develop.", cfg))
        self.assertEqual(self.hits("PR merged into develop. tests: not run", cfg), {})

    def test_config_files(self):
        data = os.path.join(self.d, "data")
        os.makedirs(os.path.join(data, "hooks"))
        role = os.path.join(self.d, "role")
        os.makedirs(os.path.join(role, ".bothouse"))
        with open(os.path.join(data, "hooks", "rule-check.json"), "w") as f:
            json.dump({"claims": [{"name": "a", "claim": "x"}]}, f)
        with open(os.path.join(role, ".bothouse", "rule-check.json"), "w") as f:
            json.dump({"test_evidence": False}, f)
        os.environ["BOTHOUSE_DATA_DIR"] = data
        try:
            cfg = rc.load_cfg(role, role)
        finally:
            del os.environ["BOTHOUSE_DATA_DIR"]
        self.assertEqual((cfg["test_evidence"], cfg["claims"][0]["name"]), (False, "a"))

    def test_through_run_py_logs_until_measured(self):
        home = os.path.join(self.d, "home")
        os.makedirs(home)
        log = os.path.join(self.d, "trials.tsv")
        env = dict(os.environ, HOME=home, GATE_WIKI="off", BOTHOUSE_DATA_DIR=os.path.join(self.d, "data"),
                   GATE_TRIALS_LOG=log)
        env.pop("CLAUDE_PROJECT_DIR", None)
        env.pop("CC_SESSION_KEY", None)
        payload = {"hook_event_name": "Stop", "session_id": "s", "cwd": home,
                   "transcript_path": turn(self.d, "Fixed. All tests pass.")}
        r = subprocess.run([sys.executable, "-I", os.path.join(HERE, "run.py"), "choice-ask-guard"],
                           input=json.dumps(payload), capture_output=True, text=True, cwd=home, env=env, timeout=60)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertNotIn('"block"', r.stdout)
        with open(log, encoding="utf-8") as f:
            self.assertIn("rule-check\tobserve", f.read())


if __name__ == "__main__":
    unittest.main()
