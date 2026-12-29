"""每件活的成绩单（scorecard.py）：python3 -I contrib/gate/test_scorecard.py
模型调用（scorecard.ask）全换成假的，tags、成绩单、任务板记录都在临时目录，不读开发机真记录。"""
import json, os, sys, tempfile, unittest
from datetime import datetime, timedelta, timezone
from pathlib import Path
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
_tmp = tempfile.TemporaryDirectory()
os.environ["MEMVOTE_DIR"] = str(Path(_tmp.name) / "exp")
(Path(_tmp.name) / "exp").mkdir()
for k in ("BOTHOUSE_DATA_DIR", "CC_DATA_DIR", "GATE_SETUP_DIR", "BOARD_DIR"):  # 会话环境带线上数据目录：指到临时目录（datadir.guard 不放行线上）
    os.environ[k] = str(Path(_tmp.name) / "data")
os.environ["GATE_WIKI"] = str(Path(_tmp.name) / "wiki")
(Path(_tmp.name) / "wiki").mkdir()
os.environ["SCORE_BOARD_DONE"] = str(Path(_tmp.name) / "board-done.jsonl")
sys.path.insert(0, str(HERE))
import scorecard  # noqa: E402

EXP = Path(os.environ["MEMVOTE_DIR"])
DONE = Path(os.environ["SCORE_BOARD_DONE"])
FMT = "%Y-%m-%d %H:%M:%S"
B = datetime(2026, 12, 1, 10, 0, 0)  # 交接（本机时间）
E = datetime(2026, 12, 1, 12, 0, 0)  # 收口（本机时间）
CHAT = "discord:1"


def utc_iso(local):
    """本机时间 → 任务板的 UTC ISO（带 +00:00），和 scorecard._local 互逆。"""
    return local.astimezone(timezone.utc).isoformat()


def task(i, b=B, e=E, **kw):
    return {"id": i, "short": f"活{i}", "what": f"活{i}的要求", "status": "已完成", "ws_was": "ws1", "chat": CHAT,
            "bound": utc_iso(b), "review_accepted_at": utc_iso(e), **kw}


def tag(t, key=CHAT, corrected=True, said="不对，重做"):
    return {"t": t.strftime(FMT), "key": key, "corrected": corrected, "next": said}


def write(path, rows):
    path.write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows), encoding="utf-8")


def cards():
    return list(scorecard._recs(scorecard.CARDS))


def reply(kind="改代码", reworks=(), corr=()):
    """假模型的回答（一组活）：tasks = [{i,kind,reworks}]、corrections = [{i,task,step}]。"""
    return {"tasks": [{"i": 0, "kind": kind, "reworks": [{"i": j, "step": st} for j, st in enumerate(reworks)]}],
            "corrections": [{"i": i, "task": k, "step": st} for i, (k, st) in enumerate(corr)]}


