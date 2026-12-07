"""团队工作手册谁回话都附（#2255 起不看谁当主）：python3 -I contrib/gate/test_lead_playbook.py（不加载模型）"""
import re
import json, os, shutil, subprocess, sys, tempfile, unittest
from pathlib import Path

_tmp = tempfile.mkdtemp()
os.environ["GATE_SETUP_DIR"] = _tmp
os.environ["GATE_LEAD_FILE"] = str(Path(_tmp) / "gate-lead.json")
os.environ["GATE_WIKI"] = "off"
for k in ("GATE_TEAM", "GATE_PLAYBOOK"):
    os.environ.pop(k, None)
sys.path.insert(0, str(Path(__file__).resolve().parent))
import ctxsvc, lead  # noqa: E402

# 和别的测试一起跑（pytest）时 lead 可能早被别的测试按线上目录导入过，上面的环境变量不再生效；
# 2026-10-28 17:09 就这样把 set_lead("dsh-claude") 写进了线上 lead.json，桥认不出主角色、任务板全被删。
lead.LEAD_FILE = Path(os.environ["GATE_LEAD_FILE"])

MARK = "队友空着，就给她们安排活"


def has_playbook(bot):
    return any(MARK in (x.get("desc") or "") for x in ctxsvc.context({"bot": bot, "text": "在吗"})["wiki"])


class T(unittest.TestCase):
    def tearDown(self):
        Path(os.environ["GATE_LEAD_FILE"]).unlink(missing_ok=True)

    def test_every_member_gets_playbook(self):
        # #2255 用户 12-02「主模型很多的东西没必要搞特殊性，应该通用化」：以前只附主角色，次角色接工作区时收不到
        for k in lead.KEYS:
            self.assertTrue(has_playbook(k), k)

    def test_after_switch_everyone_gets_it_again(self):
        new = lead.KEYS[1]
        lead.set_lead(new)
        self.assertTrue(has_playbook(new))
        self.assertTrue(has_playbook(""))
        self.assertIn(lead.state()["at"], lead.playbook(new)["path"])  # 换主后 path 变，cc-connect 会再推一次

    def test_auto_selected_lead_is_no_user_switch(self):
        # #597 G32：安装时自动选的主角色（bridge setup_dsh_team.go 写 "auto": true）不算用户切换，每一轮都不附「用户切换」段
        f = Path(os.environ["GATE_LEAD_FILE"])
        f.write_text(json.dumps({"lead": "", "name": lead.NAME[""], "at": "2026-10-25T21:38:09Z", "auto": True}))
        for k in lead.KEYS:
            self.assertIsNone(lead.identity(k), k)
            self.assertFalse(any("用户切换" in x["path"] for x in ctxsvc.context({"bot": k, "text": "在吗"})["wiki"]), k)
        self.assertTrue(has_playbook(""))
        # 用户一句话选了同一个：这才是切换，写成不带 auto，身份段出现（主角色收到一句确认的提示）
        self.assertTrue(lead.set_lead(""))
        self.assertNotIn("auto", json.loads(f.read_text()))
        self.assertIn("用户切换", lead.identity("")["path"])
        self.assertFalse(lead.set_lead(""))  # 再说一遍不重写

    def test_user_choice_without_auto_still_notes_switch(self):
        # PATCH /collab/api/lead（dsh/collab/lead-state.mjs LeadState.set）写 {lead,name,at}，不带 auto
        Path(os.environ["GATE_LEAD_FILE"]).write_text(json.dumps({"lead": lead.KEYS[1], "name": "x", "at": "2026-10-26T01:00:00Z"}))
        self.assertIn("用户切换", lead.identity(lead.KEYS[1])["path"])

    def test_first_rule_is_assign_idle_teammates(self):
        for name in ("PLAYBOOK.zh-CN.md", "PLAYBOOK.md"):
            text = (Path(__file__).resolve().parent.parent / "lead" / name).read_text(encoding="utf-8")
            first = next(l for l in text.splitlines() if l.startswith("## "))
            self.assertTrue("队友空着" in first or "idle" in first, (name, first))


class SameWord(unittest.TestCase):
    """DSH 成员带 bot=dsh:<id>，桥 bot 带键；两边都叫 claude 也各认各的（gate-context.mjs、lead.member）。"""

    def setUp(self):
        self.saved = (list(lead.KEYS), dict(lead.NAME), dict(lead.ID), dict(lead.ALIASES))
        lead.configure({"lead": {"name": "橘", "aliases": ["juzi"], "id": "111"},
                        "subs": {"claude": {"name": "Claude", "aliases": [], "id": "222"},
                                 "dsh-claude": {"name": "DSH Claude", "aliases": ["claude"], "id": "claude", "kind": "dsh"}}})

    def tearDown(self):
        Path(os.environ["GATE_LEAD_FILE"]).unlink(missing_ok=True)
        keys, name, ids, aliases = self.saved
        lead.configure({"lead": {"name": name[""], "aliases": aliases[""], "id": ids.get("")},
                        "subs": {k: {"name": name[k], "aliases": aliases[k], "id": ids.get(k)} for k in keys if k}})

    def test_dsh_lead_gets_short_playbook(self):
        lead.set_lead("dsh-claude")
        short = lead.playbook("dsh:claude")["desc"]
        self.assertIn("DSH 版", short)
        self.assertIn("【开工作区】", short)
        for gone in ("ws-handoff", "ws-forward", "ws-up", "board pause", "bothouse workspace new"):
            self.assertNotIn(gone, short)
        self.assertIn("ws-handoff", lead.playbook("dsh-claude")["desc"])  # 桥 bot 带键，照发完整版

    def test_member_by_namespace(self):
        self.assertEqual(lead.member("claude"), "claude")
        self.assertEqual(lead.member("dsh:claude"), "dsh-claude")
        self.assertEqual(lead.member("222"), "222")  # 桥 bot 不走 id 映射
        self.assertEqual(lead.member("dsh:222"), "dsh:222")  # 非 DSH 条目的 id 不认
        self.assertEqual(lead.member("dsh:nobody"), "dsh:nobody")

    def test_dsh_member_gets_short_bridge_bot_full(self):
        # 谁当主都一样：DSH 成员拿短版，桥 bot 拿完整版（#2255）
        for who in ("dsh-claude", "claude"):
            lead.set_lead(who)
            self.assertIn("DSH 版", lead.playbook("dsh:claude")["desc"])
            self.assertIn("ws-handoff", lead.playbook("claude")["desc"])


