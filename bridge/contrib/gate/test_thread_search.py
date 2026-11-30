"""帖标题、帖说明参加检索，命中帖推帖的现结论（用户 11-30「改检索：帖标题和帖说明也参加检索」「都做」）：
python3 -I contrib/gate/test_thread_search.py"""
import sys, tempfile, unittest
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import ctxsvc, forum_scores, forum_threads
import wiki_search as search

# 二楼正文里没有「生视频」，只有帖标题、帖说明里有；没归帖的页按页标题兜底
PAGE = ("---\nname: h3\ndescription: H3\n---\n# 本机 H3 生视频\n"
        "- 原版 H3 重下好了，能出片：768x448 每镜约 90 秒 <!-- 帖 t0123456789·1楼 题「[H3] 生视频现状」 述「这帖管本机生视频能不能跑」 -->\n"
        "- 批量入口走常驻列表，一进程出完自动退出 <!-- 帖 t0123456789·2楼 -->\n"
        "- 别的不相干的一行讲壁纸颜色\n")
OTHER = "# 杂项\n- 换个壁纸颜色看看\n- 今天天气不错适合出门\n"


def make(d):
    (d / "ai").mkdir()
    (d / "ai/README.md").write_text("x", encoding="utf-8")
    (d / "ai/h3.md").write_text(PAGE, encoding="utf-8")
    (d / "ai/misc.md").write_text(OTHER, encoding="utf-8")


