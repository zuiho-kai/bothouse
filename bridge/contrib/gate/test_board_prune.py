"""暂停条目自动收起（board.auto_prune）回放 + 单测：python3 -I test_board_prune.py
合成回放样本：8 条暂停待清理条目与 6 条保留条目，覆盖合并 PR、并入主线、刚暂停、等用户回复等判据。"""
import json, os, shutil, subprocess, sys, tempfile, time, unittest
from datetime import datetime, timezone
from pathlib import Path
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
TMP = tempfile.mkdtemp()
FAKEBIN = Path(TMP) / "fakebin"
FAKEBIN.mkdir()
GH_LOG = Path(TMP) / "gh.log"
# 假 gh：记一次调用，输出 FAKE_GH_OUT（没设就失败 = gh 查不到）
(FAKEBIN / "gh").write_text(f'#!/bin/sh\necho call >> "{GH_LOG}"\n[ -n "$FAKE_GH_OUT" ] || exit 1\nprintf %s "$FAKE_GH_OUT"\n')
(FAKEBIN / "gh").chmod(0o755)
# 先导入时就指向临时目录：否则 board.DIR 落在默认的产品目录，tearDown 还原后同进程的别的测试会写真数据
os.environ.setdefault("BOARD_DIR", TMP)
# #699 D：board done/pause/wait 先问桥改状态；测试里的「没有桥」只回 transition（known=false），别的命令都失败
NOBRIDGE = os.path.join(tempfile.mkdtemp(), "nobridge")
with open(NOBRIDGE, "w") as _f:
    _f.write('#!/bin/sh\n[ "$2" = transition ] && { echo \'{"known":false}\'; exit 0; }\n'
             '[ "$2" = check ] && { echo \'{"allowed":true,"message":"current task verified"}\'; exit 0; }\nexit 1\n')
os.chmod(NOBRIDGE, 0o755)
import board  # noqa: E402

# 环境和 board.DIR 在模块开始/结束时设/还原：pytest 同进程跑多个测试文件时，board 可能已被别的文件按它的
# BOARD_DIR 导入过（DIR 是导入时定的），不改这里会和子进程读的 BOARD_DIR 对不上
_SAVED = {}


def setUpModule():
    _SAVED["env"] = dict(os.environ)
    _SAVED["dir"] = board.DIR
    os.environ["BOARD_DIR"] = TMP
    for k in ("CC_SESSION_KEY", "FAKE_GH_OUT"):
        os.environ.pop(k, None)
    os.environ["BOARD_PR_REPO"] = "zuiho-kai/bothouse"
    os.environ["CC_BIN"] = NOBRIDGE
    os.environ["PATH"] = f"{FAKEBIN}:{os.environ['PATH']}"
    board.DIR = Path(TMP)


def tearDownModule():
    os.environ.clear()
    os.environ.update(_SAVED["env"])
    board.DIR = _SAVED["dir"]

SAMPLES = [341, 462, 467, 557, 574, 575, 583, 584]
# 闲置起点不早于暂停时刻（PR #457 审查第 1 条）后，#583 #584 是 10-26 10:31 才暂停的（手动清时只暂停了 22 分钟），
# 8 小时档也不再按③收；它们当时被清靠的是暂停前很久没汇报，那正是审查指出的误收。照实不收，不为凑样本放宽。
PAUSED_JUST_NOW = {583, 584}
KEEP = [589, 591, 600, 602, 607, 609]
NOW = datetime(2026, 10, 26, 10, 53).timestamp()  # 手动清的时刻（本机时区）
# PR259 / PR297 的真实合并时刻（gh pr view --json mergedAt）
GH_DATA = {"data": {"repository": {
    "pr259": {"number": 259, "state": "MERGED", "mergedAt": "2026-10-24T16:27:08Z", "closedAt": "2026-10-24T16:27:08Z"},
    "pr297": {"number": 297, "state": "MERGED", "mergedAt": "2026-10-25T06:53:08Z", "closedAt": "2026-10-25T06:53:08Z"}}}}
BOARD = [
    {"id": 341, "what": "清理积压 PR 列表", "where": "notes/pr-backlog.md", "status": "待继续：剩余旧草稿 PR 待整理清单后批量处理", "who": "角色D", "at": "10-25 20:42", "paused": "10-25 20:42", "pause_why": "本日收尾：暂停新任务，次日继续"},
    {"id": 462, "what": "搜索模块第二轮候选评估", "where": "/tmp/demo-workspace/wt/search-candidate", "status": "按主线优先规则暂停，重启前需改名重新交接", "who": "工作区8角色A", "at": "10-25 20:11", "paused": "10-25 13:35", "pause_why": "缩减工作区池数量"},
    {"id": 467, "what": "网页端点名唤起主角色", "where": "zuiho-kai/bothouse#259", "status": "PR259已合，待重启后网页端验证", "who": "工作区12角色A", "at": "10-25 13:27", "paused": "10-25 13:27", "pause_why": "等用户/外部，收敛工作区"},
    {"id": 557, "what": "会话归档后再次发言报错修复", "where": "/tmp/demo-workspace/agent/notes/archive-session-error.md", "status": "PR 已合并，随新版本发布后按清单验证", "who": "工作区6角色A", "at": "10-26 10:31", "paused": "10-26 10:31", "pause_why": "修复已合并并随新版发布；装包验收并入主线#597 的干净环境验收", "progress_at": 1792910405.695551},
    {"id": 574, "what": "流程改进合入产品：整理对照表与切块", "where": "/tmp/demo-workspace/agent/notes/productize-workflow.md", "status": "已恢复，并入主线计划分批派发", "who": "工作区3角色A", "at": "10-26 10:31", "paused": "10-26 10:31", "pause_why": "已并入主线#597，由工作区5接着做"},
    {"id": 575, "what": "私聊规则打断修复 PR297 审合与计数确认", "where": "zuiho-kai/bothouse#297", "status": "PR297 已合；剩余计数确认未完成", "who": "工作区4角色A", "at": "10-26 10:31", "paused": "10-26 10:31", "pause_why": "PR297 已合；只剩左栏计数确认，主线外暂停"},
    {"id": 583, "what": "流程提速第二轮：量化耗时并精简步骤", "where": "/tmp/demo-workspace/agent/notes/process-speed.md", "status": "已拆分三块分别处理 hooks、board 与文档", "who": "工作区2角色A", "at": "10-26 10:31", "paused": "10-26 10:31", "pause_why": "主线外，暂停", "progress_at": 1792925664.77865},
    {"id": 584, "what": "排查远端环境差异并拆分修复块", "where": "/tmp/demo-workspace/agent/notes/env-diff.md", "status": "首批修复已合并，待发布后人工核验", "who": "工作区2角色A", "at": "10-26 10:31", "paused": "10-26 10:31", "pause_why": "环境已升级；等审校返回三项人工验证", "progress_at": 1792949603.410014},
    {"id": 589, "what": "主线：新手向导分流改造", "where": "/tmp/demo-workspace/agent/notes/wizard-gate-handoff.md", "status": "停在干净点：PR341已合且隔离浏览器验过；后续补平台实测", "who": "工作区5角色A", "at": "10-25 21:30", "paused": "10-25 21:30", "pause_why": "停在干净点：PR341已合且隔离浏览器验过；次日继续平台实测", "progress_at": 1792929843.818354},
    {"id": 591, "what": "英文版宣传素材制作计划", "where": "无（新建）；参考 notes/promo-guide.md", "status": "待确认素材版本后派发工作区", "who": "角色C", "at": "10-26 10:31", "paused": "10-26 10:31", "pause_why": "素材未定，排在主线后"},
    {"id": 600, "what": "说明文档返工：多版对比与交叉审稿", "where": "notes/doc-benchmark.md", "status": "复核完成，三版草稿已整理，待补示例截图", "who": "角色C", "at": "10-26 10:32", "paused": "10-26 10:32", "pause_why": "等用户[审核] 三版草稿与截图已提交"},
    {"id": 602, "what": "新增成员命名与默认配置调整", "where": "/tmp/demo-workspace/agent/notes/member-naming.md", "status": "审查意见待修改，默认命名待确认", "who": "工作区1角色A", "at": "10-26 02:39", "paused": "10-26 02:38", "pause_why": "等待用户答复：新加角色的默认名用什么？", "progress_at": 1792949962.5604239},
    {"id": 607, "what": "语音链路接入方案评估", "where": "无（新建）；素材 /tmp/demo-media/sample-clip", "status": "未开工，排在现有主线后", "who": "待排", "at": "10-26 03:37", "paused": "10-26 03:37", "pause_why": "排在现有主线后，有空再评估"},
    {"id": 609, "what": "派活看门去重与让位逻辑", "where": "/tmp/demo-workspace/bin/watch", "status": "提示词已更新，待双入口回归验证", "who": "工作区3角色A", "at": "10-26 10:41", "paused": "10-26 06:05", "pause_why": "等工作区5完成桥侧修复后再启用让位"},
    {"id": 597, "what": "主线：本机能力产品化清单与切块验收", "where": "/tmp/demo-workspace/agent/notes/productize-workflow.md", "status": "首批模块已合，剩余块按计划推进", "who": "工作区5角色A", "at": "10-26 10:32", "progress_at": 1792964265.317278},
]


