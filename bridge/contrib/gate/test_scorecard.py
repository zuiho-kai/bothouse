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


class T(unittest.TestCase):
    def setUp(self):
        for f in EXP.iterdir():
            f.unlink()
        DONE.unlink(missing_ok=True)
        self.asked = []
        self.reply = {"kind": "改代码", "corrections": [], "reworks": []}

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

    def test_clean_is_first_try(self):
        new, failed = self.run_([task(1)], [self.COVER])
        self.assertEqual((len(new), failed), (1, []))
        c = cards()[0]
        self.assertTrue(c["first_try"])
        self.assertEqual((c["rework"], c["corrections"], c["steps"], c["kind"]), (0, [], {}, "改代码"))
        self.assertEqual((c["bound"], c["accepted"]), (B.strftime(FMT), E.strftime(FMT)))

    def test_rework_not_first_try(self):
        self.reply = {"kind": "改代码", "corrections": [], "reworks": [{"i": 0, "step": "漏项"}]}
        self.run_([task(1, rework=1, reject_reasons=["少了测试"])], [self.COVER])
        c = cards()[0]
        self.assertFalse(c["first_try"])
        self.assertEqual((c["rework"], c["rework_why"], c["steps"]), (1, ["少了测试"], {"漏项": 1}))
        self.assertIn("少了测试", self.asked[0])

    def test_related_correction_counts(self):
        self.reply = {"kind": "视频画图", "corrections": [{"i": 0, "related": True, "step": "成品质量"}], "reworks": []}
        self.run_([task(1)], [tag(E + timedelta(hours=1), said="画面太糙"), self.COVER])
        c = cards()[0]
        self.assertFalse(c["first_try"])
        self.assertEqual([x["said"] for x in c["corrections"]], ["画面太糙"])
        self.assertEqual(c["corrections"][0]["step"], "成品质量")
        self.assertEqual((c["steps"], c["kind"]), ({"成品质量": 1}, "视频画图"))

    def test_unrelated_correction_ignored(self):
        self.reply = {"kind": "其他", "corrections": [{"i": 0, "related": False}], "reworks": []}
        self.run_([task(1)], [tag(B + timedelta(minutes=30), said="另一件事不对"), self.COVER])
        c = cards()[0]
        self.assertTrue(c["first_try"])
        self.assertEqual((c["corrections"], c["corrections_seen"], c["steps"]), ([], 1, {}))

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

    def test_ask_error_goes_failed(self):
        self.reply = RuntimeError("号池不通")
        new, failed = self.run_([task(7)], [self.COVER])
        self.assertEqual((new, failed), ([], [7]))
        self.assertFalse(scorecard.CARDS.exists())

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
