"""记忆论坛夜间结算（score_night.py）和写入时过时检测（wiki 的 invalidate.py）：python3 -I contrib/gate/test_score_night.py
模型调用都换成假的，wiki、推送记录、票全在临时目录。"""
import json, os, re, subprocess, sys, tempfile, time, unittest
from datetime import datetime
from pathlib import Path
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
LLMWIKI = HERE.parent / "wiki" / "llmwiki"
_tmp = tempfile.TemporaryDirectory()
WIKI = Path(_tmp.name) / "wiki"
(WIKI / "bin").mkdir(parents=True)
for f in ("invalidate.py", "lossless.py", "wikiroot.py", "forum_rules.py"):  # 同 setup_wiki.py：llmwiki/*.py 装进主 wiki 的 bin/
    (WIKI / "bin" / f).write_bytes((LLMWIKI / f).read_bytes())
# An older wiki may still carry its own ranker with no wiki_module().
(WIKI / "bin" / "forum_scores.py").write_text("# legacy ranker", encoding="utf-8")
os.environ["GATE_WIKI"] = str(WIKI)
for k in ("GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"):  # score_night 自己提交 wiki
    os.environ[k] = "t@t" if "EMAIL" in k else "t"
os.environ["MEMVOTE_DIR"] = str(Path(_tmp.name) / "exp")
(Path(_tmp.name) / "exp").mkdir()
LOGS = Path(_tmp.name) / "logs"  # 失败信号读的会话记录、任务板、桥会话表全指到临时目录，不读开发机上的真记录
for k, sub in (("SCORE_CLAUDE_LOGS", "claude"), ("SCORE_CODEX_LOGS", "codex"), ("SCORE_AGY_LOGS", "agy"),
               ("SCORE_DSH_LOGS", "dsh"), ("SCORE_SESSIONS", "sessions")):
    (LOGS / sub).mkdir(parents=True)
    os.environ[k] = str(LOGS / sub)
os.environ["SCORE_BOARD_DONE"] = str(LOGS / "board-done.jsonl")
sys.path.insert(0, str(HERE))
import memvote, score_night, forum_scores  # noqa: E402

PAGE = "---\nname: p\ndescription: d\nscope: s\n---\n# P\n## 关键事实\n- 发版用 A 流水线\n- 群里叫橘\n"


def git(*a):
    subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@t", *a], cwd=WIKI, check=True, capture_output=True)


