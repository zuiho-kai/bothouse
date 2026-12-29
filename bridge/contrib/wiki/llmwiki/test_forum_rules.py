"""forum_rules.py：记忆论坛的标注语法、楼、主题、标题、提示词、落帖、机器验（共用一份）。
Run: python3 -I bridge/contrib/wiki/llmwiki/test_forum_rules.py
"""
import hashlib
import json
import re
import sys
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import forum_rules as fr  # noqa: E402

OLD_STRICT = re.compile(r"\s*<!-- 帖 (t[0-9a-f]{10})·(\d+)楼(?: 题「(.*?)」(?= 述「| -->))?(?: 述「(.*?)」(?= -->))? -->\s*$")

PAGE = """---
name: h3
description: fixture
---
# H3 本机出视频

## 现状
- H3 原版 11-29 重下后能出片，入口 ~/ai/h3/h3batch.sh 列表.tsv，每镜 77–94 秒。
  续行：lint --wrap 拆出来的后半句跟着上一条。
- FastH3 蒸馏版本机能跑，四步出 5 秒。
- SANA-WM 只出图不出视频。

## 关键事实
- 权重在 ~/ai/h3/weights，共 41 GB，pget 下的。
- 测速基线：M3 Ultra 单镜 77 秒。
- Metal 引擎比 MPS 快 18%。

## 历史
- 11-20 以为 H3 不能出片（权重缺一块）。
"""


def lines(t=PAGE):
    return t.split("\n")


class Tag(unittest.TestCase):
    def test_parse_full_and_conclusion(self):
        line = "- 能出片。" + fr.render("t0123456789", 1, conclusion=True, title="H3 本机出视频", desc="能不能出、怎么起")
        t = fr.parse(line)
        self.assertEqual(t, fr.Tag("t0123456789", 1, True, "H3 本机出视频", "能不能出、怎么起"))
        self.assertEqual(fr.bare(line), "- 能出片。")

    def test_parse_plain_and_none(self):
        self.assertEqual(fr.parse("- x <!-- 帖 tabcdef0123·12楼 -->"), fr.Tag("tabcdef0123", 12, False, "", ""))
        self.assertIsNone(fr.parse("- 没标注的行"))
        self.assertIsNone(fr.parse("- 坏标注 <!-- 帖 txyz·1楼 -->"))

    def test_quotes_inside_title(self):
        line = "- a" + fr.render("t0123456789", 1, title="「出片」入口", desc="讲「怎么起」")
        self.assertEqual(fr.parse(line).title, "「出片」入口")
        self.assertEqual(fr.parse(line).desc, "讲「怎么起」")

    def test_old_tags_read_the_same(self):
        """改之前写的标注（没有结论标记）新正则读出来和旧正则一样。"""
        for line in ["- a <!-- 帖 t0123456789·3楼 -->", "- b <!-- 帖 t0123456789·1楼 题「H3」 述「讲 H3」 -->",
                     "- c <!-- 帖 t0123456789·1楼 题「只有题」 -->"]:
            o, n = OLD_STRICT.search(line), fr.parse(line)
            self.assertEqual((o.group(1), int(o.group(2)), o.group(3) or "", o.group(4) or ""),
                             (n.tid, n.floor, n.title, n.desc))

    def test_id_unchanged_by_tag(self):
        """楼编号按去标注的行文算：加标注、换题、加结论标记都不动编号（票不丢）。"""
        raw = "- H3 能出片。"
        want = hashlib.sha1(raw.encode()).hexdigest()[:10]
        for tag in ["", fr.render("t0123456789", 2), fr.render("t0123456789", 1, True, "H3", "述")]:
            self.assertEqual(fr.line_hash(raw + tag), want)

    def test_render_cleans(self):
        t = fr.render("t0123456789", 1, title="a --> b\n c")
        self.assertNotIn("-->", t[:-4])
        self.assertIsNotNone(fr.parse("- x" + t))

    def test_with_tag(self):
        self.assertEqual(fr.with_tag("  - a <!-- 帖 t0123456789·3楼 -->", " <!-- 帖 t0123456789·2楼 -->"),
                         "  - a <!-- 帖 t0123456789·2楼 -->")
        self.assertEqual(fr.with_tag("- a <!-- 帖 t0123456789·3楼 -->", ""), "- a")

    def test_consumers_share_one_regex(self):
        import lint
        import lossless
        self.assertIs(lint.FLOOR_TAG, fr.FLOOR_TAG)
        self.assertIs(lossless.FLOOR_TAG, fr.FLOOR_TAG)
        gate = HERE.parents[1] / "gate"
        sys.path.insert(0, str(gate))
        try:
            import forum_scores
        finally:
            sys.path.remove(str(gate))
        self.assertIs(forum_scores.TAG, fr.TAG)
        self.assertIs(forum_scores.bare, fr.bare)


