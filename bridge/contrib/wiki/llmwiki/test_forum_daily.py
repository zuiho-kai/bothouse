"""forum_daily.py / forum_llm.py / forum_vote.py：全用假模型、假论坛、临时 wiki 仓库，不碰线上。
Run: python3 -I bridge/contrib/wiki/llmwiki/test_forum_daily.py
"""
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
_tmp = tempfile.TemporaryDirectory()
T = Path(_tmp.name)
os.environ["FORUM_WIKI"] = str(T / "wiki")
os.environ["FORUM_DAILY_STATE"] = str(T / "state")
os.environ["FORUM_DAILY_LOG"] = str(T / "logs" / "forum-daily.log")
os.environ["FORUM_DIR"] = str(T / "forum")
TEST_ROLES = {
    "roles": ["alpha", "beta", "gamma", "delta"],
    "display": {"alpha": "Alpha", "beta": "Beta", "gamma": "Gamma", "delta": "Delta"},
    "lens": {
        "alpha": "关注边界与契约",
        "beta": "关注流程与排查",
        "gamma": "关注接口与稳定",
        "delta": "关注体验与简洁",
    },
}
(T / "forum").mkdir()
(T / "forum" / "accounts.json").write_text(json.dumps({r: {"email": "x", "password": "y"} for r in TEST_ROLES["roles"]}))
(T / "forum" / "roles.json").write_text(json.dumps(TEST_ROLES, ensure_ascii=False))
import forum_daily as fd  # noqa: E402
import forum_llm  # noqa: E402
import forum_vote as fv  # noqa: E402


def sh(*a):
    subprocess.run(["git", "-C", str(T / "wiki"), "-c", "user.name=t", "-c", "user.email=t@t", *a], check=True, capture_output=True)


EV1 = "- 2026-12-07 #2601 发版用 `bh-deploy` 流水线，端口 18089 改成 8000，用户说「改一下端口」\n  续行：详见 PR #2602"
EV2 = "- 2026-12-07 #2603 `safe-restart` 认桌面版桥占锁，不再把重启打成空，Codex 复核通过 2026-12-07"
POST = ("===TITLE===\n#2601 发版用 bh-deploy 为什么端口改成 8000？\n===BODY===\n2026-12-07 我想问 #2601 的端口，「改一下端口」\n"
        "===MAIN DATE=2026-12-07===\n先说结论：`bh-deploy` 流水线端口从 18089 改成 8000，见 PR #2602。" + "详情。" * 80 + "\n")


class FakeLlm:
    def __init__(self, errors_first=0, fail=False):
        self.errors_first, self.fail, self.json_calls, self.text_calls = errors_first, fail, 0, 0
        self.stats = dict(free=0, relay=0)

    def ask_text(self, prompt, label="", parse=None, system=""):
        if self.fail:
            raise RuntimeError("模型全断")
        self.text_calls += 1
        return parse(POST)

    def ask_json(self, prompt, label="", check=None):
        self.json_calls += 1
        if self.json_calls <= self.errors_first:
            return {"errors": [{"type": "冲突", "post": "8000", "src": "18089"}]}
        return {"errors": []}

    def tokens(self):
        return 0

    def cost(self):
        return 0.0


class FakeForum:
    def __init__(self, fail_answers=0):
        self.asked, self.answered, self.fail_answers = [], [], fail_answers

    def ask(self, role, title, body, domain="misc"):
        self.asked.append((role, title, domain))
        return 1000 + len(self.asked)

    def answer(self, role, qid, body):
        if self.fail_answers:
            self.fail_answers -= 1
            raise RuntimeError("HTTP 500")
        self.answered.append((role, qid))

    def ensure_tags(self, domains):
        self.tags = domains


class Base(unittest.TestCase):
    def setUp(self):
        import shutil
        for d in ("wiki", "state", "logs"):
            shutil.rmtree(T / d, ignore_errors=True)
        (T / "wiki" / "infra").mkdir(parents=True)
        (T / "wiki" / "infra" / "a.md").write_text("# A\n- 老条目 `old-thing` 2026-11-01 #1001 很早以前写的内容在此\n")
        sh("init", "-q")
        sh("add", "-A")
        sh("commit", "-q", "-m", "base")
        self.base = subprocess.run(["git", "-C", str(T / "wiki"), "rev-parse", "HEAD"], capture_output=True, text=True).stdout.strip()
        os.makedirs(T / "state")
        json.dump({"last_commit": self.base}, open(T / "state" / "state.json", "w"))

    def add_events(self, *evs):
        p = T / "wiki" / "infra" / "a.md"
        p.write_text(p.read_text() + "\n".join(evs) + "\n")
        sh("add", "-A")
        sh("commit", "-q", "-m", "more")


