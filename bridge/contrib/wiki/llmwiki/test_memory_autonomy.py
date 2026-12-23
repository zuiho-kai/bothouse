"""记忆自主运行（#2311，橘 12-04 02:29 三层设计，用户「可以的」）：python3 -I contrib/wiki/llmwiki/test_memory_autonomy.py -v
全在临时目录里跑，不碰线上 wiki、gate 数据和角色文件。
- 留底：画像覆盖角色说明前存旧版，能恢复
- ①：画像、经验写入前核原话，记录里找不到就不写
- ②：被用后遭用户纠正两次（「没管住」）自动停推，开关默认关；页里原文还在、搜得到
- ③：规则草稿与记忆疑项只内部留存，故障照常通知
"""
import json, os, sys, tempfile, time, unittest
from pathlib import Path
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
GATE = HERE.parent.parent / "gate"
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(GATE))
ART = Path(tempfile.mkdtemp(prefix="mem-autonomy-", dir=os.environ.get("WIKI_TEST_ARTIFACTS")))
os.environ["WIKI_DIR"] = str(ART / "import-only")
os.environ["WIKI_BRIDGE_CONFIG"] = str(ART / "missing.toml")
os.environ["AGENT_SESSIONS_DIR"] = str(ART / "sessions")
import ingest as I  # noqa: E402
import profiles  # noqa: E402

say = lambda *a: print("   ", *a, file=sys.stderr)


class KeepBeforeOverwrite(unittest.TestCase):
    def test_role_file_kept_then_restored(self):
        d = Path(tempfile.mkdtemp(dir=ART))
        page = d / "wiki/people/owner.md"
        page.parent.mkdir(parents=True)
        page.write_text("# 懂你：owner\n\n## 现状\n### 判断标准\n- 他要根因，所以修上游（12-01「我要根因」）\n", encoding="utf-8")
        start, end = profiles.ROLE_MARKS
        coder = d / "roles/coder/AGENTS.md"
        lead = d / "roles/lead/CLAUDE.md"
        coder.parent.mkdir(parents=True)
        lead.parent.mkdir(parents=True)
        old_coder = f"# 龙娘\n{start}\n旧画像：他爱先给结论\n{end}\n## 后面\n"
        coder.write_text(old_coder, encoding="utf-8")
        lead.write_text("# 橘\n@owner-profile.md\n", encoding="utf-8")
        old_small = "## 主人画像：owner\n旧画像小文件\n"
        (lead.parent / profiles.ROLE_FILE).write_text(old_small, encoding="utf-8")
        keep, kept = d / "wiki/rules/history/persona", []
        got = profiles.to_roles(page, "discord-1", {"coder": coder, "lead": lead}, d / "state.json", keep=keep, kept=kept)
        self.assertEqual(got, ["coder", "lead"])
        self.assertNotIn("旧画像", coder.read_text(encoding="utf-8"))  # 覆盖了
        self.assertEqual(sorted(k.name for k in kept), ["coder-AGENTS.md.prev", "lead-owner-profile.md.prev"])
        say("覆盖后留底：", ", ".join(sorted(k.name for k in kept)))
        # 内容没变的那晚不再留底（不让留底被同一份覆盖成新版）
        kept2 = []
        profiles.to_roles(page, "discord-1", {"coder": coder, "lead": lead}, d / "state.json", keep=keep, kept=kept2)
        self.assertEqual(kept2, [])
        src = profiles.restore("coder", coder, keep)
        self.assertEqual(coder.read_text(encoding="utf-8"), old_coder)
        profiles.restore("lead", lead.parent / profiles.ROLE_FILE, keep)
        self.assertEqual((lead.parent / profiles.ROLE_FILE).read_text(encoding="utf-8"), old_small)
        say("从留底恢复：", src.name, "→ 龙娘说明文件回到旧版：", coder.read_text(encoding="utf-8").split("\n")[2])


