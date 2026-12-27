"""两次打回理由相似或交回无变化，暂停交主角色核对。"""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
# board 在 import 时就定下 DIR（BOARD_DIR）。这里只用它的纯函数，用完把模块从缓存里拿掉，
# 免得同一个 pytest 进程里 test_board.py 拿到这份、写到别的临时目录去。
os.environ.setdefault("BOARD_DIR", tempfile.mkdtemp())
import board  # noqa: E402
sys.modules.pop("board", None)


class SameReason(unittest.TestCase):
    def test_same_quote_is_same_reason(self):
        a = "打回：用户原话「三条修法都要上线」，第三条没上线"
        b = "打回：还是「三条修法都要上线！」没做到，第三条只写了文档"
        self.assertTrue(board.same_reason(a, b))

    def test_near_identical_wording_is_same_reason(self):
        a = "打回：入口自验没在用户实际用的聊天频道走一遍，要补截图"
        b = "打回：入口自验还没在用户实际用的聊天频道走一遍，请补截图"
        self.assertTrue(board.same_reason(a, b))

    def test_different_reason_is_not_same(self):
        a = "打回：用户原话「三条修法都要上线」，第三条没上线"
        b = "打回：验收标准「入口自验附截图」，交回没附截图"
        self.assertFalse(board.same_reason(a, b))

    def test_short_quotes_do_not_count(self):
        # 「视频」两个字原话里到处都有，不算引了同一句（#2167 两次打回都在改「视频」字眼）
        self.assertFalse(board.same_reason("打回：四段里「视频」改掉，换个说法再交", "打回：「视频」还在，入口自验缺第二段输出"))

    def test_ui_names_and_search_terms_are_not_the_reason(self):
        # #2221 两次打回原文：都引了界面名「你的回答」和搜索词「h3 生成视频」，依据却是两句不同的用户原话（方向还相反）
        a = ("打回：①用户原话「我们不需要很重什么注册乱七八糟的，理论上只需要那个展示，还有那个权重，还有整个UI」："
             "底部「你的回答」输入框和提交按钮还在，要去干净。④搜「h3 生成视频」同一个帖出现两次。")
        b = ("打回：①用户 12-01 14:29 原话「回答输入框可以保留」：v2 帖内页底部「你的回答」输入框被去掉了，要放回来。"
             "②搜「h3 生成视频」的结果里十三个帖有十二个写「0 个回答」。")
        self.assertFalse(board.same_reason(a, b))
        # 同一句原话再引一次，才是同一理由
        self.assertTrue(board.same_reason(b, "打回：「回答输入框可以保留」还是没做到，帖内页底部没有输入框"))


class SameReasonCli(unittest.TestCase):
    def run_reject(self, first, second, prev_handed=None):
        tmp = tempfile.mkdtemp()
        args_log = Path(tmp) / "args.txt"
        fake = Path(tmp) / "fakebridge"
        # transition 照「没有桥」答；send 记下全部参数
        fake.write_text("#!/bin/sh\n[ \"$2\" = transition ] && { echo '{\"known\":false}'; exit 0; }\n"
                        f"printf '%s\\n' \"$@\" > {args_log}\n")
        fake.chmod(0o755)
        notes = Path(tmp) / "handoff.md"
        notes.write_text("# 交接\n\n## 用户原话\n- 「三条修法都要上线」\n\n## 转交结果\n", encoding="utf-8")
        notes.with_suffix(".report.md").write_text("[report] #35 三条修法上了两条，第三条写进了文档\n细节……\n", encoding="utf-8")
        env = {k: v for k, v in os.environ.items() if not k.startswith(("CC_", "BOTHOUSE_", "GATE_"))}
        env.update(BOARD_DIR=tmp, CC_BIN=str(fake), CC_PROJECT="lead", CC_SESSION_KEY="room:chat", HOME=tmp)
        path = Path(tmp) / "board.jsonl"
        path.write_text(json.dumps({"id": 35, "what": "三条修法上线", "short": "三条修法上线", "chat": "room:chat",
                                    "ws": "room:work", "project": "lead", "where": str(notes),
                                    "returned_at": "2026-12-01T03:21:00+00:00", "reject_reasons": [first],
                                    **({"reject_handed": board._reason_norm(prev_handed)} if prev_handed else {})}) + "\n")
        p = subprocess.run([sys.executable, "-I", str(HERE / "board.py"), "reject", "35", second],
                           env=env, text=True, capture_output=True, timeout=10)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        sent = args_log.read_text(encoding="utf-8").splitlines() if args_log.exists() else []
        return p.stdout, json.loads(path.read_text()), sent

    def test_same_criterion_different_defects_go_to_lead(self):
        first = "验收标准「三条修法都要上线」，第一项的截图缺失"
        second = "验收标准「三条修法都要上线」，第三项部署没有成功"
        out, it, sent = self.run_reject(first, second, prev_handed="完全不同的上一次交回内容")
        self.assertEqual((it["ask"]["to"], it["wait_kind"], sent), ("lead", "lead", []))
        note = (Path(it["where"]).parent / "asks" / "35.md").read_text()
        for words in (first, second, "th again 35", "th ask --id 35", "handoff.report.md"):
            self.assertIn(words, note)
            self.assertIn(words, out)

    def test_same_reason_goes_to_lead(self):
        out, it, sent = self.run_reject("打回：用户原话「三条修法都要上线」，第三条没上线",
                                        "打回：「三条修法都要上线」还是没做到")
        self.assertIn("两次打回理由相似", out)
        self.assertEqual((it["ask"]["to"], it["wait_kind"], sent), ("lead", "lead", []))
        self.assertTrue(board.asking(it))
        self.assertNotIn("review_rejected", it)

    def test_different_second_reason_reroutes(self):
        # #2483（用户 12-07「自动搞，自动批，不要每次我说做」）：理由不同、交的东西也变了，不锁死、不问用户，换路接着做
        out, it, sent = self.run_reject("打回：用户原话「三条修法都要上线」，第三条没上线",
                                        "打回：验收标准「入口自验附截图」，交回没附截图", prev_handed="完全不同的上一份交回：只上了一条修法")
        self.assertIn("换路重开", out)
        self.assertNotIn("第二次退回", out)  # th no 照常重新交出
        self.assertNotIn("rework_cap", it)
        self.assertIn(board.REROUTE_WHY, it["pause_why"])
        self.assertEqual(sent, [])  # 没问用户

    def test_unchanged_report_two_rounds_goes_to_lead(self):
        # 连着两轮交回没有实质改动：暂停交主角色复核
        out, it, sent = self.run_reject("打回：用户原话「三条修法都要上线」，第三条没上线",
                                        "打回：验收标准「入口自验附截图」，交回没附截图",
                                        prev_handed="[report] #35 三条修法上了两条，第三条写进了文档\n细节……\n")
        self.assertIn("没有实质改动", out)
        self.assertTrue(it["rework_cap"])
        self.assertEqual((it["ask"]["to"], it["wait_kind"], sent), ("lead", "lead", []))

if __name__ == "__main__":
    unittest.main()
