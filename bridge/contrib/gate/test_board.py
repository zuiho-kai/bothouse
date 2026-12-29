"""任务板（board.py）和它进每轮上下文（ctxsvc.board_items）的最小测试：python3 -I test_board.py"""
import contextlib, io, json, os, re, subprocess, sys, tempfile, unittest
from datetime import datetime
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
TMP = tempfile.mkdtemp()
os.environ["BOARD_DIR"] = TMP
os.environ.pop("CC_SESSION_KEY", None)
os.environ.pop("DISCORD_BOT_TOKEN", None)  # board 不读平台 token、不发卡片（#597 K9）
# #699 D：board done/pause/wait 先问桥改状态；测试里的「没有桥」只回 transition（known=false），别的命令都失败
NOBRIDGE = os.path.join(tempfile.mkdtemp(), "nobridge")
with open(NOBRIDGE, "w") as _f:
    # 建活都带归属频道（#2010），暂停时会挂定时：没有桥时 timer add 也只回一个假编号
    _f.write('#!/bin/sh\n[ "$2" = transition ] && { echo \'{"known":false}\'; exit 0; }\n'
             '[ "$2" = check ] && { echo \'{"allowed":true,"message":"current task verified"}\'; exit 0; }\n'
             '[ "$1 $2" = "timer add" ] && { echo "Timer created: t-test"; exit 0; }\nexit 1\n')
os.chmod(NOBRIDGE, 0o755)
os.environ["CC_BIN"] = NOBRIDGE  # 不问真桥
os.environ.pop("BOARD_PR_REPO", None)  # done 后不调 gh
import board  # noqa: E402
import ctxsvc  # noqa: E402

# board add 要归属频道（#2010）：测试里不在聊天频道跑的建活，默认归这个频道；不在聊天频道里跑的其他命令照旧
TEST_CHAT = "discord:testchat"
_board_add = board.add


def _add_with_owner(*a, chat=None, **k):
    if not chat and ":" not in os.environ.get("CC_SESSION_KEY", ""):
        chat = TEST_CHAT
    return _board_add(*a, chat=chat, **k)


board.add = _add_with_owner


def cli(*args):
    # GATE_DIR 钉到本仓这份 board.py：外面 shell 若设了 GATE_DIR（指向部署中的运行时），
    # lead/board 会绕过测试目标，跑到线上那份去（会拿真板数据、也验不到这里的改动）。
    env = {**os.environ, "BOARD_DIR": TMP, "GATE_DIR": str(HERE)}
    if args[:1] == ("add",):
        if len(args) >= 5 and "--short" not in args:
            args = (*args, "--short", "测试")  # board add 要短名（10-30）
        if ":" not in env.get("CC_SESSION_KEY", ""):
            env["CC_SESSION_KEY"] = TEST_CHAT  # 在聊天频道里建，归属就是它
    p = subprocess.run([str(HERE.parent / "lead" / "board"), *args], capture_output=True, text=True, env=env)
    return p.returncode, (p.stdout + p.stderr).strip()


