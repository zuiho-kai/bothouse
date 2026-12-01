"""Task selection and the isolated handoff CLI share the same source records."""
import datetime as dt
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import _task_quotes
from test_raw_handoff import wsh, _source


class TaskQuotesTest(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp())
        self.now = dt.datetime.now().astimezone().replace(second=0, microsecond=0)
        self.messages = []
        self.env = patch.dict(os.environ, {
            "CC_DATA_DIR": str(self.root / "data"), "CC_PROJECT": "proj",
            "CC_SESSION_KEY": "test:42", "HOME": str(self.root),
        })
        self.env.start()
        self.addCleanup(self.env.stop)
        self.live = patch.object(_task_quotes, "_live_history", return_value=[])
        self.live_mock = self.live.start()
        self.addCleanup(self.live.stop)
        self.transcripts = patch.object(_source, "_transcript_names", return_value={})
        self.transcripts.start()
        self.addCleanup(self.transcripts.stop)

    def add(self, minutes, text, role="user", latest=True):
        stamp = self.now - dt.timedelta(minutes=minutes)
        content = "（最新，回这条）\n" + text if role == "user" and latest else text
        self.messages.append({"timestamp": stamp.isoformat(), "role": role, "content": content})
        return stamp

    def save(self):
        folder = self.root / "data/sessions"
        folder.mkdir(parents=True, exist_ok=True)
        (folder / "proj_test.json").write_text(json.dumps({
            "user_sessions": {"test:42": ["s1"]},
            "sessions": {"s1": {"history": self.messages}},
        }), encoding="utf-8")

    def select(self, *stamps):
        self.save()
        return _task_quotes.select("test:42", "proj", stamps)

    def words(self, *stamps):
        return [text for _, _, text in self.select(*stamps)[0]]

    def test_selects_current_task_and_reports_other_messages_as_background(self):
        self.add(60, "Check a different page")
        self.add(59, "Completed the check.", role="assistant")
        self.add(2, "Fix the export button")
        selected, start, omitted = self.select()
        self.assertEqual([t for _, _, t in selected], ["Fix the export button"])
        self.assertEqual([t for _, _, t in omitted], ["Check a different page"])
        self.assertLess(start, self.now - dt.timedelta(hours=2))

    def test_contiguous_user_batch_has_no_time_cutoff(self):
        self.add(240, "Fix the export button")
        self.add(2, "Keep its label")
        self.assertEqual(self.words(), ["Fix the export button", "Keep its label"])

    def test_context_batch_uses_the_same_author_and_stops_at_a_bot(self):
        content = ("（频道里你上次看到之后的消息）\n"
                   f"[{self.now - dt.timedelta(minutes=4):%H:%M}，4 分钟前] helper（bot）: Previous task\n"
                   f"[{self.now - dt.timedelta(minutes=3):%H:%M}，3 分钟前] alice: First request\n"
                   "\n（最新，回这条）\nSecond request")
        self.add(1, content, latest=False)
        self.live_mock.return_value = [{"content": "Second request", "author_name": "alice"}]
        self.assertEqual(self.words(), ["First request", "Second request"])

    def test_answer_to_lead_question_includes_previous_batch(self):
        self.add(20, "Fix the export button")
        self.add(19, "Keep the old label?", role="assistant")
        self.add(2, "Yes")
        self.assertEqual(self.words(), ["Fix the export button", "Yes"])

    def test_reply_to_older_lead_message_includes_its_batch(self):
        self.add(40, "Fix the export button")
        self.add(39, "I can preserve the label.", role="assistant")
        self.add(20, "Check another page")
        self.add(19, "Done.", role="assistant")
        self.add(2, "[replying to lead: I can preserve the label.]\nDo that")
        self.assertEqual(self.words(), ["Fix the export button", "Do that"])

    def test_reply_to_card_does_not_inherit_the_previous_task(self):
        self.add(20, "Previous task")
        self.add(19, "Continue with this?", role="assistant")
        self.add(2, "[replying to helper: Card [status] with text]\nFix this selection")
        self.assertEqual(self.words(), ["Fix this selection"])

    def test_system_turn_requires_explicit_selection(self):
        stamp = self.add(20, "Fix the export button")
        self.add(2, "Scheduled check\n\n[系统定时消息，不是用户发的]", latest=False)
        with self.assertRaisesRegex(ValueError, "--quote"):
            self.select()
        self.assertEqual(self.words(stamp.strftime("%H:%M")), ["Fix the export button"])

    def test_explicit_selection_can_expand_beyond_three_hours(self):
        old = self.add(300, "Earlier requirement")
        self.add(299, "Recorded.", role="assistant")
        self.add(2, "Current request")
        selected, start, _ = self.select(old.strftime("%m-%d %H:%M"))
        self.assertEqual([t for _, _, t in selected], ["Earlier requirement", "Current request"])
        self.assertEqual(start, old)
        with self.assertRaisesRegex(ValueError, "候选"):
            self.select((self.now - dt.timedelta(minutes=10)).strftime("%H:%M"))

    def test_live_history_includes_user_steering_after_turn_start(self):
        self.add(4, "Fix the export button")
        self.live_mock.return_value = [
            {"time": (self.now - dt.timedelta(minutes=3)).isoformat(),
             "author_name": "alice", "content": "[回复 helper：A previous card…] Keep the old label"},
            {"time": (self.now - dt.timedelta(minutes=2)).isoformat(),
             "author_name": "helper", "content": "Acknowledged", "is_bot": True},
        ]
        self.assertEqual(self.words(), ["Fix the export button", "Keep the old label"])

    def test_auto_words_keep_multiline_messages_and_exclude_background(self):
        path = self.root / "handoff-auto-test.md"
        path.write_text("# Task\n## 用户原话\nalice（12-01 10:00，原样）：\nFirst line\nSecond line\n\n"
                        "alice（12-01 10:01，原样）：\nThird line\n", encoding="utf-8")
        Path(_source.dump_path(path)).write_text(
            "### 12-01 09:00 alice\nUnrelated requirement\n\n"
            "# 追加：later\n### 12-01 10:02 alice\nLater correction\n", encoding="utf-8")
        self.assertEqual([t for _, t in _source.user_words(path, include_appended=False)],
                         ["First line\nSecond line", "Third line"])
        self.assertEqual([t for _, t in _source.user_words(path)],
                         ["First line\nSecond line", "Third line", "Later correction"])

    def test_nested_reply_is_stripped_by_bridge_parser(self):
        content = "（最新，回这条）\n[replying to helper: Card [status] with text]\nOnly my request"
        self.assertEqual(_source._split_bridge(content, self.now)[-1][2], "Only my request")

    def test_cli_retains_full_background_and_uses_selected_words_in_checklist(self):
        self.add(60, "Unrelated requirement")
        self.add(59, "Done.", role="assistant")
        message = "Fix export\n## Keep label\n> Keep this quote"
        self.add(2, message)
        self.save()
        from test_ws_handoff_help import HelpTest
        runner = HelpTest()
        result, root, calls, _ = runner.run_help(
            "Fix export", "--short", "修导出按钮", user=message)
        self.assertEqual(result.returncode, 0, result.stderr)
        notes = next((root / "notes").glob("handoff-auto-????-??????.md"))
        self.assertEqual([t for _, t in _source.user_words(notes, include_appended=False)], [message])
        timers = [json.loads(c) for c in calls.read_text().splitlines() if json.loads(c)[:2] == ["timer", "add"]]
        self.assertEqual(len(timers), 1)
        with patch.object(Path, "cwd", return_value=self.root):
            path = wsh.auto_notes("Fix export")
        dump = Path(_source.dump_path(path)).read_text(encoding="utf-8")
        self.assertIn("Unrelated requirement", dump)
        self.assertEqual(wsh._said.rows(path), ["Fix export ## Keep label > Keep this quote"])

    def test_cli_system_turn_accepts_repeated_quote_and_rejects_missing_time(self):
        first = self.add(300, "Earlier requirement")
        second = self.add(2, "Another requirement")
        self.add(1, "Scheduled check\n\n[系统定时消息，不是用户发的]", latest=False)
        from test_ws_handoff_help import HelpTest
        runner = HelpTest()
        result, _, calls, _ = runner.run_help("Fix export", "--short", "修导出按钮", history=self.messages)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("--quote", result.stderr)
        self.assertFalse(calls.exists())
        result, root, _, _ = runner.run_help(
            "Fix export", "--short", "修导出按钮",
            "--quote", first.strftime("%m-%d %H:%M"),
            "--quote", second.strftime("%H:%M"), history=self.messages)
        self.assertEqual(result.returncode, 0, result.stderr)
        notes = next((root / "notes").glob("handoff-auto-????-??????.md"))
        self.assertEqual([t for _, t in _source.user_words(notes, include_appended=False)],
                         ["Earlier requirement", "Another requirement"])
        self.assertIn("Earlier requirement", Path(_source.dump_path(notes)).read_text())
        result, _, calls, _ = runner.run_help(
            "Fix export", "--short", "修导出按钮", "--quote", "25:99", history=self.messages)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("时刻不合法", result.stderr)
        self.assertFalse(calls.exists())


if __name__ == "__main__":
    unittest.main()
