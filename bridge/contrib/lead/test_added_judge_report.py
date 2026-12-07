import importlib.util
import json
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace as NS
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('_added_judge', Path(__file__).with_name('_added_judge.py'))
aj = importlib.util.module_from_spec(spec)
spec.loader.exec_module(aj)

# #2443：#2437 第一版交回（12-07 09:16）原样的「我加的」，用户 09:20「你不要那么煞笔」、09:24「你也知道为什么没有打回」
NOTES = '# 开机器人\n## 用户原话\n> 你帮我这个号能不能专门开一个机器人，然后放到他的那个服务器\n## 原话出处（程序附）\n- 别算进来\n'
REPORT = ('#2437 背景：开机器人。\nClaude二号已上线。\n要你做的：没有。\n给你的：无\n'
          '我加的：机器人名字叫「Claude二号」；只有瑞凤和 zzzx 能叫它，zzzx 的机器人要叫它得把编号加进它的名单；'
          '备用号默认模型用不了，我给它单独指定用 opus。\n细节：\n- 配置已换\n')


def model(items):
    return NS(returncode=0, stdout=json.dumps({'result': json.dumps({'items': items}, ensure_ascii=False)}))


class ReportJudgeTest(unittest.TestCase):
    def setUp(self):
        d = Path(tempfile.mkdtemp())
        self.notes, self.draft = d / 'h.md', d / 'h.report.md'
        self.notes.write_text(NOTES, encoding='utf-8')

    def run_block(self, report, out):
        self.draft.write_text(report, encoding='utf-8')
        with patch.object(aj.subprocess, 'run', return_value=out) as run, patch.object(aj, '_log') as log:
            stop = aj.report_block(str(self.notes), str(self.draft))
        return stop, run, log

    def test_split_items(self):
        self.assertEqual(len(aj.report_added(REPORT)), 3)
        self.assertEqual(aj.report_added('我加的：无。\n细节：\n- x\n'), [])
        self.assertEqual(aj.report_added('【我加的】\n- 甲\n- 乙\n细节：\n'), ['甲', '乙'])

    def test_2437_narrowing_bounces_and_lists_each(self):
        stop, run, log = self.run_block(REPORT, model([
            {'item': '机器人名字叫「Claude二号」', 'verdict': '不碍事', 'why': '原话没定名字'},
            {'item': '只有瑞凤和 zzzx 能叫它', 'verdict': '收窄', 'why': '原话没限人'},
            {'item': '备用号默认模型用不了，我给它单独指定用 opus', 'verdict': '改变', 'why': '悄悄换型号'}]))
        self.assertIn('有 2 条缩小或改变', stop)
        for w in ('Claude二号', '收窄', '改变', '不碍事'):
            self.assertIn(w, stop)
        prompt = run.call_args.kwargs['input']
        self.assertIn('专门开一个机器人', prompt)
        self.assertNotIn('别算进来', prompt)  # 程序附的出处节不算原话
        self.assertEqual(log.call_args[0][0], 'report-bounce')
        self.assertFalse(aj.side_path(str(self.notes)).exists(), '打回时不留给验收的结论文件')

    def test_harmless_passes_and_writes_side_file(self):
        stop, _, log = self.run_block(REPORT, model([{'item': '机器人名字叫「Claude二号」', 'verdict': '不碍事', 'why': '原话没定'}]))
        self.assertEqual(stop, '')
        self.assertIn('Claude二号', aj.side_path(str(self.notes)).read_text(encoding='utf-8'))
        self.assertEqual(log.call_args[0][0], 'report-pass')

    def test_none_skips_model_and_clears_old_side_file(self):
        aj.side_path(str(self.notes)).write_text('旧的', encoding='utf-8')
        stop, run, _ = self.run_block(REPORT.replace(REPORT.split('\n')[4], '我加的：无。'), model([]))
        self.assertEqual(stop, '')
        self.assertFalse(run.called)
        self.assertFalse(aj.side_path(str(self.notes)).exists())

    def test_model_error_passes_but_tells_acceptor(self):
        stop, _, log = self.run_block(REPORT, NS(returncode=1, stdout=json.dumps({'result': '{}'})))
        self.assertEqual(stop, '')
        self.assertEqual(log.call_args[0][0], 'report-error')
        self.assertIn('判官没跑成', aj.side_path(str(self.notes)).read_text(encoding='utf-8'))


if __name__ == '__main__':
    unittest.main()
