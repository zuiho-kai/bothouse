"""开工那一轮按活本身匹配（kickoff_query / kickoff_boiler / in_prompt）：python3 -I contrib/gate/test_ctxsvc_kickoff.py"""
import os, runpy, sys, tempfile, unittest
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import ctxsvc

HANDOFF = "# 石头短片返工\n\n## 用户原话\n- 「第一帧要能当封面，换时代别跳位」\n\n## 总目标\n铜版画质感短片返工。\n\n## 范围\n- 改：别的东西\n"


class T(unittest.TestCase):
    def test_kickoff_uses_task_and_handoff_sections(self):
        with tempfile.TemporaryDirectory() as d:
            f = Path(d) / "h.md"
            f.write_text(HANDOFF, encoding="utf-8")
            text = f"你是工作区频道里的主角色，从主频道接手一整块大活：石头短片返工（任务板 #1）。\n任务文件全文在下面（{f}）。工作区规矩：做完照交回骨架交 [report]，任务板 board update。"
            q = ctxsvc.kickoff_query(text)
            self.assertIn("石头短片返工", q)
            self.assertIn("第一帧要能当封面", q)
            self.assertIn("铜版画质感", q)
            self.assertNotIn("board update", q)  # 开工套话不进查询
            self.assertNotIn("别的东西", q)       # 只取用户原话、总目标两节
            boiler = set(ctxsvc.search.toks(ctxsvc.kickoff_boiler(text)))
            self.assertTrue(ctxsvc.in_prompt("- 做完照交回骨架交 report，任务板 board update", boiler))
            self.assertFalse(ctxsvc.in_prompt("- 做短片换时代时石头人物不跳位", boiler))

    def test_kickoff_reads_h3_goal(self):
        # 11-25 起的交接：总目标是「## 主角色的话」下面的 ###（#2245）
        h = ("# 盘前审稿修上游\n\n## 用户原话\n- 「仓位对不上」\n\n## 主角色的话（只作参考）\n\n"
             "### 总目标（橘写的，只作参考）\n盘前判断时间和引用价对齐。\n\n### 主角色写的范围\n- 改：别的东西\n")
        with tempfile.TemporaryDirectory() as d:
            f = Path(d) / "h.md"
            f.write_text(h, encoding="utf-8")
            q = ctxsvc.kickoff_query(f"从主频道接手一整块大活：盘前审稿（任务板 #2）。\n任务文件全文在下面（{f}）。")
            self.assertIn("仓位对不上", q)
            self.assertIn("引用价对齐", q)
            self.assertNotIn("别的东西", q)

    def test_kickoff_of_th(self):
        # 提示照 contrib/lead/th 的 kickoff() 生成，那边改了措辞这里会红
        gate = Path(__file__).resolve().parent
        with tempfile.TemporaryDirectory() as d:
            env = dict(GATE_DIR=str(gate), GATE_SETUP_DIR=d, BOTHOUSE_DATA_DIR=d, BOARD_DIR=d)
            with patch.dict(os.environ, env), patch.object(sys, "path", sys.path.copy()), patch.dict(sys.modules):
                kickoff = runpy.run_path(str(gate.parent / "lead" / "th"))["kickoff"]
            f = Path(d) / "task.md"
            f.write_text(HANDOFF, encoding="utf-8")
            for again in ("", "字再大一点"):
                q = ctxsvc.kickoff_query(kickoff("石头短片返工", 7, str(f), HANDOFF, again))
                self.assertIsNotNone(q)
                self.assertIn("石头短片返工", q)
                self.assertIn("第一帧要能当封面", q)
                self.assertNotIn("th back", q)
                self.assertNotIn("别的东西", q)

    def test_not_kickoff(self):
        self.assertIsNone(ctxsvc.kickoff_query("今天按钮颜色怎么定"))
        self.assertIsNone(ctxsvc.kickoff_query("任务文件全文在下面（/nonexistent/x.md）"))  # 交接文件不存在不算开工


if __name__ == "__main__":
    unittest.main()
