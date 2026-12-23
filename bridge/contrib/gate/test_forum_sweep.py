"""06:00 扫尾（forum_threads.assign）：没标帖的楼用 ingest 同一个落帖函数（forum_rules.plan）分进帖（用户 11-30「定时总结也要改」）：
python3 -I contrib/gate/test_forum_sweep.py"""
import json, subprocess, sys, tempfile, unittest
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import forum_scores as fs  # noqa: E402
import forum_threads  # noqa: E402

R = fs.rules
TID = "t0123456789"
PAGE = ("---\nname: h3\ndescription: H3\n---\n# H3 本机出视频\n\n## 现状\n"
        f"- 原版 H3 重下好了，能出片，每镜约 90 秒 <!-- 帖 {TID}·1楼 结论 题「H3 本机出视频」 述「本机 H3 能不能出片」 -->\n"
        f"- 批量入口走常驻列表，一进程出完自动退出 <!-- 帖 {TID}·2楼 -->\n"
        f"- 权重在 ~/ai/h3/weights，共 41 GB <!-- 帖 {TID}·3楼 -->\n"
        "- 新加的一条：Metal 引擎比 MPS 快 18%\n")
FRESH = "---\nname: x\ndescription: x\n---\n# 壁纸\n\n## 现状\n- 换个壁纸颜色看看\n- 壁纸放大到 4K 用 ComfyUI\n- 壁纸存在 Pictures 里\n"


def no_ask(_):
    raise AssertionError("不该问模型")


class Sweep(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.d = Path(tmp.name)
        (self.d / "ai").mkdir()
        (self.d / "ai/README.md").write_text("x", encoding="utf-8")
        (self.d / "ai/h3.md").write_text(PAGE, encoding="utf-8")
        self.git = lambda *a: subprocess.run(["git", "-C", str(self.d), *a], capture_output=True, text=True, check=True)
        self.git("init", "-q")
        self.git("config", "user.email", "t@t")
        self.git("config", "user.name", "t")
        self.git("add", "-A")
        self.git("commit", "-qm", "init")
        for p in (patch.object(fs, "WIKI", self.d), patch.object(fs, "roots", lambda: [self.d])):
            p.start()
            self.addCleanup(p.stop)

    def page(self, r="ai/h3.md"):
        return (self.d / r).read_text(encoding="utf-8").split("\n")

    def test_untagged_line_joins_existing_thread_and_commits(self):
        ask = lambda _: json.dumps({"threads": [{"thread": 0, "items": [0], "conclusion": None}]})
        stat = forum_threads.assign(ask_fn=ask)
        row = next(x for x in self.page() if "Metal 引擎" in x)
        self.assertEqual(R.parse(row).tid, TID, row)
        self.assertEqual(R.untagged({"ai/h3.md": self.page()}), [])
        self.assertEqual(stat["pages_changed"], 1)
        self.assertIn("扫尾", self.git("log", "-1", "--format=%s").stdout)

    def test_model_fails_line_left(self):
        def boom(_):
            raise OSError("号池不通")
        stat = forum_threads.assign(ask_fn=boom)
        self.assertEqual(self.page(), PAGE.split("\n"))
        self.assertEqual(stat["pages_changed"], 0)

    def test_dirty_topic_held_and_dry_writes_nothing(self):
        (self.d / "ai/h3.md").write_text(PAGE + "- 别人没提交的一行\n", encoding="utf-8")
        self.assertEqual(forum_threads.assign(ask_fn=no_ask)["held"], 1)
        self.git("checkout", "--", "ai/h3.md")
        ask = lambda _: json.dumps({"threads": [{"thread": 0, "items": [0], "conclusion": None}]})
        forum_threads.assign(dry=True, ask_fn=ask)
        self.assertEqual(self.page(), PAGE.split("\n"))

    def test_all_history_page_not_asked_not_counted(self):
        # 整页都在「## 历史」节：结论楼只能落在历史节，机器验必败；不进夜间分帖、不问模型、不算 topics/errors
        hist = "---\nname: n\ndescription: n\n---\n# 历史\n\n## 历史\n" + "".join(
            f"- 明早待办（11-{d} 反思）：第 {d} 条旧待办原文，已处理。\n" for d in range(10, 15))
        (self.d / "ai/nov-history.md").write_text(hist, encoding="utf-8")
        self.git("add", "-A")
        self.git("commit", "-qm", "hist")
        asked = []

        def ask(text):  # h3 页的新行要问；历史页不该出现在提示词里
            asked.append(text)
            return json.dumps({"threads": [{"thread": 0, "items": [0], "conclusion": None}]})
        stat = forum_threads.assign(ask_fn=ask)
        self.assertEqual((stat["topics"], stat["asked"], stat["errors"]), (1, 1, 0))
        self.assertNotIn("nov-history", asked[0])
        self.assertEqual((self.d / "ai/nov-history.md").read_text(encoding="utf-8"), hist)

    def test_limit(self):
        stat = forum_threads.assign(limit=0, ask_fn=no_ask)
        self.assertEqual((stat["asked"], stat["left"]), (0, 1))

    def test_default_route_requires_explicit_config(self):
        import os
        from unittest.mock import patch
        self.assertEqual(R.FREE_MODEL, "")
        self.assertEqual(R.FREE_BASE, "")
        clean_env = {k: "" for k in ("FORUM_THREADS_BASE", "FORUM_THREADS_MODEL",
                                     "BOTHOUSE_AUX_BASE_URL", "BOTHOUSE_AUX_MODEL",
                                     "CC_CONFIG_PATH", "CC_DATA_DIR", "BOTHOUSE_DATA_DIR")}
        with patch.dict(os.environ, clean_env, clear=False):
            with self.assertRaises(RuntimeError):
                R.free_ask("ping")


if __name__ == "__main__":
    unittest.main()
