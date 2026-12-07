"""主线红了：找出弄红它的那次合并，叫醒那件活修；红着时合并闸门只放修它的那一个（修法 1207 第 4 条，#2527）。

出处：12-07 合并前不跑测试（#2478）之后，PR 2810 合进 develop 把主线弄红，没有任何东西通知 #2515，
2811、2812、2813 又叠着合进去；停进度播报的 2813 装不上线，用户等了 40 分钟（notes/why-stupid-1207.修法.md）。

谁用：
- board main-red（桥每 2 分钟和 pr-events 一起调，core/team_pr_events.go）：主线最新出结论的一轮检查是红的，
  找红的那一串里最早的合并提交、它的 PR、PR 标题或分支里的任务板编号，打印一行交给桥叫醒那件活；同一个
  弄红的提交只叫一次，主线转绿就清掉。
- merge-gate guard（合并前的钩子）：目标分支红着就拒绝合并，修复那一个除外：PR 标题或分支带着弄红它的那件活的编号，
  或标题、正文同一行写了修它（fix/修）和那个 PR 号或合并提交的前 7 位。

看哪些仓库和分支：merge-gate 查 GitHub 合并时记一行（拒了也记）进 <登记目录>/merges.jsonl，记过的都看；不写死仓库。
主线红绿只看推到这个分支（push 事件）的检查；被取消、跳过的轮次不算结论。
"""
import json, os, re, shutil, subprocess

EVID = os.environ.get('MERGE_EVIDENCE_DIR') or os.path.expanduser('~/.bothouse/merge-evidence')
BAD = {'failure', 'timed_out', 'startup_failure'}  # 出了结论且是红；cancelled、skipped、neutral 不算结论
GH_TIMEOUT = 15  # 秒：沿用 merge-gate fetch 查 PR 的上限
BOARD_ID_TITLE = re.compile(r'#(\d+)\b')
BOARD_ID_BRANCH = re.compile(r'(?:^|/)(\d+)(?=-|$)')


def _gh():
    return shutil.which('gh') or next((c for c in (os.path.expanduser('~/.local/bin/gh'), '/opt/homebrew/bin/gh',
                                                    '/usr/local/bin/gh') if os.path.isfile(c)), 'gh')


def _gh_json(args):
    try:
        p = subprocess.run([_gh(), *args], capture_output=True, text=True, encoding='utf-8', errors='replace',
                           timeout=GH_TIMEOUT)
    except (OSError, subprocess.SubprocessError):
        return None
    if p.returncode:
        return None
    try:
        return json.loads(p.stdout)
    except ValueError:
        return None


def note_merge(repo, base):
    """merge-gate 查一次 GitHub 合并时记一笔：以后看这个仓库这个分支的主线。记过的不重复记。"""
    if (repo, base) in watched():
        return
    os.makedirs(EVID, exist_ok=True)
    with open(os.path.join(EVID, 'merges.jsonl'), 'a', encoding='utf-8') as f:
        f.write(json.dumps({'repo': repo, 'base': base}) + '\n')


def watched():
    """合并闸门查过合并的 (仓库, 分支)。"""
    out = []
    try:
        with open(os.path.join(EVID, 'merges.jsonl'), encoding='utf-8') as f:
            lines = f.read().splitlines()
    except OSError:
        return out
    for line in lines:
        try:
            r = json.loads(line)
        except ValueError:
            continue
        k = (r.get('repo'), r.get('base'))
        if all(k) and k not in out:
            out.append(k)
    return out


def runs(repo, base):
    """推到 base 的检查轮次（gh 默认条数）。查不到返回 None。"""
    # 条数：12-07 20:24 主线红着时又排进十几轮，gh 默认 20 条把最早红的 acd2d4148 挤出窗口，错叫了 #2522；取到 gh 单页上限 100
    return _gh_json(['run', 'list', '-R', repo, '--branch', base, '--event', 'push', '--limit', '100',
                     '--json', 'headSha,status,conclusion,url,createdAt,workflowName'])


