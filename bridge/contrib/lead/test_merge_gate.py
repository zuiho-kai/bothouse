#!/usr/bin/env -S python3 -I
"""merge-gate（合并前真实入口验证，复盘 10-30 第 4 条）的测试。跑法：python3 -I test_merge_gate.py
不连网：fetch / gh_resolve / reverts 换成假的；登记写进临时目录；退回检查在临时 git 仓库里回放。"""
import importlib.machinery, importlib.util, os, subprocess, sys, tempfile, unittest

HERE = os.path.dirname(os.path.abspath(__file__))
loader = importlib.machinery.SourceFileLoader('merge_gate', os.path.join(HERE, 'merge-gate'))
mg = importlib.util.module_from_spec(importlib.util.spec_from_loader('merge_gate', loader))
loader.exec_module(mg)
REVERTS = mg.reverts


class MemoryGuard(unittest.TestCase):
    def evidence(self, directory, aligned=6):
        import json
        from pathlib import Path
        root = Path(directory) / 'memory' / 'candidate'
        root.mkdir(parents=True)
        (root / 'manifest.json').write_text(json.dumps(dict(base='base', head='candidate')))
        for case in ('continuation', 'recovery', 'isolation'):
            entry = dict(case=case, head='candidate', passed=True, entry='isolated bridge')
            (root / f'{case}.json').write_text(json.dumps(entry))
            (root / f'{case}.log').write_text('received')
        (root / 'live').mkdir()
        rows = [dict(t=str(i), key='k', bot='b', live=['x'], replay=['x'] if i < aligned else []) for i in range(10)]
        (root / 'live' / 'real10.json').write_text(json.dumps(rows))
        sample = dict(program='ctxsvc.py md5:test', alignment=aligned, recorded_at='2026-12-14 16:00:59')
        (root / 'live' / 'sample.json').write_text(json.dumps(sample))
        return root

    def test_delivery_pr_reports_but_does_not_block_on_misaligned_ruler(self):
        # #3389 这类只动投递/上下文组装的 PR：量尺绝对对齐只有 6/10 也照收，只要 base→head 没退步、入口三件过。
        import json
        from unittest.mock import patch
        gate = mg._memory_gate
        self.assertEqual(gate.surface(['bridge/core/context_delivery.go']), 'delivery')
        with tempfile.TemporaryDirectory() as directory:
            root = self.evidence(directory, aligned=6)
            def sample(hit):
                return ({'real': 6, 'wiki': hit}, {1: {'src': 'human', 'hit': {gate.STAGE: hit}}}, {}, {})
            with patch.object(gate, 'scores', side_effect=[sample(1), sample(1)]):
                self.assertIsNone(gate.guard(directory, 'base', 'candidate', None, 'delivery'))
            saved = json.loads((root / 'comparison.json').read_text())
            self.assertEqual(saved['real_alignment'], 6)
            self.assertEqual(saved['blocked'], [])
            self.assertIn('未校准', saved['real_alignment_note'])

    def test_retrieval_pr_requires_aligned_sample(self):
        # 动检索/排序/查询拼接的 PR：样本录制程序的重放对不上当时线上推送（6/10）就拦；8/10 才收。
        from unittest.mock import patch
        gate = mg._memory_gate
        self.assertEqual(gate.surface(['bridge/contrib/gate/wiki_search.py']), 'retrieval')
        with tempfile.TemporaryDirectory() as directory:
            self.evidence(directory, aligned=6)
            def sample(hit):
                return ({'real': 6, 'wiki': hit}, {1: {'src': 'human', 'hit': {gate.STAGE: hit}}}, {}, {})
            with patch.object(gate, 'scores', side_effect=[sample(1), sample(1)]):
                self.assertIn('量尺未对齐线上 6/10',
                              gate.guard(directory, 'base', 'candidate', None, 'retrieval'))
        with tempfile.TemporaryDirectory() as directory:
            self.evidence(directory, aligned=8)
            def sample(hit):
                return ({'real': 8, 'wiki': hit}, {1: {'src': 'human', 'hit': {gate.STAGE: hit}}}, {}, {})
            with patch.object(gate, 'scores', side_effect=[sample(1), sample(1)]):
                self.assertIsNone(gate.guard(directory, 'base', 'candidate', None, 'retrieval'))

    def test_ctxsvc_surface_classifies_by_changed_function(self):
        # ctxsvc.py 同时装检索和投递：改在组装函数算 delivery，改在检索函数算 retrieval。
        gate = mg._memory_gate
        base = 'def context(req):\n    pass\n\ndef memory_query(text):\n    pass\n'
        delivery = 'def context(req):\n    board = 1\n    pass\n\ndef memory_query(text):\n    pass\n'
        retrieval = 'def context(req):\n    pass\n\ndef memory_query(text):\n    q = 1\n    pass\n'
        self.assertEqual(gate.ctxsvc_surface('@@ -1,0 +2,1 @@\n+    board = 1\n', base, delivery), 'delivery')
        self.assertEqual(gate.ctxsvc_surface('@@ -4,0 +5,1 @@\n+    q = 1\n', base, retrieval), 'retrieval')

    def test_missing_and_regressed_samples_block_promotion(self):
        from unittest.mock import patch
        gate = mg._memory_gate
        with tempfile.TemporaryDirectory() as directory:
            self.assertTrue(gate.guard(directory, 'base', 'candidate'))
            self.evidence(directory, aligned=8)
            def sample(hit):
                return ({'real': 8, 'wiki': hit}, {1: {'src': 'human', 'hit': {gate.STAGE: hit}}}, {}, {})
            with patch.object(gate, 'scores', side_effect=[sample(1), sample(0)]):
                self.assertIn('wiki', gate.guard(directory, 'base', 'candidate'))
            with patch.object(gate, 'scores', side_effect=[sample(1), sample(1)]):
                self.assertIsNone(gate.guard(directory, 'base', 'candidate'))
            self.assertTrue(gate.guard(directory, 'other', 'candidate'))
            with patch.object(gate, 'scores', side_effect=[sample(1), sample(1)]):
                self.assertIsNone(gate.guard(directory, 'moved', 'rebased', lambda b, h: (b, h) == ('base', 'candidate')))
            self.assertTrue(gate.guard(directory, 'moved', 'rebased', lambda b, h: False))