class Board(unittest.TestCase):
    def test_milestone_draft_cannot_set_approval_or_progress(self):
        rows = [dict(name='命中数', current=2, op='gte', target=5),
                dict(name='误差', current=3, op='lte', target=1),
                dict(name='生效', current=0, op='bool', target=1)]
        draft = board.milestone_draft(json.dumps(rows))
        self.assertEqual([item['id'] for item in draft['items']], [1, 2, 3])
        self.assertNotIn('confirmed_by', draft)
        self.assertNotIn('achieved', draft)
        for invalid in [rows[:2], rows + rows, rows * 3, rows[:2] + [dict(rows[2], current=2)],
                        rows[:2] + [dict(rows[2], confirmed_by='user')], rows[:2] + [dict(rows[2], current=float('nan'))]]:
            with self.assertRaises(SystemExit):
                board.milestone_draft(json.dumps(invalid))

    def setUp(self):
        for f in Path(TMP).glob("board*"):
            f.unlink()

    def test_wait_external(self):
        # 外部卡住（agentm #26 GPU 全占，11-09）：记等外部、带到点时刻、撤兜底，不算交回待验收
        self.assertEqual(cli("add", "PR9977 验证", "~/n.md", "在做", "工作区1"), (0, "#1"))
        cur = board._read()
        cur[0]["guard"] = "t-guard"
        board._write(cur)
        import time
        before = int(time.time())
        rc, out = cli("wait", "1", "GPU 8 张全被占用", "120")
        self.assertEqual(rc, 0, out)
        self.assertIn("已记等外部", out)
        it = board._read()[0]
        self.assertTrue(it.get("paused"))
        self.assertTrue(it["pause_why"].startswith(board.WAIT_EXT))
        self.assertIn("GPU", it["pause_why"])
        self.assertGreaterEqual(it["wait_until"], before + 120 * 60)
        self.assertNotIn("guard", it)
        self.assertNotIn("returned_at", it)
        self.assertFalse(board._asking(it))
        self.assertNotEqual(cli("wait", "9", "x", "10")[0], 0)

    def test_wait_on_task_wakes_on_return_and_done(self):
        # #2052：等外部写了另一件活的 #编号，那件交回或收口就当场到点，不靠「再看」定时；只记板上有的编号
        for _ in range(3):
            cli("add", "活", "~/n.md", "在做", "工作区1")
        cur = board._read()
        for it, nid in zip(cur, (2050, 2051, 2060)):
            it["id"] = nid
        board._write(cur)
        rc, out = cli("wait", "2051", "等 #2050先合、#9999 和 #2060", "10080")
        self.assertEqual(rc, 0, out)
        it = next(i for i in board._read() if i["id"] == 2051)
        self.assertEqual(it["wait_task"], [2050, 2060])
        self.assertGreater(it["wait_until"], int(__import__("time").time()) + 3600)
        self.assertIn("#2050、#2060 交回或收口就叫醒", it["status"])
        self.assertEqual(cli("returned", "2050", "橘")[0], 0)
        it = next(i for i in board._read() if i["id"] == 2051)
        self.assertLessEqual(it["wait_until"], int(__import__("time").time()))
        self.assertEqual(it["wait_task"], [2060])
        self.assertIn("#2050 已交回", it["wait_news"][0])
        self.assertTrue(board.done(2060, 0))
        it = next(i for i in board._read() if i["id"] == 2051)
        self.assertNotIn("wait_task", it)
        self.assertIn("#2060 已收口", it["wait_news"][1])

    def test_internal_wait_cycle_queues_one_retry(self):
        board._write([{'id': 2050, 'chat': TEST_CHAT}, {'id': 2051, 'chat': TEST_CHAT}])
        board.wait_external(2050, '等 #2051 交回', 0, event_only=True)
        first = board.wait_external(2051, '等 #2050 交回', 0, event_only=True)
        self.assertGreater(first['wait_until'], 0)
        self.assertIn('互相等待', first['wait_news'][0])
        self.assertNotIn('wait_event', first)
        board.resume(2051, checked=True, automatic=True)
        second = board.wait_external(2051, '等 #2050 交回', 0, event_only=True)
        self.assertEqual(second['wait_until'], 0)
        self.assertNotIn('wait_news', second)
        self.assertIn('原派出人', second['status'])
        self.assertEqual(board.wait_kind_of(second), '')
        self.assertNotIn('wait_task', second)

    def test_unowned_wait_routes_to_dispatcher(self):
        for reason, minutes in [('原派出方确认真实授权来源', 60), ('没有可核实事件', 0), ('等 #9999', 0)]:
            board._write([{'id': 2050, 'chat': TEST_CHAT, 'dispatcher': 'owner'}])
            item = board.wait_external(2050, reason, minutes, event_only=not minutes)
            self.assertEqual(board.wait_kind_of(item), '')
            self.assertIn(reason, item['pause_why'])
            self.assertEqual(item['wait_until'], 0)
            self.assertNotIn('wait_event', item)
            self.assertEqual(item['dispatcher'], 'owner')

    def test_wait_on_task_event_only(self):
        # #2052：写了 #编号、没约时间就传 0 = 只等事件，不排到点重试；那件交回就当场到点，wait_event 清掉
        for _ in range(2):
            cli("add", "活", "~/n.md", "在做", "工作区1")
        cur = board._read()
        cur[0]["id"], cur[1]["id"] = 4001, 4002
        board._write(cur)
        rc, out = cli("wait", "4002", "等 #4001 交回就叫醒", "0")
        self.assertEqual(rc, 0, out)
        it = next(i for i in board._read() if i["id"] == 4002)
        self.assertEqual(it["wait_task"], [4001])
        self.assertTrue(it.get("wait_event"))
        self.assertEqual(it["wait_until"], 0)  # 不排到点
        self.assertIn("只等事件", out)
        self.assertEqual(cli("returned", "4001", "橘")[0], 0)
        it = next(i for i in board._read() if i["id"] == 4002)
        self.assertNotIn("wait_event", it)  # 事件到了：恢复可到点重试
        self.assertLessEqual(it["wait_until"], int(__import__("time").time()))
        self.assertIn("#4001 已交回", it["wait_news"][0])

    def test_wait_on_task_already_done(self):
        # 等的那件已经收口：当场到点
        cli("add", "活", "~/n.md", "在做", "工作区1")
        cli("add", "活", "~/n.md", "在做", "工作区1")
        cur = board._read()
        cur[0]["id"], cur[1]["id"] = 3001, 3002
        board._write(cur)
        self.assertTrue(board.done(3001, 0))
        self.assertEqual(cli("wait", "3002", "等 #3001", "10080")[0], 0)
        it = board._read()[0]
        self.assertLessEqual(it["wait_until"], int(__import__("time").time()))
        self.assertNotIn("wait_task", it)

    def test_wait_stop(self):
        # #1972：到点重试是配置错（记的模型不在列表）就停：撤 wait_until，不再是等外部，条目留暂停
        self.assertEqual(cli("add", "PR9977 验证", "~/n.md", "在做", "工作区1"), (0, "#1"))
        self.assertEqual(cli("wait", "1", "等 CI", "1")[0], 0)
        rc, out = cli("wait-stop", "1", "记着的模型 保持现状 不能用")
        self.assertEqual(rc, 0, out)
        it = board._read()[0]
        self.assertTrue(it.get("paused"))
        self.assertNotIn("wait_until", it)
        self.assertEqual(board.wait_kind_of(it), "")
        self.assertIn("重试停了", it["pause_why"])
        self.assertNotEqual(cli("wait-stop", "9", "x")[0], 0)

    def test_pr_events_wake_waiting_external(self):
        # #1855：等外部的条目盯合并请求。暂停时合并请求上已有的评论按编号记底；之后的新评论、当前提交上的失败检查
        # （哪怕红在暂停前）叫一次并带原文链接；没动静不出声；报过的不重复叫
        from subprocess import CompletedProcess
        from unittest.mock import patch
        url = "https://github.com/o/r/pull/7"
        self.assertEqual(cli("add", "上游合并请求按审核意见改", "~/n.md", "在做", "工作区1"), (0, "#1"))

        def pr(comments, checks):
            return CompletedProcess([], 0, json.dumps({"data": {"repository": {"pullRequest": {
                "url": url, "state": "OPEN", "mergedAt": None, "closedAt": None,
                "comments": {"nodes": comments}, "reviews": {"nodes": []},
                "commits": {"nodes": [{"commit": {"oid": "e6a6c03e00", "statusCheckRollup": {"contexts": {"nodes": checks}}}}]}}}}}), "")

        # 钟差：GitHub 记的时刻比本机暂停时刻晚，但它是暂停前自己发的回复，记底后不算新的
        own = {"databaseId": 1, "url": url + "#issuecomment-1", "createdAt": "2999-01-01T00:00:00Z", "author": {"login": "me"}}
        new = {"databaseId": 2, "url": url + "#issuecomment-2", "createdAt": "2999-01-01T00:00:01Z", "author": {"login": "amy"}}
        running = {"__typename": "CheckRun", "databaseId": 10, "name": "full-check", "status": "IN_PROGRESS",
                   "conclusion": None, "completedAt": None, "detailsUrl": url + "/checks?run=10"}
        red = {"__typename": "CheckRun", "databaseId": 11, "name": "lint", "status": "COMPLETED",
               "conclusion": "FAILURE", "completedAt": "2020-01-01T00:00:00Z", "detailsUrl": url + "/checks?run=11"}
        with patch.object(board, "_pr_query", return_value=json.loads(pr([own], [running]).stdout)["data"]["repository"]["pullRequest"]):
            self.assertTrue(board.wait_external(1, "等审核人复审和检查", 60, [url, "不是链接"]))
        it = board._read()[0]
        self.assertEqual(it["watch_pr"], [url])
        self.assertEqual((it["pr_seen"], it["pr_base"]), (["c1"], it["paused_at"]))
        until = it["wait_until"]
        with patch.object(board.subprocess, "run", return_value=pr([own], [running])):
            self.assertEqual(board.pr_events(), [])
        self.assertEqual(board._read()[0]["wait_until"], until)
        with patch.object(board.subprocess, "run", return_value=pr([own, new], [running, red])):
            self.assertEqual(board.pr_events(), [(1, 2)])
            self.assertEqual(board.pr_events(), [])
        it = board._read()[0]
        self.assertLess(it["wait_until"], until)
        self.assertEqual(it["pr_news"], [f"新评论（amy）：{url}#issuecomment-2", f"检查失败 lint：{url}/checks?run=11"])
        self.assertTrue(board.resume(1))
        self.assertNotIn("pr_news", board._read()[0])
        # 暂停时没记成底（gh 查不到）：退回按暂停时刻判，之前的不算、之后的算
        with patch.object(board, "_pr_query", return_value=None):
            board.wait_external(1, "等审核人复审", 60)
        older = dict(own, databaseId=3, createdAt="2020-01-01T00:00:00Z")
        with patch.object(board.subprocess, "run", return_value=pr([older, dict(new, databaseId=4)], [running])):
            self.assertEqual(board.pr_events(), [(1, 1)])
        self.assertEqual(cli("watch-pr", "1", "https://github.com/o/r/pull/8")[0], 0)
        self.assertNotEqual(cli("watch-pr", "1", "https://github.com/o/r/issues/8")[0], 0)
        self.assertEqual(board._read()[0]["watch_pr"], [url, "https://github.com/o/r/pull/8"])

    def test_pr_merged_is_seen_per_pull_request(self):
        # #2486：12-07 #2505 盯两个合并请求，早合的那个记过「已合并」，后一个合了就不叫，一直睡着
        merged = {"state": "MERGED", "mergedAt": "2026-12-07T09:25:17Z", "comments": {"nodes": []}, "reviews": {"nodes": []}}
        first, second = dict(merged, url="https://github.com/o/r/pull/7"), dict(merged, url="https://github.com/o/r/pull/8")
        seen = {k for k, _ in board.pr_news(first, None, ())}
        self.assertEqual(board.pr_news(first, None, seen), [])
        self.assertEqual(len(board.pr_news(second, None, seen)), 1)

    def test_add_update_done(self):
        self.assertEqual(cli("add", "@ 路由修复", "PR #236", "等实测", "橘"), (0, "#1"))
        self.assertEqual(cli("add", "release 0.1.1", "~/code/x", "写说明", "鲸鱼娘"), (0, "#2"))
        self.assertEqual(cli("update", "#1", "已合并")[0], 0)
        out = cli()[1].splitlines()
        self.assertEqual(len(out), 2)
        self.assertTrue(out[0].startswith("#1 @ 路由修复｜PR #236｜已合并｜橘｜"), out[0])
        self.assertEqual(cli("done", "1", "0")[0], 0)
        self.assertTrue(cli()[1].startswith("#2 "))
        self.assertEqual(cli("add", "a", "b", "c", "龙娘"), (0, "#3"))  # 结束过的编号不再用
        self.assertIn('"done_at"', (Path(TMP) / "board-done.jsonl").read_text())

    def test_hold_unhold_for_release(self):
        """为发布暂停（#134 ②）：不给编号只标在工作区、没交回、没暂停的；unhold --at 只撤那一次标记。"""
        self.assertEqual(cli("add", "在做的", "x", "进行中", "橘"), (0, "#1"))
        self.assertEqual(cli("add", "聊天里的", "y", "进行中", "橘"), (0, "#2"))
        rows = board._read()
        rows[0]["ws"] = "discord:ws1"
        board._write(rows)
        code, out = cli("hold", "--why", "集中发布")
        self.assertEqual((code, out), (0, "为发布暂停：#1"))
        mark = board._read()[0]["release_hold"]
        self.assertEqual(mark["why"], "集中发布")
        self.assertIn("为发布暂停", cli()[1].splitlines()[0])
        self.assertEqual(cli("hold", "1"), (0, "为发布暂停：没有符合的条目"))  # 已标过
        self.assertEqual(cli("unhold", "1", "--at", "2000-01-01T00:00:00+00:00"), (0, "去掉为发布暂停：没有符合的条目"))
        self.assertEqual(cli("unhold", "1", "--at", mark["at"]), (0, "去掉为发布暂停：#1"))
        self.assertNotIn("release_hold", board._read()[0])
        self.assertEqual(cli("hold", "2"), (0, "为发布暂停：#2"))  # 点名的照标
        self.assertEqual(cli("unhold"), (0, "去掉为发布暂停：#2"))

    def test_unhold_landed_moves_to_review(self):
        """#2095：为发布暂停的活已随发布上线、没交接可续（#2069）：unhold --landed 转待上线验收给派活人，不留成「工作区已释放」。"""
        self.assertEqual(cli("add", "修完待装", "x", "进行中", "橘"), (0, "#1"))
        rows = board._read()
        rows[0]["ws"], rows[0]["dispatcher"] = "discord:ws1", "maomao"
        board._write(rows)
        self.assertEqual(cli("hold", "1")[0], 0)
        mark = board._read()[0]["release_hold"]
        self.assertNotEqual(cli("unhold", "1", "--landed", "不是提交")[0], 0)
        self.assertEqual(cli("unhold", "1", "--at", mark["at"], "--landed", "a395e8e49"), (0, "去掉为发布暂停：#1"))
        it = board._read()[0]
        self.assertNotIn("release_hold", it)
        self.assertEqual((it["reviewer"], it["deployed"]["commit"]), ("maomao", "a395e8e49"))
        self.assertTrue(it["returned_at"])
        self.assertIn("待上线验收", it["status"])

    def test_done_record_status_is_done(self):
        # #597 N3：结束的条目进 board-done.jsonl 时 status 要是「已完成」，不能带着原来的「进行中」
        board.add("写 hello.py", "-", "进行中", "橘")
        self.assertTrue(board.done(1, 0))
        rec = json.loads((Path(TMP) / "board-done.jsonl").read_text().splitlines()[-1])
        self.assertEqual(rec["status"], "已完成")
        self.assertIn("done_at", rec)

    def test_bad_input(self):
        self.assertNotEqual(cli("done", "9")[0], 0)
        self.assertNotEqual(cli("done", "x")[0], 0)
        self.assertNotEqual(cli("add", "只有一项")[0], 0)
        self.assertEqual(cli(), (0, "（任务板是空的）"))

    def test_add_refuses_lookback(self):
        self.assertEqual(cli("add", "修登录页", "-", "在做", "橘"), (0, "#1"))
        rc, out = cli("add", "#1 回来看", "-", "在做", "橘")
        self.assertNotEqual(rc, 0); self.assertIn("指向板上已有的 #1", out)
        rc, out = cli("add", "回头看看", "-", "等着 CI", "橘")
        self.assertNotEqual(rc, 0); self.assertIn("没有 PR 号/路径", out)
        self.assertEqual(cli("add", "#9 不在板上", "-", "在做", "橘"), (0, "#2"))  # 指向不存在的编号不算回看
        self.assertEqual(cli("add", "等 CI", "PR #12", "等着 CI", "橘"), (0, "#3"))  # 等着但有 PR 号
        self.assertEqual(cli("add", "等合并", "-", "等着 PR #13 合", "橘"), (0, "#4"))
        self.assertEqual(len(cli()[1].splitlines()), 4)

    def test_done_needs_rework_and_reason(self):
        cli("add", "x", "-", "s", "橘")
        rc, out = cli("done", "1")
        self.assertNotEqual(rc, 0); self.assertIn("要写返工次数", out)
        rc, out = cli("done", "1", "2")
        self.assertNotEqual(rc, 0); self.assertIn("要写原因", out)
        self.assertNotEqual(cli("done", "1", "1", "  ")[0], 0)
        self.assertEqual(cli()[1].count("#1 "), 1)  # 被拒的不结束
        self.assertEqual(cli("done", "1", "1", "没先读现有实现"), (0, "已结束"))

    def test_next_subcommand_needs_later(self):
        cli("add", "x", "-", "s", "橘")
        rc = subprocess.run([str(HERE.parent / "lead" / "board"), "next", "1", "14:30"], capture_output=True, text=True,
                                 env={k: v for k, v in os.environ.items() if k != "BOARD_LATER"} | {"BOARD_DIR": TMP}).returncode
        self.assertNotEqual(rc, 0)
        self.assertNotIn("next", board.items()[0])
        env = {**os.environ, "BOARD_DIR": TMP, "BOARD_LATER": "1"}
        p = subprocess.run([str(HERE.parent / "lead" / "board"), "next", "1", "14:30"], capture_output=True, text=True, env=env)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(p.stdout.splitlines(), ["{}", board.short(board.items()[0])])  # 第二行是短名（#2231）
        self.assertEqual(board.items()[0]["next"], "14:30")
        p = subprocess.run([str(HERE.parent / "lead" / "board"), "next", "1", "--restore", "{}"], capture_output=True, text=True, env=env)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertNotIn("next", board.items()[0])
        p = subprocess.run([str(HERE.parent / "lead" / "board"), "next", "9", "14:30"], capture_output=True, text=True, env=env)
        self.assertNotEqual(p.returncode, 0)

    def test_context_push_changes_with_board(self):
        self.assertEqual(ctxsvc.board_items(), [])  # 没用过任务板不附
        board._write([])
        empty = ctxsvc.board_items()
        self.assertIn("现在没有进行中的事", empty[0]["desc"])
        os.environ["CC_SESSION_KEY"] = "discord:1"  # 条目按频道分（#611），这里造本频道的一条
        try:
            board.add("x", "y", "z", "橘")
        finally:
            os.environ.pop("CC_SESSION_KEY")
        one = ctxsvc.board_items("discord:1")
        self.assertNotEqual(empty[0]["path"], one[0]["path"])  # 板子变了 path 就变，cc-connect 会重推
        # #2407：每件只列编号、事由、进度、谁；交接路径（y）这些进全文，按编号取
        self.assertIn("#1 x｜z｜橘", one[0]["desc"])
        cid = re.search(r"全文 \[#([0-9a-f]{8})\]", one[0]["desc"]).group(1)
        self.assertIn("#1 x｜y｜z｜橘", (ctxsvc.store_dir() / f"{cid}.md").read_text(encoding="utf-8"))
        self.assertEqual(one, ctxsvc.board_items("discord:1"))  # 不变就不重推
        self.assertIn("别的频道还有 1 件在做", ctxsvc.board_items("discord:2")[0]["desc"])  # 别的频道只计数（#611、#836）
        self.assertIn(one[0], ctxsvc.context({"key": "discord:1", "text": "hi", "bot": "jingyu"})["wiki"])

    def test_context_counts_backlog_without_listing_it(self):
        """进每轮上下文：待办只报个数，不占行（主板只留在做和等人的事）。"""
        os.environ["CC_SESSION_KEY"] = "discord:1"
        try:
            board.add("在做的活", "y", "进行中", "橘")
            board.add("顺手的小事", "-", "待修", "橘")
            board.backlog(2)
        finally:
            os.environ.pop("CC_SESSION_KEY")
        desc = ctxsvc.board_items("discord:1")[0]["desc"]
        self.assertIn("#1 在做的活", desc)
        self.assertNotIn("顺手的小事", desc)
        self.assertIn("另有 1 件待办", desc)

    def test_context_board_row_cut_long(self):
        """#2407：事由和进度太长只留前面，暂停写原因；全文按编号取。"""
        os.environ["CC_SESSION_KEY"] = "discord:1"
        try:
            board.add("长" * 300, "~/notes/h.md", "进" * 200, "橘")
        finally:
            os.environ.pop("CC_SESSION_KEY")
        desc = ctxsvc.board_items("discord:1")[0]["desc"]
        self.assertIn("#1 " + "长" * ctxsvc.BOARD_WHAT + "…｜" + "进" * ctxsvc.BOARD_STATUS + "…｜橘", desc)
        self.assertLess(len(desc), 300)

    def test_not_a_team_status_file(self):  # cc-connect 把 team/*.json 当队友状态读，任务板不能叫 .json
        board.add("x", "y", "z", "橘")
        self.assertEqual(list(Path(TMP).glob("*.json")), [])


