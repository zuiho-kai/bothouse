# #2156：用户原话节里顺带贴的链接（聊别的事时贴的推文）不再逼交接附参考图、也不再给 ws-pass 当参考比；
# 用户说了要照参考做，原话节的链接照旧算。另：队友名字不带「（bot）」时不算用户原话。
import os, sys, tempfile, unittest
from pathlib import Path
HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import _handoff_rules as R  # noqa: E402

LINK = "https://x.com/a/status/1"
C = {"id": "ref_local", "type": "ref_local", "skip_heading_re": "程序",
     "link_re": r"https?://(?:[A-Za-z0-9-]+\.)*x\.com(?:/[^\s]*)?", "hint_re": "参考图",
     "url_re": r"https?://[^\s]+", "local_re": r"(?:~|/Users/[^/\s]+)/work/ref/[^\s]+",
     "media_re": r"\.(png|mp4)$", "msg": "缺参考图 {links}", "missing_msg": "不存在 {items}",
     "quote_section": "用户原话", "quote_need_re": "照着|抄|参考"}


class RefLocalQuoteTest(unittest.TestCase):
    def mat(self, text, c=C):
        return R.ref_material(text, c, "-")

    def test_unrelated_link_in_quote_ignored(self):
        t = f"# 改检查\n## 用户原话\nzuiho_kai（11-29 19:51，原样）：\n{LINK}\n\nzuiho_kai（11-29 20:14，原样）：\n记忆有没有被掺屎\n## 总目标\n修\n"
        self.assertEqual(self.mat(t)[0], [])
        self.assertIsNone(R._check(C, t.splitlines(), "-"))

    def test_quote_link_counts_when_user_asks_to_copy(self):
        t = f"## 用户原话\nzuiho_kai：\n{LINK}\n\nzuiho_kai：\n照着这个做\n## 总目标\n出图\n"
        self.assertEqual(self.mat(t)[0], [LINK])
        self.assertIn("缺参考图", R._check(C, t.splitlines(), "-"))

    def test_link_named_outside_quote_still_counts(self):
        t = f"## 用户原话\nzuiho_kai：\n修个 bug\n## 总目标\n照 {LINK} 的排版改\n"
        self.assertEqual(self.mat(t)[0], [LINK])

    def test_old_rule_without_quote_keys_unchanged(self):
        c = {k: v for k, v in C.items() if not k.startswith("quote_")}
        t = f"## 用户原话\nzuiho_kai：\n{LINK}\n"
        self.assertEqual(self.mat(t, c)[0], [LINK])

    def test_teammate_without_bot_tag_is_not_user(self):
        import _source, _team
        d = Path(tempfile.mkdtemp())
        team = d / "gate-team.json"
        team.write_text('{"lead": {"name": "橘", "id": "9"}, "subs": {"longniang": {"name": "龙娘", "id": "1"}}}', encoding="utf-8")
        old = os.environ.get("GATE_TEAM")
        os.environ["GATE_TEAM"] = str(team)
        _team._TEAM = None
        try:
            if _team._load() is None:
                self.skipTest("团队文件格式不认")
            self.assertFalse(_source.is_user("龙娘", "【龙娘】【接】本龙的判断是"))
            self.assertFalse(_source.is_user("用户", "【龙娘】请看这条审稿意见"))
            self.assertFalse(_source.is_user("用户", "@龙娘(你)"))
            self.assertTrue(_source.is_user("zuiho_kai", "改，并行"))
        finally:
            import importlib, lead
            _team._TEAM = None
            importlib.reload(lead)
            if old is None:
                os.environ.pop("GATE_TEAM", None)
            else:
                os.environ["GATE_TEAM"] = old


if __name__ == "__main__":
    unittest.main()
