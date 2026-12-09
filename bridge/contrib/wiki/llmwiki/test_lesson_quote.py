"""#2359 经验带原话和错成什么、事实原样记（用户 12-04「都做 看看有用吗」）：python3 -I contrib/wiki/llmwiki/test_lesson_quote.py -v
全在临时目录里跑，不碰线上 wiki。"""
import os, sys, tempfile, unittest
from pathlib import Path
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
ART = Path(tempfile.mkdtemp(prefix="lesson-quote-", dir=os.environ.get("WIKI_TEST_ARTIFACTS")))
os.environ["WIKI_DIR"] = str(ART / "import-only")
os.environ["WIKI_BRIDGE_CONFIG"] = str(ART / "missing.toml")
os.environ["AGENT_SESSIONS_DIR"] = str(ART / "sessions")
import ingest as I  # noqa: E402

CITES = {"U1": ("12-03", "abcd1234", "我们不是2个号么，应该32并发")}
PACK = "USER [12-03 12:24] U1: 我们不是2个号么，应该32并发\n助手定的并发是 12 路"


def write(items, page_text="# 教训\n## 关键事实\n"):
    d = Path(tempfile.mkdtemp(dir=ART))
    page = d / "lessons.md"
    page.write_text(page_text, encoding="utf-8")
    with patch.object(I, "lesson_pages", lambda root=None: [page]), patch.object(I, "WIKI", d), \
            patch.object(I, "log", lambda *a: None), patch.object(I, "said_anywhere", lambda: []):
        I._lesson_write(items, "2026-12-03", I.make_fill(CITES, "2026-12-03"), PACK)
    return page.read_text(encoding="utf-8")


class LessonQuote(unittest.TestCase):
    def test_fact_kept_verbatim_with_quote_and_wrong_on_the_head_line(self):
        text = write([{"类": "事实", "内容": "两个号，应该 32 并发", "场景": "定并发数", "来源": "U1",
                       "原话": "U1", "错成": "并发定成 12 路", "对象": ["并发"]}])
        head = next(l for l in text.split("\n") if l.startswith(I.LESSON_HEAD))
        self.assertIn("事实：两个号，应该 32 并发", head)
        self.assertIn("当时用户「我们不是2个号么，应该32并发」", head)
        self.assertIn("错成：并发定成 12 路", head)

    def test_quote_is_the_whole_correction_without_reply_head(self):
        cites = {"U1": ("12-03", "abcd1234", "[00:37] [回复 Claude橘：【结论】你说得对，代码地图本来是有的。] 先不要，先暂停。\n让fable看看")}
        self.assertEqual(I.said_text("U1", cites), "「先不要，先暂停。 让fable看看」")

    def test_again_adds_wrong_to_evidence(self):
        text = write([{"同": "先查后说", "来源": "U1", "错成": "并发定成 12 路"}],
                     "# 教训\n## 关键事实\n- 经验：先查后说（场景：答事实）\n  - 12-01 旧证据\n")
        self.assertIn("（错成：并发定成 12 路）", text)

    def test_evidence_line_stays_within_the_line_limit(self):
        """#2607: a long 来源 plus 错成 made a 303-character line and threw the whole reflection away."""
        text = write([{"同": "先查后说", "来源": "U1" + "长" * 400, "错成": "错" * 60}],
                     "# 教训\n## 关键事实\n- 经验：先查后说（场景：答事实）\n  - 12-01 旧证据\n")
        self.assertIn("（错成：" + "错" * 60 + "）", text)
        self.assertLessEqual(max(map(len, text.split("\n"))), I.lint.BODY_LINE)

    def test_new_lesson_without_wrong_goes_back(self):
        self.assertEqual(I.lesson_missing([{"内容": "先查后说", "来源": "U1"}]), ["先查后说"])
        self.assertEqual(I.lesson_missing([{"同": "先查后说", "来源": "U1"}]), [])
        msg = I.delivery_render('{"经验": [{"内容": "先查后说", "来源": "U1"}]}', "2026-12-03", CITES, PACK)
        self.assertIn("错成", msg)

    def test_both_prompts_carry_the_rules(self):
        for sop in (I.SOP_REFLECT_JSON, I.SOP_DELIVERY):
            self.assertIn("不抽象、不改写成方法论", sop)
            self.assertIn("\"错成\"", sop)


if __name__ == "__main__":
    unittest.main()
