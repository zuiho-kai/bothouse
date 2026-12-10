#!/usr/bin/env python3
"""#3140 的回归：bash-guard 的拦下理由带 [hook-deny] 标记，聊天页靠它把「规则拦下」
和真正的工具失败分开，不再把内部规则文本当成红色错误顶在回复上。
Run: python3 -I bridge/contrib/hooks/test_bash_guard_deny_tag.py"""
import json
import os
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
GUARD = os.path.join(HERE, "bash-guard.py")


class DenyTag(unittest.TestCase):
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
        return hso.get("permissionDecision"), hso.get("permissionDecisionReason") or ""

    def test_chat_channel_denial_carries_the_hook_deny_tag(self):
        # 规则 9：聊天频道跑满 8 步还没交出，下一步只读查询被拦。
        steps = [[{"id": f"c{i}", "name": "bash", "command": f"go test ./pkg{i}"}] for i in range(8)]
        steps.append([{"id": "cur", "name": "bash", "command": "ls notes"}])
        payload = {"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_use_id": "cur", "cwd": "/tmp", "dsh": True,
                   "tool_input": {"command": "ls notes"}, "dsh_turn": {"steps": steps}}
        decision, reason = self.guard(payload)
        self.assertEqual(decision, "deny")
        self.assertTrue(reason.startswith("[hook-deny] "), f"denial reason missing the tag: {reason!r}")
        # 标记后面仍是给模型看的规则说明，两者都要在。
        self.assertIn("聊天频道", reason)


if __name__ == "__main__":
    unittest.main()
