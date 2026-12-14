"""主线红了叫醒弄红它的那件活（修法 1207 第 4 条，#2527）。跑法：python3 -I test_main_red.py
不连网：gh 换成假的；回放 12-07 develop 推送检查的真实记录（gh run list 当晚的输出，字段照抄）。"""
import importlib, json, os, sys, tempfile, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import _main_red as mr  # noqa: E402


def run(sha, at, status, conclusion=''):
    return {'headSha': sha + '0' * (40 - len(sha)), 'createdAt': at, 'status': status, 'conclusion': conclusion,
            'url': f'https://github.com/zuiho-kai/bothouse/actions/runs/{sha}', 'workflowName': 'CoNest checks'}


# 12-07 develop：2810（#2515）合成 11c826ae8 后红，2811、2812、2813 叠着合进去；6a2fcd55e 修绿；2815 的 acd2d4148 又红。
NIGHT = [run('4b37b4ac4', '2026-12-07T11:07:47Z', 'in_progress'),
         run('acd2d4148', '2026-12-07T10:56:47Z', 'completed', 'failure'),
         run('6a2fcd55e', '2026-12-07T10:48:41Z', 'completed', 'success'),
         run('5ec497e0e', '2026-12-07T10:46:17Z', 'completed', 'failure'),
         run('6643625f7', '2026-12-07T10:45:29Z', 'completed', 'failure'),
         run('1102e05e8', '2026-12-07T10:43:05Z', 'completed', 'failure'),
         run('11c826ae8', '2026-12-07T10:39:12Z', 'completed', 'failure'),
         run('2804f256e', '2026-12-07T10:34:29Z', 'completed', 'success')]
PULLS = {'11c826ae8': {'number': 2810, 'title': 'gate: judge 12 rows, lower bar for the user\'s own words (#2515)',
                       'head': {'ref': 'fix/2515-judge16'}, 'html_url': 'https://github.com/zuiho-kai/bothouse/pull/2810'},
         'acd2d4148': {'number': 2815, 'title': 'fix(team): a NO_REPLY turn is not progress (#2503)',
                       'head': {'ref': 'fix/2503-noreply'}, 'html_url': 'https://github.com/zuiho-kai/bothouse/pull/2815'}}


class Judge(unittest.TestCase):
    def test_1944_red_culprit_is_2810(self):
        # 19:46 2813 要合时：最新出结论的是 5ec497e0e（红），往前数到 2804f256e（绿），最早红的是 2810 的 11c826ae8
        s = mr.red_streak(NIGHT[3:])
        self.assertTrue(s['culprit'].startswith('11c826ae8'))
        self.assertTrue(s['latest'].startswith('5ec497e0e'))

    def test_green_after_fix(self):
        self.assertIsNone(mr.red_streak(NIGHT[2:]))

    def test_in_progress_does_not_hide_red(self):
        # 4b37b4ac4 还在跑：主线仍按最新出结论的 acd2d4148 算红，弄红它的是 2815
        s = mr.red_streak(NIGHT)
        self.assertTrue(s['culprit'].startswith('acd2d4148'))

    def test_no_green_in_window_names_nobody(self):
        # 12-07 20:24：排队的轮次把 acd2d4148 挤出窗口，窗口里全是红，不能把 4b37b4ac4 当成弄红的
        s = mr.red_streak([run('4b37b4ac4', '2026-12-07T11:07:47Z', 'completed', 'failure')])
        self.assertIsNone(s['culprit'])
        self.assertFalse(mr.is_fix(s, 'fix: x (#2522)', 'fix/2522-x', ''))

    def test_cancelled_is_no_verdict(self):
        rs = [run('bbbbbbb', '2026-12-07T12:00:00Z', 'completed', 'cancelled')] + NIGHT[2:]
        self.assertIsNone(mr.red_streak(rs))

    def test_fix_exception(self):
        s = {'culprit': 'acd2d4148' + '0' * 31, 'board': 2503, 'pr': {'number': 2815}}
        self.assertTrue(mr.is_fix(s, 'fix(team): restore pet test (#2503)', 'x', ''))
        self.assertTrue(mr.is_fix(s, 'test: pet restart', 'hotfix', 'Fixes #2815'))
        self.assertTrue(mr.is_fix(s, '修 acd2d41 弄红的用例', 'hotfix', ''))
        # 只是提到（回放、引用）不算修它：PR 2823 正文写了「acd2d4148（2815，#2503）再红」
        self.assertFalse(mr.is_fix(s, 'feat: main red (#2527)', 'ws2527-x', '- 回放：acd2d4148（2815，#2503）再红'))
        self.assertFalse(mr.is_fix(s, 'feat: x (#2527)', 'ws2527-x', 'fix typo\nsee #28150'))

    def test_board_id(self):
        self.assertEqual(mr.board_id(PULLS['11c826ae8']['title'], ''), 2515)
        self.assertEqual(mr.board_id('perf: speed up', 'fix/2515-judge16'), 2515)
        self.assertIsNone(mr.board_id('perf: speed up', 'hotfix'))