SHA = 'fbf006ef5a679e3687dc3b051e0f68445939fe5e'
PRS = {('gitcode', 'openJiuwen/jiuwenswarm', 9279): ('0.2.8', SHA, False),
       ('gitcode', 'openJiuwen/jiuwenswarm', 9300): ('develop', SHA, False),
       ('github', 'Kuddev/bothouse', 12): ('release/0.2', SHA, False)}


class Args:
    def __init__(self, **kw):
        self.__dict__.update(kw)


class MergeGate(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix='mergegate-test.')
        mg.EVID = os.path.join(self.tmp, 'evid')
        mg.fetch = lambda h, r, n: PRS[(h, r, n)]
        mg.gh_resolve = lambda repo, sel, cwd: ('github', 'Kuddev/bothouse', 12)
        mg.reverts = lambda repo, n, cwd=None: None
        mg.main_red = lambda repo, n: None
        self.shot = os.path.join(self.tmp, 'real-login.png')
        open(self.shot, 'wb').write(b'png')

    def guard(self, cmd):
        try:
            mg.cmd_guard(Args(cmd=cmd, cwd=None))
        except SystemExit as e:
            return e.code
        return 0

    def record(self, pr='gitcode:openJiuwen/jiuwenswarm!9279', commit=None, login='华为真账号登录', proof=None):
        mg.cmd_record(Args(pr=pr, commit=commit, login=login, entry='桌面版', proof=proof or [self.shot]))

    def test_9279_merge_blocked_without_evidence(self):
        # 原事故：!9279 只有假登录态对比，就要进 0.2.8
        url = 'https://api.gitcode.com/api/v5/repos/openJiuwen/jiuwenswarm/pulls/9279/merge'
        self.assertEqual(self.guard(f'curl -X PUT -H "PRIVATE-TOKEN: $T" {url}'), 1)
        self.record()
        self.assertEqual(self.guard(f'curl -X PUT {url}'), 0)

    def test_new_commit_needs_new_evidence(self):
        self.record(commit='a36fbfa42')  # 旧提交验过
        self.assertIsNotNone(mg.check('gitcode', 'openJiuwen/jiuwenswarm', 9279))
        self.record(commit=SHA[:9])
        self.assertIsNone(mg.check('gitcode', 'openJiuwen/jiuwenswarm', 9279))

    def test_fake_login_and_missing_proof_refused(self):
        with self.assertRaises(SystemExit):
            self.record(login='假登录态对比')
        with self.assertRaises(SystemExit):
            self.record(proof=[os.path.join(self.tmp, 'nope.png')])
        self.record()
        os.remove(self.shot)  # 截图被删了，登记不再算
        self.assertIsNotNone(mg.check('gitcode', 'openJiuwen/jiuwenswarm', 9279))

    def test_non_release_branch_not_checked(self):
        self.assertEqual(self.guard('curl -X PUT https://api.gitcode.com/api/v5/repos/openJiuwen/jiuwenswarm/pulls/9300/merge'), 0)

    def test_create_release_pr_must_be_draft(self):
        u = 'https://api.gitcode.com/api/v5/repos/openJiuwen/jiuwenswarm/pulls'
        self.assertEqual(self.guard(f"""curl -X POST {u} -d '{{"base": "0.2.8", "head": "zuiho:fix"}}'"""), 1)
        self.assertEqual(self.guard(f"""curl -X POST {u} -d '{{"base": "0.2.8", "draft": true}}'"""), 0)
        self.assertEqual(self.guard(f"""curl -X POST {u} -d '{{"base": "develop"}}'"""), 0)
        # 转非草稿要验证
        self.assertEqual(self.guard(f"""curl -X PATCH {u}/9279 -d '{{"draft": false}}'"""), 1)

    def test_approve_comment_checked(self):
        u = 'https://api.gitcode.com/api/v5/repos/openJiuwen/jiuwenswarm/pulls/9279/comments'
        self.assertEqual(self.guard(f"""curl -X POST {u} -d '{{"body": "/lgtm"}}'"""), 1)
        self.assertEqual(self.guard(f"""curl -X POST {u} -d '{{"body": "截图已补"}}'"""), 0)

    def test_unknown_number_blocked(self):
        self.assertEqual(self.guard('curl -X PUT "https://api.gitcode.com/api/v5/repos/openJiuwen/jiuwenswarm/pulls/$N/merge"'), 1)

    def test_gh_pr_merge(self):
        self.assertEqual(mg.gh_merges(f'cd x && gh pr merge 12 --squash -R Kuddev/bothouse --match-head-commit {SHA}', None),
                         [('Kuddev/bothouse', '12', SHA, False)])
        self.assertEqual(self.guard(f'gh pr merge 12 --squash --match-head-commit {SHA}'), 1)
        self.record(pr='github:Kuddev/bothouse#12')
        self.assertEqual(self.guard(f'gh pr merge 12 --squash --match-head-commit={SHA}'), 0)

    def test_gh_merge_must_pin_reviewed_head(self):
        # 原事故：#2414 审完后作者又推了新提交，合进 develop 的不是审过的内容
        mg.gh_resolve = lambda repo, sel, cwd: ('github', 'Kuddev/bothouse', 2414)
        reviewed, pushed = 'a' * 40, 'b' * 40
        mg.fetch = lambda h, r, n: ('develop', pushed, False)
        self.assertEqual(self.guard('gh pr merge 2414 --squash -R Kuddev/bothouse'), 1)  # 没钉
        self.assertEqual(self.guard('gh pr merge 2414 --squash --match-head-commit aaaaaaa'), 1)  # 短 sha
        self.assertEqual(self.guard(f'gh pr merge 2414 --squash --match-head-commit {reviewed}'), 1)  # 头变了
        self.assertIn('重新复审', mg.pinned('github', 'Kuddev/bothouse', 2414, reviewed))
        self.assertEqual(self.guard(f'gh pr merge 2414 --squash --match-head-commit {pushed}'), 0)  # 重审后用新 sha
        self.assertEqual(self.guard('gh pr merge 2414 --disable-auto'), 0)

    def test_release_pattern(self):
        for b in ('0.2.8', 'v1.2', 'release/0.3'):
            self.assertTrue(mg.RELEASE.match(b), b)
        for b in ('develop', 'main', 'fix/0.2.8-x'):
            self.assertFalse(mg.RELEASE.match(b), b)


