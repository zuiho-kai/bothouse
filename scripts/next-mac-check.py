"""Read-only preflight and verification for a whole Mac installation.

before writes one private comparison file when the switch can proceed.
after checks the same file and accepts new work on the replacement service.
No project names, commands, tokens, session data or paths are printed or saved.
"""
import argparse
import calendar
from datetime import datetime
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import time
import tomllib
from urllib.parse import quote


class Stop(Exception):
    def __init__(self, reason, code=2):
        self.reason, self.code = reason, code


def require(ok, reason, code=2):
    if not ok:
        raise Stop(reason, code)


def management(config):
    server = config['management']

    def get(path):
        # Fixed loopback only. No redirects, proxy lookup, request logging or writes.
        conn = http.client.HTTPConnection('127.0.0.1', server['port'], timeout=6)
        try:
            conn.request('GET', '/api/v1/' + path,
                         headers={'Authorization': 'Bearer ' + server['token']})
            response = conn.getresponse()
            require(response.status == 200, 'management_unavailable', 4)
            return json.load(response)['data']
        finally:
            conn.close()

    return get


def standard_build(binary, commit):
    # A binary-only update can leave the previous bundle's core.js on disk.
    # The switch verifies the app signature first. Only the standard Go build
    # (cmd/cc-connect/next.go) ignores that resource.
    metadata = json.loads(subprocess.check_output(
        ['go', 'version', '-m', '-json', str(binary)], stderr=subprocess.DEVNULL, timeout=8))
    settings = {s['Key']: s.get('Value') for s in metadata['Settings']}
    revision = settings.get('vcs.revision', '')
    return (metadata['Path'] == 'github.com/chenhg5/cc-connect/cmd/cc-connect'
            and settings.get('-tags') == 'goolm' and settings.get('vcs.modified') == 'false'
            and re.fullmatch('[0-9a-f]{40}', revision) and revision.startswith(commit))


def loaded_version(binary, status, summary, expected):
    output = subprocess.check_output([str(binary), '--version'], text=True,
                                     stderr=subprocess.DEVNULL, timeout=8)
    version, commit = status['version'], status['commit']
    require(re.fullmatch(r'[a-zA-Z0-9._+-]{1,100}', version) and
            re.fullmatch(r'[a-f0-9]{7,40}', commit), 'invalid_version', 4)
    summary.update(version=version, commit=commit, next_ready=status.get('next_ready') is True)
    require(output.splitlines()[0] == 'bothouse ' + version and
            re.search(r'(?m)^commit:[ \t]*' + commit + r'[ \t]*$', output), 'binary_mismatch')
    if expected:
        require(commit == expected, 'unexpected_commit')
    # Next Mac releases always publish the full commit, including on rollback.
    core = binary.parent.parent/'Resources/next/core.js'
    if (len(commit) < 40 and core.is_file() and not core.is_symlink() and core.stat().st_size
            and status.get('next_ready') is False and status.get('next_runtime') == ''
            and status.get('next_clock') is False and standard_build(binary, commit)):
        summary.update(next_runtime='none', next_clock=False)
    elif core.exists() or status.get('next_runtime') or status.get('next_clock'):
        require(core.is_file() and not core.is_symlink() and core.stat().st_size
                and status.get('next_runtime') == 'in_process' and summary['next_ready']
                and status.get('next_clock') is True, 'next_runtime_mismatch')
        summary.update(next_runtime='in_process', next_clock=True)
    else:
        summary.update(next_runtime='node' if summary['next_ready'] else 'none', next_clock=False)


def fingerprint(data):
    # Only whole sets are fingerprinted. No dictionary of identifiable keys.
    blob = json.dumps(data, sort_keys=True, separators=(',', ':'), allow_nan=False)
    return hashlib.sha256(blob.encode()).hexdigest()


def read_json(path, default):
    return json.loads(path.read_bytes()) if path.exists() else default


