"""scope_gate（#3045）：橘只在用户发话那一轮、带着那句原话开新活、建卡、挂定时。"""
import json
import os
import sys
import tempfile
import unittest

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
            self.assertIn("不是用户发话", g.check(d))
        finally:
            if old is not None:
                os.environ["CC_PROJECT"] = old


if __name__ == "__main__":
    unittest.main()