class Reverts(unittest.TestCase):
    """#2206 的事故：分支 reset --soft 到已含 #2205 的 develop 再提交，旧工作区把 #2205 原样删了。"""

    def git(self, *a):
        return subprocess.run(['git', '-C', self.d, *a], capture_output=True, text=True, check=True).stdout.strip()

    def write(self, name, text):
        with open(os.path.join(self.d, name), 'w') as f:
            f.write(text)

    def commit(self, msg):
        self.git('add', '-A')
        self.git('-c', 'user.name=t', '-c', 'user.email=t@t', 'commit', '-qm', msg)
        return self.git('rev-parse', 'HEAD')

    def setUp(self):
        self.d = tempfile.mkdtemp(prefix='mergegate-git.')
        self.git('init', '-q', '-b', 'develop')
        self.write('handoff.py', ''.join(f'line {i}\n' for i in range(40)))
        self.write('other.py', 'a\nb\nc\n')
        self.commit('base')
        self.old = self.git('rev-parse', 'HEAD')
        # 别人刚合的 #2205：handoff.py 中间加一段、改一行，新加测试文件
        lines = [f'line {i}\n' for i in range(40)]
        lines[20] = 'line 20 changed\n'
        lines[10:10] = ['def follow_chat():\n', '    return chat\n']
        self.write('handoff.py', ''.join(lines))
        self.write('test_follow.py', 'assert follow_chat()\n')
        self.fix = self.commit('th: keep the channel (#2205)')

    def branch_from_old(self, name):
        self.git('checkout', '-q', '-b', name, self.old)
        self.write('handoff.py', open(os.path.join(self.d, 'handoff.py')).read() + 'keep_running = True\n')
        self.write('board.py', 'keep\n')

    def test_reset_soft_onto_new_base_is_caught(self):
        self.branch_from_old('autowake')
        self.git('reset', '--soft', 'develop')  # 旧工作区原样提交到新底上
        head = self.commit('wake the lead (#2206)')
        self.assertEqual([c for c, _ in mg.reverted(self.d, 'develop', head)], [self.fix])

    def test_branch_behind_base_is_fine(self):
        # 正常落后：分支没碰 #2205 改的地方，GitHub 三方合并保留它
        self.git('checkout', '-q', '-b', 'behind', self.old)
        self.write('board.py', 'keep\n')
        self.write('other.py', 'a\nb\nc\nd\n')
        head = self.commit('board only')
        self.assertEqual(mg.reverted(self.d, 'develop', head), [])

    def test_edit_on_top_is_fine(self):
        # 在 #2205 之上正常改同一个文件（改它加的那行）不算退回
        self.git('checkout', '-q', '-b', 'ontop', 'develop')
        self.write('handoff.py', open(os.path.join(self.d, 'handoff.py')).read().replace('return chat', 'return chat or ""'))
        head = self.commit('tweak')
        self.assertEqual(mg.reverted(self.d, 'develop', head), [])

    def test_waived_by_pr_text(self):
        self.assertTrue(mg.waived(self.fix, 'th: keep the channel (#2205)', 'Reverts #2205: broke X'))
        self.assertTrue(mg.waived(self.fix, 'x', f'This reverts {self.fix[:7]}.'))
        self.assertFalse(mg.waived(self.fix, 'th: keep the channel (#2205)', 'Closes #2203'))
        self.assertFalse(mg.waived(self.fix, 'th: keep the channel (#2205)', 'Reverts #22050'))

    def test_guard_blocks_gh_merge_when_reverting(self):
        mg.gh_resolve = lambda repo, sel, cwd: ('github', 'Kuddev/bothouse', 2206)
        mg.fetch = lambda h, r, n: ('develop', 'f' * 40, False)
        mg.reverts = lambda repo, n, cwd=None: '会把已合的提交退回去'
        try:
            with self.assertRaises(SystemExit) as e:
                mg.cmd_guard(Args(cmd=f'gh pr merge 2206 --squash -R Kuddev/bothouse --match-head-commit {"f" * 40}', cwd=None))
            self.assertEqual(e.exception.code, 1)
        finally:
            mg.reverts = REVERTS



