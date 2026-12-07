"""#2303/#2505：用户新原话按时间接进原话节、标「和前面各句一起算」；别的频道的话随转话导入；5 分钟没回执就催。"""
import os, sys, tempfile, time, unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import _source  # noqa: E402

AUTO = """# 论坛第二轮：③达线就全库重做（约 3 小时）

## 用户原话

zuiho_kai（12-03 11:44，原样）：
<!-- message-body -->
> 做，十分钟

## 转交结果
"""

PLAIN = """# 修画像

## 用户原话
- 12-03 17:3x「说过要的，说了很多次了，你看看」

## 交回骨架
"""


class PromoteTest(unittest.TestCase):
    def setUp(self):
        self.d = tempfile.mkdtemp()

    def write(self, name, text):
        p = Path(self.d, name)
        p.write_text(text, encoding="utf-8")
        return str(p)

    def test_auto_handoff_new_words_on_top_and_goal_marked(self):
        p = self.write("handoff-auto-1.md", AUTO)
        self.assertEqual(_source.promote(p, [("12-03 14:17", "差不多就测一下", "")]), 1)
        self.assertEqual(_source.promote(p, [("12-03 17:27", "10分钟，快速测试", "")]), 1)
        self.assertEqual(_source.promote(p, [("12-03 17:27", "10分钟，快速测试", "")]), 0)  # 不重复插
        t = Path(p).read_text(encoding="utf-8")
        self.assertEqual(t.count(_source.GOAL_CHANGED), 1)
        self.assertIn("最近一次 12-03 17:27", t)
        self.assertLess(t.index("做，十分钟"), t.index("差不多就测一下"))  # 按时间，旧的不被盖
        self.assertLess(t.index("差不多就测一下"), t.index("快速测试"))
        self.assertLess(t.index(_source.GOAL_CHANGED), t.index("## 用户原话"))
        self.assertNotIn("照新原话做", t)
        self.assertIn("每一句都还有效", t)
        words = [w for _, w in _source._auto_quotes(p)]
        self.assertEqual(words, ["做，十分钟", "差不多就测一下", "10分钟，快速测试"])

    def test_plain_handoff_list_item_and_other_channel(self):
        p = self.write("h.md", PLAIN)
        _source.promote(p, [("12-03 17:44", "同频道的给工作区的", "discord:9")])
        t = Path(p).read_text(encoding="utf-8")
        self.assertIn(f"- 12-03 17:44（{_source._NEW_TAG}，别的频道 discord:9）「同频道的给工作区的」", t)
        self.assertLess(t.index("说过要的"), t.index("同频道的给工作区的"))
        self.assertTrue(any("同频道的给工作区的" in i for i in _source._handoff_quote_items(p)[0]))

    def test_no_quote_section_untouched(self):
        p = self.write("x.md", "# 标题\n\n正文\n")
        self.assertEqual(_source.promote(p, [("12-03 10:00", "新话", "")]), 0)
        self.assertEqual(Path(p).read_text(encoding="utf-8"), "# 标题\n\n正文\n")

    def test_caller_chat_only_when_other_channel(self):
        with mock.patch.dict(os.environ, {"CC_SESSION_KEY": "discord:1:u"}):
            self.assertEqual(_source._caller_chat("discord:1"), "")
            self.assertEqual(_source._caller_chat("discord:2"), "discord:1")

    def _append(self, other_msgs, own_msgs, cite):
        p = self.write("handoff-auto-2.md", AUTO)
        dump = Path(_source.dump_path(p))
        dump.write_text("# 讨论原文\n\n", encoding="utf-8")
        old = time.time() - 60
        os.utime(dump, (old, old))

        def hist(chat, project, start):
            return (other_msgs if chat == "discord:2" else own_msgs), set()
        with mock.patch.dict(os.environ, {"CC_SESSION_KEY": "discord:2"}), mock.patch.object(_source, "_history", hist):
            got = _source.append_new(p, "discord:1", "p", cite=cite)
        return p, dump, got

    def test_other_channel_only_cited_words_imported(self):
        now = time.strftime("%Y-%m-%dT%H:%M:%S")
        p, dump, got = self._append([(now, "zuiho_kai", "agentm 那个 git 授权"), (now, "zuiho_kai", "论坛那件先快测十分钟")], [],
                                    "用户在秘书频道说「论坛那件先快测十分钟」")
        self.assertEqual([t for _, _, t in got], ["论坛那件先快测十分钟"])
        t = Path(p).read_text(encoding="utf-8")
        self.assertIn("别的频道 discord:2", t)
        self.assertNotIn("agentm", t + dump.read_text(encoding="utf-8"))  # 没引的别的话题不进（用户 17:47）

    def test_same_channel_uncited_not_promoted(self):
        now = time.strftime("%Y-%m-%dT%H:%M:%S")
        p, dump, got = self._append([], [(now, "zuiho_kai", "隔壁 agentm 的 git 授权"), (now, "zuiho_kai", "差不多就测一下")],
                                    "用户 14:17「差不多就测一下」")
        self.assertEqual(len(got), 2)  # 讨论原文照旧全导
        top = Path(p).read_text(encoding="utf-8").split("## 转交结果")[0]
        self.assertIn("差不多就测一下", top)
        self.assertNotIn("agentm", top)
        self.assertIn(_source.GOAL_CHANGED, top)

    def test_cited(self):
        self.assertTrue(_source.cited("[回复 橘：好的] 差不多就测一下，不要", "「差不多就测一下」"))
        self.assertFalse(_source.cited("几个事情什么进展", "「差不多就测一下」"))