def judge(rs):
    """按提交判红绿：[(sha, 'red'|'green'|'pending', 红的那轮链接)]，新的在前。
    一个提交有一轮红就红；全部出结论且没红、至少一轮成功才绿；还在跑或只有取消/跳过的算 pending。"""
    order, by = [], {}
    for r in sorted(rs, key=lambda r: r.get('createdAt') or '', reverse=True):
        sha = r.get('headSha')
        if sha not in by:
            order.append(sha)
            by[sha] = []
        by[sha].append(r)
    out = []
    for sha in order:
        rr = by[sha]
        red = [r for r in rr if r.get('status') == 'completed' and (r.get('conclusion') or '').lower() in BAD]
        if red:
            out.append((sha, 'red', red[0].get('url') or ''))
        elif all(r.get('status') == 'completed' for r in rr) and any(
                (r.get('conclusion') or '').lower() == 'success' for r in rr):
            out.append((sha, 'green', ''))
        else:
            out.append((sha, 'pending', ''))
    return out


def red_streak(rs):
    """主线现在红着就返回 {'culprit': 最早红的提交, 'url': 它红的那轮, 'latest': 最新红的提交}；绿或判不出返回 None。
    「现在」= 最新一个出了结论的提交；红的那一串往前数到上一个绿的为止，最早那个就是弄红它的。"""
    j = [x for x in judge(rs) if x[1] != 'pending']
    if not j or j[0][1] != 'red':
        return None
    streak = []
    for sha, st, url in j:
        if st != 'red':
            break
        streak.append((sha, url))
    if len(streak) == len(j):  # 窗口里一个绿的都没有：最早红的那个可能在窗口外，不猜（宁可不叫，也不叫错人）
        return {'culprit': None, 'url': streak[-1][1], 'latest': streak[0][0]}
    return {'culprit': streak[-1][0], 'url': streak[-1][1], 'latest': streak[0][0]}


def pr_of_commit(repo, sha):
    """合并提交对应的 PR：{'number','title','branch','url','body'}；查不到 None。"""
    d = _gh_json(['api', f'repos/{repo}/commits/{sha}/pulls'])
    if not d:
        return None
    p = d[0]
    return {'number': p.get('number'), 'title': p.get('title') or '', 'branch': (p.get('head') or {}).get('ref') or '',
            'url': p.get('html_url') or '', 'body': p.get('body') or ''}


def board_id(title, branch):
    """PR 属于任务板哪件活：标题里的 #编号，没有就看分支名开头的编号（fix/2515-judge16）。"""
    m = BOARD_ID_TITLE.search(title or '') or BOARD_ID_BRANCH.search(branch or '')
    return int(m.group(1)) if m else None


def state(repo, base):
    """主线红着：{'culprit','url','latest','pr'(可能 None),'board'(可能 None)}；绿、判不出、查不到返回 None。"""
    rs = runs(repo, base)
    if not rs:
        return None
    s = red_streak(rs)
    if not s:
        return None
    if not s['culprit']:
        s['pr'], s['board'] = None, None
        return s
    s['pr'] = pr_of_commit(repo, s['culprit'])
    s['board'] = board_id(s['pr']['title'], s['pr']['branch']) if s['pr'] else None
    return s


def is_fix(s, title, branch, body):
    """这个 PR 是不是修主线红的那一个：带着弄红它那件活的编号，或同一行写了修它和那个 PR 号、那个提交的前 7 位。"""
    if s.get('board') and board_id(title, branch) == s['board']:
        return True
    if not s.get('culprit'):
        return False
    n = (s.get('pr') or {}).get('number')
    refs = ([rf'#{n}\b'] if n else []) + [re.escape(s['culprit'][:7])]
    # 只提到不算（PR 正文里回放、引用那次红很常见）：同一行要说是修它，「修 #2810」「fixes acd2d41」
    return any(re.search(rf'(?im)^.*(?:\bfix|修).*(?:{r})', f'{title}\n{body}') for r in refs)


def wake_note(repo, base, s):
    """叫醒那件活时交给它的话。"""
    pr = s.get('pr') or {}
    return (f"你合进 {repo} 的 {base} 的合并请求 {pr.get('url') or ''}（合并提交 {s['culprit'][:9]}）在主线上检查失败了，"
            f"失败的那轮：{s['url']}。主线红着，合并闸门只放修它的合并请求，别人都合不进来、也装不上线。"
            f"先打开失败那轮看是哪条用例、为什么红，从根上修；修的合并请求标题带上这件活的编号"
            f"（或写明修的是 #{pr.get('number') or '?'}），合进去后看主线这一轮检查变绿再交回。")
