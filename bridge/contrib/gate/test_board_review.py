"""Task #797: use the real board CLI with isolated state and no bridge calls."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

# #699 D：board done/pause/wait 先问桥改状态；「没有桥」只回 transition（known=false）
NOBRIDGE = os.path.join(tempfile.mkdtemp(), "nobridge")
with open(NOBRIDGE, "w") as _f:
    _f.write('#!/bin/sh\n[ "$2" = transition ] && { echo \'{"known":false}\'; exit 0; }\n'
             '[ "$2" = check ] && { echo \'{"allowed":true,"message":"current task verified"}\'; exit 0; }\nexit 1\n')
os.chmod(NOBRIDGE, 0o755)
os.environ["CC_BIN"] = NOBRIDGE

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))  # python3 -I drops the script dir (like test_board.py / test_board_prune.py)



def board_norm(s):
    """board._reason_norm 的同一写法（这个文件不 import board）：去掉标点和空白。"""
    import re
    return re.sub(r"[\W_]+", "", s or "")


class HandbackReview(unittest.TestCase):
    def test_report_after_worker_closed_still_requires_dispatcher(self):
        tmp = tempfile.mkdtemp()
        env = {**os.environ, "BOARD_DIR": tmp, "CC_BIN": NOBRIDGE, "CC_PROJECT": "worker", "CC_SESSION_KEY": "room:work"}
        path = Path(tmp) / "board.jsonl"
        path.write_text(json.dumps({"id": 46, "what": "verify", "chat": "room:chat", "ws": "room:work", "dispatcher": "dispatcher"}) + "\n")
        def cli(*args):
            p = subprocess.run([sys.executable, "-I", str(HERE / "board.py"), *args], env=env, text=True, capture_output=True, timeout=10)
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        # #1695：工作区里不能直接标完成，#46 在自己的工作区（room:work）里 done 会被拒；
        # 旧式 done-before-report 从工作区外、不在聊天频道里的会话（老 CLI/中转）走到，迟到交回仍要主角色验收；
        # 别的频道的会话改不了它（#836），所以这里不带 CC_SESSION_KEY。
        env.pop("CC_SESSION_KEY")
        cli("done", "46", "0")  # #699 D：收尾词不再结束一件活，done 只算执行完成
        env["CC_SESSION_KEY"] = "room:work"
        self.assertEqual(path.read_text(), "")
        cli("returned", "46", "worker")
        it = json.loads(path.read_text())
        self.assertEqual(it["reviewer"], "dispatcher")
        self.assertNotIn("done_at", it)
        self.assertEqual((Path(tmp) / "board-done.jsonl").read_text(), "")
        env.update(CC_PROJECT="dispatcher", CC_SESSION_KEY="room:chat")
        cli("done", "46", "0")
        cli("returned", "46", "worker")  # delayed duplicate cannot undo acceptance
        self.assertEqual(path.read_text(), "")
        self.assertTrue(json.loads((Path(tmp) / "board-done.jsonl").read_text())["review_accepted_at"])

    def test_lead_pass_closes_with_reject_rounds(self):
        # agentm #35 11-10: the lead passed the report (th ok) but the item stayed 「已交回待验收」;
        # the review nudge reopened it four hours later. `board accepted` is what the bridge runs on pass.
        tmp = tempfile.mkdtemp()
        env = {**os.environ, "BOARD_DIR": tmp, "CC_BIN": NOBRIDGE, "CC_PROJECT": "lead", "CC_SESSION_KEY": "room:chat"}
        path = Path(tmp) / "board.jsonl"
        path.write_text(json.dumps({"id": 35, "what": "review", "chat": "room:chat", "ws": "room:work", "dispatcher": "lead",
                                    "returned_at": "2026-11-10T03:21:00+00:00", "reject_reasons": ["head 变了"]}) + "\n")
        def cli(*args):
            p = subprocess.run([sys.executable, "-I", str(HERE / "board.py"), *args], env=env, text=True, capture_output=True, timeout=10)
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
            return p.stdout
        self.assertIn("已验收收口", cli("accepted", "35"))
        self.assertEqual(path.read_text(), "")
        rec = json.loads((Path(tmp) / "board-done.jsonl").read_text())
        self.assertTrue(rec["review_accepted_at"])
        self.assertEqual((rec["rework"], rec["rework_why"]), (1, "head 变了"))
        self.assertIn("不用再收", cli("accepted", "35"))  # already closed: no error

    def test_rework_cap_preserves_the_matching_earlier_reason(self):
        tmp = tempfile.mkdtemp()
        env = {**os.environ, "BOARD_DIR": tmp, "CC_BIN": NOBRIDGE, "CC_PROJECT": "lead", "CC_SESSION_KEY": "room:chat"}  # transition answers, every send fails
        path = Path(tmp) / "board.jsonl"
        path.write_text(json.dumps({"id": 35, "what": "review", "chat": "room:chat", "ws": "room:work", "project": "lead",
                                    "returned_at": "2026-11-10T03:21:00+00:00", "reject_reasons": ["第一次", "中间一轮另一个问题"]}) + "\n")
        p = subprocess.run([sys.executable, "-I", str(HERE / "board.py"), "reject", "35", "第一次"],
                           env=env, text=True, capture_output=True, timeout=10)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertTrue(json.loads(path.read_text())["rework_cap"])
        self.assertIn("此前退回：第一次", p.stdout)
        self.assertNotIn("中间一轮", p.stdout)

    def test_rework_cap_records_the_review_without_contacting_the_user(self):
        tmp = tempfile.mkdtemp()
        sent = Path(tmp) / "sent.txt"
        fake = Path(tmp) / "fakebridge"
        fake.write_text(f"#!/bin/sh\n[ \"$1\" = send ] || exit 0\nfor a; do last=\"$a\"; done\nprintf '%s' \"$last\" > {sent}\n")
        fake.chmod(0o755)
        notes = Path(tmp) / "handoff.md"
        notes.write_text("# 交接\n\n## 用户原话\n新歌秘封风格补满20秒\n\n## 验收标准\n补满 20 秒\n", encoding="utf-8")
        notes.with_suffix(".report.md").write_text("[report] #35 补满了二十秒，画框换了\n", encoding="utf-8")
        env = {**os.environ, "BOARD_DIR": tmp, "CC_BIN": str(fake), "CC_PROJECT": "lead", "CC_SESSION_KEY": "room:chat"}
        path = Path(tmp) / "board.jsonl"
        path.write_text(json.dumps({"id": 35, "what": "新歌秘封风格补满20秒", "chat": "room:chat", "ws": "room:work",
                                    "project": "lead", "returned_at": "2026-11-10T03:21:00+00:00", "where": str(notes),
                                    "reject_handed": board_norm("[report] #35 补满了二十秒，画框换了\n"),
                                    "reject_reasons": ["第一次：前景手是实拍 workspace head 变了"]}) + "\n")
        p = subprocess.run([sys.executable, "-I", str(HERE / "board.py"), "reject", "35", "第二次：画框平、字太小，见 report-35.md"],
                           env=env, text=True, capture_output=True, timeout=10)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertFalse(sent.exists())
        self.assertIn("主角色复核", notes.read_text())
        review = (Path(tmp) / "asks" / "35.md").read_text()
        self.assertIn("前景手是实拍", review)
        self.assertIn("画框平", review)
        self.assertIn("没有实质改动", review)

    def test_report_reject_rebind_and_accept(self):
        with tempfile.TemporaryDirectory() as tmp:
            env = {**os.environ, "BOARD_DIR": tmp, "CC_BIN": NOBRIDGE, "CC_PROJECT": "dispatcher"}
            env.pop("BOARD_PR_REPO", None)
            def cli(*args):
                p = subprocess.run([sys.executable, "-I", str(HERE / "board.py"), *args],
                                   env=env, text=True, capture_output=True, timeout=10)
                self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
            def item():
                return json.loads((Path(tmp) / "board.jsonl").read_text().strip())
            env["CC_SESSION_KEY"] = "room:chat"  # 在聊天频道里建：归属必填（#2010）
            cli("add", "交回验收", "notes.md", "执行中", "worker", "--short", "交回验收")
            env.pop("CC_SESSION_KEY")
            self.assertEqual(item()["dispatcher"], "dispatcher")
            data = item() | {"ws": "room:work", "chat": "room:chat", "sk": "room:work"}
            (Path(tmp) / "board.jsonl").write_text(json.dumps(data) + "\n")
            env["CC_PROJECT"] = "worker"
            cli("returned", "1", "worker")
            first = item()
            self.assertEqual(first["reviewer"], "dispatcher")
            self.assertNotIn("ws", first)
            self.assertEqual(first["ws_was"], "room:work")
            self.assertEqual(first["sk"], "room:chat")
            cli("returned", "1", "other")
            self.assertEqual(first["returned_at"], item()["returned_at"])
            cli("update", "1", "已交回待验收")
            self.assertEqual(item()["returned_at"], first["returned_at"])
            cli("reject", "1", "缺真实入口验证")
            self.assertNotIn("returned_at", item())
            self.assertIn("缺真实入口验证", item()["pause_why"])
            cli("returned", "1", "worker")
            self.assertNotEqual(first["returned_at"], item()["returned_at"])
            self.assertNotIn("paused", item())
            self.assertNotIn("review_rejected", item())
            cli("done", "1", "1", "补入口验证")
            self.assertEqual((Path(tmp) / "board.jsonl").read_text().strip(), "")
            self.assertEqual(json.loads((Path(tmp) / "board-done.jsonl").read_text())["rework"], 1)

class MergeClosure(unittest.TestCase):
    def test_bound_merged_pr_enters_review_once_and_never_accepts_itself(self):
        import board
        from unittest.mock import patch
        from subprocess import CompletedProcess
        tmp = Path(tempfile.mkdtemp())
        with patch.object(board, "DIR", tmp), patch.dict(os.environ, {"CC_PROJECT":"lead"}), patch.object(board.subprocess,"run",return_value=CompletedProcess([],0,'{"state":"MERGED","mergedAt":"2026-11-02T00:00:00Z","mergeCommit":{"oid":"abc"}}','')):
            board._write([{"id":72,"what":"test","chat":"room:main","dispatcher":"lead","bound":"2026-11-01T00:00:00Z"}])
            board.bind_pr(72,"https://github.com/example/project/pull/830",True)
            board.reconcile_merged_prs()
            first=board.items()[0]
            self.assertIn("待收口",first["status"])
            self.assertTrue(first["returned_at"])
            self.assertFalse((tmp / "board-done.jsonl").exists())
            board.reconcile_merged_prs()
            self.assertEqual(first,board.items()[0])
            board.reject(72,"missing acceptance")
            board.reconcile_merged_prs()
            self.assertNotIn("returned_at",board.items()[0])
            board.rebind(72,"room:new-work")
            self.assertNotIn("pr_merge",board.items()[0])
            item=board.items()[0]
            item["bound"]="new-generation"
            item.pop("paused",None)
            board._write([item])
            board.bind_pr(72,"https://github.com/example/project/pull/831",True)
            board.reconcile_merged_prs()
            self.assertEqual(board.items()[0]["pr_merge"]["url"],"https://github.com/example/project/pull/831")

    def test_open_closed_deploy_required_and_stale_pr_bindings_do_not_close(self):
        import board
        from unittest.mock import patch
        from subprocess import CompletedProcess
        for state,no_deploy,stale in [("OPEN",True,False),("CLOSED",True,False),("MERGED",False,False),("MERGED",True,True)]:
            with self.subTest(state=state,no_deploy=no_deploy,stale=stale):
                tmp=Path(tempfile.mkdtemp())
                with patch.object(board,"DIR",tmp),patch.dict(os.environ,{"CC_PROJECT":"lead"}),patch.object(board.subprocess,"run",return_value=CompletedProcess([],0,json.dumps({"state":state,"mergedAt":"2026-11-02T00:00:00Z"}),'')):
                    board._write([{"id":72,"chat":"room:main","dispatcher":"lead","bound":"old"}])
                    board.bind_pr(72,"https://github.com/example/project/pull/830",no_deploy)
                    if stale:
                        item=board.items()[0]; item["bound"]="new"; board._write([item])
                    board.reconcile_merged_prs()
                    self.assertNotIn("returned_at",board.items()[0])

class AwaitDeploy(unittest.TestCase):
    """#134 ③：要部署的 PR 合并后进「等发布」，部署含它之后转「待上线验收」。"""
    def test_merged_deploy_binding_waits_for_release_then_review(self):
        import board
        from unittest.mock import patch
        from subprocess import CompletedProcess
        tmp=Path(tempfile.mkdtemp())
        merged=CompletedProcess([],0,json.dumps({"state":"MERGED","mergedAt":"2026-11-04T09:00:00Z","mergeCommit":{"oid":"abc1234def"}}),'')
        with patch.object(board,"DIR",tmp),patch.dict(os.environ,{"CC_PROJECT":"lead"}):
            board._write([{"id":80,"chat":"room:main","dispatcher":"lead","bound":"g1","returned_at":"2026-11-04T08:00:00+00:00","reviewer":"fish"}])
            board.bind_pr(80,"https://github.com/example/project/pull/990",False)
            with patch.object(board.subprocess,"run",return_value=merged):
                board.reconcile_merged_prs()
            it=board.items()[0]
            self.assertEqual(it["await_deploy"]["commit"],"abc1234def")
            self.assertTrue(it["status"].startswith("等发布"))
            self.assertNotIn("returned_at",it)  # 合并前已审过；等发布不是待验收
            with patch.object(board,"_deploy_contains",return_value=False):
                self.assertEqual(board.mark_deployed("0123456"),[])
            with patch.object(board,"_deploy_contains",return_value=None):
                self.assertEqual(board.mark_deployed("0123456"),[])  # gh 查不到：先不动
            self.assertIn("await_deploy",board.items()[0])
            with patch.object(board,"_deploy_contains",return_value=True) as q:
                self.assertEqual(board.mark_deployed("fedcba9876"),[80])
                q.assert_called_once_with("example/project","abc1234def","fedcba9876")
            it=board.items()[0]
            self.assertNotIn("await_deploy",it)
            self.assertEqual(it["deployed"]["commit"],"fedcba9876")
            self.assertTrue(it["returned_at"])
            self.assertEqual(it["reviewer"],"lead")
            self.assertTrue(it["status"].startswith("待上线验收"))
            with patch.object(board,"_deploy_contains",return_value=True):
                self.assertEqual(board.mark_deployed("fedcba9876"),[])  # 只转一次

    def test_new_generation_drops_the_old_deploy_state(self):
        """换代次（rebind/bind_pr）和退回、恢复都不再等上一代次的部署（#985 复审 2.1/2.2）。"""
        import board
        from unittest.mock import patch
        tmp=Path(tempfile.mkdtemp())
        log=tmp/"bridge.log"
        fake=tmp/"bridge"
        fake.write_text(f'''#!/bin/sh
echo "$@" >> {log}
case "$1 $2" in
  "workspace check") echo '{{"allowed":true,"message":"current task verified"}}' ;;
  "workspace transition") echo '{{"known":false}}' ;;
  "workspace claim") echo ok ;;
  *) exit 1 ;;
esac
''')
        fake.chmod(0o700)
        with patch.object(board,"DIR",tmp),patch.dict(os.environ,{"CC_PROJECT":"lead","CC_BIN":str(fake)}):
            board._write([{"id":80,"chat":"room:main","dispatcher":"lead","bound":"g1","ws":"room:ws1",
                           "await_deploy":{"commit":"aaa1111","url":"u","merged_at":"m"},
                           "pr_binding":{"url":"u","repo":"example/project","number":990,"no_deploy":False,"bound":"g1"}}])
            board.rebind(80,"room:ws2")
            it=board.items()[0]
            self.assertNotIn("await_deploy",it)
            self.assertEqual(it["bound"] and it["ws"], "room:ws2")
            # 退回：重做后的构建不是原来已验收的那次部署
            it.update({"returned_at":"2026-11-04T08:00:00+00:00","deployed":{"commit":"fed","at":"t"}})
            board._write([it])
            board.reject(80,"缺入口验证")
            self.assertNotIn("deployed",board.items()[0])
            self.assertNotIn("await_deploy",board.items()[0])
            # 恢复：接着做，不是那次已验的部署
            it=board.items()[0] | {"await_deploy":{"commit":"bbb2222"}}
            board._write([it])
            board.resume(80)
            self.assertNotIn("await_deploy",board.items()[0])
            self.assertFalse(board.items()[0].get("paused"))
            self.assertEqual(board.items()[0]["ws"],"room:ws2")
            self.assertIn("workspace check --board 80 --action resume --json",log.read_text().splitlines())
            self.assertEqual(log.read_text().splitlines(),["workspace check --board 80 --action resume --json"])

    def test_bind_pr_to_another_pr_clears_deploy_state(self):
        import board
        from unittest.mock import patch
        tmp=Path(tempfile.mkdtemp())
        with patch.object(board,"DIR",tmp),patch.dict(os.environ,{"CC_PROJECT":"lead"}):
            board._write([{"id":80,"chat":"room:main","dispatcher":"lead","bound":"g1",
                           "await_deploy":{"commit":"aaa1111"}}])
            board.bind_pr(80,"https://github.com/example/project/pull/990",False)
            self.assertNotIn("await_deploy",board.items()[0])  # 第一次绑定就是新代次
            it=board.items()[0] | {"await_deploy":{"commit":"aaa1111"}}
            board._write([it])
            board.bind_pr(80,"https://github.com/example/project/pull/990",False)
            self.assertIn("await_deploy",board.items()[0])  # 同一个 PR 再写一次：代次没换，留着
            board.bind_pr(80,"https://github.com/example/project/pull/991",False)
            self.assertNotIn("await_deploy",board.items()[0])

    def test_mark_deployed_skips_paused_and_says_why(self):
        """暂停中的不静默写；关联不上的要说出来（#985 复审 2.3/2.4）。"""
        import board
        from unittest.mock import patch
        import io, contextlib
        tmp=Path(tempfile.mkdtemp())
        with patch.object(board,"DIR",tmp),patch.dict(os.environ,{"CC_PROJECT":"lead"}):
            board._write([
                {"id":80,"chat":"room:main","dispatcher":"lead","bound":"g1","paused":"11-04 18:00",
                 "pause_why":"验收退回：x","await_deploy":{"commit":"abc1234def"},
                 "pr_binding":{"url":"u","repo":"example/project","number":990,"no_deploy":False,"bound":"g1"}},
                {"id":81,"chat":"room:main","dispatcher":"lead","bound":"g1","await_deploy":{"commit":""}},
            ])
            err=io.StringIO()
            with patch.object(board,"_deploy_contains",return_value=True), contextlib.redirect_stderr(err):
                self.assertEqual(board.mark_deployed("fedcba98"),[])
            self.assertIn("80",err.getvalue())
            self.assertIn("暂停",err.getvalue())
            self.assertIn("81",err.getvalue())
            for it in board.items():
                self.assertIn("await_deploy",it)
                self.assertNotIn("deployed",it)

    def test_deploy_contains_reads_compare_status(self):
        import board
        from unittest.mock import patch
        from subprocess import CompletedProcess
        for status,want in [("ahead",True),("identical",True),("behind",False),("diverged",False),("unknown",None)]:
            with patch.object(board.subprocess,"run",return_value=CompletedProcess([],0,status+"\n",'')) as run:
                self.assertEqual(board._deploy_contains("o/r","aaa1111","bbb2222"),want)
                self.assertIn("repos/o/r/compare/aaa1111...bbb2222",run.call_args[0][0])
        with patch.object(board.subprocess,"run",return_value=CompletedProcess([],1,"","boom")):
            self.assertIsNone(board._deploy_contains("o/r","a","b"))

    def test_deployed_changes_requires_a_confirmed_new_merge(self):
        import board
        from unittest.mock import patch
        merge = "a" * 40
        for state, current, previous, expected in [
            ("MERGED", True, False, {"42": merge}), ("OPEN", True, False, {}),
            ("MERGED", False, False, {}), ("MERGED", True, True, {}),
            ("MERGED", None, False, {}), ("MERGED", True, None, {}),
        ]:
            record = json.dumps({"state": state, "mergeCommit": {"oid": merge}})
            with patch.object(board.subprocess, "run", return_value=subprocess.CompletedProcess([], 0, record)), \
                    patch.object(board, "_deploy_contains", side_effect=[current, previous]):
                self.assertEqual(board.deployed_changes("bbbbbbb", "ccccccc", ["42"]), expected)


