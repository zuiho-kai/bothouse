"""Lossless structure operations over immutable Git sources (product pipeline).

The model proposes addresses, never bytes of moved facts. Exact source quotes
establish provenance, not natural-language truth. Optional human review binds
supersession to the complete proposed final tree.
"""
import argparse
from collections import Counter
import hashlib
import io
import json
from pathlib import Path
import re
import subprocess
import tarfile

import functools
import posixpath
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))
from forum_rules import FLOOR_TAG, parse as thread_tag  # noqa: E402  forum thread tag at line end: metadata, like lossless


@functools.lru_cache(maxsize=1 << 16)  # check() compares every old block with every final one: a regex per pair was minutes
def key(text):
    """Block text with forum thread tags removed: placing a line in a thread, renumbering floors or moving the
    conclusion only rewrites line-end tags, so coverage compares the facts, not the tags (lossless does the same)."""
    return '\n'.join(FLOOR_TAG.sub('', line) for line in text.split('\n'))


TRAILER = 'Wiki-Block-Coverage: '
PLAN_PREFIX = 'Wiki-Blocks: '
# Source: existing ignored .ingest-work/ namespace, also present in legacy trees.
CATALOG = '.ingest-work/block-sources.json'


def canonical(value):
    return json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(',', ':'))


def digest(value):
    return hashlib.sha256(canonical(value).encode()).hexdigest()


def git(repo, *args, data=None):
    return subprocess.run(['git', *args], cwd=repo, input=data, capture_output=True, check=True).stdout


def revision(repo, sha):
    return git(repo, 'rev-parse', '--verify', '--end-of-options', sha + '^{commit}').decode().strip()


# Git's unresolved merge markers. Shared by ingest's acceptance and the pre-commit hook (#2492).
CONFLICT_MARK = re.compile(r"^(<{7}|>{7})( |$)|^={7}$", re.M)


def tree(repo, sha):
    """Read Markdown without checkout, extraction, hooks or model execution."""
    raw = git(repo, 'archive', revision(repo, sha))
    with tarfile.open(fileobj=io.BytesIO(raw)) as archive:
        return {m.name: archive.extractfile(m).read().decode() for m in archive.getmembers()
                if m.isfile() and m.name.endswith('.md') and not any(p.startswith('.') for p in Path(m.name).parts)
                and Path(m.name).parts[0] not in ('bin', 'tests', 'schema', 'launchd')}


def working_tree(root):
    result = {}
    for path in root.rglob('*.md'):
        rel = path.relative_to(root)
        if any(p.startswith('.') for p in rel.parts) or rel.parts[0] in ('bin', 'tests', 'schema', 'launchd'):
            continue
        if path.is_symlink() or any((root / parent).is_symlink() for parent in rel.parents):
            raise ValueError('block coverage: wiki files and domains must not be symlinks')
        result[rel.as_posix()] = path.read_text(encoding='utf-8')
    return result


def pages(files, indexed=False):
    """Follow the product's MEMORY → nested README indexes, including archived links.

    Inventory includes orphan topics too: deleting their index must not erase facts.
    Like search.py, root files and README navigation are not memory topic pages.
    """
    indexes = {p for p in files if p.endswith('/README.md') and not p.startswith(('.', 'bin/'))}
    reachable = set()
    if indexed:
        todo = ['MEMORY.md']
        while todo:
            path = todo.pop()
            if path in reachable:
                continue
            reachable.add(path)
            for link in re.findall(r'\]\(([^)#]+)(?:#[^)]*)?\)', files.get(path, '')):
                target = posixpath.normpath(posixpath.join(posixpath.dirname(path), link))
                if target in files and not target.startswith(('../', '/')):
                    if target in indexes:
                        todo.append(target)
                    else:
                        reachable.add(target)
    return {p: t for p, t in files.items() if '/' in p and not p.endswith('/README.md') and
            posixpath.dirname(p) + '/README.md' in indexes and
            (not indexed or p in reachable)}