class AppendForward(unittest.TestCase):
    """「## 转交结果」节：插在节内最后一条后面，节不存在就新建；写失败时原文件不动。

    用户 2026-10-28「为什么又重新跑了一次，什么问题修一下」——转交结果落进后面的「## 检查点」，
    工作区读到的还是旧的「接着做」；返工要求再加一条：半途失败不能把交接文件写坏。
    """

    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())

    def write(self, text):
        p = self.dir / "handoff.prompt"
        p.write_text(text, encoding="utf-8")
        return p

    def read(self, p):
        return p.read_text(encoding="utf-8")

    def test_inserts_inside_forward_section(self):
        p = self.write("# 交接\n\n## 交给工作区\n做 A。\n\n## 转交结果\n- 早期一条\n\n## 检查点\n- 别动这里\n")
        board.append_forward(str(p), "11:20 新结果")
        self.assertEqual(
            self.read(p),
            "# 交接\n\n## 交给工作区\n做 A。\n\n## 转交结果\n- 早期一条\n- 11:20 新结果\n\n## 检查点\n- 别动这里\n",
        )

    def test_creates_section_when_missing(self):
        p = self.write("# 交接\n\n## 交给工作区\n做 A。\n")
        board.append_forward(str(p), "11:20 第一条")
        self.assertEqual(self.read(p), "# 交接\n\n## 交给工作区\n做 A。\n\n## 转交结果\n- 11:20 第一条\n")

    def test_section_at_eof_without_trailing_newline(self):
        p = self.write("# 交接\n\n## 转交结果\n- 早期一条")
        board.append_forward(str(p), "11:20 新结果")
        self.assertEqual(self.read(p), "# 交接\n\n## 转交结果\n- 早期一条\n- 11:20 新结果\n")

    def test_empty_file(self):
        p = self.write("")
        board.append_forward(str(p), "11:20 第一条")
        self.assertEqual(self.read(p), "## 转交结果\n- 11:20 第一条\n")

    def test_keeps_file_mode(self):
        p = self.write("# 交接\n")
        os.chmod(p, 0o640)
        board.append_forward(str(p), "11:20 新结果")
        self.assertEqual(os.stat(p).st_mode & 0o777, 0o640)

    def test_failure_leaves_file_byte_identical(self):
        # 半截代理对：utf-8 编不出来，旧实现已经 open(path,"w") 截断了文件。
        before = "# 交接\n\n## 交给工作区\n做 A。\n\n## 检查点\n- 后面这些不能丢\n"
        p = self.write(before)
        original = p.read_bytes()
        with self.assertRaises(ValueError):
            board.append_forward(str(p), "11:2\ud800 坏摘要")
        self.assertEqual(p.read_bytes(), original)

    def test_failure_writes_no_temp_file(self):
        p = self.write("# 交接\n")
        with self.assertRaises(ValueError):
            board.append_forward(str(p), "\udfff")
        self.assertEqual([f.name for f in self.dir.iterdir()], ["handoff.prompt"])

    def test_long_multiline_summary_stays_one_entry(self):
        p = self.write("# 交接\n\n## 转交结果\n- 旧\n\n## 检查点\n- 保留\n")
        board.append_forward(str(p), "11:20 第一行\n第二行\n第三行")
        got = self.read(p)
        self.assertIn("- 11:20 第一行\n第二行\n第三行\n\n## 检查点", got)

    def test_non_handoff_file_is_left_byte_identical(self):
        """where 可以是代码、配置、成品或普通文档路径：往里追加「## 转交结果」会把文件写坏。
        不是交接文件的一个字节都不碰，也不抛异常——暂停/挪待办/提问照常完成。"""
        bodies = {
            "ingest.py": "import json\n\n\ndef main():\n    print(json.dumps({'ok': True}))\n",
            "config.json": '{"name": "wiki", "watch": true}\n',
            "README.md": "# Project\n\nRegular docs, not a handoff.\n",
        }
        for name, body in bodies.items():
            with self.subTest(name=name):
                p = self.dir / name
                p.write_text(body, encoding="utf-8")
                original = p.read_bytes()
                self.assertFalse(board.is_handoff_file(str(p)))
                with contextlib.redirect_stderr(io.StringIO()) as err:
                    self.assertFalse(board.append_forward(str(p), "11:20 新结果"))
                self.assertEqual(p.read_bytes(), original)
                self.assertIn("不是交接文件", err.getvalue())
                self.assertEqual([f.name for f in self.dir.glob(".forward-*")], [])  # 没留下临时文件

    def test_handoff_suffixes_still_append(self):
        """带交接节的 .md/.markdown、.prompt 和无后缀的老交接照旧写进「## 转交结果」。"""
        for name in ("a.md", "b.markdown", "c.prompt"):
            with self.subTest(name=name):
                p = self.dir / name
                p.write_text("# 交接\n\n## 交给工作区\n做 A。\n", encoding="utf-8")
                self.assertTrue(board.append_forward(str(p), "11:20 新结果"))
                self.assertIn("## 转交结果\n- 11:20 新结果", self.read(p))
        for idx, body in enumerate((
            "# 任务\n\n# 用户原话\n内容\n\n### 验收标准\n1. 通过\n",
            "# 任务\n\n## 用户原话\n内容\n\n##  验收标准\n1. 通过\n\n##  停止条件\n交回即可\n",
        )):
            with self.subTest(case=idx):
                p = self.dir / f"task-level-{idx}.md"
                p.write_text(body, encoding="utf-8")
                self.assertTrue(board.append_forward(str(p), "11:20 新结果"))
                self.assertIn("## 转交结果\n- 11:20 新结果", self.read(p))
        p = self.dir / "legacy-handoff"
        p.write_text("# 交接\n\n## 转交结果\n- 早期一条\n", encoding="utf-8")
        board.append_forward(str(p), "11:20 新结果")
        self.assertIn("- 早期一条\n- 11:20 新结果", self.read(p))

    def test_non_handoff_markdown_with_single_section_is_rejected(self):
        """只含单个「## 验收标准」「## 用户原话」「## 停止条件」的报告/说明文档或代码块示例不算交接文件。"""
        cases = {
            "report-acceptance-only.md": "# 验收报告\n\n## 验收标准\n- 第 1 条通过\n\n## 结论\n已完成\n",
            "notes-quote-only.md": "# 讨论摘录\n\n## 用户原话\n> 记一笔\n",
            "doc-stop-only.md": "# 规范\n\n## 停止条件\n超时即停\n",
            "doc-fenced-example.md": "# 模板说明\n\n```markdown\n## 用户原话\n示例\n\n## 验收标准\n示例\n```\n",
        }
        for name, body in cases.items():
            with self.subTest(name=name):
                p = self.dir / name
                p.write_text(body, encoding="utf-8")
                original = p.read_bytes()
                self.assertFalse(board.is_handoff_file(str(p)))
                with contextlib.redirect_stderr(io.StringIO()):
                    self.assertFalse(board.append_forward(str(p), "11:20 不应写入"))
                self.assertEqual(p.read_bytes(), original)

    def test_forward_reuses_existing_non_h2_heading_without_duplicate(self):
        """已有非二级「转交结果」标题（如 ### 转交结果）时直接追加到该节，不重复建「## 转交结果」。"""
        p = self.dir / "h3-forward.md"
        p.write_text("# 交接\n\n### 转交结果\n- 早期一条\n\n### 检查点\n- 保留\n", encoding="utf-8")
        self.assertTrue(board.is_handoff_file(str(p)))
        self.assertTrue(board.append_forward(str(p), "11:20 新结果"))
        got = self.read(p)
        self.assertIn("### 转交结果\n- 早期一条\n- 11:20 新结果\n\n### 检查点\n- 保留\n", got)
        self.assertEqual(got.count("转交结果"), 1)

        p_eof = self.dir / "h3-eof.md"
        p_eof.write_text("# 交接\n\n### 转交结果\n- 早期一条\n", encoding="utf-8")
        self.assertTrue(board.append_forward(str(p_eof), "11:21 末尾追加"))
        got_eof = self.read(p_eof)
        self.assertIn("### 转交结果\n- 早期一条\n- 11:21 末尾追加\n", got_eof)
        self.assertEqual(got_eof.count("转交结果"), 1)

        # Subheading inside ## 转交结果 or issue-number line (#123) must not split the section prematurely.
        p_sub = self.dir / "h2-sub.md"
        p_sub.write_text("# 交接\n\n## 转交结果\n- 早期一条\n#1234 说明\n### 补充\n- 细项\n\n## 检查点\n- 保留\n", encoding="utf-8")
        self.assertTrue(board.append_forward(str(p_sub), "11:22 追加在二级节尾"))
        got_sub = self.read(p_sub)
        self.assertIn("### 补充\n- 细项\n- 11:22 追加在二级节尾\n\n## 检查点", got_sub)
        self.assertEqual(got_sub.count("转交结果"), 1)

    def test_inline_triple_backticks_do_not_open_code_fence(self):
        """行首含行内反引号代码（如 ```inline``` text）不是围栏代码块开头，后续合法标题仍应识别。"""
        p = self.dir / "inline-code-handoff.md"
        p.write_text(
            "# 任务说明\n\n```inline``` text\n\n## 用户原话\n内容\n\n## 验收标准\n1. 通过\n",
            encoding="utf-8",
        )
        self.assertTrue(board.is_handoff_file(str(p)))
        self.assertTrue(board.append_forward(str(p), "11:25 新结果"))
        self.assertIn("## 转交结果\n- 11:25 新结果", self.read(p))

        # Tilde fences still allow tildes inside the info string and ignore headings inside the block.
        p_tilde = self.dir / "tilde-fence-doc.md"
        p_tilde.write_text(
            "# 文档\n\n~~~md~example\n## 用户原话\n示例\n\n## 验收标准\n示例\n~~~\n",
            encoding="utf-8",
        )
        self.assertFalse(board.is_handoff_file(str(p_tilde)))

    def test_indented_code_fence_follows_commonmark_three_space_limit(self):
        """四空格或 Tab 缩进的反引号是缩进代码块，不是围栏开闭标记；0-3 空格缩进仍按围栏处理。"""
        # 4-space indented backtick marker must not open a fence that hides subsequent headings.
        p_four = self.dir / "four-space-opener.md"
        p_four.write_text(
            "# 任务说明\n\n    ```\n\n## 用户原话\n内容\n\n## 验收标准\n1. 通过\n",
            encoding="utf-8",
        )
        self.assertTrue(board.is_handoff_file(str(p_four)))
        self.assertTrue(board.append_forward(str(p_four), "11:26 新结果"))
        self.assertIn("## 转交结果\n- 11:26 新结果", self.read(p_four))

        # Tab-indented backtick marker must also not open a fence.
        p_tab = self.dir / "tab-opener.md"
        p_tab.write_text(
            "# 任务说明\n\n\t```\n\n## 用户原话\n内容\n\n## 验收标准\n1. 通过\n",
            encoding="utf-8",
        )
        self.assertTrue(board.is_handoff_file(str(p_tab)))

        # 4-space indented backticks inside a valid 3-space fence must not prematurely close it.
        p_unclosed = self.dir / "four-space-non-closer.md"
        p_unclosed.write_text(
            "# 示例文档\n\n   ```markdown\n    ```\n## 用户原话\n示例\n\n## 验收标准\n示例\n",
            encoding="utf-8",
        )
        self.assertFalse(board.is_handoff_file(str(p_unclosed)))

        # 3-space indented opening and closing fences work normally.
        p_three = self.dir / "three-space-fence.md"
        p_three.write_text(
            "# 任务说明\n\n   ```markdown\n示例\n   ```\n\n## 用户原话\n内容\n\n## 验收标准\n1. 通过\n",
            encoding="utf-8",
        )
        self.assertTrue(board.is_handoff_file(str(p_three)))

    def test_missing_path_and_url_are_not_handoff(self):
        self.assertFalse(board.is_handoff_file(""))
        self.assertFalse(board.is_handoff_file("   "))
        self.assertFalse(board.is_handoff_file(str(self.dir / "nope.md")))
        self.assertFalse(board.is_handoff_file("https://github.com/zuiho-kai/bothouse/pull/1"))
        self.assertFalse(board.append_forward("https://example.com/x.md", "11:20 新结果"))

    def test_leading_space_filename_matches_writer_path(self):
        """检查和写入必须使用同一原始路径：前导空格相对路径存在时不能因 strip() 错检另一个名字。"""
        old_cwd = os.getcwd()
        os.chdir(self.dir)
        try:
            spaced = Path(" handoff.md")
            spaced.write_text("# 交接\n\n## 交给工作区\n做 A。\n", encoding="utf-8")
            self.assertFalse(Path("handoff.md").exists())
            self.assertTrue(board.is_handoff_file(" handoff.md"))
            self.assertTrue(board.append_forward(" handoff.md", "11:20 新结果"))
            self.assertIn("## 转交结果\n- 11:20 新结果", spaced.read_text(encoding="utf-8"))
            self.assertFalse(Path("handoff.md").exists())

            existing = Path("real.md")
            existing.write_text("# 交接\n\n## 交给工作区\n做 B。\n", encoding="utf-8")
            self.assertFalse(board.is_handoff_file(" real.md"))
            self.assertFalse(board.append_forward(" real.md", "11:21 不应写入"))
            self.assertEqual(existing.read_text(encoding="utf-8"), "# 交接\n\n## 交给工作区\n做 B。\n")
        finally:
            os.chdir(old_cwd)


