import importlib.util
import unittest
import json
import tempfile
from pathlib import Path
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('_recall', Path(__file__).with_name('_recall.py'))
recall = importlib.util.module_from_spec(spec)
spec.loader.exec_module(recall)


class RecallTests(unittest.TestCase):
    def test_model_failure_is_not_reported_as_nothing_found(self):
        # #1492：挑片段的模型失败（recall.tsv 11-01～11-12 有 66 次：有片段、0 条、花费 0），交接里却写「没搜到」，
        # 干活的人当成用户没定过；返工再交活也不重搜
        notes = "# 交接：x\n## 用户原话\n改看门\n## 总目标\n改看门\n"
        with tempfile.TemporaryDirectory() as d:
            path = Path(d) / "n.md"
            path.write_text(notes, encoding="utf-8")
            with patch.object(recall, 'keywords', return_value=['看门']), patch.object(recall, 'gather', return_value=[('wiki', '看门续期改成十分钟')]), \
                    patch.object(recall, 'claude', return_value=("", 0)), patch.object(recall, '_log'):
                recall.append_to(str(path))
            text = path.read_text(encoding="utf-8")
            self.assertNotIn(recall.NONE_LINE, text)
            self.assertIn("没搜成", text)
            with patch.object(recall, 'keywords', return_value=['看门']), patch.object(recall, 'gather', return_value=[('wiki', '看门续期改成十分钟')]), \
                    patch.object(recall, 'claude', return_value=('["用户定过：看门十分钟"]', 0.01)), patch.object(recall, '_log'):
                recall.append_to(str(path))
            text = path.read_text(encoding="utf-8")
            self.assertIn("用户定过：看门十分钟", text)
            self.assertNotIn("没搜成", text)
            self.assertEqual(text.count(recall.SECTION), 1)

    def test_one_failing_source_keeps_the_others(self):
        # #1492：频道那一路抛错，wiki 已回来的命中也跟着丢了，交接里整节没有
        hit = [('wiki a.md:1', '用户定过：看门十分钟')]
        with patch.object(recall, 'channel_hits', side_effect=ValueError('bad transcript')), \
                patch.object(recall, 'wiki_hits', return_value=hit), patch.object(recall, 'session_ids', return_value=[]):
            self.assertEqual(recall.gather(['看门'], '2026-11-01T04:00:00'), hit)

    def test_gather_includes_attributed_channel_feedback(self):
        rows = [('频道 彩虹猫 @discord:1 caihongmao/s1 2026-11-01 02:48', '【队友原话：彩虹猫】ASCII 架构图太土，不要用字符图')]
        with patch.object(recall, 'channel_hits', return_value=rows, create=True), patch.object(recall, 'wiki_hits', return_value=[]), patch.object(recall, 'session_ids', return_value=[]):
            self.assertEqual(recall.gather(['架构图'], '2026-11-01T04:00:00'), rows)

    def test_session_ids_reads_index_newest_first_capped(self):
        # #2062：原先调 sessions.py search 不设上限，每次跑满 20 秒被掐、一条没拿到；改成只读索引取 id，按最近排、限量
        import sqlite3
        with tempfile.TemporaryDirectory() as d:
            db = sqlite3.connect(Path(d) / "index-v2.sqlite")
            db.execute("create table sessions (id text primary key, mtime real)")
            db.execute("create virtual table docs using fts5(id unindexed, text, tokenize='trigram')")
            for i in range(5):
                db.execute("insert into sessions values (?, ?)", (f"s{i}", i))
                db.execute("insert into docs values (?, ?)", (f"s{i}", "用户说交接太慢 ws-handoff" if i != 2 else "无关"))
            db.commit(); db.close()
            with patch.object(recall, 'SESSIONS', Path(d) / "sessions.py"), patch.object(recall, 'SESSION_CAP', 2):
                self.assertEqual(recall.session_ids("ws-handoff"), [("s4", "ws-handoff"), ("s3", "ws-handoff")])
                self.assertEqual(recall.session_ids("交接"), [("s4", "交接"), ("s3", "交接")])
                self.assertEqual(recall.session_ids("没有的词"), [])
        with patch.object(recall, 'SESSIONS', Path("/nonexistent/sessions.py")):
            self.assertEqual(recall.session_ids("交接"), [])

    def test_channel_filters_time_system_and_preserves_author(self):
        records = [
            ('2026-11-01T11:48:00.74905+09:00', '彩虹猫', 'ASCII 架构图太土', 'discord:1', 'caihongmao/s1'),
            ('2026-11-01T02:49:00Z', '用户:张三', '不要这种架构图', 'discord:1', 'maomao/s1'),
            ('2026-11-01T02:49:00Z', '用户/系统', '[Bridge] 架构图', 'discord:1', 'maomao/s1'),
            ('2026-11-01T02:49:00Z', '彩虹猫', '⏰ 架构图定时提醒', 'discord:1', 'caihongmao/s1'),
            ('2026-11-01T05:00:00Z', '龙娘', '未来的架构图', 'discord:1', 'longniang/s1'),
        ]
        with patch.object(recall, 'channel_records', return_value=iter(records)):
            rows = recall.channel_hits(['架构图'], '2026-11-01T04:00:00Z')
        self.assertEqual(len(rows), 2)
        self.assertIn('彩虹猫', rows[0][0])
        self.assertIn('【队友原话：彩虹猫】', rows[0][1])
        self.assertIn('【用户原话：用户:张三】', rows[1][1])
        self.assertIn('不是用户定案', recall.PICK_SYSTEM)

    def test_chanlog_reads_bot_history_and_append_keeps_attribution(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            (root / 'sessions').mkdir()
            (root / 'sessions' / 'caihongmao_test.json').write_text(json.dumps({
                'user_sessions': {'discord:1': ['s1']},
                'sessions': {'s1': {'history': [
                    {'role': 'assistant', 'timestamp': '2026-11-01T02:48:00Z', 'content': 'ASCII 架构图太土'},
                    {'role': 'user', 'timestamp': '2026-11-01T02:49:00Z', 'content': '[Bridge] 架构图系统注入'},
                ]}},
            }))
            with patch.dict(recall.channel_records.__globals__, {'DATA': root}):
                rows = recall.channel_hits(['架构图'], '2026-11-01T04:00:00Z')
            self.assertEqual(len(rows), 1)
            self.assertIn('caihongmao/s1', rows[0][0])
            notes = root / 'handoff.md'
            notes.write_text('# 总目标\n换架构图\n')
            with patch.object(recall, 'old_decisions', return_value=['队友意见（彩虹猫）：' + rows[0][1] + '——' + rows[0][0]]):
                recall.append_to(notes)
                self.assertIsNone(recall.append_to(notes))
            self.assertIn('队友意见（彩虹猫）', notes.read_text())
            self.assertEqual(notes.read_text().count('## ' + recall.SECTION), 1)

    def test_model_error_is_not_written_as_nothing_found(self):
        # #1492 P3：小模型超时/出错时不能写「没搜到」；照实写「没搜成（原因）」，下次 append_to 删掉重搜
        import subprocess
        with tempfile.TemporaryDirectory() as d:
            notes = Path(d) / 'handoff.md'
            notes.write_text('# 用户原话\n改「架构图」\n\n# 总目标\n换架构图\n')
            boom = subprocess.TimeoutExpired('claude', 20)
            with patch.object(recall.subprocess, 'run', side_effect=boom), \
                 patch.object(recall, 'gather', return_value=[('~/wiki/a.md:1', '用户定：架构图用 HTML')]), \
                 patch.object(recall, '_log'):
                block = recall.append_to(notes)
            self.assertNotIn(recall.NONE_LINE, block)
            self.assertIn(recall.FAIL_LINE, block)
            self.assertIn('超过', block)
            with patch.object(recall, 'old_decisions', return_value=['用户定：架构图用 HTML——~/wiki/a.md:1']):
                again = recall.append_to(notes)
            text = notes.read_text()
            self.assertIn('架构图用 HTML', again)
            self.assertNotIn(recall.FAIL_LINE, text)
            self.assertEqual(text.count('## ' + recall.SECTION), 1)

    def test_claude_ex_counts_exit_code_and_is_error(self):
        from types import SimpleNamespace as NS
        for rc, out in ((1, '{"result": "x"}'), (0, '{"is_error": true, "result": "rate limit"}'), (0, 'oops')):
            with patch.object(recall.subprocess, 'run', return_value=NS(returncode=rc, stdout=out)):
                txt, _, err = recall.claude_ex('s', 'p')
            self.assertEqual(txt, '')
            self.assertTrue(err, out)
        with patch.object(recall.subprocess, 'run', return_value=NS(returncode=0, stdout='{"result": " ok "}')):
            self.assertEqual(recall.claude_ex('s', 'p'), ('ok', 0, ''))


if __name__ == '__main__':
    unittest.main()


class RepeatsTask(unittest.TestCase):
    """#2407：旧定案里不收本次原话本身。"""

    def test_drops_rows_quoting_this_task(self):
        _recall = recall
        task = "- 12-05 16:50「你给个高层的升维的根因化的解决方案，思考一下，然后sub审核」\n- 12-05 23:12「然后接着做」"
        self.assertTrue(_recall.repeats_task("用户定：「你给个高层的升维的根因化的解决方案，思考一下，然后sub审核」——来源：本次用户原话 12-05 16:50", task))
        self.assertTrue(_recall.repeats_task("用户定：「然后接着做」的续做指令——来源：本次用户原话 12-05 23:12", task))
        self.assertTrue(_recall.repeats_task("用户定：「你给个高层的升维的根因化的解决方案」——来源：x.md:3", task))
        self.assertFalse(_recall.repeats_task("用户定：「你要区分现象和根因，去解决根因」——来源：~/wiki/a.md:16", task))