def project_state(projects, get, summary, handover):
    names = {p['name'] for p in projects}
    roles = [r for r in get('roles')['roles'] if not r.get('source')]
    require(len(roles) == len(projects) == len(names) and
            {r['name'] for r in roles} == names, 'project_mismatch')
    runtime = {}
    activity = None
    summary.update(next_running=0, next_queued=0, scheduled_shells=0)
    for role in roles:
        name = role['name']
        detail = get('projects/' + quote(name, safe=''))
        require(detail['name'] == name and detail['agent_type'] == role['agent_type'],
                'role_mismatch')
        platforms = sorted((item['type'], item['connected']) for item in detail['platforms'])
        require(all(type(c) is bool for _, c in platforms) and
                any(c for _, c in platforms) == role['online'], 'platform_mismatch')
        scheduled = []
        if summary['next_ready']:
            path = 'next?project=' + quote(name, safe='')
            page = get(path + ('&kind=active' if handover else ''))
            stats = page['stats']
            for state in ('running', 'queued'):
                require(type(stats[state]) is int and stats[state] >= 0, 'invalid_next_stats', 4)
                summary['next_' + state] += stats[state]
            if handover and stats['running'] and not stats['queued']:
                # Only discount a complete active page. A truncated page
                # cannot rule out interactive work in the same project.
                rows = page.get('rows') or []
                if len(rows) == stats['running']:
                    scheduled = [r['kind'] for r in rows if r.get('status') == 'running'
                                 and r.get('kind') in ('cron', 'shell')]
                    summary['scheduled_shells'] += scheduled.count('shell')
                    summary['next_running'] -= len(scheduled)
        summary['connected'] += sum(c for _, c in platforms)
        # A scheduled model turn cannot account for a relay or another
        # busy session. Shells run outside sessions.
        busy = role['busy']
        if busy and 'cron' in scheduled:
            if activity is None:
                activity = {p['name']: p['sessions'] for p in get('activity')['projects']}
            sessions = activity.get(name)
            busy = (not sessions or len(sessions) > scheduled.count('cron')
                    or any(s.get('relay') for s in sessions))
        summary['busy'] += int(busy)
        workdir = detail['work_dir']
        if workdir:
            require(Path(workdir).is_dir(), 'workspace_missing')
        runtime[name] = [role['agent_type'], role['paused'], platforms, detail['settings'],
                         detail['agent_mode'], workdir]
    return fingerprint(runtime)


def in_flight(root, projects, summary, handover):
    # Open interactive sessions can be idle. The journal records real turns.
    queue = read_json(root/'ws-queue.json', [])
    summary['queued'] = len(queue) + summary['next_queued']
    journal = 0
    for project in projects:
        name = re.sub(r'[/\\:\0]', '_', project['name'])
        for turn in read_json(root/'turn-journal'/(name + '.json'), []):
            if turn.get('abandoned'):
                continue
            # Match backgroundTurnTrigger in the bridge. Workspace handoffs
            # and messages waiting behind a scheduled turn still block.
            if not handover or turn.get('trigger') not in ('cron', 'timer', 'heartbeat'):
                journal += 1
            summary['queued'] += max(len(turn.get('queued_message_ids') or []),
                                     len(turn.get('queued_messages') or []))
            summary['queued'] += len(turn.get('held_messages') or [])
    team = read_json(root/'team_workspaces.json', {})
    # Persisted assignments can outlive a worker by days. Preserve their
    # ownership across a switch without confusing them with active processes.
    assignments = {key: [task.get('ws'), task.get('chat')]
                   for key, task in (team.get('tasks') or {}).items()
                   if task['state'] in ('working', 'dispatched')}
    # Signals overlap. Report the components and a lower bound, not a sum.
    summary.update(journal=journal, active_workspaces=len(assignments),
                   inFlight=max(summary['busy'], journal, summary['next_running']))
    return fingerprint([team.get('parents') or {}, assignments])