def picks(**kw):
    return {i["id"]: w for i, w in board.prune_candidates(now=NOW, **kw)}


class Replay(unittest.TestCase):
    def setUp(self):
        for f in Path(TMP).glob("board*"):
            f.unlink()
        board._write(BOARD)
        os.environ["FAKE_GH_OUT"] = json.dumps(GH_DATA)
        GH_LOG.unlink(missing_ok=True)

    def show(self, title, got):
        print(f"\n回放 {title}（10-26 10:53）：")
        for n in SAMPLES + KEEP:
            print(f"  #{n} {'收' if n in got else '留'}：{got.get(n, '-')}")
        print(f"  其余被选中：{sorted(set(got) - set(SAMPLES))}")

    def test_replay_default_24h(self):
        got = picks()
        self.show("默认 24 小时", got)
        self.assertEqual(set(got), {467, 557, 574, 575})
        self.assertIn("#259已合", got[467])  # 写了「等用户/外部」，但 PR 已合照收
        self.assertEqual(got[557], "已并入 #597")

    def test_replay_8h(self):
        board.set_prune_conf(idle_hours=8)
        got = picks()
        self.show("8 小时", got)
        self.assertEqual(set(got), set(SAMPLES) - PAUSED_JUST_NOW)  # 收 6 条；6 条保护项（含闲 13 小时的主线 #589）不收

    def test_prune_and_resume_back(self):
        board.set_prune_conf(idle_hours=8)
        out = board.auto_prune(now=NOW)
        ids = {i["id"] for i, _ in out}
        self.assertEqual(ids, set(SAMPLES) - PAUSED_JUST_NOW)
        self.assertFalse(ids & {i["id"] for i in board._read()})
        recs = [r for r in board._read("board-done.jsonl") if r["id"] in ids]
        self.assertEqual(len(recs), 6)
        self.assertTrue(all(r["auto_pruned"] and r["paused"] and r["done_at"] for r in recs))
        self.assertIn("最近 14 天结束 0 件", board.rework_report())  # 自动收起不进返工统计
        board.done(591, 0)  # #779：完成的也沿 resume 找回原条目
        self.assertIsNotNone(board.unprune(591))
        # resume：从完成记录拿回板上再恢复；原来的状态、在哪原样
        board.main(["resume", "467"])
        it = next(i for i in board._read() if i["id"] == 467)
        self.assertNotIn("paused", it)
        self.assertEqual(it["where"], "zuiho-kai/bothouse#259")
        self.assertNotIn(467, {r["id"] for r in board._read("board-done.jsonl")})
        self.assertIsNone(board.unprune(99999))

    def test_gh_cached(self):
        picks()
        picks()
        self.assertEqual(GH_LOG.read_text().count("call"), 1)  # 终态缓存，不再问 gh

    def test_gh_down_skips_pr_rule(self):
        os.environ.pop("FAKE_GH_OUT")
        got = picks()
        self.assertNotIn(467, got)  # 查不到 PR：不按①收；等用户又免③
        self.assertNotIn(575, got)  # 闲 23 分钟，③也不到

    def test_pr_merged_under_2h_kept(self):
        recent = json.loads(json.dumps(GH_DATA))
        recent["data"]["repository"]["pr297"]["mergedAt"] = "2026-10-26T01:30:00Z"  # 本机 10-26 09:30（+08:00）前后，不满 2 小时
        os.environ["FAKE_GH_OUT"] = json.dumps(recent)
        prs = board.pr_final({297}, NOW)
        prs[297]["closed_at"] = NOW - 3600
        self.assertNotIn(575, picks(prs=prs))

    def test_where_only(self):
        its = board._read()
        i589 = next(i for i in its if i["id"] == 589)
        self.assertEqual(board._where_prs(i589), set())  # 状态里的「PR341已合」不算
        self.assertEqual(board._where_prs({"where": "github.com/zuiho-kai/bothouse/pull/12 和 PR#13"}), {12, 13})
        self.assertEqual(board._where_prs({"where": "#14"}), set())  # 裸 #N 是任务板编号

    def test_wait_user_and_ask(self):
        its = board._read()
        i600 = next(i for i in its if i["id"] == 600)  # 等用户[看片]：闲多久都不按③收
        self.assertIsNone(board.prune_why(i600, its, NOW + 30 * 86400, {}, idle_after=3600))
        i602 = next(i for i in its if i["id"] == 602)  # 提问等答复：一律不收，并入也不收
        self.assertIsNone(board.prune_why({**i602, "status": "并入 #597"}, its, NOW + 30 * 86400, {}, idle_after=3600))
        self.assertTrue(board._waiting_user({"pause_why": "等待用户确认"}))
        self.assertFalse(board._waiting_user({"pause_why": "等显卡"}))

    def test_switch_off(self):
        board.set_prune_conf(on=False)
        self.assertEqual(board.auto_prune(now=NOW), [])
        self.assertEqual(len(board._read()), len(BOARD))
        board.set_prune_conf(on=True)
        self.assertEqual({i["id"] for i, _ in board.auto_prune(now=NOW)}, {467, 557, 574, 575})

    def test_conf_missing_and_broken(self):
        """文件没有 = 开、默认门槛；文件坏了 = 不收并警告（宁可少收）；--on 从默认重写。"""
        default = {"on": True, "idle_hours": board.PRUNE_IDLE_DEFAULT_H}
        self.assertEqual(board.prune_conf(), default)
        for bad in ("", "{bad", "[]", "null", '{"on": 0}', '{"on": "0"}', '{"idle_hours": -1}'):
            Path(TMP, board.PRUNE_CONF).write_text(bad)
            self.assertFalse(board.prune_on(), bad)
            self.assertEqual(board.auto_prune(now=NOW), [], bad)
        self.assertEqual(board.set_prune_conf(on=True), default)

    def test_unpruned_not_repruned_by_pr_or_merge(self):
        """找回后（resume 被拒、仍暂停）按①② 也不马上再收；重新暂停后照常判（二审第 5 条）。"""
        board.auto_prune(now=NOW)
        for n in (467, 557):  # ① PR 已合、② 已并入 #597
            self.assertIsNotNone(board.unprune(n))
        self.assertFalse({467, 557} & {i["id"] for i, _ in board.auto_prune(now=NOW)})
        board.pause(557, "已并入主线#597")
        self.assertIn(557, {i["id"] for i, _ in board.auto_prune(now=NOW)})

    def test_just_paused_with_old_progress_kept(self):
        """暂停前很久没汇报（progress_at 旧）、刚暂停的不收：闲置从暂停时刻算（审查第 1 条）。"""
        old = NOW - 3 * 86400
        it = {"id": 1, "what": "x", "where": "-", "status": "s", "who": "工作区1角色A", "at": "10-26 10:50",
              "paused": "10-26 10:50", "pause_why": "等 CI", "progress_at": old}
        self.assertIsNone(board.prune_why(it, [it], NOW, {}))
        self.assertIsNotNone(board.prune_why(it, [it], NOW + 25 * 3600, {}))  # 暂停满 24 小时照收

    def test_rejudge_inside_lock(self):
        """查 gh 期间有人把暂停原因改成等用户：进锁后重判，不按旧原因收（审查第 3 条）。"""
        board.set_prune_conf(idle_hours=8)
        real = board.pr_final

        def slow_gh(*a, **kw):
            cur = board._read()
            next(i for i in cur if i["id"] == 341)["pause_why"] = "等用户[定方向]"
            board._write(cur)
            return real(*a, **kw)
        board.pr_final = slow_gh
        try:
            ids = {i["id"] for i, _ in board.auto_prune(now=NOW)}
        finally:
            board.pr_final = real
        self.assertNotIn(341, ids)
        self.assertIn(462, ids)
        self.assertIn(341, {i["id"] for i in board._read()})

    def test_resume_refused_not_pruned_again(self):
        """找回后（resume 接着被拒、条目还暂停着）下一条命令不按③马上又收（审查第 4 条）。"""
        board.set_prune_conf(idle_hours=8)
        board.auto_prune(now=NOW)
        self.assertIsNotNone(board.unprune(341))
        it = next(i for i in board._read() if i["id"] == 341)
        self.assertTrue(it.get("paused"))
        self.assertNotIn(341, {i["id"] for i, _ in board.auto_prune(check_pr=False)})

    def test_every_command_prunes_without_gh(self):
        """每个 board 命令顺带收（不查 gh）；这次要操作的编号先不收。"""
        board.set_prune_conf(idle_hours=0.001)
        board.main(["update", "341", "接着做"])  # 341 被改：不收；别的闲着的收
        left = {i["id"] for i in board._read()}
        self.assertIn(341, left)
        self.assertNotIn(462, left)
        self.assertNotIn(557, left)  # 并入 #597
        self.assertFalse(GH_LOG.exists())