def blocks(path, text):
    """A top-level bullet with its children, or a contiguous prose paragraph.

    Only YAML frontmatter, H1/H2 headings and blank separators are structure.
    Fences, continuations and subheadings inside a block remain original text.
    """
    lines = text.splitlines(keepends=True)
    start = 0
    if lines and lines[0].strip() == '---':
        for number, line in enumerate(lines[1:], 1):
            if line.strip() == '---':
                start = number + 1
                break
    result, current, section, fenced = [], [], '', False
    occurrence = Counter()
    def flush():
        if not current:
            return
        raw = ''.join(line for _, line in current).rstrip('\n')
        identity = (path, section, raw)
        occurrence[identity] += 1
        result.append(dict(id=digest([*identity, occurrence[identity]]), path=path, section=section,
                           line=current[0][0], text=raw))
        current.clear()
    for number, line in enumerate(lines[start:], start + 1):
        if not fenced and (line.startswith('# ') or line.startswith('## ')):
            flush()
            section = line.rstrip('\n') if line.startswith('## ') else ''
        elif not fenced and (not line.strip() or (Path(path).name == 'README.md' and re.match(r'\s*- \[.*?\]\(', line))):
            flush()
        else:
            if not fenced and re.match(r'(?:- |\* |\+ |\d+[.)] )', line):
                flush()
            current.append((number, line))
            if line.lstrip().startswith((chr(96) * 3, '~~~')):
                fenced = not fenced
    flush()
    return result


def inventory(repo, sources):
    by_id, snapshots = {}, []
    for sha in sources:
        rows = [row for path, text in pages(tree(repo, sha)).items() for row in blocks(path, text)]
        snapshots.append(rows)
        for row in rows:
            by_id.setdefault(row['id'], row)
    return by_id, snapshots


def freeze(repo, sources, source=''):
    commits = list(dict.fromkeys(revision(repo, sha) for sha in sources))
    for sha in commits:
        # Source: pending snapshots may be amended; both conflict sides need durable source refs.
        git(repo, 'update-ref', 'refs/wiki-ingest/sources/' + sha, sha)
    blob = git(repo, 'hash-object', '-w', '--stdin', data=(source or '').encode()).decode().strip()
    git(repo, 'update-ref', 'refs/wiki-ingest/source-inputs/' + blob, blob)
    return dict(sources=commits, input=blob, plan=dict(moves=[], updates=[]))


def catalog(repo, root, coverage):
    by_id, _ = inventory(repo, coverage['sources'])
    # Source: each exact frozen block already has a program-owned identity.
    # Number only this call's catalog; persist full IDs so resumed sources may grow.
    refs = dict(enumerate(sorted(by_id), 1))
    numbers = {identity: ref for ref, identity in refs.items()}
    plan = {kind: [dict(intent, block=numbers.get(intent['block'], intent['block']))
                   for intent in intents] for kind, intents in coverage['plan'].items()}
    path = root / CATALOG
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(canonical(dict(sources=coverage['sources'],
                                  blocks=[dict(by_id[identity], ref=ref) for ref, identity in refs.items()],
                                  plan=plan)) + '\n', encoding='utf-8')
    return refs


INSTRUCTION = '''
LOSSLESS BLOCK CONTRACT (overrides instructions to rewrite old facts):
Read .ingest-work/block-sources.json for immutable old blocks, locations and original text.
Select a block using its integer ref from this catalog; never retype or shorten its hash ID.
The program resolves that exact ref to the original ID before saving or validating the plan.
Refs belong only to the current catalog. On resume, read it again; do not reuse earlier refs.
Leave existing fact blocks intact. You may append new facts and prepare page frontmatter,
H1/H2 headings, domain indexes and log entries. To split/move, do NOT rewrite or copy old facts.
Return exactly one line before the final Wiki-Capacity line:
Wiki-Blocks: {"moves":[{"block":1,"to":"domain/topic.md","section":"## Key facts"}],"updates":[]}
Use the actual language/schema section heading. The program reads original bytes and executes moves.
Use empty lists when no moves/updates are needed. Old blocks absent from a searchable topic/archive
are rejected regardless of additions or net line count. Pure splitting may not add or change facts.
On correction/resume, keep all still-applicable operations from the catalog's saved plan.
For a factual update, use an updates entry with block (the integer ref), to, section, text (one complete replacement
block), source {line: exact line number in the original TRANSCRIPT, quote: that exact line},
and reason (the explicit supersession relation). Updates cannot be hidden in a move.
The program validates exact source quotes, supersession reasons and the complete final tree.
Valid updates are delivered automatically together with new facts and checkpoint progress.
Preserve both sides of a conflict; a newer-looking value alone never proves supersession.
'''