class Floors(unittest.TestCase):
    def test_floors(self):
        ls = lines()
        fl = fr.floors(ls)
        heads = [ls[f["ln"]] for f in fl]
        self.assertEqual(len(fl), 7)
        self.assertTrue(heads[0].startswith("- H3 原版"))
        self.assertEqual([ls[k].strip()[:3] for k in fl[0]["kids"]], ["续行："])
        self.assertEqual([f["sec"] for f in fl], ["现状"] * 3 + ["关键事实"] * 3 + ["历史"])
        self.assertEqual([f["hist"] for f in fl], [False] * 6 + [True])

    def test_frontmatter_and_fence_skipped(self):
        ls = ["---", "name: a long name here", "---", "## 现状", "```", "- 代码块里的行不是楼哦", "```", "- 正常的一条记录"]
        self.assertEqual([ls[f["ln"]] for f in fr.floors(ls)], ["- 正常的一条记录"])

    def test_evidence_follows(self):
        ls = ["## 现状", "- 用户定：只给行标帖子。", "  - 11-07 12:00 #general「只给行标帖子和楼层」"]
        fl = fr.floors(ls)
        self.assertEqual(len(fl), 1)
        self.assertEqual(fl[0]["kids"], [2])

    def test_topic_of(self):
        have = {"ai/h3-short-video/h3-short-video.md", "ai/h3-short-video/facts.md"}
        ex = have.__contains__
        self.assertEqual(fr.topic_of("ai/h3-short-video/facts.md", ex), "ai/h3-short-video")
        self.assertEqual(fr.topic_of("ai/h3-short-video/h3-short-video.md", ex), "ai/h3-short-video")
        self.assertEqual(fr.topic_of("ai/inkling2-mac.md", ex), "ai/inkling2-mac")
        self.assertEqual(fr.topic_of("ai/other/x.md", ex), "ai/other/x")


class Titles(unittest.TestCase):
    def test_good(self):
        for t in ["H3 本机出视频", "InferRSI 仓库和 PR", "MindIE 插件 PR #83", "相关论文", "Inkling 2 Mini 本机提速", "Qwen3-30B 本地推理"]:
            self.assertEqual(fr.title_problems(t), [], t)

    def test_bad(self):
        for t in ["", "[H3] 出视频", "【RSI】论文", "H3 现在能出片吗", "11-29 重下 H3", "H3 不能出片的原因",
                  "怎么起 H3", "H3 出片。", "一个非常非常非常非常长的标题写成了一句完整的描述性句子了"]:
            self.assertTrue(fr.title_problems(t), t)


class Prompt(unittest.TestCase):
    def test_prompt_and_reply(self):
        p = fr.prompt("ai/h3-short-video", "H3 短视频",
                      [{"title": "H3 本机出视频", "conclusion": "- 能出片 <!-- 帖 t0123456789·1楼 结论 -->", "floors": 5}],
                      [{"page": "ai/h3-short-video/facts.md", "sec": "现状", "text": "- FastH3 能跑"}])
        self.assertIn("[0] H3 本机出视频", p)
        self.assertNotIn("<!--", p)
        self.assertIn("「H3 短视频」", p)
        self.assertIn("至少 3 条", p)
        got = fr.parse_reply('好的：\n{"threads":[{"thread":0,"items":[0],"conclusion":null}]}\n')
        self.assertEqual(got[0]["items"], [0])
        with self.assertRaises(ValueError):
            fr.parse_reply("不知道")