class Timers(unittest.TestCase):
    def setUp(self):
        for f in Path(TMP).glob("board*"):
            f.unlink()
        self.log = Path(TMP) / "cc.log"
        self.log.write_text("")
        fake = Path(TMP) / "fakecc"
        fake.write_text(f"#!{sys.executable}\nimport json, sys\nif sys.argv[2:3] == ['transition']:\n    print('{{\"known\": false}}'); sys.exit(0)\nif sys.argv[2:3] == ['check']:\n    print('{{\"allowed\": true, \"message\": \"current task verified\"}}'); sys.exit(0)\nopen({str(self.log)!r}, 'a').write(json.dumps(sys.argv[1:]) + '\\n')\n")
        fake.chmod(0o755)
        os.environ["CC_BIN"] = str(fake)

    def tearDown(self):
        os.environ["CC_BIN"] = NOBRIDGE

    def calls(self):
        return [json.loads(x) for x in self.log.read_text().splitlines()]

    def test_pause_schedules_two_checks(self):
        """聊天频道里直接 pause、没绑工作区的条目也挂。"""
        os.environ["CC_SESSION_KEY"] = "discord:100:u1"
        try:
            board.add("修登录", "-", "在做", "龙娘")
        finally:
            os.environ.pop("CC_SESSION_KEY")
        board.main(["pause", "1", "等显卡。能定：先停；还缺：显卡；下一棒：龙娘"])
        timers = [c for c in self.calls() if c[:2] == ["timer", "add"]]
        self.assertEqual([c[c.index("--delay") + 1] for c in timers], ["121m", "1441m"])
        for c in timers:
            self.assertEqual(c[c.index("--session-key") + 1], "discord:100")
            self.assertIn("--mute", c)
            cmd = c[c.index("--exec") + 1]
            self.assertTrue(cmd.endswith("board.py refresh"), cmd)
            self.assertIn(f"BOARD_DIR={TMP}", cmd)
            self.assertIn("BOARD_PR_REPO=zuiho-kai/bothouse", cmd)
        board.set_prune_conf(idle_hours=2)
        self.log.write_text("")
        board.main(["resume", "1"]); board.main(["pause", "1", "能定：测；还缺：无；下一棒：测"])
        self.assertEqual([c[c.index("--delay") + 1] for c in self.calls() if c[:2] == ["timer", "add"]], ["121m"])

    def test_refresh_runs_prune(self):
        board._write([{"id": 1, "what": "a", "where": "-", "status": "s", "who": "橘", "at": "10-26 01:00",
                       "paused": "10-26 01:00", "pause_why": "主线外暂停"},
                      {"id": 2, "what": "b", "where": "-", "status": "s", "who": "橘", "at": "10-26 01:00",
                       "paused": "10-26 01:00", "pause_why": "等用户[方向]"}])
        board.set_prune_conf(idle_hours=0.001)
        r = subprocess.run([sys.executable, str(HERE / "board.py"), "refresh"], capture_output=True, text=True,
                           env={**os.environ, "FAKE_GH_OUT": ""})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("自动收起 #1", r.stderr)
        self.assertEqual([i["id"] for i in board._read()], [2])

    def test_board_level_switch(self):
        """开关是板子级的（二审必修 1）：A 角色 board prune --off 后，B 角色（没有任何相关环境变量）跑 board ls、
        桥跑定时 refresh 都不收；--on 后恢复。门槛同样只认 --idle。"""
        p = time.strftime("%m-%d %H:%M", time.localtime(time.time() - 3 * 86400))  # 暂停 3 天：默认门槛会收
        item = [{"id": 1, "what": "a", "where": "-", "status": "s", "who": "工作区1橘", "at": p, "paused": p, "pause_why": "主线外暂停"}]
        board._write(item)
        base = {k: v for k, v in os.environ.items() if not k.startswith("BOARD_")}
        base["BOARD_DIR"] = TMP

        def run(*args, **env):
            return subprocess.run([sys.executable, str(HERE / "board.py"), *args], capture_output=True, text=True,
                                  env={**base, "FAKE_GH_OUT": "", **env})

        r = run("prune", "--off", BOARD_PR_REPO="a/b")  # A 角色
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("关", r.stdout)
        run("ls")  # B 角色
        run("refresh")  # 桥跑的定时
        run("prune")
        self.assertEqual([i["id"] for i in board._read()], [1])
        run("prune", "--on")
        run("prune", "--idle", "100000h")  # 开着，门槛远大于暂停时长：也不收
        run("ls")
        run("refresh")
        self.assertEqual([i["id"] for i in board._read()], [1])
        run("prune", "--idle", str(board.PRUNE_IDLE_DEFAULT_H))
        r = run("refresh")
        self.assertIn("自动收起 #1", r.stderr)
        self.assertEqual(board._read(), [])
        self.assertNotEqual(run("prune", "--idle", "0").returncode, 0)

    def test_no_sk_no_timer(self):
        # 建活现在必带归属（#2010）；这里造一条没记频道的旧条目
        board._write([{"id": 1, "what": "顺手", "where": "-", "status": "s", "who": "橘", "at": "11-25 10:00"}])
        board.main(["pause", "1", "能定：测；还缺：无；下一棒：测"])
        self.assertEqual(self.calls(), [])