def calendar_has_no_slot(expression):
    # With an unrestricted weekday, a fixed impossible date never runs.
    # Restrict this exception to valid individual day and month numbers.
    fields = expression.split()
    if len(fields) != 5 or fields[4] != '*' or not all(x.isdecimal() for x in fields[:4]):
        return False
    minute, hour, day, month = map(int, fields[:4])
    return (minute < 60 and hour < 24 and 1 <= month <= 12 and
            calendar.monthrange(2000, month)[1] < day <= 31)


def epoch(value):
    if not value or value.startswith('0001-'):
        return 0
    stamp = datetime.fromisoformat(value)
    require(stamp.tzinfo is not None, 'invalid_schedule_time', 4)
    return int(stamp.timestamp())


def schedules(root, get, summary, hold):
    jobs = sorted(get('cron')['jobs'], key=lambda row: row['id'])
    require(len({j['id'] for j in jobs}) == len(jobs), 'duplicate_job')
    dynamic = {'system', 'next_run', 'last_run', 'last_error', 'fail_streak'}

    def definitions(rows):
        return [{k: v for k, v in j.items() if k not in dynamic}
                for j in sorted(rows, key=lambda row: row['id'])]

    stable = definitions(jobs)
    require(stable == definitions(read_json(root/'crons/jobs.json', [])), 'schedule_store_mismatch')
    clocks, no_slot = [], 0
    now = int(time.time())
    for job in jobs:
        if not job['enabled'] or job.get('event'):
            continue
        if calendar_has_no_slot(job['cron_expr']):
            require(not job.get('next_run'), 'unexpected_calendar_slot')
            no_slot += 1
            continue
        due = epoch(job.get('next_run'))
        if hold and hold['since'] <= due <= hold['until']:
            # Use the same opaque key as NextClock. Only an unclaimed deadline
            # still appears in next_run when the old clock is paused.
            key = hashlib.sha256(('cron:' + job['id']).encode()).hexdigest()[:32]
            hold['deferred'][key] = due
        clocks.append((due, epoch(job.get('last_run'))))
    next_times = [due for due, _ in clocks if due > now]
    summary.update(schedules=len(jobs), enabled=sum(j['enabled'] for j in jobs),
                   commands=sum(bool(j['enabled'] and j.get('exec')) for j in jobs),
                   no_calendar_slot=no_slot, clock_jobs=len(clocks), scheduled=len(next_times),
                   clock_unscheduled=len(clocks) - len(next_times),
                   next_run_at=min(next_times, default=0))
    require(all(due for due, _ in clocks), 'clock_not_scheduled')
    require(all(due > now or (hold and due >= hold['since']) for due, _ in clocks), 'clock_updating', 3)
    return fingerprint(stable), clocks


def collect(root, binary, summary, expected, hold, allow_busy):
    raw = (root/'config.toml').read_bytes()
    config = tomllib.loads(raw.decode())
    projects = config['projects']
    data = Path(config.get('data_dir') or root).expanduser()
    get = management(config)
    status = get('status')
    loaded_version(binary, status, summary, expected)
    summary.update(projects=len(projects), connected=0, busy=0)
    require(len(projects) == status['projects_count'] and projects, 'project_mismatch')
    require(len({p['name'] for p in projects}) == len(projects), 'duplicate_project')
    # Older clocks cannot distinguish a manual cron exec from a clock tick.
    handover = bool(hold and not allow_busy and summary['next_clock'] and 'manual_cron_running' in status)
    if handover:
        require(status['manual_cron_running'] == 0, 'in_flight', 3)
    runtime = project_state(projects, get, summary, handover)
    jobs, clocks = schedules(data, get, summary, hold)
    workspaces = in_flight(data, projects, summary, handover)
    if handover:
        # A poll also has a Next shell row, but only ordinary scheduled
        # shells can drain after release. Check identities across the scan.
        latest = get('status')
        pids = latest.get('scheduled_shell_pids', [])
        require(latest.get('manual_cron_running') == 0 and isinstance(pids, list)
                and all(type(pid) is int and pid > 0 for pid in pids)
                and len(set(pids)) == len(pids) == summary['scheduled_shells']
                and set(pids) == set(status.get('scheduled_shell_pids', [])), 'in_flight', 3)
        summary['scheduled_shell_pids'] = pids
    require(raw == (root/'config.toml').read_bytes(), 'config_in_flux', 3)
    return {'schema': 1, 'configuration': hashlib.sha256(raw).hexdigest(),
            'roles': runtime, 'workspaces': workspaces, 'schedules': jobs,
            'isolation': fingerprint(read_json(data/'channel_isolation.json', {})),
            'due': [due for due, _ in clocks]}, clocks