class EventTest(Base):
    def test_norm_ignores_comment_old_mark_and_space(self):
        a = fd.fp("- 事情  `x-y` 在 #1234 <!-- 帖 t1·2楼 -->")
        b = fd.fp("- 【旧】事情 `x-y` 在   #1234")
        self.assertEqual(a, b)

    def test_events_split_continuation(self):
        ev = fd.events("# T\n- a1\n  cont\n- b1\n\n- c1")
        self.assertEqual([(a, b) for a, b, _ in ev], [(2, 3), (4, 4), (6, 6)])

    def test_incremental_only_new_events(self):
        self.add_events(EV1, EV2)
        cands, stat = fd.candidates(fd.load_state(), {})
        self.assertEqual({c["text"].split()[2] for c in cands}, {"#2601", "#2603"})
        self.assertEqual(stat["old"], 1)  # 老条目在基线里，不发

    def test_covered_by_live_post_skipped_and_task_dedupe(self):
        self.add_events(EV1, EV2)
        inv = {k: {1} for k in fd.keys(EV1)}
        cands, _ = fd.candidates(fd.load_state(), inv)
        self.assertEqual(len(cands), 1)  # EV1 被已有帖盖住
        inv2 = {"__t:#2603": {7}}
        cands2, _ = fd.candidates(fd.load_state(), inv2)
        self.assertEqual({c["text"].split()[2] for c in cands2}, {"#2601"})  # #2603 标题已有帖

    def test_weak_event_skipped(self):
        self.add_events("- 太短", "- 【旧】标了旧的条目 `abc-def` 2026-12-07 #2999 内容内容内容内容内容内容内容内容")
        cands, stat = fd.candidates(fd.load_state(), {})
        self.assertEqual(cands, [])
        self.assertEqual(stat["weak"], 2)


class RefusalTest(unittest.TestCase):
    def test_refusal_rules(self):
        self.assertEqual(fd.refusal("来源无法回答", ["x" * 400]), "标题是拒答句式")
        self.assertEqual(fd.refusal("正常的标题问题吗？", []), "回答为空")
        self.assertEqual(fd.refusal("正常的标题问题吗？", ["先说结论：来源无此记录"]), "主回答是拒答句式")
        self.assertIsNone(fd.refusal("正常的标题问题吗？", ["先说结论：用 `x` 跑。" * 40]))
        self.assertIsNone(fd.refusal("Jiuwen 装不上怎么办？", ["先说结论：" + "步骤" * 200]))  # 正常问题标题不拦