class Goal(unittest.TestCase):
    """#2809：没收口的长程目标不按「暂停后 24 小时」收；派出新一步就不再算暂停。"""

    def test_paused_goal_is_not_pruned_for_idling(self):
        row = {"id": 1, "what": "一直做", "paused": "12-01 09:00", "pause_why": "等出分", "at": "12-01 09:00"}
        now = time.time()
        self.assertIn("没汇报", board.prune_why(dict(row), [], now, {}, idle_after=-10 ** 9) or "")
        self.assertIsNone(board.prune_why({**row, "goal": True}, [], now, {}, idle_after=-10 ** 9))

    def test_next_step_unpauses(self):
        f = Path(TMP) / "board.jsonl"
        old = f.read_text() if f.exists() else None
        rows = [{"id": 9001, "what": "目标", "goal": True, "paused": "12-01 09:00", "pause_why": "等出分", "at": "12-01 09:00"},
                {"id": 9002, "what": "一步", "at": "12-01 09:00"}]
        f.write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows))
        try:
            self.assertTrue(board.goal_step(9001, 9002))
            self.assertFalse(board.item_by_id(9001).get("paused"))
        finally:
            f.unlink() if old is None else f.write_text(old)


class SafeStaleCloseout(unittest.TestCase):
    """Structured closeout for superseded/verified cards with strict protection guards."""

    def setUp(self):
        for f in Path(TMP).glob("board*"):
            f.unlink()
        shutil.rmtree(Path(TMP) / "closures", ignore_errors=True)
        os.environ.pop("FAKE_GH_OUT", None)

    def _write_closure(self, nid, **fields):
        cdir = Path(TMP) / "closures"
        cdir.mkdir(exist_ok=True)
        data = {"board": nid, "bound": f"b{nid}", "result": "stage", "remaining": "待后续核验", "posted": True, **fields}
        (cdir / f"{nid}.json").write_text(json.dumps(data, ensure_ascii=False))

    def test_a1_protects_remaining_items_unaccepted_returned_and_waits(self):
        now = datetime(2026, 12, 27, 14, 0).timestamp()
        old_ret = "2026-12-24T10:00:00+08:00"
        fresh_at = "12-27 13:59"
        # Stage receipts with remaining work must never be auto-pruned even when returned >48h ago.
        for nid, rem in (
            (711, "等真人确认目标范围与后续策略"),
            (712, "待生产环境安装后做真实路径实测"),
            (713, "还缺远端环境回归验证"),
            (714, "仅完成局部改动，仍需补齐完整测试"),
            (715, "等待外部授权与账号确认"),
        ):
            self._write_closure(nid, result="stage", remaining=rem)
        rows = [
            {"id": 711, "what": "阶段交付等待确认", "where": "-", "status": "已交回", "who": "角色A", "bound": "b711", "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 712, "what": "阶段交付待真机验", "where": "-", "status": "已交回", "who": "角色A", "bound": "b712", "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 713, "what": "阶段交付待远端验", "where": "-", "status": "已交回", "who": "角色A", "bound": "b713", "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 714, "what": "阶段交付缺测试", "where": "-", "status": "已交回", "who": "角色A", "bound": "b714", "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 715, "what": "阶段交付待授权", "where": "-", "status": "已交回", "who": "角色A", "bound": "b715", "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 716, "what": "未验收的陈旧交回卡", "where": "-", "status": "已交回", "who": "角色A", "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 717, "what": "等授权确认卡", "where": "-", "status": "等待授权后继续", "who": "角色A", "at": "12-24 10:00"},
            {"id": 718, "what": "被打回返工卡", "where": "-", "status": "已交回", "who": "角色A", "at": "12-24 10:00", "returned_at": old_ret, "review_rejected": "12-25 10:00"},
            {"id": 719, "what": "刚更新一分钟的卡", "where": "-", "status": "已完成初稿", "who": "角色A", "at": fresh_at},
            {"id": 720, "what": "等主角色决策卡", "where": "-", "status": "待确认", "who": "角色A", "at": "12-24 10:00", "wait_kind": "lead"},
            {"id": 721, "what": "等外部事件卡", "where": "-", "status": "等外部接口返回", "who": "角色A", "at": "12-24 10:00", "wait_kind": "external"},
        ]
        board._write(rows)
        out = board.auto_prune(now=now, check_pr=False)
        self.assertEqual(out, [])
        self.assertEqual(len(board._read()), len(rows))

    def test_a2_no_false_superseded_negation_open_successor_or_cycle(self):
        now = datetime(2026, 12, 27, 14, 0).timestamp()
        board._write([{"id": 700, "what": "已完成单", "done_at": "12-26 18:00"}], "board-done.jsonl")
        rows = [
            # Active goal + step mentioning #700 mid-sentence (must not be misclassified as superseded).
            {"id": 730, "what": "长程目标", "goal": True, "depends_on": [731], "status": "推进中", "at": "12-25 10:00"},
            {"id": 731, "what": "合入后回归任务", "status": "合入 #700 后再做这件回归", "at": "12-25 10:00"},
            # Successor #739 is still open/unreviewed (not in board-done.jsonl).
            {"id": 732, "what": "旧过程卡", "status": "已并入 #739 收口", "superseded_by": 739, "at": "12-25 10:00"},
            {"id": 739, "what": "未收口的后续单", "status": "待复审", "at": "12-27 12:00"},
            # Negations on non-paused and paused cards.
            {"id": 733, "what": "否定句非暂停1", "status": "没有并入 #700，仍需独立跟进", "at": "12-25 10:00"},
            {"id": 734, "what": "否定句非暂停2", "status": "不要并入 #700，保留原单", "at": "12-25 10:00"},
            {"id": 735, "what": "否定句暂停", "paused": "12-27 13:50", "pause_why": "没有并入 #739，先暂停", "status": "未并入 #739", "at": "12-27 13:50"},
            # Mutual paused merge A <-> B must prune neither.
            {"id": 736, "what": "互相并入A", "paused": "12-27 13:50", "pause_why": "已并入 #737", "status": "暂停", "at": "12-27 13:50"},
            {"id": 737, "what": "互相并入B", "paused": "12-27 13:50", "pause_why": "已并入 #736", "status": "暂停", "at": "12-27 13:50"},
            # Mutual structured superseded_by cycle A <-> B must prune neither.
            {"id": 738, "what": "循环替代A", "status": "暂停", "superseded_by": 740, "at": "12-25 10:00"},
            {"id": 740, "what": "循环替代B", "status": "暂停", "superseded_by": 738, "at": "12-25 10:00"},
            # Paused merge into rejected successor must not prune.
            {"id": 741, "what": "指向打回单", "paused": "12-27 13:50", "pause_why": "已并入 #742", "status": "暂停", "at": "12-27 13:50"},
            {"id": 742, "what": "被打回的后续单", "status": "返工中", "review_rejected": "12-27 13:00", "at": "12-27 13:00"},
        ]
        board._write(rows)
        out = board.auto_prune(now=now, check_pr=False)
        self.assertEqual(out, [])
        self.assertEqual(len(board._read()), len(rows))
        # update --superseded-by must reject self-reference and cycles.
        with self.assertRaises(SystemExit):
            board.update(739, "自我替代", superseded_by=739)
        with self.assertRaises(SystemExit):
            board.update(738, "闭环替代", superseded_by=740)

    def test_a3_no_false_completed_on_partial_negation_rollback_or_fresh_update(self):
        now = datetime(2026, 12, 27, 14, 0).timestamp()
        fresh_at = "12-27 13:59"
        statuses = [
            "已完成一期，二期未开工",
            "不能算已完成",
            "已完成 80%",
            "已完成，被打回",
            "已合入 main 后被回滚",
            "已完成，请用户确认",
            "已完成并已推分支，请验收",
            "已完成并合入 origin/main，终验通过",
        ]
        rows = [
            {"id": 750 + idx, "what": f"文案样例{idx}", "status": st, "at": fresh_at}
            for idx, st in enumerate(statuses)
        ]
        board._write(rows)
        out = board.auto_prune(now=now, check_pr=False)
        self.assertEqual(out, [])
        self.assertEqual(len(board._read()), len(rows))

    def test_a4_open_dependents_protect_prerequisite(self):
        now = datetime(2026, 12, 27, 14, 0).timestamp()
        board._write([{"id": 700, "what": "已完成合入单", "done_at": "12-26 18:00"}], "board-done.jsonl")
        rows = [
            {"id": 760, "what": "被普通单依赖的前置", "status": "已替代", "superseded_by": 700, "at": "12-25 10:00"},
            {"id": 761, "what": "普通后续单", "status": "等前置", "depends_on": [760], "at": "12-26 10:00"},
            {"id": 762, "what": "仅在 goal_steps 里的步骤", "status": "已替代", "superseded_by": 700, "at": "12-25 10:00"},
            {"id": 763, "what": "长程目标", "goal": True, "goal_steps": [762], "status": "长程推进", "at": "12-26 10:00"},
            {"id": 764, "what": "被 wait_task 依赖的暂停卡", "paused": "12-24 10:00", "pause_why": "主线外暂停", "status": "暂停", "at": "12-24 10:00"},
            {"id": 765, "what": "等前置事件的卡", "paused": "12-27 13:50", "pause_why": "等外部：#764", "wait_task": [764], "wait_event": True, "status": "在等", "at": "12-27 13:50"},
        ]
        board._write(rows)
        out = board.auto_prune(now=now, check_pr=False)
        self.assertEqual(out, [])
        self.assertEqual(len(board._read()), len(rows))

    def test_structured_closeout_and_readonly_suggestions(self):
        now = datetime(2026, 12, 27, 14, 0).timestamp()
        old_ret = "2026-12-24T10:00:00+08:00"
        board._write([{"id": 700, "what": "已完成合入单", "done_at": "12-26 18:00"}], "board-done.jsonl")
        self._write_full_final_closure(772, version=0, bound="b772", original="终验回执漏结单卡")
        rows = [
            {"id": 770, "what": "结构化已替代卡", "where": "-", "status": "待收口", "superseded_by": 700, "at": "12-26 12:00"},
            {"id": 771, "what": "已验收漏结单卡", "where": "-", "status": "已验收", "review_accepted_at": "2026-12-26T18:00:00+08:00", "at": "12-26 18:00"},
            {"id": 772, "what": "终验回执漏结单卡", "where": "-", "status": "已交回", "bound": "b772", "returned_at": old_ret, "at": "12-26 18:00"},
            {"id": 773, "what": "仅文字写完成的旧卡", "where": "-", "status": "已完成并合入 origin/main", "returned_at": old_ret, "at": "12-24 10:00"},
        ]
        board._write(rows)
        # Read-only suggestions must flag legacy candidate #773 without mutating board.jsonl.
        sugg = {i["id"]: w for i, w in board.prune_suggestions(now=now)}
        self.assertIn(773, sugg)
        self.assertEqual(len(board._read()), 4)

        out = board.auto_prune(now=now, check_pr=False)
        pruned_ids = {i["id"] for i, _ in out}
        self.assertEqual(pruned_ids, {770, 771, 772})
        remaining_ids = {i["id"] for i in board._read()}
        self.assertEqual(remaining_ids, {773})
        done_rows = {r["id"]: r for r in board._read("board-done.jsonl")}
        self.assertTrue(done_rows[772].get("closure_final"))
        for pid in (770, 771, 772):
            self.assertIn(pid, done_rows)
            self.assertTrue(done_rows[pid].get("auto_pruned"))
        # Recoverable via unprune and not re-pruned immediately.
        restored = board.unprune(770)
        self.assertIsNotNone(restored)
        self.assertIn(770, {i["id"] for i in board._read()})
        self.assertNotIn(770, {i["id"] for i, _ in board.auto_prune(now=now, check_pr=False)})

    def test_strictly_protects_user_goal_release_backlog_active_and_open_deps(self):
        now = datetime(2026, 12, 27, 14, 0).timestamp()
        old_ret = "2026-12-24T10:00:00+08:00"
        board._write([{"id": 700, "what": "已完成合入单", "done_at": "12-26 18:00"}], "board-done.jsonl")
        rows = [
            {"id": 801, "what": "长程目标", "goal": True, "depends_on": [802], "status": "长程推进",
             "superseded_by": 700, "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 802, "what": "活跃目标当前步骤", "status": "阶段通过", "superseded_by": 700, "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 803, "what": "等真人拍板", "status": "等待真人确认上线方案", "superseded_by": 700, "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 804, "what": "用户暂停卡", "user_paused": True, "paused": "12-24 10:00", "status": "已并入 #801", "at": "12-24 10:00"},
            {"id": 805, "what": "等用户标记卡", "paused": "12-24 10:00", "pause_why": "等用户确认",
             "wait_kind": "user", "status": "已交回", "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 806, "what": "等发版部署卡", "await_deploy": {"pr": 88}, "superseded_by": 700, "status": "已交回", "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 807, "what": "发布冻结卡", "release_hold": {"why": "release"}, "superseded_by": 700, "status": "已交回", "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 808, "what": "等上线窗口卡", "wait_kind": "release", "superseded_by": 700, "status": "等发版窗口重启", "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 809, "what": "待办事项", "backlog": "12-24 10:00", "superseded_by": 700, "status": "待排", "at": "12-24 10:00"},
            {"id": 810, "what": "活跃工作区", "ws": "discord:ws9", "superseded_by": 700, "status": "在做", "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 811, "what": "等未完前置卡", "depends_on": [810], "superseded_by": 700, "status": "等前置", "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 812, "what": "等发版文案卡", "status": "已完成，待发版窗口上线", "superseded_by": 700, "at": "12-24 10:00", "returned_at": old_ret},
            {"id": 813, "what": "待上线验收卡", "deployed": {"rev": "abc1234"}, "superseded_by": 700, "status": "待上线验收", "at": "12-24 10:00"},
        ]
        board._write(rows)
        out = board.auto_prune(now=now, check_pr=False)
        self.assertEqual(out, [])
        self.assertEqual(len(board._read()), len(rows))

    def _write_full_final_closure(self, nid, version=1, bound=None, original="原目标", changes=None):
        self._write_closure(
            nid,
            version=version,
            bound=bound if bound is not None else f"b{nid}",
            original=original,
            changes=changes or [],
            deps=[],
            result="final",
            remaining="",
            posted=True,
            worker="model-a",
            reviewer="model-b",
            report=f"rep-{nid}",
            coverage="全部核实",
            required=["R1"],
            stages={"R1": "证据"},
        )

    def test_c5_p2_post_final_requirement_change_not_pruned(self):
        now = datetime(2026, 12, 27, 14, 0).timestamp()
        old_ret = "2026-12-24T10:00:00+08:00"
        self._write_full_final_closure(911, version=1, bound="b911", original="原目标A")
        board._write([{
            "id": 911, "what": "原目标A", "closure_original": "原目标A", "goal_version": 1,
            "bound": "b911", "status": "已交回", "returned_at": old_ret, "at": "12-25 10:00",
        }])
        board.record_closure(911, change="追加校验项")
        self.assertEqual(board.auto_prune(now=now, check_pr=False), [])
        self.assertEqual([i["id"] for i in board._read()], [911])

    def test_c5_p1_reopened_paused_resumed_card_not_pruned(self):
        now = datetime(2026, 12, 27, 14, 0).timestamp()
        self._write_full_final_closure(912, version=1, bound="b912", original="原目标B")
        board._write([{
            "id": 912, "what": "原目标B", "closure_original": "原目标B", "goal_version": 1,
            "bound": "b912", "status": "已完成", "done_at": "12-26 12:00",
        }], "board-done.jsonl")
        board._write([])
        self.assertIsNotNone(board.unprune(912))
        self.assertTrue(board.resume(912, checked=True))
        board.pause(912, "能定：先停；还缺：待补测；下一棒：主角色")
        self.assertTrue(board.resume(912, checked=True))
        board.update(912, "返工修改中")
        self.assertEqual(board.auto_prune(now=now, check_pr=False), [])
        self.assertEqual([i["id"] for i in board._read()], [912])

    def test_c5_p3_reopened_idle_pruned_card_drops_stale_closure_final(self):
        now_dt = datetime(2026, 12, 27, 14, 0)
        now = now_dt.timestamp()
        old_ret = "2026-12-24T10:00:00+08:00"
        self._write_full_final_closure(913, version=1, bound="b913", original="原目标C")
        board._write([{
            "id": 913, "what": "原目标C", "goal_version": 1,
            "bound": "b913", "status": "已交回", "returned_at": old_ret, "at": "12-25 10:00",
        }])
        board._write([], "board-done.jsonl")
        pruned_first = board.auto_prune(now=now, check_pr=False)
        self.assertEqual([i["id"] for i, _ in pruned_first], [913])
        self.assertIn(913, board._done_completed_ids())
        with patch.object(board, "_now", return_value=now_dt.strftime("%m-%d %H:%M")), \
             patch.object(board, "_bound_now", return_value=now_dt.astimezone(timezone.utc).isoformat()):
            restored = board.unprune(913)
            self.assertIsNotNone(restored)
            self.assertNotIn("closure_final", restored)
            self.assertEqual(restored.get("goal_version"), 2)
            self.assertTrue(board.resume(913, checked=True))
            board.pause(913, "能定：暂缓；还缺：补验证；下一棒：主角色")
        later = now + 48 * 3600
        pruned_idle = board.auto_prune(now=later, check_pr=False)
        self.assertEqual([i["id"] for i, _ in pruned_idle], [913])
        done_913 = [r for r in board._read("board-done.jsonl") if r.get("id") == 913][-1]
        self.assertFalse(done_913.get("closure_final"))
        self.assertNotIn(913, board._done_completed_ids())

    def test_c5_p4_rebind_and_update_clear_stale_superseded_by(self):
        now = datetime(2026, 12, 27, 14, 0).timestamp()
        old_ret = "2026-12-24T10:00:00+08:00"
        board._write([{"id": 900, "what": "已完成单", "done_at": "12-26 18:00"}], "board-done.jsonl")
        board._write([{
            "id": 914, "what": "重派任务", "status": "暂停", "superseded_by": 900, "at": "12-25 10:00",
        }, {
            "id": 915, "what": "手动清替代标记任务", "status": "暂停", "superseded_by": 900, "at": "12-25 10:00",
        }])
        board.rebind(914, "discord:ws1", chat="discord:main")
        row914 = board.item_by_id(914)
        self.assertNotIn("superseded_by", row914)
        board.update(915, "继续原单", superseded_by="clear")
        row915 = board.item_by_id(915)
        self.assertNotIn("superseded_by", row915)
        rows = board._read()
        for r in rows:
            if r["id"] == 914:
                r.pop("ws", None)
                r["returned_at"] = old_ret
        board._write(rows)
        self.assertEqual(board.auto_prune(now=now, check_pr=False), [])
        self.assertEqual({i["id"] for i in board._read()}, {914, 915})

    def test_d4_remaining_guard_survives_user_change_and_externalized_original(self):
        now = datetime(2026, 12, 27, 14, 0).timestamp()
        old_ret = "2026-12-24T10:00:00+08:00"
        board._write([{"id": 900, "what": "已完成单", "done_at": "12-26 18:00"}], "board-done.jsonl")

        # Case 1: stage receipt with remaining + superseded_by completed card + user adds requirement.
        self._write_closure(921, version=1, bound="b921", original="原需求A", changes=[], result="stage", remaining="还差真机验收")
        # Case 2: stage receipt with remaining + stale review_accepted_at + user adds requirement.
        self._write_closure(922, version=1, bound="b922", original="原需求B", changes=[], result="stage", remaining="还差真机验收")
        # Case 3: stage receipt with remaining + original moved out of inline field (mismatched what).
        self._write_closure(923, version=1, bound="b923", original="超长原始要求正文" * 20, changes=[], result="stage", remaining="还差回归验证")
        # Case 4: final receipt + stale review_accepted_at + user later adds requirement.
        self._write_full_final_closure(924, version=1, bound="b924", original="原需求D", changes=[])
        # Case 5: final receipt with externalized closure_original_file matching receipt original.
        ext_dir = Path(TMP) / "closure-originals"
        ext_dir.mkdir(exist_ok=True)
        ext_text = "外部化原始要求正文" * 30
        (ext_dir / "925.txt").write_text(ext_text, encoding="utf-8")
        self._write_full_final_closure(925, version=1, bound="b925", original=ext_text, changes=[])

        board._write([
            {"id": 921, "what": "甲", "closure_original": "原需求A", "goal_version": 1, "bound": "b921",
             "status": "已交回", "returned_at": old_ret, "superseded_by": 900, "at": "12-24 10:00"},
            {"id": 922, "what": "乙", "closure_original": "原需求B", "goal_version": 1, "bound": "b922",
             "status": "已交回", "returned_at": old_ret, "review_accepted_at": old_ret, "at": "12-24 10:00"},
            {"id": 923, "what": "丙", "closure_original_file": "closure-originals/missing.txt", "goal_version": 1, "bound": "b923",
             "status": "已交回", "returned_at": old_ret, "superseded_by": 900, "at": "12-24 10:00"},
            {"id": 924, "what": "丁", "closure_original": "原需求D", "goal_version": 1, "bound": "b924",
             "status": "已交回", "returned_at": old_ret, "review_accepted_at": old_ret, "at": "12-24 10:00"},
        ])
        board.record_closure(921, change="这项还要做")
        board.record_closure(922, change="再加一项")
        board.record_closure(924, change="追加验收要求")

        for nid in (921, 922, 923, 924):
            row = board.item_by_id(nid)
            self.assertTrue(board._closure_has_remaining(row), f"#{nid} lost remaining guard")
        self.assertEqual(board.auto_prune(now=now, check_pr=False), [])
        self.assertEqual({i["id"] for i in board._read()}, {921, 922, 923, 924})
        self.assertEqual(board.prune_suggestions(now=now), [])

        row925 = {"id": 925, "what": "戊", "closure_original_file": "closure-originals/925.txt", "goal_version": 1,
                  "bound": "b925", "status": "已交回", "returned_at": old_ret, "at": "12-24 10:00"}
        self.assertTrue(board._closure_is_final(row925))

    def test_d3_board_add_structured_review_target_and_kind(self):
        os.environ["CC_SESSION_KEY"] = "discord:100:u1"
        try:
            nid = board.add("非作者只读复审模块改动", "-", "排队", "待接手", short_name="复审101", review_target="#101")
            row = board.item_by_id(nid)
            self.assertEqual(row.get("review_target"), 101)
            self.assertEqual(row.get("task_kind"), "review")
            nid2 = board.add("按复审意见修阻塞", "-", "排队", "待接手", short_name="修阻塞", task_kind="task")
            row2 = board.item_by_id(nid2)
            self.assertNotIn("review_target", row2)
            self.assertEqual(row2.get("task_kind"), "task")
            nid3 = board.add("独立审查架构方案", "-", "排队", "待接手", short_name="方案审查", task_kind="review")
            row3 = board.item_by_id(nid3)
            self.assertNotIn("review_target", row3)
            self.assertEqual(row3.get("task_kind"), "review")
            with self.assertRaises(SystemExit):
                board.add("非法目标", "-", "排队", "待接手", short_name="坏", review_target="0")
            with self.assertRaises(SystemExit):
                board.add("非法类型", "-", "排队", "待接手", short_name="坏", task_kind="invalid")
            with self.assertRaises(SystemExit):
                board.add("冲突参数", "-", "排队", "待接手", short_name="坏", review_target="#101", task_kind="task")

            # Review-like title or short_name without explicit --review-target / --kind must be rejected.
            before_count = len(board._read())
            for title, short in [
                ("示例模块复审加固两项", "示例加固"),
                ("给看板加按钮", "复审按钮"),
                ("模块审稿意见整改", "整改"),
                ("发布前终审检查", "检查"),
                ("接口代码审查", "审查"),
                ("安全独立审查", "安全"),
                ("算法独立复核", "算法"),
                ("配置交叉审查", "配置"),
                ("非作者只读复核模块改动", "只读复核"),
                ("模块只读审查", "接口审查"),
                ("架构独立评审", "方案评审"),
                ("普通改造", "数据复核"),
                ("普通改造", "架构评审"),
            ]:
                with self.assertRaises(SystemExit) as cm:
                    board.add(title, "-", "排队", "待接手", short_name=short)
                msg = str(cm.exception)
                self.assertTrue("--review-target" in msg and "--kind" in msg, f"missing hint for ({title!r}, {short!r}): {msg}")
            self.assertEqual(len(board._read()), before_count)

            # Goal cards are exempt from review-title prompt so user quotes mentioning 复审 still work.
            os.environ["CC_PROJECT"] = "lead"
            try:
                gid = board.add_goal("把复审机制修好", "修复审机制")
                self.assertTrue(board.item_by_id(gid).get("goal"))
            finally:
                os.environ.pop("CC_PROJECT", None)
        finally:
            os.environ.pop("CC_SESSION_KEY", None)

    def test_d3_board_kind_command_updates_and_validates_legacy_cards(self):
        os.environ["CC_SESSION_KEY"] = "discord:100:u1"
        try:
            # Seed a legacy card (no task_kind / review_target) whose title mentions 复审 and #101.
            legacy = {"id": 880, "what": "示例模块复审加固两项（来源 #101）", "short": "示例模块复审加固两项",
                      "where": "-", "status": "在做", "who": "工作区1worker", "at": "12-27 10:00",
                      "chat": "discord:100", "sk": "discord:100"}
            board._write([legacy])

            # CLI: mark legacy card as normal task.
            board.main(["kind", "880", "task"])
            row = board.item_by_id(880)
            self.assertEqual(row.get("task_kind"), "task")
            self.assertNotIn("review_target", row)

            # CLI: switch to review with explicit --review-target.
            board.main(["kind", "#880", "review", "--review-target", "#101"])
            row = board.item_by_id(880)
            self.assertEqual(row.get("task_kind"), "review")
            self.assertEqual(row.get("review_target"), 101)

            # CLI: review without --review-target preserves existing target.
            board.main(["kind", "880", "review"])
            row = board.item_by_id(880)
            self.assertEqual(row.get("task_kind"), "review")
            self.assertEqual(row.get("review_target"), 101)

            # CLI: review --review-target none clears target while keeping review kind.
            board.main(["kind", "880", "review", "--review-target", "none"])
            row = board.item_by_id(880)
            self.assertEqual(row.get("task_kind"), "review")
            self.assertNotIn("review_target", row)

            # CLI: set target again then flip back to task -> clears review_target automatically.
            board.main(["kind", "880", "review", "--review-target", "101"])
            board.main(["kind", "880", "task"])
            row = board.item_by_id(880)
            self.assertEqual(row.get("task_kind"), "task")
            self.assertNotIn("review_target", row)

            # Reject invalid invocations without mutating card.
            for bad_argv in [
                ["kind", "880", "task", "--review-target", "#101"],
                ["kind", "880", "review", "--review-target", "#880"],
                ["kind", "880", "review", "--review-target", "bad"],
                ["kind", "880", "review", "--review-target", "0"],
                ["kind", "880", "bogus"],
                ["kind", "9999", "task"],
            ]:
                with self.assertRaises(SystemExit, msg=f"expected failure for {bad_argv}"):
                    board.main(bad_argv)
            row = board.item_by_id(880)
            self.assertEqual(row.get("task_kind"), "task")
            self.assertNotIn("review_target", row)

            # Cross-channel board kind must be refused.
            os.environ["CC_SESSION_KEY"] = "discord:999:u1"
            with self.assertRaises(SystemExit):
                board.main(["kind", "880", "review", "--review-target", "#101"])
        finally:
            os.environ.pop("CC_SESSION_KEY", None)

    def test_merge_closure_final_externalizes_original_and_kind_coexists_with_slim(self):
        orig_dir = board.DIR
        orig_env = os.environ.get("BOARD_DIR")
        d = Path(tempfile.mkdtemp(dir=TMP))
        board.DIR = d
        os.environ["BOARD_DIR"] = str(d)
        try:
            (d / "board-prune.json").write_text('{"on": true, "idle_hours": 24}')
            long_orig = "长目标原文-" + ("甲乙丙丁" * 1500)
            self.assertGreater(len(long_orig.encode("utf-8")), board.CLOSURE_ORIGINAL_INLINE_MAX)
            item_final = {
                "id": 920,
                "what": "终验漏结单且原文超长",
                "short": "终验超长",
                "where": "-",
                "status": "已交回",
                "at": "12-20 10:00",
                "returned_at": "2026-12-20T10:00:00+08:00",
                "goal_version": 1,
                "bound": "b-920",
                "closure_original": long_orig,
                "closure_changes": [],
                "depends_on": [],
            }
            item_inline_final = {
                "id": 922,
                "what": "未先 slim 直接被 auto_prune 收口的超长终验卡",
                "short": "直收超长",
                "where": "-",
                "status": "已交回",
                "at": "12-20 10:00",
                "returned_at": "2026-12-20T10:00:00+08:00",
                "goal_version": 1,
                "bound": "b-922",
                "closure_original": long_orig,
                "closure_changes": [],
                "depends_on": [],
            }
            item_idle = {
                "id": 921,
                "what": "复审超时自动重派",
                "short": "超时重派",
                "where": "-",
                "status": "暂停",
                "paused": "12-20 10:00",
                "pause_why": "等一下",
                "at": "12-20 10:00",
                "progress_at": time.time() - 72 * 3600,
                "closure_original": long_orig,
            }
            closures = d / "closures"
            closures.mkdir(parents=True, exist_ok=True)
            for nid in (920, 922):
                (closures / f"{nid}.json").write_text(json.dumps({
                    "board": nid,
                    "version": 1,
                    "bound": f"b-{nid}",
                    "original": long_orig,
                    "changes": [],
                    "deps": [],
                    "result": "final",
                    "posted": True,
                    "remaining": "",
                    "worker": "workerA",
                    "reviewer": "reviewerB",
                    "report": "ok",
                    "stages": {"main": "pass"},
                    "required": ["main"],
                }, ensure_ascii=False), encoding="utf-8")
            (d / "board.jsonl").write_text(
                json.dumps(item_final, ensure_ascii=False) + "\n"
                + json.dumps(item_idle, ensure_ascii=False) + "\n",
                encoding="utf-8",
            )

            # board slim must skip auto_prune (idle card 921 and final card 920 both stay active).
            board.main(["slim"])
            active_after_slim = {r["id"]: r for r in board._read()}
            self.assertIn(920, active_after_slim)
            self.assertIn(921, active_after_slim)
            self.assertIn("closure_original_file", active_after_slim[920])
            self.assertNotIn("closure_original", active_after_slim[920])

            # Also append an un-slimmed oversized final card (922) to confirm auto_prune itself
            # sets closure_final AND calls _externalize_closure_original when appending to board-done.
            with open(d / "board.jsonl", "a", encoding="utf-8") as f:
                f.write(json.dumps(item_inline_final, ensure_ascii=False) + "\n")

            # board kind works alongside externalized cards and triggers auto_prune(check_pr=False).
            board.main(["kind", "921", "task"])
            reloaded_921 = board.item_by_id(921)
            self.assertEqual(reloaded_921.get("task_kind"), "task")
            done_rows = {r["id"]: r for r in board._read("board-done.jsonl")}
            for nid in (920, 922):
                self.assertIn(nid, done_rows)
                self.assertTrue(done_rows[nid].get("closure_final"))
                self.assertIn("closure_original_file", done_rows[nid])
                self.assertNotIn("closure_original", done_rows[nid])
                ext_file = d / done_rows[nid]["closure_original_file"]
                self.assertTrue(ext_file.is_file())
                self.assertEqual(ext_file.read_text(encoding="utf-8"), long_orig)

            # Add an externalized final card (923) and an unprotected idle paused card (924)
            # alongside protected card (921) before running unslim, then assert that `board unslim`
            # skips auto_prune (keeps 921, 923, and 924 active) while losslessly restoring all
            # externalized payloads inline.
            item_unslim_final = {
                "id": 923,
                "what": "待 unslim 验证不顺带收口的超长终验卡",
                "short": "unslim保留",
                "where": "-",
                "status": "已交回",
                "at": "12-20 10:00",
                "returned_at": "2026-12-20T10:00:00+08:00",
                "goal_version": 1,
                "bound": "b-923",
                "closure_original": long_orig,
                "closure_changes": [],
                "depends_on": [],
            }
            item_unslim_idle = {
                "id": 924,
                "what": "待 unslim 验证不顺带收口的超时暂停卡",
                "short": "unslim暂停保留",
                "where": "-",
                "status": "暂停",
                "paused": True,
                "at": "12-10 10:00",
                "paused_at": "2026-12-10T10:00:00+08:00",
                "depends_on": [],
            }
            (closures / "923.json").write_text(json.dumps({
                "board": 923,
                "version": 1,
                "bound": "b-923",
                "original": long_orig,
                "changes": [],
                "deps": [],
                "result": "final",
                "posted": True,
                "remaining": "",
                "worker": "workerA",
                "reviewer": "reviewerB",
                "report": "ok",
                "stages": {"main": "pass"},
                "required": ["main"],
            }, ensure_ascii=False), encoding="utf-8")
            with open(d / "board.jsonl", "a", encoding="utf-8") as f:
                f.write(json.dumps(item_unslim_final, ensure_ascii=False) + "\n")
                f.write(json.dumps(item_unslim_idle, ensure_ascii=False) + "\n")
            board.main(["slim"])
            active_before_unslim = {r["id"]: r for r in board._read()}
            self.assertIn(921, active_before_unslim)
            self.assertIn(923, active_before_unslim)
            self.assertIn(924, active_before_unslim)
            self.assertIn("closure_original_file", active_before_unslim[923])

            # board unslim must NOT trigger auto_prune (921, final 923, and idle 924 stay on board.jsonl)
            # and must losslessly restore externalized payloads across both open and done boards.
            board.main(["unslim"])
            active_after_unslim = {r["id"]: r for r in board._read()}
            self.assertIn(921, active_after_unslim)
            self.assertIn(923, active_after_unslim)
            self.assertIn(924, active_after_unslim)
            self.assertEqual(active_after_unslim[921].get("closure_original"), long_orig)
            self.assertNotIn("closure_original_file", active_after_unslim[921])
            self.assertEqual(active_after_unslim[923].get("closure_original"), long_orig)
            self.assertNotIn("closure_original_file", active_after_unslim[923])
            done_after_unslim = {r["id"]: r for r in board._read("board-done.jsonl")}
            self.assertNotIn(921, done_after_unslim)
            self.assertNotIn(923, done_after_unslim)
            self.assertNotIn(924, done_after_unslim)
            for nid in (920, 922):
                self.assertTrue(done_after_unslim[nid].get("closure_final"))
                self.assertEqual(done_after_unslim[nid].get("closure_original"), long_orig)
                self.assertNotIn("closure_original_file", done_after_unslim[nid])

            # Subsequent explicit prune closes final 923 and unprotected idle 924, while protected 921 stays.
            pruned_after_unslim = {i["id"] for i, _ in board.auto_prune(check_pr=False)}
            self.assertEqual(pruned_after_unslim, {923, 924})
            self.assertIn(921, {r["id"] for r in board._read()})
        finally:
            board.DIR = orig_dir
            if orig_env is None:
                os.environ.pop("BOARD_DIR", None)
            else:
                os.environ["BOARD_DIR"] = orig_env

    def test_long_superseded_chain_auto_prune_both_directions(self):
        now = datetime(2026, 12, 27, 14, 0).timestamp()
        old_ret = "2026-12-24T10:00:00+08:00"
        # Seed board-done.jsonl with both ascending (941->942->943->944) and descending
        # (954->953->952->951) multi-hop superseded chains terminating in completed/closure_final cards,
        # plus an uncompleted chain terminating in an idle auto-pruned card (961->962->963).
        board._write([
            {"id": 941, "what": "升序链头", "done_at": "12-26 10:00", "auto_pruned": "superseded", "superseded_by": 942},
            {"id": 942, "what": "升序链中1", "done_at": "12-26 10:00", "auto_pruned": "superseded", "superseded_by": 943},
            {"id": 943, "what": "升序链中2", "done_at": "12-26 10:00", "auto_pruned": "superseded", "superseded_by": 944},
            {"id": 944, "what": "升序链终", "done_at": "12-26 10:00"},
            {"id": 951, "what": "降序链终", "done_at": "12-26 10:00", "auto_pruned": "final", "closure_final": True},
            {"id": 952, "what": "降序链中2", "done_at": "12-26 10:00", "auto_pruned": "superseded", "superseded_by": 951},
            {"id": 953, "what": "降序链中1", "done_at": "12-26 10:00", "auto_pruned": "superseded", "superseded_by": 952},
            {"id": 954, "what": "降序链头", "done_at": "12-26 10:00", "auto_pruned": "superseded", "superseded_by": 953},
            {"id": 961, "what": "未闭环链头", "done_at": "12-26 10:00", "auto_pruned": "superseded", "superseded_by": 962},
            {"id": 962, "what": "未闭环链中", "done_at": "12-26 10:00", "auto_pruned": "superseded", "superseded_by": 963},
            {"id": 963, "what": "未闭环链尾", "done_at": "12-26 10:00", "auto_pruned": "idle"},
        ], "board-done.jsonl")

        closed = board._done_completed_ids()
        for cid in (941, 942, 943, 944, 951, 952, 953, 954):
            self.assertIn(cid, closed)
        for uid in (961, 962, 963):
            self.assertNotIn(uid, closed)

        # Active board cards referencing each chain head, plus a 2-hop active chain 971 -> 972 -> 941.
        board._write([
            {"id": 970, "what": "指向升序链头", "status": "已交回", "returned_at": old_ret, "superseded_by": 941, "at": "12-24 10:00"},
            {"id": 971, "what": "活跃链头", "status": "已交回", "returned_at": old_ret, "superseded_by": 972, "at": "12-24 10:00"},
            {"id": 972, "what": "活跃链中", "status": "已交回", "returned_at": old_ret, "superseded_by": 954, "at": "12-24 10:00"},
            {"id": 973, "what": "指向未闭环链头", "status": "已交回", "returned_at": old_ret, "superseded_by": 961, "at": "12-24 10:00"},
        ])
        first = {i["id"] for i, _ in board.auto_prune(now=now, check_pr=False)}
        self.assertEqual(first, {970, 972})
        second = {i["id"] for i, _ in board.auto_prune(now=now, check_pr=False)}
        self.assertEqual(second, {971})
        self.assertEqual([i["id"] for i in board._read()], [973])
        closed_after = board._done_completed_ids()
        for cid in (970, 971, 972):
            self.assertIn(cid, closed_after)
        self.assertNotIn(973, closed_after)


if __name__ == "__main__":
    try:
        unittest.main(verbosity=1)
    finally:
        shutil.rmtree(TMP, ignore_errors=True)
