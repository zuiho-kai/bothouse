"""Count logged context references in the dashboard window without replaying queries."""

import argparse
from collections import Counter, defaultdict
import json
from pathlib import Path
import re


def summarize(pushes, logs, start, end):
    counts = Counter()
    seen = defaultdict(set)
    for line in pushes:
        record = json.loads(line)
        if not start <= record['t'] < end or record['key'].startswith('test:'):
            continue
        counts['gate_turns'] += 1
        scope = record['key'], record['bot'], record.get('ep'), record.get('task')
        blocks = record.get('blk', {})
        if 'steps' in blocks:
            counts['searches'] += 1
            if not record['refs']:
                counts['searches_without_refs'] += 1
        if blocks.get('wiki') in ('drop', 'part'):
            counts[blocks['wiki']] += 1
        entries = [('memory', ref) for ref in record['refs']]
        for cid, title in record.get('cids', {}).items():
            if title == '【任务板】':
                entries.append(('board', cid))
            elif title.startswith(('【主角色', '【常驻做法', '【工作区做法')):
                entries.append(('role_catalog', cid))
        for kind, ref in entries:
            counts[kind + '_refs'] += 1
            if scope[2] and (kind, ref) in seen[scope]:
                counts[kind + '_repeated_refs'] += 1
        if scope[2]:
            seen[scope].update(entries)
    last_task_state = {}
    for log in logs:
        for line in log:
            if 'msg="turn blocks injected"' not in line or not line.startswith('time='):
                continue
            if not start <= line[5:24].replace('T', ' ') < end:
                continue
            fields = dict(re.findall(r'\b(\w+)=([^\s]+)', line))
            if fields.get('session', '').startswith('test:'):
                continue
            counts['bridge_turns_logged'] += 1
            for name in ('task_state', 'turn_ctx', 'memory', 'member'):
                if name in fields:
                    counts[name + '_turns'] += 1
                    counts[name + '_chars'] += int(fields[name])
            if 'task_state' in fields:
                # 日志只记长度：同会话相邻两轮等长按「没变」估，是增量注入能省下的上界。
                size = int(fields['task_state'])
                if last_task_state.get(fields.get('session')) == size:
                    counts['task_state_same_size_turns'] += 1
                    counts['task_state_same_size_chars'] += size
                last_task_state[fields.get('session')] = size
    return dict(counts)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('dashboard_config', type=Path)
    parser.add_argument('pushes', type=Path)
    parser.add_argument('logs', nargs='+', type=Path)
    args = parser.parse_args()
    config = dict(line.split('=', 1) for line in args.dashboard_config.read_text().splitlines()
                  if line.startswith(('LIVE_FROM=', 'LIVE_TO=')))
    with args.pushes.open() as pushes:
        def streams():
            for path in args.logs:
                with path.open(errors='replace') as log:
                    yield log
        counts = summarize(pushes, streams(), config['LIVE_FROM'], config['LIVE_TO'])
    print(json.dumps(counts, sort_keys=True, indent=2))


if __name__ == '__main__':
    main()
