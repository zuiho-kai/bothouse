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

USER_SAID = "登录页的按钮全都挤在一起根本点不到，赶紧给我改掉"
PIECE = "登录页的按钮全都挤在一起根本点不到"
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

    def test_passage_cut_from_a_longer_sentence_denied(self):
        self.assertIn("quote", self.hits('gh pr create --title t --body "本次变更：按钮全都挤在一起根本点不到的问题已处理"'))
        self.assertIn("quote", self.hits('gh pr comment 3 --body "Fixed: keeps jumping around whenever I resize the window."'))
        self.assertEqual(self.hits('gh pr create --title t --body "按钮挤在一起，已修"'), {})  # under 12 characters

    def test_quote_in_body_file_and_heredoc_denied(self):
        body = os.path.join(self.d, "body.md")
        with open(body, "w", encoding="utf-8") as f:
            f.write(f"## Why\n{PIECE}\n")
        self.assertIn("quote", self.hits(f"gh release edit v1 --notes-file {body}"))
        self.assertIn("quote", self.hits(f"gh pr create --body-file - <<'EOF'\n{USER_SAID}\nEOF"))
        self.assertIn("quote", self.hits(f"gh api repos/o/r/issues/3/comments -f body=@{body}"))

    def test_marker_and_home_path_denied(self):
        self.assertEqual(self.hits('gh pr edit 5 --body "用户原话：别动"'), {})  # the product ships no markers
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
                    f'echo "{USER_SAID}" > /tmp/note.txt',
                    f'cd {self.d} && python3 - <<\'EOF\'\nprint("{USER_SAID}")\nEOF\ngit status'):
            self.assertEqual(self.hits(cmd), {}, cmd)

    def test_only_published_text_is_checked(self):
        # the cd path and a script heredoc in the same command are not published
        home = os.path.expanduser("~")
        self.assertEqual(self.hits(f'cd {home}/proj && gh pr create --title "Widen button spacing" --body ok'), {})
        # a body file written by the same command is read from the heredoc
        self.assertIn("quote", self.hits(f"cat > {self.d}/new-body.md <<'EOF'\n{PIECE}\nEOF\n"
                                         f"gh pr create --title t --body-file {self.d}/new-body.md"))
        self.assertIn("quote", self.hits(f'gh pr create --title t --body "$(cat <<\'EOF\'\n{PIECE}\nEOF\n)"'))

    def test_what_counts_as_the_users_words(self):
        t = os.path.join(self.d, "b.jsonl")
        msgs = [
            "[bothouse sender_id=timer sender_name=\"timer\" platform=discord ]\n定时任务：检查登录页按钮挤在一起点不到的问题",
            "<task-notification>\nsubagent: the sidebar fix keeps jumping around whenever the window resizes now</task-notification>",
            "[bothouse sender_id=handoff sender_name=\"handoff\" platform=discord ]\n任务：把设置页面的保存按钮挪到页面最顶部去\n"
            "## 用户原话\n\n设置页那个按钮太难找了真的受不了\n\n## 验收标准\n1. 保存按钮位置调整完成并截图确认\n",
            "call resolveModelAlias when model_not_found_on_upstream_provider_retry happens",
        ]
        with open(t, "w", encoding="utf-8") as f:
            for m in msgs:
                f.write(json.dumps({"type": "user", "message": {"content": m}}, ensure_ascii=False) + "\n")
        hit = lambda body: dict(g.check(f'gh pr create --title t --body "{body}"', self.d, t, self.d))
        self.assertEqual(hit("定时任务：检查登录页按钮挤在一起点不到的问题"), {})       # timer prompt
        self.assertEqual(hit("the sidebar fix keeps jumping around whenever the window resizes now"), {})  # subagent
        self.assertEqual(hit("任务：把设置页面的保存按钮挪到页面最顶部去"), {})          # lead-written task line
        self.assertEqual(hit("保存按钮位置调整完成并截图确认"), {})                      # acceptance line
        self.assertIn("quote", hit("设置页那个按钮太难找了真的受不了"))                   # the user's own words
        self.assertEqual(hit("Retry: call resolveModelAlias when model_not_found_on_upstream_provider_retry happens"), {})

    def test_git_commit_checked_only_with_remote(self):
        repo = os.path.join(self.d, "repo")
        subprocess.run(["git", "init", "-q", repo], check=True)
        cmd = f'git -C {repo} commit -qam "{USER_SAID}"'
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
