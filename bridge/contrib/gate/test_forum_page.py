"""记忆论坛页的帖子标题（forum_page.title_of）、楼层帖一楼标题重算（forum_threads.title_for）、全量论坛的搜索和分页（forum_page.page）：python3 -I contrib/gate/test_forum_page.py"""
import sys, tempfile, unittest
from unittest import mock
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import forum_page, forum_threads  # noqa: E402


class Title(unittest.TestCase):
    def test_no_break_inside_brackets_or_quotes(self):  # #1187：括号、引号里的句号不断开
        self.assertEqual(forum_page.title_of("- 发版用（先合 main。再打 tag）流水线。后面是正文"),
                         ("发版用（先合 main。再打 tag）流水线", "后面是正文"))
        self.assertEqual(forum_page.title_of("- 用户说「别停。继续」然后走了。第二句"), ("用户说「别停。继续」然后走了", "第二句"))

    def test_no_break_in_url_or_time(self):
        self.assertEqual(forum_page.title_of("- 看 https://x.com/a 的时间 09:30。后面"), ("看 https://x.com/a 的时间 09:30", "后面"))

    def test_long_head_without_break_stays_whole(self):  # 用户定「标题不要截断」：找不到括号外断点整句当标题
        t = "很长" * 40
        self.assertEqual(forum_page.title_of(f"- 「{t}，里面」"), (f"「{t}，里面」", ""))

    def test_thread_title_cut_from_floor_text_is_recomputed(self):
        line = "- 发版用（先合 main。再打 tag）流水线。后面是正文"
        self.assertEqual(forum_threads.title_for({"title": "发版用（先合 main"}, line), "发版用（先合 main。再打 tag）流水线")
        self.assertEqual(forum_threads.title_for({"title": "发版怎么走？"}, line), "发版怎么走？")  # 模型起的问句原样留


class Words(unittest.TestCase):  # 用户 11-30「InferRSI 命中 rsi，version 不命中」
    def test_camel_and_hyphen_split(self):
        self.assertIn("rsi", forum_page.words("InferRSI 仓库"))
        self.assertIn("rsi", forum_page.words("rsi-diffusion-refs"))
        self.assertIn("inferrsi", forum_page.words("InferRSI"))
        self.assertNotIn("rsi", forum_page.words("version 号"))
        self.assertIn("h3", forum_page.words("MiniMax H3 视频"))

    def test_query_toks(self):
        self.assertEqual(forum_page.query_toks("#1a2B RSI，发版"), [("id", "1a2b"), ("w", "rsi"), ("s", "发版")])


PAGES = {
    "log.md": "# 日志\n\n- 11-30 rsi 这一行在顶层操作记录里，不是记忆页。\n",
    "README.md": "# 首页\n",
    "refs/README.md": "# 参考\n\n- refs 首页这一行讲的是 rsi 目录说明。\n",
    "refs/infer-rsi.md": "# infer-rsi（推理调度 RSI）\n\n- 第一条讲调度队列的经验，长度够长。\n- 另一条讲 InferRSI 的结果很好，留出题快了。\n",
    "refs/version.md": "---\ndescription: rsi 页描述里的词不算\n---\n# 版本号\n\n- version 号要对齐，长度足够长一些。\n- 发版时正文里提到一次 rsi 就算正文命中。\n",
    "refs/desc-only.md": "---\ndescription: rsi 只在页描述\n---\n# 描述页\n\n- 这一页正文里完全没有那个词，只在描述里。\n",
    "refs/rsi-paper/notes.md": "# 论文笔记\n\n- 目录名带 rsi 但没 README，不算记忆页这一行。\n",
}