class IndexThreadField(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.d = Path(tmp.name)
        make(self.d)
        self.idx = search.Index(self.d)

    def test_title_and_desc_bring_floors_in(self):
        got = [(r, n) for r, n, _ in self.idx.search("生视频")]
        self.assertIn(("ai/h3.md", 7), got)  # 二楼正文没有这个词，靠帖标题进来
        self.assertIn(("ai/h3.md", 6), got)

    def test_page_heading_is_fallback_thread(self):
        got = [(r, n) for r, n, _ in self.idx.search("杂项")]
        self.assertEqual(sorted(got), [("ai/misc.md", 2), ("ai/misc.md", 3)])

    def test_tag_text_not_counted_in_body(self):
        # 标注里的 t编号、题述不算进一楼正文：查帖编号查不到
        self.assertEqual(self.idx.search("t0123456789"), [])

    def test_heads(self):
        h = self.idx.heads()
        self.assertEqual(h[("ai/h3.md", 7)], "[H3] 生视频现状 这帖管本机生视频能不能跑")
        self.assertEqual(h[("ai/h3.md", 8)], "本机 H3 生视频")
        self.assertEqual(h[("ai/misc.md", 2)], "杂项")


class Conclusion(unittest.TestCase):
    LINE = "- 一楼 <!-- 帖 t0123456789·1楼 题「标题「带引号」」 述「说明」 结论「现在能出片，入口 ~/ai/h3/h3batch.sh」 -->"

    def test_tag_parses_conclusion(self):
        m = forum_scores.TAG.search(self.LINE)
        self.assertEqual(m.group(3, 4, 5), ("标题「带引号」", "说明", "现在能出片，入口 ~/ai/h3/h3batch.sh"))
        m = forum_scores.TAG.search("- 一楼 <!-- 帖 t0123456789·1楼 题「标题」 述「说明」 -->")
        self.assertEqual(m.group(3, 4, 5), ("标题", "说明", None))
        self.assertEqual(forum_scores.bare(self.LINE), "- 一楼")

    def test_tag_of_keeps_conclusion(self):
        th = {"tid": "t0123456789", "title": "标题", "desc": "说明", "conclusion": "现在能出片"}
        tag = forum_threads.tag_of(th, {"floor": 1})
        self.assertEqual(tag, " <!-- 帖 t0123456789·1楼 题「标题」 述「说明」 结论「现在能出片」 -->")
        self.assertEqual(forum_scores.TAG.search("- x" + tag).group(5), "现在能出片")
        self.assertEqual(forum_threads.tag_of(th, {"floor": 2}), " <!-- 帖 t0123456789·2楼 -->")

    def rows(self, th, need="批量"):
        line = "- 批量入口走常驻列表。一进程出完自动退出"
        f = {"id": "ai/h3.md#aaaaaaaaaa", "floor": 2}
        th = dict(th, floors=[{"id": "ai/h3.md#bbbbbbbbbb", "floor": 1}, f])
        forum = type("F", (), {"floors_ranked": staticmethod(lambda th: [f]), "collapsed": staticmethod(lambda cid: False),
                               "label": staticmethod(lambda cid: "")})
        with patch.object(ctxsvc, "FORUM", forum), patch.object(ctxsvc, "_floor_line", lambda cid: (Path("/w/ai/h3.md"), 7, line)), \
                patch.object(ctxsvc, "in_history", lambda *a: False), patch.object(ctxsvc, "cred", lambda *a: ""), \
                patch.object(ctxsvc, "WIKI", Path("/w")):
            return [r["text"] for r in ctxsvc._thread_rows(th, "ai/h3.md", Path("/w"), hit=line, need=need)]

    def test_push_conclusion_when_present(self):
        got = self.rows({"tid": "t0123456789", "title": "[H3] 生视频现状", "conclusion": "能出片，入口 ~/ai/h3/h3batch.sh 列表.tsv"})
        self.assertEqual(len(got), 1)
        self.assertIn("【帖·2楼】[H3] 生视频现状：能出片，入口 ~/ai/h3/h3batch.sh 列表.tsv", got[0])
        self.assertTrue(got[0].startswith("7: "))  # 编号、行号仍是命中那楼的

    def test_push_floor_sentence_without_conclusion(self):
        got = self.rows({"tid": "t0123456789", "title": "[H3] 生视频现状"}, need="自动退出")
        self.assertIn("【帖·2楼】[H3] 生视频现状：一进程出完自动退出", got[0])


class TitleKeepsOnePath(unittest.TestCase):
    """帖标题、楼标题允许带一个入口路径（用户 11-30 放行）：推送时第一个路径留着，后面的、哈希照样去掉。"""

    def test_scrub_keep_first_path(self):
        t = "[H3] 批量出片走 ~/ai/h3/h3batch.sh 列表.tsv，日志见 ~/ai/h3/logs/x.log，提交 3f2a9c1b8d"
        self.assertEqual(ctxsvc.scrub(t, keep_path=True), "[H3] 批量出片走 ~/ai/h3/h3batch.sh 列表.tsv，日志")
        self.assertEqual(ctxsvc.scrub(t), "[H3] 批量出片走列表.tsv，日志")  # 不留路径时照旧全去掉
        self.assertEqual(ctxsvc.scrub("[H3] 生视频现状", keep_path=True), "[H3] 生视频现状")
        self.assertEqual(ctxsvc.scrub("看 https://x.com/a/b.md 和 bridge/core/gate.go:120", keep_path=True),
                         "看 https://x.com/a/b.md 和 bridge/core/gate.go:120")  # 网址不算那一个路径

    def test_thread_row_title_keeps_path(self):
        got = Conclusion.rows(self, {"tid": "t0123456789", "title": "[H3] 批量出片入口 ~/ai/h3/h3batch.sh（日志 ~/ai/h3/logs/）"},
                              need="自动退出")
        self.assertIn("【帖·2楼】[H3] 批量出片入口 ~/ai/h3/h3batch.sh（日志）：一进程出完自动退出", got[0])

    def test_untitled_thread_floor_title_keeps_path(self):
        got = Conclusion.rows(self, {"tid": "t0123456789"}, need="自动退出")  # 没帖标题用楼标题（那楼原文）
        self.assertIn("【帖·2楼】批量入口走常驻列表。一进程出完自动退出", got[0])


class HistoryBeforeRerank(unittest.TestCase):
    """历史节的旧行在判相关之前去掉，不占 RERANK_ENOUGH 名额（11-30「h3 生视频」前两名是历史节旧行）。"""

    def test_history_lines_not_judged(self):
        with tempfile.TemporaryDirectory() as d:
            d = Path(d)
            make(d)
            (d / "ai/h3.md").write_text(PAGE + "## 历史\n- 旧：H3 删了，本机生视频不能出片\n", encoding="utf-8")
            seen = []

            def rel(need, hits, topic, line_of, enough):
                seen.extend(line_of(h) for h in hits)
                return hits
            with patch.object(ctxsvc, "WIKI", d), patch.object(ctxsvc, "_idx", {}), patch.object(ctxsvc, "FORUM", None), \
                    patch.object(ctxsvc, "relevant", rel), patch.object(ctxsvc, "_sec_cache", {}, create=True):
                ctxsvc.match_wiki("生视频 出片", prepared=True, need="生视频 出片")
        self.assertTrue(seen)
        self.assertFalse([x for x in seen if "不能出片" in x])
        self.assertTrue(all(x.startswith(("[H3] 生视频现状 这帖管本机生视频能不能跑：", "本机 H3 生视频：", "杂项："))
                            for x in seen), seen)  # 重排模型看「帖标题：这一楼」


if __name__ == "__main__":
    unittest.main()