class RelayGeneration(unittest.TestCase):
    def test_rejection_records_new_pause_identity_and_owner(self):
        import board
        from unittest.mock import patch
        tmp=Path(tempfile.mkdtemp())
        with patch.object(board,"DIR",tmp), patch.dict(os.environ,{"CC_PROJECT":"reviewer"}):
            board._write([{"id":72,"returned_at":"2026-11-02T00:00:00Z","paused_at":"old-pause","paused_by":"old-owner"}])
            board.reject(72,"missing evidence")
            item=board.items()[0]
            self.assertNotEqual(item["paused_at"],"old-pause")
            self.assertEqual(item["paused_by"],"reviewer")

    def test_late_relay_cannot_resume_paused_work(self):
        import board
        from unittest.mock import patch
        tmp = Path(tempfile.mkdtemp())
        with patch.object(board, "DIR", tmp):
            item = {"id":72, "chat":"room:main", "bound":"generation", "paused":"11-02 10:00"}
            board._write([item])
            self.assertFalse(board.returned(72, "lead", "2026-11-02T00:00:00Z", "generation", "late-receipt"))
            self.assertEqual(board.items(), [item])

    def test_trusted_return_is_atomic_and_rejected_receipt_does_not_reopen(self):
        import board
        from unittest.mock import patch
        tmp=Path(tempfile.mkdtemp())
        with patch.object(board,"DIR",tmp):
            board._write([{"id":72,"chat":"room:main","dispatcher":"lead","bound":"generation"}])
            self.assertTrue(board.returned(72,"lead","2026-11-02T00:00:00Z","generation","task:1:request"))
            board.reject(72,"must fix")
            self.assertTrue(board.returned(72,"lead","2026-11-02T00:00:00Z","generation","task:1:request"))
            self.assertNotIn("returned_at",board.items()[0])
            item=board.items()[0]; item["bound"]="next-generation"; board._write([item])
            self.assertFalse(board.returned(72,"lead","2026-11-02T00:00:00Z","generation","task:1:new-request"))
            self.assertEqual(item,board.items()[0])
            board._write([])
            self.assertFalse(board.returned(72,"lead","2026-11-02T00:00:00Z","generation","task:1:request"))