def instruction(review_required=False):
    if not review_required:
        return INSTRUCTION
    return INSTRUCTION.replace(
        'Valid updates are delivered automatically together with new facts and checkpoint progress.',
        'An independent reviewer must approve the exact final tree before delivery. '
        'Unapproved updates remain pending with offsets unchanged.')


def plan_output(output, refs=None):
    lines = [line for line in output.splitlines() if line.startswith(PLAN_PREFIX)]
    if not lines:
        return dict(moves=[], updates=[])  # legacy appends still undergo complete coverage
    if len(lines) != 1:
        raise ValueError('block plan: expected exactly one Wiki-Blocks line')
    plan = json.loads(lines[0][len(PLAN_PREFIX):])
    if not isinstance(plan, dict) or set(plan) != {'moves', 'updates'}:
        raise ValueError('block plan: expected moves and updates lists')
    if not all(isinstance(plan[k], list) for k in plan):
        raise ValueError('block plan: moves and updates must be lists')
    for intents in plan.values():
        for intent in intents:
            block = intent.get('block') if isinstance(intent, dict) else None
            if isinstance(block, str):
                continue  # Legacy full IDs still face exact frozen-inventory validation.
            if type(block) is not int or refs is None or block not in refs:
                raise ValueError('block plan: unknown or invalid catalog reference')
            intent['block'] = refs[block]
    return plan


def remove_block(text, row):
    lines = text.splitlines(keepends=True)
    first = row['line'] - 1
    stop = first + len(row['text'].splitlines())
    return ''.join(lines[:first] + lines[stop:])


def append_block(text, section, raw, create=False):
    """Append a block at the end of its H2 section. `create` (pure splits, #2508): a missing H2 is added at the page
    end, and '' (the text under the H1) goes before the first H2; a model-built page need not carry every heading."""
    lines = text.splitlines(keepends=True)
    if create and section == '':
        stop = next((i for i, line in enumerate(lines) if line.startswith('## ')), len(lines))
        before = ''.join(lines[:stop]).rstrip('\n')
        return before + '\n\n' + raw + '\n' + ('\n' + ''.join(lines[stop:]) if stop < len(lines) else '')
    starts = [i for i, line in enumerate(lines) if line.rstrip('\n') == section]
    if create and not starts and section.startswith('## '):
        return text.rstrip('\n') + '\n\n' + section + '\n' + raw + '\n'
    if len(starts) != 1 or not section.startswith('## '):
        raise ValueError('block plan: destination requires exactly one existing H2 section')
    stop = next((i for i in range(starts[0] + 1, len(lines)) if lines[i].startswith('## ')), len(lines))
    before = ''.join(lines[:stop])
    # a paragraph right under a list item reads as its continuation (one merged block): keep a blank line before it
    gap = '\n\n' if create and not re.match(r'(?:- |\* |\+ |\d+[.)] )', raw) else '\n'
    return before.rstrip('\n') + gap + raw + '\n' + ''.join(lines[stop:])


def split_units(rows, single_page=None):
    """Connected components of blocks sharing a thread, including multi-thread blocks."""
    parent = {}

    def find(node):
        while parent.setdefault(node, node) != node:
            node = parent[node]
        return node

    for row in rows:
        for tag in map(thread_tag, row['text'].splitlines()):
            if tag and (single_page is None or tag.tid in single_page):
                parent[find(row['id'])] = find(tag.tid)
    units = {}
    for row in rows:
        units.setdefault(find(row['id']), []).append(row)
    return list(units.values())