class T(unittest.TestCase):
    def setUp(self):
        exp = Path(os.environ["MEMVOTE_DIR"])
        for f in exp.iterdir():
            f.unlink()
        (WIKI / "tooling").mkdir(exist_ok=True)
        (WIKI / "tooling/p.md").write_text(PAGE, encoding="utf-8")
        if not (WIKI / ".git").exists():
            git("init", "-q")
        git("add", "-A")
        git("commit", "-qm", "base", "--allow-empty")
        self.exp = exp
        self.lines = PAGE.split("\n")
        self.h = [score_night._hash(l) for l in ("- 发版用 A 流水线", "- 群里叫橘")]
        push = [
            {"t": "2026-11-03 10:00:00", "key": "discord:1", "bot": "maomao", "user": True, "q": "发版怎么走",
             "refs": [f"tooling/p.md:8#{self.h[0]}"]},
            {"t": "2026-11-03 10:05:00", "key": "discord:1", "bot": "maomao", "user": True, "q": "不对，发版现在用 B 流水线了",
             "refs": [f"tooling/p.md:9#{self.h[1]}"]},
            {"t": "2026-11-03 10:10:00", "key": "discord:1", "bot": "maomao", "user": True, "q": "好的谢谢", "refs": []},
        ]
        (exp / "push.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in push), encoding="utf-8")
        memvote.cite("maomao", [(f"tooling/p.md#{self.h[0]}", 1)], key="discord:1")
        rows = [json.loads(x) for x in (exp / "votes.jsonl").read_text(encoding="utf-8").splitlines()]
        rows[0]["t"] = "2026-11-03 10:01:00"  # 引用落在第一轮里（这轮开始到用户下一句之间）
        (exp / "votes.jsonl").write_text(json.dumps(rows[0], ensure_ascii=False) + "\n", encoding="utf-8")
        forum_scores._cache.clear()

    def judge(self, batch, prompt, fmt, schema):  # 假模型：next 以「不对」开头算纠正
        return [{"i": i, "corrected": t["next"].startswith("不对"), "repeat": False} for i, t in enumerate(batch)]

    def test_missing_push_role_uses_configured_default(self):
        push = self.exp / "missing-role.jsonl"
        push.write_text("\n".join(json.dumps({
            "t": stamp, "key": "discord:helper", "user": True, "q": q, "refs": []
        }) for stamp, q in (("2026-11-03 10:00:00", "request"), ("2026-11-03 10:01:00", "reply"))) + "\n",
                         encoding="utf-8")
        with patch.object(score_night, "PUSH", push), patch.object(score_night, "DEFAULT_BOT", "helper"):
            self.assertEqual(score_night.turns(0)[0]["bots"], ["helper"])

    def test_corrected_turn_is_failure_and_overturns(self):
        asked = []

        def ask(prompt):  # 假的过时判断：纠正那句推翻了组里第 0 条旧行
            asked.append(prompt)
            return json.dumps({"results": [{"g": 0, "n": 0, "contradicted_facts": [0]}]})

        with patch.object(score_night, "judge", self.judge), patch.object(score_night.invalidate, "codex_ask", ask), \
                patch.object(forum_scores, "path", lambda: self.exp / "scores.json"):
            score_night.main()
            votes = [json.loads(x) for x in (self.exp / "votes.jsonl").read_text(encoding="utf-8").splitlines()]
            got = [(r["id"], r["vote"]) for r in votes if r["by"] == "outcome"]
            # 第一轮引用了 A 流水线那条，用户下一句是纠正 → 失败一次
            self.assertEqual(got, [(f"tooling/p.md#{self.h[0]}", -1)])
            forum_scores._cache.clear()
            self.assertEqual(forum_scores.counts(f"tooling/p.md#{self.h[0]}"), (1, 1))
        self.assertEqual(len(asked), 1)
        text = (WIKI / "tooling/p.md").read_text(encoding="utf-8")
        body, hist = text.split("## 历史")
        self.assertIn("- 发版用 A 流水线", hist)  # 原样挪进历史，不删
        self.assertNotIn("- 发版用 A 流水线", body)
        log = subprocess.run(["git", "log", "-1", "--format=%s"], cwd=WIKI, capture_output=True, text=True).stdout
        self.assertIn("score_night", log)
        st = json.loads((self.exp / "score-state.json").read_text())
        self.assertGreater(st["since"], 0)

    def test_delayed_feedback_and_retry(self):
        import scorecard
        self.assertEqual(Path(forum_scores.__file__).resolve().parent, HERE)
        push = self.exp / "push.jsonl"
        first, follow, last = list(scorecard._recs(push))
        # Another channel completes a turn while the cited channel waits.
        other = [dict(r, key="discord:2", refs=[]) for r in (follow, last)]
        push.write_text("".join(json.dumps(r) + "\n" for r in [first, *other]))
        with patch.object(score_night, "judge", self.judge), patch.object(score_night, "invalidate", None):
            self.assertEqual(score_night.main(), 0)
            self.assertEqual(list(scorecard._recs(score_night.NIGHT))[-1]["input"], "no_matching_citations")
            self.assertFalse([r for r in memvote._recs(memvote.VOTES) if r["by"] == "outcome"])
            with push.open("a") as f:
                f.write(json.dumps(dict(follow, t=last["t"])) + "\n")
            with patch.object(scorecard, "run", return_value=([], [9])):
                self.assertEqual(score_night.main(), 1)
            self.assertEqual(list(scorecard._recs(score_night.NIGHT))[-1]["status"], "scorecard_failed")
            self.assertEqual(score_night.main(), 0)
            self.assertEqual(list(scorecard._recs(score_night.NIGHT))[-1]["input"], "no_completed_turns")
            votes = [r for r in memvote._recs(memvote.VOTES) if r["by"] == "outcome"]
            self.assertEqual([(v["key"], v["vote"], v["corrected"]) for v in votes], [("discord:1", -1, True)])

    def test_main_writes_scorecard_stat(self):
        """非 --dry 结算末尾调 scorecard.run，summary 写进当晚统计 first_try；--dry 不调（#2339）。"""
        import scorecard
        b, e = datetime(2026, 11, 3, 6, 0, 0), datetime(2026, 11, 3, 7, 0, 0)  # 本机时间；收口+2h（09:00）早于 tags 最晚时刻（10:xx）
        utc = lambda d: d.astimezone().isoformat()
        board = Path(os.environ["SCORE_BOARD_DONE"])
        board.write_text(json.dumps({"id": 9, "short": "活", "what": "活", "status": "已完成", "ws_was": "ws1", "chat": "discord:1",
                                     "bound": utc(b), "review_accepted_at": utc(e)}) + "\n", encoding="utf-8")
        reply = {"tasks": [{"i": 0, "kind": "改代码", "reworks": []}], "corrections": []}
        try:
            with patch.object(score_night, "judge", self.judge), patch.object(scorecard, "ask", lambda p, label: reply), \
                    patch.object(score_night.invalidate, "codex_ask", lambda p: '{"results": []}'), \
                    patch.object(forum_scores, "path", lambda: self.exp / "scores.json"):
                score_night.main(dry=True)
                self.assertFalse(scorecard.CARDS.exists())
                score_night.main()
        finally:
            board.unlink()
        stat = [json.loads(x) for x in (self.exp / "nightly.jsonl").read_text(encoding="utf-8").splitlines()][-1]
        ft = stat["first_try"]
        self.assertEqual((ft["new"], ft["failed"], ft["all"]["n"], ft["all"]["rate"]), (1, [], 1, 1.0))
        self.assertEqual([c["id"] for c in scorecard._recs(scorecard.CARDS)], [9])

    def test_dry_writes_nothing(self):
        with patch.object(score_night, "judge", self.judge), \
                patch.object(score_night.invalidate, "codex_ask", lambda p: '{"results": []}'):
            score_night.main(dry=True)
        votes = (self.exp / "votes.jsonl").read_text(encoding="utf-8").splitlines()
        self.assertEqual(len(votes), 1)
        self.assertFalse((self.exp / "score-state.json").exists())
        self.assertNotIn("## 历史", (WIKI / "tooling/p.md").read_text(encoding="utf-8"))


    def test_failed_command_in_turn_is_failure_without_correction(self):
        """那轮没被纠正，但会话记录里命令跑失败（Exit code 非 0 且有输出）：也记一次失败，signals 记 cmd_fail。"""
        push = [json.loads(x) for x in (self.exp / "push.jsonl").read_text(encoding="utf-8").splitlines()]
        push[1]["q"] = "好的"  # 第二句不再是纠正
        (self.exp / "push.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in push), encoding="utf-8")

        def iso(stamp):
            return datetime.fromtimestamp(time.mktime(time.strptime(stamp, "%Y-%m-%d %H:%M:%S"))).astimezone().isoformat()
        rows = [
            {"type": "user", "timestamp": iso("2026-11-03 10:00:00"), "message": {"role": "user", "content": [
                {"type": "text", "text": "[bothouse sender_id=1 platform=discord chat_id=1]\n发版怎么走"}]}},
            {"type": "user", "timestamp": iso("2026-11-03 10:02:00"), "message": {"role": "user", "content": [
                {"type": "tool_result", "is_error": True, "content": "Exit code 2\nmake: *** [release] Error 2"}]}},
            {"type": "user", "timestamp": iso("2026-11-03 10:03:00"), "message": {"role": "user", "content": [
                {"type": "tool_result", "is_error": True, "content": "Exit code 1"}]}},  # grep 没搜到：不算
        ]
        log = LOGS / "claude" / "s.jsonl"
        log.write_text("".join(json.dumps(r, ensure_ascii=False, separators=(",", ":")) + "\n" for r in rows), encoding="utf-8")
        try:
            with patch.object(score_night, "judge", self.judge), \
                    patch.object(forum_scores, "path", lambda: self.exp / "scores.json"):
                score_night.main()
        finally:
            log.unlink()
        votes = [json.loads(x) for x in (self.exp / "votes.jsonl").read_text(encoding="utf-8").splitlines()]
        self.assertEqual([(r["id"], r["vote"]) for r in votes if r["by"] == "outcome"], [(f"tooling/p.md#{self.h[0]}", -1)])
        tags = [json.loads(x) for x in (self.exp / "tags.jsonl").read_text(encoding="utf-8").splitlines()]
        self.assertEqual(tags[0]["signals"], ["cmd_fail"])
        self.assertEqual(tags[0]["signal_src"], ["claude:cmd_fail"])
        night = json.loads((self.exp / "nightly.jsonl").read_text(encoding="utf-8").splitlines()[-1])
        self.assertEqual(night["signals"]["cmd_fail"], 1)
        self.assertEqual(night["signal_only_failure"], 1)

    def test_claude_logs_follow_data_dir(self):
        """没给 SCORE_CLAUDE_LOGS 时，按数据目录下 roles/<角色> 的 Claude 编码目录找，不写死某台机器的路径。"""
        home = Path(_tmp.name) / "home"
        data = home / ".bothouse-x"
        want = home / ".claude/projects" / (re.sub(r"[^A-Za-z0-9]", "-", str(data / "roles")) + "-a")
        want.mkdir(parents=True)
        (home / ".claude/projects/-other-roles-b").mkdir()
        with patch.dict(os.environ, {"SCORE_CLAUDE_LOGS": "", "BOTHOUSE_DATA_DIR": str(data)}), \
                patch.object(score_night, "HOME", home):
            self.assertEqual(score_night.claude_logs(), [want])


class Invalidate(unittest.TestCase):
    """ingest 每轮验收前：这次新写的行 vs 同页旧行，被推翻的挪进「## 历史」。"""

    def setUp(self):
        (WIKI / "tooling").mkdir(exist_ok=True)
        (WIKI / "tooling/p.md").write_text(PAGE, encoding="utf-8")
        if not (WIKI / ".git").exists():
            git("init", "-q")
        git("add", "-A")
        git("commit", "-qm", "base", "--allow-empty")
        sys.path.insert(0, str(WIKI / "bin"))
        import invalidate
        self.inv = invalidate

    def test_new_line_moves_overturned_old_line(self):
        (WIKI / "tooling/p.md").write_text(PAGE + "- 发版改用 B 流水线\n", encoding="utf-8")
        seen = []

        def ask(prompt):
            seen.append(prompt)
            return 'ok {"results": [{"g": 0, "n": 0, "contradicted_facts": [0]}]}'

        moved, calls, pairs = self.inv.run(WIKI, ask=ask, log=lambda m: None)
        self.assertEqual((moved, calls), (1, 1))
        self.assertIn("EXISTING FACTS", seen[0])
        text = (WIKI / "tooling/p.md").read_text(encoding="utf-8")
        self.assertTrue(text.rstrip().endswith("- 发版用 A 流水线"))
        self.assertIn("- 群里叫橘", text.split("## 历史")[0])

    def test_nothing_new_no_call(self):
        self.assertEqual(self.inv.run(WIKI, ask=lambda p: self.fail("不该调模型"), log=lambda m: None), (0, 0, []))


class JudgeRetryTest(unittest.TestCase):
    """judge：codex 失败退避重试 → 仍不通改 DS → 都不通才抛错；判完的批缓存（续跑）。"""
    SCHEMA = score_night.CORRECT_SCHEMA

    def setUp(self):
        self.waits, self.n = [], 0
        c = score_night._cache_path()
        if c.exists():
            c.unlink()
        self.p = [patch.object(score_night, "_sleep", self.waits.append)]
        for x in self.p:
            x.start()
        self.batch = [{"t": "x", "q": "q1", "next": "n1"}]

    def tearDown(self):
        for x in self.p:
            x.stop()

    def run_judge(self):
        return score_night.judge(self.batch, "P\n", score_night.render_qn, self.SCHEMA)

    def test_codex_recovers_after_backoff(self):
        def codex(text, schema):
            self.n += 1
            if self.n < 3:
                raise RuntimeError("codex 失败：403")
            return [{"i": 0, "corrected": False, "repeat": False}]
        with patch.object(score_night, "_codex", codex), patch.object(score_night, "_ds", lambda *a: self.fail("不该走 DS")):
            self.assertEqual(self.run_judge()[0]["i"], 0)
        self.assertEqual(self.waits, [30, 90])

    def test_falls_back_to_ds(self):
        def codex(text, schema):
            raise RuntimeError("codex 失败：403")
        ds = [{"i": 0, "corrected": True, "repeat": False}]
        with patch.object(score_night, "_codex", codex), patch.object(score_night, "_ds", lambda t, s: ds):
            self.assertEqual(self.run_judge(), ds)

    def test_both_fail_raises_and_import_error_keeps_codex_error(self):
        def codex(text, schema):
            raise RuntimeError("codex 失败：403")

        def no_llmjson(t, s):
            raise ImportError("llmjson")
        with patch.object(score_night, "_codex", codex), patch.object(score_night, "_ds", no_llmjson):
            with self.assertRaisesRegex(RuntimeError, "403"):
                self.run_judge()
        with patch.object(score_night, "_codex", codex), patch.object(score_night, "_ds", lambda t, s: 1 / 0):
            with self.assertRaisesRegex(RuntimeError, "改用 DS 也失败"):
                self.run_judge()

    def test_done_batch_is_cached(self):
        calls = []
        with patch.object(score_night, "_codex", lambda t, s: calls.append(1) or [{"i": 0, "corrected": False, "repeat": False}]):
            self.run_judge()
            self.run_judge()
        self.assertEqual(len(calls), 1)


if __name__ == "__main__":
    unittest.main()
