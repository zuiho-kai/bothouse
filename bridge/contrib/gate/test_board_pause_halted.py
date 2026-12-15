"""board pause 记 halted（#2005）：python3 -I test_board_pause_halted.py
有人用 board pause 叫停的条目记 halted，桥（core/team_lead_autowake.go stopWakesLead）见到它不叫醒主角色续派；
等外部（board wait）不记，恢复后撤掉。"""
import json, os, subprocess, sys, tempfile, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
CHAT = "discord:1"


class PauseHalted(unittest.TestCase):
    def setUp(self):
        root = Path(tempfile.mkdtemp(prefix="board-halted-2005-"))
        self.state = root / "board"
        self.state.mkdir()
        (root / "setup").mkdir()
        bridge = root / "fake-bridge"  # 不碰线上桥：状态转换回「桥没记过」，别的桥命令（定时、放回）本地失败
        bridge.write_text('#!/bin/sh\n[ "$2" = transition ] && { echo \'{"known": false}\'; exit 0; }\n'
                          '[ "$2" = check ] && { echo \'{"allowed":true,"message":"current task verified"}\'; exit 0; }\nexit 1\n')
        bridge.chmod(0o755)
        self.env = {**os.environ, "BOARD_DIR": str(self.state), "GATE_SETUP_DIR": str(root / "setup"),
                    "CC_BIN": str(bridge), "CC_SESSION_KEY": CHAT, "CC_PROJECT": "maomao"}
        for k in ("CC_SESSION", "CC_DATA_DIR", "BOARD_PR_REPO"):
            self.env.pop(k, None)
        rows = [{"id": n, "what": f"活{n}", "short": f"活{n}", "who": "工作区1橘", "status": "在做", "at": "11-25 14:00",
                 "where": str(root / "x.md"), "chat": CHAT, "sk": CHAT, "dispatcher": "maomao"} for n in (7, 8)]
        (self.state / "board.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows))

    def cli(self, *args):
        return subprocess.run([sys.executable, "-I", str(HERE / "board.py"), *args],
                              env=self.env, capture_output=True, text=True, timeout=20)

    def row(self, nid):
        for l in (self.state / "board.jsonl").read_text().splitlines():
            if json.loads(l)["id"] == nid:
                return json.loads(l)

    def test_goal_owner_and_stop_survive_dispatch_and_handoff(self):
        def run(*args):
            result = self.cli(*args)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

        run('goal', '持续跟进', '--short', '跟进')
        self.assertEqual(self.row(9)['goal_owner'], 'maomao')
        run('pause', '9', '能定：先停；还缺：新消息；下一棒：负责人')
        run('goal-handoff', '9', 'other', '用户指定')
        run('update', '9', '收到进度', '-', '临时帮手')
        goal = self.row(9)
        self.assertTrue(goal['user_paused'])
        self.assertEqual(goal['goal_handoffs'][0]['from'], 'maomao')
        self.assertEqual(goal['goal_owner'], 'other')
        self.assertEqual(goal['goal_version'], 3)
        run('resume', '9')
        self.assertFalse(self.row(9)['user_paused'])
        self.assertEqual(self.row(9)['goal_version'], 4)

    def test_goal_new_step_retires_stale_question(self):
        """#3044：目标换了步骤，旧步骤待答的问题撤出待答，原文进 ask_history。"""
        rows = [json.loads(l) for l in (self.state / "board.jsonl").read_text().splitlines()]
        # 照 th ask 真写的样子：暂停原因以「等待用户答复」开头。缺了它，这条就是普通暂停，
        # 每个 board 命令顺带跑的自动收起会在暂停满 24 小时后把它收走，测试随当前时间变红。
        rows[0].update(paused="12-14 12:08", pause_why="等待用户答复：要不要换机", ask={"title": "要不要换机", "to": "user", "at": "2026-12-14T12:08:00+09:00"})
        rows.append({"id": 9, "what": "长程目标", "short": "目标", "who": "主角色", "status": "长程目标", "at": "12-14 12:00",
                     "where": "-", "chat": CHAT, "sk": CHAT, "dispatcher": "maomao", "goal": True, "goal_owner": "maomao",
                     "goal_version": 1, "depends_on": [7], "goal_steps": [7]})
        (self.state / "board.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows))
        r = self.cli("depends", "9", "8")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        old = self.row(7)
        self.assertNotIn("ask", old)
        self.assertTrue(old["halted"])
        self.assertEqual(old["ask_history"][0]["title"], "要不要换机")
        self.assertIn("已换步骤", old["ask_history"][0]["reason"])
        self.assertEqual(self.row(9)["goal_steps"], [7, 8])

    def test_board_pause_marks_halted(self):
        p = self.cli("pause", "7", "等负责人看：先别做，等他看一下。能定：先停；还缺：他的看法；下一棒：负责人")
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertTrue(self.row(7).get("halted"))
        p = self.cli("wait", "8", "下载依赖", "120")
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertTrue(self.row(8).get("paused"))
        self.assertNotIn("halted", self.row(8))
        p = self.cli("resume", "7")
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertNotIn("halted", self.row(7))


if __name__ == "__main__":
    unittest.main()