def own_split(repo, coverage, files):
    """#2508: complete a pure split's plan from the tree the model built, so the program places every block.

    1. A block the model moved itself, byte for byte, without declaring it counts as declared to where it put it.
    2. A source page the model removed (moved to <d>/<X>/<X>.md, its split overview) hands every block it did not
       declare elsewhere to its heir: that overview, else the page most of its declared blocks went to.
    3. Whole threads (用户 11-30 记忆论坛一帖一个对象): the blocks of a 帖 that sat on one page before end on one page
       after — the page most of them go to (ties: where its first block goes). Their sections follow that page.
    The model only proposes an address per block; placing the bytes, and keeping threads whole, is the program's."""
    by_id, snapshots = inventory(repo, coverage['sources'])
    plan = coverage['plan']
    moves = {m['block']: dict(m) for m in plan.get('moves', ()) if m.get('block') in by_id}
    indexed = pages(files, indexed=True)
    location = lambda row: (row['path'], row['section'], key(row['text']))
    rows = sorted(by_id.values(), key=lambda r: (r['path'], r['line']))
    before = Counter(location(row) for row in snapshots[-1])
    present = Counter(location(row) for path, text in indexed.items() for row in blocks(path, text))
    missing, extra = before - present, present - before
    for row in rows:
        if row['id'] in moves or not missing[location(row)]:
            continue
        found = next((loc for loc in sorted(extra) if extra[loc] and loc[2] == key(row['text'])), None)
        if found:
            moves[row['id']] = dict(block=row['id'], to=found[0], section=found[1])
            missing[location(row)] -= 1
            extra[found] -= 1
    for gone in sorted({row['path'] for row in rows} - set(files)):
        own = [row for row in rows if row['path'] == gone]
        stem = posixpath.basename(gone)[:-3]
        overview = posixpath.join(posixpath.dirname(gone), stem, stem + '.md')
        votes = Counter(moves[row['id']]['to'] for row in own if row['id'] in moves)
        heir = overview if overview in indexed else (votes.most_common(1)[0][0] if votes else None)
        for row in own:
            if heir and row['id'] not in moves:
                moves[row['id']] = dict(block=row['id'], to=heir, section=row['section'])
    goes = lambda row: moves[row['id']]['to'] if row['id'] in moves else row['path']
    home = {}
    for row in snapshots[-1]:
        for tag in filter(None, map(thread_tag, row['text'].splitlines())):
            home.setdefault(tag.tid, set()).add(row['path'])
    for group in split_units(rows, {tid for tid, paths in home.items() if len(paths) == 1}):
        if len({goes(row) for row in group}) < 2:
            continue
        votes = Counter(goes(row) for row in group)
        top = max(votes.values())
        target = next(goes(row) for row in group if votes[goes(row)] == top)
        there = [moves[row['id']]['section'] for row in group if goes(row) == target and row['id'] in moves]
        for row in group:
            if goes(row) == target:
                continue
            if target == row['path']:
                moves.pop(row['id'], None)
                continue
            section = row['section'] if row['section'] in there or not there else there[0]
            moves[row['id']] = dict(block=row['id'], to=target, section=section)
    order = {row['id']: n for n, row in enumerate(rows)}
    return dict(plan, moves=sorted(moves.values(), key=lambda m: order[m['block']]))