class PlaceCheck(unittest.TestCase):
    def plan(self, ls):
        fl = fr.floors(ls)
        P = "p.md"
        return [{"title": "H3 本机出视频", "desc": "本机 H3 出短视频：能不能出、怎么起、多快",
                 "floors": [(P, f["ln"]) for f in fl], "conclusion": (P, fl[0]["ln"])}]

    def test_place_then_check_ok(self):
        old = {"p.md": lines()}
        new = fr.place(old, self.plan(old["p.md"]))
        self.assertEqual(fr.check(old, new, {"p.md": "ai/h3"}), [])
        tags = [fr.parse(x) for x in new["p.md"] if fr.parse(x)]
        self.assertEqual(sorted(t.floor for t in tags), list(range(1, 8)))
        self.assertTrue(tags[0].conclusion and tags[0].title == "H3 本机出视频")
        self.assertEqual(sum(t.conclusion for t in tags), 1)
        # 续行不带标注
        self.assertTrue(new["p.md"][8].strip().startswith("续行"))
        self.assertFalse(fr.FLOOR_TAG.search(new["p.md"][8]))

    def test_old_tid_kept(self):
        old = {"p.md": lines()}
        pl = self.plan(old["p.md"])
        pl[0]["tid"] = "tabcdef0123"
        new = fr.place(old, pl)
        self.assertTrue(all(fr.parse(x).tid == "tabcdef0123" for x in new["p.md"] if fr.parse(x)))

    def test_check_catches(self):
        old = {"p.md": lines()}
        new = fr.place(old, self.plan(old["p.md"]))
        bad = {"p.md": list(new["p.md"])}
        bad["p.md"][7] = bad["p.md"][7].replace("能出片", "不能出片")
        self.assertTrue(any("行文变了" in e for e in fr.check(old, bad)))
        bad = {"p.md": list(new["p.md"])}
        bad["p.md"][9] = fr.body(bad["p.md"][9])
        self.assertTrue(any("没有合法标注" in e for e in fr.check(old, bad)))
        bad = {"p.md": list(new["p.md"])}
        bad["p.md"][8] += " <!-- 帖 t0123456789·9楼 -->"
        self.assertTrue(any("跟随行" in e for e in fr.check(old, bad)))

    def test_conclusion_in_history_rejected(self):
        old = {"p.md": lines()}
        fl = fr.floors(old["p.md"])
        pl = self.plan(old["p.md"])
        pl[0]["conclusion"] = ("p.md", fl[-1]["ln"])
        self.assertTrue(any("历史节" in e for e in fr.check(old, fr.place(old, pl))))

    def test_small_thread_and_bad_title(self):
        old = {"p.md": lines()}
        fl = fr.floors(old["p.md"])
        P = "p.md"
        pl = [{"title": "H3 本机出视频", "floors": [(P, f["ln"]) for f in fl[:5]], "conclusion": (P, fl[0]["ln"])},
              {"title": "[H3] Metal 现在快吗", "floors": [(P, f["ln"]) for f in fl[5:]], "conclusion": (P, fl[5]["ln"])}]
        errs = fr.check(old, fr.place(old, pl), {P: "ai/h3"})
        self.assertTrue(any("少于 3" in e for e in errs), errs)
        self.assertTrue(any("坏标题" in e for e in errs), errs)

    def test_cross_topic(self):
        a = ["## 现状", "- 第一条记录写在这里", "- 第二条记录写在这里", "- 第三条记录写在这里"]
        old = {"a.md": a, "b.md": list(a)}
        pl = [{"title": "某个对象", "floors": [("a.md", 1), ("a.md", 2), ("b.md", 3)], "conclusion": ("a.md", 1)},
              {"title": "另一个对象", "floors": [("b.md", 1), ("b.md", 2), ("a.md", 3)], "conclusion": ("b.md", 1)}]
        errs = fr.check(old, fr.place(old, pl), {"a.md": "x/a", "b.md": "x/b"})
        self.assertTrue(any("跨主题" in e for e in errs), errs)

    def test_tiny_topic_one_thread_ok(self):
        old = {"s.md": ["## 现状", "- 只有这一条记录而已"]}
        pl = [{"title": "小页对象", "floors": [("s.md", 1)], "conclusion": ("s.md", 1)}]
        self.assertEqual(fr.check(old, fr.place(old, pl), {"s.md": "s"}), [])

    def test_place_rejects_conclusion_outside(self):
        old = {"p.md": lines()}
        pl = self.plan(old["p.md"])
        pl[0]["conclusion"] = ("p.md", 0)
        with self.assertRaises(ValueError):
            fr.place(old, pl)


def tagged(t=PAGE, title="H3 本机出视频"):
    """整页一帖，结论 = 第一条现状楼（落帖后的样子）。"""
    ls = lines(t)
    fl = fr.floors(ls)
    return fr.place({"ai/h3.md": ls}, [{"title": title, "desc": "本机 H3", "floors": [("ai/h3.md", f["ln"]) for f in fl],
                                         "conclusion": ("ai/h3.md", fl[0]["ln"])}])["ai/h3.md"]


def no_ask(_):
    raise AssertionError("这一步不该问模型")


def reply(*threads):
    return lambda _: json.dumps({"threads": list(threads)}, ensure_ascii=False)


def insert(ls, after, text):
    k = next(i for i, x in enumerate(ls) if x.startswith(after))
    return ls[:k + 1] + [text] + ls[k + 1:], k + 1