class AppendForwardNotAHandoff(unittest.TestCase):
    """暂停/挪待办/提问命中非交接文件：条目状态照常变，文件字节不变。"""

    def setUp(self):
        for f in Path(TMP).glob("board*"):
            f.unlink()
        self.dir = Path(tempfile.mkdtemp())  # 夹具不落 TMP 根：那里别的用例会数文件

    def test_pause_and_backlog_leave_code_files_untouched(self):
        py, cfg = self.dir / "ingest.py", self.dir / "config.json"
        py.write_text("import json\n\n\ndef main():\n    print(json.dumps({'ok': True}))\n", encoding="utf-8")
        cfg.write_text('{"name": "wiki", "watch": true}\n', encoding="utf-8")
        before = (py.read_bytes(), cfg.read_bytes())
        board.set_prune_conf(on=False)  # 这里只看写文件；暂停挂的自动收起定时见 test_board_prune.py
        try:
            self.assertEqual(cli("add", "改 ingest", str(py), "在做", "工作区1", "--short", "改 ingest"), (0, "#1"))
            self.assertEqual(cli("add", "改配置", str(cfg), "在做", "工作区1", "--short", "改配置"), (0, "#2"))
            self.assertEqual(cli("pause", "1", "能定：先停；还缺：无；下一棒：龙娘")[0], 0)
            self.assertEqual(cli("backlog", "2", "--why", "排在后面")[0], 0)
            self.assertTrue(board.items()[0].get("paused"))
            self.assertTrue(board.items()[1].get("backlog"))
            self.assertEqual((py.read_bytes(), cfg.read_bytes()), before)
            # 提问同样只记「等你」，文件不动；命令本身不失败
            self.assertEqual(cli("add", "改脚本第三件", str(py), "在做", "工作区1", "--short", "第三件"), (0, "#3"))
            code, out = cli("ask", "3")
            self.assertEqual(code, 0, out)  # 跳过不影响命令成功
            self.assertIn("已记等你", out)
            self.assertIn("不是交接文件", out)  # 可解释地跳过：留一行说明
            self.assertEqual((py.read_bytes(), cfg.read_bytes()), before)
        finally:
            board.set_prune_conf(on=True)


