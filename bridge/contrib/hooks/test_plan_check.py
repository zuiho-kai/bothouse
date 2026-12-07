"""plan-check 离线测试（#2255）：python3 -I contrib/hooks/test_plan_check.py"""
import importlib.util, json, os, re, subprocess, sys, tempfile, unittest

HERE = os.path.dirname(os.path.abspath(__file__))
HOOK = os.path.join(HERE, "plan-check.py")
spec = importlib.util.spec_from_file_location("plan_check", HOOK)
pc = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pc)

ASK = ('[bothouse sender_id=727153614614822942 sender_name="u" platform=discord chat_id=1]\n（频道里你上次看到之后的消息）\n'
       '（可能相关的 wiki 页）\n- 某页 — 方案要先对现有功能\n\n（最新，回这条）\n'
       '（用户这条明确 @ 了你或回复了你，必须回复，不要只回 NO_REPLY。）\n'
       '[replying to 橘: 对比做完了]\n现在给个方案给我')
PLAN = "我的方案：\n\n1. **写入慢**：几批一起跑\n2. **看见写了什么**：发消息\n3. **打分**：看结果"


def turn(user, tools, reply):
    rows = [{"type": "user", "message": {"content": user}}]
    for cmd in tools:
        rows.append({"type": "assistant", "message": {"content": [{"type": "tool_use", "name": "Bash", "input": {"command": cmd}}]}})
    rows.append({"type": "assistant", "message": {"content": [{"type": "text", "text": reply}]}})
    return rows


def run(rows, **extra):
    with tempfile.TemporaryDirectory() as d:
        p = os.path.join(d, "t.jsonl")
        with open(p, "w", encoding="utf-8") as f:
            f.write("\n".join(json.dumps(r, ensure_ascii=False) for r in rows) + "\n")
        out = subprocess.run([sys.executable, "-I", HOOK], input=json.dumps(dict({"transcript_path": p}, **extra)),
                             capture_output=True, text=True).stdout
    return json.loads(out) if out.strip() else None


class T(unittest.TestCase):
    def test_plan_without_about_blocked(self):
        # 12-02 13:20：只看了定时任务、搜了用户问的那件事，就列了七条
        r = run(turn(ASK, ["bothouse cron list", "python3 ~/wiki/bin/search.py 空闲 半小时 整理"], PLAN))
        self.assertEqual(r["decision"], "block")
        self.assertIn("bothouse about", r["reason"])

    def test_about_ran_passes(self):
        self.assertIsNone(run(turn(ASK, ["bothouse about | head -80"], PLAN)))

    def test_only_once(self):
        self.assertIsNone(run(turn(ASK, [], PLAN), stop_hook_active=True))

    def test_not_asking_plan_passes(self):
        # 12:47「能不能快速，并发，批量」：不是要方案
        self.assertIsNone(run(turn(ASK.replace("现在给个方案给我", "能不能快速，并发，批量"), [], PLAN)))

    def test_one_item_passes(self):
        self.assertIsNone(run(turn(ASK, [], "就一条：1. 先清积压")))

    def test_system_and_teammate_senders_pass(self):
        timer = ASK.replace("sender_id=727153614614822942", "sender_id=timer")
        self.assertIsNone(run(turn(timer, [], PLAN)))
        mate = ASK.replace("现在给个方案给我", "【龙娘】方案我审过了，给个方案吧")
        self.assertIsNone(run(turn(mate, [], PLAN)))

    def test_system_blocks_not_read_as_user_words(self):
        # 桥块里的 wiki 推送行带「方案」，用户这句没要方案：不拦
        self.assertIsNone(run(turn(ASK.replace("现在给个方案给我", "好的"), [], PLAN)))

    def test_hook_feedback_does_not_reset_turn(self):
        rows = turn(ASK, ["bothouse about"], "先查") + [{"type": "user", "message": {"content": "Stop hook feedback: x"}},
                                                        {"type": "assistant", "message": {"content": [{"type": "text", "text": PLAN}]}}]
        self.assertIsNone(run(rows))

    def test_proposal_words_match_existing(self):
        # 和 lead/_existing.py 推「手里现成的」用同一份词：一边推、一边查
        src = open(os.path.join(HERE, "..", "lead", "_existing.py"), encoding="utf-8").read()
        m = re.search(r'^PROPOSAL = re\.compile\(r"([^"]+)"\)', src, re.M)
        self.assertEqual(m.group(1), pc.PROPOSAL.pattern)


if __name__ == "__main__":
    unittest.main()