class Plan(unittest.TestCase):
    """增量落帖 fr.plan：ingest 新行、06:00 扫尾、夜里修帖共用。"""

    def test_overturn_takes_thread_and_conclusion(self):
        ls = tagged()
        old_k = next(i for i, x in enumerate(ls) if "11-29 重下后能出片" in x)
        old = fr.parse(ls[old_k])
        self.assertTrue(old.conclusion)
        # invalidate 把旧结论行原样挪进历史节，新行写在现状
        moved = ls[old_k]
        ls = ls[:old_k] + ls[old_k + 1:]
        ls, nk = insert(ls, "## 现状", "- H3 原版 11-30 换 Metal 引擎后每镜 60 秒，入口不变。")
        ls.append(moved)
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls}, no_ask, links=[("ai/h3.md", nk, old)], mode="ingest")
        out = new["ai/h3.md"]
        t = fr.parse(out[nk])
        self.assertEqual((t.tid, t.floor, t.conclusion, t.title), (old.tid, 1, True, "H3 本机出视频"))
        h = fr.parse(out[-1])
        self.assertEqual(h.tid, old.tid)
        self.assertFalse(h.conclusion)
        self.assertEqual(rep["calls"], 0)
        self.assertEqual(fr.check({"ai/h3.md": ls}, new, {"ai/h3.md": "ai/h3"}), [])

    def test_new_line_joins_existing_thread(self):
        ls, nk = insert(tagged(), "## 关键事实", "- H3 显存峰值 48 GB，开两路会 OOM。")
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls}, reply({"thread": 0, "items": [0], "conclusion": None}), mode="ingest")
        t = fr.parse(new["ai/h3.md"][nk])
        self.assertEqual(t.tid, fr.parse(tagged()[7]).tid)
        self.assertEqual(rep["calls"], 1)
        self.assertEqual(fr.check({"ai/h3.md": ls}, new, {"ai/h3.md": "ai/h3"}), [])

    def test_unsure_or_small_new_object_goes_to_overview(self):
        ls, nk = insert(tagged(), "## 关键事实", "- Wan2.2 首尾帧也能在本机跑，走 ComfyUI。")
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls},
                           reply({"thread": None, "title": "Wan2.2 首尾帧", "desc": "x", "items": [0], "conclusion": 0}),
                           mode="ingest")
        t = fr.parse(new["ai/h3.md"][nk])
        self.assertEqual(t.tid, fr.parse(tagged()[7]).tid)  # 总览帖 = 标题同主题主页标题的那帖；一条不够开新帖
        self.assertTrue(any("并进总览帖" in f for f in rep["fixes"]))

    def test_new_named_object_opens_thread(self):
        ls = tagged()
        ks = []
        for text in ("- Wan2.2 首尾帧走 ComfyUI，模型在 ~/ComfyUI/models。", "- Wan2.2 五秒片 4 分钟。",
                     "- Wan2.2 gguf 放 unet 目录。"):
            ls, k = insert(ls, "## 关键事实", text)
            ks.append(k)
        new, _ = fr.plan("ai/h3", {"ai/h3.md": ls},
                         reply({"thread": None, "title": "Wan2.2 首尾帧", "desc": "本机 Wan", "items": [0, 1, 2], "conclusion": 2}),
                         mode="sweep")
        ts = {fr.parse(new["ai/h3.md"][k]).tid for k in ks}
        self.assertEqual(len(ts), 1)
        self.assertNotEqual(ts, {fr.parse(tagged()[7]).tid})
        self.assertEqual(fr.check({"ai/h3.md": ls}, new, {"ai/h3.md": "ai/h3"}, sizes=True), [])

    def test_bad_new_title_retried(self):
        ls = tagged()
        for text in ("- Wan2.2 首尾帧走 ComfyUI，模型在 ~/ComfyUI/models。", "- Wan2.2 五秒片 4 分钟。",
                     "- Wan2.2 gguf 放 unet 目录。"):
            ls, _ = insert(ls, "## 关键事实", text)
        answers = iter([{"thread": None, "title": "Wan2.2 现在能跑吗？", "items": [0, 1, 2], "conclusion": 0},
                        {"thread": None, "title": "Wan2.2 首尾帧", "items": [0, 1, 2], "conclusion": 0}])
        seen = []

        def ask(p):
            seen.append(p)
            return json.dumps({"threads": [next(answers)]}, ensure_ascii=False)
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls}, ask, mode="sweep")
        self.assertEqual(rep["calls"], 2)
        self.assertIn("不合规", seen[1])
        self.assertIsNotNone(new)

    def test_model_error_keeps_links_only(self):
        ls = tagged()
        old_k = next(i for i, x in enumerate(ls) if "四步出 5 秒" in x)
        old = fr.parse(ls[old_k])
        ls, nk = insert(ls, "## 现状", "- FastH3 蒸馏版改成两步出 5 秒。")
        ls, other = insert(ls, "## 关键事实", "- 另一条新事实，模型不通时等扫尾。")

        def boom(_):
            raise OSError("connection refused")
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls}, boom, links=[("ai/h3.md", nk, old)], mode="ingest")
        self.assertEqual(fr.parse(new["ai/h3.md"][nk]).tid, old.tid)
        self.assertIsNone(fr.parse(new["ai/h3.md"][other]))
        self.assertTrue(rep["errors"])

    def test_model_error_without_links_writes_nothing(self):
        ls, _ = insert(tagged(), "## 关键事实", "- 新事实一条。")
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls}, lambda _: "not json", mode="sweep")
        self.assertIsNone(new)

    def test_already_tagged_is_noop(self):
        new, rep = fr.plan("ai/h3", {"ai/h3.md": tagged()}, no_ask, mode="sweep")
        self.assertIsNone(new)

    def test_whole_topic_when_no_threads(self):
        ls = lines()
        n = len(fr.floors(ls))
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls},
                           reply({"thread": None, "title": "H3 本机出视频", "desc": "d", "items": list(range(n)), "conclusion": 0}))
        self.assertEqual(fr.untagged(new), [])
        self.assertEqual(fr.check({"ai/h3.md": ls}, new, {"ai/h3.md": "ai/h3"}), [])

    def test_adopt_restate_merge(self):
        ls = tagged()
        old_k = next(i for i, x in enumerate(ls) if "11-29 重下后能出片" in x)
        old = fr.parse(ls[old_k])
        ls.append(ls[old_k])  # restate.apply：旧行带着标注挪进历史节，合并出的新行写在原位
        ls[old_k] = "- H3 原版能出片（合并后的一行）。"
        new, rep = fr.adopt("ai/h3", {"ai/h3.md": ls}, [("ai/h3.md", old_k, old)])
        t = fr.parse(new["ai/h3.md"][old_k])
        self.assertEqual((t.tid, t.conclusion), (old.tid, True))