class FullForum(unittest.TestCase):
    """全量论坛：没归帖的行一页一帖，搜索按整词、标题 > 正文，页路径和页描述不算，分页和 t= 取整帖。"""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        root = Path(self.tmp.name)
        for rel, text in PAGES.items():
            (root / rel).parent.mkdir(parents=True, exist_ok=True)
            (root / rel).write_text(text, encoding="utf-8")
        sig = {"posts": [], "on": True, "rounds": 0, "ups": 0, "downs": 0, "cited": 0, "last_vote": 0}
        self.patches = [mock.patch.object(forum_page.fs, "WIKI", root), mock.patch.object(forum_page.fs, "roots", lambda: [root]),
                        mock.patch.object(forum_page, "EXP", root), mock.patch.object(forum_page, "data", lambda: sig),
                        mock.patch.object(forum_page, "_thread_table", dict), mock.patch.object(forum_page, "STAMP_EVERY", 0)]
        for p in self.patches:
            p.start()
        forum_page._built.clear()
        forum_page._files.clear()

    def tearDown(self):
        for p in self.patches:
            p.stop()
        forum_page._built.clear()
        forum_page._files.clear()
        self.tmp.cleanup()

    def titles(self, out):
        return [t["title"] for t in out["threads"]]

    def test_fallback_one_page_one_thread(self):
        out = forum_page.page({"limit": ["50"]})
        self.assertEqual(sorted(self.titles(out)), ["infer-rsi（推理调度 RSI）", "描述页", "版本号"])  # 顶层、README、没 README 的目录不收
        self.assertEqual(out["total_threads"], 3)
        self.assertEqual(out["total_posts"], 5)

    def test_search_whole_word_title_first(self):
        out = forum_page.page({"q": ["rsi"]})
        self.assertEqual(self.titles(out), ["infer-rsi（推理调度 RSI）", "版本号"])  # 页名命中在前；页描述不算
        self.assertEqual((out["matched_threads"], out["matched_floors"]), (2, 2))
        hits = {p["page"] + "#" + p["id"]: p for p in out["posts"]}
        first, second = out["threads"]
        self.assertEqual([hits[h]["title"] for h in first["hits"]], ["另一条讲 InferRSI 的结果很好，留出题快了"])  # 只列命中楼
        self.assertEqual(len(second["hits"]), 1)
        self.assertIn("rsi", hits[second["hits"][0]]["title"])

    def test_paging_and_whole_thread(self):
        a = forum_page.page({"q": ["rsi"], "limit": ["1"]})
        b = forum_page.page({"q": ["rsi"], "limit": ["1"], "offset": ["1"]})
        self.assertEqual((self.titles(a), a["has_more"]), (["infer-rsi（推理调度 RSI）"], True))
        self.assertEqual((self.titles(b), b["has_more"]), (["版本号"], False))
        t = forum_page.page({"q": ["rsi"], "t": [a["threads"][0]["tid"]]})
        self.assertEqual(len(t["posts"]), 2)  # 整帖两楼都给，hits 标出命中的那楼
        self.assertEqual(len(t["threads"][0]["hits"]), 1)

    def test_floor_numbers_are_thread_positions(self):
        gone = {"id": "0123456789", "title": "页里已删掉的一行 rsi", "rest": "", "page": "refs/infer-rsi.md", "page_title": "infer-rsi（推理调度 RSI）",
                "page_desc": "", "ups": 2, "downs": 0, "score": 0.5, "folded": False, "alive": False, "pushed": 3, "cited": 0, "last": 1, "voters": []}
        forum_page.data().update(posts=[gone])
        t = forum_page.page({"t": ["g" + forum_page._hid("refs/infer-rsi.md")]})
        self.assertEqual(sorted(p["floor"] for p in t["posts"]), [1, 2, 3])  # 不拿行号或 10**6 哨兵当楼号（11-30 截图出过「1000000 楼」）

    def test_recent_check_skips_rescan(self):
        forum_page.page({})
        with mock.patch.object(forum_page, "STAMP_EVERY", 60), mock.patch.object(forum_page, "_stamp", side_effect=AssertionError("rescanned")):
            forum_page.page({"q": ["rsi"]})  # 5 秒内连着的请求不再走全库

    def test_rebuild_after_edit_serves_stale_then_new(self):
        forum_page.page({})
        f = Path(self.tmp.name) / "refs/desc-only.md"
        f.write_text(f.read_text(encoding="utf-8") + "- 新加一行写着 rsi，后台重建以后才搜得到。\n", encoding="utf-8")
        forum_page.page({"q": ["rsi"]})  # 旧索引先回，后台重建
        for _ in range(100):
            if not forum_page._built.get("busy"):
                break
            import time
            time.sleep(0.02)
        self.assertIn("描述页", self.titles(forum_page.page({"q": ["rsi"]})))