class AckTest(unittest.TestCase):
    def test_due_only_without_progress_after_forward(self):
        import _ack
        it = {"id": 7, "ws": "discord:w1", "progress_at": 100}
        with mock.patch.object(_ack.board, "item_by_id", return_value=it):
            self.assertTrue(_ack.due(7, 200, "discord:w1"))
            self.assertFalse(_ack.due(7, 50, "discord:w1"))
            self.assertFalse(_ack.due(7, 200, "discord:w2"))  # 换了工作区不催
        with mock.patch.object(_ack.board, "item_by_id", return_value={**it, "paused": True}):
            self.assertFalse(_ack.due(7, 200, "discord:w1"))

    def test_check_nags_workspace(self):
        import _ack
        with mock.patch.object(_ack, "due", return_value=True), mock.patch.object(_ack.subprocess, "run") as run:
            run.return_value.returncode = 0
            self.assertEqual(_ack.check(7, 1, "w1", "proj", "/h.md"), 0)
        args = run.call_args[0][0]
        self.assertIn("--inject-if-busy", args)
        self.assertIn("discord:w1", args)
        self.assertIn("ws-up --notes /h.md", args[-1])


if __name__ == "__main__":
    unittest.main()


class TitleMentionsQuoteSection(unittest.TestCase):
    """#2505：标题里含「用户原话」时，新话也要进「## 用户原话」节，不插到标题下面。"""

    def test_title_with_section_name(self):
        d = tempfile.mkdtemp()
        p = Path(d, "handoff-auto-2.md")
        p.write_text("# 修根因：用户原话传偏\n\n## 用户原话\n\nzuiho_kai（12-07 17:53，原样）：\n"
                     + _source.AUTO_BODY + "\n> 我们要修问题\n\n## 交回骨架\nx\n", encoding="utf-8")
        self.assertEqual(_source.promote(str(p), [("12-07 17:59", "对的", "")]), 1)
        t = p.read_text(encoding="utf-8")
        self.assertLess(t.index("## 用户原话"), t.index("对的"))
        self.assertLess(t.index("我们要修问题"), t.index("对的"))
        self.assertLess(t.index("对的"), t.index("## 交回骨架"))
        self.assertEqual([w for _, w in _source._auto_quotes(str(p))], ["我们要修问题", "对的"])