class Increments(unittest.TestCase):
    """暂停/恢复、挂卡、返工汇总、开着的 PR 提示。"""
    def setUp(self):
        for f in Path(TMP).glob("board*"):
            f.unlink()

    def test_pause_resume(self):
        cli("add", "推理引擎", "-", "调参", "龙娘")
        self.assertEqual(cli("pause", "1", "等显卡。能定：先停；还缺：显卡；下一棒：龙娘"), (0, "已暂停"))
        self.assertIn("｜暂停（", cli()[1])
        self.assertIn("等显卡", cli()[1])
        self.assertEqual(board.items()[0]["pause_why"], "等显卡。能定：先停；还缺：显卡；下一棒：龙娘")  # 原生团队板按它出「暂停」块（core/team_task_board.go）
        self.assertFalse((Path(TMP) / "board-done.jsonl").exists())  # 暂停不算做完
        self.assertEqual(cli("resume", "1"), (0, "已恢复\ncurrent task verified"))
        self.assertEqual(cli("resume", "1"), (0, "#1 没在暂停\ncurrent task verified"))
        self.assertNotIn("暂停", cli()[1])
        self.assertNotEqual(cli("pause", "9")[0], 0)
        self.assertNotEqual(cli("resume", "9")[0], 0)
        refused = cli("pause", "1", "等显卡")
        self.assertNotEqual(refused[0], 0)
        for part in ("现在能定什么", "还缺什么", "下一棒是谁"):
            self.assertIn(part, refused[1])
        self.assertFalse(board.items()[0].get("paused"))

    def test_backlog_hides_from_list_and_resume_brings_it_back(self):
        """待办：默认列表和置顶团队板不列，board backlog 单独列（用户 2026-11-05「任务板怎么还有一堆任务」）。"""
        cli("add", "进程不回收", "-", "待修", "肥鱼", "--short", "进程")
        cli("add", "在做的活", "-", "进行中", "橘", "--short", "在做")
        self.assertEqual(cli("backlog", "1", "--why", "排在 bug 后"), (0, "已挪进待办：#1（board backlog 看，board resume <编号> 恢复）"))
        self.assertEqual([l.split()[0] for l in cli()[1].splitlines()], ["#2"])  # 默认列表只剩在做
        self.assertEqual(board.items()[0]["backlog_why"], "排在 bug 后")
        self.assertEqual(board.backlog_count(), 1)
        back = cli("backlog")[1].splitlines()
        self.assertEqual(len(back), 1)
        self.assertIn("｜待办（", back[0])  # 待办自己那行带标记
        self.assertIn("排在 bug 后", back[0])
        self.assertFalse((Path(TMP) / "board-done.jsonl").exists())  # 待办不算做完，也不删条目
        self.assertEqual(cli("resume", "1"), (0, "已恢复\ncurrent task verified"))
        self.assertNotIn("待办", cli()[1])
        self.assertEqual(cli("backlog")[1], "（没有待办）")
        self.assertNotEqual(cli("backlog", "9")[0], 0)

    def test_resume_requires_valid_current_task_check(self):
        from unittest.mock import patch
        self.assertEqual(cli("add", "核对恢复", "-", "在做", "龙娘"), (0, "#1"))
        self.assertEqual(cli("pause", "1", "能定：先停；还缺：核对；下一棒：龙娘"), (0, "已暂停"))
        before = board._read()
        fake = Path(TMP) / "fakecheck"
        log = Path(TMP) / "check.log"
        for response, returncode, message in (
            ('{"allowed":false,"message":"task is closed"}', 0, "task is closed"),
            ("", 0, "有效记录"),
            ("not JSON", 0, "有效记录"),
            ('{"allowed":true}', 1, "未通过"),
        ):
            with self.subTest(response=response, returncode=returncode):
                log.write_text("")
                fake.write_text(f'''#!/bin/sh
echo "$@" >> {log}
[ "$1 $2" = "workspace check" ] || exit 1
printf '%s\\n' '{response}'
exit {returncode}
''')
                fake.chmod(0o700)
                with patch.dict(os.environ, {"CC_BIN": str(fake)}):
                    result, output = cli("resume", "1")
                self.assertNotEqual(result, 0, output)
                self.assertIn(message, output)
                self.assertEqual(board._read(), before)
                self.assertEqual(log.read_text().splitlines(), ["workspace check --board 1 --action resume --json"])
    def test_backlog_parks_workspace_and_resume_takes_it_back(self):
        """待办同样把工作区放回池子；board resume 像暂停一样先向桥收回再绑回（不然两个聊天频道抢一个工作区）。"""
        log = Path(TMP) / "park2.log"
        log.write_text("")
        fake = Path(TMP) / "fakepark3"
        fake.write_text(f"""#!/bin/sh
[ "$2" = transition ] && {{ echo '{{"known":false}}'; exit 0; }}
echo "$@" >> {log}
case "$2" in
  check) echo '{{"allowed":true,"message":"current task verified"}}' ;;
  park) echo '{{"freed":true}}' ;;
  claim) echo ok ;;
  *) exit 1 ;;
esac
""")
        fake.chmod(0o755)
        os.environ["CC_BIN"] = str(fake)
        try:
            board.add("交来的活", "a.md", "已交接", "工作区1主角色", ws="discord:201", chat="discord:100:u1")
            bound = board.items()[0].get("bound")
            board.main(["backlog", "1"])
            self.assertEqual(log.read_text().strip(),
                             f"workspace park --session-key discord:201 --chat discord:100 --before {bound} --stop --json")
            row = board.items()[0]
            self.assertNotIn("ws", row)
            self.assertEqual(row["ws_was"], "discord:201")  # 恢复时向桥收回它
            with contextlib.redirect_stdout(io.StringIO()):
                board.main(["resume", "1"])
            self.assertEqual([c.split()[1] for c in log.read_text().splitlines()], ["park", "check", "claim"])
            self.assertIn("workspace check --board 1 --action resume --json", log.read_text())
            self.assertEqual(board.items()[0]["ws"], "discord:201")
        finally:
            os.environ["CC_BIN"] = NOBRIDGE

    def test_backlog_takes_over_pause_and_update_takes_it_back(self):
        """从暂停挪进待办要算待办不算暂停；改了状态（有人接手）就撤掉待办标记，回主板。"""
        cli("add", "QQ插话点表情", "-", "待修", "待接手")
        self.assertEqual(cli("pause", "1", "等排期。能定：先停；还缺：排期；下一棒：肥鱼"), (0, "已暂停"))
        cli("backlog", "1")
        row = board.items()[0]
        self.assertIn("backlog", row)
        self.assertNotIn("paused", row)  # 团队板的「暂停 N 件」不能再算它
        self.assertEqual(cli("update", "1", "已接手", "-", "肥鱼")[0], 0)
        row = board.items()[0]
        self.assertNotIn("backlog", row)
        self.assertEqual([l.split()[0] for l in cli()[1].splitlines()], ["#1"])

    def test_backlog_item_not_in_ws_task_or_exp_task(self):
        """工作区上下文按 ws 认「这件活在做什么」：挪进待办的不能再被认成在做的活。"""
        board.add("顺手的事", "-", "待修", "工作区1主角色", ws="discord:ws1", chat="discord:ch1")
        os.environ["CC_SESSION_KEY"] = "discord:ws1:u1"
        try:
            self.assertEqual(ctxsvc.ws_task("discord:ws1"), 1)
            board.backlog(1)
            self.assertIsNone(ctxsvc.ws_task("discord:ws1"))
            self.assertIsNone(ctxsvc.exp_task("discord:ch1"))
        finally:
            os.environ.pop("CC_SESSION_KEY")

    def test_pause_parks_only_bound_item(self):
        """交给工作区的条目绑了工作区（ws）：pause 时 <桥> workspace park 一次、解绑；没绑的不动桥。"""
        log = Path(TMP) / "park.log"
        log.write_text("")
        fake = Path(TMP) / "fakepark"
        fake.write_text(f"#!/bin/sh\n[ \"$2\" = transition ] && {{ echo '{{\"known\":false}}'; exit 0; }}\necho \"$@\" >> {log}\n"
                        'case "$2" in\n  check) echo \'{"allowed":true,"message":"current task verified"}\' ;;\n'
                        '  park) echo \'{"freed":true}\' ;;\n  claim) echo ok ;;\n  *) exit 1 ;;\nesac\n')
        fake.chmod(0o755)
        os.environ["CC_BIN"] = str(fake)
        board.set_prune_conf(on=False)  # 这里只看 park；暂停挂的自动收起定时见 test_board_prune.py
        try:
            board.add("交来的活", "n.md", "已交接", "工作区1主角色", ws="feishu:oc_1", chat="feishu:oc_chat:u1")
            os.environ["CC_SESSION_KEY"] = "feishu:oc_1:u1"
            board.add("顺手的事", "-", "s", "工作区1主角色")
            os.environ.pop("CC_SESSION_KEY")
            self.assertEqual(board.items()[1]["sk"], "feishu:oc_1")  # 会话 key 去掉用户段
            board.main(["pause", "2", "能定：测；还缺：无；下一棒：测"])
            self.assertEqual(log.read_text(), "")
            board.main(["pause", "1", "能定：测；还缺：无；下一棒：测"])
            self.assertEqual(log.read_text().split(), ["workspace", "park", "--session-key", "feishu:oc_1",
                                                       "--chat", "feishu:oc_chat", "--before", board.items()[0]["bound"],
                                                       "--stop", "--json"])  # 暂停 = 用户喊停，连同那一轮一起停（#571）
            self.assertNotIn("ws", board.items()[0])
            board.main(["resume", "1"]); board.main(["pause", "1", "能定：测；还缺：无；下一棒：测"])
            calls = log.read_text().splitlines()  # 恢复时向桥收回（claim）、重新绑上，再停再放一次
            self.assertEqual([c.split()[1] for c in calls], ["park", "check", "claim", "park"])
            self.assertIn("workspace check --board 1 --action resume --json", calls)
        finally:
            os.environ["CC_BIN"] = NOBRIDGE

    def test_pause_park_timeout_aborts_pause(self):
        """#2086: board pause 放回工作区超时或失败时不得吞错，必须阻断退出，board 条目不落盘 paused。"""
        fake = Path(TMP) / "fakepark_timeout"
        fake.write_text("#!/bin/sh\n[ \"$2\" = transition ] && { echo '{\"known\":false}'; exit 0; }\necho 'timeout after 15 seconds' >&2; exit 1\n")
        fake.chmod(0o755)
        os.environ["CC_BIN"] = str(fake)
        board.set_prune_conf(on=False)
        try:
            board.add("交来的活", "n.md", "已交接", "工作区1主角色", ws="discord:ws1", chat="discord:ch1")
            with self.assertRaises(SystemExit) as cm:
                board.main(["pause", "1", "能定：测；还缺：无；下一棒：测"])
            self.assertIn("工作区放回失败", str(cm.exception))
            it = board.items()[0]
            self.assertFalse(it.get("paused"))
            self.assertEqual(it.get("status"), "已交接")
            self.assertEqual(it.get("ws"), "discord:ws1")
        finally:
            os.environ["CC_BIN"] = NOBRIDGE

    def test_self_pause_in_own_workspace_records_request(self):
        """agentm #26（11-09）：工作区在自己那一轮 board pause 自己的活：不暂停、不 park（park 会清会话、掐掉这一轮，
        暂停又会让桥扣下交回），只记 pause_req，叫它交 [report]；别处 pause 照旧停、照旧 park --stop。"""
        log = Path(TMP) / "selfpark.log"
        log.write_text("")
        fake = Path(TMP) / "fakeselfpark"
        fake.write_text(f"#!/bin/sh\n[ \"$2\" = transition ] && {{ echo '{{\"known\":false}}'; exit 0; }}\necho \"$@\" >> {log}\necho '{{\"freed\":true}}'\n")
        fake.chmod(0o755)
        os.environ["CC_BIN"] = str(fake)
        board.set_prune_conf(on=False)
        try:
            board.add("交来的活", "n.md", "已交接", "工作区1主角色", ws="discord:ws1", chat="discord:ch1")
            os.environ["CC_SESSION_KEY"] = "discord:ws1:u1"
            buf = io.StringIO()
            with contextlib.redirect_stdout(buf):
                board.main(["pause", "1", "十分钟上限。能定：先停；还缺：时间；下一棒：主角色"])
            self.assertIn("[report] #1", buf.getvalue())
            it = board.items()[0]
            self.assertEqual(it.get("pause_req"), "十分钟上限。能定：先停；还缺：时间；下一棒：主角色")
            self.assertFalse(it.get("paused"))
            self.assertEqual(it.get("ws"), "discord:ws1")
            self.assertEqual(log.read_text(), "")
            os.environ["CC_SESSION_KEY"] = "discord:ch1:u1"  # 聊天频道里 pause：照旧停、连那一轮一起停
            board.main(["pause", "1", "能定：测；还缺：无；下一棒：测"])
            it = board.items()[0]
            self.assertTrue(it.get("paused"))
            self.assertNotIn("pause_req", it)
            self.assertIn("--stop", log.read_text().split())
        finally:
            os.environ.pop("CC_SESSION_KEY", None)
            os.environ["CC_BIN"] = NOBRIDGE

    def test_done_parks_bound_item(self):
        """用户 2026-11-04「交回/暂停/验收完当场放回」：没交回就直接 done 的条目还绑着工作区，
        当场 park 放回，不等每小时对账；已交回（解绑）或没绑工作区的不动桥。"""
        log = Path(TMP) / "parkdone.log"
        log.write_text("")
        fake = Path(TMP) / "fakeparkdone"
        fake.write_text(f"#!/bin/sh\n[ \"$2\" = transition ] && {{ echo '{{\"known\":false}}'; exit 0; }}\necho \"$@\" >> {log}\necho '{{\"freed\":true}}'\n")
        fake.chmod(0o755)
        os.environ["CC_BIN"] = str(fake)
        board.set_prune_conf(on=False)
        try:
            board.add("交来的活", "a.md", "已交接", "工作区1主角色", ws="discord:201", chat="discord:100")
            board.add("另一件", "b.md", "已交接", "工作区2主角色", ws="discord:202", chat="discord:100")
            board.add("顺手的事", "-", "s", "主角色")
            bound = board.items()[0]["bound"]
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                board.main(["done", "1", "0"])
            self.assertIn("工作区已放回池子", out.getvalue())
            self.assertEqual(log.read_text().split(), ["workspace", "park", "--session-key", "discord:201",
                                                       "--chat", "discord:100", "--before", bound, "--stop", "--json"])
            log.write_text("")
            with contextlib.redirect_stdout(io.StringIO()):
                board.main(["done", "2", "0"])  # #699 D：收尾词不再结束，只有 done
            self.assertIn("--session-key discord:202", log.read_text())
            log.write_text("")
            with contextlib.redirect_stdout(io.StringIO()):
                board.main(["done", "3", "0"])
            self.assertEqual(log.read_text(), "")  # 没绑工作区：不问桥
        finally:
            os.environ["CC_BIN"] = NOBRIDGE

    def test_park_names_chat_and_task(self):
        """审查 pr261-code.md 第 1 条：pause / 把「谁」改走时 park 带上交活的聊天频道和绑定时刻，桥只放这一件；
        工作区已归别的聊天频道（假桥按 --chat 判）时桥拒绝，什么都不放。没记聊天频道的绑定条目不动桥。"""
        log = Path(TMP) / "park1.log"
        log.write_text("")
        fake = Path(TMP) / "fakepark1"
        # 假桥：工作区 201 眼下归 discord:300（聊天频道 Y）；不带 --chat discord:300 的 park 一律当成放掉 Y 的活
        fake.write_text(f"""#!/bin/sh
[ "$2" = transition ] && {{ echo '{{"known":false}}'; exit 0; }}
[ "$2" = park ] || exit 1
echo "$@" >> {log}
case "$*" in
  *"--chat discord:300"*) echo '{{"freed":true}}' ;;
  *"--chat "*) echo "Error: team workspace park: discord:201 belongs to discord:300, not discord:100: workspace is not owned by any chat channel" >&2; exit 1 ;;
  *) echo "STOLE" >> {log}; echo '{{"freed":true}}' ;;
esac
""")
        fake.chmod(0o755)
        os.environ["CC_BIN"] = str(fake)
        try:
            board.add("X 交的 B", "b.md", "已交接", "工作区1主角色", ws="discord:201", chat="discord:100:u1")
            board.add("X 交的 E", "e.md", "已交接", "工作区1主角色", ws="discord:201", chat="discord:100")
            board.add("没记聊天频道", "c.md", "已交接", "工作区1主角色", ws="discord:201")
            cur = board._read()  # 建活现在必带归属（#2010）；这里造一条归属没记的旧条目
            cur[2].pop("chat", None)
            board._write(cur)
            bound = board.items()[0].get("bound")
            board.main(["pause", "1", "能定：测；还缺：无；下一棒：测"])
            board.main(["update", "2", "s", "", "待接手"])  # 待接手：离开工作区（#1111 后只改负责人不再解绑）
            board.main(["pause", "3", "能定：测；还缺：无；下一棒：测"])
            calls = log.read_text()
            self.assertNotIn("STOLE", calls)
            self.assertIn(f"workspace park --session-key discord:201 --chat discord:100 --before {bound} --stop --json", calls)
            self.assertEqual(len(calls.splitlines()), 2)  # 1 和 2 各问一次（被拒），3 不问桥
        finally:
            os.environ["CC_BIN"] = NOBRIDGE

    def test_paused_item_stays_on_chat_card(self):
        """审查 pr261-code.md 第 2 条：暂停或把「谁」改走后工作区放回池子，条目的卡片频道改回交活的聊天频道，
        原聊天频道的卡上还在、不跟着工作区到后来领走它的频道卡上；恢复收回后再回到工作区。"""
        fake = Path(TMP) / "fakepark2"
        fake.write_text("""#!/bin/sh
[ "$2" = transition ] && { echo '{"known":false}'; exit 0; }
case "$2" in
  check) echo '{"allowed":true,"message":"current task verified"}' ;;
  park) echo '{"freed":true}' ;;
  claim) echo ok ;;
  *) exit 1 ;;
esac
""")
        fake.chmod(0o755)
        os.environ["CC_BIN"] = str(fake)
        try:
            board.add("交来的活", "a.md", "已交接", "工作区1主角色", ws="discord:201", chat="discord:100:u1")
            board.add("另一块", "b.md", "已交接", "工作区1主角色", ws="discord:201", chat="discord:100")
            self.assertEqual(board.items()[0]["ch"], "201")
            board.main(["pause", "1", "能定：测；还缺：无；下一棒：测"])
            board.main(["update", "2", "s", "", "待接手"])  # 待接手：离开工作区（#1111 后只改负责人不再解绑）
            self.assertEqual([i["ch"] for i in board.items()], ["100", "100"])
            # 聊天频道 100 的卡（名下已没有工作区 201）列着它；后来领走 201 的频道（只认 201）的卡上没有
            self.assertEqual({i.get("chat") for i in board.items()}, {"discord:100"})  # 原生团队板按 chat 列在交活的聊天频道
            self.assertEqual([i for i in board.items() if i.get("ch") in {"201"}], [])
            board.main(["resume", "1"])
            self.assertEqual(board.items()[0]["ch"], "201")
        finally:
            os.environ["CC_BIN"] = NOBRIDGE

    def test_resume_reoccupies_or_refuses(self):
        """暂停后工作区放回池子；恢复/把「谁」改回时先以交活的聊天频道向桥认领：归别的聊天频道就拒绝、板子不改，
        没被领走就收回、重新绑上（之后再停会再放回）。"""
        log, owned = Path(TMP) / "claim.log", Path(TMP) / "owned"
        log.write_text("")
        fake = Path(TMP) / "fakebridge"
        fake.write_text(f"""#!/bin/sh
[ "$2" = transition ] && {{ echo '{{"known":false}}'; exit 0; }}
echo "$@" >> {log}
case "$2" in
  check) echo '{{"allowed":true,"message":"current task verified"}}' ;;
  park) echo '{{"freed":true}}' ;;
  list) echo '{{"parent":"discord:100","pool":[{{"id":"201","name":"工作区1"}},{{"id":"202","name":"工作区2"}}]}}' ;;
  claim) if [ -e {owned} ]; then echo "Error: team workspace claim: discord:100 → $3: workspace belongs to another chat channel (discord:300, until it finishes its last task)" >&2; exit 1; fi; echo ok ;;
  *) exit 1 ;;
esac
""")
        fake.chmod(0o755)
        os.environ["CC_BIN"] = str(fake)
        try:
            board.add("交来的活", "notes/a.md", "已交接", "工作区1主角色", ws="discord:201", chat="discord:100:u1")
            self.assertEqual(board.items()[0]["chat"], "discord:100")
            board.main(["pause", "1", "能定：测；还缺：无；下一棒：测"])
            it = board.items()[0]
            self.assertTrue(it.get("paused")); self.assertEqual(it["ws_was"], "discord:201"); self.assertNotIn("ws", it)
            # 被别的聊天频道领走：拒绝，非零退出，板子不改（还在暂停、还在板上、交接文件路径还在）
            owned.write_text("")
            with self.assertRaises(SystemExit) as e:
                board.main(["resume", "1"])
            self.assertIn("待接手", str(e.exception.code))
            it = board.items()[0]
            self.assertTrue(it.get("paused")); self.assertEqual(it["where"], "notes/a.md"); self.assertNotIn("ws", it)
            self.assertIn("workspace claim 201 --session-key discord:100 --board 1", log.read_text())
            # 没被领走：收回、重新绑上；再停会再放回一次
            owned.unlink()
            board.main(["resume", "1"])
            it = board.items()[0]
            self.assertFalse(it.get("paused")); self.assertEqual(it["ws"], "discord:201"); self.assertNotIn("ws_was", it)
            log.write_text("")
            board.main(["pause", "1", "能定：测；还缺：无；下一棒：测"])
            self.assertIn("workspace park --session-key discord:201", log.read_text())
            board.main(["resume", "1"])
            # 只改负责人（不点名别的工作区）：还绑着工作区1，不问桥（#1111）
            log.write_text("")
            board.main(["update", "1", "s", "", "龙娘"])
            self.assertEqual(board.items()[0]["ws"], "discord:201")
            self.assertNotIn("park", log.read_text())
            # 改派到工作区2：先认领工作区2，归别人就拒绝、「谁」不变
            owned.write_text("")
            with self.assertRaises(SystemExit):
                board.main(["update", "1", "s", "", "工作区2主角色"])
            self.assertEqual(board.items()[0]["who"], "龙娘")
            owned.unlink()
            log.write_text("")
            board.main(["update", "1", "s", "", "工作区2主角色"])
            self.assertIn("workspace claim 202 --session-key discord:100 --board 1", log.read_text())
            self.assertEqual(board.items()[0]["ws"], "discord:202")
            # 待接手不是工作区：不问桥
            log.write_text("")
            board.main(["update", "1", "s", "", "待接手"])
            self.assertNotIn("claim", log.read_text())
            self.assertEqual(board.items()[0]["who"], "待接手")
        finally:
            os.environ["CC_BIN"] = NOBRIDGE
            owned.unlink(missing_ok=True)

    def test_who_change_keeps_ws(self):
        """Issue #1111（用户 2026-11-05 选①）：改负责人不拆工作区绑定，主桥每小时收口（core reconcileTeamWorkspaces
        只认 ws 指向工作区、没暂停没结束的条目）不再把在跑的工作区当成空的收回。只有改派到另一个工作区或待接手才解绑。"""
        log = Path(TMP) / "keep.log"
        log.write_text("")
        fake = Path(TMP) / "fakekeep"
        fake.write_text(f"""#!/bin/sh
[ "$2" = transition ] && {{ echo '{{"known":false}}'; exit 0; }}
echo "$@" >> {log}
case "$2" in
  park) echo '{{"freed":true}}' ;;
  list) echo '{{"parent":"discord:100","pool":[{{"id":"201","name":"工作区1"}},{{"id":"202","name":"工作区2"}}]}}' ;;
  claim) echo ok ;;
esac
""")
        fake.chmod(0o755)
        os.environ["CC_BIN"] = str(fake)

        def live_ws():  # 和 core reconcileTeamWorkspaces 同一判据：ws 非空、没暂停、没结束
            return {i["ws"] for i in board.items() if i.get("ws") and not i.get("paused") and not i.get("done_at")}
        try:
            board.add("修重复回复", "notes/a.md", "已交接", "工作区1角色A", ws="discord:201", chat="discord:100")
            with contextlib.redirect_stdout(io.StringIO()):
                # 「谁」从「工作区N角色A」改成「角色A <频道id>」
                board.main(["update", "1", "在修", "", "角色A 1000000000000000113"])
                self.assertEqual(live_ws(), {"discord:201"})
                self.assertNotIn("ws_was", board.items()[0])
                # 同一工作区换个写法（名字指回眼下这个工作区）：不收回、不解绑、不问 claim/park
                board.main(["update", "1", "在修", "", "工作区1角色A"])
                self.assertEqual(live_ws(), {"discord:201"})
                self.assertNotIn("claim", log.read_text())
                self.assertNotIn("park", log.read_text())
                # 明确改派到工作区2：解绑工作区1、绑工作区2
                board.main(["update", "1", "改派", "", "工作区2角色A"])
                self.assertEqual(live_ws(), {"discord:202"})
                self.assertIn("workspace park --session-key discord:201", log.read_text())
                # 待接手：离开工作区
                board.main(["update", "1", "等人接", "", "待接手"])
                self.assertEqual(live_ws(), set())
        finally:
            os.environ["CC_BIN"] = NOBRIDGE

    def test_link(self):
        cli("add", "x", "-", "s", "橘")
        url = "https://discord.com/channels/1/2/3"
        self.assertNotEqual(cli("link", "1", "https://example.com/a")[0], 0)
        self.assertEqual(cli("link", "1", url), (0, "已挂卡"))
        self.assertEqual(board.items()[0]["card"], url)

    def test_rework_report(self):
        for k in range(4):
            cli("add", f"事{k}", "-", "s", "橘")
        cli("done", "1", "2", "没先读现有实现")
        cli("done", "2", "1", "没先读现有实现")
        cli("done", "3", "0")
        self.assertNotEqual(cli("done", "4")[0], 0)  # 返工次数必填
        board.done(4)  # 规矩之前结束的旧记录没填返工次数，汇总照样算「未填」
        out = cli("rework")[1].splitlines()
        self.assertEqual(out[0], "最近 14 天结束 4 件：返工 2 件，没返工 1 件，未填 1 件")
        self.assertTrue(out[1].startswith("没先读现有实现：3 次｜#1 事0（2）"), out[1])
        self.assertNotEqual(cli("done", "1", "-1")[0], 0)

    def test_deadline_crosses_midnight(self):
        ref = board.time.mktime((2026, 10, 24, 23, 50, 0, 0, 0, -1))
        self.assertEqual(board._deadline("00:10", ref), ref + 20 * 60)
        self.assertEqual(board._deadline("23:55", ref), ref + 5 * 60)
        self.assertIsNone(board._deadline("x", ref))

    def test_open_pr_hint_off_without_repo(self):
        self.assertIsNone(board.open_pr_hint())