class T(unittest.TestCase):
    def setUp(self):
        for f in EXP.iterdir():
            f.unlink()
        DONE.unlink(missing_ok=True)
        self.asked = []
        self.reply = reply()

    def fake(self, prompt, label):
        self.asked.append(prompt)
        if isinstance(self.reply, Exception):
            raise self.reply
        return self.reply

    def run_(self, tasks, tags, **kw):
        write(DONE, tasks)
        write(scorecard.TAGS, tags)
        with patch.object(scorecard, "ask", self.fake):
            return scorecard.run(log=lambda m: None, **kw)

    COVER = tag(E + timedelta(hours=3), key="discord:other", corrected=False)  # 把 tags 覆盖到收口+2h 之后

    def test_model_module_retry_after_load_failure(self):
        import forum_scores
        import importlib.machinery
        loader = importlib.machinery.SourceFileLoader
        original = loader.exec_module
        calls = []

        def load(self, mod):
            if mod.__name__ != "llmjson":
                return original(self, mod)
            calls.append(mod)
            if len(calls) == 1:
                raise ImportError("temporary")
            mod.resolve_aux = lambda *a, **kw: (None, None, None, [])
            mod.ask = lambda *a, **kw: reply()

        with patch.dict(sys.modules), patch.object(loader, "exec_module", load):
            sys.modules.pop("llmjson", None)
            with self.assertRaisesRegex(ImportError, "temporary"):
                scorecard.ask("probe", "#1")
            self.assertNotIn("llmjson", sys.modules)
            self.assertEqual(scorecard.ask("probe", "#2"), reply())
            self.assertIs(forum_scores.wiki_module("llmjson"), calls[1])

    def test_clean_is_first_try(self):
        new, failed = self.run_([task(1)], [self.COVER])
        self.assertEqual((len(new), failed), (1, []))
        c = cards()[0]
        self.assertTrue(c["first_try"])
        self.assertEqual((c["rework"], c["corrections"], c["steps"], c["kind"]), (0, [], {}, "改代码"))
        self.assertEqual((c["bound"], c["accepted"]), (B.strftime(FMT), E.strftime(FMT)))

    def test_rework_not_first_try(self):
        self.reply = reply(reworks=["漏项"])
        self.run_([task(1, rework=1, reject_reasons=["少了测试"])], [self.COVER])
        c = cards()[0]
        self.assertFalse(c["first_try"])
        self.assertEqual((c["rework"], c["rework_why"], c["steps"]), (1, ["少了测试"], {"漏项": 1}))
        self.assertIn("少了测试", self.asked[0])

    def test_related_correction_counts(self):
        self.reply = reply("视频画图", corr=[(0, "成品质量")])
        self.run_([task(1)], [tag(E + timedelta(hours=1), said="画面太糙"), self.COVER])
        c = cards()[0]
        self.assertFalse(c["first_try"])
        self.assertEqual([x["said"] for x in c["corrections"]], ["画面太糙"])
        self.assertEqual(c["corrections"][0]["step"], "成品质量")
        self.assertEqual((c["steps"], c["kind"]), ({"成品质量": 1}, "视频画图"))

    def test_unrelated_correction_ignored(self):
        self.reply = reply("其他", corr=[(None, None)])
        self.run_([task(1)], [tag(B + timedelta(minutes=30), said="另一件事不对"), self.COVER])
        c = cards()[0]
        self.assertTrue(c["first_try"])
        self.assertEqual((c["corrections"], c["corrections_seen"], c["steps"]), ([], 1, {}))

    def test_one_sentence_one_task(self):
        """同频道两件活窗口重叠，一句纠正只归一件，一次问一组。"""
        self.reply = {"tasks": [{"i": 0, "kind": "改代码", "reworks": []}, {"i": 1, "kind": "视频画图", "reworks": []}],
                      "corrections": [{"i": 0, "task": 1, "step": "成品质量"}]}
        self.run_([task(1), task(2)], [tag(E + timedelta(hours=1), said="画面太糙"), self.COVER])
        by = {c["id"]: c for c in cards()}
        self.assertEqual(len(self.asked), 1)
        self.assertTrue(by[1]["first_try"])
        self.assertEqual([x["said"] for x in by[2]["corrections"]], ["画面太糙"])
        self.assertEqual(sum(len(c["corrections"]) for c in by.values()), 1)

    def test_claimed_sentence_not_reused(self):
        self.reply = reply(corr=[(0, "漏项")])
        t1 = tag(E + timedelta(hours=1), said="漏了一项")
        self.run_([task(1)], [t1, self.COVER])
        self.reply = reply()
        self.run_([task(1), task(2)], [t1, self.COVER])
        self.assertEqual({c["id"]: len(c["corrections"]) for c in cards()}, {1: 1, 2: 0})
        self.assertNotIn("漏了一项", self.asked[-1])

    def test_pure_chase_has_no_step(self):
        self.reply = reply(corr=[(0, None)])
        self.run_([task(1)], [tag(E + timedelta(minutes=5), said="什么进度了"), self.COVER])
        c = cards()[0]
        self.assertEqual((c["first_try"], c["steps"], c["corrections"][0]["step"]), (False, {}, None))

    def test_quote_stripped(self):
        self.reply = reply(corr=[(0, "漏项")])
        q = "[replying to Claude橘: 很长的 bot 话]\n少了一块"
        self.run_([task(1)], [tag(E + timedelta(hours=1), said=q), self.COVER])
        self.assertEqual([x["said"] for x in cards()[0]["corrections"]], ["少了一块"])
        self.assertNotIn("bot 话", self.asked[0])

    CUT = "[replying to Claude橘: 截断的 bot 话没有结尾"  # tags 里引用块被截在 200 字：没有「]\\n」，用户的话没存下来

    def push_turn(self, t, nxt, end):
        """score_night.turns 配出的一轮：下一句 nxt（push.jsonl 里最多 600 字）、下一句的时刻 end（epoch）。"""
        return {"key": CHAT, "t": t.strftime(FMT), "next": nxt, "end": end.timestamp()}

    def recovered(self, turn, discord=None):
        """tags 里一句截断的纠正 + 假的 turns()、假的 Discord，跑一遍；返回成绩单里的纠正句和 recover 的日志。"""
        import forum_scores
        self.reply = reply(corr=[(0, "漏项")])
        t = E + timedelta(hours=1)
        ds = type("DS", (), {"said": staticmethod(lambda lo, hi, a, m, **kw: discord(lo, hi, kw) if discord else [])})
        logs = []
        write(DONE, [task(1)])
        write(scorecard.TAGS, [tag(t, said=self.CUT), self.COVER])
        with patch.object(scorecard, "ask", self.fake), patch("score_night.turns", lambda s: [turn(t)] if turn else []), \
                patch.object(forum_scores, "wiki_module", lambda n: ds):
            scorecard.run(log=logs.append)
        return [x["said"] for x in cards()[0]["corrections"]] if cards() else None, logs

    def test_cut_quote_recovered_from_push(self):
        said, logs = self.recovered(lambda t: self.push_turn(t, "[replying to Claude橘: 很长的 bot 话]\n少了一块", t + timedelta(minutes=1)))
        self.assertEqual(said, ["少了一块"])
        self.assertTrue(any("从推送记录找回 1、从 Discord 找回 0、没找回 0" in m for m in logs))

    def test_cut_quote_recovered_from_discord(self):
        """push 里引用块超 600 字也没收尾：按下一句的时刻到 Discord 频道取那条用户消息，取离时刻最近的一条。"""
        got = []

        def discord(lo, hi, kw):
            got.append((hi - lo, kw["only"]))
            end = (lo + hi) / 2
            return [type("M", (), {"ts": end + 20, "text": "远的"}), type("M", (), {"ts": end + 2, "text": " 少了一块 "})]
        said, logs = self.recovered(lambda t: self.push_turn(t, "[replying to Claude橘: " + "长" * 600, t + timedelta(minutes=1)), discord)
        self.assertEqual(said, ["少了一块"])
        self.assertEqual(got, [(2 * scorecard.NEAR, ["1"])])
        self.assertTrue(any("从 Discord 找回 1、没找回 0" in m for m in logs))

    def test_cut_quote_lost_not_judged(self):
        """推送记录里没有这轮、或 Discord 里取不到：不判，日志写明几句没找回。"""
        said, logs = self.recovered(None)
        self.assertEqual(said, [])  # 这句没发给模型，成绩单里没有纠正
        self.assertTrue(any("没找回 1" in m for m in logs))

    def test_correction_outside_window_not_sent(self):
        late = tag(E + timedelta(hours=2, minutes=1), said="太晚的话")
        early = tag(B - timedelta(minutes=1), said="交接前的话")
        other = tag(E, key="discord:2", said="别的频道")
        not_corr = tag(E, corrected=False, said="好的")
        cover = tag(E + timedelta(hours=4), key="discord:other", corrected=False)
        self.run_([task(1)], [late, early, other, not_corr, cover])
        c = cards()[0]
        self.assertTrue(c["first_try"])
        self.assertEqual(c["corrections_seen"], 0)
        for s in ("太晚的话", "交接前的话", "别的频道", "好的"):
            self.assertNotIn(s, self.asked[0])

    def test_window_not_covered_yet(self):
        early_cover = tag(E + timedelta(hours=2) - timedelta(seconds=1), key="discord:other", corrected=False)
        new, failed = self.run_([task(1)], [early_cover])
        self.assertEqual((new, failed, self.asked), ([], [], []))
        self.assertFalse(scorecard.CARDS.exists())

    def test_existing_card_not_recomputed(self):
        self.run_([task(1)], [self.COVER])
        self.assertEqual(len(self.asked), 1)
        new, failed = self.run_([task(1)], [self.COVER])
        self.assertEqual((new, failed, len(self.asked)), ([], [], 1))
        self.assertEqual(len(cards()), 1)

    def test_incomplete_group_is_retried_without_partial_cards(self):
        tasks = [task(1), task(2, reject_reasons=["少了测试"])]
        tags = [tag(E), self.COVER]
        self.reply = reply(corr=[(0, "漏项")])
        for missing in ("task", "rework"):
            with self.subTest(missing=missing):
                self.assertEqual(self.run_(tasks, tags), ([], [1, 2]))
                self.assertEqual(cards(), [])
            if missing == "task":
                self.reply["tasks"].append({"i": 1, "kind": "改代码", "reworks": []})
        self.reply["tasks"][1]["reworks"] = [{"i": 0, "step": "漏项"}]
        new, failed = self.run_(tasks, tags)
        self.assertEqual(([c["id"] for c in new], failed), ([1, 2], []))
        self.assertEqual(cards()[1]["steps"], {"漏项": 1})

    def test_ask_error_goes_failed(self):
        self.reply = RuntimeError("号池不通")
        new, failed = self.run_([task(7)], [self.COVER])
        self.assertEqual((new, failed), ([], [7]))
        self.assertFalse(scorecard.CARDS.exists())

    def test_feed_votes_fail_once_per_memory(self):
        import memvote
        rows = [{**tag(B + timedelta(minutes=5), key="ws1", corrected=False), "cited": ["a#1", "b#2"]},
                {**tag(B + timedelta(minutes=9), key="ws1", corrected=False), "cited": ["a#1"]},
                {**tag(B + timedelta(minutes=20), key="ws1", corrected=True), "cited": ["c#3"]},  # 这轮已记过失败
                {**tag(B + timedelta(minutes=21), key="ws1", corrected=False), "cited": ["c#3", "d#4"]},
                {**tag(B + timedelta(minutes=5), key="ws2", corrected=False), "cited": ["z#9"]},  # 别的工作区
                {**tag(E + timedelta(minutes=5), key="ws1", corrected=False), "cited": ["y#8"]}]  # 收口后
        write(scorecard.TAGS, rows)
        good = {"id": 1, "ws": "ws1", "bound": B.strftime(FMT), "accepted": E.strftime(FMT), "corrections": []}
        bad = {**good, "id": 2, "corrections": [{"t": E.strftime(FMT), "said": "不对", "step": "漏项"}]}
        self.assertEqual(scorecard.feed_votes([good, bad], dry=True), [(2, ["a#1", "b#2", "d#4"])])
        self.assertFalse(memvote.VOTES.exists())
        scorecard.feed_votes([good, bad])
        got = [(r["id"], r["vote"], r.get("corrected")) for r in memvote._recs(memvote.VOTES)]
        self.assertEqual(got, [("a#1", -1, True), ("b#2", -1, True), ("d#4", -1, True)])

    def test_lessons_two_in_two_weeks(self):
        wiki = Path(os.environ["GATE_WIKI"])
        page = wiki / "rules" / "rule-candidates-recurrence.md"
        page.parent.mkdir(parents=True, exist_ok=True)
        page.write_text("# 教训\n## 现状\n- x\n## 关键事实\n- 经验：旧的\n  - 11-01 旧证据\n## 历史\n- h\n", encoding="utf-8")
        now = datetime(2026, 12, 10, 12, 0)

        def c(i, days, said, kind="视频画图", step="成品质量"):
            acc = now - timedelta(days=days)
            return {"id": i, "kind": kind, "steps": {step: 1}, "first_try": False, "accepted": acc.strftime(FMT),
                    "corrections": [{"t": acc.strftime(FMT), "said": said, "step": step}], "rework_why": []}
        asked = []

        def fake(prompt, label):
            asked.append(prompt)
            return {"内容": "先看成片再交", "场景": "交视频前"}
        cs = [c(1, 3, "画面太糙"), c(2, 5, "人物不像立绘"), c(3, 20, "太早的"), c(4, 2, "漏项了", "改代码", "漏项")]
        with patch.object(scorecard, "ask", fake):
            out = scorecard.lessons(cs, now, log=lambda m: None)
        self.assertEqual([(k, s, ids) for k, s, _, ids in out], [("视频画图", "成品质量", [1, 2])])  # 20 天前的、只栽一次的不算
        t = page.read_text(encoding="utf-8").split("\n")
        i = t.index("- 经验：先看成片再交（场景：交视频前）")
        self.assertEqual(t[i + 1:i + 3], ["  - 12-07 任务#1「画面太糙」", "  - 12-05 任务#2「人物不像立绘」"])
        self.assertLess(t.index("## 关键事实"), i)
        self.assertLess(i, t.index("## 历史"))
        self.assertIn("画面太糙", asked[0])
        self.assertNotIn("太早的", asked[0])
        # 再来一件同类同步：不重起、不再问模型，只在那条下面加证据；再跑一遍不重复
        cs.append(c(5, 1, "还是糙"))
        with patch.object(scorecard, "ask", fake):
            scorecard.lessons(cs, now, log=lambda m: None)
            scorecard.lessons(cs, now, log=lambda m: None)
        t = page.read_text(encoding="utf-8").split("\n")
        self.assertEqual(len(asked), 1)
        self.assertEqual(sum(1 for x in t if x.startswith("- 经验：先看成片")), 1)
        self.assertEqual(t[i + 3], "  - 12-09 任务#5「还是糙」")
        self.assertEqual(sum(1 for x in t if "任务#5" in x), 1)

    def test_week_line(self):
        def c(i, acc, first, kind="改代码", steps=None):
            return {"id": i, "accepted": acc.strftime(FMT), "first_try": first, "kind": kind, "steps": steps or {}}
        now = datetime(2026, 12, 9, 15, 0)  # 周三；上周 11-30 ~ 12-06，再前一周 11-23 ~ 11-29
        cs = [c(1, datetime(2026, 11, 30, 9), True), c(2, datetime(2026, 12, 3, 9), False, "视频画图", {"成品质量": 1}),
              c(3, datetime(2026, 12, 5, 9), False, "视频画图", {"成品质量": 1, "漏项": 1}),
              c(4, datetime(2026, 12, 6, 9), True), c(5, datetime(2026, 12, 8, 9), False, "方案", {"做法选错": 1}),  # 本周，不算
              c(6, datetime(2026, 11, 25, 9), True), c(7, datetime(2026, 11, 26, 9), False, "文案", {"漏项": 1})]
        line = scorecard.week_line(cs, now)
        self.assertIn("上周 50%（4 件）", line)
        self.assertIn("再前一周 50%（2 件）", line)
        self.assertIn("视频画图栽在成品质量（2件）", line)
        self.assertNotIn("方案", line)
        s = scorecard.summary(cs, now)
        self.assertEqual((s["all"]["n"], s["week"]["n"], s["prev_week"]["n"]), (7, 4, 2))  # 滚动 7 天：12-02~12-09 含 2、3、4、5；11-25 15:00~12-02 含 1、7


if __name__ == "__main__":
    unittest.main()
