"""#2326: the night's wiki writes survive a bad model answer, someone's staged edit, old lint errors and a missed
night; failures say their real reason, and the same failure is reported once."""
import json
import sqlite3
import sys
import time
import unittest
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))

import test_block_contract as T
from test_block_contract import I

NEW_LINT_ERRORS = I.new_lint_errors  # the real one; the fixture patches it out
FACTS = {"type": "object", "properties": {"facts": {"type": "array", "items": {
    "type": "object", "properties": {"fact": {"type": "string"}, "session": {"type": "string"}}}}}}


class NightRobust(T.BlockContract):
    def setUp(self):
        super().setUp()
        p = patch.object(I, "PROPOSE_DIR", self.root / "propose")
        p.start()
        self.addCleanup(p.stop)

    def test_deliver_lands_over_someone_elses_staged_edit(self):
        other = self.repo / "misc/other.md"
        other.write_text(T.PAGE + "- staged by hand, not committed\n", encoding="utf-8")
        self.git("add", "misc/other.md")  # 12-04 03:25: a staged file the commit never touches refused every pick
        before = self.git("rev-parse", "HEAD")
        with patch.object(I, "runner", return_value=self.move_model):
            self.assertEqual(I.model_pass("staged fixture", "move", engine="fake"), "changed")
        self.assertNotEqual(self.git("rev-parse", "HEAD"), before)
        self.assertEqual(self.git("diff", "--cached", "--name-only"), "misc/other.md")  # still staged, untouched
        self.assertIn("staged by hand", other.read_text(encoding="utf-8"))
        self.assertEqual(self.git("stash", "list"), "")

    def test_bad_answer_is_asked_again_with_its_error(self):
        sent = []
        answers = iter(['{"facts": [{"fact": "a"}]}', '{"facts": [{"fact": "a", "session": "s1"}]}'])

        def send(text):
            sent.append(text)
            return next(answers)
        self.assertEqual(I.schema_ask("x facts", "PROMPT", FACTS, send),
                         ({"facts": [{"fact": "a", "session": "s1"}]}, None))
        self.assertEqual(len(sent), 2)
        self.assertIn("missing ['session']", sent[1])  # the error names the key, and goes back to the model

    def test_still_bad_after_reask_keeps_the_good_items(self):
        bad = '{"facts": [{"fact": "a", "session": "s1", "extra": 1}, {"fact": "b"}]}'
        got, err = I.schema_ask("x facts", "PROMPT", FACTS, lambda text: bad)
        self.assertIsNone(err)
        self.assertEqual(got, {"facts": [{"fact": "a", "session": "s1"}]})  # one bad item dropped, not the batch
        self.assertTrue(list((I.PROPOSE_DIR / "rejected").glob("*x_facts.txt")))

    def test_route_failure_is_not_reasked(self):
        def send(text):
            raise I.RouteFailed(("HTTP 503", True))
        self.assertEqual(I.schema_ask("x facts", "PROMPT", FACTS, send), (None, ("HTTP 503", True)))

    def test_rejected_filename_is_capped_for_large_batches(self):
        sids = ", ".join(f"{i:08x}" for i in range(30))
        sub = f"ingest {sids} ops"
        bad = '{"ops": [{"facts": [0], "action": "append", "page": "a/b.md", "lines": ["- x"]}]}'
        got, err = I.schema_ask(sub, "PROMPT", I.propose.OPS_SCHEMA, lambda text: bad)
        self.assertIsNone(err)
        self.assertEqual(got["ops"][0]["at"], "")
        self.assertEqual(got["unplaced"], [])
        saved = list((I.PROPOSE_DIR / "rejected").glob("*_ops.txt"))
        self.assertEqual(len(saved), 1)
        self.assertLessEqual(len(saved[0].name.encode("utf-8")), 180)

    def test_prune_recovers_missing_nothing_reason_and_wrapped_sessions(self):
        fact = {"session": "f6fa02fb", "fact": "f", "quote": "q", "section": "现状", "domain": "infra", "terms": ["t"]}
        missing_nr = json.dumps({"title": "摘要", "facts": [fact]}, ensure_ascii=False)
        got, err = I.schema_ask("s1 facts", "PROMPT", I.propose.FACTS_SCHEMA, lambda text: missing_nr)
        self.assertIsNone(err)
        self.assertEqual(got["nothing_reason"], "")
        self.assertEqual(got["facts"][0]["relay"], "")

        wrapped = json.dumps({"proposals": [
            {"session": "2098ff00", "title": "空", "facts": [], "nothing_reason": "无可记"},
            {"session": "58656c95", "title": "有事实", "facts": [{k: v for k, v in fact.items() if k != "session"}]},
        ]}, ensure_ascii=False)
        got2, err2 = I.schema_ask("s2 facts", "PROMPT", I.propose.FACTS_SCHEMA, lambda text: wrapped)
        self.assertIsNone(err2)
        self.assertEqual(got2["nothing_reason"], "")
        self.assertEqual(len(got2["facts"]), 1)
        self.assertEqual(got2["facts"][0]["session"], "58656c95")

    def test_openai_api_includes_schema_in_system_message(self):
        key = self.root / "api.key"
        key.write_text("secret", encoding="utf-8")
        api = I.propose.Api("http://127.0.0.1:9/v1", "deepseek-v4.1-flash", key, 1, log=lambda m: None)
        bodies = []

        class FakeResp:
            status = 200

            def __enter__(self):
                return self

            def __exit__(self, *a):
                return False

            def __iter__(self):
                yield b'data: {"choices":[{"delta":{"content":"{\\"title\\":\\"t\\",\\"nothing_reason\\":\\"\\",\\"facts\\":[]}"}}]}\n'
                yield b'data: {"usage":{"prompt_tokens":10,"completion_tokens":5}}\n'
                yield b"data: [DONE]\n"

        def urlopen(req, timeout=None):
            bodies.append(json.loads(req.data.decode("utf-8")))
            return FakeResp()

        with patch.object(I.propose.urllib.request, "urlopen", urlopen):
            ok, out, usage, status = api.json("PROMPT", I.propose.FACTS_SCHEMA, "facts", lambda: 300)
        self.assertTrue(ok)
        self.assertEqual(status, 200)
        self.assertEqual(bodies[0]["messages"][0]["role"], "system")
        self.assertIn('"nothing_reason"', bodies[0]["messages"][0]["content"])
        self.assertEqual(bodies[0]["messages"][1], {"role": "user", "content": "PROMPT"})

    def test_ingest_batches_excludes_paused_sessions_before_prefetch(self):
        db = sqlite3.connect(":memory:")
        db.executescript("CREATE TABLE selffix(kind TEXT PRIMARY KEY, ids TEXT, at REAL);"
                         "INSERT INTO selffix VALUES ('k', '[\"paused01-full\"]', 1.0);")
        items = [
            dict(id="paused01-full", end=10, path=self.root / "p.jsonl", title="p", cwd="/t", date="2026-12-10", text="USER: p"),
            dict(id="active02-full", end=10, path=self.root / "a.jsonl", title="a", cwd="/t", date="2026-12-10", text="USER: a"),
        ]
        prefetched = []

        class FakePrefetch:
            def __init__(self, jobs):
                prefetched.extend(list(jobs))

            def close(self):
                pass

        with patch.object(I, "Prefetch", FakePrefetch), patch.object(I, "_ingest_batches"), patch.object(I, "log"):
            I.ingest_batches(db, items, ["openai"], pending=True)
        self.assertEqual([lbl for lbl, _, _ in prefetched], ["ingest active02"])

    def test_free_ask_bounds_timeout_and_trips_per_run_breaker(self):
        with patch.object(I, "FREE_ASK_DOWN", False), \
                patch.object(I.forum_rules, "free_ask", side_effect=TimeoutError("hung")) as ask:
            with self.assertRaises(TimeoutError):
                I.free_ask("p1")
            with self.assertRaises(TimeoutError):
                I.free_ask("p2")
            self.assertEqual(ask.call_count, 1)
            self.assertEqual(ask.call_args.kwargs["timeout"], I.FREE_ASK_TIMEOUT)
            self.assertEqual(ask.call_args.kwargs["tries"], I.FREE_ASK_TRIES)

    def test_consolidate_judges_only_this_runs_lint_errors(self):
        (self.repo / "misc/source.md").write_text(T.PAGE + T.FACT + "- " + "x" * 400 + "\n", encoding="utf-8")
        self.commit("an old over-long line already on HEAD")
        self.assertIn("chars > 300", I.consolidate.check(self.repo))  # the whole tree: old error blocks
        self.assertEqual(I.consolidate.check(self.repo, lint_errors=lambda: ""), "")

    def test_errors_of_a_merged_away_page_are_not_new(self):
        (self.repo / "misc/source-a.md").write_text(T.PAGE + "- a\n", encoding="utf-8")
        self.commit("family page")
        (self.repo / "misc/source-a.md").unlink()  # consolidate merged it into source.md
        old = "misc/source-a.md: body line 9 has unknown provenance value '｜源：实测'; must be 亲验/转述/原话"
        now = "misc/source.md: body line 12 has unknown provenance value '｜源：实测'; must be 亲验/转述/原话"
        with patch.object(I, "run_lint", side_effect=[(now, False), (old, False)]):
            self.assertEqual(NEW_LINT_ERRORS(), "")
        with patch.object(I, "run_lint", side_effect=[(now + "\nmisc/source.md: new one", False), (old, False)]):
            self.assertEqual(NEW_LINT_ERRORS(), "misc/source.md: new one")

    def test_house_rules_errors_are_not_this_passs(self):
        (self.repo / "bin").mkdir(exist_ok=True)
        (self.repo / "bin/rules.py").write_text("print('/x/hooks/a.py 没在 house-rules.toml [[hook]] 登记')\n")
        self.commit("rules check that fails on the live wiki only")
        now = "/x/hooks/a.py 没在 house-rules.toml [[hook]] 登记"
        with patch.object(I, "run_lint", side_effect=[(now, False), ("", False)]):
            self.assertEqual(NEW_LINT_ERRORS(), "")

    def test_reflect_failure_says_the_real_reason(self):
        def blocked(db, deadline, day=None):
            I.not_delivered("reflect 2026-12-03 NOT DELIVERED (retry later): error: your local changes would be "
                            "overwritten by cherry-pick.")
            return False
        with patch.object(I, "reflect", side_effect=blocked):
            res, why = I.reflect_once(I.state(), time.time() + 3600)
        self.assertFalse(res)
        self.assertEqual(why, "反思已写好，提交进 wiki 时被挡住：error: your local changes would be overwritten by "
                              "cherry-pick.")

    def test_missed_day_is_redone_next_night_then_given_up_after_three(self):
        db = I.state()
        db.execute("create table if not exists reflect_missed(day text primary key, tries integer)")
        db.executemany("insert into reflect_missed values (?, 0)", [("2026-12-01",), ("2026-12-02",)])
        db.commit()
        days = []

        def fake(db, deadline, day=None):
            days.append(day)
            return "changed" if day == "2026-12-01" else False
        with patch.object(I, "reflect", side_effect=fake), patch.object(I, "alert") as alert:
            for _ in range(3):
                I.reflect_catch_up(db, time.time() + 3600)
        self.assertEqual(days, ["2026-12-01", "2026-12-02", "2026-12-02", "2026-12-02"])
        self.assertEqual(db.execute("select * from reflect_missed").fetchall(), [])
        self.assertEqual(alert.call_count, 1)
        self.assertIn("2026-12-02", alert.call_args[0][2])

    def test_same_failure_reported_once_and_skipped_until_the_wiki_changes(self):
        db = sqlite3.connect(":memory:")
        with patch.object(I, "alert") as alert:
            for _ in range(5):
                I.pass_streak(db, "consolidate families", "x.md: body line 19 is 321 chars > 300", "h1")
        self.assertEqual(alert.call_count, 1)
        self.assertTrue(I.pass_stuck(db, "consolidate families", "h1"))
        self.assertFalse(I.pass_stuck(db, "consolidate families", "h2"))
        I.pass_streak(db, "consolidate families", None, "h2")
        self.assertFalse(I.pass_stuck(db, "consolidate families", "h1"))