class ProcessTest(Base):
    def setUp(self):
        super().setUp()
        self.add_events(EV1)
        self.e = fd.candidates(fd.load_state(), {})[0][0]

    def test_post_flow(self):
        forum = FakeForum()
        self.assertEqual(fd.process(self.e, FakeLlm(), forum), "posted")
        self.assertEqual(len(forum.asked), 1)
        self.assertEqual(forum.asked[0][2], "infra")
        self.assertEqual(len(forum.answered), 1)
        self.assertEqual(fd.process(self.e, FakeLlm(), forum), "posted")  # 重跑不重发
        self.assertEqual(len(forum.asked), 1)

    def test_rewrite_with_errors_then_ok(self):
        llm = FakeLlm(errors_first=1)
        self.assertEqual(fd.process(self.e, llm, FakeForum()), "posted")
        self.assertEqual(llm.text_calls, 2)

    def test_unverified_after_three_tries_not_posted(self):
        llm, forum = FakeLlm(errors_first=9), FakeForum()
        self.assertEqual(fd.process(self.e, llm, forum), "blocked")
        self.assertEqual(forum.asked, [])
        self.assertIn("3 次重写", (T / "state" / "pending.tsv").read_text())

    def test_refusal_blocked(self):
        class Refuse(FakeLlm):
            def ask_text(s, prompt, label="", parse=None, system=""):
                return parse("===TITLE===\n来源无法回答\n===BODY===\nb\n===MAIN DATE=2026-12-07===\n先说结论：来源无此记录\n")
        forum = FakeForum()
        self.assertEqual(fd.process(self.e, Refuse(), forum), "blocked")
        self.assertEqual(forum.asked, [])

    def test_llm_down_counts_failure_then_holds_after_three(self):
        for n in range(3):
            self.assertEqual(fd.process(self.e, FakeLlm(fail=True), FakeForum()), "failed")
        self.assertIn("连续 3 晚失败", (T / "state" / "pending.tsv").read_text())

    def test_resume_answers_after_forum_error(self):
        forum = FakeForum(fail_answers=1)
        self.assertEqual(fd.process(self.e, FakeLlm(), forum), "failed")
        self.assertEqual(len(forum.asked), 1)
        llm2 = FakeLlm()
        self.assertEqual(fd.process(self.e, llm2, forum), "posted")
        self.assertEqual(len(forum.asked), 1)  # 问题不重发
        self.assertEqual(llm2.text_calls, 0)  # 帖不重写
        self.assertEqual(len(forum.answered), 1)


class RunTest(Base):
    def test_cap_resume_and_log(self):
        self.add_events(*[f"- 2026-12-0{i} #26{i}0 事件 `tool-{i}` 内容内容内容内容内容内容内容内容内容 数据{i}" for i in range(1, 6)])
        forum, llm = FakeForum(), FakeLlm()
        fd.CAP = 3
        r = fd.run(llm=llm, forum=forum, inv={})
        self.assertEqual(r["posted"], 3)
        self.assertNotIn("last_commit", {k for k, v in fd.load_state().items() if v == fd.git("rev-parse", "HEAD").strip()})  # 没取完，基线不推
        r2 = fd.run(llm=llm, forum=forum, inv={})
        self.assertEqual(r2["posted"], 2)  # 第二晚接着做剩下的
        self.assertEqual(fd.load_state()["last_commit"], fd.git("rev-parse", "HEAD").strip())  # 取完才推基线
        self.assertEqual(len(forum.asked), 5)
        line = (T / "logs" / "forum-daily.log").read_text().splitlines()[0]
        self.assertIn("进库3", line)
        self.assertIn("花费≈$", line)

    def test_dry_and_no_post_write_nothing(self):
        self.add_events(EV1)
        fd.CAP = 150
        fd.run(dry=True, inv={})
        self.assertFalse(os.path.exists(T / "logs" / "forum-daily.log"))
        forum = FakeForum()
        self.assertEqual(fd.run(post=False, llm=FakeLlm(), forum=forum, inv={})["unposted"], 1)
        self.assertEqual(forum.asked, [])
        self.assertEqual(fd.candidates(fd.load_state(), {})[0][0]["eid"], fd.candidates(fd.load_state(), {})[0][0]["eid"])  # 没进 seen，下次还在


class LlmTest(unittest.TestCase):
    def make(self, free_err, relay=None):
        slept = []
        llm = forum_llm.Llm(sleep=slept.append, relay=relay or (lambda m: "relay 回复"), use_free=True)

        def bad(m):
            raise free_err
        llm.free = {True: bad, False: bad}
        return llm, slept

    def test_default_never_touches_free_pool(self):
        slept, calls = [], []
        def relay(m):
            calls.append(1)
            if len(calls) < 3:
                raise RuntimeError("断")
            return "好"
        llm = forum_llm.Llm(sleep=slept.append, relay=relay)
        def free(m):
            raise AssertionError("默认不该碰免费池")
        llm.free = {True: free, False: free}
        self.assertEqual(llm.sender(False)([{"role": "user", "content": "x"}]), "好")
        self.assertEqual((slept, llm.stats["relay"], llm.stats["free"]), ([30, 90], 1, 0))

    def test_backoff_then_relay(self):
        llm, slept = self.make(OSError("断连"))
        out = llm.sender(False)([{"role": "user", "content": "你好" * 10}])
        self.assertEqual(out, "relay 回复")
        self.assertEqual(slept, [30, 90, 270])
        self.assertEqual(llm.stats["relay"], 1)
        self.assertGreater(llm.cost(), 0)

    def test_free_recovers_costs_nothing(self):
        llm, slept = self.make(OSError("x"))
        calls = []
        llm.free = {True: lambda m: calls.append(1) or ("坏" if len(calls) < 2 else "好"), False: None}
        self.assertEqual(llm.sender(True)([{"role": "user", "content": "q"}]), "坏")
        self.assertEqual(llm.cost(), 0.0)

    def test_both_down_raises(self):
        def relay(m):
            raise RuntimeError("relay 断")
        llm, _ = self.make(OSError("x"), relay)
        with self.assertRaisesRegex(RuntimeError, "都不通"):
            llm.sender(False)([{"role": "user", "content": "q"}])
        self.assertEqual(llm.stats["fail"], 1)


