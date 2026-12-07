"""长程目标（#2475）：交活时把这一步挂到任务板的目标条目上，这一步收口桥当场叫主角色派下一步。
来源：12-07 用户 12:25「你接着优化一项，goal」，一步做完后 28 分钟没人派下一步，15:27「你怎么忘记了你的目标goal」。
假桥和池子沿用 test_ws_up 的 FAKE_POOL。"""
import json, subprocess, sys, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import test_ws_handoff_follow_chat as _fc  # noqa: E402


class GoalTest(unittest.TestCase):
    setUp, note, handoff, items = (_fc.FollowChatTest.setUp, _fc.FollowChatTest.note,
                                   _fc.FollowChatTest.handoff, _fc.FollowChatTest.items)

    def goals(self):
        return [i for i in self.items() if i.get("goal")]

    def test_user_said_goal_makes_a_goal_and_next_step_follows_it(self):
        r = self.handoff(self.note("a", "> 你接着优化一项，goal"), "交活提速第一项", "交活提速", "test:100")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("已挂长程目标", r.stderr)
        g = self.goals()
        self.assertEqual(len(g), 1)
        step = [i for i in self.items() if not i.get("goal")][0]
        self.assertEqual(g[0]["depends_on"], [step["id"]])
        self.assertIn("goal", g[0]["what"])
        self.assertEqual(g[0]["chat"], "test:100")
        # 下一步接着上一棒（--follow）：不用再写 --goal，自动换成新一步
        r = self.handoff(self.note("b", "> 量一下下一段"), "交活提速第二项", "交活提速二", "test:100", "--follow", str(step["id"]))
        self.assertEqual(r.returncode, 0, r.stderr)
        g = self.goals()
        self.assertEqual(len(g), 1)
        new = [i for i in self.items() if not i.get("goal")][-1]
        self.assertEqual(g[0]["depends_on"], [new["id"]])
        self.assertEqual(g[0]["goal_steps"], [step["id"], new["id"]])

    def test_explicit_goal_and_none(self):
        r = self.handoff(self.note("a", "> 做个东西"), "第一项", "第一项", "test:100", "--goal", "new")
        self.assertEqual(r.returncode, 0, r.stderr)
        gid = self.goals()[0]["id"]
        r = self.handoff(self.note("b", "> 再做个东西"), "第二项", "第二项", "test:100", "--goal", str(gid))
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(len(self.goals()[0]["goal_steps"]), 2)
        r = self.handoff(self.note("c", "> 这个也 goal 一下"), "无关项", "无关项", "test:100", "--goal", "none")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(len(self.goals()[0]["goal_steps"]), 2)

    def test_plain_handoff_has_no_goal(self):
        r = self.handoff(self.note("a", "> 修个按钮"), "修按钮", "修按钮", "test:100")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.goals(), [])


if __name__ == "__main__":
    unittest.main()
