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


if __name__ == "__main__":
    unittest.main()