class FakePost:
    """假论坛接口：2 个问题，各 1 个回答；alpha 已对 a1 投过赞。"""
    def __init__(self):
        self.votes = []

    def tok(self, role):
        return role

    def call(self, method, path, body=None, token=None, params=""):
        if path.endswith("/question/page"):
            return {"list": [{"id": "q2"}, {"id": "q1"}], "count": 2}
        if path.endswith("/question/info"):
            return {"title": "标题", "content": "正文", "user_info": {"display_name": "Delta"}, "vote_status": ""}
        if path.endswith("/answer/page"):
            qid = params.split("question_id=")[1].split("&")[0]
            return {"list": [{"id": "a" + qid[-1], "content": "回答", "user_info": {"display_name": "Beta"},
                              "vote_status": "vote_up" if (token == "alpha" and qid == "q1") else ""}]}
        if "/vote/" in path:
            self.votes.append((token, path.rsplit("/", 1)[1], body["object_id"]))
            return {}


class VoteTest(unittest.TestCase):
    def test_vote_flow_cap_and_no_rules_fallback(self):
        log = str(T / "vote_log.jsonl")
        open(log, "w").close()

        class L:
            def __init__(s):
                s.n = 0

            def ask_json(s, prompt, label="", check=None):
                s.n += 1
                return {"甲": True, "乙": True, "reason": "好"}
        fp, llm = FakePost(), L()
        r = fv.run(fp, llm, cap=1000, done=set(), vote_log=log)
        # 4 角色 × (2 问题 + 2 回答)，扣自己的帖和 alpha 已投的 a1
        self.assertEqual(r["failed"], 0)
        self.assertEqual(r["up"], len(fp.votes))
        self.assertNotIn(("alpha", "up", "a1"), fp.votes)
        r2 = fv.run(FakePost(), llm, cap=3, done=set(), vote_log=str(T / "v2.jsonl"))
        self.assertEqual(r2["jobs"], 3)  # 每晚上限

        class Down:
            def ask_json(s, prompt, label="", check=None):
                raise RuntimeError("模型全断")
        fp3 = FakePost()
        r3 = fv.run(fp3, Down(), cap=1000, done=set(), vote_log=str(T / "v3.jsonl"))
        self.assertEqual(fp3.votes, [])  # 模型不通不退回规则乱投
        self.assertEqual(r3["failed"], r3["jobs"])

    def test_load_roles_empty_by_default(self):
        empty_dir = T / "empty-forum"
        empty_dir.mkdir(exist_ok=True)
        old_json = os.environ.pop("FORUM_ROLES_JSON", None)
        old_csv = os.environ.pop("FORUM_ROLES", None)
        try:
            self.assertEqual(fv.load_roles(str(empty_dir)), ([], {}, {}))
        finally:
            if old_json is not None:
                os.environ["FORUM_ROLES_JSON"] = old_json
            if old_csv is not None:
                os.environ["FORUM_ROLES"] = old_csv

    def test_ledger_skips_ds_judged_none(self):
        log = T / "led.jsonl"
        log.write_text(json.dumps({"role": "beta", "kind": "answer", "id": "a1", "judge": "ds", "dry": False}) + "\n"
                       + json.dumps({"role": "alpha", "kind": "answer", "id": "a2", "judge": "rules", "dry": False}) + "\n")
        self.assertEqual(fv.ledger(str(log)), {"beta|answer|a1"})


if __name__ == "__main__":
    unittest.main()
