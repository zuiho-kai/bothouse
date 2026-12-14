"""scope_gate（#3045）：橘只在用户发话那一轮、带着那句原话开新活、建卡、挂定时。"""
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
         "[replying to 橘: 方案原文 timer add]\n<@123> 盘前卡的现价和挂单表对不上，修一下")
TIMER = '[bothouse sender_id=timer sender_name="timer" platform=discord chat_id=9]\n例行回看'
CRON = ('[bothouse sender_id=cron sender_name="cron" platform=discord chat_id=9]\n材料里有 th give\n'
        "（定时任务，回这条）\n盘前判断：照模板写")
CRON_ASK = ('[bothouse sender_id=cron sender_name="cron" platform=discord chat_id=9]\n'
            "（定时任务，回这条）\n请把一件很小的活派给一个工作区")


class ScopeGate(unittest.TestCase):
    def decide(self, cmd, *msgs):
        return g.decide(cmd, g.trigger(transcript(*msgs)), "/tmp")

    def test_system_turn_refuses_and_gives_two_ways(self):
        for cmd in ('th give --notes /x.md "a"', 'a=$(board add "x" p s 橘 --short y)', 'later 12 10m "x"',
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
        self.assertIn("得带上这句原话", self.decide('th give --notes /nope.md "修现价"', OWNER))
        ok = 'th give --short x "用户原话：盘前卡的现价和挂单表对不上，修一下"'
        self.assertIsNone(self.decide(ok, OWNER))
        # 被回复那条（橘自己的话）里的字不算用户原话
        self.assertIn("得带上这句原话", self.decide('th give --short x "方案原文"', OWNER))

    def test_quote_in_notes_file_relative_to_cd(self):
        d = tempfile.mkdtemp()
        with open(os.path.join(d, "task.md"), "w", encoding="utf-8") as f:
            f.write("## 用户原话\n「盘前卡的现价和挂单表对不上，修一下」\n")
        self.assertIsNone(self.decide(f"cd {d} && th give --notes task.md --short x \"y\"", OWNER))

    def test_no_quote_task_refused_even_in_owner_turn(self):
        d = tempfile.mkdtemp()
        p = os.path.join(d, "t.md")
        with open(p, "w", encoding="utf-8") as f:
            f.write("# 用户原话\n（没有用户原话。来源是交回的留尾）\n盘前卡的现价和挂单表对不上，修一下\n")
        self.assertIn("没有用户原话", self.decide(f'th give --notes {p} "x"', OWNER))
        # 引文里提到这几个字不算
        with open(p, "w", encoding="utf-8") as f:
            f.write("## 用户原话\n盘前卡的现价和挂单表对不上，修一下\n方案：4 件写着「这件没有用户原话」\n")
        self.assertIsNone(self.decide(f'th give --notes {p} "x"', OWNER))

    def test_long_goal_and_routine(self):
        self.assertIsNone(self.decide('th give --notes /x.md --goal 2496 "下一步"', TIMER))
        self.assertIn("不是用户发话", self.decide('th give --notes /x.md --goal none "x"', TIMER))
        self.assertIn("不是用户发话", self.decide('bothouse timer add --delay 7m --prompt "兜底"', CRON))
        self.assertIsNone(self.decide('th give --notes /x.md "派个小活"', CRON_ASK))

    def test_other_human_passes_bots_still_refused(self):
        bots = {"1558553439942737962", "1579153805545574473"}
        human = '[bothouse sender_id=1498889779377602672 sender_name="zzzx0757" platform=discord chat_id=9]\n帮我查下'
        bot = '[bothouse sender_id=1558553439942737962 sender_name="鲸鱼娘" platform=discord chat_id=9]\n派一下'
        cmd = 'th give --notes /x.md "a"'
        self.assertIsNone(g.decide(cmd, g.trigger(transcript(human)), "/tmp", bots))
        self.assertIn("不是用户发话", g.decide(cmd, g.trigger(transcript(bot)), "/tmp", bots))
        self.assertIn("不是用户发话", g.decide(cmd, g.trigger(transcript(TIMER)), "/tmp", bots))
        # 名单读不到不放宽
        self.assertFalse(g.other_human("1498889779377602672", None) and g.team_bots() is None)
        # 自认没有用户原话的，别的真人那轮也拒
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

    def test_only_maomao(self):
        old = os.environ.pop("CC_PROJECT", None)
        try:
            d = {"cwd": "/Users/x/.bothouse/roles/longniang", "tool_input": {"command": 'th give "x"'},
                 "transcript_path": transcript(TIMER)}
            self.assertIsNone(g.check(d))
            d["cwd"] = "/Users/x/.bothouse/roles/maomao"
            with patch.object(g, "mode", return_value="v1"):  # v1 的拒绝文案；v2 由 ScopeGateV2 单独测
                self.assertIn("不是用户发话", g.check(d))
        finally:
            if old is not None:
                os.environ["CC_PROJECT"] = old



def lines(*msgs):
    return [json.dumps({"type": "user", "message": {"role": "user", "content": m}}, ensure_ascii=False) + "\n" for m in msgs]


HANDOFF = ('[bothouse sender_id=handoff sender_name="handoff" platform=discord chat_id=9]\n'
           "## 用户原话\n- 17:50「搞什么狗屎，炸了唤醒llm自己修啊」\n## 验收标准\n1. 盘满也叫得醒")


class ScopeGateV2(unittest.TestCase):
    """第二版：看来路（用户原话 + 判官），不看这轮谁叫醒（#3045 12-14 晚续）。"""

    def v2(self, cmd, msgs, verdict=("serve", "炸了唤醒llm自己修啊", "兜底定时就是这句要的"), boom=False):
        calls = []

        def judge(c, words, woke, task):
            calls.append(words)
            if boom:
                raise TimeoutError("timed out")
            return verdict
        return g.decide_v2(cmd, lines(*msgs), "/tmp", bots=set(), judge=judge), calls

    def test_task_need_in_system_turn_passes(self):
        why, calls = self.v2('bothouse cron add -p maomao --cron "*/10 * * * *" --exec /x/disk_guard.sh', [HANDOFF, TIMER])
        self.assertIsNone(why)
        self.assertTrue(any("炸了唤醒llm" in w for w in calls[0]))

    def test_extra_refused_without_asking_user(self):
        why, _ = self.v2('board add "judge 测试 4 条红" p s 橘', [HANDOFF, TIMER], verdict=("extra", "", "顺手发现的"))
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
        why, calls = self.v2('th give --notes /x.md "盘前卡的现价和挂单表对不上，修一下"', [OWNER])
        self.assertIsNone(why)
        self.assertEqual(calls, [])

    def test_judge_down_falls_back_to_v1(self):
        why, _ = self.v2("bothouse cron add x", [HANDOFF, TIMER], boom=True)
        self.assertIn("不是用户发话", why or "")
        self.assertIn("再跑一次", why)

    def test_tool_path_in_variable_is_seen(self):
        self.assertEqual(g.actions('BD=/a/lead/board; out=$($BD add "x" p s 橘)'), ["board add"])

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
