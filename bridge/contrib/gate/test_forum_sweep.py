"""06:00 扫尾（forum_threads.assign）：没标帖的楼用 ingest 同一个落帖函数（forum_rules.plan）分进帖（用户 11-30「定时总结也要改」）：
python3 -I contrib/gate/test_forum_sweep.py"""
import json, os, subprocess, sys, tempfile, unittest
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
        self.boards = self.d.parent / (self.d.name + "-boards.json")  # 版块表放库外临时文件，不碰线上表
        self.addCleanup(lambda: self.boards.unlink(missing_ok=True))
        self.boards.write_text(json.dumps({"ai": "AI"}), encoding="utf-8")
        for p in (patch.object(fs, "WIKI", self.d), patch.object(fs, "roots", lambda: [self.d]),
                  patch.dict(os.environ, {"FORUM_BOARDS": str(self.boards)})):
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

    def test_limit(self):
        stat = forum_threads.assign(limit=0, ask_fn=no_ask)
        self.assertEqual((stat["asked"], stat["left"]), (0, 1))

    def test_new_board_named_once(self):
        """新目录出现：扫尾用 forum_rules.ensure_boards 补版块名（12-01「先定全局版块表」），表里有的不再问。"""
        (self.d / "mac").mkdir()
        (self.d / "mac/README.md").write_text("# Mac 和家里设备\n", encoding="utf-8")
        (self.d / "mac/disp.md").write_text("# 显示器\n\n## 现状\n- 显示器 4K <!-- 帖 t1111111111·1楼 结论 题「显示器」 -->\n", encoding="utf-8")
        self.git("add", "-A")
        self.git("commit", "-qm", "mac")
        asked = []

        def ask(prompt):
            asked.append(prompt)
            if prompt.startswith("给记忆论坛的版块起中文名"):
                return json.dumps({"boards": {"mac": "Mac 设置"}})
            return json.dumps({"threads": [{"thread": 0, "items": [0], "conclusion": None}]})
        forum_threads.assign(ask_fn=ask)
        self.assertEqual(R.load_boards(self.boards), {"ai": "AI", "mac": "Mac 设置"})
        self.assertEqual(sum("mac｜Mac 和家里设备｜显示器" in x for x in asked), 1, asked)
        asked.clear()
        forum_threads.assign(ask_fn=ask)
        self.assertFalse([x for x in asked if x.startswith("给记忆论坛的版块起中文名")])

    def test_default_route_is_free_pool(self):
        self.assertEqual(R.FREE_MODEL, "oracle/deepseek-v4.1-flash")
        self.assertTrue(R.FREE_BASE.startswith("http://127.0.0.1:"))


if __name__ == "__main__":
    unittest.main()