def render(repo, coverage, files, kind):
    """Validate the entire plan, then render in memory; no partial writes on failure."""
    result = dict(files)
    by_id, snapshots = inventory(repo, coverage['sources'])
    plan, seen = coverage['plan'], set()
    source = git(repo, 'cat-file', 'blob', coverage['input']).decode().splitlines()
    destinations = pages(files, indexed=True)
    # Source: frozen snapshots are alternative versions, not additive copies.
    location = lambda row: (row['path'], row['section'], key(row['text']))
    expected = Counter()
    for snapshot in snapshots:
        expected |= Counter(location(row) for row in snapshot)
    affected, planned = set(), []
    for operation in ('moves', 'updates', 'edits'):
        for intent in plan.get(operation, ()):
            if not isinstance(intent, dict) or intent.get('block') not in by_id or intent['block'] in seen:
                raise ValueError('block plan: unknown or duplicate source block')
            seen.add(intent['block'])
            old = by_id[intent['block']]
            target, section = intent.get('to'), intent.get('section')
            if target not in destinations or not isinstance(section, str):
                raise ValueError('block plan: destination must be an indexed wiki topic/archive')
            raw = old['text']
            if operation == 'edits':
                # Program-owned in-place edit (#2126): same page, every old line kept on that page.
                raw = intent.get('text', '')
                replacement = blocks(target, raw) if isinstance(raw, str) else []
                if (kind == 'restructure' or target != old['path'] or len(replacement) != 1
                        or replacement[0]['text'] != raw or lost_lines(old['text'], files.get(target, ''))):
                    raise ValueError('block plan: program edit must keep every old line on the same page')
            if operation == 'updates':
                if kind == 'restructure':
                    raise ValueError('block plan: a pure split cannot update facts')
                evidence = intent.get('source', {})
                line, quote = evidence.get('line'), evidence.get('quote')
                if (not isinstance(line, int) or isinstance(line, bool) or not 1 <= line <= len(source)
                        or not isinstance(quote, str) or not quote.strip() or source[line - 1] != quote
                        or not isinstance(intent.get('reason'), str) or not intent['reason'].strip()):
                    raise ValueError('block plan: update needs exact frozen transcript line and supersession reason')
                raw = intent.get('text', '')
                replacement = blocks(target, raw) if isinstance(raw, str) else []
                if len(replacement) != 1 or replacement[0]['text'] != raw:
                    raise ValueError('block plan: replacement must be exactly one body block')
            origin, destination = location(old), (target, section, key(raw))
            expected[origin] -= 1
            expected[destination] += 1
            affected.update((origin, destination))
            planned.append((origin, destination))
    # Render counts together so identical source blocks retain their multiplicity.
    # Re-rendering the final tree is idempotent, including same-page section moves.
    raws = {}
    for operation in ('moves', 'updates', 'edits'):
        for intent in plan.get(operation, ()):
            text = intent.get('text') if operation != 'moves' else by_id[intent['block']]['text']
            raws.setdefault(key(text), text)
    # one frozen source: a fresh split (ingest runs a split fresh once main rewrote its pages); a resumed candidate
    # with several sources keeps the declared-operations render below
    split = kind == 'restructure' and len(coverage['sources']) == 1
    if split:
        # #2508: a pure split is program-owned. The model only builds pages, headings and indexes and names where each
        # block goes; every body byte on a page it touched comes from the frozen sources. A copy it typed (12-07: the
        # whole page renamed into <d>/<X>/<X>.md while its blocks were also declared moved: 65 duplicates), a line it
        # added or rewrote, or a block it dropped is put back to exactly what sources + plan say, so the body multiset
        # equals its sources by construction instead of being rejected every round. Pages it did not touch are left
        # alone (newest main decides them); expectations there come from the newest source, not older snapshots.
        newest = pages(tree(repo, coverage['sources'][-1]))
        own = Counter(location(row) for row in snapshots[-1])
        for (origin, destination) in planned:
            own[origin] -= 1
            own[destination] += 1
        touched = {p for p in set(pages(files)) | set(newest) if files.get(p) != newest.get(p)}
        touched |= {loc[0] for loc in affected}
        for path in sorted(touched):
            for row in blocks(path, files.get(path, '')):
                affected.add(location(row))
        for loc in own:
            if loc[0] in touched and own[loc] > 0:
                affected.add(loc)
        for row in by_id.values():
            raws.setdefault(key(row['text']), row['text'])
    for path, section, bare in sorted(affected):
        desired = own[(path, section, bare)] if split else expected[(path, section, bare)]
        if split and desired > 0 and path not in result:
            raise ValueError(f'block plan: {path} was removed but {desired} of its block(s) have no destination')
        matches = [row for row in blocks(path, result.get(path, ''))
                   if key(row['text']) == bare and row['section'] == section]
        for row in reversed(matches[max(desired, 0):]):
            result[path] = remove_block(result[path], row)
        for _ in range(max(0, desired - len(matches))):
            result[path] = append_block(result[path], section, raws.get(bare, bare), create=split)
    return result


def lost_lines(old, page):
    """Non-blank lines of an old block that no longer appear (stripped) anywhere on the page."""
    have = {FLOOR_TAG.sub('', line).strip() for line in page.splitlines()}
    return [line for line in old.splitlines() if line.strip() and FLOOR_TAG.sub('', line).strip() not in have]