class MergeClosureCLI(unittest.TestCase):
    def test_real_cli_bind_merge_review_and_accept(self):
        tmp=Path(tempfile.mkdtemp())
        bin_dir=tmp/"bin"; bin_dir.mkdir()
        fake=bin_dir/"gh"
        fake.write_text('#!/bin/sh\nprintf \'%s\\n\' \'{"state":"MERGED","mergedAt":"2026-11-02T00:00:00Z"}\'\n')
        fake.chmod(0o700)
        env={"PATH":str(bin_dir)+os.pathsep+os.defpath,"HOME":str(tmp),"BOARD_DIR":str(tmp),"GATE_SETUP_DIR":str(tmp),"CC_BIN":NOBRIDGE,"CC_PROJECT":"lead","CC_SESSION_KEY":"room:main"}
        path=tmp/"board.jsonl"
        path.write_text(json.dumps({"id":72,"chat":"room:main","dispatcher":"lead","bound":"generation"})+'\n')
        def cli(*args):
            p=subprocess.run([sys.executable,"-I",str(HERE/"board.py"),*args],env=env,capture_output=True,text=True,timeout=10)
            self.assertEqual(p.returncode,0,p.stdout+p.stderr)
        cli("pr","72","https://github.com/example/project/pull/830","no-deploy")
        cli("merged")
        self.assertIn("待收口",json.loads(path.read_text())["status"])
        cli("done","72","0")
        self.assertEqual(path.read_text(),"")
        self.assertTrue(json.loads((tmp/"board-done.jsonl").read_text())["review_accepted_at"])