class Sections(unittest.TestCase):
    """读页分节：历史节的楼标 hist、排最后、不算正文楼；结论楼置顶；帖带版块、结论一句、最近日期、旧说法条数。"""
    PAGES = {
        "proj/README.md": "# proj — 项目目录说明\n",
        "proj/h3/README.md": "# H3 出视频\n",
        "proj/h3/video.md": "# H3 本机出视频\n\n## 现状\n- 11-29 重下权重以后本机能出片，每镜 77–94 秒。\n"
                            "## 关键事实\n- 11-20 批量脚本 h3batch.sh 读列表文件，一行一镜。\n"
                            "## 历史\n- 11-10 当时权重坏了，本机不能出片，记下来备查。\n",
    }

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        root = Path(self.tmp.name)
        for rel, text in self.PAGES.items():
            (root / rel).parent.mkdir(parents=True, exist_ok=True)
            (root / rel).write_text(text, encoding="utf-8")
        sig = {"posts": [], "on": True, "rounds": 0, "ups": 0, "downs": 0, "cited": 0, "last_vote": 0}
        self.concl = set()
        self.patches = [mock.patch.object(forum_page.fs, "WIKI", root), mock.patch.object(forum_page.fs, "roots", lambda: [root]),
                        mock.patch.object(forum_page, "EXP", root), mock.patch.object(forum_page, "data", lambda: sig),
                        mock.patch.object(forum_page, "_thread_table", dict), mock.patch.object(forum_page, "STAMP_EVERY", 0),
                        mock.patch.object(forum_page, "_conclusions", lambda: self.concl)]
        for p in self.patches:
            p.start()
        forum_page._built.clear()
        forum_page._files.clear()
        forum_page._btitles.clear()

    def tearDown(self):
        for p in self.patches:
            p.stop()
        forum_page._built.clear()
        forum_page._files.clear()
        forum_page._btitles.clear()
        self.tmp.cleanup()

    def whole(self):
        out = forum_page.page({"limit": ["50"]})
        th = out["threads"][0]
        return th, forum_page.page({"t": [th["tid"]]})["posts"]

    def test_history_folded_board_and_date(self):
        th, posts = self.whole()
        self.assertEqual((th["n"], th["old"]), (3, 1))
        self.assertEqual((th["board"], th["board_title"]), ("proj/h3", "H3 出视频"))
        self.assertTrue(th["date"].endswith("11-29"), th["date"])  # 楼里最新的日期（date_of 补年份）
        self.assertEqual(th["conclusion"], "")  # 还没回填结论标记
        self.assertEqual([p["hist"] for p in posts], [False, False, True])  # 历史节的楼排最后
        self.assertIn("不能出片", posts[-1]["title"])

    def test_conclusion_floor_pinned(self):
        _, posts = self.whole()
        fact = next(p for p in posts if "h3batch" in p["title"])
        old = next(p for p in posts if p["hist"])
        self.concl.update({f"{fact['page']}#{fact['id']}", f"{old['page']}#{old['id']}"})  # 历史节的结论标记不算
        forum_page._built.clear()
        th, posts = self.whole()
        self.assertTrue(posts[0]["conclusion"])
        self.assertIn("h3batch", posts[0]["title"])
        self.assertIn("h3batch", th["conclusion"])
        self.assertFalse(posts[-1]["conclusion"])

    def test_history_hits_last(self):
        out = forum_page.page({"q": ["出片"]})
        hits = {p["page"] + "#" + p["id"]: p for p in out["posts"]}
        self.assertEqual([hits[h]["hist"] for h in out["threads"][0]["hits"]], [False, True])


