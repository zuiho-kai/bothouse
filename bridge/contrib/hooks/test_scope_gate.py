"""scope_gate unit tests: opt-in task/schedule creation guard (v1 and v2)."""
import json
import os
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import scope_gate as g  # noqa: E402


def transcript(*msgs):
    f = tempfile.NamedTemporaryFile("w", suffix=".jsonl", delete=False, encoding="utf-8")
    for m in msgs:
        f.write(json.dumps({"type": "user", "message": {"role": "user", "content": m}}, ensure_ascii=False) + "\n")
    f.close()
    return f.name


OWNER = ('[bothouse sender_id=1 sender_name="u" sender_is_owner=true platform=discord chat_id=9]\n材料 th give\n'
         "（最新，回这条）\n（用户这条明确 @ 了你或回复了你，必须回复，不要只回 NO_REPLY。）\n"
         "[replying to lead-bot: 方案原文 timer add]\n<@123> 仪表盘的价格和订单表对不上，修一下")
TIMER = '[bothouse sender_id=timer sender_name="timer" platform=discord chat_id=9]\n例行回看'
CRON = ('[bothouse sender_id=cron sender_name="cron" platform=discord chat_id=9]\n材料里有 th give\n'
        "（定时任务，回这条）\n例行检查：照模板写")
CRON_ASK = ('[bothouse sender_id=cron sender_name="cron" platform=discord chat_id=9]\n'
            "（定时任务，回这条）\n请把一件很小的活派给一个工作区")


class ScopeGate(unittest.TestCase):
    def decide(self, cmd, *msgs):
        return g.decide(cmd, g.trigger(transcript(*msgs)), "/tmp")

    def test_system_turn_refuses_and_gives_two_ways(self):
        for cmd in ('th give --notes /x.md "a"', 'a=$(board add "x" p s lead --short y)', 'later 12 10m "x"',
                    'B=/A/bothouse; $B timer add --at "2026-12-15T01:40" --prompt "x"', "bothouse cron add x"):
            why = self.decide(cmd, OWNER, TIMER)
            self.assertIn("不是用户发话", why or "", cmd)
            self.assertIn("th again", why)
            self.assertIn("todo.md", why)

    def test_rework_and_todo_pass(self):
        for cmd in ('th again 3014 "补一句"', 'th say 3 "x"', 'board update 3 x', 'echo "- 12-14 x" >> ~/todo.md',
                    'th back --id 3 --file r.md', 'grep -n "th give" f'):
            self.assertIsNone(self.decide(cmd, TIMER), cmd)

    def test_owner_turn_needs_the_quote(self):
        self.assertIn("得带上这句原话", self.decide('th give --notes /nope.md "修价格"', OWNER))
        ok = 'th give --short x "用户原话：仪表盘的价格和订单表对不上，修一下"'
        self.assertIsNone(self.decide(ok, OWNER))
        # Reply quote from the bot itself does not count as user's words
        self.assertIn("得带上这句原话", self.decide('th give --short x "方案原文"', OWNER))

    def test_quote_in_notes_file_relative_to_cd(self):
        d = tempfile.mkdtemp()
        with open(os.path.join(d, "task.md"), "w", encoding="utf-8") as f:
            f.write("## 用户原话\n「仪表盘的价格和订单表对不上，修一下」\n")
        self.assertIsNone(self.decide(f"cd {d} && th give --notes task.md --short x \"y\"", OWNER))

    def test_no_quote_task_refused_even_in_owner_turn(self):
        d = tempfile.mkdtemp()
        p = os.path.join(d, "t.md")
        with open(p, "w", encoding="utf-8") as f:
            f.write("# 用户原话\n（没有用户原话。来源是交回的留尾）\n仪表盘的价格和订单表对不上，修一下\n")
        self.assertIn("没有用户原话", self.decide(f'th give --notes {p} "x"', OWNER))
        with open(p, "w", encoding="utf-8") as f:
            f.write("## 用户原话\n仪表盘的价格和订单表对不上，修一下\n方案：4 件写着「这件没有用户原话」\n")
        self.assertIsNone(self.decide(f'th give --notes {p} "x"', OWNER))

    def test_long_goal_and_routine(self):
        self.assertIsNone(self.decide('th give --notes /x.md --goal 2496 "下一步"', TIMER))
        self.assertIn("不是用户发话", self.decide('th give --notes /x.md --goal none "x"', TIMER))
        self.assertIn("不是用户发话", self.decide('bothouse timer add --delay 7m --prompt "兜底"', CRON))
        self.assertIsNone(self.decide('th give --notes /x.md "派个小活"', CRON_ASK))

    def test_other_human_passes_bots_still_refused(self):
        bots = {"1000000000000000001", "1000000000000000002"}
        human = '[bothouse sender_id=2000000000000000001 sender_name="alice" platform=discord chat_id=9]\n帮我查下'
        bot = '[bothouse sender_id=1000000000000000001 sender_name="helper-bot" platform=discord chat_id=9]\n派一下'
        cmd = 'th give --notes /x.md "a"'
        self.assertIsNone(g.decide(cmd, g.trigger(transcript(human)), "/tmp", bots))
        self.assertIn("不是用户发话", g.decide(cmd, g.trigger(transcript(bot)), "/tmp", bots))
        self.assertIn("不是用户发话", g.decide(cmd, g.trigger(transcript(TIMER)), "/tmp", bots))
        self.assertFalse(g.other_human("2000000000000000001", None) and g.team_bots() is None)
        d = tempfile.mkdtemp()
        p = os.path.join(d, "t.md")
        with open(p, "w", encoding="utf-8") as f:
            f.write("（这件没有用户原话）\n")
        self.assertIn("没有用户原话", g.decide(f'th give --notes {p} "x"', g.trigger(transcript(human)), "/tmp", bots))

    def test_quoted_text_and_heredoc_are_not_commands(self):
        for cmd in ('git commit -m "feat: x\nboard goal y"', 'th ok 1 "逐条\ntimer add 过"',
                    "python3 - <<'EOF'\nlater ${a} 5\nEOF", "I=/tmp/iso.abc; $B cron add -p x"):
            self.assertEqual(g.actions(cmd), [], cmd)
        self.assertEqual(g.actions('N="$(board add x)"'), ["board add"])

    def test_opt_in_by_config_and_env(self):
        with tempfile.TemporaryDirectory() as tmp:
            d = {"cwd": tmp, "tool_input": {"command": 'th give "x"'}, "transcript_path": transcript(TIMER)}
            with patch.dict(os.environ, {}, clear=False):
                os.environ.pop("CC_PROJECT", None)
                os.environ.pop("BOTHOUSE_SCOPE_GATE_ROLES", None)
                # Disabled by default
                self.assertIsNone(g.check(d))

                # Enabled via env var for matching project
                os.environ["CC_PROJECT"] = "proj-a"
                os.environ["BOTHOUSE_SCOPE_GATE_ROLES"] = "proj-a,proj-b"
                with patch.object(g, "mode", return_value="v1"):
                    self.assertIn("不是用户发话", g.check(d))

                # Non-matching project stays disabled
                os.environ["CC_PROJECT"] = "proj-other"
                self.assertIsNone(g.check(d))

                # Enabled via <cwd>/.bothouse/scope-gate.json with custom todo_path
                os.environ.pop("BOTHOUSE_SCOPE_GATE_ROLES", None)
                cfg_dir = os.path.join(tmp, ".bothouse")
                os.makedirs(cfg_dir, exist_ok=True)
                with open(os.path.join(cfg_dir, "scope-gate.json"), "w", encoding="utf-8") as f:
                    json.dump({"enabled": True, "todo_path": "/custom/notes/todo.md"}, f)
                with patch.object(g, "mode", return_value="v1"):
                    why = g.check(d)
                    self.assertIn("不是用户发话", why or "")
                    self.assertIn("/custom/notes/todo.md", why or "")