class QuoteMustBeInRecord(unittest.TestCase):
    def test_profile_line_with_made_up_quote_is_not_written(self):
        d = Path(tempfile.mkdtemp(dir=ART))
        cites = {"U1": ("12-01", "abcd1234", "你这还是现象，我要根因")}
        logs = []
        ask = lambda p: {"lines": [
            {"section": "判断标准", "text": "他要根因，所以修上游", "id": "U1", "quote": "我要根因"},
            {"section": "在意什么", "text": "他讨厌加班，所以晚上不派活", "id": "U1", "quote": "晚上别给我派活"}]}
        profiles.rewrite(d, "discord-1", "owner", "USER U1: 你这还是现象，我要根因", cites, ask, logs.append, rel="p.md")
        text = (d / "p.md").read_text(encoding="utf-8")
        self.assertIn("我要根因", text)
        self.assertNotIn("晚上别给我派活", text)
        say("画像：", [m for m in logs if "dropped" in m][0][:110])

    def test_lesson_with_made_up_quote_is_not_written(self):
        d = Path(tempfile.mkdtemp(dir=ART))
        page = d / "lessons.md"
        page.write_text("# 教训\n## 关键事实\n", encoding="utf-8")
        pack = "USER [12-03 23:51] U3: 我觉得只有一些很关键的才值得找人确认"
        fill = lambda x: str(x or "")
        logs = []
        with patch.object(I, "lesson_pages", lambda root=None: [page]), patch.object(I, "WIKI", d), \
                patch.object(I, "log", logs.append), patch.object(I, "said_anywhere", lambda: []):
            done = I._lesson_write([
                {"内容": "关键的才找人确认", "来源": "12-03 23:51 alice_dev「只有一些很关键的才值得找人确认」"},
                {"内容": "所有记忆都要人审", "来源": "12-03 23:52 alice_dev「每条记忆都要我亲自审」"},
                {"内容": "回填的引文照写", "来源": "12-03 abcd1234「只有一些很关键的」"},
            ], "2026-12-04", fill, pack)
        text = page.read_text(encoding="utf-8")
        self.assertIn("关键的才找人确认", text)
        self.assertIn("回填的引文照写", text)
        self.assertNotIn("每条记忆都要我亲自审", text)
        self.assertEqual(len(done), 2)
        say("经验：", [m for m in logs if "quote not in the record" in m][0][:120])


class QuoteFoundInEarlierRecord(unittest.TestCase):
    """#2315：当晚数据包没有、但用户在别的日子/频道真说过的原话照写；编的仍丢。"""

    def test_said_on_another_day_is_kept_made_up_is_dropped(self):
        pack = "USER [12-03 23:51] U3: 今晚的话"
        said = lambda: [I.flat(I.MENTION.sub(" ", t)) for t in
                        ["这个也重新生一下 有点混乱", "胳膊穿过被子了", "<@1000000000000000107> 我这只能看到黑屏"]]
        line = "  - 12-03 #general「这个也重新生一下 有点混乱；胳膊穿过被子了」"
        self.assertEqual(I.unfound_quotes(line, pack, said), [])
        self.assertEqual(I.unfound_quotes("  - 12-03 「@Claude橘 我这只能看到黑屏」", pack, said), [])
        self.assertEqual(I.unfound_quotes("  - 12-03 「胳膊穿过被子了（没点具体问题）」", pack, said), [])
        self.assertEqual(I.unfound_quotes("  - 12-03 「胳膊穿过床了」", pack, said), ["「胳膊穿过床了」"])
        for made_up in ("「我这只能看到黑屏 @Claude橘…这个先别上线了」", "「我这只能看到黑屏 @Claude橘…你明天早上再给我看」"):
            self.assertEqual(I.unfound_quotes("  - 12-03 " + made_up, pack, said), [made_up])
        self.assertEqual(I.unfound_quotes("  - 12-03 「胳膊穿过被子了…你再编一句」", pack, said), ["「胳膊穿过被子了…你再编一句」"])

    def test_pack_sentence_and_task_title_are_not_quotes(self):
        said = lambda: []
        line = "  - 12-03 交付「挂单根因」任务 #1307 汇报开头『你说「修一下」』"
        self.assertEqual(I.unfound_quotes(line, "无关", said), [])

    def test_pack_hit_does_not_read_the_record(self):
        def boom():
            raise AssertionError("pack had it: the record must not be read")
        self.assertEqual(I.unfound_quotes("  - 12-03 「今晚的话」", "USER: 今晚的话", boom), [])