MAIN_RED = mg.main_red


class MainRed(unittest.TestCase):
    """主线红着拒绝新的合并，修它的那个放行（修法 1207 第 4 条，#2527）。回放 12-07：2810（#2515）把 develop 弄红，
    2813（#2503）19:46 要合。"""
    RED = {'culprit': '11c826ae8' + '0' * 31, 'url': 'https://github.com/zuiho-kai/bothouse/actions/runs/1',
           'latest': '6643625f7' + '0' * 31, 'board': 2515,
           'pr': {'number': 2810, 'url': 'https://github.com/zuiho-kai/bothouse/pull/2810'}}
    PRS = {2813: {'baseRefName': 'develop', 'title': 'fix(team): progress posts off until fixed (#2503)',
                  'headRefName': 'fix/2503-progress-off', 'body': ''},
           2814: {'baseRefName': 'develop', 'title': 'test: fake judge takes the 6th argument (#2515)',
                  'headRefName': 'fix/2515-test-fake', 'body': ''},
           2815: {'baseRefName': 'develop', 'title': 'fix tests', 'headRefName': 'hotfix', 'body': 'fixes #2810'}}

    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix='mergegate-red.')
        self.mr = mg._main_red
        self.saved = (self.mr.EVID, self.mr.state, mg.pr_meta)
        self.mr.EVID = self.tmp
        self.red = True
        self.mr.state = lambda repo, base: dict(self.RED) if self.red else None
        mg.pr_meta = lambda repo, n: self.PRS[n]

    def tearDown(self):
        self.mr.EVID, self.mr.state, mg.pr_meta = self.saved

    def test_other_merge_refused_while_red(self):
        why = MAIN_RED('zuiho-kai/bothouse', 2813)
        self.assertIn('主线红着', why)
        self.assertIn('2810', why)
        self.assertEqual(self.mr.watched(), [('zuiho-kai/bothouse', 'develop')])  # 拒了也记，桥照它盯主线

    def test_fix_of_the_breaking_task_allowed(self):
        self.assertIsNone(MAIN_RED('zuiho-kai/bothouse', 2814))  # 同一件活 #2515 的修复
        self.assertIsNone(MAIN_RED('zuiho-kai/bothouse', 2815))  # 正文写明修 #2810
        self.assertEqual(self.mr.watched(), [('zuiho-kai/bothouse', 'develop')])

    def test_green_allows_and_records_branch(self):
        self.red = False
        self.assertIsNone(MAIN_RED('zuiho-kai/bothouse', 2813))
        self.assertIsNone(MAIN_RED('zuiho-kai/bothouse', 2814))
        self.assertEqual(self.mr.watched(), [('zuiho-kai/bothouse', 'develop')])  # 记一次

    def test_pr_lookup_failure_refuses(self):
        def boom(repo, n):
            raise RuntimeError('查不到 PR：timeout')
        mg.pr_meta = boom
        self.assertIn('查不到就不合', MAIN_RED('zuiho-kai/bothouse', 2813))


if __name__ == '__main__':
    unittest.main()
