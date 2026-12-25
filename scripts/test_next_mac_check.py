"""Run with python3.12 -IB scripts/test_next_mac_check.py. No real account or service."""
import json
import os
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from unittest import mock


CHECK = Path(__file__).with_name('next-mac-check.py')
OLD, NEW = 'a' * 9, 'b' * 40


def iso(seconds):
    return datetime.fromtimestamp(seconds, tz=timezone.utc).isoformat()


class MacCheck(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.proof = self.root/'before.json'
        self.secret = 'private-test-material'
        self.data = {}
        self.due = int(time.time()) + 600
        self.job = {'id': self.secret, 'project': self.secret, 'enabled': True,
                    'exec': 'sample command', 'session_key': 'sample-room',
                    'cron_expr': '1 1 * * *', 'next_run': iso(self.due)}
        self.jobs = [self.job, dict(self.job, id='off', enabled=False, next_run=None),
                     dict(self.job, id='manual', cron_expr='0 0 31 4 *', next_run=None),
                     dict(self.job, id='event', event='member.done', cron_expr='', next_run=None)]
        self.role = {'name': self.secret, 'agent_type': 'agent', 'paused': False,
                     'busy': False, 'online': True}
        self.detail = {'name': self.secret, 'agent_type': 'agent',
                       'settings': {'admin_from': 'owner'}, 'agent_mode': 'workspace',
                       'work_dir': str(self.root), 'platforms': [{'type': 'sample', 'connected': True}]}
        self.data.update({'roles': {'roles': [self.role]}, 'projects/'+self.secret: self.detail,
                          'cron': {'jobs': self.jobs}, 'next?project='+self.secret:
                          {'stats': {'running': 0, 'queued': 0}}})
        self.version(OLD)
        data, secret = self.data, self.secret

        class API(BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass

            def do_GET(self):
                resource = self.path.removeprefix('/api/v1/')
                if resource not in data or self.headers.get('Authorization') != 'Bearer ' + secret:
                    self.send_error(404)
                    return
                self.send_response(200)
                self.end_headers()
                value = data[resource]
                self.wfile.write(json.dumps({'data': value() if callable(value) else value}).encode())

        http = ThreadingHTTPServer(('127.0.0.1', 0), API)
        threading.Thread(target=http.serve_forever, kwargs={'poll_interval': .02}, daemon=True).start()
        self.addCleanup(http.server_close)
        self.addCleanup(http.shutdown)
        (self.root/'config.toml').write_text(f"""
[management]
port={http.server_port}
token="{self.secret}"
[[projects]]
name="{self.secret}"
admin_from="owner"
[[projects.platforms]]
type="sample"
[projects.platforms.options]
allow_from="one,two"
""")
        (self.root/'crons').mkdir()
        (self.root/'turn-journal').mkdir()
        self.save_jobs()

    def version(self, commit):
        contents = self.root/commit/'Contents'
        self.binary = contents/'MacOS/bothouse'
        self.binary.parent.mkdir(parents=True, exist_ok=True)
        self.binary.write_text(f'#!/bin/sh\necho bothouse v1\necho commit: {commit}\n')
        self.binary.chmod(0o700)
        self.data['status'] = {'version': 'v1', 'commit': commit, 'projects_count': 1}
        if commit == NEW:
            self.core = contents/'Resources/next/core.js'
            self.core.parent.mkdir(parents=True, exist_ok=True)
            self.core.write_text('fixture')
            self.data['status'].update(next_ready=True, next_runtime='in_process', next_clock=True,
                                       manual_cron_running=0, scheduled_shell_pids=[])

    def save_jobs(self):
        (self.root/'crons/jobs.json').write_text(json.dumps(self.jobs))

    def run_check(self, phase='before', code=0, expected=NEW, extra=()):
        cmd = [sys.executable, '-IB', CHECK, phase, '--proof', self.proof,
               '--root', self.root, '--binary', self.binary]
        if phase == 'after':
            cmd.extend(['--expect-commit', expected])
        cmd.extend(extra)
        result = subprocess.run(cmd, capture_output=True, text=True, timeout=8)
        self.assertEqual(result.returncode, code, result.stdout)
        self.assertEqual(result.stderr, '')
        self.assertEqual(len(result.stdout.splitlines()), 1)
        if phase == 'before' and code:
            self.assertFalse(self.proof.exists())
        for value in (self.secret, 'sample command', str(self.root), 'sample-room', 'one,two'):
            self.assertNotIn(value, result.stdout)
            if self.proof.exists():
                self.assertNotIn(value, self.proof.read_text())
        response = json.loads(result.stdout)
        self.assertEqual(response['ok'], code == 0)
        return response

    def test_upgrade_allows_new_work_and_rollback_accepts_old_commit(self):
        result = self.run_check()
        self.assertEqual(self.proof.stat().st_mode & 0o777, 0o600)
        self.assertEqual([result[k] for k in ('schedules','enabled','commands','clock_jobs',
                                               'scheduled','no_calendar_slot','next_run_at')],
                         [4, 3, 3, 1, 1, 1, self.due])
        self.assertFalse(result['next_ready'])
        self.version(NEW)
        self.role['busy'] = True
        self.data['next?project='+self.secret]['stats']['running'] = 1
        self.jobs.reverse()
        self.job.update(last_run=iso(self.due-900), last_error='sample', fail_streak=1)
        self.save_jobs()
        result = self.run_check('after')
        self.assertTrue(result['next_ready'])
        self.assertEqual(result['next_runtime'], 'in_process')
        self.assertTrue(result['next_clock'])
        self.assertEqual(result['next_running'], 1)
        self.version(OLD)
        self.run_check('after', expected=OLD)

    def test_existing_next_and_non_next_can_still_hand_over(self):
        self.data['status']['next_ready'] = True
        self.assertEqual(self.run_check()['next_runtime'], 'node')
        self.version(OLD)
        self.assertEqual(self.run_check('after', expected=OLD)['next_runtime'], 'none')

    def test_standard_build_with_leftover_core_upgrades_and_rolls_back(self):
        core = self.binary.parent.parent/'Resources/next/core.js'
        core.parent.mkdir(parents=True)
        core.write_text('unused previous bundle')
        inactive = dict(next_ready=False, next_runtime='', next_clock=False)
        self.data['status'].update(inactive)
        settings = {'-tags': 'goolm', 'vcs.revision': OLD.ljust(40, '0'), 'vcs.modified': 'false'}
        go = self.root/'go'

        def build(**overrides):
            info = {'Path': 'github.com/chenhg5/cc-connect/cmd/cc-connect',
                    'Settings': [{'Key': k, 'Value': v} for k, v in (settings | overrides).items()]}
            go.write_text(f"#!/bin/sh\necho '{json.dumps(info)}'\n")
            go.chmod(0o700)

        with mock.patch.dict(os.environ, PATH=str(self.root) + os.pathsep + os.environ['PATH']):
            for bad in [{'-tags': 'goolm,nextmac'}, {'vcs.revision': NEW}, {'vcs.modified': 'true'}]:
                build(**bad)
                self.assertEqual(self.run_check(code=2)['reason'], 'next_runtime_mismatch')
            build()
            for field in inactive:
                del self.data['status'][field]
                self.run_check(code=2)
                self.data['status'].update(inactive)
            self.assertEqual(self.run_check()['next_runtime'], 'none')
            self.version(NEW)
            self.assertEqual(self.run_check('after')['next_runtime'], 'in_process')
            self.data['status'].update(inactive)
            build(**{'vcs.revision': NEW})
            self.run_check('after', 2)
            self.version(OLD)
            self.data['status'].update(inactive)
            build()
            self.assertEqual(self.run_check('after', expected=OLD)['next_runtime'], 'none')

    def test_new_app_requires_live_in_process_queue_and_clock(self):
        self.run_check()
        for field, value in [('next_runtime', 'node'), ('next_clock', False), ('next_ready', False)]:
            with self.subTest(field=field):
                self.version(NEW)
                self.data['status'][field] = value
                self.assertEqual(self.run_check('after', 2)['reason'], 'next_runtime_mismatch')
        self.version(NEW)
        del self.data['status']['next_runtime'], self.data['status']['next_clock']
        self.run_check('after', 2)
        self.version(NEW)
        self.core.rename(self.core.with_suffix('.missing'))
        self.run_check('after', 2)

    def test_running_work_and_queued_messages_do_not_leave_proof(self):
        self.role['busy'] = True
        self.run_check(code=3)
        self.role['busy'] = False
        journal = self.root/'turn-journal'/(self.secret+'.json')
        journal.write_text('[{"queued_messages":["message"],"queued_message_ids":["reference"]}]')
        self.assertEqual(self.run_check(code=3)['queued'], 1)
        journal.write_text('[]')
        waiting = self.root/'ws-queue.json'
        waiting.write_text('[{}]')
        self.run_check(code=3)
        waiting.write_text('[]')
        self.version(NEW)
        stats = self.data['next?project='+self.secret]['stats']
        stats.update(queued=1)
        self.run_check(code=3)
        stats.update(queued=0, running=1)
        self.run_check(code=3)
        stats.update(running=0)
        self.run_check()

    def hold(self):
        (self.root/'run').mkdir(exist_ok=True)
        marker = self.root/'run/next-clock-hold'
        now = int(time.time())
        (self.root/'.config.toml.lock').write_text('123')
        marker.write_text(json.dumps(dict(pid=123, since=now-10, until=now+60)))
        return marker, now

    def active(self, *kinds):
        path = 'next?project=' + self.secret
        stats = self.data[path]['stats']
        stats.update(running=len(kinds))
        rows = [dict(id=str(i), status='running', kind=k) for i, k in enumerate(kinds)]
        self.data[path + '&kind=active'] = dict(stats=stats, rows=rows[:40])
        self.data['activity'] = dict(projects=[dict(name=self.secret, sessions=[dict(key='turn')])])

    def test_install_can_handover_scheduler_and_near_deadline(self):
        self.version(NEW)
        marker, now = self.hold()
        self.job.update(next_run=iso(now+30))
        self.role['busy'] = True
        self.active('cron', 'shell')
        self.data['status']['scheduled_shell_pids'] = [23145]
        journal = self.root/'turn-journal'/(self.secret+'.json')
        journal.write_text('[{"kind":"turn","trigger":"cron"}]')
        self.run_check(code=3)  # rollback
        del self.data['status']['manual_cron_running']
        self.run_check(code=3, extra=['--handover'])
        self.data['status']['manual_cron_running'] = 1
        self.run_check(code=3, extra=['--handover'])
        self.data['status']['manual_cron_running'] = 0
        self.assertEqual(self.run_check(extra=['--handover'])['scheduled_shell_pids'], [23145])
        self.assertNotIn('scheduled_shell_pids', json.loads(self.proof.read_text()))
        self.assertEqual(list(json.loads(marker.read_text())['deferred'].values()), [now+30])
        self.assertEqual(json.loads(self.proof.read_text())['deferred'], [now+30])
        self.run_check('after')

    def test_shell_identity_and_manual_run_rechecked_after_activity(self):
        self.version(NEW)
        self.hold()
        self.active('shell')
        status = self.data['status']
        self.run_check(code=3, extra=['--handover'])  # poll has a Next row but no eligible PID
        del status['scheduled_shell_pids']
        self.run_check(code=3, extra=['--handover'])  # older status
        status['scheduled_shell_pids'] = [23145]
        for change in (dict(manual_cron_running=1), dict(scheduled_shell_pids=[]),
                       dict(scheduled_shell_pids=[23146])):
            self.data['status'] = iter([status, dict(status, **change)]).__next__
            self.run_check(code=3, extra=['--handover'])

    def test_handover_still_protects_interactive_and_queued_work(self):
        self.version(NEW)
        self.hold()
        self.active('cron')
        self.role['busy'] = True
        journal = self.root/'turn-journal'/(self.secret+'.json')
        for turn in [dict(trigger='workspace'), dict(trigger='user'), {},
                     dict(trigger='timer', held_messages=['held']),
                     dict(trigger='cron', queued_messages=['queued']),
                     dict(trigger='heartbeat', queued_message_ids=['waiting'])]:
            journal.write_text(json.dumps([turn]))
            self.run_check(code=3, extra=['--handover'])
        journal.write_text('[]')
        self.data['next?project='+self.secret]['stats']['queued'] = 1
        self.run_check(code=3, extra=['--handover'])
        self.data['next?project='+self.secret]['stats']['queued'] = 0
        self.active('shell')
        self.data['status']['scheduled_shell_pids'] = [23145]
        self.run_check(code=3, extra=['--handover'])  # shell cannot explain session busy
        self.role['busy'] = False
        self.run_check(extra=['--handover'])

    def test_cron_cannot_hide_a_relay_or_unexplained_busy_session(self):
        self.version(NEW)
        self.hold()
        self.active('cron')
        self.role['busy'] = True
        for sessions in ([dict(relay=True)], [{}, {}], []):
            self.data['activity']['projects'] = [dict(name=self.secret, sessions=sessions)] if sessions else []
            self.run_check(code=3, extra=['--handover'])

    def test_cron_cannot_explain_a_different_busy_role(self):
        self.version(NEW)
        self.hold()
        self.active('cron')
        with (self.root/'config.toml').open('a') as config:
            config.write('[[projects]]\nname="second"\n')
        self.data['status']['projects_count'] = 2
        self.data['roles']['roles'].append(dict(self.role, name='second', busy=True))
        self.data['projects/second'] = dict(self.detail, name='second')
        self.data['next?project=second&kind=active'] = dict(stats=dict(running=0, queued=0))
        self.run_check(code=3, extra=['--handover'])

    def test_handover_checks_active_kinds_and_rejects_truncated_page(self):
        self.version(NEW)
        self.hold()
        for kind in ('chat', 'model', 'unknown'):
            self.active('cron', kind)
            self.run_check(code=3, extra=['--handover'])
        self.active(*(['shell'] * 41))
        self.run_check(code=3, extra=['--handover'])

    def test_legacy_clock_stays_conservative(self):
        self.hold()
        self.data['status']['next_ready'] = True
        self.active('cron')
        self.run_check(code=3, extra=['--handover'])

    def test_force_keeps_config_checks_and_carries_unclaimed_deadline(self):
        self.role['busy'] = True
        marker, now = self.hold()
        self.job.update(next_run=iso(now-3))
        self.run_check(code=3, extra=['--handover'])
        self.data['status']['projects_count'] = 2
        opts = ['--handover', '--allow-busy']
        self.run_check(code=2, extra=opts)
        self.data['status']['projects_count'] = 1
        self.run_check(extra=opts)
        self.assertEqual(list(json.loads(marker.read_text())['deferred'].values()), [now-3])
        self.job.update(next_run=iso(now+600))
        self.version(NEW)
        self.run_check('after')

    def test_idle_workspace_must_keep_its_owner(self):
        team = self.root/'team_workspaces.json'
        team.write_text('{"tasks":{"1":{"state":"working","ws":"first","chat":"old"}}}')
        self.assertEqual(self.run_check()['active_workspaces'], 1)
        self.version(NEW)
        self.run_check('after')
        team.write_text('{"tasks":{"1":{"state":"working","ws":"first","chat":"new"}}}')
        self.run_check('after', 2)

    def test_scheduling_and_slot_changes(self):
        self.job.update(next_run=None)
        self.run_check(code=2)
        self.job.update(next_run=iso(self.due))
        self.run_check()
        self.version(NEW)
        self.job.update(next_run=iso(self.due+600))
        self.run_check('after', 2)
        self.job.update(last_run=iso(self.due))
        self.run_check('after', 2)  # A future last_run cannot prove a completed run.
        previous = json.loads(self.proof.read_text())
        previous['due'] = [int(time.time()) - 90]
        self.proof.write_text(json.dumps(previous))
        self.job.update(last_run=iso(int(time.time()) - 40))
        self.run_check('after')
        self.job.update(exec='unrelated')
        self.run_check('after', 2)
        self.save_jobs()
        self.run_check('after', 2)

    def test_changed_authority_or_destination_stops_the_switch(self):
        self.run_check()
        self.version(NEW)
        self.run_check('after', 2, expected=OLD)
        self.detail['platforms'][0]['connected'] = self.role['online'] = False
        self.run_check('after', 2)
        self.detail['platforms'][0]['connected'] = self.role['online'] = True
        for key, bad in [('agent_mode', 'automatic'), ('work_dir', str(self.root.parent)),
                         ('settings', {'admin_from': 'new-owner'})]:
            original, self.detail[key] = self.detail[key], bad
            self.run_check('after', 2)
            self.detail[key] = original
        config = self.root/'config.toml'
        config.write_text(config.read_text().replace('one,two', 'one,new'))
        self.run_check('after', 2)

    def test_job_id_scope_and_command_changes_are_independent_of_counts(self):
        self.run_check()
        self.version(NEW)
        for field, bad in [('id', 'different'), ('project', 'elsewhere'), ('exec', 'another command'),
                           ('work_dir', 'elsewhere'), ('session_key', 'new-channel'),
                           ('enabled', False), ('mode', 'automatic'), ('cron_expr', '2 1 * * *')]:
            with self.subTest(field=field):
                original = self.job.copy()
                self.job[field] = bad
                self.save_jobs()
                self.run_check('after', 2)
                self.job.clear()
                self.job.update(original)

    def test_unavailable_or_mismatched_runtime(self):
        self.data['status']['commit'] = NEW
        self.run_check(code=2)
        del self.data['status']
        self.run_check(code=4)


if __name__ == '__main__':
    unittest.main()