def scripted_moves(repo, coverage, files, edits=()):
    """Record exact relocations made by program callbacks, never model edits.

    Match full raw blocks and occurrence counts. Changed or missing text has no
    matching destination and still fails the ordinary coverage check.
    edits: [(path, old block text, new block text)] the program itself reported
    for its own in-place rewrites (#2126: reflect adds evidence / refreshes the
    effect line of a lesson); recorded only when every old line stays on that page.
    """
    by_id, snapshots = inventory(repo, coverage['sources'])
    location = lambda row: (row['path'], row['section'], key(row['text']))
    before = Counter()
    for snapshot in snapshots:
        before |= Counter(location(row) for row in snapshot)
    after = Counter(location(row) for path, text in pages(files, indexed=True).items() for row in blocks(path, text))
    missing, extra = before - after, after - before
    moves, edited = [], []
    for path, old, new in edits:
        row = next((r for r in by_id.values() if r['path'] == path and key(r['text']) == key(old)
                    and missing[location(r)] and r['id'] not in {e['block'] for e in edited}), None)
        if not row:
            # The program edits a bullet with its indented lines; a block may go on after them (a 「### 原页」 subheading
            # and the lines under it). The edit is then of that part of the block (#2607: the 12-07 reflection).
            row = next((r for r in by_id.values() if r['path'] == path and r['text'].startswith(old + '\n')
                        and missing[location(r)] and r['id'] not in {e['block'] for e in edited}), None)
            if row:
                old, new = row['text'], new + row['text'][len(old):]
        destination = next((loc for loc in sorted(extra) if extra[loc] and loc[:1] == (path,) and loc[2] == key(new)), None)
        if row and destination and not lost_lines(old, files.get(path, '')):
            edited.append(dict(block=row['id'], to=path, section=destination[1], text=new))
            missing[location(row)] -= 1
            extra[destination] -= 1
    for row in by_id.values():
        origin = location(row)
        if not missing[origin]:
            continue
        destination = next((loc for loc in sorted(extra) if extra[loc] and loc[2] == key(row['text'])), None)
        if destination:
            moves.append(dict(block=row['id'], to=destination[0], section=destination[1]))
            missing[origin] -= 1
            extra[destination] -= 1
    return dict(moves=moves, updates=[], edits=edited) if edited else dict(moves=moves, updates=[])


def review_key(coverage, files, kind):
    return digest(dict(sources=coverage['sources'], input=coverage['input'],
                       plan=coverage['plan'], final=files, kind=kind))


def review_path(repo, key):
    return repo / '.ingest-archives' / 'block-reviews' / (key + '.json')


def reviewed(repo, coverage, files, kind):
    # Source: legacy contracts required a receipt; delivered commits keep their recorded policy.
    if not coverage['plan']['updates'] or not coverage.get('review_required', True):
        return True
    key = review_key(coverage, files, kind)
    path = review_path(repo, key)
    if not path.is_file():
        return False
    receipt = json.loads(path.read_text(encoding='utf-8'))
    return receipt.get('subject') == key and bool(receipt.get('reviewer')) and bool(receipt.get('reason'))


def materialize(repo, root, coverage, kind):
    files = working_tree(root)
    final = render(repo, coverage, files, kind)
    if not reviewed(repo, coverage, final, kind):
        return 'block review required: exact source is valid; supersession needs independent content review'
    for path, text in final.items():
        if files.get(path) != text:
            (root / path).write_text(text, encoding='utf-8')
    return ''