class Repair(unittest.TestCase):
    def test_problems_and_machine_fix(self):
        ls = tagged()
        k = next(i for i, x in enumerate(ls) if "四步出 5 秒" in x)
        t = fr.parse(ls[k])
        ls[k] = fr.with_tag(ls[k], fr.render(t.tid, t.floor, conclusion=True))  # 两个结论
        self.assertTrue(any(b.startswith("结论楼 2") for b in fr.problems({"ai/h3.md": ls})[t.tid]))
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls}, no_ask, mode="repair")
        self.assertEqual(fr.problems(new), {})
        self.assertEqual(fr.check({"ai/h3.md": ls}, new, {"ai/h3.md": "ai/h3"}), [])

    def test_bad_title_dissolved_and_replanned(self):
        ls = tagged(title="H3 现在能出片吗？")
        n = len(fr.floors(ls))
        self.assertTrue(any(b.startswith("坏标题") for b in next(iter(fr.problems({"ai/h3.md": ls}).values()))))
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls},
                           reply({"thread": None, "title": "H3 本机出视频", "desc": "d", "items": list(range(n)), "conclusion": 0}),
                           mode="repair")
        self.assertEqual(fr.problems(new), {})

    def test_too_big(self):
        ls = lines()
        for i in range(fr.SPLIT_FLOORS):
            ls, _ = insert(ls, "## 关键事实", f"- 第 {i} 条测速记录，单镜若干秒。")
        fl = fr.floors(ls)
        ls = fr.place({"ai/h3.md": ls}, [{"title": "H3 本机出视频", "desc": "", "floors": [("ai/h3.md", f["ln"]) for f in fl],
                                          "conclusion": ("ai/h3.md", fl[0]["ln"])}])["ai/h3.md"]
        self.assertTrue(any(b.startswith("太大") for b in next(iter(fr.problems({"ai/h3.md": ls}).values()))))


class Pages(unittest.TestCase):
    def test_fact_pages_and_topics(self):
        self.assertTrue(fr.is_fact_page("ai/h3.md"))
        for r in ("README.md", "ai/README.md", "ai/log.md", "bin/x.md", ".git/x.md", "MEMORY.md"):
            self.assertFalse(fr.is_fact_page(r), r)
        have = {"ai/h3/h3.md", "ai/h3/engines.md", "ai/x.md"}
        got = fr.group_topics(["ai/h3/h3.md", "ai/h3/engines.md", "ai/x.md", "ai/README.md"], have.__contains__)
        self.assertEqual(got, {"ai/h3": ["ai/h3/h3.md", "ai/h3/engines.md"], "ai/x": ["ai/x.md"]})

    def test_topic_pages(self):
        import tempfile
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            (root / "ai/h3/sub").mkdir(parents=True)
            for r in ("ai/h3/h3.md", "ai/h3/engines.md", "ai/h3/README.md", "ai/h3/sub/deep.md", "ai/x.md"):
                (root / r).write_text("# t\n")
            self.assertEqual(fr.topic_pages(root, "ai/h3"), ["ai/h3/engines.md", "ai/h3/h3.md"])
            self.assertEqual(fr.topic_pages(root, "ai/x"), ["ai/x.md"])

    def test_free_ask_unreachable_raises(self):
        import os
        old_base = os.environ.get("FORUM_THREADS_BASE")
        old_model = os.environ.get("FORUM_THREADS_MODEL")
        os.environ["FORUM_THREADS_BASE"] = "http://127.0.0.1:9/v1"
        os.environ["FORUM_THREADS_MODEL"] = "dummy-model"
        try:
            with self.assertRaises(OSError):
                fr.free_ask("{}", timeout=2, tries=1)
        finally:
            os.environ.pop("FORUM_THREADS_BASE") if old_base is None else os.environ.__setitem__("FORUM_THREADS_BASE", old_base)
            os.environ.pop("FORUM_THREADS_MODEL") if old_model is None else os.environ.__setitem__("FORUM_THREADS_MODEL", old_model)