def load_tests(loader, tests, pattern):  # only this file's tests, not the inherited fixture's
    return unittest.TestSuite(NightRobust(n) for n in vars(NightRobust) if n.startswith("test_"))



class ReflectHistory(T.BlockContract):
    def test_older_day_moved_to_history_keeps_its_block(self):
        # #2326 12-01: the day pushed to 历史 came back through lossless.lost stripped and deduplicated, so the
        # block was on no page and the reflection was refused three nights
        day = lambda d: f"- {d} 反思\n  - 钱：无法判断\n  - 慢：无\n    - 改法 a：同一句\n"
        rel = "misc/source.md"
        old = T.PAGE + day("2026-11-30") + day("2026-11-28") + "\n## 历史\n- older history line\n- older history line\n"
        (self.repo / rel).write_text(old)
        before = self.commit("two days on the page")
        text, hist = I.cut_history(old)
        lines = text.split("\n")
        i = lines.index("- 2026-11-28 反思")
        moved = lines[i:i + 4]
        del lines[i:i + 4]
        new = I.with_history(old, "\n".join(lines), rel, hist, moved=moved)
        self.assertIn("\n".join(moved), new)  # indentation and the repeated 「  - 慢：无」 kept
        self.assertEqual(new.count("- older history line"), 2)
        (self.repo / rel).write_text(new)
        coverage = I.block_contract.freeze(self.repo, [before])
        self.assertEqual(I.block_contract.check(self.repo, coverage, I.block_contract.working_tree(self.repo)), [])


    def test_redo_of_an_older_day_keeps_a_later_outcome_date(self):
        old = "  - 效果（截至 12-02）：11-25 记下后满 7 天没再记到同类错，暂算管用"
        self.assertEqual(I.outcome_line("11-25", [], "12-01", old), old)
        self.assertTrue(I.outcome_line("11-25", ["12-03"], "12-03", old).startswith("  - 效果（截至 12-03）"))

    def test_conflicting_saved_apply_candidate_runs_fresh_and_stays_referenced(self):
        # #2326: 12-02/12-03 reflections spent their fix round on 「Resolve saved candidate conflict markers」
        def apply(answer):
            if answer != "good":
                return "synthetic refusal"
            (I.WORK / "log.md").write_text((I.WORK / "log.md").read_text() + "- " + answer + "\n", encoding="utf-8")
            return ""
        def write_and_refuse(answer):
            (I.WORK / "log.md").write_text("# Log\n- candidate line\n", encoding="utf-8")
            return "synthetic refusal"
        with patch.object(I, "runner", return_value=lambda *a, **k: (True, "bad", 0)):
            self.assertFalse(I.model_pass("saved apply", "write", engine="fake", apply=write_and_refuse))
        key = I.block_contract.digest(["saved apply", "ingest", None])
        saved = self.git("rev-parse", "refs/wiki-ingest/pending/" + key)
        (self.repo / "log.md").write_text("# Log\n- main moved on\n", encoding="utf-8")
        self.commit("main changes the same line")
        calls = []
        def model(*a, **k):
            calls.append(k.get("label"))
            return True, "good", 0
        with patch.object(I, "runner", return_value=model):
            self.assertEqual(I.model_pass("saved apply", "write", engine="fake", apply=apply), "changed")
        self.assertEqual(calls, ["saved apply"])  # a fresh call, no conflict-repair round
        self.assertIn("- main moved on\n- good", (self.repo / "log.md").read_text())
        self.assertEqual(self.git("rev-parse", f"refs/wiki-ingest/stale/{key}/{saved}"), saved)

    def test_saved_apply_candidate_behind_main_runs_fresh_without_conflict(self):
        # #2326: after 12-01 landed, the 12-02/12-03 candidates merged cleanly but kept 12-01's old rendering
        (self.repo / "log.md").write_text("# Log\n" + "".join(f"- filler {n}\n" for n in range(8)), encoding="utf-8")
        self.commit("a page long enough for a clean merge")
        def apply(answer):
            if answer != "good":
                return "synthetic refusal"
            (I.WORK / "log.md").write_text((I.WORK / "log.md").read_text() + "- " + answer + "\n", encoding="utf-8")
            return ""
        def write_and_refuse(answer):
            (I.WORK / "log.md").write_text((I.WORK / "log.md").read_text() + "- stale render\n", encoding="utf-8")
            return "synthetic refusal"
        with patch.object(I, "runner", return_value=lambda *a, **k: (True, "bad", 0)):
            self.assertFalse(I.model_pass("behind apply", "write", engine="fake", apply=write_and_refuse))
        key = I.block_contract.digest(["behind apply", "ingest", None])
        saved = self.git("rev-parse", "refs/wiki-ingest/pending/" + key)
        head, _, rest = (self.repo / "log.md").read_text().partition("\n")
        (self.repo / "log.md").write_text(head + "\n- main inserts on top\n" + rest, encoding="utf-8")
        self.commit("main rewrites the same page without a textual conflict")
        pending = I.activate_block_candidate(key)
        self.assertNotIn("conflict", pending)
        self.assertTrue(pending["advanced"])
        I.discard()
        calls = []
        def model(*a, **k):
            calls.append(k.get("label"))
            return True, "good", 0
        with patch.object(I, "runner", return_value=model):
            self.assertEqual(I.model_pass("behind apply", "write", engine="fake", apply=apply), "changed")
        self.assertEqual(calls, ["behind apply"])
        log = (self.repo / "log.md").read_text()
        self.assertIn("- good", log)
        self.assertNotIn("stale render", log)
        self.assertEqual(self.git("rev-parse", f"refs/wiki-ingest/stale/{key}/{saved}"), saved)

    def test_saved_apply_candidate_resumes_when_main_moved_elsewhere(self):
        # #2326 12-02 16:45: an unrelated commit landed during delivery; the finished pass must be resumed, not redone
        def write_and_refuse(answer):
            (I.WORK / "log.md").write_text((I.WORK / "log.md").read_text() + "- kept render\n", encoding="utf-8")
            return "synthetic refusal"
        with patch.object(I, "runner", return_value=lambda *a, **k: (True, "bad", 0)):
            self.assertFalse(I.model_pass("moved apply", "write", engine="fake", apply=write_and_refuse))
        key = I.block_contract.digest(["moved apply", "ingest", None])
        (self.repo / "other.md").write_text("# Other\n", encoding="utf-8")
        self.commit("main moves on elsewhere")
        pending = I.activate_block_candidate(key)
        self.assertFalse(pending.get("advanced"))
        self.assertIn("- kept render", (I.WORK / "log.md").read_text())

    def test_saved_apply_fix_candidate_without_answer_runs_fresh(self):
        # archived-manuals split-plan 12-16 08:21 → 12-19: the fix candidate kept no answer, so every resume asked for
        # 「Finish the saved incomplete model turn」 with an empty previous output and was RETAINED
        def apply(answer):
            if answer != "good":
                return "synthetic refusal"
            (I.WORK / "log.md").write_text((I.WORK / "log.md").read_text() + "- " + answer + "\n", encoding="utf-8")
            return ""
        with patch.object(I, "runner", return_value=lambda *a, **k: (True, "bad", 0)):
            self.assertFalse(I.model_pass("orphan apply", "write", engine="fake", apply=apply))
        key = I.block_contract.digest(["orphan apply", "ingest", None])
        saved = self.git("rev-parse", "refs/wiki-ingest/pending/" + key)
        calls = []
        def model(*a, **k):
            calls.append(k.get("label"))
            return True, "good", 0
        with patch.object(I, "runner", return_value=model):
            self.assertEqual(I.model_pass("orphan apply", "write", engine="fake", apply=apply), "changed")
        self.assertEqual(calls, ["orphan apply"])  # one fresh call, no 「Finish the saved」 repair round
        self.assertIn("- good", (self.repo / "log.md").read_text())
        self.assertNotIn("Finish the saved incomplete model turn", I.LOG.read_text())
        self.assertEqual(self.git("rev-parse", f"refs/wiki-ingest/stale/{key}/{saved}"), saved)

if __name__ == "__main__":
    unittest.main()