class BoardEvents(unittest.TestCase):
    """任务板事件流（Issue #876）：每次真实变化追加一行，页面按 kind 飞光。"""

    def setUp(self):
        for f in Path(TMP).glob("board*"):
            f.unlink()
        os.environ["CC_PROJECT"] = "lead"
        os.environ["CC_BIN"] = NOBRIDGE
        board.set_prune_conf(on=False)

    def tearDown(self):
        os.environ.pop("CC_PROJECT", None)

    def events(self):
        p = Path(TMP) / board.EVENTS
        return [json.loads(l) for l in p.read_text().splitlines()] if p.exists() else []

    def test_add_update_pause_done_kinds(self):
        board.add("修登录页", "a.md", "进行中", "肥鱼（复审）", short_name="登录")
        board.update(1, "改派", who="G哥")
        board.update(1, "已交回：报告到了")
        board.update(1, "打回：少证据")
        board.pause(1, "等显卡")
        board.resume(1)
        board.done(1, 0)
        evs = self.events()
        self.assertEqual([e["kind"] for e in evs],
                         ["created", "assigned", "returned", "rejected", "paused", "done"])
        self.assertEqual((evs[0]["id"], evs[0]["from"], evs[0]["to"], evs[0]["title"]),
                         ("1", "lead", "肥鱼", "登录"))
        self.assertEqual(evs[1]["to"], "G哥")
        self.assertEqual(evs[3]["note"], "打回：少证据")
        self.assertEqual(evs[4]["note"], "等显卡")
        self.assertIsNotNone(datetime.fromisoformat(evs[0]["ts"]).tzinfo)

    def test_workspace_prefix_without_number(self):
        board.add("无数字工作区", "-", "进行中", "工作区gge", short_name="无数字")
        board.add("带数字工作区", "-", "进行中", "工作区1gge", short_name="带数字")
        self.assertEqual([e["to"] for e in self.events()], ["gge", "gge"])

    def test_returned_and_reject_entry_points(self):
        board.add("被验收的活", "-", "进行中", "肥鱼", short_name="验收")
        self.assertTrue(board.returned(1, "C酱"))
        self.assertTrue(board.reject(1, "缺复现证据"))
        evs = self.events()
        self.assertEqual([e["kind"] for e in evs], ["created", "returned", "rejected"])
        self.assertEqual(evs[-1]["note"], "缺复现证据")

    def test_handed_over_is_assigned_not_returned(self):
        # th 交活写的是「已交接」+「工作区N主角色」（contrib/lead/th hand_over）：
        # 这是光飞出去；不能因为状态含「已交」就记成 returned，否则接活的人永远不亮
        board.add("派出去的活", "-", "进行中", "待接手", short_name="派活")
        board.update(1, "已交接", who="工作区1gge")
        evs = self.events()
        self.assertEqual([e["kind"] for e in evs], ["created", "assigned"])
        self.assertEqual(evs[-1]["to"], "gge")

    def test_append_only_and_write_failure_isolated(self):
        board.add("A", "-", "进行中", "肥鱼", short_name="A")
        before = (Path(TMP) / board.EVENTS).read_text()
        old = board.EVENTS
        board.EVENTS = "no-such-dir/board-events.jsonl"
        err = io.StringIO()
        try:
            with contextlib.redirect_stderr(err):
                board.add("B", "-", "进行中", "G哥", short_name="B")
        finally:
            board.EVENTS = old
        self.assertEqual(len(board.items()), 2)  # 事件写不进去，板子照样加
        self.assertIn("事件没写进", err.getvalue())
        self.assertTrue((Path(TMP) / board.EVENTS).read_text().startswith(before))  # 只追加，旧行不动


