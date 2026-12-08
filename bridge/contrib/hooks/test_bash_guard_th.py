#!/usr/bin/env python3
"""bash-guard / plan_gate 认 th 的回归：th give|again|no|say 算「已交出」（规则 9、16），th give|again 算「开做」、
th say 算转话（方案待批门）。
另查这几处给模型看的提示只教 th。载荷直接喂 bash-guard.py（DSH 形状带 dsh_turn），数据目录在临时目录里。
Run: python3 -I bridge/contrib/hooks/test_bash_guard_th.py"""
import importlib.util
import json
import os
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
GUARD = os.path.join(HERE, "bash-guard.py")
sys.path.insert(0, HERE)
import plan_gate  # noqa: E402

ASK = ("This request is from a human.\n（用户这条明确 @ 了你或回复了你，必须回复，不要只回 NO_REPLY。）\n先给个方案，我看看")


def load(name):
    spec = importlib.util.spec_from_file_location(name.replace("-", "_"), os.path.join(HERE, name + ".py"))
    m = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(m)
    return m


class Base(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.data = os.path.join(self.tmp.name, "data")
        os.makedirs(self.data)
        self.env = {k: v for k, v in os.environ.items()
                    if not k.startswith(("CC_", "BOTHOUSE_", "CONEST_", "CLAUDE_", "DSH_", "GATE_", "HOOK_"))}
        self.env.update(HOME=self.tmp.name, GATE_WIKI="off", CC_DATA_DIR=self.data, BOTHOUSE_DATA_DIR=self.data,
                        CC_SESSION_KEY="discord:chat1:u1")

    def guard(self, payload):
        r = subprocess.run([sys.executable, "-I", GUARD], input=json.dumps(payload), capture_output=True, text=True,
                           env=self.env, timeout=20)
        self.assertEqual(r.returncode, 0, r.stderr)
        hso = json.loads(r.stdout or "{}").get("hookSpecificOutput", {})
        return hso.get("permissionDecision"), hso.get("permissionDecisionReason") or "", hso.get("updatedInput")


class ChatHanded(Base):
    """规则 9：聊天频道这一轮跑满 8 步还没交出、没回话，只读查询拦；这一轮跑过 th give 等就不拦。"""

    def turn(self, handed=None):
        steps = [[{"id": f"c{i}", "name": "bash", "command": f"go test ./pkg{i}"}] for i in range(8)]
        if handed:
            steps[3] = [{"id": "c3", "name": "bash", "command": handed}]
        steps.append([{"id": "cur", "name": "bash", "command": "ls notes"}])
        return {"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_use_id": "cur", "cwd": "/tmp", "dsh": True,
                "tool_input": {"command": "ls notes"}, "dsh_turn": {"steps": steps}}

    def test_denied_when_nothing_was_handed_over(self):
        decision, reason, _ = self.guard(self.turn())
        self.assertEqual(decision, "deny")
        self.assertIn("th give --notes", reason)

    def test_th_commands_count_as_handed_over(self):
        for cmd in ('th give --notes notes/t.md --short 分页 "列表接口改分页"',
                    'th again 12 "再加一个总数字段"',
                    'th no 12 "第 2 条没过，补截图"',
                    'th say 12 "用户补了一句：先做分页"',
                    'python3 /opt/lead/th give --notes notes/t.md "列表接口改分页"',
                    'cd /work && env GATE_DIR=/opt/gate /opt/lead/th give --notes notes/t.md "列表接口改分页"',
                    'bothouse send -m "在查"'):
            self.assertNotEqual(self.guard(self.turn(cmd))[0], "deny", cmd)

    def test_th_lookalikes_do_not_count(self):
        for cmd in ('th ok 12 "1 过了"', "th", 'grep -rn "th give" notes', "cat notes/bluetooth give.md",
                    "wc -l notes/month again"):
            self.assertEqual(self.guard(self.turn(cmd))[0], "deny", cmd)


class WorkspaceGate(Base):
    """规则 16：本频道有工作区在做的活时聊天频道不起后台长命令；后台跑的是交出命令本身就不拦。"""

    def setUp(self):
        super().setUp()
        with open(os.path.join(self.data, "team_workspaces.json"), "w") as f:
            json.dump({"tasks": {"7": {"id": 7, "state": "working", "ws": "discord:ws1", "chat": "discord:chat1"}}}, f)

    def bg(self, cmd):
        return self.guard({"hook_event_name": "PreToolUse", "tool_name": "Bash", "cwd": "/tmp",
                           "tool_input": {"command": cmd, "run_in_background": True}})

    def test_background_command_denied_and_hint_teaches_th(self):
        decision, reason, _ = self.bg("timeout 600 python3 scripts/replay.py --all > /tmp/replay.log 2>&1")
        self.assertEqual(decision, "deny")
        self.assertIn('th say 7 "', reason)
        self.assertIn("th give --notes", reason)

    def test_handing_over_in_the_background_is_not_denied(self):
        for cmd in ('timeout 300 th give --notes notes/t.md "列表接口改分页" > /tmp/give.log 2>&1',
                    'timeout 300 /opt/lead/th say 7 "用户补了一句" > /tmp/say.log 2>&1'):  # 后台命令另有一条要套超时的规则
            self.assertNotEqual(self.bg(cmd)[0], "deny", cmd)


class PlanGate(Base):
    """用户要方案、还没拍板：派活拦，转话只放行叫停的。"""

    def test_regexes(self):
        blocked = ('th give --notes notes/t.md "列表接口改分页"', 'th again 12 "接着做"', '/opt/lead/th give --notes t.md "x"',
                   'python3 /opt/lead/th again 12 "接着做"', 'cd /w && th give --notes t.md "x"',
                   'th say 12 "用户补了一句：先做分页"',
                   "git commit -m x")
        allowed = ('th say 12 "停，用户要先看方案"', 'th say 12 "撤回刚才那句"',
                   'th ok 12 "1 过了"', 'th no 12 "第 2 条没过"', 'th back --id 12 --file out.md', "th",
                   'grep -rn "th give" notes', "cat notes/month give.md", "ls")
        for cmd in blocked:
            self.assertTrue(plan_gate.bash_blocked(cmd), cmd)
        for cmd in allowed:
            self.assertFalse(plan_gate.bash_blocked(cmd), cmd)

    def test_message_teaches_th(self):
        msg = plan_gate.message("先给个方案")
        self.assertIn("th say <编号>", msg)

    def test_through_bash_guard(self):
        log = os.path.join(self.tmp.name, "t.jsonl")
        with open(log, "w", encoding="utf-8") as f:
            f.write(json.dumps({"type": "user", "message": {"content": ASK}}, ensure_ascii=False) + "\n")

        def run(cmd):
            return self.guard({"hook_event_name": "PreToolUse", "tool_name": "Bash", "cwd": "/tmp", "transcript_path": log,
                               "tool_input": {"command": cmd}})
        decision, reason, _ = run('th give --notes notes/t.md "列表接口改分页"')
        self.assertEqual(decision, "deny")
        self.assertIn("用户要的是方案", reason)
        self.assertEqual(run('th say 12 "先做分页"')[0], "deny")
        self.assertNotEqual(run('th say 12 "停，等用户定方案"')[0], "deny")
        self.assertNotEqual(run('th ok 12 "1 过了"')[0], "deny")


class HintText(unittest.TestCase):
    """这几条给模型看的提示只教 th（整个目录不出现旧命令名由 core 的防回退测试查）。"""

    def test_hints_name_no_old_command(self):
        bg, drg, ctx = load("bash-guard"), load("dispatch-review-guard"), load("subagent-ctx-hook")
        hints = {"bash-guard CHAT_MSG": bg.CHAT_MSG, "dispatch-review-guard WS_GATE_MSG": drg.WS_GATE_MSG,
                 "subagent-ctx-hook CHAT_TIP": ctx.CHAT_TIP, "plan_gate.message": plan_gate.message("x")}
        for name, text in hints.items():
            self.assertRegex(text, r"\bth (give|say)\b", name)


if __name__ == "__main__":
    unittest.main()
