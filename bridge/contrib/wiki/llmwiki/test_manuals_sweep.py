"""manuals.sweep on a throwaway skills dir, links dir, archive and wiki; no live home."""
import atexit
import json
import shutil
import os
import sys
import tempfile
import time
import unittest
from pathlib import Path

ROOT = Path(tempfile.mkdtemp(prefix=".manuals-sweep-", dir=Path.home()))  # 手册里的路径只认家目录下的
os.environ.update(MANUALS_SKILLS=str(ROOT / "skills"), MANUALS_LINKS=str(ROOT / "links"), MANUALS_ARCHIVE=str(ROOT / "archive"),
                  MANUALS_WIKI=str(ROOT / "wiki"), MANUALS_NO_COMMIT="1", MANUALS_OPEN_ROOTS=str(ROOT / "sessions"))
atexit.register(shutil.rmtree, ROOT, True)
sys.path.insert(0, str(Path(__file__).resolve().parent))
import manuals as M  # noqa: E402

DAY = 86400


def skill(name, body):
    d = ROOT / "skills" / name
    d.mkdir(parents=True)
    (d / "SKILL.md").write_text(f"---\nname: {name}\ndescription: {name} 手册\n---\n{body}\n")
    (ROOT / "links").mkdir(exist_ok=True)
    (ROOT / "links" / name).symlink_to(d)


class Sweep(unittest.TestCase):
    def test_sweep(self):
        now = time.time()
        old = time.strftime("%Y-%m-%d", time.localtime(now - 30 * DAY))
        new = time.strftime("%Y-%m-%d", time.localtime(now - 3 * DAY))
        moved_new = ROOT / "runtime/lead"
        moved_new.mkdir(parents=True)
        (moved_new / "board").write_text("")
        M.MOVED = {str(ROOT / "lead") + "/": str(moved_new) + "/"}
        skill("idle", "## 起步\n- 跑 `/Users/nobody/gone/x.sh`\n## 坑\n- `/Users/nobody/also-gone` 不存在，别找")
        skill("used", f"## 起步\n- 用 `{ROOT}/lead/board`")
        skill("young", "## 起步\n- 没路径")
        skill("vendor", "## 起步\n- 没路径")  # 别的软件装的：挪走会被它当场装回来
        (ROOT / "skills/vendor/.pebrel-managed").write_text("x")
        idx = ROOT / "wiki" / M.INDEX
        idx.parent.mkdir(parents=True)
        idx.write_text("# 自动起草的操作手册\n" + "".join(f"- 手册 {n}（{d} 夜里起草）：x；正文 y，用到才读\n"
                                                    for n, d in (("idle", old), ("used", old), ("young", new), ("vendor", old))))
        ses = ROOT / "sessions/p"
        ses.mkdir(parents=True)
        ts = time.strftime("%Y-%m-%dT%H:%M:%S.000Z", time.gmtime(now - 2 * DAY))
        lines = [  # used 被读过；idle 只被改过（不算打开）
            {"type": "assistant", "timestamp": ts, "message": {"content": [
                {"type": "tool_use", "name": "Read", "input": {"file_path": str(ROOT / "skills/used/SKILL.md")}}]}},
            {"type": "assistant", "timestamp": ts, "message": {"content": [
                {"type": "tool_use", "name": "Bash", "input": {"command": f"sed -i '' s/a/b/ {ROOT}/skills/idle/SKILL.md"}}]}},
        ]
        (ses / "s.jsonl").write_text("\n".join(json.dumps(l) for l in lines) + "\n")
        out = M.sweep("2099-01-01", now=now)
        acts = {(a, w.split(" ")[0].rstrip(":")) for a, w in out}
        self.assertIn(("archived", "idle"), acts)
        self.assertNotIn(("archived", "used"), acts)
        self.assertNotIn(("archived", "young"), acts)
        self.assertNotIn(("archived", "vendor"), acts)
        self.assertTrue((ROOT / "skills/vendor/SKILL.md").exists())
        self.assertIn(("paths-fixed", "used"), acts)
        self.assertTrue((ROOT / "archive/idle/SKILL.md").exists())
        self.assertFalse((ROOT / "skills/idle").exists() or (ROOT / "links/idle").is_symlink())
        self.assertTrue((ROOT / "links/used/SKILL.md").exists())
        self.assertIn(str(moved_new / "board"), (ROOT / "skills/used/SKILL.md").read_text())
        self.assertIn("下架 idle", (ROOT / "wiki" / M.ARCHIVE_PAGE).read_text())
        arch = (ROOT / "archive/idle/SKILL.md").read_text()
        self.assertIn("夜里查路径（2099-01-01）", arch)
        self.assertIn("/Users/nobody/gone/x.sh", arch)
        self.assertNotIn("also-gone；", arch.split("\n")[4])  # 坑里写明不存在的不标
        again = M.sweep("2099-01-01", now=now)  # 第二晚：不再挪、不再改
        self.assertFalse([a for a, _ in again if a in ("archived", "paths-fixed")])


class PathRules(unittest.TestCase):
    def test_split_page_and_output_file(self):
        d = ROOT / "pr" / "page"
        d.mkdir(parents=True)
        (d / "page.md").write_text("x")
        split_from = str(ROOT / "pr" / "page.md")
        text, n = M.fix_paths(f"看 {split_from} 那页\n")
        self.assertEqual((text, n), (f"看 {d / 'page.md'} 那页\n", 1))
        gone = str(ROOT / "pr" / "nope.txt")
        self.assertEqual(M.dead_paths(f"## 步骤\n- 跑 x > {gone}\n- curl -o {gone}\n"), [])
        self.assertEqual(M.dead_paths(f"## 步骤\n- 读 {gone}\n"), [gone])


if __name__ == "__main__":
    unittest.main()