def lines(*msgs):
    return [json.dumps({"type": "user", "message": {"role": "user", "content": m}}, ensure_ascii=False) + "\n" for m in msgs]


HANDOFF = ('[bothouse sender_id=handoff sender_name="handoff" platform=discord chat_id=9]\n'
           "## 用户原话\n- 17:50「磁盘满了要能自动清理并唤醒恢复」\n## 验收标准\n1. 盘满也能恢复")


class ScopeGateV2(unittest.TestCase):
    """v2: trace user-quote provenance with auxiliary judge."""

    def v2(self, cmd, msgs, verdict=("serve", "磁盘满了要能自动清理并唤醒恢复", "兜底定时就是这句要的"), boom=False):
        calls = []

        def judge(c, words, woke, task):
            calls.append(words)
            if boom:
                raise TimeoutError("timed out")
            return verdict
        return g.decide_v2(cmd, lines(*msgs), "/tmp", bots=set(), judge=judge), calls

    def test_task_need_in_system_turn_passes(self):
        why, calls = self.v2('bothouse cron add -p lead --cron "*/10 * * * *" --exec /x/disk_guard.sh', [HANDOFF, TIMER])
        self.assertIsNone(why)
        self.assertTrue(any("磁盘满了要能自动清理" in w for w in calls[0]))

    def test_extra_refused_without_asking_user(self):
        why, _ = self.v2('board add "judge 测试 4 条红" p s lead', [HANDOFF, TIMER], verdict=("extra", "", "顺手发现的"))
        self.assertIn("别拿去问用户", why or "")
        self.assertIn("todo.md", why)

    def test_no_user_words_refused_without_judge(self):
        why, calls = self.v2('th give --notes /x.md "a"', [TIMER])
        self.assertIn("找不到用户的原话", why or "")
        self.assertEqual(calls, [])

    def test_made_up_quote_refused(self):
        why, _ = self.v2("bothouse cron add x", [HANDOFF, TIMER], verdict=("serve", "用户说过要每小时回看", "x"))
        self.assertIn("找不到", why or "")

    def test_owner_turn_with_quote_passes_like_v1(self):
        why, calls = self.v2('th give --notes /x.md "仪表盘的价格和订单表对不上，修一下"', [OWNER])
        self.assertIsNone(why)
        self.assertEqual(calls, [])

    def test_judge_down_falls_back_to_v1(self):
        why, _ = self.v2("bothouse cron add x", [HANDOFF, TIMER], boom=True)
        self.assertIn("不是用户发话", why or "")
        self.assertIn("再跑一次", why)

    def test_tool_path_in_variable_is_seen(self):
        self.assertEqual(g.actions('BD=/a/lead/board; out=$($BD add "x" p s lead)'), ["board add"])

    def test_mode_v1_switch(self):
        d = tempfile.mkdtemp()
        old = g.MODE_FILE
        try:
            g.MODE_FILE = os.path.join(d, "mode")
            self.assertEqual(g.mode(), "v2")
            open(g.MODE_FILE, "w").write("v1\n")
            self.assertEqual(g.mode(), "v1")
        finally:
            g.MODE_FILE = old


if __name__ == "__main__":
    unittest.main()
