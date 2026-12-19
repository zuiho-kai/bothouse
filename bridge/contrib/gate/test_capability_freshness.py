import collections
import json
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path[:0] = [str(HERE), str(HERE.parent / 'lead')]
import _existing
import board
import ctxsvc
import datadir


class CapabilityFreshness(unittest.TestCase):
    def test_handback_review_disabled_then_reenabled(self):
        switch = dict(key='team_review.disabled', name='交回自动验收', inverted=True)
        request = dict(key='test:inventory', bot='one', epoch='test', delivery='delta')

        def read(snapshot):
            with patch.object(_existing, '_features', side_effect=[snapshot]):
                rows = _existing.proposal_listing('交回自动验收方案', records=[], bot='one')
            with patch.object(ctxsvc, 'EXISTING', _existing), patch.object(ctxsvc, 'ws_task', return_value=None), \
                    patch.object(ctxsvc, 'exp_is_user', return_value=True), patch.object(_existing, 'proposal_listing', return_value=rows):
                items = ctxsvc.proposal_items('交回自动验收方案', bot='one')
            return '\n'.join(item['desc'] for item in ctxsvc.only_new({'wiki': items}, request)['wiki'])

        enabled = dict(features=[dict(switch, running=True, on=True)])
        disabled = dict(features=[dict(switch, running=False, on=False)])
        with patch.object(ctxsvc, '_pushed', collections.OrderedDict()), patch.object(_existing, 'SKILL_DIRS', []), \
                patch.object(_existing.subprocess, 'run', side_effect=OSError()):
            self.assertIn('已启用', read(enabled))
            self.assertEqual('', read(enabled))
            self.assertIn('已停用', read(disabled))
            self.assertIn('已启用', read(enabled))
            self.assertIn('未核实', read(OSError()))
            self.assertIn('已启用', read(enabled))

    def test_role_restart_and_missing_state(self):
        rows = _existing._switch_caps(dict(features=[
            dict(key='stream_preview.enabled', name='预览', on=False, running=True, pending_restart=True),
            dict(key='team_board', name='看板', project='one', on=True),
            dict(key='team_board', name='别的角色', project='two', running=True),
        ]), 'one')
        self.assertEqual(len(rows), 2)
        self.assertIn('已启用，配置已改待重启', rows[0])
        self.assertIn('启用未核实', rows[1])

    def test_reopened_task_and_new_verdict(self):
        old = dict(id=7, status='已完成', review_accepted_at='2026-11-07T14:24:53.639934+00:00')
        current = dict(id=7, status='在做', bound='2026-11-08T00:00:00Z')
        verdict = dict(at='2026-11-07T23:24:53.639934+09:00', action='pass')
        with patch.object(board, 'done_records', return_value=[old]), patch.object(board, 'items', return_value=[current]), \
                patch.object(datadir, 'read_json', return_value={'7': verdict}):
            record, = _existing._board_records()
            self.assertNotIn('验收通过', _existing._task_state(record))
            verdict.update(at='2026-11-08T00:01:00.123456789Z', action='reject')
            self.assertIn('验收退回', _existing._task_state(_existing._board_records()[0]))
            verdict.update(at='2026-11-08T00:02:00Z', action='pass')
            state = _existing._task_state(_existing._board_records()[0])
            self.assertIn('验收通过', state)
            self.assertIn('实测未核实', state)

    def test_test_record_is_scoped_to_binding_and_proof(self):
        with tempfile.TemporaryDirectory() as directory, patch.dict('os.environ', MERGE_EVIDENCE_DIR=directory):
            proof = Path(directory) / 'proof.log'
            proof.write_text('ok', encoding='utf-8')
            binding = dict(bound='2026-11-08T00:00:00Z', url='https://github.com/owner/project/pull/7')
            record = dict(pr_binding=binding, bound=binding['bound'])
            evidence = dict(commit='abc1234', proof=[str(proof)], login='account', entry='panel', at='2026-11-08T00:05:00+0000')
            (Path(directory) / 'github-owner_project-7.json').write_text(json.dumps([evidence]), encoding='utf-8')
            self.assertIn('仅限 abc1234', _existing._task_state(record))
            proof.write_text('', encoding='utf-8')
            self.assertIn('实测未核实', _existing._task_state(record))


if __name__ == '__main__':
    unittest.main()
