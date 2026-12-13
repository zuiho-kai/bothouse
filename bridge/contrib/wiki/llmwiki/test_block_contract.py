"""Synthetic product-pipeline regressions; no private wiki, models or cleanup."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
ARTIFACTS = Path(tempfile.mkdtemp(prefix="block-contract-", dir=os.environ.get("WIKI_TEST_ARTIFACTS")))
os.environ["WIKI_DIR"] = str(ARTIFACTS / "import-only")
os.environ["WIKI_BRIDGE_CONFIG"] = str(ARTIFACTS / "missing.toml")
os.environ["AGENT_SESSIONS_DIR"] = str(ARTIFACTS / "sessions")
import ingest as I

PAGE = "---\nname: fixture\ndescription: synthetic facts\nmetadata:\n  scope: test\n---\n# Fixture\n## 关键事实\n"
FACT = "- synthetic allocation: 17 units\n"


class BlockContract(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp(dir=ARTIFACTS))
        self.repo = self.root / "wiki"
        (self.repo / "misc").mkdir(parents=True)
        (self.repo / "MEMORY.md").write_text("- [misc](misc/README.md) — fixtures\n", encoding="utf-8")
        (self.repo / "misc/README.md").write_text("# Misc\n- [source](source.md) — synthetic source\n", encoding="utf-8")
        (self.repo / "misc/source.md").write_text(PAGE + FACT + FACT, encoding="utf-8")
        (self.repo / "log.md").write_text("# Log\n", encoding="utf-8")
        (self.repo / ".gitignore").write_text(".ingest*\n__pycache__/\n", encoding="utf-8")  # as template/gitignore
        self.git("init", "-q")
        self.git("config", "user.name", "Synthetic Fixture")
        self.git("config", "user.email", "fixture@example.invalid")
        self.commit("synthetic baseline")
        self.calls = []
        self.patches = patch.multiple(I, create=True, REPO=self.repo, WIKI=self.repo, WORK=self.repo / ".ingest-work",
                                     HOME=self.repo, STATE=self.root / "state.sqlite", LOG=self.root / "run.log",
                                     LAST_ENGINE="fake", LAST_REJECTED=False, CRASHED="", ACTIVE_CHECKPOINT=None,
                                     BLOCK_PENDING=False)
        self.patches.start()
        self.addCleanup(self.patches.stop)
        for obj, name, value in ((I, "new_lint_errors", ""), (I.invalidate, "run", [])):
            p = patch.object(obj, name, return_value=value)
            p.start()
            self.addCleanup(p.stop)

    def git(self, *args, cwd=None):
        return subprocess.run(["git", *args], cwd=cwd or self.repo, check=True,
                              capture_output=True, text=True).stdout.strip()

    def commit(self, label):
        self.git("add", "-A")
        self.git("commit", "-qm", label)
        return self.git("rev-parse", "HEAD")

    def move_model(self, instruction, stdin="", label="?", context=None):
        self.calls.append(label)
        self.assertIn("LOSSLESS BLOCK CONTRACT", instruction)
        c = I.block_contract
        catalog = json.loads((I.WORK / c.CATALOG).read_text(encoding="utf-8"))
        row = next(row for row in catalog["blocks"] if row["text"] == FACT.strip())
        (I.WORK / "misc/dest.md").write_text(PAGE, encoding="utf-8")
        with (I.WORK / "misc/README.md").open("a", encoding="utf-8") as f:
            f.write("- [dest](dest.md) — destination\n")
        plan = dict(moves=[dict(block=row["ref"], to="misc/dest.md", section="## 关键事实")], updates=[])
        return True, c.PLAN_PREFIX + json.dumps(plan), 0

    def test_acceptance_rejects_losing_one_identical_occurrence(self):
        (self.repo / "misc/source.md").write_text(PAGE + FACT, encoding="utf-8")
        self.assertIn("block coverage", I.acceptance())

    def test_acceptance_still_rejects_a_genuinely_missing_session_log(self):
        self.assertIn("A2: no new log.md entry", I.acceptance(sids=["missing1"]))

    def test_fix_round_keeps_first_round_log_new_against_accepted_baseline(self):
        sid = "fixture1"
        calls = []
        checkpoint = [dict(id=sid, start=0, end=123)]

        def model(*args, **kwargs):
            calls.append(kwargs.get("label", args[2] if len(args) > 2 else "?"))
            if len(calls) == 1:
                with (I.WORK / "log.md").open("a") as stream:
                    stream.write("\n## [2026-11-17] ingest | fixture1 synthetic entry\n- new fact\n")
            return True, I.block_contract.PLAN_PREFIX + json.dumps(dict(moves=[], updates=[])), 0

        checked = []

        def check():
            checked.append(True)
            return "synthetic repair required" if len(checked) == 1 else ""

        with patch.object(I, "runner", return_value=model):
            self.assertEqual(I.model_pass("log repair", "retain entry", engine="fake", sids=[sid],
                                          checkpoint=checkpoint, check=check), "changed")
        self.assertEqual(len(calls), 2)
        self.assertEqual((self.repo / "log.md").read_text().count("ingest | fixture1"), 1)
        db = I.state()
        self.assertEqual(db.execute("select offset from ingested where id=?", (sid,)).fetchone(), (123,))
        db.close()

    def test_split_batches_keep_accepted_commits_after_a_later_batch_fails(self):
        pages = [f"misc/p{n}.md" for n in range(7)]
        for page in pages:
            (self.repo / page).write_text(PAGE + FACT + '- another fact\n')
        with (self.repo / "misc/README.md").open("a") as stream:
            for page in pages:
                stream.write(f"- [{Path(page).stem}]({Path(page).name}) — synthetic page\n")
        self.commit("split fixtures")
        seen = []
        real_run = subprocess.run

        def commands(cmd, **kwargs):
            if "--warn" in cmd:
                return subprocess.CompletedProcess(cmd, 0, "\n".join(
                    f"{page}: 100/100 lines, 100/100 chars" for page in pages), "")
            return real_run(cmd, **kwargs)

        def model(instruction, *args, **kwargs):
            seen.append([page for page in pages if page + ": 100/100" in instruction])
            # the retry policy gives a failed batch three more calls from the round baseline before the pass fails
            if any(page + ": 100/100" in instruction for page in pages[3:6]):
                return False, "synthetic upstream failure", 0
            (I.WORK / 'log.md').write_text('model edits must be discarded')
            return True, json.dumps({'pages': [dict(page=page, parts=[dict(name='part' + Path(page).stem,
                                desc='another topic', groups=[2])]) for page in seen[-1]]}), 0

        with patch.object(I, "family_pass"), patch.object(I.lint, "tree", return_value=[]), \
                patch.object(I.consolidate, "pinned", return_value=[]), \
                patch.object(I, "split_check", return_value=""), \
                patch.object(I, "SPLIT_ENGINE", "fake"), patch.object(I, "runner", return_value=model), \
                patch.object(I.subprocess, "run", side_effect=commands):
            db = I.state()
            I.split_pass(db)
            db.close()
        self.assertEqual(seen, [pages[:3]] + [pages[3:6]] * 4 + [pages[6:]])
        text = (self.repo / "log.md").read_text()
        self.assertIn('restructure | split misc/p0', text)
        self.assertIn('restructure | split misc/p6', text)
        self.assertNotIn('restructure | split misc/p3', text)
        self.assertNotIn('model edits', text)

    def test_split_group_is_indivisible_and_invalid_plans_write_nothing(self):
        page = 'misc/source.md'
        text = PAGE + '- one <!-- 帖 t0123456789·1楼 -->\n' + FACT + '## 历史\n- two <!-- 帖 t0123456789·2楼 -->\n'
        (self.repo / page).write_text(text)
        self.commit('thread across sections')
        units = I.block_contract.split_units(I.block_contract.blocks(page, text))
        self.assertEqual([len(unit) for unit in units], [2, 1])
        sources = {page: (text, units)}
        part = dict(name='detail', desc='split', groups=[1])
        for answer in ['bad JSON', json.dumps(dict(pages=[dict(page=page, parts=[part, dict(part, name='other')])]))]:
            self.assertTrue(I.apply_split_plan(answer, sources, False))
            self.assertEqual(self.git('status', '--porcelain'), '')
        answer = json.dumps(dict(pages=[dict(page=page, parts=[part])]))
        self.assertEqual(I.apply_split_plan(answer, sources, False), '')
        self.assertEqual((self.repo / 'misc/source/detail.md').read_text().count('帖 t0123456789'), 2)
        self.assertIn(FACT, (self.repo / 'misc/source/source.md').read_text())

    def test_program_moves_one_occurrence_and_delivery_has_contract(self):
        with patch.object(I, "runner", return_value=self.move_model):
            self.assertEqual(I.model_pass("synthetic split", "split", engine="fake", kind="restructure"), "changed")
        self.assertEqual((self.repo / "misc/source.md").read_text(encoding="utf-8").count(FACT), 1)
        self.assertEqual((self.repo / "misc/dest.md").read_text(encoding="utf-8").count(FACT), 1)
        self.assertIsNotNone(I.block_contract.from_message(self.git("show", "-s", "--format=%B")))

    def test_numbered_reference_resolves_to_frozen_id_before_persistence(self):
        c = I.block_contract
        coverage = c.freeze(self.repo, ["HEAD"], "USER: synthetic input")
        refs = c.catalog(self.repo, self.repo, coverage)
        catalog = json.loads((self.repo / c.CATALOG).read_text())
        row, duplicate = catalog["blocks"]
        self.assertNotEqual(row["ref"], duplicate["ref"])
        plan = dict(moves=[dict(block=row["ref"], to=row["path"], section=row["section"])], updates=[])
        coverage["plan"] = c.plan_output(c.PLAN_PREFIX + json.dumps(plan), refs)
        self.assertEqual(coverage["plan"]["moves"][0]["block"], row["id"])
        c.catalog(self.repo, self.repo, coverage)
        self.assertEqual(json.loads((self.repo / c.CATALOG).read_text())["plan"], plan)
        self.assertEqual(coverage["plan"]["moves"][0]["block"], row["id"])

    def test_check_3000_old_by_3000_new_blocks_is_fast(self):
        """回归（11-30 克隆恢复卡 3 分钟+）：check() 每个旧块扫全部新块、每对跑一次帖标注正则。3000×3000 要在 2 秒内（旧写法本机 6 秒+）。"""
        c, N = I.block_contract, 3000
        old = "".join(f"- old fact {i}: {i} units <!-- 帖 t{i:010x}·1楼 结论 题「对象 {i}」 -->\n" for i in range(N))
        (self.repo / "misc/source.md").write_text(PAGE + old, encoding="utf-8")
        self.commit("200 tagged blocks")
        coverage = c.freeze(self.repo, ["HEAD"])
        refs = c.catalog(self.repo, self.repo, coverage)
        coverage["plan"] = c.plan_output(c.PLAN_PREFIX + json.dumps(dict(moves=[], updates=[])), refs)
        new = "".join(f"- new fact {i}: {i} units\n" for i in range(N))
        (self.repo / "misc/source.md").write_text(PAGE + old + new, encoding="utf-8")
        getattr(c.key, "cache_clear", lambda: None)()
        t = time.monotonic()
        self.assertEqual(c.check(self.repo, coverage, c.working_tree(self.repo)), [])
        self.assertLess(time.monotonic() - t, 2.0)

    def test_numbered_references_do_not_repair_unknown_or_malformed_ids(self):
        c = I.block_contract
        coverage = c.freeze(self.repo, ["HEAD"])
        refs = c.catalog(self.repo, self.repo, coverage)
        row = next(iter(c.inventory(self.repo, coverage["sources"])[0].values()))
        for invalid in (len(refs) + 1, True, 1.0):
            plan = dict(moves=[dict(block=invalid, to=row["path"], section=row["section"])], updates=[])
            with self.subTest(block=invalid), self.assertRaisesRegex(ValueError, "reference"):
                c.plan_output(c.PLAN_PREFIX + json.dumps(plan), refs)
        for identity in (row["id"], row["id"][:40] + row["id"][43:]):
            plan = dict(moves=[dict(block=identity, to=row["path"], section=row["section"])], updates=[])
            coverage["plan"] = c.plan_output(c.PLAN_PREFIX + json.dumps(plan), refs)
            if identity == row["id"]:
                self.assertEqual(c.check(self.repo, coverage, c.working_tree(self.repo)), [])
            else:
                with self.assertRaisesRegex(ValueError, "unknown or duplicate"):
                    c.render(self.repo, coverage, c.working_tree(self.repo), "ingest")

    def test_nested_topic_move_is_searchable_and_orphan_is_rejected(self):
        c = I.block_contract
        coverage = c.freeze(self.repo, ["HEAD"])
        row = next(iter(c.inventory(self.repo, coverage["sources"])[0].values()))
        files = c.working_tree(self.repo)
        files["misc/README.md"] += "- [nested](nested/README.md) — nested\n"
        files["misc/nested/README.md"] = "# Nested\n- [dest](dest.md) — destination\n"
        files["misc/nested/dest.md"] = PAGE
        coverage["plan"]["moves"] = [dict(block=row["id"], to="misc/nested/dest.md", section="## 关键事实")]
        final = c.render(self.repo, coverage, files, "restructure")
        self.assertEqual(c.check(self.repo, coverage, final, "restructure"), [])
        self.assertEqual(final, c.render(self.repo, coverage, final, "restructure"))
        final["misc/README.md"] = files["misc/README.md"].replace("- [nested](nested/README.md) — nested\n", "")
        with self.assertRaisesRegex(ValueError, "indexed"):
            c.check(self.repo, coverage, final, "restructure")

    def test_orphan_already_in_main_does_not_refuse_an_unrelated_candidate(self):
        # #2492 12-07: wechat-reads-1206.md was committed without its README line; every batch was refused for its
        # 12 blocks (「has no declared searchable destination」) and 34 sessions paused
        c = I.block_contract
        (self.repo / "misc/orphan.md").write_text(PAGE + "- orphan fact\n", encoding="utf-8")
        self.commit("hand commit without README line")
        coverage = c.freeze(self.repo, ["HEAD"])
        files = c.working_tree(self.repo)
        files["misc/source.md"] += "- a new fact from this batch\n"
        self.assertEqual(c.check(self.repo, coverage, files), [])
        lost = dict(files)
        lost["misc/orphan.md"] = PAGE  # the candidate itself dropping the orphan's block is still refused
        self.assertTrue(any("orphan fact" in e or "misc/orphan.md" in e for e in c.check(self.repo, coverage, lost)))

    def test_pending_move_survives_two_main_advances_without_duplicate_source(self):
        (self.repo / "misc/other.md").write_text(PAGE + "- unrelated original fact\n", encoding="utf-8")
        with (self.repo / "misc/README.md").open("a", encoding="utf-8") as f:
            f.write("- [other](other.md) — independent page\n")
        self.commit("independent page")
        with patch.object(I, "runner", return_value=self.move_model), patch.object(I, "deliver", return_value=[]):
            self.assertFalse(I.model_pass("pending move", "split", engine="fake", kind="restructure"))
        for label in ("first", "second"):
            with (self.repo / "misc/other.md").open("a", encoding="utf-8") as f:
                f.write(f"- independent {label} fact\n")
            self.commit(label + " main advancement")
            with patch.object(I, "runner", side_effect=AssertionError("must reuse saved candidate")), \
                    patch.object(I, "deliver", return_value=[]):
                self.assertFalse(I.model_pass("pending move", "split", engine="fake", kind="restructure"))
        with patch.object(I, "runner", side_effect=AssertionError("must reuse saved candidate")):
            self.assertEqual(I.model_pass("pending move", "split", engine="fake", kind="restructure"), "changed")
        self.assertEqual(len(self.calls), 1)
        self.assertEqual((self.repo / "misc/source.md").read_text(encoding="utf-8").count(FACT), 1)
        self.assertEqual((self.repo / "misc/dest.md").read_text(encoding="utf-8").count(FACT), 1)
        self.assertIn("independent second fact", (self.repo / "misc/other.md").read_text(encoding="utf-8"))

    def test_delivered_progress_recovers_after_git_before_sqlite(self):
        checkpoint = [dict(id="synthetic-session", start=0, end=123)]
        with patch.object(I, "runner", return_value=self.move_model):
            self.assertEqual(I.model_pass("crash fixture", "move", engine="fake", checkpoint=checkpoint), "changed")
        db = I.state()
        self.assertEqual(db.execute("select offset from ingested").fetchone(), (123,))
        I.recover_ingested(db)
        self.assertEqual(db.execute("select count(*) from ingested").fetchone(), (1,))
        db.close()

    def test_conflicting_pending_runs_fresh_on_main_and_keeps_old_candidate(self):
        # #2492: split-full's repair round 「Resolve saved candidate conflict markers」 never landed 12-05..12-07;
        # a conflicted candidate now runs fresh on current main, like apply passes since #2326
        with patch.object(I, 'runner', return_value=self.move_model), patch.object(I, 'deliver', return_value=[]):
            self.assertFalse(I.model_pass('pending index', 'move', engine='fake', kind='restructure'))
        key = I.block_contract.digest(['pending index', 'restructure', None])
        saved = self.git('rev-parse', 'refs/wiki-ingest/pending/' + key)
        (self.repo / 'misc/README.md').write_text('# Misc\n- [source](source.md) — updated description\n')
        self.commit('new main changes the same index line')
        self.calls.clear()
        with patch.object(I, 'runner', return_value=self.move_model):
            self.assertEqual(I.model_pass('pending index', 'move', engine='fake', kind='restructure'), 'changed')
        self.assertEqual(self.calls, ['pending index'])  # a fresh call, no conflict-repair round
        self.assertIn('updated description', (self.repo / 'misc/README.md').read_text())
        self.assertEqual((self.repo / 'misc/source.md').read_text().count(FACT), 1)
        self.assertEqual((self.repo / 'misc/dest.md').read_text().count(FACT), 1)
        self.assertEqual(self.git('rev-parse', f'refs/wiki-ingest/stale/{key}/{saved}'), saved)
        self.assertIn('conflicts with main', I.LOG.read_text())

    def test_rule_classifier_uses_callers_effort_instead_of_global_max(self):
        with patch.object(I, 'DREAM_ENGINE', 'codex:high'), patch.object(I, 'EFFORT', 'max'), \
                patch.object(I, 'codex', return_value=(True, '不是', 0, None)) as run:
            self.assertFalse(I.rule_correction('synthetic rule', 'ordinary request'))
        self.assertEqual(run.call_args.kwargs['effort'], 'high')

    def test_pending_resume_uses_new_accepted_locations_after_an_unrelated_move(self):
        (self.repo / "other").mkdir()
        (self.repo / "other/source.md").write_text(PAGE + "- independent original fact\n")
        (self.repo / "other/README.md").write_text("# Other\n- [source](source.md) — independent page\n")
        with (self.repo / "MEMORY.md").open("a") as stream:
            stream.write("- [other](other/README.md) — independent domain\n")
        self.commit("independent relocation source")
        with patch.object(I, "runner", return_value=self.move_model), patch.object(I, "deliver", return_value=[]):
            self.assertFalse(I.model_pass("pending before relocation", "split", engine="fake", kind="restructure"))
        accepted = I.block_contract.freeze(self.repo, ["HEAD"])
        (self.repo / "other/nested").mkdir()
        self.git("mv", "other/source.md", "other/nested/source.md")
        p = self.repo / "other/README.md"
        p.write_text(p.read_text().replace("- [source](source.md) — independent page\n",
                                           "- [nested](nested/README.md) — independent page\n"))
        (self.repo / "other/nested/README.md").write_text("# Nested\n- [source](source.md) — independent page\n")
        accepted["plan"] = I.block_contract.scripted_moves(
            self.repo, accepted, I.block_contract.working_tree(self.repo))
        accepted["kind"] = "restructure"
        self.assertEqual(I.block_contract.check(
            self.repo, accepted, I.block_contract.working_tree(self.repo), "restructure"), [])
        self.commit("accepted independent page relocation\n\n" + I.block_contract.TRAILER
                    + I.block_contract.canonical(accepted))
        with patch.object(I, "runner", side_effect=AssertionError("saved move requires no new model")):
            self.assertEqual(I.model_pass("pending before relocation", "split", engine="fake",
                                          kind="restructure"), "changed")
        self.assertEqual((self.repo / "misc/source.md").read_text().count(FACT), 1)
        self.assertEqual((self.repo / "misc/dest.md").read_text().count(FACT), 1)
        self.assertIn("independent original fact", (self.repo / "other/nested/source.md").read_text())

    def test_pending_split_tracks_same_path_block_after_section_change(self):
        c = I.block_contract
        (self.repo / 'misc/source.md').write_text(PAGE + FACT)
        before = self.commit('original section')
        (self.repo / 'misc/source.md').write_text(PAGE.replace('## 关键事实', '## 历史') + FACT)
        after = self.commit('same fact moved to history before pending split resumes')
        coverage = c.freeze(self.repo, [before, after])
        self.git('mv', 'misc/source.md', 'misc/renamed.md')
        (self.repo / 'misc/README.md').write_text('# Misc\n- [renamed](renamed.md) — renamed page\n')
        files = c.working_tree(self.repo)
        coverage['plan'] = c.scripted_moves(self.repo, coverage, files)
        self.assertEqual(c.check(self.repo, coverage, files, 'restructure'), [])
        # Identical content at another path remains insufficient without a declared move.
        coverage['plan'] = dict(moves=[], updates=[])
        self.assertTrue(any('no declared searchable destination' in error
                            for error in c.check(self.repo, coverage, files, 'restructure')))

    def test_split_program_places_bytes_after_model_copies_renamed_page(self):
        # #2508 12-07: the model moved X.md to X/X.md with every block AND declared moves of some blocks to a part
        # page: 65 duplicates, 「pure split body multiset differs」 every round. It also typed a pointer line.
        c = I.block_contract
        other = "- synthetic budget: 4 units\n"
        (self.repo / "misc/source.md").write_text(PAGE + FACT + other)
        self.commit("two facts")
        coverage = c.freeze(self.repo, ["HEAD"])
        coverage["kind"] = "restructure"
        (self.repo / "misc/source").mkdir()
        self.git("mv", "misc/source.md", "misc/source/source.md")
        (self.repo / "misc/source/source.md").write_text(PAGE + FACT + other + "- 分页见 [[part]]\n")
        (self.repo / "misc/source/part.md").write_text(PAGE + FACT)
        (self.repo / "misc/source/README.md").write_text(
            "# Source\n- [source](source.md) — overview\n- [part](part.md) — part\n")
        (self.repo / "misc/README.md").write_text("# Misc\n- [source](source/README.md) — synthetic source\n")
        refs = c.catalog(self.repo, self.repo, coverage)
        catalog = json.loads((self.repo / c.CATALOG).read_text())
        ref = next(r["ref"] for r in catalog["blocks"] if r["text"] == FACT.strip())
        coverage["plan"] = c.plan_output(c.PLAN_PREFIX + json.dumps(dict(
            moves=[dict(block=ref, to="misc/source/part.md", section="## 关键事实")], updates=[])), refs)
        files = c.working_tree(self.repo)
        coverage["plan"] = c.own_split(self.repo, coverage, files)
        final = c.render(self.repo, coverage, files, "restructure")
        self.assertEqual(c.check(self.repo, coverage, final, "restructure"), [])
        self.assertNotIn(FACT, final["misc/source/source.md"])
        self.assertIn(other, final["misc/source/source.md"])
        self.assertNotIn("分页见", final["misc/source/source.md"])
        self.assertEqual(c.render(self.repo, coverage, final, "restructure"), final)

    def test_split_keeps_a_thread_on_one_page(self):
        # #2508: a plan that sends one floor of a 帖 elsewhere is completed so the whole 帖 lands on one page
        c = I.block_contract
        tag = lambda n: f" <!-- 帖 t0123456789·{n}楼 -->"
        floors = [f"- synthetic thread floor {n}{tag(n)}\n" for n in (1, 2, 3)]
        (self.repo / "misc/source.md").write_text(PAGE + "".join(floors))
        (self.repo / "misc/dest.md").write_text(PAGE)
        with (self.repo / "misc/README.md").open("a") as f:
            f.write("- [dest](dest.md) — destination\n")
        self.commit("one thread")
        coverage = c.freeze(self.repo, ["HEAD"])
        by_id, _ = c.inventory(self.repo, coverage["sources"])
        moved = [i for i, r in by_id.items() if "floor 1" in r["text"] or "floor 2" in r["text"]]
        coverage["plan"] = dict(moves=[dict(block=i, to="misc/dest.md", section="## 关键事实") for i in moved],
                                updates=[])
        files = c.working_tree(self.repo)
        coverage["plan"] = c.own_split(self.repo, coverage, files)
        final = c.render(self.repo, coverage, files, "restructure")
        self.assertEqual(c.check(self.repo, coverage, final, "restructure"), [])
        self.assertEqual(final["misc/dest.md"].count("t0123456789"), 3)
        self.assertNotIn("t0123456789", final["misc/source.md"])

    def test_pending_rebase_does_not_blame_candidate_for_main_in_place_rewrites(self):
        # #2126: a reflection saved a day earlier was held for every block that later ingests rewrote on main
        c = I.block_contract
        before = self.git("rev-parse", "HEAD")
        (self.repo / "misc/source.md").write_text(PAGE + "- synthetic allocation: 18 units\n" + FACT)
        after = self.commit("main rewrote one fact in place after the candidate was saved")
        coverage = c.freeze(self.repo, [before, after])
        files = c.working_tree(self.repo)
        self.assertEqual(c.check(self.repo, coverage, files, "restructure"), [])
        # the candidate dropping a block main still has is still caught
        (self.repo / "misc/source.md").write_text(PAGE + "- synthetic allocation: 18 units\n")
        errors = c.check(self.repo, coverage, c.working_tree(self.repo), "restructure")
        self.assertTrue(any("missing" in e or "no declared searchable destination" in e for e in errors), errors)

    def test_main_relocation_without_trailer_counts_for_older_sources(self):
        # #2326: a page or line moved by an ordinary commit (a person, wiki-commit) carries no coverage trailer; the
        # pending reflections of 12-02 and 12-03 were refused for blocks main had only moved. Main's own snapshot is
        # checked in full, so its new place is the destination; a candidate that drops it there is still caught.
        before = self.git("rev-parse", "HEAD")
        self.git("mv", "misc/source.md", "misc/renamed.md")
        (self.repo / "misc/README.md").write_text("# Misc\n- [renamed](renamed.md) — renamed page\n")
        after = self.commit("unrecorded relocation")
        coverage = I.block_contract.freeze(self.repo, [before, after])
        self.assertEqual(I.block_contract.check(self.repo, coverage, I.block_contract.working_tree(self.repo),
                                                "restructure"), [])
        (self.repo / "misc/renamed.md").write_text(PAGE + FACT)
        errors = I.block_contract.check(self.repo, coverage, I.block_contract.working_tree(self.repo), "restructure")
        self.assertTrue(any("missing" in e or "no declared searchable destination" in e for e in errors), errors)

    def test_a_relocation_only_the_older_source_saw_still_needs_a_declaration(self):
        # the exemption is main's own placement: text moved somewhere main does not have it is still refused
        before = self.git("rev-parse", "HEAD")
        (self.repo / "misc/other.md").write_text(PAGE + "- unrelated\n")
        (self.repo / "misc/README.md").write_text("# Misc\n- [source](source.md) — s\n- [other](other.md) — o\n")
        after = self.commit("main adds an unrelated page")
        coverage = I.block_contract.freeze(self.repo, [before, after])
        (self.repo / "misc/source.md").write_text(PAGE)
        (self.repo / "misc/other.md").write_text(PAGE + "- unrelated\n" + FACT + FACT)
        errors = I.block_contract.check(self.repo, coverage, I.block_contract.working_tree(self.repo), "restructure")
        self.assertTrue(any("no declared searchable destination" in e for e in errors), errors)

    def test_update_waits_for_exact_tree_review_and_resumes_without_model(self):
        policy = patch.dict(I.CFG, fact_update_review=True)
        policy.start()
        self.addCleanup(policy.stop)
        # One old occurrence, so explicit replacement removes the old current state.
        (self.repo / "misc/source.md").write_text(PAGE + FACT, encoding="utf-8")
        self.commit("single update source")
        original = "USER: replace synthetic allocation with 23 units"
        def update(instruction, stdin="", label="?", context=None):
            self.calls.append(label)
            c = I.block_contract
            catalog = json.loads((I.WORK / c.CATALOG).read_text(encoding="utf-8"))
            row = next(row for row in catalog["blocks"] if row["text"] == FACT.strip())
            intent = dict(block=row["ref"], to="misc/source.md", section="## 关键事实",
                          text="- synthetic allocation: 23 units", source=dict(line=1, quote=original),
                          reason="Synthetic user explicitly replaces the current allocation.")
            return True, c.PLAN_PREFIX + json.dumps(dict(moves=[], updates=[intent])), 0
        with patch.object(I, "runner", return_value=update):
            self.assertFalse(I.model_pass("update fixture", "update", context=original, engine="fake"))
        self.assertTrue(I.BLOCK_PENDING)
        with patch.object(I, "runner", side_effect=AssertionError("review wait invokes no model")):
            self.assertFalse(I.model_pass("update fixture", "update", context=original, engine="fake"))
        key = I.block_contract.digest(["update fixture", "ingest", None])
        sha = self.git("rev-parse", "refs/wiki-ingest/pending/" + key)
        # Only the isolated synthetic fixture receives a simulated independent approval.
        subprocess.run([sys.executable, "-I", str(Path(I.__file__).parent / "block_contract.py"),
                        "approve", "--repo", str(self.repo), "--candidate", sha,
                        "--reviewer", "synthetic-independent-reviewer", "--reason", "synthetic explicit replacement"],
                       check=True, capture_output=True, text=True,
                       env={k: v for k, v in os.environ.items() if k != "WIKI_INGEST"})
        with patch.object(I, "runner", side_effect=AssertionError("approved candidate needs no model")):
            self.assertEqual(I.model_pass("update fixture", "update", context=original, engine="fake"), "changed")
        self.assertEqual(len(self.calls), 1)
        self.assertNotIn(FACT, (self.repo / "misc/source.md").read_text(encoding="utf-8"))
        self.assertIn("23 units", (self.repo / "misc/source.md").read_text(encoding="utf-8"))

    def test_default_update_delivers_same_batch_new_fact_and_recovers_offset(self):
        (self.repo / "misc/source.md").write_text(PAGE + FACT, encoding="utf-8")
        self.commit("one current allocation")
        original = "USER: replace synthetic allocation with 23 units; synthetic color is blue"
        checkpoint = [dict(id="update-session", start=0, end=123)]
        def update(instruction, stdin="", label="?", context=None):
            c = I.block_contract
            catalog = json.loads((I.WORK / c.CATALOG).read_text(encoding="utf-8"))
            row = next(row for row in catalog["blocks"] if row["text"] == FACT.strip())
            with (I.WORK / "misc/source.md").open("a", encoding="utf-8") as f:
                f.write("- synthetic color is blue\n")
            intent = dict(block=row["ref"], to=row["path"], section=row["section"],
                          text="- synthetic allocation: 23 units", source=dict(line=1, quote=original),
                          reason="Synthetic user explicitly replaces allocation.")
            return True, c.PLAN_PREFIX + json.dumps(dict(moves=[], updates=[intent])), 0
        with patch.object(I, "runner", return_value=update):
            self.assertEqual(I.model_pass("automatic update", "update", context=original,
                                          engine="fake", checkpoint=checkpoint), "changed")
        text = (self.repo / "misc/source.md").read_text(encoding="utf-8")
        self.assertNotIn(FACT, text)
        self.assertIn("23 units", text)
        self.assertIn("synthetic color is blue", text)
        db = I.state()
        self.assertEqual(db.execute("select offset from ingested where id='update-session'").fetchone(), (123,))
        db.close()

    def test_uncompleted_turn_does_not_turn_into_an_accepted_checkpoint(self):
        checkpoint = [dict(id="failed-session", start=0, end=123)]
        def interrupted(*args, **kwargs):
            (I.WORK / "misc/source.md").write_text(PAGE + FACT + FACT + "- incomplete new fact\n", encoding="utf-8")
            return False, "interrupted synthetic turn", 0
        with patch.object(I, "runner", return_value=interrupted):
            self.assertFalse(I.model_pass("failed turn", "append", engine="fake", checkpoint=checkpoint))
        with patch.object(I, "runner", return_value=lambda *a, **k: (False, "still incomplete", 0)):
            self.assertFalse(I.model_pass("failed turn", "append", engine="fake", checkpoint=checkpoint))
        db = I.state()
        self.assertEqual(db.execute("select * from ingested").fetchall(), [])
        self.assertNotIn("incomplete new fact", (self.repo / "misc/source.md").read_text(encoding="utf-8"))
        db.close()

    def preserve_only(self):
        """Old destructive recovery must fail before it can erase test evidence."""
        original = I.git
        def guarded(*args, **kwargs):
            if args[0] == "clean" or "--hard" in args or args[:2] == ("checkout", "--"):
                raise AssertionError("destructive recovery: " + " ".join(args))
            return original(*args, **kwargs)
        return patch.object(I, "git", side_effect=guarded)

    def test_discard_preserves_index_untracked_files_and_frozen_catalog(self):
        self.git("worktree", "add", "--detach", str(I.WORK), "HEAD")
        coverage = I.block_contract.freeze(self.repo, ["HEAD"], "USER: synthetic original input")
        I.block_contract.catalog(self.repo, I.WORK, coverage)
        catalog = (I.WORK / I.block_contract.CATALOG).read_bytes()
        (I.WORK / "misc/source.md").write_text(PAGE + FACT + "- rejected edit\n")
        self.git("add", "misc/source.md", cwd=I.WORK)
        (I.WORK / "nested").mkdir()
        (I.WORK / "nested/untracked.md").write_text("unaccepted candidate\n")
        (I.WORK / ".ingest-ignored").write_bytes(b"retained ignored evidence")
        old_head = self.git("rev-parse", "HEAD", cwd=I.WORK)
        with self.preserve_only():
            I.discard()
        archives = list((self.repo / ".ingest-archives").glob("*/worktree"))
        self.assertEqual(len(archives), 1)
        archived = archives[0]
        self.assertIn("rejected edit", (archived / "misc/source.md").read_text())
        self.assertIn("misc/source.md", self.git("diff", "--cached", "--name-only", cwd=archived))
        self.assertEqual((archived / "nested/untracked.md").read_text(), "unaccepted candidate\n")
        self.assertEqual((archived / ".ingest-ignored").read_bytes(), b"retained ignored evidence")
        self.assertEqual((archived / I.block_contract.CATALOG).read_bytes(), catalog)
        self.assertEqual(self.git("rev-parse", "HEAD", cwd=archived), old_head)
        self.assertEqual(self.git("rev-parse", "HEAD", cwd=I.WORK), old_head)
        self.assertEqual(self.git("status", "--porcelain", cwd=I.WORK), "")
        self.assertEqual((I.WORK / "misc/source.md").read_text(), PAGE + FACT + FACT)

    def test_sync_work_preserves_killed_candidate_without_making_it_a_source(self):
        self.git("worktree", "add", "--detach", str(I.WORK), "HEAD")
        (I.WORK / "misc/source.md").write_text(PAGE + FACT + "- rejected candidate only\n")
        self.git("add", "-A", cwd=I.WORK)
        self.git("commit", "-qm", "unaccepted local candidate", cwd=I.WORK)
        candidate = self.git("rev-parse", "HEAD", cwd=I.WORK)
        (I.WORK / "partial.md").write_text("killed turn bytes\n")
        (self.repo / "log.md").write_text("# Log\nindependent main advancement\n")
        head = self.commit("main advanced")
        with self.preserve_only():
            I.sync_work()
            with patch.object(I, "runner", return_value=self.move_model):
                self.assertEqual(I.model_pass("after killed turn", "split", engine="fake", kind="restructure"), "changed")
        archived = next((self.repo / ".ingest-archives").glob("*/worktree"))
        self.assertEqual(self.git("rev-parse", "HEAD", cwd=archived), candidate)
        self.assertEqual((archived / "partial.md").read_text(), "killed turn bytes\n")
        delivered = I.block_contract.from_message(self.git("show", "-s", "--format=%B"))
        self.assertEqual(delivered["sources"], [head])
        self.assertNotIn(candidate, delivered["sources"])
        self.assertNotIn("rejected candidate", (self.repo / "misc/source.md").read_text())
        self.assertEqual((self.repo / "misc/source.md").read_text().count(FACT), 1)
        self.assertEqual((self.repo / "misc/dest.md").read_text().count(FACT), 1)

    def archives(self):
        return list((self.repo / ".ingest-archives").glob("*/worktree"))

    def test_sync_work_moves_clean_work_behind_repo_without_archiving(self):
        # 2026-11-30: every delivery left WORK one commit behind with only the catalog in it, and each sync copied the
        # whole wiki into .ingest-archives (361 copies). Clean + behind is moved in place; nothing is retained.
        self.git("worktree", "add", "--detach", str(I.WORK), "HEAD")
        coverage = I.block_contract.freeze(self.repo, ["HEAD"], "USER: synthetic original input")
        I.block_contract.catalog(self.repo, I.WORK, coverage)
        for n in range(2):  # two rounds in a row
            (self.repo / "log.md").write_text(f"# Log\nmain advanced {n}\n")
            head = self.commit(f"main advanced {n}")
            with self.preserve_only():
                I.sync_work()
            self.assertEqual(self.archives(), [])
            self.assertEqual(self.git("rev-parse", "HEAD", cwd=I.WORK), head)
            self.assertEqual(self.git("status", "--porcelain", "--untracked-files=all", "--ignored", cwd=I.WORK), "")
            self.assertEqual((I.WORK / "log.md").read_text(), f"# Log\nmain advanced {n}\n")
        self.assertFalse((self.repo / ".ingest-archives").exists())

    def test_sync_work_after_delivered_pass_does_not_archive(self):
        # A delivered pass: WORK's commit reached REPO as a cherry-pick (new sha), REPO then moves on.
        with patch.object(I, "runner", return_value=self.move_model):
            self.assertEqual(I.model_pass("deliver then sync", "split", engine="fake", kind="restructure"), "changed")
        (self.repo / "log.md").write_text("# Log\nsomeone else\n")
        head = self.commit("someone else")
        with self.preserve_only():
            I.sync_work()
            I.sync_work()
        self.assertEqual(self.archives(), [])
        self.assertEqual(self.git("rev-parse", "HEAD", cwd=I.WORK), head)
        self.assertFalse((I.WORK / I.block_contract.CATALOG).exists())

    def test_sync_work_still_archives_undelivered_work(self):
        cases = {
            "tracked edit": lambda: (I.WORK / "misc/source.md").write_text(PAGE + FACT + "- unaccepted\n"),
            "untracked file": lambda: (I.WORK / "partial.md").write_text("killed turn bytes\n"),
            "other ignored file": lambda: (I.WORK / ".ingest-work/fix.py").write_text("print(1)\n"),
            "undelivered empty commit": lambda: self.git("commit", "-q", "--allow-empty", "-m", "progress only",
                                                         cwd=I.WORK),
            "cherry-pick in progress": lambda: Path(self.git("rev-parse", "--absolute-git-dir", cwd=I.WORK),
                                                    "CHERRY_PICK_HEAD").write_text(self.git("rev-parse", "HEAD") + "\n"),
        }
        for n, (name, leave) in enumerate(cases.items(), 1):
            with self.subTest(name):
                I.sync_work()
                before = len(self.archives())
                (I.WORK / ".ingest-work").mkdir(exist_ok=True)
                leave()
                # REPO moves on, with an unrelated empty commit that must not stand in for WORK's
                self.git("commit", "-q", "--allow-empty", "-m", f"main empty {n}")
                with self.preserve_only():
                    I.sync_work()
                self.assertEqual(len(self.archives()), before + 1, name)
                self.assertEqual(self.git("rev-parse", "HEAD", cwd=I.WORK), self.git("rev-parse", "HEAD"))

    def test_crashed_pass_retains_evidence_and_advances_offset_only_after_delivery(self):
        checkpoint = [dict(id="crashed-session", start=0, end=123)]
        original = "USER: preserve this exact frozen input"
        def crash(*args, **kwargs):
            (I.WORK / "partial").mkdir()
            (I.WORK / "partial/unfinished.md").write_text("incomplete output\n")
            (I.WORK / "misc/source.md").write_text(PAGE + FACT)
            raise RuntimeError("synthetic interrupted script")
        with self.preserve_only():
            with patch.object(I, "runner", return_value=crash):
                self.assertFalse(I.model_pass("crash and retry", "split", engine="fake", context=original,
                                              kind="restructure", checkpoint=checkpoint))
            archived = next((self.repo / ".ingest-archives").glob("*/worktree"))
            catalog = json.loads((archived / I.block_contract.CATALOG).read_text())
            self.assertEqual((archived / "partial/unfinished.md").read_text(), "incomplete output\n")
            self.assertEqual(catalog["sources"], [self.git("rev-parse", "HEAD")])
            blob = I.block_contract.git(self.repo, "hash-object", "--stdin", data=original.encode()).decode().strip()
            self.assertEqual(self.git("rev-parse", "refs/wiki-ingest/source-inputs/" + blob), blob)
            self.assertEqual(self.git("cat-file", "blob", blob), original)
            db = I.state()
            self.assertEqual(db.execute("select * from ingested").fetchall(), [])
            db.close()
            with patch.object(I, "runner", return_value=self.move_model):
                self.assertEqual(I.model_pass("crash and retry", "split", engine="fake", context=original,
                                              kind="restructure", checkpoint=checkpoint), "changed")
        db = I.state()
        self.assertEqual(db.execute("select offset from ingested where id='crashed-session'").fetchone(), (123,))
        db.close()
        self.assertEqual((self.repo / "misc/source.md").read_text().count(FACT), 1)
        self.assertEqual((self.repo / "misc/dest.md").read_text().count(FACT), 1)

    def test_replacement_failure_keeps_archived_candidate_and_next_sync_recovers(self):
        self.git("worktree", "add", "--detach", str(I.WORK), "HEAD")
        (I.WORK / "partial.md").write_text("not accepted\n")
        original = I.block_contract.git
        def fail_add(repo, *args, **kwargs):
            if args[:2] == ("worktree", "add"):
                raise subprocess.CalledProcessError(1, ["git", *args], stderr=b"synthetic add failure")
            return original(repo, *args, **kwargs)
        with patch.object(I.block_contract, "git", side_effect=fail_add):
            with self.assertRaises(subprocess.CalledProcessError):
                I.discard()
        archived = next((self.repo / ".ingest-archives").glob("*/worktree"))
        self.assertEqual((archived / "partial.md").read_text(), "not accepted\n")
        self.assertFalse(I.WORK.exists())
        with self.preserve_only():
            I.sync_work()
        self.assertEqual(self.git("status", "--porcelain", cwd=I.WORK), "")
        self.assertEqual((archived / "partial.md").read_text(), "not accepted\n")

    def test_legacy_review_pending_resumes_automatically_without_model(self):
        c = I.block_contract
        original = "USER: replace synthetic allocation with 23 units"
        (self.repo / "misc/source.md").write_text(PAGE + FACT, encoding="utf-8")
        self.commit("single original")
        I.sync_work()
        coverage = c.freeze(self.repo, ["HEAD"], original)
        row = next(iter(c.inventory(self.repo, coverage["sources"])[0].values()))
        coverage["plan"]["updates"] = [dict(block=row["id"], to=row["path"], section=row["section"],
                                                   text="- synthetic allocation: 23 units",
                                                   source=dict(line=1, quote=original), reason="explicit user update")]
        with (I.WORK / "misc/source.md").open("a", encoding="utf-8") as f:
            f.write("- new fact in legacy candidate\n")
        checkpoint = [dict(id="legacy-session", start=0, end=123)]
        key = c.digest(["legacy update", "ingest", checkpoint])
        I.save_block_candidate("legacy update", coverage, key, "review", checkpoint)
        with patch.object(I, "runner", side_effect=AssertionError("reuse legacy candidate")):
            self.assertEqual(I.model_pass("legacy update", "update", context=original, engine="fake",
                                          checkpoint=checkpoint), "changed")
        self.assertIn("new fact in legacy candidate", (self.repo / "misc/source.md").read_text())
        # Changing the live setting cannot retroactively require a receipt for a delivered auto update.
        with patch.dict(I.CFG, fact_update_review=True):
            db = I.state()
            self.assertEqual(db.execute("select offset from ingested where id='legacy-session'").fetchone(), (123,))
            db.close()

    def test_auto_update_still_rejects_forged_provenance_and_pure_split_updates(self):
        c = I.block_contract
        coverage = c.freeze(self.repo, ["HEAD"], "USER: exact replacement")
        coverage["review_required"] = False
        row = next(iter(c.inventory(self.repo, coverage["sources"])[0].values()))
        intent = dict(block=row["id"], to=row["path"], section=row["section"], text="- new value",
                      source=dict(line=1, quote="fabricated source"), reason="explicit update")
        coverage["plan"]["updates"] = [intent]
        with self.assertRaisesRegex(ValueError, "exact frozen transcript"):
            c.render(self.repo, coverage, c.working_tree(self.repo), "ingest")
        intent["source"]["quote"] = "USER: exact replacement"
        with self.assertRaisesRegex(ValueError, "pure split"):
            c.render(self.repo, coverage, c.working_tree(self.repo), "restructure")

    def test_upstream_restate_delivers_with_original_blocks_in_history(self):
        def restate(root, **kwargs):
            self.assertTrue(callable(kwargs["ask"]))
            (root / "misc/source.md").write_text(PAGE + "- synthetic current summary\n## 历史\n" + FACT + FACT)
            self.git("add", "-A", cwd=root)
            self.git("commit", "-qm", "synthetic restate", cwd=root)
            return True, "synthetic restated page", {}
        with patch.object(I, "WIKI", I.WORK), patch.object(I.restate, "restate", side_effect=restate):
            I.restate_pass()
        self.assertIn("synthetic current summary", (self.repo / "misc/source.md").read_text())
        self.assertEqual((self.repo / "misc/source.md").read_text().count(FACT), 2)

    def test_program_callback_can_relocate_exact_blocks_but_not_rewrite_them(self):
        def apply(answer):
            (I.WORK / "misc/dest.md").write_text(PAGE + FACT + FACT, encoding="utf-8")
            (I.WORK / "misc/source.md").write_text(PAGE, encoding="utf-8")
            with (I.WORK / "misc/README.md").open("a", encoding="utf-8") as f:
                f.write("- [dest](dest.md) — scripted destination\n")
            return ""
        with patch.object(I, "runner", return_value=lambda *a, **k: (True, "synthetic grouping", 0)):
            self.assertEqual(I.model_pass("scripted move", "group", engine="fake", kind="restructure", apply=apply), "changed")
        self.assertEqual((self.repo / "misc/dest.md").read_text(encoding="utf-8").count(FACT), 2)

    def test_reflect_lesson_refresh_and_evidence_pass_block_coverage(self):
        # #2126：11-27/28 反思把满 7 天的效果行从「未验证」刷成「暂算管用」、给已有经验加再犯证据，
        # 都是程序原地改块；没登记时整晚被「no declared searchable destination」扣住。
        lessons = ("- 经验：先查后说（场景：synthetic）\n  - 效果（截至 11-20）：11-19 记下不满 7 天，未验证\n  - 11-19 synthetic 证据一\n"
                   "- 经验：交前自己再看一遍（场景：synthetic）\n  - 效果（截至 11-20）：11-19 记下不满 7 天，未验证\n  - 11-19 synthetic 证据二\n")
        (self.repo / "misc/lessons.md").write_text(PAGE + lessons, encoding="utf-8")
        with (self.repo / "misc/README.md").open("a", encoding="utf-8") as f:
            f.write("- [lessons](lessons.md) — synthetic lessons\n")
        self.commit("synthetic lessons")
        fill = lambda x: str(x or "")
        def apply(answer):
            I.lesson_write([{"同": "交前自己再看一遍", "来源": "synthetic 证据三"}], "2026-11-28", fill)
            with (I.WORK / "log.md").open("a", encoding="utf-8") as f:
                f.write("- synthetic reflect\n")
            return ""
        pages = lambda root=None: [I.WIKI / "misc/lessons.md"]
        with patch.object(I, "lesson_pages", pages), \
                patch.object(I, "runner", return_value=lambda *a, **k: (True, "synthetic reflect", 0)):
            self.assertEqual(I.model_pass("reflect 2026-11-28", "reflect", engine="fake", kind="reflect", apply=apply), "changed")
        text = (self.repo / "misc/lessons.md").read_text(encoding="utf-8")
        self.assertIn("11-19 记下后满 7 天没再记到同类错，暂算管用", text)
        self.assertIn("11-19 记下后又犯 1 次（11-28）", text)
        self.assertIn("  - 11-28 synthetic 证据三", text)
        self.assertIn("- 效果（截至 11-20）：11-19 记下不满 7 天，未验证", text.split("## 历史")[1])  # 旧效果行进历史
        coverage = I.block_contract.from_message(self.git("show", "-s", "--format=%B", "HEAD"))
        self.assertEqual(len(coverage["plan"]["edits"]), 2)

    def test_program_edit_that_drops_an_old_line_is_not_recorded(self):
        c = I.block_contract
        (self.repo / "misc/source.md").write_text(PAGE + "- 经验：synthetic\n  - 旧证据\n", encoding="utf-8")
        self.commit("synthetic lesson")
        coverage = c.freeze(self.repo, ["HEAD"])
        (self.repo / "misc/source.md").write_text(PAGE + "- 经验：synthetic\n  - 新证据\n", encoding="utf-8")
        files = c.working_tree(self.repo)
        coverage["plan"] = c.scripted_moves(self.repo, coverage, files, edits=[
            ("misc/source.md", "- 经验：synthetic\n  - 旧证据", "- 经验：synthetic\n  - 新证据")])
        self.assertNotIn("edits", coverage["plan"])
        self.assertTrue(any("no declared searchable destination" in e for e in c.check(self.repo, coverage, files, "reflect")))
        # 手写一条丢了旧行的 edit 也过不了 check
        row = next(iter(c.inventory(self.repo, coverage["sources"])[0].values()))
        coverage["plan"]["edits"] = [dict(block=row["id"], to="misc/source.md", section="## 关键事实",
                                          text="- 经验：synthetic\n  - 新证据")]
        self.assertRaises(ValueError, c.check, self.repo, coverage, files, "reflect")

    def test_review_receipt_becomes_invalid_when_main_advances(self):
        c = I.block_contract
        coverage = c.freeze(self.repo, ["HEAD"], "USER: synthetic replacement")
        row = next(iter(c.inventory(self.repo, coverage["sources"])[0].values()))
        coverage["plan"]["updates"] = [dict(block=row["id"], to=row["path"], section=row["section"],
                                              text="- replacement synthetic fact", source=dict(line=1, quote="USER: synthetic replacement"),
                                              reason="synthetic explicit update")]
        files = c.render(self.repo, coverage, c.working_tree(self.repo), "ingest")
        key = c.review_key(coverage, files, "ingest")
        receipt = c.review_path(self.repo, key)
        receipt.parent.mkdir(parents=True)
        receipt.write_text(json.dumps(dict(subject=key, reviewer="synthetic reviewer", reason="fixture only")), encoding="utf-8")
        self.assertTrue(c.reviewed(self.repo, coverage, files, "ingest"))
        (self.repo / "log.md").write_text("# Log\n- new main entry\n", encoding="utf-8")
        self.commit("main advanced after review")
        coverage["sources"] = c.freeze(self.repo, coverage["sources"] + ["HEAD"])["sources"]
        self.assertFalse(c.reviewed(self.repo, coverage, files, "ingest"))

    def test_saved_program_fix_applies_the_corrected_answer(self):
        def apply(answer):
            if answer != "complete grouping":
                return "incomplete synthetic grouping"
            (I.WORK / "log.md").write_text("# Log\n- completed grouping\n", encoding="utf-8")
            return ""
        with patch.object(I, "runner", return_value=lambda *a, **k: (True, "incomplete", 0)):
            self.assertFalse(I.model_pass("saved program", "group", engine="fake", apply=apply))
        with patch.object(I, "runner", return_value=lambda *a, **k: (True, "complete grouping", 0)):
            self.assertEqual(I.model_pass("saved program", "group", engine="fake", apply=apply), "changed")
        self.assertIn("completed grouping", (self.repo / "log.md").read_text(encoding="utf-8"))

    def test_acceptance_preserves_original_long_block_bytes(self):
        long_fact = "- " + "synthetic original words " * 200 + "\n"
        (self.repo / "misc/source.md").write_text(PAGE + long_fact, encoding="utf-8")
        self.commit("long original source")
        self.assertEqual(I.acceptance(), "")
        self.assertEqual((self.repo / "misc/source.md").read_text(encoding="utf-8"), PAGE + long_fact)

    def test_partial_checkpoint_recovers_before_final_offset(self):
        partial = [dict(id="chunk-session", start=0, end=123, chunk="synthetic complete record", part=1)]
        with patch.object(I, "runner", return_value=self.move_model):
            self.assertEqual(I.model_pass("partial fixture", "move", engine="fake", checkpoint=partial), "changed")
        db = I.state()
        self.assertEqual(db.execute("select * from ingested").fetchall(), [])
        self.assertEqual(db.execute("select part from pending_parts").fetchone(), (1,))
        with patch.object(I, "runner", return_value=lambda *a, **k: (True, "no further edits", 0)):
            self.assertEqual(I.model_pass("final fixture", "append", engine="fake",
                                          checkpoint=[dict(id="chunk-session", start=0, end=123)]), "changed")
        db.close()
        db = I.state()
        self.assertEqual(db.execute("select offset from ingested").fetchone(), (123,))
        self.assertEqual(db.execute("select * from pending_parts").fetchall(), [])
        db.close()

    def test_deliver_stash_conflict_on_deleted_page_rolls_back_cleanly(self):
        facts = [f"- synthetic rule {i}: keep split pages focused on topic {i}\n" for i in range(6)]
        old_page = self.repo / "misc/old_page.md"
        old_page.write_text(PAGE + "".join(facts), encoding="utf-8")
        other_page = self.repo / "misc/other.md"
        other_page.write_text(PAGE + "- unrelated baseline\n", encoding="utf-8")
        (self.repo / "misc/README.md").write_text(
            "# Misc\n- [source](source.md) — synthetic source\n- [old_page](old_page.md) — old page\n- [other](other.md) — other\n",
            encoding="utf-8",
        )
        before = self.commit("page to split")

        old_edit = PAGE + "".join(facts[:5]) + "- uncommitted hand edit replacing last line\n"
        other_edit = PAGE + "- unrelated baseline\n- uncommitted hand edit on other\n"
        old_page.write_text(old_edit, encoding="utf-8")
        other_page.write_text(other_edit, encoding="utf-8")
        untracked = self.repo / "misc/untracked.txt"
        untracked.write_text("keep untracked\n", encoding="utf-8")

        def split_model(instruction, stdin="", label="?", context=None):
            c = I.block_contract
            catalog = json.loads((I.WORK / c.CATALOG).read_text(encoding="utf-8"))
            rows = [r for r in catalog["blocks"] if r["path"] == "misc/old_page.md"]
            (I.WORK / "misc/part1.md").write_text(PAGE, encoding="utf-8")
            (I.WORK / "misc/part2.md").write_text(PAGE, encoding="utf-8")
            (I.WORK / "misc/part3.md").write_text(PAGE, encoding="utf-8")
            (I.WORK / "misc/old_page.md").unlink()
            (I.WORK / "misc/README.md").write_text(
                "# Misc\n- [source](source.md) — synthetic source\n- [other](other.md) — other\n"
                "- [part1](part1.md) — part 1\n- [part2](part2.md) — part 2\n- [part3](part3.md) — part 3\n",
                encoding="utf-8",
            )
            targets = ["misc/part1.md", "misc/part1.md", "misc/part2.md", "misc/part2.md", "misc/part3.md", "misc/part3.md"]
            plan = dict(moves=[dict(block=row["ref"], to=to, section="## 关键事实") for row, to in zip(rows, targets)],
                        updates=[])
            return True, c.PLAN_PREFIX + json.dumps(plan), 0

        with patch.object(I, "runner", return_value=split_model):
            self.assertIs(I.model_pass("split deleted page", "split", engine="fake", kind="restructure"), False)

        self.assertEqual(self.git("rev-parse", "HEAD"), before)
        self.assertEqual(self.git("ls-files", "-u"), "")
        self.assertEqual(self.git("stash", "list"), "")
        self.assertFalse((self.repo / ".git" / I.PICKING).exists())
        self.assertFalse((self.repo / "misc/part1.md").exists())
        self.assertFalse((self.repo / "misc/part2.md").exists())
        self.assertFalse((self.repo / "misc/part3.md").exists())
        self.assertEqual(old_page.read_text(encoding="utf-8"), old_edit)
        self.assertEqual(other_page.read_text(encoding="utf-8"), other_edit)
        self.assertEqual(untracked.read_text(encoding="utf-8"), "keep untracked\n")
        self.assertIn("NOT DELIVERED", I.LOG.read_text(encoding="utf-8"))

    def test_deliver_stash_conflict_with_rename_and_delete_rolls_back_cleanly(self):
        fact_a = "- synthetic alpha rule: keep each topic focused\n"
        fact_b = "- synthetic beta rule: split oversized pages\n"
        old_page = self.repo / "misc/旧页面.md"
        old_page.write_text(PAGE + fact_a + fact_b, encoding="utf-8")
        rename_src = self.repo / "misc/rename_src.md"
        rename_src.write_text(PAGE + "- line 1\n- line 2\n- line 3\n- line 4\n", encoding="utf-8")
        other_page = self.repo / "misc/other.md"
        other_page.write_text(PAGE + "- unrelated baseline\n", encoding="utf-8")
        (self.repo / "misc/README.md").write_text(
            "# Misc\n- [source](source.md) — synthetic source\n- [旧页面](旧页面.md) — old page\n"
            "- [rename_src](rename_src.md) — rename source\n- [other](other.md) — other\n",
            encoding="utf-8",
        )
        before = self.commit("split and rename fixture")

        I.sync_work()
        c = I.block_contract
        coverage = c.freeze(self.repo, ["HEAD"])
        coverage["kind"] = "restructure"
        (I.WORK / "misc/旧页面.md").unlink()
        (I.WORK / "misc/part1.md").write_text(PAGE + fact_a, encoding="utf-8")
        (I.WORK / "misc/part2.md").write_text(PAGE + fact_b, encoding="utf-8")
        (I.WORK / "misc/rename_src.md").rename(I.WORK / "misc/rename_dst.md")
        (I.WORK / "misc/README.md").write_text(
            "# Misc\n- [source](source.md) — synthetic source\n- [part1](part1.md) — part 1\n"
            "- [part2](part2.md) — part 2\n- [rename_dst](rename_dst.md) — rename dest\n- [other](other.md) — other\n",
            encoding="utf-8",
        )
        coverage["plan"] = c.scripted_moves(self.repo, coverage, c.working_tree(I.WORK))
        I.git("add", "-A", cwd=I.WORK)
        I.git("commit", "-qm", "split and rename\n\n" + c.TRAILER + c.canonical(coverage), cwd=I.WORK)

        old_edit = PAGE + fact_a + fact_b + "- uncommitted hand edit on old page\n"
        rename_edit = PAGE + "- line 1\n- uncommitted hand edit on rename\n- line 3\n- line 4\n"
        other_edit = PAGE + "- unrelated baseline\n- uncommitted hand edit on other\n"
        old_page.write_text(old_edit, encoding="utf-8")
        rename_src.write_text(rename_edit, encoding="utf-8")
        other_page.write_text(other_edit, encoding="utf-8")

        self.assertEqual(I.deliver("split-and-rename"), [])
        self.assertEqual(self.git("rev-parse", "HEAD"), before)
        self.assertEqual(self.git("ls-files", "-u"), "")
        self.assertEqual(self.git("stash", "list"), "")
        self.assertFalse((self.repo / ".git" / I.PICKING).exists())
        self.assertFalse((self.repo / "misc/part1.md").exists())
        self.assertFalse((self.repo / "misc/part2.md").exists())
        self.assertFalse((self.repo / "misc/rename_dst.md").exists())
        self.assertEqual(old_page.read_text(encoding="utf-8"), old_edit)
        self.assertEqual(rename_src.read_text(encoding="utf-8"), rename_edit)
        self.assertEqual(other_page.read_text(encoding="utf-8"), other_edit)
        self.assertIn("NOT DELIVERED", I.LOG.read_text(encoding="utf-8"))

    def test_acceptance_allows_non_rename_deletion_of_non_ascii_page(self):
        facts = [f"- synthetic rule {i}: keep split pages focused on topic {i}\n" for i in range(6)]
        old_page = self.repo / "misc/旧页面.md"
        old_page.write_text(PAGE + "".join(facts), encoding="utf-8")
        (self.repo / "misc/README.md").write_text(
            "# Misc\n- [source](source.md) — synthetic source\n- [旧页面](旧页面.md) — old page\n",
            encoding="utf-8",
        )
        self.commit("non-ascii page to split")
        self.git("config", "core.quotepath", "true")

        def split_model(instruction, stdin="", label="?", context=None):
            c = I.block_contract
            catalog = json.loads((I.WORK / c.CATALOG).read_text(encoding="utf-8"))
            rows = [r for r in catalog["blocks"] if r["path"] == "misc/旧页面.md"]
            (I.WORK / "misc/part1.md").write_text(PAGE, encoding="utf-8")
            (I.WORK / "misc/part2.md").write_text(PAGE, encoding="utf-8")
            (I.WORK / "misc/part3.md").write_text(PAGE, encoding="utf-8")
            (I.WORK / "misc/旧页面.md").unlink()
            (I.WORK / "misc/README.md").write_text(
                "# Misc\n- [source](source.md) — synthetic source\n"
                "- [part1](part1.md) — part 1\n- [part2](part2.md) — part 2\n- [part3](part3.md) — part 3\n",
                encoding="utf-8",
            )
            targets = ["misc/part1.md", "misc/part1.md", "misc/part2.md", "misc/part2.md", "misc/part3.md", "misc/part3.md"]
            plan = dict(moves=[dict(block=row["ref"], to=to, section="## 关键事实") for row, to in zip(rows, targets)],
                        updates=[])
            return True, c.PLAN_PREFIX + json.dumps(plan), 0

        with patch.object(I, "runner", return_value=split_model):
            self.assertEqual(I.model_pass("split non-ascii page", "split", engine="fake", kind="restructure"), "changed")

        self.assertFalse(old_page.exists())
        self.assertTrue((self.repo / "misc/part1.md").exists())
        self.assertTrue((self.repo / "misc/part2.md").exists())
        self.assertTrue((self.repo / "misc/part3.md").exists())

        # Direct acceptance checks on non-ASCII paths: conflict markers and R9 reporting stay unquoted.
        with patch.object(I, "WIKI", self.repo):
            (self.repo / "misc/part1.md").write_text(PAGE + "<<<<<<< HEAD\n", encoding="utf-8")
            (self.repo / "misc/非页面.txt").write_text("outside wiki\n", encoding="utf-8")
            errs = I.acceptance(kind="restructure")
            self.assertIn("R9:", errs)
            self.assertIn("misc/非页面.txt", errs)
            self.assertIn("unresolved conflict markers: misc/part1.md", errs)
            (self.repo / "misc/注释冲突.md").write_text(PAGE + "<<<<<<< ours\n", encoding="utf-8")
            errs2 = I.acceptance(kind="restructure")
            self.assertIn("misc/注释冲突.md", errs2)

    def test_quotepath_off_in_other_wiki_checks(self):
        self.git("config", "core.quotepath", "true")
        (self.repo / "中文域").mkdir()
        reflect = self.repo / "中文域/daily-reflection.md"
        reflect.write_text(PAGE + "- 2026-12-01 反思\n  - 钱：无\n", encoding="utf-8")
        (self.repo / "中文域/README.md").write_text(
            "# 中文域\n- [daily-reflection](daily-reflection.md) — reflect\n",
            encoding="utf-8",
        )
        (self.repo / "MEMORY.md").write_text(
            "- [misc](misc/README.md) — fixtures\n- [中文域](中文域/README.md) — non-ascii domain\n",
            encoding="utf-8",
        )
        self.commit("add non-ascii domain reflect page")

        # added_diff / pack_misquotes should emit unquoted +++ b/中文域/daily-reflection.md headers and read old_files.
        reflect.write_text(PAGE + "- 2026-12-01 反思\n  - 钱：无\n- 2026-12-02 反思\n  - 钱：消费 $99\n", encoding="utf-8")
        diff_out = I.added_diff("HEAD", (I.REFLECT_PAGES, I.DREAM_PAGES))
        self.assertIn("+++ b/中文域/daily-reflection.md", diff_out)
        self.assertIn("$99", I.pack_misquotes("今日数据无金额"))

        # compress_check should report unquoted untracked non-ASCII filename.
        (self.repo / "misc/未跟踪页.md").write_text(PAGE, encoding="utf-8")
        self.assertIn("misc/未跟踪页.md", I.compress_check(["misc/source.md"]))
        (self.repo / "misc/未跟踪页.md").unlink()



class ArchiveRotation(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp(dir=ARTIFACTS))
        self.addCleanup(subprocess.run, ["rm", "-rf", str(self.root)])
        self.repo = self.root / "wiki"
        self.transcripts = self.root / "transcripts"
        self.transcripts.mkdir()
        (self.repo / "misc").mkdir(parents=True)
        (self.repo / "MEMORY.md").write_text("- [misc](misc/README.md) — fixtures\n", encoding="utf-8")
        (self.repo / "misc/README.md").write_text("# Misc\n- [source](source.md) — synthetic source\n", encoding="utf-8")
        (self.repo / "misc/source.md").write_text(PAGE + FACT, encoding="utf-8")
        (self.repo / "log.md").write_text("# Log\n", encoding="utf-8")
        (self.repo / ".gitignore").write_text(".ingest*\n__pycache__/\n", encoding="utf-8")
        (self.repo / "config.json").write_text(json.dumps({"transcripts": str(self.transcripts)}), encoding="utf-8")
        self.git("init", "-q")
        self.git("config", "user.name", "Synthetic Fixture")
        self.git("config", "user.email", "fixture@example.invalid")
        self.git("add", "-A")
        self.git("commit", "-qm", "synthetic baseline")
        self.patches = patch.multiple(
            I, create=True, REPO=self.repo, WIKI=self.repo, WORK=self.repo / ".ingest-work",
            HOME=self.repo, STATE=self.root / "state.sqlite", LOG=self.root / "run.log",
            LOCK=self.repo / ".ingest.lock", ARCHIVE_RETENTION_HOURS=24,
        )
        self.patches.start()
        self.addCleanup(self.patches.stop)

    def git(self, *args, cwd=None):
        return subprocess.run(["git", *args], cwd=cwd or self.repo, check=True,
                              capture_output=True, text=True).stdout.strip()

    def _make_archived_worktree(self, dirty=False, age_hours=0, locked=False, extra_sibling=False):
        I.sync_work()
        if dirty:
            (I.WORK / "misc/source.md").write_text(PAGE + FACT + "- dirty rejected\n", encoding="utf-8")
            (I.WORK / "untracked.md").write_text("untracked\n", encoding="utf-8")
        head = self.git("rev-parse", "HEAD")
        before = set(self.archives_now())
        I.replace_work(head)
        archived, = set(self.archives_now()) - before
        if extra_sibling:
            (archived.parent / "keep-sibling.txt").write_text("do not delete parent\n", encoding="utf-8")
        if age_hours:  # back-date the stamp replace_work() wrote into the wrapper name
            stamp, rest = archived.parent.name.split("-", 1)
            older = archived.parent.with_name(f"{int(stamp) - int(age_hours * 3600)}-{rest}")
            older.mkdir()
            self.git("worktree", "move", str(archived), str(older / "worktree"))
            for leftover in archived.parent.iterdir():
                leftover.rename(older / leftover.name)
            archived.parent.rmdir()
            archived = older / "worktree"
        if locked:
            self.git("worktree", "lock", str(archived))
        return archived

    def archives_now(self):
        return list((self.repo / ".ingest-archives").glob("*/worktree"))

    def test_archive_age_counts_from_archiving_not_from_work_creation(self):
        # WORK made 48h ago, archived just now: the archive is fresh and survives this round's cleanup,
        # whether or not this Git's `worktree move` rewrites .git (it did not before 2.48).
        I.sync_work()
        (I.WORK / "untracked.md").write_text("candidate\n", encoding="utf-8")
        old = time.time() - 48 * 3600
        for p in (I.WORK, I.WORK / ".git", I.WORK / "untracked.md"):
            os.utime(p, (old, old))
        real_move = I.block_contract.git

        def move_keeping_mtimes(cwd, *args):
            out = real_move(cwd, *args)
            if args[:2] == ("worktree", "move"):
                os.utime(Path(args[3]) / ".git", (old, old))
                os.utime(Path(args[3]), (old, old))
            return out
        with patch.object(I.block_contract, "git", move_keeping_mtimes):
            I.replace_work(self.git("rev-parse", "HEAD"))
        archived, = self.archives_now()
        summary = I.clean_archives(auto=True)
        self.assertEqual(summary["removed"], 0)
        self.assertEqual(summary["kept_recent"], 1)
        self.assertTrue((archived / "untracked.md").exists())
        # A day later it is expired by the same stamp.
        self.assertEqual(I.clean_archives(now=time.time() + 25 * 3600)["removed"], 1)
        self.assertFalse(archived.parent.exists())

    def _run_cli(self, *args):
        env = {
            **os.environ,
            "WIKI_DIR": str(self.repo),
            "WIKI_BRIDGE_CONFIG": str(self.root / "missing.toml"),
            "AGENT_SESSIONS_DIR": str(self.root / "sessions"),
            "HOME": str(self.root / "home"),
        }
        (self.root / "home").mkdir(exist_ok=True)
        return subprocess.run(
            [sys.executable, "-X", "utf8", "-I", str(Path(I.__file__).resolve()), *args],
            env=env, capture_output=True, text=True, timeout=60,
        )

    def test_clean_archives_removes_expired_dirty_and_protects_recent_locked_and_non_worktrees(self):
        old_dirty = self._make_archived_worktree(dirty=True, age_hours=48)
        old_clean_with_sibling = self._make_archived_worktree(dirty=False, age_hours=48, extra_sibling=True)
        recent = self._make_archived_worktree(dirty=True, age_hours=2)
        locked_old = self._make_archived_worktree(dirty=True, age_hours=72, locked=True)
        reviews_dir = self.repo / ".ingest-archives" / "block-reviews"
        reviews_dir.mkdir(parents=True)
        receipt = reviews_dir / "receipt.json"
        receipt.write_text('{"ok": true}\n', encoding="utf-8")
        biz_dir = self.repo / ".ingest-archives" / "853-unregistered-tooling" / "workflow"
        biz_dir.mkdir(parents=True)
        biz_file = biz_dir / "state.txt"
        biz_file.write_text("keep me\n", encoding="utf-8")
        outside_wt = self.root / "outside-wt"
        self.git("worktree", "add", "--detach", str(outside_wt), "HEAD")

        # 1) --dry-run inspects without deleting anything
        dry = self._run_cli("--clean-archives", "--dry-run")
        self.assertEqual(dry.returncode, 0, dry.stderr)
        dry_summary = json.loads(dry.stdout.strip())
        self.assertEqual(dry_summary["would_remove"], 2)
        self.assertEqual(dry_summary["kept_recent"], 1)
        self.assertEqual(dry_summary["kept_locked"], 1)
        self.assertEqual(dry_summary["skipped_non_worktree"], 2)
        self.assertTrue(old_dirty.exists())
        self.assertTrue(old_clean_with_sibling.exists())

        # 2) Held .ingest.lock refuses cleanup cleanly
        lock_file = self.repo / ".ingest.lock"
        holder = subprocess.Popen(
            [sys.executable, "-c",
             "import fcntl, sys, time; f=open(sys.argv[1],'w'); fcntl.flock(f, fcntl.LOCK_EX); print('locked', flush=True); sys.stdin.read()",
             str(lock_file)],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
        )
        try:
            self.assertEqual(holder.stdout.readline().strip(), "locked")
            blocked = self._run_cli("--clean-archives")
            self.assertEqual(blocked.returncode, 1)
            self.assertIn("holds", blocked.stderr)
            self.assertTrue(old_dirty.exists())
        finally:
            holder.stdin.close()
            holder.stdout.close()
            holder.wait(timeout=10)

        # 3) Real run removes expired worktrees (including dirty) & empty wrapper, protects everything else
        res = self._run_cli("--clean-archives")
        self.assertEqual(res.returncode, 0, res.stderr)
        summary = json.loads(res.stdout.strip())
        self.assertEqual(summary["removed"], 2)
        self.assertEqual(summary["kept_recent"], 1)
        self.assertEqual(summary["kept_locked"], 1)
        self.assertEqual(summary["skipped_non_worktree"], 2)
        self.assertEqual(summary["failed"], 0)
        self.assertFalse(old_dirty.exists())
        self.assertFalse(old_dirty.parent.exists())
        self.assertFalse(old_clean_with_sibling.exists())
        self.assertTrue((old_clean_with_sibling.parent / "keep-sibling.txt").exists())
        self.assertTrue(recent.exists())
        self.assertTrue(locked_old.exists())
        self.assertTrue(receipt.exists())
        self.assertTrue(biz_file.exists())
        self.assertTrue(outside_wt.exists())

        # 4) Idempotent on repeat run
        again = self._run_cli("--clean-archives")
        self.assertEqual(again.returncode, 0, again.stderr)
        again_summary = json.loads(again.stdout.strip())
        self.assertEqual(again_summary["removed"], 0)
        self.assertEqual(again_summary["kept_recent"], 1)
        self.assertEqual(again_summary["kept_locked"], 1)
        self.assertEqual(again_summary["skipped_non_worktree"], 3)  # sibling wrapper dir + block-reviews + 853

    def test_clean_archives_isolates_single_item_failure_and_prunes_stale(self):
        old1 = self._make_archived_worktree(age_hours=48)
        old2 = self._make_archived_worktree(age_hours=48)
        real_run = subprocess.run

        def fail_first(cmd, *args, **kwargs):
            if cmd[:3] == ["git", "worktree", "remove"] and str(old1.resolve()) in cmd:
                return subprocess.CompletedProcess(cmd, 1, "", "synthetic permission failure")
            return real_run(cmd, *args, **kwargs)

        with patch.object(I.subprocess, "run", side_effect=fail_first):
            summary = I.clean_archives()
        self.assertEqual(summary["failed"], 1)
        self.assertEqual(summary["removed"], 1)
        self.assertTrue(old1.exists())
        self.assertFalse(old2.exists())

        # Prunable worktree (deleted manually on disk) gets pruned cleanly
        subprocess.run(["rm", "-rf", str(old1)], check=True)
        pruned_summary = I.clean_archives()
        self.assertEqual(pruned_summary["pruned"], 1)
        self.assertEqual(pruned_summary["failed"], 0)
        self.assertFalse(old1.parent.exists())

    def test_pending_auto_rotates_expired_archives(self):
        old_wt = self._make_archived_worktree(dirty=True, age_hours=48)
        recent_wt = self._make_archived_worktree(dirty=False, age_hours=1)
        res = self._run_cli("--pending")
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertFalse(old_wt.exists())
        self.assertTrue(recent_wt.exists())

    def test_retention_config_and_cli_override_validation(self):
        wt_36h = self._make_archived_worktree(age_hours=36)
        (self.repo / "config.json").write_text(json.dumps({"transcripts": str(self.transcripts), "archive_retention_hours": 48}))
        kept = self._run_cli("--clean-archives")
        self.assertEqual(kept.returncode, 0, kept.stderr)
        self.assertEqual(json.loads(kept.stdout.strip())["kept_recent"], 1)
        self.assertTrue(wt_36h.exists())

        override = self._run_cli("--clean-archives", "--max-age-hours", "12")
        self.assertEqual(override.returncode, 0, override.stderr)
        self.assertEqual(json.loads(override.stdout.strip())["removed"], 1)
        self.assertFalse(wt_36h.exists())

        (self.repo / "config.json").write_text(json.dumps({"transcripts": str(self.transcripts), "archive_retention_hours": -1}))
        bad_cfg = self._run_cli("--clean-archives")
        self.assertNotEqual(bad_cfg.returncode, 0)
        self.assertIn("archive_retention_hours", bad_cfg.stderr)


if __name__ == "__main__":
    unittest.main()