class ReviewTier(unittest.TestCase):
    """User 2026-11-04「简单的交给便宜模型」: unmarked = simple, a reviewer escalates with board tier."""

    def test_tier_marks_item(self):
        with tempfile.TemporaryDirectory() as tmp:
            env = {**os.environ, "BOARD_DIR": tmp, "CC_BIN": NOBRIDGE, "CC_PROJECT": "dispatcher"}
            path = Path(tmp) / "board.jsonl"
            path.write_text(json.dumps({"id": 7, "what": "verify", "chat": "room:chat"}) + "\n")
            def cli(*args):
                return subprocess.run([sys.executable, "-I", str(HERE / "board.py"), *args], env=env, text=True, capture_output=True, timeout=10)
            self.assertEqual(cli("tier", "7", "complex").returncode, 0)
            self.assertEqual(json.loads(path.read_text())["review_tier"], "complex")
            self.assertEqual(cli("tier", "#7", "简单").returncode, 0)
            self.assertEqual(json.loads(path.read_text())["review_tier"], "simple")
            self.assertNotEqual(cli("tier", "8", "complex").returncode, 0)  # missing item
            self.assertNotEqual(cli("tier", "7", "hard").returncode, 0)  # unknown tier: usage


class GoalClosure(unittest.TestCase):
    def setUp(self):
        import board
        from unittest.mock import patch
        self.board = board
        self.root = Path(tempfile.mkdtemp())
        self.proof = self.root / 'closures' / '47.json'
        self.proof.parent.mkdir()
        for change in (patch.object(board, 'DIR', self.root), patch.object(board, '_park_done'),
                       patch.object(board, 'task_state'), patch.object(board, 'open_pr_hint', return_value=''),
                       patch.dict(os.environ, {'CC_PROJECT': 'lead', 'CC_SESSION_KEY': 'room:main'})):
            change.start()
            self.addCleanup(change.stop)
        self.item = dict(id=47, what='日历', chat='room:main', dispatcher='lead', bound='current',
                         closure_original='需要实际可用', goal_version=2, returned_at='2025-01-01T00:00:00Z')
        self.receipt = dict(board=47, version=2, bound='current', deps=None, result='final', posted=True,
                            original='需要实际可用', required=['实际可用'],
                            worker='worker', reviewer='judge', report='已交付', coverage='原要求逐项核实',
                            stages={'实际可用': '真实入口已验证'}, remaining='')

    def refuse(self, **fields):
        self.board._write([{**self.item, **fields}])
        before = (self.root / 'board.jsonl').read_bytes()
        for command in (['done', '47', '0'], ['accepted', '47']):
            with self.assertRaises(SystemExit):
                self.board.main(command)
            self.board.task_state.assert_not_called()
            self.board._park_done.assert_not_called()
            self.assertEqual((self.root / 'board.jsonl').read_bytes(), before)
            self.assertFalse((self.root / 'board-events.jsonl').exists())

    def test_invalid_final_never_transitions_or_closes(self):
        self.refuse()
        self.proof.write_text('{')
        self.refuse()
        for field, value in [('board', 1), ('version', 1), ('bound', 'old'), ('deps', [1]), ('result', 'stage'),
                             ('posted', False), ('reviewer', ' WORKER '), ('worker', ''), ('report', ' '),
                             ('original', '只需开发'), ('changes', ['改口']), ('required', ['上线', '实际可用']),
                             ('coverage', ''), ('stages', {}), ('stages', {'上线': ''}), ('remaining', '仅隔离版通过')]:
            with self.subTest(field=field):
                self.proof.write_text(json.dumps({**self.receipt, field: value}))
                self.refuse()
        self.assertFalse((self.root / 'board-done.jsonl').exists())

    def test_split_step_requires_return_and_own_group(self):
        group = dict(id=48, goal=True, whole_task=True, goal_steps=[47], chat='room:main')
        step = dict(self.item, step_goal=48, bound='2024-12-31T00:00:00Z')
        proof = dict(self.receipt, bound=step['bound'], step_goal=48)
        self.proof.write_text(json.dumps(proof))
        for change in [dict(ws='room:worker'), dict(returned_at=''), dict(step_goal=49), dict(returned_at='2024-01-01T00:00:00Z')]:
            with self.subTest(change=change), self.assertRaises(SystemExit):
                self.board._check_closure_locked({**step, **change}, [group, step])
        with self.assertRaises(SystemExit):
            self.board._check_closure_locked(step, [dict(group, paused='now'), step])
        self.board._check_closure_locked(step, [group, step])

    def test_final_must_respect_wait_and_stop(self):
        self.proof.write_text(json.dumps(self.receipt))
        for field in ('paused', 'halted', 'user_paused', 'backlog', 'release_hold', 'await_deploy', 'wait_event', 'ask'):
            with self.subTest(field=field):
                self.refuse(**{field: True})

    def test_only_a_provably_older_wait_expires_on_rebind(self):
        self.item.update(bound='2026-01-03T00:00:01Z', wait_until=1900000000)
        self.proof.write_text(json.dumps(dict(self.receipt, bound=self.item['bound'])))
        for stamp in ('', 'unknown', self.item['bound'], '2026-01-03T00:00:02Z'):
            self.refuse(paused_at=stamp)
        self.item['paused_at'] = '2026-01-03T00:00:00Z'
        self.refuse(user_paused=True)
        self.board._write([self.item])
        self.board.rebind(47, 'room:new')
        self.assertNotIn('wait_until', self.board.items()[0])
        self.board._write([self.item])
        self.board.main(['accepted', '47'])
        self.assertEqual(self.board.items(), [])

    def test_parent_requires_completed_non_pruned_dependency(self):
        self.item = dict(id=47, what='总目标', goal=True, chat='room:main', depends_on=[9])
        self.proof.write_text(json.dumps(dict(self.receipt, original='总目标', bound='', version=0, deps=[9])))
        self.refuse()
        self.board._write([dict(id=9, auto_pruned='闲置')], 'board-done.jsonl')
        self.refuse()
        self.board._write([dict(id=9, done_at='01-01 00:00')], 'board-done.jsonl')
        self.board.main(['done', '47', '0'])
        self.assertEqual(self.board.items(), [])
        self.board.task_state.assert_called_once()

    def test_local_only_final_does_not_require_deployment(self):
        self.board._write([dict(self.item, closure_original='只要本地样品', depends_on=[])])
        self.proof.write_text(json.dumps(dict(self.receipt, original='只要本地样品', required=['样品'], stages={'样品': '本地可打开'})))
        self.board.main(['accepted', '47'])
        self.board.task_state.assert_called_once_with(47, 'closed', 'accepted')
        self.assertEqual(self.board.items(), [])
        self.assertEqual(self.board.done_records()[0]['closure_original'], '只要本地样品')

    def test_whole_needs_original_chat_delivery_and_all_acceptances(self):
        self.item.update(goal=True, whole_task=True, depends_on=[8, 9], goal_steps=[8, 9])
        proof = dict(self.receipt, deps=[8, 9], whole_receipt='message-1', whole_chat='room:main')
        children = [dict(id=sid, chat='room:main', done_at='01-01 00:00', review_accepted_at='2026-01-01T00:00:00Z')
                    for sid in (8, 9)]
        self.board._write(children, 'board-done.jsonl')
        for update in (dict(whole_receipt=' '), dict(whole_chat='room:other'), dict(version=1)):
            self.proof.write_text(json.dumps({**proof, **update}))
            self.refuse()
        self.proof.write_text(json.dumps(proof))
        self.refuse(goal_steps=[8, 9, 10])
        self.board._write([children[0], dict(children[1], review_accepted_at='')], 'board-done.jsonl')
        self.refuse()
        self.board._write(children, 'board-done.jsonl')
        self.board.main(['done', '47', '0'])
        self.assertEqual(self.board.items(), [])

    def test_done_from_qq_group_session_records_acceptance(self):
        os.environ['CC_SESSION_KEY'] = 'qq:111:456'
        first = self.board.add('起草', '-', '进行中', 'lead', whole_key='event')
        self.board.done(first)
        self.assertTrue(self.board.item_by_id(first)['review_accepted_at'])
        follow = self.board.add('排版', '-', '排队', 'lead', whole_key='event', whole_original='交付报告',
                                depends_on=[first], queued_step={'step_digest': 'digest'})
        self.assertTrue(self.board.item_by_id(follow)['step_pending'])

        other = self.board.add('检查', '-', '进行中', 'lead')
        os.environ['CC_SESSION_KEY'] = 'qq:222:456'
        self.board.done(other, cross_channel_why='跨群收口')
        rec = self.board.item_by_id(other)
        self.assertNotIn('review_accepted_at', rec)
        self.assertEqual(rec['cross_channel_from'], 'qq:222:456')

    def test_whole_parallel_dispatch_and_rollback(self):
        from concurrent.futures import ThreadPoolExecutor
        def dispatch(index):
            return self.board.add(str(index), '-', '排队', '待接手', chat='room:main',
                                  whole_key='same-event', whole_original='交付完整功能')
        with ThreadPoolExecutor(max_workers=5) as pool:
            children = sorted(pool.map(dispatch, range(5)))
        parent, = [row for row in self.board.items() if row.get('whole_task')]
        self.assertEqual(parent['depends_on'], children)
        self.board.unadd(children[1])
        after = self.board.item_by_id(parent['id'])
        self.assertEqual(after['goal_steps'], children[:1] + children[2:])
        self.assertGreater(after['goal_version'], parent['goal_version'])
        for sid in children[2:]:
            self.board.unadd(sid)
        self.assertEqual([row['id'] for row in self.board.items()], children[:1])

    def test_old_explicit_goal_keeps_single_current_step(self):
        self.board._write([dict(id=47, goal=True, what='旧目标', chat='room:main', goal_steps=[8], depends_on=[8]),
                           dict(id=8), dict(id=9)])
        self.board.goal_step(47, 9)
        self.assertEqual(self.board.item_by_id(47)['depends_on'], [9])
        self.assertNotIn('whole_task', self.board.item_by_id(47))

    def test_manual_dependency_chain_is_not_a_dispatch_group(self):
        self.board._write([dict(id=8), dict(id=9)])
        goal = self.board.add('长期推进', '-', '在做', 'lead', chat='room:main', goal=True)
        self.board.set_depends(goal, [8])
        self.board.set_depends(goal, [9])
        item = self.board.item_by_id(goal)
        self.assertEqual(item['goal_steps'], [8, 9])
        self.assertEqual(item['depends_on'], [9])
        self.assertFalse(item.get('whole_task'))