class WriteAtomic(unittest.TestCase):
    """#257：落盘临时名唯一 + os.replace 对 Windows 瞬时错误有界重试。"""

    def setUp(self):
        for f in Path(TMP).glob("board*"):
            f.unlink()

    def test_write_retries_transient_replace_error(self):
        """#257：Windows 上目标文件被短暂占用时 os.replace 抛 WinError 5，落盘要重试而不是偶发失败。
        交接给的确定性用例：monkeypatch os.replace 让前两次对 board.jsonl 抛 PermissionError(5)、第三次成功。"""
        board.add("A", "-", "进行中", "肥鱼", short_name="A")
        target = Path(TMP) / "board.jsonl"
        real = os.replace
        calls = []

        def flaky(src, dst):
            if str(dst) == str(target):
                calls.append(1)
                if len(calls) <= 2:
                    e = PermissionError(13, "Access is denied")
                    e.winerror = 5  # 照 Windows 的 WinError 5（交接里的失败栈 os.replace -> [WinError 5]）
                    raise e
            return real(src, dst)

        board.os.replace = flaky
        try:
            board.add("B", "-", "进行中", "G哥", short_name="B")
        finally:
            board.os.replace = real
        self.assertEqual(len(calls), 3, "前两次失败后应重试到第三次成功")
        self.assertEqual([r["short"] for r in board._read()], ["A", "B"])  # 内容正确
        self.assertEqual([p.name for p in Path(TMP).glob("board.jsonl.*.tmp")], [])  # 临时文件清掉

    def test_write_uses_unique_temp_names(self):
        """#257 第 1 条：每次落盘用自己的临时名，不再所有进程共抢 board.jsonl.tmp（互相覆盖/删掉
        对方正要 rename 的文件）。这里抓 os.replace 的源文件名，两次写必须不同且都不是老名字。"""
        board.add("A", "-", "进行中", "肥鱼", short_name="A")
        target = Path(TMP) / "board.jsonl"
        real = os.replace
        srcs = []

        def capture(src, dst):
            if str(dst) == str(target):
                srcs.append(Path(src).name)
            return real(src, dst)

        board.os.replace = capture
        try:
            board.add("B", "-", "进行中", "G哥", short_name="B")
            board.update(1, "已交接", who="工作区1")
        finally:
            board.os.replace = real
        self.assertEqual(len(srcs), 2)
        self.assertNotEqual(srcs[0], srcs[1], "两次写的临时文件名不能相同")
        self.assertNotIn("board.jsonl.tmp", srcs, "不再用固定的 .tmp 名")
        self.assertTrue(all(x.startswith("board.jsonl.") and x.endswith(".tmp") for x in srcs), srcs)

    def test_write_does_not_retry_other_errors(self):
        """只有 Windows 上那两类可重试错误才重试；别的异常照常抛，不能拖 2 秒。"""
        board.add("A", "-", "进行中", "肥鱼", short_name="A")
        target = Path(TMP) / "board.jsonl"
        real = os.replace
        calls = []

        def broken(src, dst):
            if str(dst) == str(target):
                calls.append(1)
                raise OSError(95, "Operation not supported")  # 无 winerror 的普通 OSError
            return real(src, dst)

        board.os.replace = broken
        try:
            with self.assertRaises(OSError):
                board.add("B", "-", "进行中", "G哥", short_name="B")
        finally:
            board.os.replace = real
        self.assertEqual(len(calls), 1, "非瞬时错误不重试")
        self.assertEqual([p.name for p in Path(TMP).glob("board.jsonl.*.tmp")], [])  # 失败也要清临时文件
        self.assertEqual([r["short"] for r in board._read()], ["A"])  # 原文件一个字节没变

    def test_write_raises_after_budget_and_cleans_temp(self):
        """重试有界：一直 PermissionError 时最终抛出，且不留临时文件、原文件不变。"""
        board.add("A", "-", "进行中", "肥鱼", short_name="A")
        target = Path(TMP) / "board.jsonl"
        real = os.replace
        calls = []

        def always(src, dst):
            if str(dst) == str(target):
                calls.append(1)
                e = PermissionError(13, "Access is denied")
                e.winerror = 32  # WinError 32：文件被占用
                raise e
            return real(src, dst)

        board.os.replace = always
        try:
            with self.assertRaises(PermissionError):
                board.add("B", "-", "进行中", "G哥", short_name="B")
        finally:
            board.os.replace = real
        self.assertGreater(len(calls), 1, "应当重试多次才放弃")
        self.assertEqual([p.name for p in Path(TMP).glob("board.jsonl.*.tmp")], [])
        self.assertEqual([r["short"] for r in board._read()], ["A"])


class WaitNoneTest(unittest.TestCase):
    """#2219：「等外部：无。」不是在等。"""

    def test_user_and_release_none(self):
        self.assertFalse(board._status_awaits_release("等发布：无"))
        self.assertTrue(board._status_awaits_release("等发布：随 #133 上线"))
        self.assertEqual(board.wait_kind_of({"status": "等用户：无，已做完"}), "")
        self.assertEqual(board.wait_kind_of({"status": "等用户看片"}), "lead")
        self.assertEqual(board.wait_kind_of({"status": "等用户没回"}), "lead")


if __name__ == "__main__":
    unittest.main()