class StopAfterTwoMisses(unittest.TestCase):
    def setUp(self):
        d = Path(tempfile.mkdtemp(dir=ART))
        self.wiki, self.exp = d / "wiki", d / "gate"
        (self.wiki / "tooling").mkdir(parents=True)
        self.exp.mkdir()
        self.line = "- 经验：交付前自己再看一遍成品（场景：出片）"
        self.page = "tooling/rule-candidates-recurrence.md"
        (self.wiki / self.page).write_text(
            "# 教训\n## 关键事实\n" + self.line + "\n  - 12-01 用户「你到底有没有自己再看一遍」\n"
            "- 经验：先查后说（场景：答事实）\n  - 12-02 用户「你看没看」\n", encoding="utf-8")

    def _gate(self, on):
        env = {"GATE_WIKI": str(self.wiki), "FORUM_SCORES": str(self.exp / "scores.json"), "MEMVOTE_DIR": str(self.exp),
               "GATE_MISS_STOP": "1" if on else ""}
        with patch.dict(os.environ, env):
            for m in ("ctxsvc", "memvote", "forum_scores"):
                sys.modules.pop(m, None)
            import ctxsvc, memvote
        return ctxsvc, memvote

    def shown(self, ctxsvc):
        return [x[2] for x in ctxsvc.lessons(self.wiki)]

    def test_two_corrections_stop_push_only_when_switched_on(self):
        ctxsvc, memvote = self._gate(on=True)
        cid = ctxsvc.exp_id(self.page, self.line)
        self.assertIn(self.line, self.shown(ctxsvc))
        memvote.outcome([(cid, -1)], key="k", turn="t1")  # 返工、被拦这类失败不算「没管住」
        memvote.outcome([(cid, -1)], key="k", turn="t2", corrected=True)
        self.assertIn(self.line, self.shown(ctxsvc))
        say("开关开，没管住 1 次：照推")
        memvote.outcome([(cid, -1)], key="k", turn="t3", corrected=True)
        self.assertNotIn(self.line, self.shown(ctxsvc))
        self.assertIn("- 经验：先查后说（场景：答事实）", self.shown(ctxsvc))
        say("开关开，没管住 2 次：不推了；别的经验照推")
        self.assertIn(self.line, (self.wiki / self.page).read_text(encoding="utf-8"))
        (self.wiki / "tooling/README.md").write_text("# tooling\n- [r](rule-candidates-recurrence.md) — 教训表\n", encoding="utf-8")
        import subprocess
        r = subprocess.run([sys.executable, "-I", str(HERE / "search.py"), "--root", str(self.wiki), "交付前自己再看一遍成品"],
                           capture_output=True, text=True)
        self.assertIn("交付前自己再看一遍成品", r.stdout)
        say("原文还在页里，search.py 搜得到：", r.stdout.strip().split("\n")[0][:120])
        off, _ = self._gate(on=False)
        self.assertIn(self.line, self.shown(off))
        say("开关默认关：同样两次没管住，照推")


class ExceptionsOnly(unittest.TestCase):
    def test_dream_keeps_proposals_and_ambiguous_lessons_internal(self):
        d = Path(tempfile.mkdtemp(dir=ART))
        rc = d / "tooling/rule-candidates.md"
        rc.parent.mkdir(parents=True)
        rc.write_text("# 规则候选\n- 是否把「先查后说」加进 常驻规则：先查后说：出现 2 次\n- 新模式：只是观察：出现 1 次\n", encoding="utf-8")
        sent, logs = [], []

        def reflect(db, deadline):
            lp = d / "lessons.md"
            lp.write_text("# 教训\n## 关键事实\n- 经验：先查后说（A）\n  - 12-01 x\n- 经验：先查后说（B）\n  - 12-02 y\n",
                          encoding="utf-8")
            with patch.object(I, "lesson_pages", lambda root=None: [lp]):
                I._lesson_write([{"同": "先查后说", "来源": "12-04 新证据"}], "2026-12-04", lambda x: str(x or ""))
            self.assertNotIn("12-04 新证据", lp.read_text(encoding="utf-8"))  # 定不下来：旧的不动
            rc.write_text(rc.read_text(encoding="utf-8").replace("出现 2 次", "出现 3 次")  # 计数变了不算新提议
                          + "- 是否把「派活附用户原话」加进 house-rules.toml：派活附原话：出现 2 次\n", encoding="utf-8")
            return "changed", ""

        with patch.multiple(I, WIKI=d, REPO=d, HOME=d, STATE=d / "state.sqlite", DISCORD_SOURCE=False,
                            DREAM_NOTIFY="owner isolated", transcripts=lambda **kw: {}, log=logs.append,
                            reflect_once=reflect, profiles_pass=lambda *args: None,
                            alert=lambda db, kinds, text: sent.extend(kinds)), patch.object(I, "notify_dream") as owner:
            db = I.state()
            self.addCleanup(db.close)
            I.dream(db, time.time() + 60)
            self.assertEqual(sent, [])
            self.assertTrue(any("matched 2 lines" in line for line in logs))
            self.assertIn("派活附用户原话", rc.read_text(encoding="utf-8"))
            owner.assert_called_once_with()
            with patch.object(I, "reflect_once", return_value=(False, "write failed")), \
                    patch.object(I, "profiles_pass", side_effect=reflect):
                I.dream(db, time.time() + 60)
            self.assertEqual(sent, ["reflect"])


if __name__ == "__main__":
    unittest.main()
