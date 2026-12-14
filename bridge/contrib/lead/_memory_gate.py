"""Compare private replay artifacts locally. Never upload prompts or retrieved rows."""

import json
import math
from pathlib import Path


STAGE = '8 五条总额度'
TARGETS = ('bridge/contrib/gate/ctxsvc.py', 'bridge/contrib/gate/wiki_search.py',
           'bridge/contrib/gate/forum_scores.py', 'bridge/contrib/gate/vector_search.py',
           'bridge/core/context_delivery.go', 'bridge/core/inject.go', 'bridge/core/gate.go',
           'bridge/core/memoryindex.go')


def read(path):
    return json.loads(path.read_text(encoding='utf-8'))


def indexed(rows, key, size):
    result = {key(row): row for row in rows}
    if len(rows) != size or len(result) != size:
        raise ValueError(f'需要 {size} 道不同的题')
    return result


def scores(folder):
    wiki = indexed(read(folder / 'r241.json'), lambda row: row['rid'], 241)
    real = indexed(read(folder / 'real10.json'), lambda row: (row['t'], row['key'], row['bot']), 10)
    with (folder / 'locomo.jsonl').open(encoding='utf-8') as stream:
        public = indexed([json.loads(line) for line in stream], lambda row: row['qid'], 233)
    if any(row['hit'][STAGE] not in (0, 1) or not isinstance(row['s8'], list) for row in wiki.values()):
        raise ValueError('第八步结果不完整')
    recall = [row['ret5']['evidence_recall'] for row in public.values()]
    if any(not 0 <= value <= 1 for value in recall):
        raise ValueError('开源题库召回率无效')
    if any(not isinstance(row[field], list) for row in real.values() for field in ('live', 'replay')):
        raise ValueError('真实推送名单不完整')
    metrics = {
        'wiki': sum(row['hit'][STAGE] for row in wiki.values()),
        'chat': sum(row['hit'][STAGE] for row in wiki.values() if row['src'] in ('human', 'team')),
        'real': sum(set(row['live']) == set(row['replay']) for row in real.values()),
        'overlap': sum(len(set(row['live']) & set(row['replay'])) for row in real.values()),
        'locomo': sum(value > 0 for value in recall), 'recall': math.fsum(recall) / len(recall),
    }
    return metrics, wiki, real, public


def compare(root, base, head):
    root = Path(root)
    manifest = read(root / 'manifest.json')
    if (manifest['base'], manifest['head']) != (base, head) or base == head:
        raise ValueError('提交与实测记录不符')
    before, after = scores(root / 'base'), scores(root / 'head')
    if any(left.keys() != right.keys() for left, right in zip(before[1:], after[1:])):
        raise ValueError('两次题目编号不一致')
    changes = []
    for rid, old in before[1].items():
        new = after[1][rid]
        if old['src'] != new['src'] or old['hit'].keys() != new['hit'].keys():
            raise ValueError('题源或步骤不一致')
        if old['hit'][STAGE] != new['hit'][STAGE]:
            changes.append(['wiki', rid, old['hit'][STAGE], new['hit'][STAGE],
                            [step for step in old['hit'] if old['hit'][step] != new['hit'][step]]])
    for index, (key, old) in enumerate(before[2].items()):
        new = after[2][key]
        if old['q'] != new['q'] or set(old['live']) != set(new['live']):
            raise ValueError('真人问题或线上参照不一致')
        if set(old['replay']) != set(new['replay']):
            changes.append(['real', index, len(set(old['live']) & set(old['replay'])),
                            len(set(old['live']) & set(new['replay']))])
    for qid, old in before[3].items():
        new = after[3][qid]
        if old['question'] != new['question'] or old['evidence_sessions'] != new['evidence_sessions']:
            raise ValueError('开源题目或答案依据不一致')
        if old['ret5'] != new['ret5']:
            changes.append(['locomo', qid, old['ret5']['evidence_recall'], new['ret5']['evidence_recall'],
                            [step for step, value in old['steps_sess'].items() if new['steps_sess'].get(step) != value]])
    reasons = [name for name, value in before[0].items() if after[0][name] < value]
    # 量尺校准：线上现行程序原样重放，与线上真实推送一致要 ≥8/10（#3040 验收线）。
    # 不拿 base/head 比线上：develop 上已合未装的记忆改动本来就和线上推得不一样（#3043 实测 6/10）。
    live = indexed(read(root / 'live' / 'real10.json'), lambda row: (row['t'], row['key'], row['bot']), 10)
    aligned = sum(set(row['live']) == set(row['replay']) for row in live.values())
    if aligned < 8:
        reasons.append(f'量尺未对齐线上 {aligned}/10')
    for case in ('continuation', 'recovery', 'isolation'):
        entry = read(root / f'{case}.json')
        if entry['head'] != head or entry['case'] != case or entry['passed'] is not True or not entry['entry']:
            reasons.append(case)
        if not (root / f'{case}.log').read_text(encoding='utf-8').strip():
            reasons.append(case + ' 缺少入口日志')
    return {'before': before[0], 'after': after[0], 'changes': changes, 'blocked': reasons}


def measured(directory, same):
    """已有实测里找一份能代表本次合并的：记录的 base/head 与本次在 TARGETS 上逐字相同（same 判）。
    develop 天天前进，只要记忆相关文件没变，旧 base 的回放仍是同口径，不逼着重跑。"""
    for manifest in sorted((Path(directory) / 'memory').glob('*/manifest.json'), key=lambda f: f.stat().st_mtime, reverse=True):
        try:
            recorded = read(manifest)
            if same(recorded['base'], recorded['head']):
                return recorded['base'], recorded['head']
        except (OSError, KeyError, TypeError, ValueError):
            continue
    return None


def guard(directory, base, head, same=None):
    if same is not None:
        base, head = measured(directory, same) or (base, head)
    root = Path(directory) / 'memory' / head
    try:
        result = compare(root, base, head)
        (root / 'comparison.json').write_text(json.dumps(result, ensure_ascii=False, indent=2), encoding='utf-8')
    except (OSError, KeyError, TypeError, ValueError, AttributeError) as error:
        return f'记忆回归证据缺失或不可比，暂不合并。{error}。出证据：~/work/gen-memory/rig3040/evidence.sh <仓库> {base} {head}，再由隔离桥补入口三项。'
    if result['blocked']:
        return f'记忆回归未通过 {result["blocked"]}，逐题差异见 {root / "comparison.json"}'
    return None
