"""_approve.py：用户只回「都做」时，被批的提议原文要整段进原话节、每条一行验收（#3039）。
用例照 12-14 16:00 #3039 派活单：用户只说「都做，你们分工一下」，派活单只摘了提议标题、验收往小里缩。"""
import sys, unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import _approve  # noqa: E402

P2 = ("**2. 人只管方向和品味，其余交给 agent 之间互相审。** 他们 450 次合并只有 3.6% 要人拍板。"
      "下一步要让 agent 互相审完就定，少往你那儿推。")
CHAT = ["我看有三条能直接用，一条要反着看。\n\n" + P2 + "\n\n我觉得 1 和 3 最值得先做。", "都做，你们分工一下"]

OLD_1600 = """# 新规矩先过盲测回放才入库

## 用户原话
- 12-14 用户贴英伟达 WeaveLayer 帖（「人类仅拍板 3.6%」），问「对我们启发」。
- 二号答：第 2 条「agent 互相审完就定，少往你那儿推」。
- 用户：「都做，你们分工一下」

## 验收标准
1. 统计 12-01 至今频道里「要用户拍板」的提问：总数、其中能自己定的条数。

## 停止条件
- 花费到 5 美元停。
"""

FILLED = OLD_1600.replace("- 用户：「都做，你们分工一下」", "- 用户：「都做，你们分工一下」\n被批的提议原文：\n- [P2] 二号 15:41：「" + P2 + "」").replace(
    "能自己定的条数。", "能自己定的条数。\n2. [P2] 做出互相审完就定的机制，拿统计里的例子回放，证明不再推给用户。")


class ApproveTest(unittest.TestCase):
    def test_the_1600_task_file_is_refused(self):
        why = _approve.check(OLD_1600, CHAT)
        self.assertIn("没有被批的提议原文", why)
        self.assertIn("都做，你们分工一下", why)

    def test_proposal_pasted_whole_with_an_acceptance_line_passes(self):
        self.assertEqual(_approve.check(FILLED, CHAT), "")

    def test_a_reworded_proposal_is_refused_when_the_chat_is_readable(self):
        bent = FILLED.replace("下一步要让 agent 互相审完就定", "下一步先统计推给你的有多少")
        self.assertIn("找不到一样的话", _approve.check(bent, CHAT))
        self.assertEqual(_approve.check(bent, None), "")  # 频道原文读不到只查格式

    def test_a_title_only_paste_is_refused(self):
        title = FILLED.replace("「" + P2 + "」", "「互相审完就定」")
        self.assertIn("太短", _approve.check(title, None))

    def test_a_proposal_without_its_acceptance_line_is_refused(self):
        no_line = FILLED.replace("2. [P2] 做出", "2. 做出")
        self.assertIn("没有 [P2] 的验收行", _approve.check(no_line, CHAT))

    def test_real_instructions_are_not_checked(self):
        for said in ("做个看板，延迟和命中都要", "可以，但只做第一条", "把第 2 条改成只统计"):
            self.assertEqual(_approve.check(OLD_1600.replace("都做，你们分工一下", said), CHAT), "", said)

    def test_plain_approvals_are_recognized(self):
        for said in ("都做，你们分工一下", "可以", "行吧", "<@123> 都做", "好的，就这么办", "照做"):
            self.assertTrue(_approve.approval_only(said), said)
        for said in ("先做 1", "做吧，第 3 条不要", ""):
            self.assertFalse(_approve.approval_only(said), said)


if __name__ == "__main__":
    unittest.main()