class DataStreaming(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)
        (self.root / "proj").mkdir()
        (self.root / "proj" / "note.md").write_text("# 笔记\n\n- 这是一条足够长的测试记忆内容。\n", encoding="utf-8")
        self.line = "- 这是一条足够长的测试记忆内容。"
        self.cid = f"proj/note.md#{forum_page._hid(self.line)}"
        self.patches = [
            mock.patch.object(forum_page.fs, "WIKI", self.root),
            mock.patch.object(forum_page.fs, "path", lambda: self.root / "scores.json"),
            mock.patch.object(forum_page, "EXP", self.root),
            mock.patch.object(forum_page, "_thread_table", dict),
            mock.patch.object(forum_page, "_ctx_dir", lambda: None),
        ]
        forum_page.fs._cache.clear()
        for p in self.patches:
            p.start()

    def tearDown(self):
        for p in self.patches:
            p.stop()
        forum_page.fs._cache.clear()
        self.tmp.cleanup()

    def test_empty_and_malformed_and_isolated_and_last_vote_without_t(self):
        import json, types

        (self.root / "push.jsonl").write_text("", encoding="utf-8")
        (self.root / "votes.jsonl").write_text("", encoding="utf-8")
        empty = forum_page.data()
        self.assertTrue(empty["on"])
        self.assertEqual((empty["rounds"], empty["ups"], empty["downs"], empty["cited"], empty["last_vote"], empty["posts"]),
                         (0, 0, 0, 0, 0, []))

        class FakeIso:
            def isolated_chat_of(self, key, ts=None):
                return key == "discord:iso"

        fake_dd = types.SimpleNamespace(isolator=lambda: FakeIso())
        pushes = [
            "{bad-json",
            json.dumps({"key": "discord:ok", "user": True, "t": "2026-12-01 10:00:00", "refs": [f"proj/note.md:3#{forum_page._hid(self.line)}"]}),
            json.dumps({"key": "discord:iso", "user": True, "t": "2026-12-01 10:05:00", "refs": [f"proj/note.md:3#{forum_page._hid(self.line)}"]}),
        ]
        votes = [
            "{bad-json",
            json.dumps({"id": self.cid, "by": "self", "voter": "a", "vote": 1, "t": "2026-12-01 11:00:00"}),
            json.dumps({"id": self.cid, "by": "outcome", "vote": -1}),  # last vote has no "t"
        ]
        (self.root / "push.jsonl").write_text("\n".join(pushes) + "\n", encoding="utf-8")
        (self.root / "votes.jsonl").write_text("\n".join(votes) + "\n", encoding="utf-8")

        with mock.patch.dict(sys.modules, {"datadir": fake_dd}):
            out = forum_page.data()
        self.assertEqual(out["rounds"], 2)  # malformed line skipped; isolated push still counts as a round
        self.assertEqual(out["cited"], 1)
        self.assertEqual(out["last_vote"], 0)
        self.assertEqual(len(out["posts"]), 1)
        p = out["posts"][0]
        self.assertEqual((p["pushed"], p["cited"], p["last"]), (1, 1, forum_page.epoch("2026-12-01 11:00:00")))
        self.assertEqual(p["voters"], [{"who": "self:a", "n": 1}, {"who": "outcome", "n": 1}])

        self.assertEqual(len(list(forum_page._iter_jl(self.root / "votes.jsonl"))), 2)

        # When the last vote has "t", last_vote matches its epoch
        votes.append(json.dumps({"id": self.cid, "by": "self", "voter": "b", "vote": 1, "t": "2026-12-02 12:30:00"}))
        (self.root / "votes.jsonl").write_text("\n".join(votes) + "\n", encoding="utf-8")
        with mock.patch.dict(sys.modules, {"datadir": fake_dd}):
            out2 = forum_page.data()
        self.assertEqual(out2["last_vote"], forum_page.epoch("2026-12-02 12:30:00"))
        self.assertEqual(out2["cited"], 2)

    def test_invalid_utf8_raises(self):
        (self.root / "push.jsonl").write_bytes(b'{"key": "bad\xffkey"}\n')
        with self.assertRaises(UnicodeDecodeError):
            forum_page.data()

    def test_line_separator_inside_string_keeps_record(self):
        import json
        rec = {"q": "a\u2028b", "user": True, "refs": [f"proj/note.md:3#{forum_page._hid(self.line)}"]}
        (self.root / "push.jsonl").write_text(json.dumps(rec, ensure_ascii=False) + "\n", encoding="utf-8")
        out = forum_page.data()
        self.assertEqual((out["rounds"], out["posts"][0]["pushed"]), (1, 1))

    def test_data_streams_large_logs_without_read_text(self):
        import json, tracemalloc

        push_path = self.root / "push.jsonl"
        votes_path = self.root / "votes.jsonl"
        pad = " " * 1000
        with open(push_path, "w", encoding="utf-8") as fh:
            for i in range(6000):
                fh.write(json.dumps({"key": "discord:ok", "user": i == 0, "t": "2026-12-01 10:00:00",
                                     "refs": [f"proj/note.md:3#{forum_page._hid(self.line)}"] if i == 0 else []}) + pad + "\n")
        with open(votes_path, "w", encoding="utf-8") as fh:
            for i in range(6000):
                fh.write(json.dumps({"id": self.cid if i == 0 else "", "by": "self", "voter": "a", "vote": 1,
                                     "t": "2026-12-01 11:00:00"}) + pad + "\n")
        total_size = push_path.stat().st_size + votes_path.stat().st_size
        self.assertGreater(total_size, 12_000_000)

        orig_read_text = Path.read_text

        def forbid_log_read_text(path, *a, **kw):
            if path in (push_path, votes_path):
                raise AssertionError(f"{path.name} must be streamed, not read_text()")
            return orig_read_text(path, *a, **kw)

        forum_page.is_item("- warm up lazy ctxsvc import before measuring log streaming")
        with mock.patch.dict(sys.modules, {"datadir": None}), \
                mock.patch.object(Path, "read_text", forbid_log_read_text), \
                mock.patch.object(forum_page.fs, "tally", return_value={}):
            tracemalloc.start()
            try:
                out = forum_page.data()
                _, peak = tracemalloc.get_traced_memory()
            finally:
                tracemalloc.stop()
        self.assertEqual((out["rounds"], out["cited"], out["last_vote"]),
                         (6000, 1, forum_page.epoch("2026-12-01 11:00:00")))
        self.assertLess(peak, total_size // 6, f"peak {peak} too high for {total_size}-byte logs")


if __name__ == "__main__":
    unittest.main()