HISTORY_ONLY = """---
name: nov14-history
description: 历史待办原文
---
# 今日反思：11-14 历史待办

## 历史
- 明早待办（2026-11-14 反思，a 类）：按任务编号汇总长任务的调用费用与迭代轮次，开跑前给出成本估算。
- 明早待办（2026-11-14 反思，a 类）：长回放按独立批次记录启动时间、进度和日志位置。
- 明早待办（2026-11-14 反思，a 类）：评 agent 自主方案时，用陌生领域的历史任务检验判断标准。
"""


class HistoryOnly(unittest.TestCase):
    """整页都在「## 历史」节的页（反思切片 nov14-history、profile-history 等）：没有非历史楼能当结论，
    原来每晚白问一次模型、结论楼必落在历史节，机器验必报「结论楼在历史节」（12-02..12-04 三晚实测）。"""

    def test_has_live(self):
        self.assertFalse(fr.has_live({"a/n.md": lines(HISTORY_ONLY)}))
        self.assertTrue(fr.has_live({"a/n.md": lines(HISTORY_ONLY), "a/h3.md": lines()}))

    def test_plan_skips_all_history_topic_without_asking(self):
        new, rep = fr.plan("a/n", {"a/n.md": lines(HISTORY_ONLY)}, no_ask, mode="sweep")
        self.assertIsNone(new)
        self.assertEqual((rep["calls"], rep["errors"]), (0, []))

    def test_old_all_history_thread_does_not_take_new_floor(self):
        # 旧帖楼全在历史节（无结论楼）：模型把新楼接进去，结论只能落在历史节 → 机器验败。现在不把它列给模型，新楼落到有现状楼的帖
        ls = tagged()
        h = next(i for i, x in enumerate(ls) if x.startswith("- 11-20 以为"))
        dead = "t" + "ab" * 5
        ls[h] = fr.with_tag(ls[h], fr.render(dead, 1, title="旧历史帖", desc="只剩历史"))
        ls, nk = insert(ls, "## 关键事实", "- H3 显存峰值 48 GB，开两路会 OOM。")
        seen = []

        def ask(text):
            seen.append(text)
            return json.dumps({"threads": [{"thread": 0, "items": [0], "conclusion": None}]})
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls}, ask, mode="sweep")
        self.assertNotIn("旧历史帖", seen[0])
        self.assertEqual(fr.parse(new["ai/h3.md"][nk]).tid, fr.parse(tagged()[7]).tid)
        self.assertEqual(rep["errors"], [])

    def test_new_thread_of_history_floors_merges_into_live_thread(self):
        ls = tagged()
        extra = ["- 11-01 旧说法甲：曾以为只能出图。", "- 11-02 旧说法乙：曾以为要 80 GB。", "- 11-03 旧说法丙：曾以为 MPS 更快。"]
        ls = ls + extra
        reply_ = reply({"thread": None, "title": "H3 旧说法", "desc": "x", "items": [0, 1, 2], "conclusion": 0})
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls}, reply_, mode="sweep")
        self.assertIsNotNone(new, rep)
        self.assertEqual(rep["errors"], [])
        self.assertEqual({fr.parse(x).tid for x in new["ai/h3.md"][-3:]}, {fr.parse(tagged()[7]).tid})


