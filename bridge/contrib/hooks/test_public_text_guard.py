"""public-text-guard.py: python3 -I bridge/contrib/hooks/test_public_text_guard.py
Synthetic samples only: what must be denied is denied, ordinary technical text passes, the deny reason never repeats
the blocked text, and run.py enforces it before bash-guard."""
import importlib.util
import json
import os
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("ptg", os.path.join(HERE, "public-text-guard.py"))
g = importlib.util.module_from_spec(spec)
spec.loader.exec_module(g)

USER_SAID = "这个登录页太丑了，按钮挤在一起根本点不到，赶紧给我改掉"
USER_EN = "the sidebar keeps jumping around whenever I resize the window, please make it stop"


def transcript(d, *user_texts):
    path = os.path.join(d, "t.jsonl")
    with open(path, "w", encoding="utf-8") as f:
        for t in user_texts:
            f.write(json.dumps({"type": "user", "message": {"role": "user", "content": t}}, ensure_ascii=False) + "\n")
        # a tool result is not the user's words, even though it is a "user" record
        f.write(json.dumps({"type": "user", "message": {"role": "user", "content": [
            {"type": "tool_result", "content": "Error: connection refused while fetching the release list"}]}}) + "\n")
    return path


class Guard(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.d = self.tmp.name
        self.t = transcript(self.d, USER_SAID, USER_EN)
        os.environ["BOTHOUSE_DATA_DIR"] = os.path.join(self.d, "data")

    def tearDown(self):
        self.tmp.cleanup()

    def hits(self, cmd):
        return dict(g.check(cmd, self.d, self.t, self.d))

    def test_user_quote_in_pr_body_denied(self):
        self.assertEqual(self.hits(f'gh pr create --title "fix login" --body "{USER_SAID}"'), {"quote": 1})
        self.assertIn("quote", self.hits(f"gh issue comment 12 --body 'Reported: {USER_EN}'"))

    def test_quote_in_body_file_and_heredoc_denied(self):
        body = os.path.join(self.d, "body.md")
        with open(body, "w", encoding="utf-8") as f:
            f.write("## Why\n按钮挤在一起根本点不到\n")
        self.assertIn("quote", self.hits(f"gh release edit v1 --notes-file {body}"))
        self.assertIn("quote", self.hits(f"gh pr create --body-file - <<'EOF'\n{USER_SAID}\nEOF"))
        self.assertIn("quote", self.hits(f"gh api repos/o/r/issues/3/comments -f body=@{body}"))

    def test_marker_and_home_path_denied(self):
        self.assertEqual(self.hits('gh pr edit 5 --body "用户原话：别动"'), {"marker": 1})
        home = os.path.expanduser("~")
        self.assertIn("path", self.hits(f'gh issue create --title t --body "log at {home}/proj/run.log"'))

    def test_custom_markers_from_config(self):
        os.makedirs(os.path.join(self.d, ".bothouse"))
        with open(os.path.join(self.d, ".bothouse", "public-text.json"), "w") as f:
            json.dump({"markers": ["Project Nightjar"]}, f)
        self.assertIn("marker", self.hits('gh pr create --title "Project Nightjar: faster sync" --body x'))

    def test_ordinary_technical_text_passes(self):
        for cmd in ('gh pr create --title "fix(login): widen button spacing" '
                    '--body "Buttons on the login page overlapped below 360px; spacing now scales. Tested in the '
                    'isolated preview."',
                    'gh issue comment 12 --body "登录页按钮间距改为随宽度缩放，窄屏下不再重叠。"',
                    'gh pr create --body "Fix retry when the release list fetch fails with connection refused"',
                    "gh release create v1.2.3 --notes 'See CHANGELOG'",
                    'gh pr view 12', 'git status', 'git log --oneline -3',
                    'echo "这个登录页太丑了，按钮挤在一起根本点不到，赶紧给我改掉" > /tmp/note.txt'):
            self.assertEqual(self.hits(cmd), {}, cmd)

    def test_git_commit_checked_only_with_remote(self):
        repo = os.path.join(self.d, "repo")
        subprocess.run(["git", "init", "-q", repo], check=True)
        cmd = f'git -C {repo} commit -m "{USER_SAID}"'
        self.assertEqual(self.hits(cmd), {})  # local-only repository: nothing is published
        subprocess.run(["git", "-C", repo, "remote", "add", "origin", "https://example.invalid/r.git"], check=True)
        self.assertIn("quote", self.hits(cmd))
        self.assertIn("quote", self.hits(f'cd {repo} && git tag -a v1 -m "{USER_SAID}"'))

    def test_reason_does_not_echo_blocked_text(self):
        env = dict(os.environ, BOTHOUSE_DATA_DIR=os.path.join(self.d, "data"))
        payload = {"hook_event_name": "PreToolUse", "tool_name": "Bash", "cwd": self.d, "transcript_path": self.t,
                   "tool_input": {"command": f'gh pr create --title x --body "用户原话：{USER_SAID}"'}}
        r = subprocess.run([sys.executable, "-I", os.path.join(HERE, "public-text-guard.py")],
                           input=json.dumps(payload, ensure_ascii=False), capture_output=True, text=True, env=env)
        out = json.loads(r.stdout)["hookSpecificOutput"]
        self.assertEqual(out["permissionDecision"], "deny")
        for piece in ("登录页", "按钮", USER_SAID[:6], "用户原话："):
            self.assertNotIn(piece, out["permissionDecisionReason"])

    def test_enforced_through_run_py(self):
        home = os.path.join(self.d, "home")
        os.makedirs(home)
        env = dict(os.environ, HOME=home, GATE_WIKI="off", BOTHOUSE_DATA_DIR=os.path.join(self.d, "data"),
                   GATE_TRIALS_LOG=os.path.join(self.d, "trials.tsv"))
        env.pop("CLAUDE_PROJECT_DIR", None)

        def run(cmd):
            payload = {"hook_event_name": "PreToolUse", "tool_name": "Bash", "cwd": home, "session_id": "s",
                       "transcript_path": self.t, "tool_input": {"command": cmd}}
            return subprocess.run([sys.executable, "-I", os.path.join(HERE, "run.py"), "bash-guard"],
                                  input=json.dumps(payload, ensure_ascii=False), capture_output=True, text=True,
                                  cwd=home, env=env, timeout=30)

        r = run(f'gh pr create --title x --body "{USER_SAID}"')
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn('"deny"', r.stdout)
        r = run('gh pr create --title x --body "Widen the login button spacing"')
        self.assertNotIn('"deny"', r.stdout)
        os.makedirs(os.path.join(home, ".bothouse"), exist_ok=True)
        with open(os.path.join(home, ".bothouse", "conest-hooks.json"), "w") as f:
            json.dump({"off": ["public-text-guard"]}, f)
        os.makedirs(os.path.join(home, ".claude"), exist_ok=True)
        open(os.path.join(home, ".claude", "settings.json"), "w").write("{}")
        r = run(f'gh pr create --title x --body "{USER_SAID}"')
        self.assertNotIn('"deny"', r.stdout)  # switched off for this role


if __name__ == "__main__":
    unittest.main()
