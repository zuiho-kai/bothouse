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


class BoardsDescs(unittest.TestCase):
    def test_desc_problems(self):
        for d in ["主题下不足三条非历史行或无法归入具体对象的记录。", "收不够三行的对象和拿不准归帖的零散行。",
                  "总览帖：三篇已发知乎文章", "美股交易方案中未归入专题的记录。", "H3：没单独成帖的记录"]:
            self.assertTrue(fr.desc_problems(d), d)
        for d in ["", "本机 H3 原版出短视频：能不能出、怎么起、多快", "这帖管 2026-11-05 第一批三条竖屏成片的制作", "兜底定时器的做法"]:
            self.assertEqual(fr.desc_problems(d), [], d)

    def test_board_problems(self):
        for n in ["模拟盘", "AI 生成", "Mac 设置", "桥发版", "Bothouse 发版"]:
            self.assertEqual(fr.board_problems(n), [], n)
        for n in ["", "media-gen", "生成（引擎）", "ai/媒体", "一个特别特别长的版块名字", "AI 生成？"]:
            self.assertTrue(fr.board_problems(n), n)

    def test_board_of(self):
        ex = {"ai/media-gen/engines/wan.md", "ai/h3/h3.md", "ai/h3/speed.md", "infra/infra.md"}.__contains__
        self.assertEqual(fr.board_of("ai/media-gen/engines/wan.md", ex), "ai/media-gen/engines")
        self.assertEqual(fr.board_of("ai/h3/speed.md", ex), "ai")  # 目录主题 ai/h3 的版块是 ai
        self.assertEqual(fr.board_of("infra/infra.md", ex), "infra")  # 顶层目录主题：版块就是自己
        self.assertEqual(fr.board_of("gone/deleted.md", ex), "gone")  # 页删了也按路径算

    def test_display_and_fallback(self):
        self.assertEqual(fr.display_title("模拟盘", "SOXL 回放"), "[模拟盘] SOXL 回放")
        self.assertEqual(fr.display_title("", "SOXL 回放"), "SOXL 回放")
        self.assertEqual(fr.fallback_title("H3 本机出视频（11-29 重下）：入口和速度", "h3"), "H3 本机出视频")
        self.assertEqual(fr.fallback_title("现在 H3 能不能出片？", "h3"), "h3")
        self.assertEqual(fr.fallback_title("", "h3"), "h3")

    def test_name_boards_and_table(self):
        import os, tempfile
        d = tempfile.mkdtemp()
        root = Path(d) / "wiki"
        (root / "ai" / "media-gen").mkdir(parents=True)
        (root / "ai" / "media-gen" / "README.md").write_text("# ai/media-gen — 出图出视频\n", encoding="utf-8")
        (root / "ai" / "media-gen" / "wan.md").write_text("# Wan 图生视频\n", encoding="utf-8")
        (root / "ai" / "media-gen" / "h3.md").write_text("# H3 出视频\n", encoding="utf-8")
        table = Path(d) / "boards.json"
        answers = iter([{"boards": {"ai/media-gen": "media-gen"}}, {"boards": {"ai/media-gen": "AI 生成"}}])
        seen = []

        def ask(p):
            seen.append(p)
            return json.dumps(next(answers), ensure_ascii=False)
        n = fr.ensure_boards(root, ["ai/media-gen/wan.md", "ai/media-gen/h3.md"], ask, path=table)
        self.assertEqual(n, 1)
        self.assertIn("Wan 图生视频", seen[0])
        self.assertIn("不合规", seen[1])
        self.assertEqual(fr.load_boards(table), {"ai/media-gen": "AI 生成"})
        self.assertEqual(fr.ensure_boards(root, ["ai/media-gen/wan.md"], no_ask, path=table), 0)  # 表里有了不再问
        os.environ["FORUM_BOARDS"] = str(table)
        try:
            self.assertEqual(fr.board_name("ai/media-gen"), "AI 生成")
        finally:
            del os.environ["FORUM_BOARDS"]

    def test_new_thread_bad_desc_blanked_and_overview_desc(self):
        ls = tagged()
        for text in ("- Wan2.2 首尾帧走 ComfyUI，模型在 ~/ComfyUI/models。", "- Wan2.2 五秒片 4 分钟。",
                     "- Wan2.2 gguf 放 unet 目录。"):
            ls, _ = insert(ls, "## 关键事实", text)
        bad = {"thread": None, "title": "Wan2.2 首尾帧", "desc": "不足三条的零散记录", "items": [0, 1, 2], "conclusion": 0}
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls}, reply(bad), mode="sweep")
        self.assertEqual(rep["calls"], 3)  # 述不合规也带反馈重问
        descs = [fr.parse(x).desc for x in new["ai/h3.md"] if fr.parse(x) and fr.parse(x).title]
        self.assertFalse(any(fr.desc_problems(d) for d in descs), descs)
        self.assertEqual(fr.overview_desc("ai/h3", {"ai/h3.md": ls}), "fixture")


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

    def test_bad_title_retitled_not_dissolved(self):
        """12-01：只是标题、述坏的帖只改题和述（retitle），楼、帖号、楼号都不动；旧 [..] 前缀当提示交给模型。"""
        ls = tagged(title="[H3] 现在能出片吗？")
        tid = fr.parse(next(x for x in ls if "题「" in x)).tid
        self.assertTrue(any(b.startswith("坏标题") for b in fr.problems({"ai/h3.md": ls})[tid]))
        seen = []
        answers = iter([[{"i": 0, "title": "H3 现在能出片", "desc": "本机 H3"}],  # 带状态词：重起
                        [{"i": 0, "title": "H3 本机出视频", "desc": "本机 H3 原版出片的入口和速度"}]])

        def ask(p):
            seen.append(p)
            return json.dumps({"threads": next(answers)}, ensure_ascii=False)
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls}, ask, mode="repair")
        self.assertIn("[H3] 现在能出片吗？", seen[0])
        self.assertIn("不合规", seen[1])
        self.assertEqual(fr.problems(new), {})
        got = [fr.parse(x) for x in new["ai/h3.md"]]
        was = [fr.parse(x) for x in ls]
        self.assertEqual([(t.tid, t.floor, t.conclusion) for t in got if t], [(t.tid, t.floor, t.conclusion) for t in was if t])
        self.assertEqual([fr.bare(x) for x in new["ai/h3.md"]], [fr.bare(x) for x in ls])
        self.assertEqual(next(t for t in got if t and t.title).title, "H3 本机出视频")

    def test_bad_desc_retitled(self):
        ls = tagged()
        k = next(i for i, x in enumerate(ls) if "题「" in x)
        t = fr.parse(ls[k])
        ls[k] = fr.with_tag(ls[k], fr.render(t.tid, t.floor, True, t.title, "主题下不足三条或拿不准归哪的记录"))
        self.assertTrue(any(b.startswith("坏述") for b in fr.problems({"ai/h3.md": ls})[t.tid]))
        new, _ = fr.plan("ai/h3", {"ai/h3.md": ls},
                         lambda _: json.dumps({"threads": [{"i": 0, "title": "H3 本机出视频", "desc": "本机 H3 出片"}]},
                                              ensure_ascii=False), mode="repair")
        self.assertEqual(fr.parse(new["ai/h3.md"][k]).desc, "本机 H3 出片")
        self.assertEqual(fr.problems(new), {})

    def test_retitle_model_down_leaves_page(self):
        ls = tagged(title="[H3] 出视频")

        def down(_):
            raise OSError("pool down")
        new, rep = fr.plan("ai/h3", {"ai/h3.md": ls}, down, mode="repair")
        self.assertIsNone(new)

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
        old = os.environ.get("FORUM_THREADS_BASE")
        os.environ["FORUM_THREADS_BASE"] = "http://127.0.0.1:9/v1"
        try:
            with self.assertRaises(OSError):
                fr.free_ask("{}", timeout=2, tries=1)
        finally:
            os.environ.pop("FORUM_THREADS_BASE") if old is None else os.environ.__setitem__("FORUM_THREADS_BASE", old)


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