class BrokenTag(unittest.TestCase):
    """行尾标注被截断（缺 -->）或后面还跟着正文的行：place 再追加标注后，去标注比对从第一个残片吃到行尾，必报「行文变了」。"""

    def test_broken_tag_stops_before_asking(self):
        ls = tagged()
        k = next(i for i, x in enumerate(ls) if x.startswith("- 测速基线"))
        ls[k] = "- 测速基线：M3 Ultra 单镜 77 秒。 <!-- 帖 t0123456789·9楼 题「测速基线」 述「被截断（推测）"
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls}, no_ask, mode="sweep")
        self.assertIsNone(new)
        self.assertEqual(rep["calls"], 0)
        self.assertTrue(any("标注残缺" in e and f":{k + 1} " in e for e in rep["errors"]), rep["errors"])

    def test_tag_followed_by_text_is_broken(self):
        ls = ["- 一条记录。 <!-- 帖 t0123456789·1楼 --> 注：后面还有字"]
        self.assertEqual(fr.broken_tags({"p": ls}, [("p", 0)]), [("p", 0)])
        ok = ["- 一条记录。 <!-- 帖 t0123456789·1楼 -->", "- 没标注的记录"]
        self.assertEqual(fr.broken_tags({"p": ok}, [("p", 0), ("p", 1)]), [])

    def test_broken_line_in_history_is_frozen_not_blocking(self):
        # 历史节里原样留存的残缺旧行（wiki 无损规则不让删）：不分帖、不拦整个主题；新楼照常落帖（basics.md:25 连报三晚）
        ls = tagged()
        ls, nk = insert(ls, "## 关键事实", "- H3 显存峰值 48 GB，开两路会 OOM。")
        ls += ["", "## 历史", "", "- 旧记录。 <!-- 帖 t0123456789·9楼 题「x 述「截断", "  - 断行的后半段。」 -->"]
        hk = len(ls) - 2
        self.assertEqual(fr.broken_tags({"p": ls}, [("p", hk)]), [("p", hk)])
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls}, reply({"thread": 0, "items": [0], "conclusion": None}), mode="sweep")
        self.assertEqual([e for e in rep["errors"] if "标注残缺" in e], [])
        self.assertIsNotNone(new, rep)
        self.assertEqual(new["ai/h3.md"][hk], ls[hk])

    def test_untouched_broken_line_does_not_block_links(self):
        # 只落 links（ingest 推翻）时不碰别的行：残缺行不在落帖范围，照常过
        ls = tagged()
        ls.append("- 另一条。 <!-- 帖 t0123456789·9楼 题「x")
        self.assertTrue(fr.broken_tags({"p": ls}, [("p", len(ls) - 1)]))
        self.assertEqual(fr.plan("ai/h3", {"ai/h3.md": ls}, no_ask, links=[], mode="links")[1]["errors"], [])


class OverviewTitleFallback(unittest.TestCase):
    def test_long_dir_name_without_heading_stays_valid(self):
        pages = {"rules/history/manuals/paper-trade-px-quickprice.md": ["---", "name: x", "---", "把上一轮目录整套复制。"]}
        t = fr.overview_title("rules/history/manuals/paper-trade-px-quickprice", pages)
        self.assertEqual(fr.title_problems(t), [], t)
        self.assertEqual(t, "trade-px-quickprice")

    def test_short_name_unchanged(self):
        self.assertEqual(fr.overview_title("ai/magpie-paths", {"ai/magpie-paths.md": ["x"]}), "magpie-paths")