class BoardMainRed(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp(prefix='main-red-2527-'))
        self.env = {k: os.environ.get(k) for k in ('BOARD_DIR', 'GATE_SETUP_DIR')}
        os.environ['BOARD_DIR'] = str(self.root)
        os.environ['GATE_SETUP_DIR'] = str(self.root)
        import board
        self.board = importlib.reload(board)
        self.saved = (mr.EVID, mr._gh_json)
        mr.EVID = str(self.root / 'evid')
        mr.note_merge('zuiho-kai/bothouse', 'develop')
        self.runs = NIGHT[3:]
        mr._gh_json = self.fake_gh
        self.calls = 0

    def tearDown(self):
        mr.EVID, mr._gh_json = self.saved
        for k, v in self.env.items():
            if v is None:
                os.environ.pop(k, None)
            else:
                os.environ[k] = v

    def fake_gh(self, args):
        self.calls += 1
        if args[0] == 'run':
            return self.runs
        sha = args[1].split('/commits/')[1].split('/')[0]
        return [PULLS[sha[:9]]]

    def write(self, name, items):
        (self.root / name).write_text(''.join(json.dumps(i, ensure_ascii=False) + '\n' for i in items), encoding='utf-8')

    def test_done_task_resumed_once(self):
        # #2515 已交回收口（在 board-done）：用 resume 叫回来；同一个红提交第二轮不再叫
        self.write('board.jsonl', [])
        self.write('board-done.jsonl', [{'id': 2515, 'what': 'judge', 'chat': 'discord:1', 'where': '/x.md'}])
        out = self.board.main_red()
        self.assertEqual(len(out), 1)
        f = out[0].split('\t')
        self.assertEqual(f[:4], ['wake', '2515', 'discord:1', 'resume'])
        self.assertIn('pull/2810', f[4])
        self.assertNotIn('\n', f[4])
        self.assertEqual(self.board.main_red(), [])

    def test_live_task_gets_forward(self):
        self.write('board.jsonl', [{'id': 2515, 'what': 'judge', 'chat': 'discord:1', 'ws': 'discord:9', 'where': '/x.md'}])
        out = self.board.main_red()
        self.assertEqual(out[0].split('\t')[3], 'forward')

    def test_green_clears_then_new_red_wakes_new_task(self):
        self.write('board.jsonl', [{'id': 2515, 'what': 'judge', 'chat': 'discord:1', 'where': '/x.md'},
                                   {'id': 2503, 'what': 'progress', 'chat': 'discord:2', 'where': '/y.md'}])
        self.assertEqual(len(self.board.main_red()), 1)
        self.runs = NIGHT[2:]  # 19:55 绿了
        self.assertEqual(self.board.main_red(), [])
        self.assertFalse(json.loads((self.root / 'main-red.json').read_text()))
        self.runs = NIGHT  # 2815 又弄红
        out = self.board.main_red()
        self.assertEqual(out[0].split('\t')[1], '2503')

    def test_unknown_task_wakes_nobody(self):
        self.write('board.jsonl', [])
        self.assertEqual(self.board.main_red(), [])

    def test_window_without_green_wakes_nobody(self):
        self.write('board.jsonl', [{'id': 2522, 'what': 'x', 'chat': 'discord:1', 'where': '/x.md'}])
        self.runs = [run('4b37b4ac4', '2026-12-07T11:07:47Z', 'completed', 'failure')]
        self.assertEqual(self.board.main_red(), [])

    def test_nothing_watched_no_gh(self):
        os.remove(os.path.join(mr.EVID, 'merges.jsonl'))
        self.assertEqual(self.board.main_red(), [])
        self.assertEqual(self.calls, 0)


if __name__ == '__main__':
    unittest.main()
