"""lint: the end-of-line forum tag (<!-- 帖 t…·N楼 … -->) is not part of the body when checking the provenance tag."""
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import lint  # noqa: E402


class FloorTagProvenance(unittest.TestCase):
    def test_provenance_before_floor_tag(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            (root / "misc").mkdir()
            (root / "MEMORY.md").write_text("- [misc](misc/README.md) — t\n", encoding="utf-8")
            (root / "misc/README.md").write_text("# misc — t\n- [p](p.md) — t\n", encoding="utf-8")
            (root / "misc/p.md").write_text(
                "---\nname: p\ndescription: t\nscope: t\n---\n# t\n## 现状\n"
                "- 一条事实｜源：亲验 <!-- 帖 t0123456789·1楼 结论 -->\n"
                "- 二条事实｜源：原话 · 2026-11-30 <!-- 帖 t0123456789·2楼 -->\n"
                "- 三条事实｜源：猜的 <!-- 帖 t0123456789·3楼 -->\n", encoding="utf-8")
            errs = [e for e in lint.check(root)[0] if "provenance" in e]
            self.assertEqual(len(errs), 1, errs)
            self.assertIn("'｜源：猜的'", errs[0])


if __name__ == "__main__":
    unittest.main()