class Restate(unittest.TestCase):
    """夜里 restate 按帖合并（restate.py）：只合同一帖的行，合出来的现行说法接旧行的帖和结论；repair 修坏帖。"""

    def setUp(self):
        import tempfile, subprocess
        import restate
        self.rs = restate
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)
        (self.root / "ai").mkdir()
        self.git = lambda *a: subprocess.run(["git", "-C", str(self.root), *a], capture_output=True, text=True, check=True)
        self.git("init", "-q")
        self.git("config", "user.email", "t@t")
        self.git("config", "user.name", "t")

        self.lint = restate.lint.check
        restate.lint.check = lambda root: ([], [])  # 整库 lint 不是这里测的（夹具没有 MEMORY.md 等索引页）

    def tearDown(self):
        self.rs.lint.check = self.lint
        self.tmp.cleanup()

    def write(self, ls):
        (self.root / "ai/h3.md").write_text("\n".join(ls), encoding="utf-8")
        self.git("add", "-A")
        self.git("commit", "-qm", "x")

    def test_render_labels_thread_and_valid_rejects_cross_thread(self):
        ls = tagged()
        ls, k = insert(ls, "- SANA-WM", "- 另起的一条没标帖的记录写在这里。")
        text = "\n".join(ls)
        r = self.rs.render(0, "ai/h3.md", text)
        self.assertIn("〔帖 t", r)
        self.assertNotIn("<!--", r)
        ents = self.rs.entries(text)
        i = next(n for n, e in enumerate(ents) if e[0] == k)
        j = next(n for n, e in enumerate(ents) if e[0] != k and ents[n][1] == ents[i][1])
        self.assertEqual(self.rs.valid({"lines": [i, j], "now": "- 合起来"}, ents, ls), "跨帖")
        j2 = next(n for n, e in enumerate(ents) if n not in (i, j) and e[1] == ents[i][1] and e[0] != k)
        self.assertIn("标注", self.rs.valid({"lines": [j, j2], "now": "- 合起来 <!-- 帖 t0123456789·1楼 -->"}, ents, ls))

    def test_merge_takes_conclusion(self):
        ls = tagged()
        con = next(x for x in ls if (fr.parse(x) or fr.Tag("", 0, False, "", "")).conclusion)
        tid = fr.parse(con).tid
        self.write(ls)
        ents = self.rs.entries("\n".join(ls))
        a = next(n for n, e in enumerate(ents) if ls[e[0]] == con)
        b = next(n for n, e in enumerate(ents) if "四步出 5 秒" in ls[e[0]])
        now = "- H3 原版和 FastH3 都能在本机出片，入口 ~/ai/h3/h3batch.sh。"
        ask = lambda _: json.dumps({"groups": [{"p": 0, "lines": [a, b], "now": now}]}, ensure_ascii=False)
        ok, summary, _ = self.rs.restate(self.root, ["ai/h3.md"], ask=ask, commit=True)
        self.assertTrue(ok, summary)
        new = (self.root / "ai/h3.md").read_text(encoding="utf-8").split("\n")
        row = next(x for x in new if x.startswith(now))
        t = fr.parse(row)
        self.assertEqual((t.tid, t.conclusion), (tid, True), row)
        self.assertEqual(fr.problems({"ai/h3.md": new}), {})
        self.assertEqual(sum(1 for x in new if (fr.parse(x) or fr.Tag("", 0, False, "", "")).conclusion), 1)

    def test_repair_fixes_two_conclusions(self):
        ls = tagged()
        k = next(i for i, x in enumerate(ls) if "四步出 5 秒" in x)
        t = fr.parse(ls[k])
        ls[k] = fr.with_tag(ls[k], fr.render(t.tid, t.floor, conclusion=True))
        self.write(ls)
        ok, summary, _ = self.rs.restate(self.root, ["ai/h3.md"], ask=lambda _: '{"groups": []}', commit=True,
                                         thread_ask=no_ask)
        self.assertTrue(ok, summary)
        self.assertIn("threads repaired", summary)
        new = (self.root / "ai/h3.md").read_text(encoding="utf-8").split("\n")
        self.assertEqual(fr.problems({"ai/h3.md": new}), {})
        self.assertIn("restructure", self.git("log", "-1", "--format=%s").stdout)


class LintForum(unittest.TestCase):
    """周 lint 四项（lint.forum_warns）：每行有帖、帖大小、一帖一结论、标题；只出 warn。"""

    def test_four_checks(self):
        import os, tempfile
        import lint
        with tempfile.TemporaryDirectory() as d:
            W = Path(d)
            (W / "ai").mkdir()
            (W / ".ingest-archives").mkdir()
            (W / ".ingest-archives/x.md").write_text(PAGE, encoding="utf-8")  # 隐藏目录不查
            ok = tagged()
            (W / "ai/ok.md").write_text("\n".join(ok), encoding="utf-8")
            (W / "ai/loose.md").write_text(PAGE, encoding="utf-8")
            bad = tagged(title="H3 现在能出片吗？")
            k = next(i for i, x in enumerate(bad) if "四步出 5 秒" in x)
            t = fr.parse(bad[k])
            bad[k] = fr.with_tag(bad[k], fr.render(t.tid, t.floor, conclusion=True))
            (W / "ai/bad.md").write_text("\n".join(bad), encoding="utf-8")
            warns = lint.forum_warns(W)
            self.assertFalse(any(w.startswith("ai/ok") for w in warns), warns)
            self.assertFalse(any(".ingest-archives" in w for w in warns), warns)
            n = lint.forum_summary(warns)
            self.assertEqual(n["没帖"], 1, warns)
            self.assertGreaterEqual(n["结论"], 1, warns)
            self.assertGreaterEqual(n["标题"], 1, warns)
            big = lines()
            for i in range(fr.SPLIT_FLOORS):
                big, _ = insert(big, "## 关键事实", f"- 第 {i} 条测速记录，单镜若干秒。")
            fl = fr.floors(big)
            big = fr.place({"ai/big.md": big}, [{"title": "H3 本机出视频", "desc": "", "floors": [("ai/big.md", f["ln"]) for f in fl],
                                                 "conclusion": ("ai/big.md", fl[0]["ln"])}])["ai/big.md"]
            (W / "ai/big.md").write_text("\n".join(big), encoding="utf-8")
            self.assertEqual(lint.forum_summary(lint.forum_warns(W))["大小"], 1)


if __name__ == "__main__":
    unittest.main()