def compare(previous, current, clocks):
    for key in ('schema', 'configuration', 'roles', 'workspaces', 'isolation', 'schedules'):
        require(previous[key] == current[key], key + '_changed')
    require(len(previous['due']) == len(clocks), 'clock_count_changed')
    now = int(time.time())
    for old, (due, last) in zip(previous['due'], clocks):
        # Deferred occurrences can be running before last_run is committed.
        deferred = old in previous.get('deferred', []) and old <= now < due
        require(deferred or old == due or old <= last <= now < due, 'clock_run_unconfirmed')


def verify(args, summary):
    proof = args.proof
    parent = proof.parent.lstat()
    require(stat.S_ISDIR(parent.st_mode) and parent.st_uid == os.getuid()
            and not parent.st_mode & 0o077, 'private_directory_required', 4)
    if args.phase == 'after':
        require(args.expect_commit, 'expected_commit_required', 4)
        meta = proof.lstat()
        require(stat.S_ISREG(meta.st_mode) and meta.st_uid == os.getuid()
                and not meta.st_mode & 0o077, 'private_proof_required', 4)
        previous = json.loads(proof.read_bytes())
    hold = {}
    if args.phase == 'before' and args.handover:
        marker = args.root/'run/next-clock-hold'
        hold = json.loads(marker.read_bytes())
        require(hold['pid'] == int((args.root/'.config.toml.lock').read_text())
                and hold['until'] > time.time(), 'handover_owner_changed')
        hold['deferred'] = {}
    current, clocks = collect(args.root, args.binary, summary, args.expect_commit, hold, args.allow_busy)
    if args.phase == 'before':
        require(args.allow_busy or (not summary['inFlight'] and not summary['queued']), 'in_flight', 3)
        if hold:
            # A future deadline may come due between preflight and startup.
            current['deferred'] = list(hold['deferred'].values())
            tmp = marker.with_suffix('.new')
            tmp.write_text(json.dumps(hold))
            tmp.replace(marker)
        with proof.open('x', encoding='utf-8') as out:
            json.dump(current, out)
    else:
        compare(previous, current, clocks)


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('phase', choices=('before', 'after'))
    parser.add_argument('--proof', required=True, type=Path)
    parser.add_argument('--root', type=Path, default=Path.home()/'.bothouse')
    parser.add_argument('--binary', type=Path, default=Path('/Applications/Bothouse.app/Contents/MacOS/bothouse'))
    parser.add_argument('--expect-commit')
    parser.add_argument('--allow-busy', action='store_true')
    parser.add_argument('--handover', action='store_true')
    args = parser.parse_args()
    summary = {'phase': args.phase, 'ok': False}
    try:
        verify(args, summary)
        summary.update(ok=True, reason='verified')
        code = 0
    except Stop as error:
        summary['reason'] = error.reason
        code = error.code
    except Exception:
        # Paths, config values, management responses and child output stay local.
        summary['reason'] = 'unavailable'
        code = 4
    print(json.dumps(summary, separators=(',', ':')))
    return code


if __name__ == '__main__':
    sys.exit(main())
