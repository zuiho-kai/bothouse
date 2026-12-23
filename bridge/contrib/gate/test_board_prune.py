"""暂停条目自动收起（board.auto_prune）回放 + 单测：python3 -I test_board_prune.py
合成回放样本：8 条暂停待清理条目与 6 条保留条目，覆盖合并 PR、并入主线、刚暂停、等用户回复等判据。"""
import json, os, shutil, subprocess, sys, tempfile, time, unittest
from datetime import datetime
from pathlib import Path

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


if __name__ == "__main__":
    try:
        unittest.main(verbosity=1)
    finally:
        shutil.rmtree(TMP, ignore_errors=True)