def check(repo, coverage, files, kind='ingest'):
    """Prove exact body coverage and declared relocation, not natural-language truth."""
    by_id, snapshots = inventory(repo, coverage['sources'])
    final = pages(files, indexed=True)
    # #2492: a page main itself already holds outside the index (12-06 a hand commit added wechat-reads-1206.md
    # without its README line) is main's defect, not this candidate's loss: every batch was refused for its blocks
    # and 34 sessions paused. Such a page counts where it is while it stays unindexed; the pre-commit hook and lint
    # report it, and a candidate still owes every block it moves off it.
    newest_tree = tree(repo, coverage['sources'][-1])
    unindexed = set(pages(newest_tree)) - set(pages(newest_tree, indexed=True))
    final = {**{p: t for p, t in pages(files).items() if p in unindexed and p not in final}, **final}
    rows = [row for path, text in final.items() for row in blocks(path, text)]
    counts = Counter(key(row['text']) for row in rows)
    # set lookups, not a scan of every final block per old block (O(old x final) made a fresh clone's recovery hang)
    on_page = {(row['path'], key(row['text'])) for row in rows}
    placed = {(row['path'], row['section'], key(row['text'])) for row in rows}
    updates = {intent['block']: intent for intent in coverage['plan']['updates']}
    edits = {intent['block']: intent for intent in coverage['plan'].get('edits', ())}
    # Old pending sources keep immutable provenance, but an accepted intervening
    # delivery may already have relocated them. Follow its declared operations,
    # rather than requiring every historical source path to exist again.
    relocated = {}
    # Source sections may differ across frozen versions of the same page.
    # Like at_source below, identify the unchanged source by path + exact bytes;
    # the declared destination still includes its section and counts stay exact.
    for intent in coverage['plan']['moves']:
        row = by_id[intent['block']]
        relocated.setdefault((row['path'], key(row['text'])), set()).add(
            (intent['to'], intent['section'], key(row['text'])))
    if len(coverage['sources']) > 1:
        commits = git(repo, 'rev-list', '--reverse', '--ancestry-path',
                      coverage['sources'][0] + '..' + coverage['sources'][-1]).decode().splitlines()
        for commit in commits:
            delivered = from_message(git(repo, 'show', '-s', '--format=%B', commit).decode())
            if not delivered or not delivered['plan']['moves']:
                continue
            original, _ = inventory(repo, delivered['sources'])
            for intent in delivered['plan']['moves']:
                row = original[intent['block']]
                origin = (row['path'], key(row['text']))
                destination = (intent['to'], intent['section'], key(row['text']))
                relocated.setdefault(origin, set()).add(destination)
    errors, required = [], Counter()
    # Direct acceptance/deliver/recovery may not bypass the program-owned writer.
    if render(repo, coverage, files, kind) != files:
        errors.append('block coverage: declared operations have not been materialized')
    if not reviewed(repo, coverage, files, kind):
        errors.append('block review required: supersession has no receipt for this exact final tree')
    # A pending candidate rebased onto newer main keeps its old base as a source. Main's own accepted commits since
    # then rewrote or removed blocks of that base; those are main's decision, not this candidate's loss (#2126: the
    # 11-27 reflection, saved a day earlier, was held for 242 pages that the day's ingests had edited in place).
    # Only text main no longer has anywhere is exempt (a block main merely relocated still needs a declared move), and
    # only for an ancestor of the newest source: a saved candidate's own tree still counts in full.
    newest = coverage['sources'][-1]
    current = Counter(key(row['text']) for row in snapshots[-1])
    # #2326: where newest main itself has each text. A block main relocated by an ordinary commit (no coverage trailer:
    # a person or another session moving a page or a line) is placed by main, and main's own snapshot is checked in
    # full below, so for an older source its new place in main counts as its destination. 12-02 c1dfb0126 moved
    # finished to-dos to nov01-followups.md and 12-04 moved reads/agents pages into proactive/: the pending
    # reflections of 12-02 and 12-03 were refused three nights for text main had only moved.
    main_at = {}
    for row in snapshots[-1]:
        main_at.setdefault(key(row['text']), set()).add((row['path'], row['section'], key(row['text'])))
    for sha, snapshot in zip(coverage['sources'], snapshots):
        superseded = sha != newest and subprocess.run(['git', 'merge-base', '--is-ancestor', sha, newest], cwd=repo,
                                                      capture_output=True).returncode == 0
        if superseded:
            snapshot = [row for row in snapshot if key(row['text']) in current]
        expected = Counter(key(row['text']) for row in snapshot if row['id'] not in updates and row['id'] not in edits)
        if superseded:  # an occurrence main itself dropped is not owed either
            expected &= current
        required |= expected
        for old in snapshot:
            if old['id'] in updates or old['id'] in edits:
                continue
            locations = {(old['path'], old['section'], key(old['text']))}
            if superseded:
                locations |= main_at.get(key(old['text']), set())
            todo = list(locations)
            for origin in todo:
                for destination in relocated.get((origin[0], origin[2]), ()):
                    if destination not in locations:
                        locations.add(destination)
                        todo.append(destination)
            at_source = (old['path'], key(old['text'])) in on_page or not locations.isdisjoint(placed)
            if not at_source:
                errors.append(f"block coverage: {old['path']}:{old['line']} ({old['id']}) has no declared searchable destination")
    for text, count in (required - counts).items():
        errors.append(f'block coverage: {count} original block occurrence(s) missing: {text}')
    for intent in updates.values():
        if not any(row['path'] == intent['to'] and row['section'] == intent['section']
                   and key(row['text']) == key(intent['text']) for row in rows):
            errors.append('block coverage: reviewed replacement is absent')
        old = by_id[intent['block']]
        if any(row['path'] == old['path'] and row['section'] == old['section']
               and key(row['text']) == key(old['text']) for row in rows):
            errors.append('block coverage: superseded block is still presented as current at its source')
    for block, intent in edits.items():
        old = by_id[block]
        if not any(row['path'] == intent['to'] == old['path'] and row['section'] == intent['section']
                   and key(row['text']) == key(intent['text']) for row in rows):
            errors.append(f"block coverage: {old['path']}:{old['line']} ({block}) program edit is absent")
        elif lost_lines(old['text'], files.get(old['path'], '')):
            errors.append(f"block coverage: {old['path']}:{old['line']} ({block}) program edit dropped old lines")
    if kind == 'restructure' and counts != required:
        errors.append('block coverage: pure split body multiset differs from its frozen sources')
    return errors


