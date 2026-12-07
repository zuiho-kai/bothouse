"""帖标题、帖说明参加检索，命中帖推「帖标题：结论楼」（用户 11-30「改检索：帖标题和帖说明也参加检索」「都做」）：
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

    def test_page_representative_is_newest_current_fact(self):
        # #2542：页被整页召回时，代表行取「关键事实」里日期最新的结果行，不取 11-26 的旧口径行
        with tempfile.TemporaryDirectory() as d:
            d = Path(d)
            (d / "a").mkdir()
            (d / "a/README.md").write_text("x", encoding="utf-8")
            (d / "a/eval.md").write_text("---\nname: eval\ndescription: 记忆推送测试与召回评测口径\n---\n# 评测\n## 关键事实\n"
                                         "- 2026-11-26 241 题前 5 命中 235/241 = 97.5%\n"
                                         "- 2026-12-07 20:25 233 题四遍对照：210 / 217 / 216\n", encoding="utf-8")
            idx = search.Index(d)
            got = idx.search("记忆推送测试", k=5)
            self.assertIn("2026-12-07", got[0][2])
            self.assertNotIn("97.5%", got[0][2])
            rep = idx.representatives("记忆推送测试", [("a/eval.md", 6, "- 2026-11-26 241 题前 5 命中 235/241 = 97.5%")])
            self.assertIn("2026-12-07", rep[0][2])

    def test_fresh_result_or_correction_is_representative(self):
        # #2544：同一页 7 天内已有结果/更正行时，代表行取它，不再取 7 天前的旧待办；
        # 「更正」行本身引了「用户定」也算（12-08 的更正行就是这种）。
        import datetime
        today = datetime.date.today()
        old = (today - datetime.timedelta(days=30)).isoformat()
        new = (today - datetime.timedelta(days=1)).isoformat()
        with tempfile.TemporaryDirectory() as d:
            d = Path(d)
            (d / "a").mkdir()
            (d / "a/README.md").write_text("x", encoding="utf-8")
            (d / "a/f.md").write_text("---\nname: f\ndescription: 记忆推送\n---\n# 推送\n## 现状\n"
                                      f"- {old} 14:02 上线后自动回归：241 题前 5 命中 235/241 = 97.5%\n"
                                      f"  - 更正（{new}，较新测试结果见 new.md）：{new} 用户定：以后看新的\n"
                                      f"## 待办\n- {old} 记忆推送剩三项，用户原话「都做吧」\n", encoding="utf-8")
            idx = search.Index(d)
            rep = idx.representative("a/f.md", {})
            self.assertIn("更正", idx.lines[rep][2])
            got = idx.representatives("记忆推送", [("a/f.md", 7, f"- {old} 记忆推送剩三项，用户原话「都做吧」")])
            self.assertIn("更正", got[0][2])

    def test_page_heading_is_fallback_thread(self):
        got = [(r, n) for r, n, _ in self.idx.search("杂项")]
        self.assertEqual(sorted(got), [("ai/misc.md", 2), ("ai/misc.md", 3)])

    def test_tag_text_not_counted_in_body(self):
        # 标注里的 t编号、题述不算进一楼正文：查帖编号查不到
        self.assertEqual(self.idx.search("t0123456789"), [])

    def test_head_only_floors_capped_per_thread(self):
        # 11-30 eval-b「能不能搞搞rsi和开销降低」：50 楼的兜底帖页标题带「能不能」，帖分加到每一楼，前 20 条候选全是它。
        # 只靠帖标题进来的楼每帖最多 HEAD_ONLY_PER_THREAD 楼；正文命中的楼不限。
        with tempfile.TemporaryDirectory() as d:
            d = Path(d)
            (d / "a").mkdir()
            (d / "a/README.md").write_text("x", encoding="utf-8")
            (d / "a/big.md").write_text("# 家规能不能机判\n" + "".join(f"- 第{i}条规矩说明文字\n" for i in range(30)), encoding="utf-8")
            (d / "a/rsi.md").write_text("# 推理调度\n- rsi 开销降低了一半\n", encoding="utf-8")
            idx = search.Index(d)
            got = idx.search("能不能搞搞rsi和开销降低", k=10)
            self.assertIn(("a/rsi.md", 2), [(r, n) for r, n, _ in got])
            self.assertEqual(sum(r == "a/big.md" for r, _, _ in got), search.HEAD_ONLY_PER_THREAD + 1)  # 标题行正文命中，另外 3 楼

    def test_heads(self):
        h = self.idx.heads()
        self.assertEqual(h[("ai/h3.md", 7)], "[H3] 生视频现状 这帖管本机生视频能不能跑")
        self.assertEqual(h[("ai/h3.md", 8)], "本机 H3 生视频")
        self.assertEqual(h[("ai/misc.md", 2)], "杂项")


class Conclusion(unittest.TestCase):
    """结论 = 标了「结论」的那一楼（wiki 程序 forum_rules.TAG）；帖的 conclusion 是那楼原文。"""
    PAGE = ("# h3\n- 能出片，入口 ~/ai/h3/h3batch.sh 列表.tsv <!-- 帖 t0123456789·1楼 结论 题「标题「带引号」」 述「说明」 -->\n"
            "- 二楼 <!-- 帖 t0123456789·2楼 -->\n")

    def test_scan_sets_conclusion_text(self):
        with tempfile.TemporaryDirectory() as d:
            d = Path(d)
            (d / "ai").mkdir()
            (d / "ai/h3.md").write_text(self.PAGE, encoding="utf-8")
            with patch.object(forum_scores, "WIKI", d), patch.object(forum_scores, "roots", lambda: [d]):
                th, = forum_scores.scan()
        self.assertEqual((th["title"], th["desc"], th["conclusion"]),
                         ("标题「带引号」", "说明", "能出片，入口 ~/ai/h3/h3batch.sh 列表.tsv"))
        self.assertEqual([f["conclusion"] for f in th["floors"]], [True, False])

    def test_wiki_search_tag_reads_conclusion_tag(self):
        # wiki_search 自带一份只取题、述的正则（单独装），带「结论」的一楼也得认出题、述
        line = self.PAGE.split("\n")[1]
        m = search._TAG.search(line)
        r = forum_scores.rules.parse(line)
        self.assertEqual((m.group(1), m.group(2), m.group(3)), (r.tid, r.title, r.desc))

    def test_tag_of_keeps_conclusion_mark(self):
        th = {"tid": "t0123456789", "title": "标题", "desc": "说明"}
        tag = forum_threads.tag_of(th, {"floor": 1, "conclusion": True})
        self.assertEqual(tag, " <!-- 帖 t0123456789·1楼 结论 题「标题」 述「说明」 -->")
        self.assertEqual(forum_threads.tag_of(th, {"floor": 2}), " <!-- 帖 t0123456789·2楼 -->")

    def rows(self, th, need="批量", on_conclusion=False):
        line = "- 批量入口走常驻列表。一进程出完自动退出"
        f = {"id": "ai/h3.md#aaaaaaaaaa", "floor": 2, "conclusion": on_conclusion}
        th = dict(th, floors=[{"id": "ai/h3.md#bbbbbbbbbb", "floor": 1}, f])
        forum = type("F", (), {"floors_ranked": staticmethod(lambda th: [f]), "collapsed": staticmethod(lambda cid: False),
                               "label": staticmethod(lambda cid: "")})
        with patch.object(ctxsvc, "FORUM", forum), patch.object(ctxsvc, "_floor_line", lambda cid: (Path("/w/ai/h3.md"), 7, line)), \
                patch.object(ctxsvc, "in_history", lambda *a: False), patch.object(ctxsvc, "cred", lambda *a: ""), \
                patch.object(ctxsvc, "WIKI", Path("/w")):
            return [r["text"] for r in ctxsvc._thread_rows(th, "ai/h3.md", Path("/w"), hit=line, need=need)]

    def test_push_conclusion_and_hit_sentence(self):
        # 命中的不是结论楼：帖标题：命中那句；另：结论
        got = self.rows({"tid": "t0123456789", "title": "H3 本机出视频", "conclusion": "能出片，入口 ~/ai/h3/h3batch.sh 列表.tsv"},
                        need="自动退出")
        self.assertEqual(len(got), 1)
        self.assertIn("【帖·2楼】H3 本机出视频：一进程出完自动退出；另：能出片，入口 ~/ai/h3/h3batch.sh 列表.tsv", got[0])
        self.assertTrue(got[0].startswith("7: "))  # 编号、行号仍是命中那楼的

    def test_push_conclusion_only_when_hit_is_conclusion(self):
        got = self.rows({"tid": "t0123456789", "title": "H3 本机出视频", "conclusion": "能出片，入口 ~/ai/h3/h3batch.sh 列表.tsv"},
                        on_conclusion=True)
        self.assertIn("【帖·2楼】H3 本机出视频：能出片，入口 ~/ai/h3/h3batch.sh 列表.tsv", got[0])
        self.assertNotIn("另：", got[0])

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

            def rel(need, hits, topic, line_of, enough, judge=0):
                seen.extend(line_of(h) for h in hits)
                return hits
            with patch.object(ctxsvc, "WIKI", d), patch.object(ctxsvc, "_idx", {}), patch.object(ctxsvc, "FORUM", None), \
                    patch.object(ctxsvc, "relevant", rel), patch.object(ctxsvc, "_sec_cache", {}, create=True):
                ctxsvc.match_wiki("生视频 出片", prepared=True, need="生视频 出片")
        self.assertTrue(seen)
        self.assertFalse([x for x in seen if "不能出片" in x])
        self.assertTrue(all(x.startswith(("H3：", "[H3] 生视频现状 这帖管本机生视频能不能跑：", "本机 H3 生视频：", "杂项："))
                            for x in seen), seen)  # 重排模型看「帖标题：这一楼」


if __name__ == "__main__":
    unittest.main()