DM_MARK = "部门经理"


class FakeBoard:
    def __init__(self, items):
        self._items = items
        self._f = Path(_tmp) / "board.jsonl"
        self._f.write_text("")

    def _path(self, name):
        return self._f

    def items(self):
        return self._items

    def __getattr__(self, name):  # in_chat、fmt、waits_user 照用真的
        return getattr(ctxsvc.board if ctxsvc.board is not self else self._real, name)


class DeptManager(unittest.TestCase):
    """工作区里有绑定的活 → 在那干活的角色收到部门经理做法，不看谁当主（#2255）；聊天频道、暂停的活都不收。"""

    def setUp(self):
        self.saved = FakeBoard._real = ctxsvc.board
        lead.DEPT_MANAGER = Path(__file__).resolve().parent.parent / "lead" / lead.DEPT_MANAGER_NAME

    def tearDown(self):
        ctxsvc.board = self.saved
        Path(os.environ["GATE_LEAD_FILE"]).unlink(missing_ok=True)

    def got(self, bot, key):
        return [x for x in ctxsvc.context({"bot": bot, "text": "在吗", "key": key})["wiki"] if DM_MARK in x["path"]]

    def test_workspace_lead_gets_it(self):
        ctxsvc.board = FakeBoard([{"id": 7, "what": "a", "ws": "discord:9"}, {"id": 8, "what": "b", "ws": "discord:5", "paused": True}])
        hit = self.got("", "discord:9:u1")
        self.assertEqual(len(hit), 1)
        self.assertIn("#7", hit[0]["path"])
        cid = re.search(r"\[#([0-9a-f]{8})\]$", hit[0]["desc"]).group(1)  # 只推目录行，正文按编号存进正文库
        self.assertIn("总部", (ctxsvc.store_dir() / f"{cid}.md").read_text(encoding="utf-8"))
        self.assertEqual(self.got("", "discord:1"), [])  # 聊天频道
        self.assertEqual(self.got("", "discord:5"), [])  # 暂停的活
        for k in lead.KEYS[1:]:
            self.assertEqual(len(self.got(k, "discord:9")), 1, k)  # 次角色在工作区干活也收到（#2255）

    def test_off(self):
        ctxsvc.board = FakeBoard([{"id": 7, "what": "a", "ws": "discord:9"}])
        lead.DEPT_MANAGER = None
        self.assertEqual(self.got("", "discord:9"), [])


HERE = Path(__file__).resolve().parent
# 装包后的布局：gate 脚本在 <数据目录>/gate（embed_gate.go），lead 工具在 <数据目录>/collaboration/runtime/lead（lead_tools.go）
GATE_FILES = ("ctxsvc.py", "standing_limits.json", "wiki_search.py", "lead.py", "board.py", "datadir.py", "filelock.py", "team.example.json")
PROBE = ("import sys; sys.path.insert(0, '.'); import json, ctxsvc, lead; print(json.dumps({'pb': str(lead.PLAYBOOK), 'hit': any(%r in (x.get('desc') or '') "
         "for x in ctxsvc.context({'bot': '', 'text': '在吗'})['wiki'])}))" % MARK)


class Installed(unittest.TestCase):
    def setUp(self):
        self.data = Path(tempfile.mkdtemp())
        (self.data / "gate").mkdir()
        for f in GATE_FILES:
            shutil.copy(HERE / f, self.data / "gate" / f)

    def tearDown(self):
        shutil.rmtree(self.data, ignore_errors=True)

    def probe(self):
        env = {k: v for k, v in os.environ.items()
               if not k.startswith(("GATE_", "BOTHOUSE_", "CC_", "DISCORD_"))}
        env.update(BOTHOUSE_DATA_DIR=str(self.data), GATE_SETUP_DIR=str(self.data), GATE_WIKI="off", HOME=str(self.data))
        out = subprocess.run([sys.executable, "-I", "-c", PROBE], cwd=self.data / "gate", env=env,
                             capture_output=True, text=True, check=True).stdout
        return json.loads(out.strip().splitlines()[-1])

    def test_installed_lead_tools_playbook_reaches_lead(self):
        shutil.copytree(HERE.parent / "lead", self.data / "collaboration" / "runtime" / "lead")
        r = self.probe()
        self.assertEqual(Path(r["pb"]), self.data / "collaboration" / "runtime" / "lead" / "PLAYBOOK.zh-CN.md")
        self.assertTrue(r["hit"])

    def test_no_lead_tools_no_playbook_no_error(self):
        self.assertFalse(self.probe()["hit"])


if __name__ == "__main__":
    unittest.main()
