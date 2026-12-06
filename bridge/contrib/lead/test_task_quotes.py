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

    def add(self, minutes, text, role="user", latest=True, author="alice"):
        stamp = self.now - dt.timedelta(minutes=minutes)
        content = (f'[bothouse sender_id={author} sender_name="{author}"]\n（最新，回这条）\n' + text
                   if role == "user" and latest else text)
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

    def test_shortened_bridge_reply_includes_the_original_task(self):
        self.add(40, "Fix the export button")
        answer = "I can preserve the label and keep the exported file compatible. " * 3
        self.add(39, answer, role="assistant")
        self.add(20, "Check another page")
        self.add(19, "Done.", role="assistant")
        self.add(2, f"[replying to lead: {answer[:80]}（你自己的上一条，已在上文）]\nDo that")
        self.assertEqual(self.words(), ["Fix the export button", "Do that"])

    def test_reply_on_later_message_of_batch_includes_the_original_task(self):
        self.add(40, "Fix the export button")
        self.add(39, "I can preserve the label.", role="assistant")
        self.add(20, "Check another page")
        self.add(19, "Done.", role="assistant")
        self.add(3, "One more detail")
        self.add(2, "[replying to lead: I can preserve the label.]\nDo that")
        self.assertEqual(self.words(), ["Fix the export button", "One more detail", "Do that"])

    def test_sender_label_recovers_batch_without_live_or_backend_transcript(self):
        content = ('[Chat identity: type=group platform=discord]\n（频道里你上次看到之后的消息）\n'
                   f'[{self.now - dt.timedelta(minutes=3):%H:%M}，3 分钟前] alice: First request\n'
                   '\n（最新，回这条）\nalice：Keep <@123> visible')
        self.add(1, content, latest=False)
        self.assertEqual(self.words(), ["First request", "Keep <@123> visible"])

    def test_sender_header_disambiguates_repeated_short_text(self):
        self.add(20, "Yes", author="bob")
        self.add(19, "Recorded.", role="assistant")
        content = (f'[bothouse sender_id=alice sender_name="alice"]\n'
                   '（频道里你上次看到之后的消息）\n'
                   f'[{self.now - dt.timedelta(minutes=3):%H:%M}，3 分钟前] alice: First request\n'
                   '\n（最新，回这条）\nYes')
        self.add(1, content, latest=False)
        self.assertEqual(self.words(), ["First request", "Yes"])

    def test_message_id_recovers_author_despite_mention_replacement(self):
        content = ('[Message IDs: current=m2]\n（频道里你上次看到之后的消息）\n'
                   f'[{self.now - dt.timedelta(minutes=3):%H:%M}，3 分钟前] alice: First request\n'
                   '\n（最新，回这条）\nKeep <@123> visible')
        self.add(1, content, latest=False)
        self.live_mock.return_value = [{"id": "m2", "author_name": "alice", "author_id": "alice",
                                       "content": "Keep @helper visible"}]
        self.assertEqual(self.words(), ["First request", "Keep <@123> visible"])

    def test_unknown_sender_does_not_inherit_a_named_neighbour(self):
        content = ('（频道里你上次看到之后的消息）\n'
                   f'[{self.now - dt.timedelta(minutes=3):%H:%M}，3 分钟前] bob: Other request\n'
                   '\n（最新，回这条）\nCurrent request')
        self.add(1, content, latest=False)
        self.assertEqual(self.words(), ["Current request"])

    def test_two_unknown_senders_are_not_assumed_to_be_the_same_person(self):
        self.add(3, "First unknown")
        self.add(1, "Second unknown")
        for message in self.messages:
            message["content"] = message["content"].split("\n", 1)[1]
        self.assertEqual(self.words(), ["Second unknown"])

    def test_live_steering_stops_at_other_author_or_bot(self):
        for author, bot in (("bob", False), ("helper", True)):
            with self.subTest(author=author):
                self.messages = []
                self.add(4, "Fix the export button")
                self.live_mock.return_value = [
                    {"time": (self.now - dt.timedelta(minutes=3)).isoformat(),
                     "author_name": author, "author_id": author, "content": "Another topic", "is_bot": bot},
                    {"time": (self.now - dt.timedelta(minutes=2)).isoformat(),
                     "author_name": "alice", "author_id": "alice", "content": "Later topic"},
                ]
                self.assertEqual(self.words(), ["Fix the export button"])

    def test_chinese_reply_preserves_brackets_in_user_body(self):
        text = "[回复 helper：Card [ready]] Keep [this] label"
        self.assertEqual(wsh._said.own_words(text), "Keep [this] label")

    def test_truncated_reply_with_unclosed_inner_bracket_keeps_body(self):
        for quoted in ("[replying to lead: A [long（你自己的上一条，已在上文）]\n",
                       "[回复 helper：A [long…] "):
            self.assertEqual(wsh._said.own_words(quoted + "Keep [this] label"), "Keep [this] label")

    def test_group_reply_does_not_treat_quote_author_as_sender_label(self):
        content = ('[Chat identity: type=group platform=discord]\n'
                   '（最新，回这条）\n[回复 helper：Card [ready]] Keep [this] label')
        self.add(1, content, latest=False)
        self.assertEqual(self.words(), ["Keep [this] label"])

    def test_explicit_leap_day_selection_uses_a_real_year(self):
        self.now = dt.datetime(2024, 2, 29, 12, 1).astimezone()
        self.add(1, "Leap day requirement")
        self.add(0, "Scheduled check\n\n[系统定时消息，不是用户发的]", latest=False)
        with patch.object(_task_quotes.dt, "datetime", wraps=dt.datetime) as clock:
            clock.now.return_value = self.now
            self.assertEqual(self.words("02-29 12:00"), ["Leap day requirement"])
            clock.now.return_value = self.now.replace(year=2025, month=3, day=1)
            self.assertEqual(self.words("02-29 12:00"), ["Leap day requirement"])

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

    def test_live_copy_with_leading_mention_is_the_same_message(self):
        # #2407：12-05 16:40 同一条消息频道历史带「@Claude橘 」、会话记录不带，交接里成了两条原话
        self.add(4, "你帮我梳理一下流程")
        self.live_mock.return_value = [
            {"time": (self.now - dt.timedelta(minutes=4) + dt.timedelta(seconds=20)).isoformat(),
             "author_name": "alice", "content": "@Claude橘 你帮我梳理一下流程"},
            {"time": (self.now - dt.timedelta(minutes=4) + dt.timedelta(seconds=30)).isoformat(),
             "author_name": "alice", "content": "<@1472561359660253256> 你帮我梳理一下流程"},
        ]
        self.assertEqual(self.words(), ["你帮我梳理一下流程"])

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