def from_message(message):
    lines = [line for line in message.splitlines() if line.startswith(TRAILER)]
    if len(lines) > 1:
        raise ValueError('block coverage: duplicate coverage trailers')
    return json.loads(lines[0][len(TRAILER):]) if lines else None


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('action', choices=['show', 'approve'])
    parser.add_argument('--repo', type=Path, required=True)
    subject = parser.add_mutually_exclusive_group(required=True)
    subject.add_argument('--session')
    subject.add_argument('--candidate', help='saved maintenance review commit')
    parser.add_argument('--reviewer')
    parser.add_argument('--reason')
    args = parser.parse_args()
    import os
    if os.environ.get('WIKI_INGEST'):
        parser.error('a model ingest process cannot approve its own candidate')
    ref = 'refs/wiki-ingest/pending/' + args.session if args.session else args.candidate
    sha = revision(args.repo, ref)
    message = git(args.repo, 'show', '-s', '--format=%B', sha).decode()
    pending = next((json.loads(line.partition(': ')[2]) for line in message.splitlines()
                    if line.startswith('Wiki-Ingest-Pending: ')), None)
    coverage = pending['coverage'] if pending else from_message(message)
    if coverage is None:
        parser.error('candidate has no frozen block coverage')
    kind = coverage.get('kind', 'ingest')
    final = render(args.repo, coverage, tree(args.repo, sha), kind)
    key = review_key(coverage, final, kind)
    if args.action == 'show':
        by_id, _ = inventory(args.repo, coverage['sources'])
        print(canonical(dict(subject=key, candidate=sha, sources=coverage['sources'],
                             transcript=git(args.repo, 'cat-file', 'blob', coverage['input']).decode(),
                             updates=[dict(before=by_id[i['block']], intent=i) for i in coverage['plan']['updates']],
                             proposed_final=final)))
        return
    held = pending and pending['stage'] == 'review'
    if not pending:
        held = git(args.repo, 'rev-parse', '--verify', 'refs/wiki-ingest/reviews/' + sha).decode().strip() == sha
    if not held or not args.reviewer or not args.reason:
        parser.error('approval requires review-stage pending candidate, reviewer and content-review reason')
    path = review_path(args.repo, key)
    path.parent.mkdir(parents=True, exist_ok=True)
    receipt = dict(subject=key, candidate=sha, reviewer=args.reviewer, reason=args.reason)
    with path.open('x', encoding='utf-8') as stream:
        stream.write(canonical(receipt) + '\n')
    print('Content review recorded; candidate remains pending until ordinary acceptance and delivery: ' + key)


if __name__ == '__main__':
    main()