class AutoCloseSimple(unittest.TestCase):
    """用户 2026-11-04 23:2x「小活交回时，只要检查都过了就自动收口，大活才需要人看」。"""
    def _run(self, tier, rollup, no_deploy=True, **fields):
        import board
        from unittest.mock import patch
        from subprocess import CompletedProcess
        tmp = Path(tempfile.mkdtemp())
        pr = {"state": "MERGED", "mergedAt": "2026-11-04T15:00:00Z", "mergeCommit": {"oid": "abc"}, "statusCheckRollup": rollup}
        with patch.object(board, "DIR", tmp), patch.dict(os.environ, {"CC_PROJECT": "lead"}), \
                patch.object(board.subprocess, "run", return_value=CompletedProcess([], 0, json.dumps(pr), '')), \
                patch.object(board, "_park_done", lambda hit: None):
            it = {"id": 90, "what": "t", "chat": "room:main", "dispatcher": "lead", "bound": "g1"}
            it.update(fields)
            if tier:
                it["review_tier"] = tier
            board._write([it])
            board.bind_pr(90, "https://github.com/example/project/pull/900", no_deploy)
            board.reconcile_merged_prs()
            done = (tmp / "board-done.jsonl")
            return board.items(), (done.read_text() if done.exists() else "")

    def test_simple_green_closes(self):
        items, done = self._run(None, [{"conclusion": "SUCCESS"}, {"conclusion": "SKIPPED"}])
        self.assertEqual(items, [])
        self.assertEqual(json.loads(done)["rework"], 0)

    def test_protected_green_stays_open(self):
        items, done = self._run(None, [{'conclusion': 'SUCCESS'}], closure_original='实际可用')
        self.assertEqual(len(items), 1)
        self.assertEqual(done, '')

    def test_simple_red_or_pending_or_empty_waits(self):
        for rollup in ([{"conclusion": "FAILURE"}], [{"state": "PENDING"}], [], None):
            with self.subTest(rollup=rollup):
                items, done = self._run(None, rollup)
                self.assertEqual(len(items), 1)
                self.assertIn("待收口", items[0]["status"])
                self.assertEqual(done, "")

    def test_complex_green_waits_for_human(self):
        items, done = self._run("complex", [{"conclusion": "SUCCESS"}])
        self.assertEqual(len(items), 1)
        self.assertEqual(done, "")

    def test_deploy_binding_waits_for_the_release_even_when_simple_and_green(self):
        """要部署的活合并后先等发布，不因小活检查全绿就收口（部署后转待上线验收再自动收口）。"""
        items, done = self._run(None, [{"conclusion": "SUCCESS"}], no_deploy=False)
        self.assertEqual(done, "")
        self.assertEqual(len(items), 1)
        self.assertIn("等发布", items[0]["status"])
        self.assertEqual(items[0]["await_deploy"]["commit"], "abc")


if __name__ == "__main__":
    unittest.main(verbosity=2)

