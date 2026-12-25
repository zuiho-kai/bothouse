#!/usr/bin/env python3 -I
"""Seconds-fast checks of search.py on a fake wiki (temp dir); no model calls.

  python3 -I bin/test_search.py
"""
import json, os, sys, tempfile, unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import search as S

PAGE = """---
name: {name}
description: {desc}
metadata:
  scope: s
---
# T
## 关键事实
{body}
"""


def put(root, rel, text):
    p = Path(root) / rel
    p.parent.mkdir(parents=True, exist_ok=True)
    p.write_text(text)


class T(unittest.TestCase):
    def test_toks(self):
        # 中文二字切分 + 英文词（>=2 字符）+ 3 位以上数字；单字、两位数字不要
        self.assertEqual(S.toks("代理端口 Clash 7890 a 12 中"),
                         ["代理", "理端", "端口", "clash", "7890"])

    def test_board_hits_includes_matching_card_and_handoff(self):
        with tempfile.TemporaryDirectory() as d:
            handoff = Path(d) / "handoff.md"
            handoff.write_text("# 交接\n用户说 cloab 并行加速生视频\n", encoding="utf-8")
            rows = [{"id": 7, "what": "换谷歌号用 Colab", "where": str(handoff), "status": "在做", "who": "工作区1"},
                    {"id": 8, "what": "别的活", "where": "-", "status": "在做", "who": "龙娘"}]
            (Path(d) / "board.jsonl").write_text("\n".join(json.dumps(r, ensure_ascii=False) for r in rows), encoding="utf-8")
            out = S.board_hits("cloab", board_dir=d)
            self.assertEqual(out[0], f"#7 换谷歌号用 Colab｜{handoff}｜在做｜工作区1")
            self.assertIn(f"{handoff}:2  用户说 cloab", out[1])
            self.assertEqual(S.board_hits("龙娘", board_dir=d), ["#8 别的活｜-｜在做｜龙娘"])
            self.assertEqual(S.board_hits("cloab", board_dir=Path(d) / "none"), [])

    def test_current_lines_rank_before_old_and_catalog_lines_but_all_still_appear(self):
        with tempfile.TemporaryDirectory() as d:
            put(d, "infra/README.md", "x")
            put(d, "infra/a.md", PAGE.format(name="a", desc="a", body="- 存储盘地址 192.168.1.5") + "## 历史\n- 存储盘地址 192.168.1.9 旧值\n")
            put(d, "infra/b.md", PAGE.format(name="b", desc="b", body="- 手册 nas-doc（2026-11-01 夜里起草）：存储盘地址 192.168.1.5"))
            idx = S.Index(d)
            hits = [(r, t) for r, _, t in idx.search("存储盘地址", k=10)]
            self.assertEqual(len(hits), 3)  # nothing dropped
            self.assertEqual(hits[0][0], "infra/a.md")
            self.assertIn("192.168.1.5", hits[0][1])
            self.assertIn("旧值", hits[-1][1] + hits[-2][1])

    def test_skip_rules_and_subdomain(self):
        with tempfile.TemporaryDirectory() as d:
            for f in ("MEMORY.md", "log.md", "CLAUDE.md"):
                put(d, f, "代理端口 7890 在这里")
            put(d, "infra/README.md", "- [vps](vps.md) — 代理端口 7890")
            put(d, "infra/vps.md", PAGE.format(name="vps", desc="VPS 一览", body="- 代理端口 7890"))
            put(d, "bots/README.md", "x")
            put(d, "bots/chat/README.md", "x")
            put(d, "bots/chat/gate.md", PAGE.format(name="gate", desc="gate 页", body="- gate 也走代理端口"))
            put(d, "refs/README.md", "x")
            put(d, "refs/media/clip.md", PAGE.format(name="clip", desc="c", body="- 代理端口 视频"))
            put(d, ".ingest-work/infra/README.md", "x")
            put(d, ".ingest-work/infra/vps.md", PAGE.format(name="vps", desc="d", body="- 代理端口 7890"))
            put(d, "bin/x.md", "代理端口 7890")
            idx = S.Index(Path(d))
            pages = {r for r, _, _ in idx.search("代理端口")}
            self.assertEqual(pages, {"infra/vps.md", "bots/chat/gate.md"})
            top = idx.search("代理端口 7890")[0]
            self.assertEqual(top[0], "infra/vps.md")
            self.assertEqual(top[2], "- 代理端口 7890")
            self.assertEqual(top[1], 9)  # 文件里的真实行号（1 起）
            self.assertEqual(idx.desc["bots/chat/gate.md"], "gate 页")

    def test_current_facts_newest_result_line_is_the_representative(self):
        # #2542：整页在讲这个题（页描述命中）、逐行里最新那行没有题面词，代表行也要取「关键事实」里最新的结果行
        with tempfile.TemporaryDirectory() as d:
            put(d, "infra/README.md", "x")
            put(d, "infra/eval.md", PAGE.format(name="eval", desc="记忆推送测试与召回评测口径", body=(
                "- 2026-11-26 241 题前 5 命中 235/241 = 97.5%\n"
                "- 2026-12-07 20:25 233 题四遍对照：210 / 217 / 216")))
            top = S.Index(Path(d)).search_pages("记忆推送测试")[0]
            self.assertEqual(top[0], "infra/eval.md")
            self.assertIn("2026-12-07", top[2])
            self.assertNotIn("97.5%", top[2])

    def test_frontmatter_not_indexed(self):
        with tempfile.TemporaryDirectory() as d:
            put(d, "infra/README.md", "x")
            put(d, "infra/vps.md", PAGE.format(name="vps", desc="只在描述里的词汇", body="- 正文内容一行"))
            self.assertEqual(S.Index(Path(d)).search("描述里的词汇"), [])

    def test_top10(self):
        with tempfile.TemporaryDirectory() as d:
            put(d, "infra/README.md", "x")
            put(d, "infra/vps.md", PAGE.format(name="vps", desc="d", body="\n".join(f"- 代理端口第{i}条记录" for i in range(30))))
            self.assertEqual(len(S.Index(Path(d)).search("代理端口")), 10)


    def test_section_whole_heading_block(self):
        # #2243：搜一次就给命中行所在整节（上面最近的标题到下一个同级或更高标题），代码块里的 # 不算标题，超长截在行尾给剩余区间
        with tempfile.TemporaryDirectory() as d:
            put(d, "infra/README.md", "x")
            put(d, "infra/vps.md", "---\nname: v\ndescription: d\n---\n# T\n## 甲\n- 一\n### 甲子\n- 二\n```\n# 不是标题\n```\n- 代理端口三\n\n## 乙\n- 四\n")
            a, b, rows = S.section(Path(d) / "infra/vps.md", 13)
            self.assertEqual((a, b, rows[0], rows[-1]), (8, 13, "### 甲子", "- 代理端口三"))
            a, b, rows = S.section(Path(d) / "infra/vps.md", 7)
            self.assertEqual((a, b), (6, 13), "## 甲 包住下级 ### 甲子，到 ## 乙 之前")
            old = S.SECTION_CHARS
            S.SECTION_CHARS = 5
            try:
                out = S.show_section(Path(d) / "infra/vps.md", "~/w/infra/vps.md", 7)
            finally:
                S.SECTION_CHARS = old
            self.assertIn("sed -n '7,13p' ~/w/infra/vps.md", out)

    def test_pages_fold_page_and_family(self):
        with tempfile.TemporaryDirectory() as d:
            put(d, "infra/README.md", "x")
            put(d, "infra/vps.md", PAGE.format(name="vps", desc="d", body="- 代理端口一\n- 代理端口二"))
            put(d, "infra/vps-details.md", PAGE.format(name="vps-details", desc="d", body="- 代理端口三"))
            put(d, "infra/vpsx.md", PAGE.format(name="vpsx", desc="d", body="- 代理端口四"))  # not vps- : own family
            hits = S.Index(Path(d)).search_pages("代理端口")
            self.assertEqual(len(hits), 2)
            fam = next(h for h in hits if h[0] in ("infra/vps.md", "infra/vps-details.md"))
            self.assertEqual(sorted([fam[0]] + fam[4]), ["infra/vps-details.md", "infra/vps.md"])
            self.assertEqual(S.Index(Path(d)).candidates("代理端口 一")[0], "infra/vps.md")


    def test_fuzzy_layers(self):
        # #2250：单字（ES cjk_bigram 单字输出）、只纠索引里没有的英文词（suggest_mode=missing + fuzziness AUTO）、同义词表
        with tempfile.TemporaryDirectory() as d:
            put(d, "x/README.md", "x")
            put(d, "x/a.md", PAGE.format(name="a", desc="d", body="- 号上 12 粉，没涨"))
            put(d, "x/b.md", PAGE.format(name="b", desc="d", body="- Colab 云端显卡用新号"))
            put(d, "x/c.md", PAGE.format(name="c", desc="d", body="- Google AI Ultra 新号凭据"))
            put(d, "bin/synonyms.txt", "# 注释\n谷歌, google\n")
            idx = S.Index(Path(d))
            self.assertEqual(idx.search("粉")[0][0], "x/a.md")
            self.assertEqual(idx.search("cloab")[0][0], "x/b.md")  # 换位 1 处
            self.assertEqual([a for a in idx.clauses("colab")], [[(1.0, ["colab"])]])  # 索引里有的词不扩
            self.assertEqual(idx.search("谷歌")[0][0], "x/c.md")
            self.assertEqual(S.toks("号上 12 粉"), ["号上"])  # toks 不变（论坛引擎、lessons 共用）

    def test_more_lines_and_jump_last(self):
        # #2250：同页多行命中时另露最多 3 行；最好一行只是「→ [[页]]」跳转的页排到最后
        with tempfile.TemporaryDirectory() as d:
            put(d, "m/README.md", "x")
            put(d, "m/a.md", PAGE.format(name="a", desc="d", body="- 老鼠仓跟单\n- 老鼠仓判据是成交量大于持仓量\n- 老鼠仓采集器在 vps\n- 其他"))
            put(d, "m/b.md", PAGE.format(name="b", desc="d", body="- 老鼠仓 → [[a]]"))
            put(d, "m/c.md", PAGE.format(name="c", desc="d", body="- 这里顺带提了老鼠仓这三个字，后面写了很多很多别的事情凑长度凑长度"))
            hits = S.Index(Path(d)).search_pages("老鼠仓")
            self.assertEqual([h[0] for h in hits], ["m/a.md", "m/c.md", "m/b.md"])
            self.assertEqual(len(hits[0][5]), 2)
            self.assertTrue(all("老鼠仓" in t for _, t in hits[0][5]))

    def test_forum_mixed_by_rank_and_irrelevant_dropped(self):
        # #2247：精排分 <=0 的论坛帖不出；相关的和 wiki 行按名次轮流排，同名次 wiki 在前
        import contextlib, io
        from unittest import mock
        with tempfile.TemporaryDirectory() as d:
            put(d, "misc/README.md", "x")
            put(d, "misc/a.md", PAGE.format(name="a", desc="d", body="- 老鼠仓跟单按规则验证"))
            put(d, "misc/b.md", PAGE.format(name="b", desc="d", body="- 老鼠仓采集器部署"))
            hits = [dict(title="不相关帖", url="u0", snippet="", ce=-4.3), dict(title="相关帖", url="u1", snippet="", ce=1.2)]
            fake = mock.Mock(search=mock.Mock(return_value=hits))
            out = io.StringIO()
            with mock.patch.object(S, "forum_engine", fake), mock.patch.object(sys, "argv", ["search.py", "--root", d, "老鼠仓"]), \
                    contextlib.redirect_stdout(out):
                S.main()
            d = str(Path(d).resolve())
            heads = [l for l in out.getvalue().splitlines() if l.startswith(("【论坛】", d))]
            self.assertNotIn("不相关帖", out.getvalue())
            self.assertEqual(len(heads), 3)
            self.assertTrue(heads[0].startswith(d) and heads[1].startswith("【论坛】相关帖") and heads[2].startswith(d))


    def test_newer_dated_line_on_same_page_ranks_first_and_nothing_dropped(self):
        # 12-08: same fact written twice on one page; the line with the newer date goes first (gate wiki_search.decay,
        # reference day = newest line of the page). Undated lines are untouched; a page of only old lines is not decayed.
        import datetime
        today = datetime.date(2026, 12, 8)
        with tempfile.TemporaryDirectory() as d:
            put(d, "t/README.md", "x")
            put(d, "t/a.md", PAGE.format(name="a", desc="d", body="- 2026-11-01 题库命中 233 题\n- 2026-12-07 题库命中 216 题\n- 题库命中 无日期行"))
            put(d, "t/old.md", PAGE.format(name="old", desc="d", body="- 2026-01-01 题库命中 100 题"))
            idx = S.Index(Path(d), today=today)
            got = [(r, ln) for r, ln, _ in idx.search("题库命中", k=10)]
            self.assertEqual(len(got), 4)  # nothing dropped
            self.assertLess(got.index(("t/a.md", 10)), got.index(("t/a.md", 9)))  # 12-07 line before the 11-01 line
            w = {(idx.lines[i][0], idx.lines[i][1]): idx.weight[i] for i in range(len(idx.lines))}
            self.assertEqual(w[("t/old.md", 9)], w[("t/a.md", 11)])  # old-only page and undated line: same weight

    def test_newer_floor_of_same_thread_shown_first_among_extra_lines(self):
        with tempfile.TemporaryDirectory() as d:
            put(d, "t/README.md", "x")
            tag = lambda n: f" <!-- 帖 t0123456789·{n}楼 -->"
            body = "\n".join([f"- 召回测试结果甲 乙 丙 丁{tag(1)}", "- 别的帖 召回测试 一行", "- 另一帖 召回测试 两行",
                              f"- 召回测试新数{tag(5)}", "- 又一帖 召回测试 三行"])
            put(d, "t/a.md", PAGE.format(name="a", desc="d", body=body))
            hit = S.Index(Path(d)).search_pages("召回测试 结果 甲乙丙丁")[0]
            self.assertIn("新数", hit[5][0][1])  # the newer floor leads the extras

    def test_old_marks(self):
        with tempfile.TemporaryDirectory() as d:
            p = Path(d) / "p.md"
            p.write_text("# t\n## 现状\n- 跑完了\n- 曾以为 A → 其实 B\n## 历史\n- 还没跑完\n## 待办\n- x\n", encoding="utf-8")
            self.assertEqual(S.old_marks(p), {4, 6})

    def test_page_two_stage_and_link_hop(self):
        with tempfile.TemporaryDirectory() as d:
            put(d, "t/README.md", "x")
            put(d, "t/eval.md", PAGE.format(name="eval", desc="记忆召回评测结果", body="- 2026-12-07 #2511 小题库 233 题前 5 命中 216"))
            put(d, "t/old.md", PAGE.format(name="old", desc="旧记录", body="- 记忆召回评测见 [[target]]"))
            put(d, "t/target.md", PAGE.format(name="target", desc="杂项", body="- 2026-12-07 补充结论 64.4%"))
            idx = S.Index(Path(d))
            hits = idx.search_pages("记忆召回评测")
            rels = [h[0] for h in hits]
            self.assertIn("t/eval.md", rels)
            self.assertIn("t/target.md", rels)
            eval_hit = next(h for h in hits if h[0] == "t/eval.md")
            self.assertIn("216", eval_hit[2])

    def test_page_metadata_match_without_representative_row_does_not_crash(self):
        """A page-level match may have no printable body row.

        Natural-language queries can match a page description while all of its
        rows are headings or link-only rows.  Search must skip that page rather
        than indexing an empty scored_rows list.
        """
        with tempfile.TemporaryDirectory() as d:
            put(d, "x/README.md", "x")
            put(d, "x/links.md", PAGE.format(
                name="links", desc="工作区交接 外部任务 夜间整理 原话核对",
                body="# 目录\n- 相关内容 → [[target]]"))
            put(d, "x/target.md", PAGE.format(
                name="target", desc="可检索页面", body="- 工作区交接 外部任务的实际记录"))
            hits = S.Index(Path(d)).search_pages("工作区交接 外部任务")
            self.assertTrue(hits)
            self.assertNotIn("links.md", [row[0] for row in hits])

if __name__ == "__main__":
    unittest.main()
