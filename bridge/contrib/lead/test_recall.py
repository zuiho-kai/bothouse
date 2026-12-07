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

    def _sc(self, d, cards, kind="改代码"):
        # 假成绩单模块：只借 CARDS/_recs/KINDS/ask，不碰线上数据、不调模型
        from types import SimpleNamespace as NS
        f = Path(d) / "scorecards.jsonl"
        f.write_text("".join(json.dumps(c, ensure_ascii=False) + "\n" for c in cards), encoding="utf-8")
        def recs(path):
            return [json.loads(x) for x in Path(path).read_text(encoding="utf-8").splitlines()]
        def ask(prompt, label):
            if isinstance(kind, Exception):
                raise kind
            return {"kind": kind}
        return NS(CARDS=f, _recs=recs, KINDS=["改代码", "文案", "其他"], ask=ask)

    def test_lessons_group_same_kind_by_step_with_quote_and_id(self):
        # #2339：按同类、最近被纠正过的几件，按步骤汇总，每步一两句原话和那件活的编号；别的类、没被纠正过的不进
        cards = [
            {"id": 1, "kind": "改代码", "accepted": "2026-12-01 10:00:00", "corrections": [{"said": "说过要的", "step": "漏项"}]},
            {"id": 2, "kind": "改代码", "accepted": "2026-12-02 10:00:00", "corrections": [{"said": "说过要的", "step": "漏项"}, {"said": "太长看不懂", "step": "汇报看不懂"}]},
            {"id": 3, "kind": "文案", "accepted": "2026-12-03 10:00:00", "corrections": [{"said": "太人机", "step": "成品质量"}]},
            {"id": 4, "kind": "改代码", "accepted": "2026-12-03 11:00:00", "corrections": []},
        ]
        with tempfile.TemporaryDirectory() as d, patch.object(recall, "_scorecard", return_value=self._sc(d, cards)):
            kind, rows = recall.lessons("# 交接\n## 用户原话\n改看门\n## 总目标\n改看门\n")
        self.assertEqual(kind, "改代码")
        self.assertEqual(rows, ["〔漏项〕#2「说过要的」", "〔汇报看不懂〕#2「太长看不懂」"])  # 同一句只列一次，归最新那件
        out = recall.render_lessons(kind, rows)
        self.assertIn("## " + recall.LESSON_SECTION, out)
        self.assertNotIn("太人机", out)

    def test_lessons_none_and_failure_are_written_differently(self):
        notes = "# 交接\n## 用户原话\n改\n## 总目标\n改\n"
        cards = [{"id": 3, "kind": "文案", "accepted": "2026-12-03 10:00:00", "corrections": [{"said": "太人机", "step": "成品质量"}]}]
        with tempfile.TemporaryDirectory() as d, patch.object(recall, "_scorecard", return_value=self._sc(d, cards)):
            self.assertIn(recall.LESSON_NONE, recall.render_lessons(*recall.lessons(notes)))
        with tempfile.TemporaryDirectory() as d, patch.object(recall, "_scorecard", return_value=self._sc(d, cards, kind="其他")):
            self.assertEqual(recall.lessons(notes)[1], [])  # 归不到具体类：不推
        with tempfile.TemporaryDirectory() as d, patch.object(recall, "_scorecard", return_value=self._sc(d, cards, kind=OSError("HTTP 429"))):
            with self.assertRaises(OSError):
                recall.lessons(notes)

    def test_lessons_failure_is_written_as_not_checked_and_retried(self):
        # 归类调不成：照实写「没查成（原因）」不写「没查到」；下次 start_lessons 删掉整节重查；不影响文件里别的节
        with tempfile.TemporaryDirectory() as d:
            path = Path(d) / "n.md"
            path.write_text("# 交接\n## 用户原话\n改\n## 总目标\n改\n", encoding="utf-8")
            with patch.object(recall, "lessons", side_effect=OSError("HTTP 429")):
                block = recall.finish_lessons(recall.start_lessons(path), path)
            self.assertIn(recall.LESSON_FAIL, block)
            self.assertNotIn(recall.LESSON_NONE, block)
            with patch.object(recall, "lessons", return_value=("改代码", ["〔漏项〕#2「说过要的」"])):
                again = recall.finish_lessons(recall.start_lessons(path), path)
            text = path.read_text(encoding="utf-8")
            self.assertIn("说过要的", again)
            self.assertNotIn(recall.LESSON_FAIL, text)
            self.assertEqual(text.count("## " + recall.LESSON_SECTION), 1)
            self.assertIsNone(recall.start_lessons(path))  # 已有查成的节：不重查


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
