#!/usr/bin/env python3
"""任务板：谁手上有哪件事、做在哪（分支/PR/路径）、做到哪一步。

用户原话（2026-10-22）：「核心是为什么他不能共享进度……他应该能看到为什么从开始找」；
提议任务板后：「可以的，核心要区分一下，让jev判断，是给谁回的」。

- 每条一行：事情、分支/PR/路径、状态、谁在做、更新时间。存 <BOARD_DIR>/board.jsonl（不叫 .json：
  cc-connect 把 team 目录下的 *.json 当队友状态文件读，core/team.go teamSummary）。
- 读：ctxsvc.context 把整张板附进每个 bot 每轮的上下文（板子变了才重推）；gate 判收件人时也读（gate.addressee）。
- 写：../lead/board（本文件的命令行）。
- 事件：add/update/pause/交回/退回/done 往同目录 board-events.jsonl 追一行，供团队工作台地图飞光（Issue #876）。
- BOARD_DIR：环境变量，默认 <GATE_SETUP_DIR>/team（GATE_SETUP_DIR 不设 = 产品数据目录，见 datadir.py，同 gate 和 lead.py）；
  建议设成 cc-connect 的 team_status_dir，和队友状态放一起。

用法：
  board                                  # 列出进行中的事：在聊天频道里跑只列本频道的（别的频道只计数），工作区列它绑的
  board list --all                       # 全表，每行标来源频道；别的频道的活只看，改要到派活的频道（#836）
  board add <事情> <分支/PR/路径> <状态> <谁> --short 短名 [--next 几点看] [--depends-on 编号,编号] [--review-target <#编号>] [--kind review|task]   # 新加一条，打印编号
                                         #   活名（≤20 字）上团队板；标题或短名含复审/复核/审查/评审/审稿/终审时须显式指定 --review-target 或 --kind
  board kind <编号> review|task [--review-target <#编号>|none]  # 纠正既有条目的任务类型（review/task）与复审目标编号；改 task 时自动清 review_target
  board goal "<用户原话>" --short 目标名 [--depends-on 当前一步]   # 挂长程目标：当前一步收口桥当场叫主角色派下一步，
                                         #   交活 th give --goal <编号> 换成新一步；目标做完或用户叫停 board done <编号>（#2475）
  board goal-handoff <目标编号> <项目名> <理由>  # 明确交棒，保留历次负责人和理由
  board depends <编号> <编号,编号|none>  # 改前置：这几件都 done / accepted 后桥当场叫本频道主角色接这件（只叫一次）；
                                         #   拒绝依赖自己、成环、板上和完成记录里都没有的编号；none 清掉（#2619）
  board update <编号> <状态> [分支/PR/路径] [谁] [--next 几点看]
                                         #   状态只是展示文字，写什么都不结束这件；结束用 board done / accepted
  board move <编号> --to <频道会话 key> [理由]   # 改这件活的归属频道（唯一改法，留痕）；交回、放行、看门都跟着走
  board backfill-owner [--apply]                # 没记归属的旧条目一次性补（默认只预演）；补不出的标归属未知
  board next <编号> <几点> | --restore <JSON>  # 只改「下次看」（later 专用，要 BOARD_LATER=1）；打印改前记录和事情
  board done <编号> <返工次数> [原因] [--cross-channel <授权理由>]
                                         # 结束：移出任务板，记进 board-done.jsonl；返工次数必填，大于 0 时原因必填；
                                         #   默认禁止跨频道结束，显式带 --cross-channel <授权理由> 时留痕跨频道收口（仍受隔离边界限制）
  board archive <编号> <理由> [--superseded-by <替代编号或依据>] [--cross-channel <授权理由>]
                                         # 作废/替代归档：把已过时或被替代的条目（含受保护目标/步骤）移出任务板并写入审计记录，
                                         #   不算已完成，不影响 board done 正常验收门禁；同样受频道与隔离边界限制
  board rework [天数]                    # 最近 14 天的返工次数和原因
  board backlog                          # 列出待办：排在 bug 后面的小问题、非阻塞的验收发现。默认列表和置顶团队板都不显示它们
  board backlog <编号...> [--why 原因]     # 把条目挪进待办：留在板上（不删、不进 board-done.jsonl），默认列表和置顶团队板
                                         #   只留一行「待办 N 件」；条目在工作区里时同 pause 放回工作区。恢复用 board resume <编号>
  board pause <编号> <结论>               # 暂停：结论一行写全三件（现在能定什么、还缺什么、下一棒是谁），缺了就拒绝。
                                         #   留在板上、团队板单列「暂停」块，不算做完、不进 board-done.jsonl；
                                         #   条目在工作区里时同时 <桥> workspace park：那里没别的活就放回池子、清会话
                                         #   （恢复用 th again <编号> "<话>"，能回原工作区就回，不保证）
  board resume <编号>                     # 恢复：回到「在做」
  board hold [编号...] [--why 原因]        # 为集中发布暂停：标「为发布暂停」，不放回工作区、不清会话；不给编号 = 板上所有
                                         #   在工作区里、没交回、没暂停的条目。看门不把这期间的报错算失败；桥重启（发布切换）
                                         #   后自动去掉标记、叫原工作区从停点续（core/team_release_hold.go）
  board unhold [编号...] [--landed <提交>] # 发布没切（取消/改期）时手动去掉「为发布暂停」；不给编号 = 全部
  board occupy <编号> <机器> <几点必关> [谁] # 登记这件活占着一台计费机器到几点（HH:MM 或 MM-DD HH:MM）：同一台机器别的活占着就拒，
                                         #   th give / th again 碰到别人占着的机器也拒；打印开机命令自带到点必关的写法（#2880）
  board occupy <编号> --off               # 机器关了，撤掉占用（活 done 或过了必关时刻也自动不算）
  board pr <编号> <GitHub PR URL> no-deploy|deploy  # 派活人绑定本代次 PR 和交接部署范围
  board stage <编号> 样|全量 [--product 成品] [--ref 原件 ...]   # 成品活先交一小段样、用户认了才铺开全量（#1904）：
                                         #   登记这件活做到哪一段、成品和原件在哪（路径或链接；--ref 给了就整份换）。
                                         #   进「全量」前要有用户认可记录（board approve），没有就拒绝
  board approve <编号> --file <用户认的那份> --quote "<用户原话>" [--locked "<不许动的部分>" ...]
                                         #   记一次用户认可（只追加，不能改、不能删）；本地文件记 sha256，链接留空
  board compare <编号> [--product 成品文件] [--quote "<用户原话>" ...]   # 交给用户前出对照件（#1904）：干净模型（不带工具）
                                         #   只看用户原话、原件或最新认可样、成品，写最大的三处差别，带成品指纹记进交付记录。
                                         #   用户原话取 --quote、交接「用户原话」节、认可记录里的原话；发成品时把三处差别带在话里
  board deliver <编号>                    # 打印这件活的交付记录（<BOARD_DIR>/deliver/<编号>.json，格式见 deliver.py）
  board tier <编号> simple|complex         # 验收档位：不标=简单档（设置里选的便宜模型先审）；审的人拿不准标 complex，
                                         #   桥换复杂档的审核人再审一遍（用户 2026-11-04「简单的交给便宜模型」）
  board review-fix <编号> --by <复审人> [--commit <提交>] [--original-author <原作者>] [--note "<摘要>"] [--drift] [--limit <上限>]
                                         # 复审顺手修登记与身份互换：追加新提交后切由原作者（或上一修复作者）核验增量，禁自审，超限或需求分歧升级待拍板
  board review-resolve <编号> --note "<拍板结论>" [--by <拍板人>] [--reset-count]
                                         # 明确拍板解除 escalated 升级态（最近修复作者不得自审解除，解除后仍保留防自审约束）
  board watch-pr <编号> <GitHub PR URL>   # 这件事暂停在「等外部」时盯这个合并请求：有新评论、新审核、检查失败或跑完、合并或关闭，
                                         #   桥几分钟内交回工作区接着做（交回正文里的合并请求链接桥自动记，这条用来手动补）
  board main-red                        # 主线红了：找弄红它的合并对应的活，打印要叫醒的（桥每 2 分钟调，见 _main_red.py）
  board pr-events                       # 查一遍暂停在「等外部」的条目盯的合并请求（桥每 2 分钟调）；有新动静才改「再看」时间并打印，没有就不出声
  board merged                          # 核对绑定 PR：已合并且不部署转待收口（不代替验收）；要部署的转「等发布」（不算卡住）
  board deployed-changes <旧版本> <运行版本> <PR号...>  # 只读，返回新版本新增且已合并的 PR 号与提交，供原频道合并补报
  board deployed <提交> [编号...]         # 桥以 <提交> 版本起来后（桥自己会跑）：等发布的条目已含在这次部署里的转「待上线验收」，
                                         #   桥自动派非作者去做上线验收；查不到（gh 失败）的先不动，下次再核
  board link <编号> <卡片链接>             # 给这件事挂一张公开任务卡（Discord 消息链接），board 列表那行末尾出「卡 链接」
  board post <编号> <帖子链接>             # 桥开的任务帖子（Discord「任务」帖子区，core/team_task_forum.go）挂到这件事，列表那行末尾出「帖 链接」
  board refresh                          # 把一小时没进展的工作区条目转暂停（停滞检查定时调用），再自动收起没用的暂停条目
  board slim [--dry-run]                 # 把超长 closure_original 无损外置到 closure-originals/，压缩 board.jsonl / board-done.jsonl 体积
  board unslim [--dry-run]               # 无损回退：将全部 closure_original_file 保字节还原为内联字段并逐条校验，确认零外置残留
  board prune [--dry-run]                # 只做自动收起（--dry-run 只列不动）；收起的条目 board resume <编号> 能找回
  board prune --off | --on | --idle <小时> # 整块板子关掉 / 打开自动收起、改闲置门槛（默认开、24 小时），打印当前设定
  board keep-running [on|off|default]    # 本频道持续推进（不带参数看状态）：活都做完或都停了 20 分钟，桥叫主角色一轮续派或收工，只叫一次；
                                         # 不设就跟主角色项目的 keep_running（默认开），on/off 只改本频道，default 回到跟默认
  add 拒绝纯回看条目：事情以「#编号」开头指向板上另一条，或状态以「等着」开头且没有 PR 号/路径；
    改用完成通知，或在原条目上 board update / later <编号>（later 在原条目上记「下次看」，不新建回看条目）。
  --next / board next：下次几点回来看这件事（如 14:30），显示在板上，让用户知道后面还会不会处理。
    只有 later 能写（它先改好 next 再挂定时，挂不上就改回原值；用环境变量 BOARD_LATER=1 标明），手写会被拒：
    板上写了「下次看」却没挂定时，就没人兑现（2026-10-23 PR #81 审查）。

频道卡片（用户 2026-10-23「我这根本感知不到你后面还可以去处理……也没看到有任何sub表」）：
  本脚本不再自己发置顶卡、不读平台 token（#597 K9）：桥的原生团队板（core/team_task_board.go）读同一个
  <BOARD_DIR>/board.jsonl，在每个条目所在频道（add 时记的 sk；工作区交接的条目也上交活的聊天频道 chat）的团队板里
  出一节「任务板」（在做按本频道 + 名下各工作区分块、暂停、今天做完；「下次看」到点且定时已不在标「已过」；没记频道的老条目按 ch 归频道，都没有就出在主聊天频道），四平台都走桥的 BoardPoster。要出板，BOARD_DIR 和 team_status_dir 须是同一个目录。
  done 之后若设了 BOARD_PR_REPO（owner/name），用 gh 列出自己在该仓库还开着的 PR 作提醒；不设、gh 不在或失败都静默跳过。

暂停条目自动收起（已经没用的暂停条目不再要人手动清）：暂停条目满足任一条就移进 board-done.jsonl（带 auto_pruned=原因，不删数据，board resume 能找回）：
  ① 「分支/PR/路径」（where）里的 PR 全部已合或已关，且合/关超过 2 小时（要设 BOARD_PR_REPO；gh 查不到就不按这条收）；
  ② 状态或暂停原因写了「并入 #N」/「并入主线 #N」，且 #N 还在板上；
  ③ 暂停后闲置门槛小时（默认 24，`board prune --idle <小时>` 改）没汇报、没改；闲置从暂停时刻起算。暂停原因含「等用户」「等待用户」的、事情写了「主线」的、没收口的长程目标（goal）不按③收。
  提问暂停（th ask，原因以「等待用户答复」开头）一律不收。等用户的条目团队板暂停行标「等你 N 小时」（core/team_task_board.go）。
  触发：每个 board 命令顺带跑（不查 gh）、board refresh / board prune（查 gh）、暂停时挂两个定时（2 小时、闲置门槛）跑 refresh。
  开关和门槛是整块板子的设定（多个角色共用一块板）：只存在 <BOARD_DIR>/board-prune.json，只有 board prune --off / --on /
  --idle <小时> 写它；所有角色的命令和桥跑的定时都只读它。文件没有 = 开、24 小时；文件坏了 = 不收并警告一行。
  返工汇总和团队板「今天做完」都不算自动收起的记录。
"""
import copy, difflib, hashlib, json, math, os, re, shlex, shutil, subprocess, sys, tempfile, time
from contextlib import contextmanager, suppress
from datetime import datetime, timezone
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))  # ../lead/board 从别处跑时也找得到同目录的 datadir.py
import datadir  # noqa: E402
import filelock  # noqa: E402  跨进程锁：Mac/Linux 用 fcntl.flock，Windows 用 msvcrt.locking

SETUP = datadir.setup_dir()


DIR = datadir.board_dir()  # BOARD_DIR → team_status_dir → <setup>/team，过测试守卫（11-22 测试经 BOARD_DIR 写进了线上板）


def _path(name):
    return DIR / name


@contextmanager
def _locked():
    DIR.mkdir(parents=True, exist_ok=True)
    with open(_path("board.lock"), "w") as lk:
        filelock.lock(lk)
        yield


def _read(name="board.jsonl"):
    # Readers share the writer lock: Windows cannot open a replace target mid-rename.
    with _locked():
        return _read_locked(name)


def _split_physical_jsonl_lines(raw_bytes):
    """Split JSONL bytes strictly on physical LF (0x0A), preserving U+2028/U+2029 inside JSON strings."""
    if not raw_bytes:
        return []
    lines = raw_bytes.split(b"\n")
    if lines and lines[-1] == b"":
        lines.pop()
    return [ln[:-1] if ln.endswith(b"\r") else ln for ln in lines]


def _read_locked_strict(name="board.jsonl", *, normalize_goal=False):
    """Strictly parse every physical LF-delimited JSON object while the caller holds board.lock."""
    try:
        raw_bytes = _path(name).read_bytes()
    except FileNotFoundError:
        return []
    out = []
    for lineno, raw_line in enumerate(_split_physical_jsonl_lines(raw_bytes), 1):
        try:
            text = raw_line.decode("utf-8")
        except UnicodeDecodeError as e:
            raise OSError(f"{name} line {lineno}: invalid UTF-8: {e}") from e
        try:
            item = json.loads(text)
        except ValueError as e:
            raise OSError(f"{name} line {lineno}: invalid JSON: {e}") from e
        if not isinstance(item, dict):
            raise OSError(f"{name} line {lineno}: expected JSON object")
        if normalize_goal and item.get("goal"):
            item.setdefault("goal_owner", item.get("dispatcher") or "")
            item.setdefault("goal_version", 0)
            item.setdefault("user_paused", bool(item.get("halted")))
        out.append(item)
    return out


def _read_locked(name="board.jsonl"):
    """Read a snapshot while the caller holds board.lock."""
    try:
        raw_bytes = _path(name).read_bytes()  # 显式 UTF-8（#2261）：写侧可能是 -X utf8 的 board.cmd，读侧可能只带 -I
    except FileNotFoundError:
        return []
    out = []
    for raw_line in _split_physical_jsonl_lines(raw_bytes):
        try:
            item = json.loads(raw_line.decode("utf-8"))
            if not isinstance(item, dict):
                continue
            if item.get("goal"):
                item.setdefault("goal_owner", item.get("dispatcher") or "")
                item.setdefault("goal_version", 0)
                item.setdefault("user_paused", bool(item.get("halted")))
            out.append(item)
        except (UnicodeDecodeError, ValueError):
            continue
    return out


# Windows 上 os.replace 不是总能立刻拿到目标文件的 DELETE 权限：它正被杀毒软件、索引服务或另一个
# 进程短暂打开时会直接抛 PermissionError（WinError 5 / 32），等几十毫秒再试就能过去（#257：CI 的
# bridge-windows 里 test_board_concurrent_add 偶发红，失败栈就是这里的 os.replace，不是数据写坏）。
_REPLACE_RETRY_BUDGET_S = 2.0   # 来源：#257 交接给的总预算「总预算 2 秒」
_REPLACE_RETRY_FIRST_S = 0.02   # 来源：同上「每次 20–50 ms」，从下限起、逐次翻倍封顶
_REPLACE_RETRY_MAX_S = 0.05     # 来源：同上「每次 20–50 ms」的上限
_DEFAULT_FILE_MODE = None       # 建新板子文件时的权限，按 umask 算，见 _default_file_mode


def _retryable_replace_error(e):
    """只有瞬时占用类错误才重试：PermissionError（Windows 的 WinError 5/32 都以它的形式抛），
    以及带 winerror 5/32 的 OSError；其它异常（磁盘满、路径错等）立刻抛。"""
    return isinstance(e, PermissionError) or getattr(e, "winerror", None) in (5, 32)


def _replace_with_retry(src, dst):
    deadline = time.monotonic() + _REPLACE_RETRY_BUDGET_S
    delay = _REPLACE_RETRY_FIRST_S
    while True:
        try:
            os.replace(src, dst)
            return
        except OSError as e:
            if not _retryable_replace_error(e) or time.monotonic() + delay > deadline:
                raise
            time.sleep(delay)
            delay = min(delay * 2, _REPLACE_RETRY_MAX_S)


def _default_file_mode():
    """新文件该有的权限：和原来 Path.write_text 一样按 umask 走（mkstemp 建的是 0600，
    板子第一次落盘就悄悄变成只有自己能读，别的角色/用户读不到）。算一次就记下来：
    os.umask 是进程级状态，每写一次就临时改成 0 会波及同进程里别人建的文件。"""
    global _DEFAULT_FILE_MODE
    if _DEFAULT_FILE_MODE is None:
        umask = os.umask(0)
        os.umask(umask)
        _DEFAULT_FILE_MODE = 0o666 & ~umask
    return _DEFAULT_FILE_MODE


CLOSURE_ORIGINAL_DIR = "closure-originals"
CLOSURE_ORIGINAL_INLINE_MAX = 4096
_CLOSURE_ORIGINAL_NAME_RE = re.compile(r"^\d+-([0-9a-f]{16})\.md$")


def has_closure_original(item):
    return bool(item.get("closure_original") or item.get("closure_original_file"))


def _closure_original_path(rel_path):
    if not isinstance(rel_path, str) or not rel_path:
        return None
    norm = rel_path.replace("\\", "/")
    if norm.startswith("/") or ".." in norm.split("/"):
        return None
    root = DIR / CLOSURE_ORIGINAL_DIR
    name = Path(norm).name
    if not name or norm != f"{CLOSURE_ORIGINAL_DIR}/{name}":
        return None
    target = root / name
    try:
        if root.is_symlink() or not root.is_dir():
            return None
        if target.is_symlink() or not target.is_file():
            return None
    except OSError:
        return None
    return target


def _read_external_closure_original(rel_path):
    """Read an externalized closure_original file byte-exact (preserving CRLF/CR/LF) and verify digest."""
    target = _closure_original_path(rel_path)
    if target is None:
        raise OSError(f"invalid or missing closure_original_file: {rel_path}")
    raw = target.read_bytes()
    if not raw:
        raise OSError(f"empty closure_original_file: {rel_path}")
    match = _CLOSURE_ORIGINAL_NAME_RE.match(target.name)
    if match:
        actual = hashlib.sha256(raw).hexdigest()[:16]
        if actual != match.group(1):
            raise OSError(f"digest mismatch for closure_original_file: {rel_path}")
    try:
        text = raw.decode("utf-8")
    except UnicodeDecodeError as e:
        raise OSError(f"invalid UTF-8 in closure_original_file: {rel_path}") from e
    return text, raw


def closure_original_text(item):
    inline = item.get("closure_original")
    if isinstance(inline, str) and inline:
        return inline
    rel = item.get("closure_original_file")
    if rel:
        try:
            text, _ = _read_external_closure_original(rel)
            return text
        except OSError:
            return ""
    return ""


def _externalize_closure_original(item):
    """Move oversized closure_original payloads out of JSONL into DIR/closure-originals/."""
    inline = item.get("closure_original")
    if not isinstance(inline, str) or not inline:
        return False
    raw = inline.encode("utf-8")
    if len(raw) <= CLOSURE_ORIGINAL_INLINE_MAX:
        item.pop("closure_original_file", None)
        return False
    digest = hashlib.sha256(raw).hexdigest()[:16]
    nid = item.get("id") or 0
    folder = DIR / CLOSURE_ORIGINAL_DIR
    if folder.is_symlink():
        raise OSError(f"{folder} must not be a symlink")
    folder.mkdir(parents=True, exist_ok=True)
    filename = f"{nid}-{digest}.md"
    rel = f"{CLOSURE_ORIGINAL_DIR}/{filename}"
    target = folder / filename
    if target.is_symlink():
        raise OSError(f"{target} must not be a symlink")
    if not target.exists():
        fd, tmp = tempfile.mkstemp(prefix=filename + ".", suffix=".tmp", dir=str(folder))
        try:
            with os.fdopen(fd, "wb") as fh:
                fh.write(raw)
            if os.name == "posix":
                with suppress(OSError):
                    os.chmod(tmp, _default_file_mode())
            _replace_with_retry(tmp, target)
        except BaseException:
            with suppress(OSError):
                os.unlink(tmp)
            raise
    if target.read_bytes() != raw:
        raise OSError(f"verification failed for {target}")
    item["closure_original_file"] = rel
    item.pop("closure_original", None)
    return True


def _append_done_locked(recs):
    if not recs:
        return
    with open(_path("board-done.jsonl"), "a", encoding="utf-8", newline="\n") as f:
        for rec in recs:
            f.write(json.dumps(rec, ensure_ascii=False) + "\n")
        f.flush()
        os.fsync(f.fileno())


_ARCHIVE_RETRY_VOLATILE_KEYS = frozenset(("done_at", "archived_at"))


def _persist_archived_done_locked(rec):
    """Persist an archived record to board-done.jsonl without duplicating a partial-write retry."""
    if rec.get("archived") is not True:
        _append_done_locked([rec])
        return
    done_recs = _read_locked("board-done.jsonl")
    last_idx = next((k for k in range(len(done_recs) - 1, -1, -1) if done_recs[k].get("id") == rec.get("id")), None)
    if last_idx is not None:
        prev = done_recs[last_idx]
        if (
            prev.get("archived") is True
            and prev.get("at") == rec.get("at")
            and prev.get("goal_version") == rec.get("goal_version")
        ):
            same_payload = (
                {k: v for k, v in prev.items() if k not in _ARCHIVE_RETRY_VOLATILE_KEYS}
                == {k: v for k, v in rec.items() if k not in _ARCHIVE_RETRY_VOLATILE_KEYS}
            )
            if same_payload:
                return
            done_recs[last_idx] = rec
            _write(done_recs, "board-done.jsonl", externalize=False)
            return
    _append_done_locked([rec])


def _write(items, name="board.jsonl", externalize=True):
    """整份原子替换：临时文件每条用一个唯一名（原来所有进程共抢 board.jsonl.tmp，会互相覆盖/删掉对方
    正在 rename 的文件），os.replace 对 Windows 的瞬时占用错误有界重试；失败时删掉临时文件再抛，原文件不变。"""
    target = _path(name)
    for i in items:
        if externalize:
            _externalize_closure_original(i)
        if name == "board.jsonl":  # 等什么只在这里定一次，桥只读这个字段（wait_kind_of）
            i["wait_kind"] = wait_kind_of(i)
    text = "".join(json.dumps(i, ensure_ascii=False) + "\n" for i in items)
    try:
        mode = target.stat().st_mode & 0o777
    except OSError:  # 不存在，或 Windows 上正好被占用查不到：按默认权限建，别在这里失败
        mode = _default_file_mode()
    fd, tmp = tempfile.mkstemp(prefix=name + ".", suffix=".tmp", dir=str(DIR))
    try:
        # 显式 UTF-8（#2261）：写侧（board.cmd 带 -X utf8）和读侧（只带 -I 的后台进程）钉死同一个编码，不随 Windows 代码页漂
        with os.fdopen(fd, "w", encoding="utf-8", newline="\n") as fh:
            fh.write(text)
        if os.name == "posix" and mode is not None:
            with suppress(OSError):
                os.chmod(tmp, mode)  # mkstemp 建的是 0600，别悄悄改掉原文件的权限（Windows 上 chmod 只改只读位，跳过）
        _replace_with_retry(tmp, target)
    except BaseException:
        with suppress(OSError):
            os.unlink(tmp)
        raise


def items():
    return _read()


_TOOL_STEP = re.compile(r"在做：(?:已开工$|(?:Bash|Read|Edit|Write|Grep|Glob|Agent|Task|Skill|ToolSearch|WebFetch|WebSearch|mcp__\w+)(?:\s|$))", re.I)


def _ago(sec):
    return f"{int(sec // 60)} 分钟" if sec < 3600 else f"{int(sec // 3600)} 小时" if sec < 2 * 86400 else f"{int(sec // 86400)} 天"


def shown_status(i, now=None):
    """板上给人看的状态（#2486）：桥填的「在做：Bash cd…」是工具命令片段，看不出在动还是卡住，换成多久前有动静。
    人写的状态原样；在工作区里的后面补动静。门槛同 STALE_AFTER、桥的 teamTaskUnownedAfter。"""
    now = time.time() if now is None else now
    st = i.get("status") or "-"
    auto = bool(_TOOL_STEP.match(st))
    if i.get("paused") or i.get("backlog") or i.get("returned_at"):
        return "-" if auto else st
    ts = [i.get("progress_at") or 0]
    with suppress(TypeError, ValueError):
        ts.append(datetime.fromisoformat(i["bound"]).timestamp() if i.get("bound") else 0)
    last = max(ts)
    if i.get("ws") and last:
        idle = max(0, now - last)
        beat = f"卡住，{_ago(idle)}没动静" if idle >= STALE_AFTER else f"{_ago(idle)}前有动静"
        return f"{'在做' if auto else st}（{beat}）"
    if not i.get("ws") and not i.get("goal") and not i.get("depends_on"):
        with suppress(TypeError, ValueError):
            last = max(last, _ts(i.get("at"), now) or 0)
        if last and now - last >= 86400:
            return f"没人在做，{_ago(now - last)}没动" + ("" if auto else f"（{st}）")
    return "在做" if auto else st


def fmt(i):
    # 过了点的「下次看」不再列：定时已经响过，留着只会让人以为还有人要看（#2486）
    nxt = f"｜下次看 {i['next']}" if i.get("next") and (i.get("next_ts") or time.time()) >= time.time() - 60 else ""
    pz = f"｜暂停（{i['paused']}{'：' + i['pause_why'] if i.get('pause_why') else ''}{ask_note(i)}）" if i.get("paused") else ""
    bl = f"｜待办（{i['backlog']}{'：' + i['backlog_why'] if i.get('backlog_why') else ''}）" if i.get("backlog") else ""
    card = f"｜卡 {i['card']}" if i.get("card") else ""
    card += f"｜帖 {i['post']}" if i.get("post") else ""
    hd = "｜为发布暂停" if i.get("release_hold") else ""
    md = f"｜模型 {model_label(i)}" if i.get("model") else ""  # 交活指定的模型（th give --model，#2075）
    dep = "｜前置 " + "、".join(f"#{d}" for d in i["depends_on"]) if i.get("depends_on") else ""  # #2619
    if i.get("goal"):  # #2475：目标条目的前置就是当前一步
        dep = "｜当前一步 " + "、".join(f"#{d}" for d in i.get("depends_on") or []) + "｜做过 " + "、".join(f"#{d}" for d in i.get("goal_steps") or [])
        dep = f"｜负责人 {i.get('goal_owner') or '待交棒'}" + dep
        dep += f"｜{i['tier_line']}" if i.get("tier_line") else ""  # 换人接手时的前任现任档位对照（#2839）
    return f"#{i['id']} {i['what']}｜{i.get('where') or '-'}{' ' + i['where_link'] if i.get('where_link') else ''}｜{shown_status(i)}｜{i.get('who') or '-'}｜{i.get('at', '')}{md}{dep}{nxt}{pz}{bl}{hd}{card}"


def model_label(i):
    return " ".join(x for x in (i.get("model"), i.get("effort")) if x)


def lines(all_chats=False, bot=None):
    """进行中的事，只列当前频道的（visible_here，#836）；all_chats 列全表，每行标来源频道。
    待办（backlog）不在这里列，见 backlog_lines（用户 2026-11-05「任务板怎么还有一堆任务」）。"""
    iso = datadir.isolator()
    its = [i for i in items() if not i.get("backlog") and _visible_viewer(i, bot, iso=iso)]
    if all_chats:
        return [fmt(i) + _occ_tag(i) + f"｜来自 {_channel_name(channel_of(i)) if channel_of(i) else '-'}" for i in its]
    shown = [i for i in its if visible_here(i, bot=bot, iso=iso)]
    rest = len(its) - len(shown)
    return [fmt(i) + _occ_tag(i) for i in shown] + ([f"别的频道还有 {rest} 件，到派活的频道处理（board list --all 看全表）"] if rest else [])


def _occ_tag(i):
    """board list 那行末尾的「占用」（只在命令行列表里，不进 fmt / 上下文，#2880）；过了必关时刻标「已过」。"""
    o = i.get("occupy") or {}
    if not o.get("machine"):
        return ""
    late = "，已过" if float(o.get("until") or 0) <= time.time() else ""
    return (f"｜占用 {o['machine']}（{o.get('who') or '?'}，"
            f"{time.strftime('%m-%d %H:%M', time.localtime(float(o.get('until') or 0)))} 必关{late}）")


def backlog_lines(bot=None):
    iso = datadir.isolator()
    return [fmt(i) for i in items() if i.get("backlog") and visible_here(i, bot=bot, iso=iso)]


def backlog_count(bot=None):
    """待办各有几条（置顶团队板末尾只写一行「待办 N 件」，core/team_task_board.go teamTaskBoardBacklogCount，改要一起改）。"""
    iso = datadir.isolator()
    return sum(1 for i in _read() if i.get("backlog") and visible_here(i, bot=bot, iso=iso))


def _now():
    return time.strftime("%m-%d %H:%M")


# 团队板只显示活名（用户 2026-10-28「工作区的任务板又长又臭」）。同 core/team_task_board.go teamTaskBoardShort，改要一起改。
# 活名是这件活在任务帖标题、置顶任务表、汇报里的同一个名字。原先限 10 字，写出来的是「issue1541」「at-spam」这类
# 派活人自己才懂的代号（用户 2026-11-17「那个标题我根本看不懂啊」）；放到 20 字，够写一句「要做成什么」（#1732）。
SHORT_RUNES = 20


_SHORT_TAG = re.compile(r"[（(]用户点名[)）]")
_SHORT_PREFIX = re.compile(r"^\s*(?:用户点名(?:「[^」]*」|（[^）]*）|\s*#\d+\s*\S{0,3})?[：:]|用户点名\s*|事故\s*#\d+[^：:]{0,8}[：:]|#\d+[^：:]{0,10}[：:])\s*")


# 探针：条目带 probe=true，交回、提问、上报都不进用户的聊天频道
# （用户 2026-10-28「这个傻逼提问探针是什么东西啊？来了三个」）。只看这个字段，不看标题：用户自己派的「测试：…」是正常活。
def is_probe(ids):
    """ids 里有一条是探针（板上和已完成记录都查）。"""
    want = {int(x) for x in (ids or []) if str(x).lstrip("#").isdigit()}
    return bool(want) and any(i.get("probe") for i in _read() + _read("board-done.jsonl") if i.get("id") in want)


def short_of(what):
    """事情的短名：去掉「用户点名：」「#N 续：」「事故 #N 跟进：」这类前缀，冒号前够短就取冒号前，否则截到 SHORT_RUNES 字。"""
    s = _SHORT_TAG.sub("", str(what or "")).strip()
    while True:
        t = _SHORT_PREFIX.sub("", s, count=1)
        if t == s or not t:
            break
        s = t
    m = re.search(r"[：:，,；;（(]", s)
    if m and 2 <= m.start() <= SHORT_RUNES:
        return s[:m.start()].strip()
    return s if len(s) <= SHORT_RUNES else s[:SHORT_RUNES].rstrip() + "…"


WAIT_STATUS_RE = re.compile(r"等待?用户|待用户")  # 状态写着在等用户（等用户[看片]、待用户定）
_RELEASE_LEAD = re.compile(r"^(?:等待?|待)(?:\s*(?:下次|这次|本次|下个|下轮))?\s*(?:集中|批量|统一)?\s*(?:发布|部署)")
_RELEASE_ANY = re.compile(r"(?:集中|批量|统一)(?:发布|部署)")


def _status_awaits_release(status):
    """状态写着这条自己在等集中发布（「等发布：…」「随 #133 集中发布上线」）；「等发布会」「发布后…」不算。"""
    s = (status or "").replace("\u3000", " ").strip()
    for text in (s, s.replace(" ", "")):
        m = _RELEASE_LEAD.match(text)
        if m:
            rest = text[m.end():].lstrip("：:，,、 ")
            return not (rest.startswith(("会", "后")) or WAIT_NONE.match(rest))  # 「等发布：无」不是在等（#2219）
    return any(_RELEASE_ANY.search(c) and "发布会" not in c for c in re.split(r"[，,；;。]", s))


def wait_kind_of(it):
    """这条在等什么：user（等用户）、external（等外部）、release（等发布）、""（不在等）。
    唯一的判定处：_write 每次存 board.jsonl 都按它写 wait_kind，桥（core/team_task_board.go waitsOn）只读字段。"""
    if it.get("user_paused"):
        return ""
    if it.get("paused"):
        why = it.get("pause_why") or ""
        if why.startswith(WAIT_EXT):
            return "external"
        if why.startswith(ASK_LEAD_WHY):
            return "lead"  # 提问先到主角色：不算等用户，帖子不标「等你」、不 @ 用户
        if says_wait(WAIT_USER_RE, why):
            return _user_or_lead(it)
        return ""
    if it.get("await_deploy") or _status_awaits_release(it.get("status")):
        return "release"
    return _user_or_lead(it) if says_wait(WAIT_STATUS_RE, it.get("status")) else ""


def says_wait(rx, text):
    """text 里写着 rx（等用户、待用户）且后面不是「：无」「：没有」这类没在等的话（#2219 同 WAIT_NONE）。"""
    text = text or ""
    return any(not WAIT_NONE.match(text[m.end():].lstrip("：: ")) for m in rx.finditer(text))


def _user_or_lead(it):
    """写着等用户的条目：只有派活人用 th ask 转给了用户（ask.to = user）才算等用户；
    其余（工作区自己在状态里写「等用户…」、返工上限等）先等派活人定，帖子不标「等你」、不 @ 用户
    （11-19 用户：「谁给你发任务，你给谁说去啊」）。"""
    return "user" if (it.get("ask") or {}).get("to") == "user" else "lead"


TEST_TITLE = re.compile(r"^\s*[\[【(（]?\s*(验收探针|提问探针|探针|测试|自检|自验|test|probe|self-?check)\s*[\]】)）:：]", re.I)


def is_test(title):
    """事情是测试/探针活（标题以「测试」「探针」「自检」等开头）：本机的交回钩子据此不往用户的聊天频道报（#1702 起本机副本里的补丁，#1791 合回）。"""
    return bool(TEST_TITLE.match(title or ""))


def waits_user(it):
    """等用户拍板/看片的条目：暂停原因或状态写着等用户。"""
    return wait_kind_of(it) == "user"


def in_chat(it, key):
    """条目属于会话 key（<平台>:<id>）所在频道：归属在这里（owner_chat），或绑在这里（工作区）。
    不再按 sk、卡片频道 ch 认（11-25 #2010：归属只看 chat 一处）。"""
    chat = datadir.norm_chat_key(key)
    if ":" not in chat:
        return False
    return chat in (datadir.norm_chat_key(it.get("ws")), owner_chat(it))


def channel_of(it):
    """条目归哪个聊天频道（<平台>:<id>）：同 owner_chat，没记返回空串（不退到 sk、ch）。"""
    return owner_chat(it)


def owner_chat(it):
    """这件活归哪个聊天频道（<平台>:<id>）：只认条目的 chat（建活时定，改归属只走 board move）；没记返回空串。
    往外发的口子（th、桥的交回和看门）都只问这一处，查不到就停，不退到 sk、ch、
    工作区主人或跑命令的频道（11-25 Fable 复盘：一个月 12 起传错频道，都是各口子各猜各的）。"""
    return datadir.item_owner_chat(it)


def owner_or_exit(nid, tool="board"):
    """#nid 的归属频道；条目找不到或没记归属就退出，什么都不发。"""
    n = int(str(nid).lstrip("#") or 0) if str(nid).lstrip("#").isdigit() else 0
    it = item_by_id(n) if n else None
    if not it:
        sys.exit(f"{tool}: 任务板上找不到 #{nid}，不知道它归哪个频道；没发。")
    c = owner_chat(it)
    if not c:
        sys.exit(f"{tool}: #{n} 没记归属频道，没发。到派它的频道跑 board move {n} --to <频道会话 key> 补上再来。")
    return c


def workspace_state():
    """Read the bridge's workspace assignments and task lifecycle."""
    try:
        return json.loads((datadir.data_dir() / "team_workspaces.json").read_text(encoding="utf-8"))
    except (OSError, ValueError, SystemExit):
        return {}


def check_task(nid, action):
    command = _cc_bin()
    if not command:
        sys.exit(f"board: 无法核对 #{nid} 的当前状态，未执行")
    try:
        result = subprocess.run([command, "workspace", "check", "--board", str(nid),
                                 "--action", action, "--json"], capture_output=True, text=True,
                                encoding="utf-8", errors="replace", timeout=WS_TIMEOUT)
    except (OSError, subprocess.SubprocessError) as error:
        sys.exit(f"board: 无法核对 #{nid} 的当前状态（{error}），未执行")
    if result.returncode:
        sys.exit(f"board: #{nid} 状态核对未通过：{(result.stderr or result.stdout).strip()}")
    try:
        snapshot = json.loads(result.stdout)
    except ValueError:
        sys.exit(f"board: #{nid} 状态核对没有返回有效记录，未执行")
    if not isinstance(snapshot, dict) or snapshot.get("allowed") is not True:
        message = snapshot.get("message", "未提供当前状态") if isinstance(snapshot, dict) else "未提供当前状态"
        sys.exit(f"board: #{nid} 状态核对未通过：{message}")
    print(snapshot.get("message") or f"board: #{nid} 状态核对通过", file=sys.stderr)
    return snapshot


def _workspace_keys():
    """桥记过的工作区频道（team_workspaces.json 的 handoffs 键和各聊天频道 parents 里的工作区）。"""
    st = workspace_state()
    out = {_norm_chat(k) for k in (st.get("handoffs") or {})}
    for parent, rows in (st.get("parents") or {}).items():
        plat = str(parent).split(":", 1)[0]
        out |= {f"{plat}:{w.get('id')}" for w in rows or [] if isinstance(w, dict) and w.get("id")}
    return out


def _norm_chat(c):
    return datadir.norm_chat_key(c, default_platform="discord")


def move(nid, to, why=""):
    """改这件活的归属频道（唯一的改法，留痕在 owner_moves）：交回、放行、看门、任务帖之后都回 to。
    返回 (旧归属, 新归属)；没有这条返回 None。to 是工作区就拒绝。"""
    to = _norm_chat(to)
    if ":" not in to:
        sys.exit(f"board move: --to 要写频道会话 key（<平台>:<id>），收到「{to}」")
    if to in _workspace_keys():
        sys.exit(f"board move: {to} 是工作区，不能当归属频道")
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return None
        old = owner_chat(hit)
        hit["chat"] = to
        hit.pop("owner_unknown", None)
        hit.setdefault("owner_moves", []).append({"from": old, "to": to, "at": _now(), "why": why,
                                                   "by": os.environ.get("CC_PROJECT", "")})
        _write(cur)
    event(nid, "owner_moved", {"from": old, "to": to, "why": why})
    return old, to


def backfill_owner(apply=False):
    """板上没记归属的条目一次性补：建活时的 sk、卡片频道 ch
    （是工作区的不算）；都补不出标 owner_unknown，往外发的口子遇到就停。返回 [(编号, 补成什么或 None)]。"""
    wss = _workspace_keys()
    out = []
    with _locked():
        cur = _read_locked()
        for it in cur:
            if it.get("chat"):
                continue
            cands = [_norm_chat(it.get("sk")), _norm_chat(it.get("ch"))]
            got = next((c for c in cands if c and c not in wss), None)
            out.append((it["id"], got))
            if apply:
                if got:
                    it["chat"] = got
                    it.setdefault("owner_moves", []).append({"from": "", "to": got, "at": _now(), "why": "backfill"})
                else:
                    it["owner_unknown"] = True
        if apply and out:
            _write(cur)
    return out


def _channel_name(chat):
    cid = chat.split(":", 1)[1] if ":" in chat else chat
    return f"<#{cid}>" if chat.startswith("discord:") else (chat or "别的频道")


def _viewer():
    return os.environ.get("CC_PROJECT", "").strip()


def _visible_viewer(it, bot=None, iso=None):
    who = _viewer() if bot is None else str(bot or "").strip()
    return not (iso or datadir).is_item_denied(it, who)


def visible_here(it, key=None, bot=None, iso=None):
    """条目在会话 key（默认 CC_SESSION_KEY）里看得到、能操作（#836）：建在、绑在或从这里交出（in_chat），
    或这一轮跑在它绑过的工作区里（ws / ws_was，同 unreturned_in_workspace）。不在聊天频道里跑（key 没有频道）
    或条目没记任何频道的照旧都算。board list 和每轮注入的任务板（ctxsvc.board_items）共用这一个判断。"""
    iso = iso or datadir
    if not _visible_viewer(it, bot, iso=iso):
        return False
    key = _session_key() if key is None else str(key or "")
    if ":" not in key or not (it.get("chat") or it.get("ws") or it.get("ws_was")):
        return True
    if in_chat(it, key):
        return True
    # 隔离频道不再凭历史 ws_was 暴露给复用过同一工作区的其它会话。
    was = datadir.norm_chat_key(it.get("ws_was"))
    return bool(was) and not iso.is_item_denied(it) and datadir.norm_chat_key(key) == was


def foreign_why(it, key=None, bot=None):
    """条目不是当前频道的：返回拒绝的话（「这件是 <#频道> 派的，到那边处理」）；是本频道的或查不到条目返回 None。"""
    if not it:
        return None
    if not _visible_viewer(it, bot):
        return f"#{it['id']} 无权查看或操作"
    if visible_here(it, key, bot=bot):
        return None
    return f"#{it['id']} 这件是 {_channel_name(channel_of(it))} 派的，到那边处理"


def refuse_foreign(nids, tool="board", allow_cross_channel=False):
    """nids 里有别的频道派的条目就退出（板上和已完成记录都查）；th ok / no / again / say 和
    board 的写操作开头调（#836：在主频道续办、讨论了别的频道的 #834）。
    allow_cross_channel=True 时仍保留隔离频道权限边界（_visible_viewer），仅放行非隔离的跨频道收口。"""
    for n in nids or []:
        it = item_by_id(int(str(n).lstrip("#"))) if str(n).lstrip("#").isdigit() else None
        if allow_cross_channel:
            why = f"#{it['id']} 无权查看或操作" if it and not _visible_viewer(it) else None
        else:
            why = foreign_why(it)
        if why:
            sys.exit(f"{tool}: {why}；本频道没动它")


def short(it):
    return it.get("short") or short_of(it.get("what"))


# 团队工作台（Issue #876）：任务板每变一次，往 board-events.jsonl 追一行，供协作插件读来点亮地图上的派活光。
# 格式固定（ts/id/kind/from/to/title，note 可选），改之前先和读的一方对齐；写事件失败不能影响任务板本身。
EVENTS = "board-events.jsonl"
_EVENT_SPLIT = re.compile(r"[、,，/]")
_EVENT_TAG = re.compile(r"[（(].*$")
_EVENT_WS = re.compile(r"^工作区\d*\s*")
_RETURNED_RE = re.compile(r"已交回|交回|result_ready", re.I)
_REJECTED_RE = re.compile(r"退回|打回|返工")


def _member(who):
    """who 里第一个成员名：「肥鱼（复审）」「肥鱼、C酱」「工作区1肥鱼」「工作区gge」都取后面的成员名。"""
    s = _EVENT_TAG.sub("", _EVENT_SPLIT.split(str(who or ""), 1)[0]).strip()
    return _EVENT_WS.sub("", s).strip()


def event(nid, kind, it, note=None):
    rec = {"ts": datetime.now().astimezone().isoformat(timespec="seconds"),
           "id": str(nid), "kind": kind,
           "from": str(it.get("dispatcher") or ""), "to": _member(it.get("who")),
           "title": short(it)}
    if note:
        rec["note"] = str(note)
    try:
        with open(_path(EVENTS), "a", encoding="utf-8") as fh:
            fh.write(json.dumps(rec, ensure_ascii=False) + "\n")
    except (OSError, TypeError, ValueError) as e:
        print(f"board: 事件没写进 {EVENTS}（{e}），任务板已照常更新", file=sys.stderr)


def _update_event(nid, status, before, hit):
    """update 的这次变化记进事件流（只作统计，不改状态）：退回归退回，交回归交回，换人归派活。"""
    if _REJECTED_RE.search(status):
        event(nid, "rejected", hit, status)
    elif _RETURNED_RE.search(status):
        event(nid, "returned", hit, status)
    elif hit.get("who") != before.get("who"):
        event(nid, "assigned", hit)


def _cur_channel():
    k = os.environ.get("CC_SESSION_KEY", "")  # 形如 discord:<频道 id>
    c = k.removeprefix("discord:")
    return c if k.startswith("discord:") and c.isdigit() else None


NEXT_GRACE = 120  # 秒：later 按当前分钟算「几点」，定时到点最多晚 59 秒，再留一分钟余量；过了这么久还没回来看才算「已过」


def _deadline(hhmm, ref=None):
    """「下次看 HH:MM」对应的时刻（epoch）：ref（默认现在）之后第一个 HH:MM，跨午夜算明天。"""
    ref = time.time() if ref is None else ref
    try:
        h, m = (int(x) for x in hhmm.split(":"))
    except (AttributeError, ValueError):
        return None
    lt = time.localtime(ref)
    ts = time.mktime((lt.tm_year, lt.tm_mon, lt.tm_mday, h, m, 0, 0, 0, -1))
    return int(ts + 86400 if ts < ref - NEXT_GRACE else ts)


def _bound_now():
    """条目绑上工作区的时刻（RFC 3339，UTC）：桥里那件交接（claim 时记的）早于它，同一聊天频道之后再交的晚于它；
    park 时带上，桥只放这一件（core ParkTeamWorkspaceFor）。"""
    return datetime.now(timezone.utc).isoformat()


def _back_to_chat(it):
    """条目离开工作区（暂停、「谁」改走）：工作区随后放回池子、可能归别的聊天频道，条目的卡片频道 ch 改回交活的
    聊天频道，免得从原聊天频道的置顶卡上消失、又出现在后来领走工作区的频道卡上（审查 pr261-code.md 第 2 条）。"""
    chat = it.get("chat") or ""
    if chat.startswith("discord:") and chat.split(":", 1)[1].isdigit():
        it["ch"] = chat.split(":", 1)[1]


REVIEW_TITLE_HINT_RE = re.compile(r"复审|复核|审查|评审|审稿|终审")


def validate_task_kind(what, short_name="", review_target=None, task_kind=None, self_id=None, require_explicit=True, cmd="board add"):
    """Validate structured review_target / task_kind and require explicit declaration for review-like titles."""
    ref = None
    if review_target is not None:
        ref = _parse_board_ref(review_target)
        if not ref or (self_id is not None and ref == self_id):
            raise ValueError(f"{cmd}: --review-target 必须是有效的其他条目编号（收到 {review_target!r}）")
    kind = None
    if task_kind is not None:
        kind = str(task_kind).strip().lower()
        if kind not in ("review", "task"):
            raise ValueError(f"{cmd}: --kind 仅支持 review 或 task（收到 {task_kind!r}）")
        if ref is not None and kind != "review":
            raise ValueError(f"{cmd}: 指定 --review-target 时 --kind 不能为 task")
    elif ref is not None:
        kind = "review"
    if require_explicit and ref is None and kind is None:
        combined = f"{what or ''}\n{short_name or ''}"
        if REVIEW_TITLE_HINT_RE.search(combined):
            raise ValueError(
                f"{cmd}: 标题或短名含复审/审查类字样，请显式指定 --review-target <#编号>（复审单）"
                "或 --kind review|task（非复审任务填 --kind task）"
            )
    return ref, kind


def set_kind(nid, task_kind, review_target=None):
    """Update structured task_kind (review|task) and optional review_target on an existing board item."""
    kind = str(task_kind or "").strip().lower()
    if kind not in ("review", "task"):
        sys.exit(f"board kind: 类型仅支持 review 或 task（收到 {task_kind!r}）")
    clear_target = False
    ref = None
    if review_target is not None:
        raw_ref = str(review_target).strip()
        if raw_ref.lower() == "none":
            clear_target = True
        else:
            if kind != "review":
                sys.exit("board kind: task 类型不能同时指定 --review-target（清除目标用 none 或省略）")
            ref = _parse_board_ref(raw_ref)
            if not ref or ref == nid:
                sys.exit(f"board kind: --review-target 必须是有效的其他条目编号或 none（收到 {review_target!r}）")
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return None
        hit["task_kind"] = kind
        if kind == "task" or clear_target:
            hit.pop("review_target", None)
        elif ref is not None:
            hit["review_target"] = ref
        _write(cur)
        detail = kind + (f" -> #{hit['review_target']}" if hit.get("review_target") else "")
        event(nid, "kind", hit, detail)
        return dict(hit)


def add(what, where, status, who, nxt=None, ws=None, chat=None, short_name=None, probe=False, assigner=None, depends_on=None, goal=False, dispatch_scope=None, closure_original=None, whole_key=None, whole_original=None, parent_id=None, milestones=None, review_target=None, task_kind=None, queued_step=None):
    """ws：th give 交活时建的条目绑到这个工作区（<平台>:<id>，桥里那一件交接）；pause、把「谁」改走时放掉那一件。
    chat：交活的聊天频道（<平台>:<id>），恢复/改回工作区时按它向桥收回占用（reoccupy）。
    assigner：布置这件活的人 {"id", "name", "kind"}（kind 是桥的 human/bot/scheduled/local，th give 取自
    bothouse identity show）；桥贴最终汇报、叫人拍板时 @ 他，不是真人就 @ 主人（#988 用户 11-22「谁布置的任务 需要拍板或者做完了要@他」）。"""
    with _locked():
        cur = _read_locked()
        archived = _read_locked('board-done.jsonl')
        nid = max([i["id"] for i in cur + archived] + [0]) + 1
        it = {"id": nid, "what": what, "short": (short_name or "").strip()[:SHORT_RUNES] or short_of(what),
              "where": where, "status": status, "who": who, "at": _now(), "dispatcher": os.environ.get("CC_PROJECT", "")}
        if probe:
            it["probe"] = True
        try:
            ref, kind = validate_task_kind(
                what, short_name or "", review_target=review_target, task_kind=task_kind,
                self_id=nid, require_explicit=not goal, cmd="board add",
            )
        except ValueError as e:
            sys.exit(str(e))
        if ref is not None:
            it["review_target"] = ref
        if kind is not None:
            it["task_kind"] = kind
        if depends_on:
            it["depends_on"] = _check_depends(nid, depends_on, cur + archived)
        if goal:
            if not _viewer():
                sys.exit("board goal 需要 CC_PROJECT 指明负责人")
            it.update(goal=True, goal_owner=_viewer(), goal_version=1, user_paused=False, goal_steps=list(depends_on or []), whole_capable=not depends_on)
            if milestones is not None:
                it['milestones'] = milestone_draft(milestones)
            closure_original = what
        if closure_original:
            it.update(closure_original=closure_original, goal_version=1)
        if assigner:
            it["assigner"] = assigner
        if dispatch_scope:
            it['dispatch_scope'] = dispatch_scope
        if nxt:
            it["next"], it["next_ts"] = nxt, _deadline(nxt)
        if _cur_channel():
            it["ch"] = _cur_channel()
        sk = _this_chat()
        if sk:  # 完整会话 key（飞书、DSH、网页版也有），pause 时按它找工作区
            it["sk"] = sk
        # 归属频道建活时定一次、必填（11-25 #2010）：交活给的 chat，否则就是在这个聊天频道建的；在工作区里建、
        # 又没给 chat 的不上板（工作区不是谁的归属，猜「它眼下归谁」就是传错频道的来路）
        owner = _norm_chat(chat) if chat and ":" in str(chat) else (it.get("sk") or "")
        if not owner or owner in _workspace_keys():
            sys.exit("board add: 这件活归哪个聊天频道没定（" + ("在工作区里建" if owner else "不在聊天频道里跑") +
                     "，也没给归属频道），没上板。到派它的聊天频道建，或续那件旧活（th again <编号> \"<要补的话>\"）")
        it["chat"] = owner
        if ws:
            ws = _norm_chat(ws)
            it["ws"] = it["sk"] = ws
            it["bound"] = _bound_now()
            it.pop("ch", None)
            if ws.startswith("discord:"):
                it["ch"] = ws.split(":", 1)[1]
        parent = _group_dispatch(cur, archived, it, parent_id, whole_key, whole_original) if whole_key or parent_id else None
        if queued_step:
            if not parent or not parent.get('whole_task') or not depends_on:
                sys.exit('--after 只能依赖同一目标已有的步骤，请核对 --goal 和前置编号')
            known = {row['id']: row for row in archived + cur}
            for dep in depends_on:
                row = known[dep]
                if dep not in parent['goal_steps'] or row.get('chat') != owner or row.get('goal'):
                    sys.exit(f'前置 #{dep} 不是本目标的步骤')
                if row.get('done_at') and not _accepted_step(row):
                    sys.exit(f'前置 #{dep} 已关闭但未验收通过')
            _check_depends(parent['id'], parent['goal_steps'], cur + archived + [it])
            it.update(queued_step, step_goal=parent['id'], step_pending=True,
                      status='等待验收 ' + '、'.join(f'#{dep}' for dep in depends_on))
        cur.append(it)
        _write(cur)
        event(nid, "created", it)
    return nid


def _whole_steps(parent, steps):
    parent['goal_steps'] = parent['depends_on'] = steps
    parent['goal_version'] += 1
    if len(steps) > 1:
        parent['whole_task'] = True
    else:
        parent.pop('whole_task', None)


def _group_dispatch(cur, archived, child, parent_id, key, original):
    chat, sid = child['chat'], child['id']
    if parent_id:
        parent = next((row for row in cur if row['id'] == parent_id and row.get('goal') and row.get('chat') == chat), None)
        if not parent:
            sys.exit(f'目标 #{parent_id} 已收口或已移走，未派活')
    else:
        matches = [row for row in cur + archived if row.get('whole_key') == key and row.get('chat') == chat]
        parent = next((row for row in matches if row.get('goal')), None)
        if parent and parent not in cur:
            sys.exit(f"整件目标 #{parent['id']} 已关闭，补派先恢复原目标")
        if not parent and matches:
            parent = dict(id=sid + 1, what=original, short=short_of(original), where='-', status=GOAL_STATUS,
                          who='主角色', at=_now(), dispatcher=_viewer(), chat=chat, sk=chat, goal=True,
                          whole_key=key, whole_auto=True, goal_owner=_viewer(), goal_version=0, user_paused=False,
                          closure_original=original, goal_steps=sorted(row['id'] for row in matches))
            if child.get('ch'):
                parent['ch'] = child['ch']
            cur.append(parent)
    if parent:
        if parent.get('user_paused') or parent.get('halted') or parent.get('paused'):
            sys.exit(f"目标 #{parent['id']} 已暂停，先恢复再派活")
        if key:
            parent.setdefault('whole_key', key)
        _whole_steps(parent, parent['goal_steps'] + [sid])
    if key and (not parent or parent.get('whole_auto') and parent.get('whole_key') == key):
        child['whole_key'] = key
    return parent


def _invalidate_whole(cur, sid):
    for parent in cur:
        if parent.get('whole_task') and sid in parent['goal_steps']:
            parent['goal_version'] += 1


def split_waiting_step(snapshot, asked_at, original, parts):
    with _locked():
        rows = _read_locked()
        archived = _read_locked('board-done.jsonl')
        current = next((row for row in rows if row['id'] == snapshot['id']), None)
        if current != snapshot or not current.get('paused') or current.get('ws') or current.get('goal') or (
                current.get('ask') or {}).get('at') != asked_at or wait_kind_of(current) not in ('lead', 'user'):
            sys.exit('提问已变化或不再等待，未拆分')
        if current.get('split_at') == asked_at:
            return current['step_goal']
        parent = next((row for row in rows if current['id'] in row.get('goal_steps', [])), None)
        next_id = max(row['id'] for row in rows + archived) + 1
        chat = current['chat']
        if parent:
            if not (parent.get('whole_task') or parent.get('whole_capable')) or parent.get('chat') != chat or any(
                    parent.get(key) for key in ('paused', 'user_paused', 'halted', 'backlog', 'ask', 'pause_req')):
                sys.exit('所属目标不允许追加并行项')
        else:
            parent = dict(id=next_id, what=current['what'], short=current['short'], where=current['where'],
                          status=GOAL_STATUS, who='主角色', at=_now(), dispatcher=_viewer(), chat=chat, sk=chat,
                          goal=True, goal_owner=_viewer(), goal_version=0, user_paused=False, goal_steps=[current['id']],
                          closure_original=original, closure_changes=current.get('closure_changes', []), split_anchor=current['id'])
            if current.get('whole_key'):
                parent.update(whole_key=current['whole_key'], whole_auto=True)
            rows.append(parent)
            next_id += 1
        ids = {'blocked': current['id']}
        parsed_parts = []
        preview_next_id = next_id
        for part in parts:
            if len(part) == 4:
                key, what, after, notes = part
                meta = {}
            elif len(part) == 5:
                key, what, after, notes, meta = part
                meta = meta if isinstance(meta, dict) else {}
            else:
                sys.exit('th steps: 步骤参数格式无效')
            if key == 'blocked':
                step_id = current['id']
            else:
                step_id = preview_next_id
                ids[key] = step_id
                preview_next_id += 1
            raw_kind = meta.get('task_kind')
            raw_target = meta.get('review_target')
            if key == 'blocked' and raw_kind is None and raw_target is None:
                raw_kind = current.get('task_kind')
                raw_target = current.get('review_target')
            resolved_target = ids[raw_target] if isinstance(raw_target, str) and raw_target in ids else raw_target
            try:
                ref, kind = validate_task_kind(
                    what, short_of(what), review_target=resolved_target, task_kind=raw_kind,
                    self_id=step_id, require_explicit=True, cmd='th steps',
                )
            except ValueError as e:
                sys.exit(str(e))
            parsed_parts.append((key, what, after, notes, step_id, ref, kind))
        created = []
        folder = DIR / 'steps'
        folder.mkdir(exist_ok=True)
        for key, what, after, notes, step_id, ref, kind in parsed_parts:
            if key == 'blocked':
                item = current
                item.update(split_at=asked_at, goal_version=item.get('goal_version', 0) + 1)
                item.setdefault('depends_on', [])
            else:
                deps = [ids[name] for name in after]
                item = {field: current[field] for field in ('dispatcher', 'executor', 'work_tier', 'model', 'effort', 'assigner', 'dispatch_scope') if field in current}
                item.update(id=step_id, at=_now(), chat=chat, sk=chat, who='待接手', step_pending=True,
                            depends_on=deps, status='待空位' if not deps else '等待验收 ' + '、'.join(f'#{dep}' for dep in deps))
                rows.append(item)
                created.append(item)
            with tempfile.NamedTemporaryFile(mode='w', encoding='utf-8', dir=folder, prefix=f"{item['id']}-", suffix='.md', delete=False) as task:
                task.write(notes)
            item.update(what=what, short=short_of(what), where=task.name, step_goal=parent['id'])
            if ref is not None:
                item['review_target'] = ref
            elif kind == 'task':
                item.pop('review_target', None)
            if kind is not None:
                item['task_kind'] = kind
            if has_closure_original(item) or item.get('work_tier') == 'hard':
                item.update(closure_original=notes, goal_version=item.get('goal_version', 1))
                item.pop('closure_original_file', None)
        _whole_steps(parent, parent['goal_steps'] + [item['id'] for item in created])
        _write(rows)
        for item in created:
            event(item['id'], 'created', item)
        return parent['id']


def _accepted_step(row):
    return (row.get('done_at') and row.get('review_accepted_at')
            and not row.get('review_rejected') and not _not_completed(row))


def _step_ready(rows, archived, item, version):
    live = {row['id']: row for row in rows}
    parent = live.get(item.get('step_goal'))
    if not parent or not parent.get('whole_task') or parent.get('goal_version') != version or (
            item['id'] not in parent['goal_steps'] or parent['chat'] != item['chat'] or not item.get('step_pending')):
        return False
    anchor = live.get(parent.get('split_anchor'), {})
    if anchor.get('halted') or anchor.get('user_paused'):
        return False
    if any(row.get(key) for row in (parent, item) for key in ('ws', 'paused', 'halted', 'user_paused', 'pause_req',
            'ask', 'backlog', 'returned_at', 'review_rejected', 'release_hold', 'await_deploy', 'wait_kind')):
        return False
    deps = item.get('depends_on')
    done = {row['id']: row for row in archived}
    return (not item.get('bound') or item.get('step_answer')) and isinstance(deps, list) and all(dep in parent['goal_steps'] and dep not in live and dep in done and
        done[dep].get('chat') == item['chat'] and _accepted_step(done[dep]) for dep in deps)


def ready_steps(chat):
    with _locked():
        rows = _read_locked()
        archived = _read_locked('board-done.jsonl')
        versions = {row['id']: row['goal_version'] for row in rows if row.get('whole_task')}
        return [(item, versions[item['step_goal']]) for item in rows if item.get('step_pending') and item.get('chat') == chat
                and _step_ready(rows, archived, item, versions.get(item.get('step_goal')))]


# ---- 前置依赖（#2619）----
# 「等 A、B 都验收了马上合稿 C」：C 记 depends_on=[A, B]。A、B 都 done / accepted（移进 board-done.jsonl，不算自动收起的）后，
# th give --after 的步骤由 dispatchReadySteps 自动接手。普通 board depends 在下一次任务板文件变动时叫一次本频道主角色接 C，
# 只完成一部分不叫；触发键记在桥的 .chatstate，重启或重扫不重复叫。没写前置的条目行为不变。
def _parse_depends(raw, flag="--depends-on"):
    try:
        out = sorted({int(x.strip().lstrip("#")) for x in str(raw).replace("，", ",").split(",") if x.strip()})
    except ValueError:
        sys.exit(f"前置要写编号，用逗号隔开，比如 {flag} 61,62（收到：{raw}）")
    if not out or any(d <= 0 for d in out):
        sys.exit(f"前置要写编号，用逗号隔开，比如 {flag} 61,62（收到：{raw}）")
    return out


def _check_depends(nid, deps, known):
    """deps 合法就原样返回；依赖自己、编号不存在、成环直接退出（调用方持锁）。known：板上和完成记录里的全部条目。"""
    if nid in deps:
        sys.exit(f"#{nid} 不能依赖自己")
    graph = {i["id"]: list(i.get("depends_on") or []) for i in known}
    missing = [d for d in deps if d not in graph]
    if missing:
        sys.exit("没有这些编号：" + "、".join(f"#{d}" for d in missing) + "，先跑 board 看编号")
    graph[nid] = deps
    seen, stack = set(), list(deps)
    while stack:  # 从新前置往上游走，走回 nid 就是环
        d = stack.pop()
        if d == nid:
            sys.exit(f"成环了：#{nid} 的前置往上追又回到 #{nid}")
        if d not in seen:
            seen.add(d)
            stack.extend(graph.get(d) or [])
    return deps


def set_depends(nid, deps):
    """改 #nid 的前置；deps 为空就清掉。返回 False = 板上没有这件。"""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return False
        if hit.get('step_pending'):
            sys.exit('不能清除排队步骤的已核依赖')
        if hit.get('whole_task') or (hit.get('whole_capable') and hit.get('whole_key')):
            steps = list(dict.fromkeys(hit['goal_steps'] + list(deps or [])))
            if steps != hit['goal_steps']:
                _whole_steps(hit, _check_depends(nid, steps, cur + _read_locked('board-done.jsonl')))
                _write(cur)
            return True
        if hit.get('goal'):
            hit.pop('whole_capable', None)
            _retire_step_questions(cur, hit, deps)
        if deps:
            hit["depends_on"] = _check_depends(nid, deps, cur + _read_locked("board-done.jsonl"))
            if hit.get("goal"):  # 目标条目改前置 = 换当前一步，也记进做过的步（#2475）
                hit["goal_steps"] = (hit.get("goal_steps") or []) + [d for d in deps if d not in (hit.get("goal_steps") or [])]
        else:
            hit.pop("depends_on", None)
        _write(cur)
        event(nid, "depends", hit, "、".join(f"#{d}" for d in deps) or "无")
    return True


# ---- 长程目标（#2475）----
# 用户给的是一个要一步步做下去的目标（原话带 goal、「一直做」）时，板上挂一条常驻的目标条目 G：goal=true，
# what 是用户原话，goal_steps 记做过的每一步，depends_on 永远指向「当前这一步」。这一步 done / accepted 后，
# 桥照 #2619 的前置叫醒（core/team_lead_autowake.go wakeDepsReady）当场叫一次本频道主角色，提示里带目标原话，
# 让她派下一步；下一步交活时 th give 把 depends_on 换成新一步（键变了，下次收口再叫）。目标做完或用户叫停：board done G。
# 目标不靠主角色记性、不靠整个频道闲下来（keep-running 要全频道没活 20 分钟），桥重启、换会话、换主角色都还在板上。
GOAL_STATUS = "长程目标"


def open_goals(chat=None):
    """板上没收口的目标条目；给了 chat 只要归它的。"""
    want = _norm_chat(chat) if chat and ":" in str(chat) else None
    return [i for i in _read() if i.get("goal") and (want is None or i.get("chat") == want)]


def goal_of_step(sid):
    """#sid 是哪个没收口目标的一步；不是返回 None。"""
    return next((g for g in open_goals() if sid in (g.get("goal_steps") or [])), None)


def record_closure(nid, original=None, change=None):
    with _locked():
        cur = _read_locked()
        hit = next((row for row in cur if row['id'] == nid), None)
        if not hit or hit.get('user_paused') or hit.get('halted'):
            sys.exit(f'#{nid} 已叫停或不在任务板上，未更改目标')
        if not has_closure_original(hit):
            hit['closure_original'] = hit['what'] if hit.get('goal') else original
            if not hit['closure_original']:
                sys.exit(f'#{nid} 缺少原始目标，未重新交接')
            hit['goal_version'] = hit.get('goal_version', 0) + 1
        if change:
            hit.setdefault('closure_changes', []).append(change)
            hit['goal_version'] = hit.get('goal_version', 0) + 1
        _write(cur)
        return hit


def goal_step(gid, sid):
    """把 #sid 记成目标 #gid 的当前一步（前置换成它）。返回 False = 板上没有这个目标。"""
    with _locked():
        cur = _read_locked()
        g = next((i for i in cur if i["id"] == gid and i.get("goal")), None)
        if g is None or g.get("user_paused"):
            return False
        if g.get('whole_task') or g.get('whole_capable'):
            if sid not in g['goal_steps']:
                steps = _check_depends(gid, g['goal_steps'] + [sid], cur + _read_locked('board-done.jsonl'))
                _whole_steps(g, steps)
                _write(cur)
            return True
        if not has_closure_original(g):
            g['closure_original'] = g['what']
        if sid not in (g.get("goal_steps") or []):
            g.setdefault("goal_steps", []).append(sid)
        _retire_step_questions(cur, g, [sid])
        g["depends_on"] = _check_depends(gid, [sid], cur + _read_locked("board-done.jsonl"))
        # 派出新一步就是在推进，不再算暂停：暂停留着，这一步收口后桥不叫人派下一步（goalWakeSuperseded），
        # 条目也会被当成闲置（12-10 #2496 标着暂停推进了一天，12-11 被自动收走，#2809）
        _retire_ask(g, f"下一步 #{sid}")
        for k in ("paused", "pause_why", "halted", "unpruned"):
            g.pop(k, None)
        g["at"] = _now()
        _write(cur)
        event(gid, "depends", g, f"目标下一步 #{sid}")
    return True


GOAL_TIERS_KEEP = 40


def goal_tier(gid, rec, line=""):
    """目标 #gid 的一步用的模型、思考档、执行人记进目标条目（contrib/lead/_tier.py，#2839）；line 是换人接手时的
    前任现任对照行，有就换掉条目上显示的那一行（fmt）。返回 False = 板上没有这个目标。"""
    with _locked():
        cur = _read_locked()
        g = next((i for i in cur if i["id"] == gid and i.get("goal")), None)
        if g is None:
            return False
        g["goal_tiers"] = ([r for r in g.get("goal_tiers") or [] if r.get("sid") != rec.get("sid")] + [rec])[-GOAL_TIERS_KEEP:]
        if line:
            g["tier_line"] = line
        _write(cur)
        if line:
            event(gid, "tier", g, line)
    return True


def milestone_draft(raw):
    try:
        rows = json.loads(raw)
    except ValueError:
        sys.exit('里程碑需要 JSON 数组')
    if not isinstance(rows, list) or not 3 <= len(rows) <= 6:
        sys.exit('需要 3 到 6 个可核对的里程碑')
    items = []
    for row in rows:
        if not isinstance(row, dict) or set(row) - {'evidence'} != {'name', 'current', 'op', 'target'}:
            sys.exit('每项写 name、current、op、target')
        if 'evidence' in row and (not isinstance(row['evidence'], str) or not row['evidence'].strip()):
            sys.exit('已有成果须附实际核验依据')
        name, op = row['name'], row['op']
        if (not isinstance(name, str) or not 1 <= len(name.strip()) <= 60 or not name.isprintable()
                or any(item['name'] == name.strip() for item in items)):
            sys.exit('里程碑名称须唯一、单行、1 到 60 字')
        values = (row['current'], row['target'])
        if op not in ('gte', 'lte', 'bool') or any(type(value) not in (int, float) or abs(value) > 2**53-1
                or not math.isfinite(value) for value in values) or (op == 'bool' and any(value not in (0, 1) for value in values)):
            sys.exit('op 用 gte（至少）、lte（至多）或 bool（否 0、是 1），当前值和目标值须为有效数字')
        items.append(dict(row, name=name.strip(), id=len(items) + 1))
    draft = {'version': time.time_ns(), 'items': items}
    if any(item.get('evidence') for item in items):
        draft['achieved'] = sum(1 for item in items if item.get('evidence') and
                                {'gte': item['current'] >= item['target'], 'lte': item['current'] <= item['target'],
                                 'bool': item['current'] == item['target']}[item['op']])
    return draft


def propose_milestones(gid, raw, chat):
    draft = milestone_draft(raw)
    with _locked():
        rows = _read_locked()
        goal = next((row for row in rows if row['id'] == gid and row.get('goal') and row.get('chat') == chat), None)
        if not goal or not _viewer() or goal.get('goal_owner') != _viewer():
            sys.exit('只有原频道目标负责人能拟定里程碑')
        if (goal.get('milestones') or {}).get('confirmed_by'):
            sys.exit('里程碑已经由用户确认，不能覆盖')
        goal['milestones'] = draft
        _write(rows)


def add_goal(what, short_name, chat=None, step=None, milestones=None, assigner=None):
    """上一条目标条目，返回编号；给了 step 就把它记成第一步。"""
    return add(what, "-", GOAL_STATUS, "主角色", chat=chat, short_name=short_name,
               depends_on=[step] if step else None, goal=True, milestones=milestones, assigner=assigner)


def goal_handoff(gid, target, why):
    if not target or len(target.split()) != 1 or not why.strip():
        sys.exit("交棒需要一个项目名和理由")
    with _locked():
        cur = _read_locked()
        goal = next((row for row in cur if row['id'] == gid and row.get('goal')), None)
        if not goal:
            sys.exit(f"没有未收口的目标 #{gid}")
        old = goal['goal_owner']
        if old == target:
            return
        goal['goal_owner'] = target
        goal['goal_version'] += 1
        goal.setdefault('goal_handoffs', []).append({'from': old, 'to': target, 'why': why,
            'by': _viewer(), 'at': _bound_now(), 'version': goal['goal_version']})
        _write(cur)
        event(gid, 'goal_handoff', goal, f'{old} → {target}：{why}')


def _split_depends(argv):
    if "--depends-on" in argv:
        k = argv.index("--depends-on")
        if k + 1 >= len(argv):
            sys.exit("--depends-on 后面要写前置编号，比如 --depends-on 61,62")
        return argv[:k] + argv[k + 2:], _parse_depends(argv[k + 1])
    return argv, None


def unadd(nid):
    """撤掉刚 add 的条目（th give 叫醒失败时用）：不进 board-done，不算返工。"""
    with _locked():
        cur = _read_locked()
        tid = next((i.get("guard") for i in cur if i.get("id") == nid), None)
        rest = [row for row in cur if row['id'] != nid]
        for parent in cur:
            if not (parent.get('whole_task') or parent.get('whole_capable')) or nid not in parent['goal_steps']:
                continue
            steps = [sid for sid in parent['goal_steps'] if sid != nid]
            if parent.get('whole_auto') and len(steps) < 2:
                rest.remove(parent)
            else:
                _whole_steps(parent, steps)
                if not steps:
                    parent.pop('whole_key', None)
        _write(rest)
    _del_timer(tid)


# 纯回看条目：见文件头「add 拒绝纯回看条目」
def _lookback_reason(what, where, status):
    m = re.match(r"\s*#(\d+)", what)
    if m and any(i.get("id") == int(m.group(1)) for i in _read()):
        return f"「{what}」指向板上已有的 #{m.group(1)}"
    if status.lstrip().startswith("等着"):
        has_ref = where.strip() not in ("", "-") or re.search(r"PR\s*#?\d+|/", what + status)
        if not has_ref:
            return f"状态「{status}」只是在等、没有 PR 号/路径"
    return None


# 续挂上限（2026-11-07：龙娘等外部样本，一天续挂 247 次、跑掉约 2 亿 token）：同一角色同一件 24 小时内最多挂 6 次。
# 次数记在条目的 later_at（[[时间戳, 项目]…]）上，不再去翻桥的定时文件（#2051：那份文件只归桥）。
LATER_MAX, LATER_WINDOW = 6, 86400


class LaterLimit(Exception):
    pass


def set_next(nid, nxt=None, restore=None):
    """later 用：只改条目的「下次看」。nxt 给几点就设上；restore 给改前的记录（{} = 原来没有）就原样放回。
    返回 (改前的 next 记录, 短名)；没这个编号返回 None。短名进到点提醒，不用整条事情：
    12-01 #2231 用户看不懂每半小时那条把交接长标题原样重复的提醒（「根本看不懂全量是什么意思」）。本角色 24 小时内已挂满 LATER_MAX 次抛 LaterLimit（带次数）。"""
    keys = ("next", "next_ts", "later_at")
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return None
        prev = {k: hit[k] for k in keys if k in hit}
        if restore is not None:
            for k in keys:
                hit.pop(k, None)
            hit.update({k: restore[k] for k in keys if k in restore})
        else:
            now, proj = time.time(), os.environ.get("CC_PROJECT", "")
            recent = [x for x in hit.get("later_at") or [] if isinstance(x, list) and len(x) == 2 and now - x[0] < LATER_WINDOW]
            n = sum(1 for x in recent if x[1] == proj)
            if n >= LATER_MAX:
                raise LaterLimit(n)
            hit.pop("next", None), hit.pop("next_ts", None)
            hit["next"], hit["next_ts"] = nxt, _deadline(nxt)
            hit["later_at"] = recent + [[now, proj]]
        if not hit.get("ch") and _cur_channel():
            hit["ch"] = _cur_channel()
        _write(cur)
    return prev, short(hit)


def _moves_ws(old_who, new_who):
    """新「谁」是不是让条目离开眼下的工作区：改派到另一个「工作区N…」（N 和原来的不同），或改成「待接手」（没人做、
    排队用的那个词，原来就靠它放回工作区）才算。只改负责人写法（「肥鱼 <频道>」、同一工作区换主角色名）不算，
    条目继续绑着原工作区——否则主桥每小时收口（core reconcileTeamWorkspaces）把正在跑的工作区当成空的收回、
    杀会话（Issue #1111，用户 2026-11-05 选①「改负责人时不再拆绑定」）。"""
    if (new_who or "").strip() == "待接手":
        return True
    new = WS_NAME_RE.match(new_who or "")
    if not new:
        return False
    old = WS_NAME_RE.match(old_who or "")
    return not (old and old.group(1) == new.group(1))


def _keeps_handoff(old, new):
    """「分支/PR/路径」原来是交接文件、新给的不是文件（合并请求链接、分支名）：保留交接路径，新值记进 where_link。
    11-10 #1347：路径栏被改成 PR 链接后，按交接找不到条目，主角色核完放不出去。"""
    old, new = (old or "").strip(), (new or "").strip()
    return bool(old) and new != old and os.path.isfile(old) and not os.path.isfile(os.path.expanduser(new))


def update(nid, status, where=None, who=None, nxt=None, same_ws=False, dispatcher=None, executor=None, superseded_by=None):
    """same_ws：调用方已查明新「谁」指的就是条目眼下绑的工作区（main 里按桥的池子对过 id），不解绑。"""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return False
        before = dict(hit)
        if superseded_by is not None:
            if isinstance(superseded_by, str) and superseded_by.strip().casefold() in ("", "none", "clear"):
                hit.pop("superseded_by", None)
            else:
                ref_id = _parse_board_ref(superseded_by)
                if ref_id is None or ref_id == nid:
                    sys.exit(f"board update: --superseded-by 必须是有效的其他条目编号（不能指向 #{nid} 自身）")
                all_rows = {r["id"]: r for r in _read_locked("board-done.jsonl") if isinstance(r.get("id"), int)}
                for r in cur:
                    if isinstance(r.get("id"), int):
                        all_rows[r["id"]] = r
                if _superseded_cycle(nid, ref_id, all_rows):
                    sys.exit(f"board update: --superseded-by #{ref_id} 会与 #{nid} 形成循环替代")
                hit["superseded_by"] = ref_id
        hit["status"], hit["at"] = status, _now()
        for k in ("backlog", "backlog_why", "backlog_at", "backlog_by"):
            hit.pop(k, None)  # 改了状态就是又动起来了：待办标记撤掉、回到主板（不然改了也看不见）
        tid = None
        if who and hit.get("ws") and not same_ws and _moves_ws(before.get("who"), who):
            hit["ws_was"] = hit.pop("ws")  # 改派到另一个工作区：这件不再算在原工作区（main 里 park 掉它的交接）
            _back_to_chat(hit)
            tid = hit.pop("guard", None)  # 改派：撤兜底，交给新工作区时再挂
        if where:
            if _keeps_handoff(hit.get("where"), where):
                hit["where_link"] = where  # 交接文件留在 where：th ok / th say / 桥都按它找这件活（#1350）
            else:
                hit["where"] = where
        if who:
            hit["who"] = who
        if dispatcher:
            hit["dispatcher"] = dispatcher
        if executor:  # 工作区固定执行者（#2531）：跑活的和派活验收的不是一位时才记
            hit["executor"] = executor
        elif executor is not None:
            hit.pop("executor", None)
        if nxt:
            hit["next"], hit["next_ts"] = nxt, _deadline(nxt)
        if not hit.get("ch") and _cur_channel():
            hit["ch"] = _cur_channel()
        _write(cur)
        _update_event(nid, status, before, hit)
    _del_timer(tid)
    return before


def progress(nid):
    """Record an explicit progress report for this bound workspace task."""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None or not hit.get("ws") or hit.get("paused") or hit.get("backlog"):
            return False
        hit["progress_at"] = time.time()
        _write(cur)
    return True


CARD_RE = re.compile(r"https://discord\.com/channels/\d+/\d+/\d+")  # Discord 消息链接：/channels/<服务器>/<频道>/<消息>


def link(nid, url, field="card"):
    if not CARD_RE.fullmatch(url):
        raise ValueError("card")
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return False
        hit[field] = url
        _write(cur)
    return True


# 交接文件「## 转交结果」节：th say 转话和 board pause 的停手话都插到这一节末尾（下一个「## 」之前），节不存在才在
# 文件末尾新建。只往文件末尾追加时，节后面有「## 检查点」就落进检查点，工作区按提示读转交结果节读到的是旧的「接着做」，
# 把暂停的活又跑了三次（用户 2026-10-28「为什么又重新跑了一次，什么问题修一下」）。
FORWARD_HEAD = "## 转交结果"

# 能写「## 转交结果」的交接文件后缀：.md 是现在的交接，.prompt 是 th 上一版交接（盘上还有，board add 直接指它）。
# where 允许填分支、合并请求、成品路径；只看 os.path.isfile 就往末尾追加，会把代码、配置、成品写坏。
HANDOFF_SUFFIXES = (".md", ".markdown", ".prompt")
HANDOFF_HEADS = (FORWARD_HEAD, "## 交给工作区", "## 用户原话", "## 验收标准", "## 停止条件")
_HANDOFF_HEAD_RE = re.compile(r"^(#{1,6})[ \t]*(.+?)[ \t]*$")
_ATX_HEAD_RE = re.compile(r"^(#{1,6})[ \t]+\S")
_FENCE_RE = re.compile(r"^ {0,3}(?:(`{3,})[^`]*$|(~{3,}))")
_FENCE_CLOSE_RE = re.compile(r"^ {0,3}(`{3,}|~{3,})[ \t]*$")
_HANDOFF_HEAD_NAMES = frozenset(h.lstrip("# ") for h in HANDOFF_HEADS)
_HANDOFF_DIRECT_HEADS = frozenset(("转交结果", "交给工作区"))
_HANDOFF_SPEC_HEADS = frozenset(("用户原话", "验收标准", "停止条件", "目标"))
_HANDOFF_CORE_HEADS = frozenset(("用户原话", "验收标准"))


def _iter_non_fenced_lines(lines):
    """Yield (index, line) outside fenced code blocks (``` or ~~~)."""
    fence_char = ""
    fence_len = 0
    for idx, raw in enumerate(lines):
        line_no_eol = raw.rstrip("\r\n")
        if fence_char:
            cm = _FENCE_CLOSE_RE.match(line_no_eol)
            if cm and cm.group(1)[0] == fence_char and len(cm.group(1)) >= fence_len:
                fence_char = ""
                fence_len = 0
            continue
        m = _FENCE_RE.match(line_no_eol)
        if m:
            fence = m.group(1) or m.group(2)
            fence_char = fence[0]
            fence_len = len(fence)
            continue
        yield idx, raw


def _handoff_heading(line):
    """Return (level, title) if line is an ATX heading, else None."""
    m = _HANDOFF_HEAD_RE.match(line.rstrip())
    if not m:
        return None
    return len(m.group(1)), m.group(2)


def is_handoff_file(path):
    """path 能不能写「## 转交结果」：是盘上的普通文件，且同时满足——
    - 后缀是 .md/.markdown/.prompt 或无后缀（排除代码、配置、成品等其它格式）；
    - .md/.markdown 和无后缀文件须在非代码块中含专属交接节（「转交结果」或「交给工作区」），
      或至少包含两节交接规范标题（「用户原话」「验收标准」「停止条件」「目标」中的任意两节且含
      「用户原话」或「验收标准」，避免把仅带单个「验收标准」等标题的普通报告/文档误判为交接文件）。
    .prompt 是上一版专用交接后缀，可直接写。"""
    p = str(path or "")
    if not p.strip() or "://" in p or not os.path.isfile(p):
        return False
    suffix = os.path.splitext(p)[1].lower()
    if suffix == ".prompt":
        return True
    if suffix and suffix not in HANDOFF_SUFFIXES:
        return False
    try:
        with open(p, encoding="utf-8", errors="replace") as fh:
            seen_spec = set()
            for _, line in _iter_non_fenced_lines(fh):
                h = _handoff_heading(line)
                if not h:
                    continue
                title = h[1]
                if title in _HANDOFF_DIRECT_HEADS:
                    return True
                if title in _HANDOFF_SPEC_HEADS:
                    seen_spec.add(title)
                    if len(seen_spec) >= 2 and (seen_spec & _HANDOFF_CORE_HEADS):
                        return True
            return False
    except OSError:
        return False


def _forward_bytes(path, line):
    """读原文、插进「转交结果」节（兼容任意 1–6 级标题），返回要写回去的完整字节；这里一个字都不写。

    「先算好再换文件」是这次返工的关键：原来先 open(path, "w") 截断再写，写到一半抛异常
    （比如摘要里带半截代理对，utf-8 编不出来）就把整份交接文件的后半截丢了——工作区接着读
    的时候看到的是残缺的「接着做」。
    """
    with open(path, encoding="utf-8") as fh:
        lines = fh.read().splitlines()
    entry = f"- {line}"
    head_idx = None
    head_level = 2
    non_fenced = list(_iter_non_fenced_lines(lines))
    for idx, raw in non_fenced:
        h = _handoff_heading(raw)
        if h and h[1] == "转交结果":
            head_idx, head_level = idx, h[0]
            break
    if head_idx is not None:
        end = len(lines)
        for idx, raw in non_fenced:
            if idx <= head_idx:
                continue
            m = _ATX_HEAD_RE.match(raw)
            if m and len(m.group(1)) <= head_level:
                end = idx
                break
            h = _handoff_heading(raw)
            if h and h[1] in _HANDOFF_HEAD_NAMES and h[0] <= head_level:
                end = idx
                break
        while end > head_idx + 1 and not lines[end - 1].strip():
            end -= 1  # 插在节里最后一条后面，节和下一节之间的空行留着
        lines[end:end] = [entry]
    else:
        lines += ([""] if lines and lines[-1].strip() else []) + [FORWARD_HEAD, entry]
    text = "\n".join(lines) + "\n"
    try:
        return text.encode("utf-8")
    except UnicodeEncodeError as e:
        # 单靠 encode 的默认报错看不出是哪一行，这里说清是哪来的、还能怎么办。
        raise ValueError(
            f"转交结果这一行写不进交接文件：第 {e.start} 个字符不是合法 UTF-8"
            "（多半是上游摘要里的半截代理对）；文件没有改动）"
        ) from None


def append_forward(path, line):
    """把 line 追加进交接文件的「## 转交结果」节，整份内容原子替换；不是交接文件就跳过、返回 False。

    先写同目录临时文件 + fsync，再 os.replace：中途失败时原文件一个字节都不变，
    也不会出现「写了一半」的交接文件被工作区读到。

    这里拦掉非交接文件（只看 os.path.isfile 不够）：条目允许把 where 填成代码、配置、报告等路径，
    暂停/挪待办/提问时往里追加 Markdown 会把它们写坏。
    跳过只打一行说明，不抛异常——暂停、挪待办、提问本身照常完成。
    """
    if not is_handoff_file(path):
        print(f"board: {path} 不是交接文件（仅写 .prompt，或带交接节的 .md/.markdown/无后缀文件），"
              f"「{FORWARD_HEAD}」没写进去，这个文件一个字节都没动", file=sys.stderr)
        return False
    data = _forward_bytes(path, line)
    target = os.path.abspath(path)
    d = os.path.dirname(target) or "."
    try:
        mode = os.stat(target).st_mode & 0o777
    except FileNotFoundError:
        mode = None
    fd, tmp = tempfile.mkstemp(prefix=".forward-", suffix=".tmp", dir=d)
    try:
        with os.fdopen(fd, "wb") as fh:
            fh.write(data)
            fh.flush()
            os.fsync(fh.fileno())
        if mode is not None:
            os.chmod(tmp, mode)  # mkstemp 建的是 0600，别悄悄改掉原文件的权限
        os.replace(tmp, target)
    except BaseException:
        with suppress(OSError):
            os.unlink(tmp)
        raise
    # 目录项也落盘：替换完立刻断电，别人看到的仍是旧文件或新文件，不会是空文件。
    with suppress(OSError):
        dfd = os.open(d, os.O_RDONLY)
        try:
            os.fsync(dfd)
        finally:
            os.close(dfd)
    return True


def done_records():
    """board-done.jsonl 里全部做完的记录（旧到新）。th say 按交接记下的编号查这件活交回没有。"""
    return _read("board-done.jsonl")


def done_item(path):
    """交接文件 path 对应的活已交回：板上没有它的条目，board-done.jsonl 里有它做完的记录（自动收起的暂停不算），返回最后一条；否则 None。
    th say 用它拦下往已交回的活转话（工作区交回后会话已清空，话发过去没人接）。"""
    if any(i.get("where") == path for i in _read()):
        return None
    return next((r for r in reversed(_read("board-done.jsonl")) if r.get("where") == path and not r.get("auto_pruned")), None)


def item_by_id(nid):
    """编号 nid 的条目：先看板上（在做、交回待验收），再看 board-done.jsonl 最后一条；没有返回 None。
    th ok / th no 用（#1371：路径栏是分支、提交、PR 链接时按交接文件认不出这件活）。"""
    try:
        nid = int(nid)
    except (TypeError, ValueError):
        return None
    return (next((i for i in _read() if i.get("id") == nid), None)
            or next((r for r in reversed(_read("board-done.jsonl")) if r.get("id") == nid and not r.get("auto_pruned")), None))


def handoff_of(it):
    """条目的交接文件：where / where_link 里是本机文件的那个；都不是返回空串。"""
    for k in ("where", "where_link"):
        v = os.path.expanduser((it or {}).get(k) or "")
        if v and "://" not in v and os.path.isfile(v):
            return os.path.abspath(v)
    return ""


# 暂停结论：现在能定什么、还缺什么、下一棒是谁。board pause / th no 缺这三件就拒绝。
PAUSE_HINT = ("暂停要写一行结论，三件都要有：现在能定什么、还缺什么、下一棒是谁。"
              "例如：能定：只读分析已经够用；还缺：没有；下一棒：鲸鱼娘")


def pause_conclusion_ok(why):
    text = why or ""
    return "能定" in text and "还缺" in text and "下一棒" in text


# 暂停：条目留在 board.jsonl（不写 board-done.jsonl，不算完成），带 paused（暂停时刻）和 pause_why；团队板上单列「暂停」块。
def pause(nid, why=None, ordered=False, fill=None):
    """ordered：有人用 board pause 叫停的（不是提问让出、等外部）。记 halted，桥（core/team_lead_autowake.go stopWakesLead）
    见到它不叫醒主角色续派（11-25 #1990「先别做，等某人看一下」被 #2206 的停摆唤醒当成卡住续派）。
    fill(条目, 全表)：和暂停同一次写盘的其余字段（wait_external 用）。"""
    return _pause(nid, why, ordered, fill)


def _pause(nid, why, ordered=False, fill=None, expected=None, defer_guard=False):
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return False
        if expected is not None and (hit.get('halted') or hit.get('paused') or
                                     any(hit.get(key) != expected.get(key) for key in ('bound', 'ws', 'chat'))):
            return False
        if defer_guard and hit.get('guard') != (expected or {}).get('guard'):
            return False
        if not ordered and (hit.get("user_paused") or (fill and (hit.get('halted') or asking(hit)))):
            return False
        if ordered and _protected(hit):
            hit["user_paused"] = True
            hit["goal_version"] = hit.get('goal_version', 0) + 1
        if ordered or fill:
            _retire_ask(hit, why or "暂停")
        hit["paused"] = hit["at"] = _now()
        hit["paused_at"] = _bound_now()
        hit["paused_by"] = os.environ.get("CC_PROJECT", "")
        hit.pop("pause_req", None)
        hit.pop("pause_req_at", None)
        if ordered:
            hit["halted"] = True
        else:
            hit.pop("halted", None)
        for k in ("backlog", "backlog_why", "backlog_at", "backlog_by"):
            hit.pop(k, None)  # 暂停比待办更急：从待办挪出来，进团队板的「暂停」块
        hit.pop("unpruned", None)  # 重新暂停：自动收起按新的暂停重新判（见 prune_why）
        hit.pop("wait_until", None)  # 新的暂停盖掉旧的到点重试（#1976：改成等用户后还挂着 09:59 重跑）；wait_external 随后重设
        hit.pop("returned_at", None)
        _clear_reviewer(hit)
        ws = hit.pop("ws", None)  # 交接已放回桥（main 里 park）；ws_was 留着，resume 时向桥收回（reoccupy）
        if ws:
            hit["ws_was"] = ws
            _back_to_chat(hit)
        if why:
            hit["pause_why"] = why
        else:
            hit.pop("pause_why", None)
        tid = hit.pop("guard", None)  # 暂停、提问让出（ask 也走这里）：不再等工作区交回
        if fill:
            fill(hit, cur)
        _write(cur)
        event(nid, "paused", hit, hit.get('pause_why') or why)
    if not defer_guard:  # th ask cancels the guard only once the lead wake is accepted.
        _del_timer(tid)
    return {**hit, "ws": ws} if ws else hit


WAIT_EXT = "等外部："  # board wait 暂停时写的原因前缀；wait_kind_of 按它记 external

# ---- 等另一件任务板的活（#2052）----
# 用户 11-27「为什么还要等外部你没搞事件触发」：#2051 等 #2050 先合，只能写「再看：2h」到点空叫，任务板没有
# 「那件好了叫我」。等外部原因里写的 #编号 记进 wait_task；那件交回（returned）、收口（done）或被自动收起时，
# 在同一把锁里把等它的条目 wait_until 改成现在、wait_news 记一句，桥主循环（≤1 分钟）照原路 th again 交回。
TASK_REF = re.compile(r"#(\d{3,6})(?!\d)")


def _wake_dependents(cur, nid, how):
    """cur 里等 #nid 的「等外部」条目当场到点（调用方持锁、随后 _write(cur)）。返回被叫醒的编号。"""
    woke = []
    for it in cur:
        if nid in (it.get("wait_task") or []) and it.get("paused") and (it.get("pause_why") or "").startswith(WAIT_EXT):
            it["wait_task"] = [t for t in it["wait_task"] if t != nid]
            if not it["wait_task"]:
                it.pop("wait_task")
            it.setdefault("wait_news", []).append(f"#{nid} {how}（{_now()}）")
            it["wait_until"] = int(time.time())
            it.pop("wait_event", None)  # 事件到了：从「只等事件」变回可到点重试一次
            woke.append(it["id"])
    return woke


def _wait_cycle(rows, nid, refs, chat):
    pending = list(refs)
    seen = set()
    by_id = {row['id']: row for row in rows if row.get('chat') == chat}
    while pending:
        ref = pending.pop()
        if ref == nid:
            return True
        if ref in seen:
            continue
        seen.add(ref)
        row = by_id.get(ref, {})
        if not row.get('halted') and wait_kind_of(row) == 'external':
            pending.extend(row.get('wait_task') or [])
    return False


# ---- 工作区提问只存一份 ----
# th ask 的整份原文存 <BOARD_DIR>/asks/<编号>.md，条目只留 ask = {title 短标题, to 去向 lead/user, at}；
# 暂停原因只写去向（ASK_LEAD_WHY / ASK_WHY），不再塞问题原文。任务帖、团队板（桥 core/team_task_board.go 读同一个文件）、
# 给主角色的提示、转给用户的话都读这一份。来源：11-17 #1727 的提问在任务板原因里被截成半句，四条推荐全丢。
ASK_LEAD_WHY = "等主角色定"  # 提问先到主角色；wait_kind_of 按它记 lead


def ask_file(nid):
    return _path("asks") / f"{int(nid)}.md"


def ask_note(it):
    """board 列表里暂停原因后面跟的短标题。"""
    a = it.get("ask") if isinstance(it.get("ask"), dict) else None
    return f"：{a['title']}（整份见 {ask_file(it['id'])}）" if a and a.get("title") else ""


def _retire_step_questions(rows, goal, current):
    previous = set(goal.get('depends_on') or []) - set(current)
    for row in rows:
        if row.get('goal') and row['id'] != goal['id']:
            previous.difference_update(row.get('depends_on') or [])
    for row in rows:
        if row['id'] in previous and row.get('chat') == goal.get('chat') and row.get('paused') and row.get('ask') and not row.get('goal'):
            reason = f"目标 #{goal['id']} 已换步骤"
            _retire_ask(row, reason)
            row.update(pause_why=reason, halted=True)


def _retire_ask(item, reason):
    previous = item.pop('ask', None)
    if previous:
        path = ask_file(item['id'])
        record = dict(previous, retired_at=_bound_now(), reason=reason)
        if path.is_file():
            record['text'] = path.read_text(encoding='utf-8')
        item.setdefault('ask_history', []).append(record)


def _save_ask_locked(hit, text, title):
    """和暂停原因一起写入，调用者已持有看板锁。"""
    _retire_ask(hit, '新问题')
    f = ask_file(hit["id"])
    f.parent.mkdir(parents=True, exist_ok=True)
    tmp = f.with_suffix(f".{os.getpid()}.tmp")
    tmp.write_text(text.strip() + "\n", encoding="utf-8")
    os.replace(tmp, f)
    hit["ask"] = {"title": title, "to": "lead", "at": _bound_now()}


def ask_save(nid, text, title):
    """存 #nid 的提问原文，条目记短标题和去向（先到主角色）。没有这条返回 False。"""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None or hit.get("user_paused") or hit.get("halted"):
            return False
        _save_ask_locked(hit, text, title)
        _write(cur)
    return True


def pending_ask(nid):
    """#nid 上还没答的提问 {"at","title","to"}（暂停在「等主角色定」「等待用户答复」且 ask 还在；答复到了 resume 会清掉 ask）；
    没有返回 None。th ask 用它拒绝同一件活重复问同类问题（#2410：#2340 16:56 问过、18:57 又问一遍）。"""
    it = next((i for i in _read() if i["id"] == nid), None)
    if it is None or not it.get("paused") or not asking(it) or not isinstance(it.get("ask"), dict):
        return None
    return {"at": it["ask"].get("at") or it.get("paused_at") or "", "title": it["ask"].get("title") or "", "to": it["ask"].get("to") or "lead"}


def ask_to_user(nid, plain="", expected_ask=None):
    """主角色把 #nid 的提问转给用户：去向改 user、暂停原因改「等待用户答复」（wait_kind 变 user，帖子才标「等你」并 @ 用户）。
    plain 是主角色改写的大白话：它替掉 asks/<编号>.md（任务帖读这份），工作区原文挪到 <编号>.raw.md（#1827）。
    返回改后的条目；没有这条、没在提问暂停返回 None。"""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None or hit.get('user_paused') or not hit.get("paused") or not (asking(hit) or wait_kind_of(hit) == "lead"):
            return None
        if expected_ask and not _same_lead_question(hit, expected_ask):
            return None
        if not isinstance(hit.get("ask"), dict):  # 没走 th ask 停下的（两轮未过、老条目）也能转给用户（#2486）
            hit["ask"] = {"at": _bound_now()}
        if plain.strip():
            f = ask_file(nid)
            if f.is_file():
                os.replace(f, f.with_suffix(".raw.md"))
            f.parent.mkdir(parents=True, exist_ok=True)
            f.write_text(plain.strip() + "\n", encoding="utf-8")
            # 任务帖顶上「要你做的」读短标题：也换成大白话的第一句，不留工作区的原标题
            hit["ask"]["title"] = re.split(r"(?<=[。？！?!])", plain.strip(), maxsplit=1)[0].strip()
        hit["ask"]["to"] = "user"
        hit["pause_why"] = ASK_WHY
        hit["paused"] = hit["at"] = _now()  # 「等了多久」从转给用户这一刻算
        hit["paused_at"] = _bound_now()
        _write(cur)
        event(nid, "paused", hit, ASK_WHY)
    return hit


INTERNAL_WAIT = re.compile(r'^(?:请|需(?:要)?|等(?:待)?|由|待|卡在|还需|先|\s)*(?:原)?(?:派出方|派活人|派出人|主角色|工作区负责人|负责人|本工作区|自己)(?:先|来|再|负责|\s)*(?:确认|提供|核对|安排|决定|协调|答复|处理|接手|补齐|开通|指定|批准|定)')


def wait_external(nid, why, minutes, prs=(), event_only=False):
    """外部条件卡住：照 ask 暂停（放回工作区、撤兜底），原因写「等外部：<why>」，wait_until 记到点时刻（epoch）。
    prs：交回正文里的合并请求链接，记进 watch_pr，暂停期间 pr_events 盯它们。
    event_only（#2052）：写了 #编号/合并请求、没约时间的，只等事件叫醒——不排到点重试（wait_until=0、记 wait_event），
    wait_task 那件交回/收口/被自动收起、或 watch_pr 的合并请求有动静，_wake_dependents / pr_events 当场把它改成到点。"""
    until = int(time.time()) + minutes * 60
    is_event = False
    done_ids = {r.get("id") for r in _read("board-done.jsonl")}  # 锁外读：_read 自己拿锁

    def fill(it, cur):
        # 和暂停同一次写盘（#2522）：以前先写「等外部」再写到点时刻，中间读到的条目没有 wait_until，主线用例偶发红
        nonlocal until, is_event
        it["wait_until"] = until
        it.pop("pr_news", None)
        for url in prs:
            if PR_URL.fullmatch(url) and url not in it.setdefault("watch_pr", []):
                it["watch_pr"].append(url)
        it.pop("wait_news", None)
        on_board = {i["id"] for i in cur}
        refs = [int(ref) for ref in dict.fromkeys(TASK_REF.findall(why or ""))]
        deps = [ref for ref in refs if ref != nid]
        it["wait_task"] = [d for d in deps if d in on_board]
        completed = sorted(ref for ref in deps if ref in done_ids and ref not in on_board)
        for ref in completed:
            if ref not in (it.get('wait_done_seen') or []):
                it.setdefault('wait_news', []).append(f'#{ref} 等外部时已收口')
        if completed:
            it['wait_done_seen'] = completed
        else:
            it.pop('wait_done_seen', None)
        if not it["wait_task"]:
            it.pop("wait_task")
        self_wait = re.search(rf'(?:等(?:待)?|依赖)[：:\s]*#{nid}(?!\d)', why or '')
        cycle = _wait_cycle(cur, nid, refs if self_wait else deps, it.get('chat'))
        signature = sorted(refs)
        if cycle and it.get('wait_cycle') != signature:
            it['wait_cycle'] = signature
            it.setdefault('wait_news', []).append('内部任务互相等待；请先推进不依赖对方的部分，确实要原派出人决定就交工作区提问，不要再用外部等待。')
        elif not cycle:
            it.pop('wait_cycle', None)
        has_event = bool(it.get('wait_task') or it.get('watch_pr'))
        if INTERNAL_WAIT.match(why or '') or (cycle and not it.get('wait_news')) or (
                event_only and not has_event and not it.get('wait_news')):
            until = it['wait_until'] = 0
            for key in ('wait_task', 'wait_event', 'wait_news'):
                it.pop(key, None)
            it['pause_why'] = f'能定：当前等待不能自动推进；还缺：{why}；下一棒：原派出人核对并接续'
            it['status'] = '内部等待，需原派出人处理'
            return
        if it.get('wait_news'):
            until = it['wait_until'] = int(time.time())
            it.pop('wait_event', None)
            it['status'] = '等待条件已更新，正在接续'
            return
        if event_only and has_event:
            it["wait_event"] = True
            until = 0
            it["wait_until"] = 0
            is_event = True
        else:
            it.pop("wait_event", None)
        on = "、".join(f"#{d}" for d in it.get("wait_task") or [])
        if on:
            it["status"] = (f"等外部（{on} 交回或收口就叫醒）：{why}")[:120]
        elif is_event:
            it["status"] = (f"等外部（合并请求有动静就叫醒）：{why}")[:120]
        else:
            it["status"] = (f"等外部（{time.strftime('%H:%M', time.localtime(until))} 再看）：{why}")[:120]

    hit = pause(nid, WAIT_EXT + (why or "外部条件"), fill=fill)
    if not hit:
        return hit
    hit["wait_until"] = until
    internal = wait_kind_of(hit) != 'external'
    if not internal:
        _pr_baseline(nid, hit.get("paused_at"))
    if os.path.isfile(hit.get("where") or ""):
        if internal:
            nxt = '内部等待，由原派出人处理，不排到点重试。'
        else:
            nxt = ("那件交回/收口或合并请求有动静会当场叫醒，不再排到点重试。" if is_event else
                   f"{time.strftime('%m-%d %H:%M', time.localtime(until))} 桥会另交一个空工作区接着做。")
        append_forward(hit["where"], f"{_now()} 等外部（#{nid}）：{why}。工作区已放回，" + nxt)
    return hit


def wait_stop(nid, why):
    """到点重试按配置错停下（桥调，core/team_wait_external.go，#1972）：撤 wait_until，原因换成「重试停了：<why>」。
    条目照旧暂停、不再是「等外部」，桥不再到点重派；聊天频道照「②停了」说一次，等人说接着做再派。没有这条返回 False。"""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return False
        hit.pop("wait_until", None)
        hit.pop("halted", None)
        hit["pause_why"] = f"重试停了：{why}"[:200]
        hit["paused"] = hit["at"] = _now()
        hit["paused_at"] = _bound_now()
        hit["status"] = f"重试停了：{why}"[:120]
        _write(cur)
        event(nid, "paused", hit, hit["pause_why"])
    return True

# ---- 等外部时盯合并请求（#1855）----
# 用户 11-21「你到底有没有搞事件触发」：#1850 交回「等外部，再看 1h」后，审核人两次新意见、检查 20 秒变红都没人知道。
# 暂停在「等外部」的条目带 watch_pr（合并请求链接）时，桥每 2 分钟调 board pr-events（core/team_pr_events.go）：
# 用 gh 查一次，有新动静就把 wait_until 改成现在、原文链接记进 pr_news，桥照原路 th again 交回；
# 没动静不打印、不叫模型。报过的记在 pr_seen，不重复叫。
PR_URL = re.compile(r"https://github\.com/([\w.-]+)/([\w.-]+)/pull/([1-9]\d*)")
PR_CHECK_BAD = {"FAILURE", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE", "ERROR"}
PR_EVENTS_QUERY = ('query{repository(owner:"%s",name:"%s"){pullRequest(number:%s){url state mergedAt closedAt '
                   'comments(last:50){nodes{databaseId url createdAt author{login}}} '
                   'reviews(last:50){nodes{databaseId url state submittedAt author{login}}} '
                   'commits(last:1){nodes{commit{oid statusCheckRollup{contexts(first:100){nodes{__typename '
                   '... on CheckRun{databaseId name status conclusion completedAt detailsUrl} '
                   '... on StatusContext{context state targetUrl createdAt}}}}}}}}}}')


def watch_pr(nid, url):
    """给条目记一个要盯的合并请求。None：没有这条；False：不是合并请求链接。"""
    if not PR_URL.fullmatch(url):
        return False
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return None
        if url not in hit.setdefault("watch_pr", []):
            hit["watch_pr"].append(url)
            _write(cur)
    return True


def _gh():
    """gh 的完整路径。桥和定时任务起的进程 PATH 常不带 ~/.local/bin、/opt/homebrew/bin（11-21 #1855 的临时脚本在定时里
    连着报找不到 gh），所以 PATH 里没有就到常见安装目录找。"""
    return shutil.which("gh") or next((c for c in (os.path.expanduser("~/.local/bin/gh"), "/opt/homebrew/bin/gh",
                                                    "/usr/local/bin/gh") if os.path.isfile(c)), "gh")


def _pr_query(url):
    """gh 查一个合并请求的评论、审核、检查和状态；查不到返回 None（这轮不动，下轮再查）。"""
    owner, name, num = PR_URL.fullmatch(url).groups()
    try:
        p = subprocess.run([_gh(), "api", "graphql", "-f", "query=" + PR_EVENTS_QUERY % (owner, name, num)],
                           capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=30)
        if p.returncode != 0:
            return None
        return json.loads(p.stdout)["data"]["repository"]["pullRequest"]
    except (OSError, subprocess.TimeoutExpired, ValueError, KeyError, TypeError):
        return None


def _iso(s):
    return datetime.fromisoformat(s.replace("Z", "+00:00")) if s else None


def _head_checks(pr):
    """合并请求当前提交的检查：(提交号, [{key 记号, name, url, state: pending/bad/ok, at 出结论时刻}])。"""
    commit = pr["commits"]["nodes"][0]["commit"]
    out = []
    for n in ((commit.get("statusCheckRollup") or {}).get("contexts") or {}).get("nodes") or []:
        run = n["__typename"] == "CheckRun"
        got = (n["conclusion"] if n["status"] == "COMPLETED" else None) if run else n["state"]
        state = "pending" if got in (None, "PENDING", "EXPECTED") else "bad" if got in PR_CHECK_BAD else "ok"
        out.append({"key": f"k{n['databaseId']}" if run else f"s{commit['oid']}:{n['context']}",
                    "name": n["name"] if run else n["context"], "url": n["detailsUrl"] if run else n["targetUrl"],
                    "state": state, "at": None if state == "pending" else _iso(n["completedAt"] if run else n["createdAt"])})
    return commit["oid"], out


# 「等外部：无。」「没有（…）」「不用」说的是没在等，「无法推送」「没空卡」才是卡住（#2219：#2050、#2082、#2217 做完了
# 写「无。」被当成等外部暂停、到点空派）。同桥 waitNone。
WAIT_NONE = re.compile(r"^(?:无|没有|没|不用|不需要|无需|暂无|none|n/?a)(?:$|[\s。．.，,；;：:（(、!！\-—])", re.I)


def pr_news(pr, since, seen):
    """合并请求 pr 上没报过的动静 [(记号, 一行带原文链接的话)]：评论、审核、合并或关闭、检查全部跑完；还开着的合并请求
    当前提交上的失败检查（推完没等检查就交回的，红在暂停前也要叫一次）。since 给了时刻就只算那之后的（失败检查除外）；
    None = 暂停时已按编号记过底（_pr_baseline），不看时间——本机钟和 GitHub 差几十秒时，按时间会把暂停前自己刚发的回复算成新的。"""
    def after(t):
        return since is None or (bool(t) and _iso(t) > since)

    def who(n):
        return (n.get("author") or {}).get("login") or "?"

    out = []
    for c in pr["comments"]["nodes"]:
        if after(c["createdAt"]):
            out.append((f"c{c['databaseId']}", f"新评论（{who(c)}）：{c['url']}"))
    for r in pr["reviews"]["nodes"]:
        if after(r["submittedAt"]):
            out.append((f"r{r['databaseId']}", f"新审核 {r['state']}（{who(r)}）：{r['url']}"))
    if pr["state"] != "OPEN":
        if after(pr.get("mergedAt") or pr.get("closedAt")):
            out.append((f"state:{pr['state']}:{pr['url']}", f"合并请求已{'合并' if pr['state'] == 'MERGED' else '关闭'}：{pr['url']}"))
    else:
        oid, checks = _head_checks(pr)
        out += [(c["key"], f"检查失败 {c['name']}：{c['url']}") for c in checks if c["state"] == "bad"]
        ended = [c["at"] for c in checks if c["at"]]
        if checks and all(c["state"] != "pending" for c in checks) and (since is None or (ended and max(ended) > since)):
            out.append((f"done:{oid}", f"提交 {oid[:8]} 的检查全部跑完：{pr['url']}/checks"))
    return [(k, t) for k, t in out if k not in seen]


def _pr_baseline(nid, paused_at):
    """刚暂停成「等外部」：把盯的合并请求上现有的评论、审核、已跑完的检查按编号记成看过（失败检查不记，要叫一次），
    pr_base 记这次暂停。gh 在锁外查；有一个查不到就不记 pr_base，pr_events 退回按暂停时刻判。"""
    it = next((i for i in _read() if i["id"] == nid), None)
    if not it or not it.get("watch_pr"):
        return
    base = []
    for url in it["watch_pr"]:
        pr = _pr_query(url)
        if not pr:
            return
        base += [k for k, _ in pr_news(pr, None, ()) if k[0] in "crd" or k.startswith("state:")]
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None or hit.get("paused_at") != paused_at:
            return
        hit["pr_seen"] = sorted(set(hit.get("pr_seen") or []) | set(base))
        hit["pr_base"] = paused_at
        _write(cur)


def pr_events():
    """查一遍暂停在「等外部」的条目盯的合并请求；有新动静的条目 wait_until 改成现在、pr_news 记原文链接。
    gh 在锁外查，写回前重读核对还是同一次暂停。返回 [(编号, 新动静条数)]。"""
    woke = []
    for item in _read():
        if not (item.get("paused") and (item.get("pause_why") or "").startswith(WAIT_EXT) and item.get("watch_pr")):
            continue
        since = None if item.get("pr_base") == item.get("paused_at") else _iso(item.get("paused_at") or "")
        if since is None and not item.get("pr_base"):
            continue
        seen, new = set(item.get("pr_seen") or []), []
        for url in item["watch_pr"]:
            pr = _pr_query(url)
            if pr:
                new += pr_news(pr, since, seen)
        if not new:
            continue
        with _locked():
            cur = _read_locked()
            hit = next((i for i in cur if i["id"] == item["id"]), None)
            if hit is None or hit.get("paused_at") != item.get("paused_at") or not hit.get("paused"):
                continue
            hit["pr_seen"] = (hit.get("pr_seen") or []) + [k for k, _ in new]
            hit["pr_news"] = (hit.get("pr_news") or []) + [t for _, t in new]
            hit["wait_until"] = int(time.time())
            hit.pop("wait_event", None)  # 合并请求有动静：从「只等事件」变回可到点重试
            _write(cur)
        woke.append((item["id"], len(new)))
    return woke


# 主线红了叫醒弄红它的那件活（修法 1207 第 4 条，#2527；判定在 _main_red.py）。桥每 2 分钟和 pr-events 一起调 board main-red：
# 合并闸门放行过合并的仓库分支，主线最新出结论的一轮是红的，就按弄红它的那次合并的 PR 编号找到这块板上的活，
# 每个弄红的提交只叫一次（记在 <BOARD_DIR>/main-red.json），转绿清掉。打印「wake<TAB>编号<TAB>频道<TAB>怎么叫<TAB>话」交给桥：
# 活还在工作区里做（没暂停、没交回）用 forward（th say 插进去），别的（做完、交回、暂停）用 resume（th again）。
def main_red():
    import _main_red
    try:
        seen = json.loads(_path("main-red.json").read_text(encoding="utf-8"))
    except (OSError, ValueError):
        seen = {}
    out, keep = [], {}
    for repo, base in _main_red.watched():
        key = f"{repo}@{base}"
        s = _main_red.state(repo, base)
        if not s:
            continue  # 绿或判不出：清掉记录，下次再红重新叫
        if not s.get("culprit"):
            keep[key] = seen.get(key)
            print(f"main-red: {repo} {base} 红着，最早红的提交不在查到的检查记录里，没叫人", file=sys.stderr)
            continue
        keep[key] = seen.get(key) if (seen.get(key) or {}).get("culprit") == s["culprit"] else None
        if keep[key]:
            continue
        keep[key] = {"culprit": s["culprit"], "board": s.get("board"), "at": _now()}
        it = item_by_id(s["board"]) if s.get("board") else None
        if not it or not it.get("chat"):
            print(f"main-red: {repo} {base} 红了，弄红它的是 {s['culprit'][:9]}"
                  f"（{(s.get('pr') or {}).get('url') or '没查到合并请求'}），这块板上没有对应的活，没叫人", file=sys.stderr)
            continue
        live = any(i.get("id") == it["id"] for i in _read()) and it.get("ws") and not it.get("paused") and not it.get("returned_at")
        note = _main_red.wake_note(repo, base, s).replace("\t", " ").replace("\n", " ")
        out.append(f"wake\t{it['id']}\t{it['chat']}\t{'forward' if live else 'resume'}\t{note}")
        keep[key]["woke"] = it["id"]
    keep = {k: v for k, v in keep.items() if v}
    if keep != seen:
        with _locked():
            tmp = _path("main-red.json.tmp")
            tmp.write_text(json.dumps(keep, ensure_ascii=False), encoding="utf-8")
            os.replace(tmp, _path("main-red.json"))
    return out


def _in_own_workspace(it):
    """这一轮就跑在条目绑定的工作区里（CC_SESSION_KEY 的频道 = it["ws"] 的频道）。"""
    here = _this_chat()
    return bool(here) and bool(it.get("ws")) and here == _norm_chat(it["ws"])


def unreturned_in_workspace(it):
    """#1695：工作区自己标完成却没交回——这一轮跑在条目的工作区（ws 或已放回的 ws_was）里，又没有 returned_at。
    这样收口原聊天频道收不到结果（用户 11-16「工作区把任务卡标成了完成，但没有执行交回」）。"""
    here = _this_chat()
    bound = [_norm_chat(k) for k in (it.get("ws"), it.get("ws_was")) if k]
    return bool(here) and here in bound and here != _norm_chat(it.get("chat")) and not it.get("returned_at")


NO_SILENT_DONE = ("board: #{nid} 还没交回，工作区里不能直接标完成——标了原聊天频道看不到结果。"
                  "用 th back --id {nid} --file <交回文件> 交回，主角色放行后系统自动标完成。")
NO_SILENT_ARCHIVE = ("board: #{nid} 还没交回，工作区里不能直接归档——"
                     "先用 th back --id {nid} --file <交回文件> 交回，再由派活频道归档。")


def self_pause(nid, why=None):
    """工作区在自己那一轮里 board pause 自己：不暂停、不放回，只记 pause_req（停手原因）和时刻，返回条目；
    不是这种情况返回 None，照常 pause。桥看到 pause_req 就要这一轮交 [report]（core workspace_report.go）。"""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None or hit.get("paused") or not _in_own_workspace(hit):
            return None
        hit["pause_req"] = why or "工作区自己停手"
        hit["pause_req_at"] = _bound_now()
        hit["at"] = _now()
        _write(cur)
        event(nid, "pause_req", hit, why)
    if os.path.isfile(hit.get("where") or ""):
        append_forward(hit["where"], f"{_now()} 工作区自己停手（#{nid}）{'：' + why if why else ''}。这一轮交 [report] 说做到哪。")
    return hit


def _ws_key(it):
    """条目所在频道的会话 key（<平台>:<id>）：add 时记的 sk，老条目退回 discord:<ch>。"""
    return it.get("sk") or (f"discord:{it['ch']}" if it.get("ch") else "")


# 来源：实测 2026-11-23 00:07:29 #988 放回时工作区会话关闭耗时 6.79 秒（main.log「slow agent session close elapsed=6.792772833s」）超出原 WS_TIMEOUT=5 秒；源码 engine.go:79 slowAgentClose=3s、engine.go:6325 closeAgentSessionBy，带 --stop 放回工作区预留 15 秒
WS_PARK_TIMEOUT = 15


def _park_once(cc, sk, chat, bound=None, stop=False, raise_on_err=False):
    """<桥> workspace park 一次，只放 chat 交的那一件（绑定时刻 bound 及以前最新的那件）：工作区眼下不归 chat、
    或那件早已收尾（工作区做完放回、又被别人或 chat 自己的新活领走）时桥拒绝（not owned），什么都不动。
    True 放回了 / False 那里还有活 / None 不在工作区、不归它、早已放回或失败（失败写 stderr）。
    raise_on_err: True 时遇到超时或命令报错（排除 not owned）抛出 RuntimeError，供 pause 等入口阻断并报错。"""
    args = [cc, "workspace", "park", "--session-key", sk, "--chat", chat]
    if bound:
        args += ["--before", bound]
    if stop:
        args.append("--stop")
    timeout = WS_PARK_TIMEOUT if stop else WS_TIMEOUT
    try:
        p = subprocess.run(args + ["--json"],
                           capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=timeout)
    except (OSError, subprocess.SubprocessError) as e:
        err = f"工作区没放回（{e}）"
        if raise_on_err:
            raise RuntimeError(err) from e
        print(f"board: {err}", file=sys.stderr)
        return None
    if p.returncode != 0:
        if "not owned" not in p.stderr:  # 不在工作区里（聊天频道）或工作区早已空：不用放
            err = f"工作区没放回（{p.stderr.strip()[:200]}）"
            if raise_on_err:
                raise RuntimeError(err)
            print(f"board: {err}", file=sys.stderr)
        return None
    try:
        return bool(json.loads(p.stdout).get("freed"))
    except ValueError:
        return None


def _park_done(hit):
    """收尾（done / accepted）时条目还绑着工作区（没交回就直接结束）：当场放回，不等每小时对账（用户 2026-11-04
    「工作区用完了及时清理」「交回/暂停/验收完当场放回」）。和 pause 一样：不在那个工作区里结束的连同那一轮一起停。"""
    if not isinstance(hit, dict) or not hit.get("ws"):
        return
    freed = park_workspace(hit, stop=not _in_own_workspace(hit))
    if freed is not None:
        print("工作区已放回池子，会话已清" if freed else "工作区里还有别的活，先不放回")


def park_workspace(it, stop=False, raise_on_err=False):
    """暂停即放回（用户同意的「停着的活挪到待办列表」）：条目是 th give 交活时建、绑了工作区的（it["ws"]），
    <桥> workspace park 放掉它在那里的那一件交接；那里没别的活在做，桥就把工作区放回池子并清掉会话
    （core/team_workspace.go ParkTeamWorkspace）。只按绑定的条目放：没绑的（在工作区里手动 add 的）不动桥，
    免得把刚交、还没上板的活一起放掉、串频道（审查 ~/.claude/reviews/ws-stale-local-code.md 第二轮）。
    stop：用户叫停（board pause）时连工作区正在跑的那一轮一起打断，暂停后不再有输出；th ask 自己挂起不打断
    （用户 2026-10-28「我都说不做了，你还问我」「为什么工作区没暂停」）。
    返回 True 放回了 / False 还有别的活留着 / None 没绑工作区、没桥或失败（失败写 stderr，不拦 pause）。"""
    cc = _cc_bin()
    if not it.get("ws") or not cc or not it.get("chat"):
        return None  # 没记交活的聊天频道：认不出工作区眼下是不是还在做这件，不放（宁可多占，不停别人的活）
    return _park_once(cc, it["ws"], it["chat"], it.get("bound"), stop, raise_on_err=raise_on_err)


# User, 2026-10-24: "稳定的一放一收，以小时为力度". Unfinished tasks with no
# progress for one hour stay on the board as paused and release only their bound handoff (#261).
STALE_AFTER = 60 * 60


def _ps_quote(s):
    return "'" + str(s).replace("'", "''") + "'"


def _timer_command(windows=None):
    """定时跑的 board refresh：桥用自己的环境跑，钉住板子目录和 PR 仓库（开关、门槛在板子目录里，见 prune_conf）。"""
    script = str(Path(__file__).resolve())
    if (os.name == "nt") if windows is None else windows:
        # 桥在 Windows 上通过 powershell.exe -Command 跑 --exec（core/engine_sched.go），不能用 Unix 的 env 语法。
        assigns = [f"$env:BOARD_DIR={_ps_quote(DIR)}"]
        if os.environ.get("BOARD_PR_REPO"):
            assigns.append(f"$env:BOARD_PR_REPO={_ps_quote(os.environ['BOARD_PR_REPO'])}")
        return f"{'; '.join(assigns)}; & {_ps_quote(sys.executable)} -X utf8 {_ps_quote(script)} refresh"
    env = [f"BOARD_DIR={shlex.quote(str(DIR))}"]
    if os.environ.get("BOARD_PR_REPO"):
        env.append(f"BOARD_PR_REPO={shlex.quote(os.environ['BOARD_PR_REPO'])}")
    return f"env {' '.join(env)} {shlex.quote(sys.executable)} {shlex.quote(script)} refresh"


# 兜底定时器（用户 2026-10-29「他那边返回给你的时候，这个定时任务自动删了，你那边还是要有个定时任务，防止说他那边超时」）：
# 交活时在交活的聊天频道（条目 chat）挂一个，到点叫醒那里的主角色查卡在哪、跟用户说；
# 条目结束（工作区 [report] 交回，桥调 board update 已完成）、提问让出（board ask）、暂停、「谁」改走时撤掉。
# 结果靠工作区 [report] 推回聊天频道，定时器只管超时，不轮询。条目上记 guard（timer id）。
GUARD_DELAY = "30m"  # 橘定的默认（交接 notes/ws-fallback-timer-1029.md）
TIMER_ID_RE = re.compile(r"Timer created:\s*(\S+)")


def _guard_prompt(it, delay):
    where = it.get("who") or "工作区"
    return (f"兜底到点：#{it['id']}「{it.get('what', '')}」交给{where} {delay} 了，还没交回。"
            f"先看任务板 #{it['id']}：已经完成或暂停就什么都不说，只回 NO_REPLY。"
            f"还在做就查卡在哪（工作区最后的发言、看门催促、命令是不是挂住），"
            f"要接着等就用 th say {it['id']} \"<要它做的>\" 催一下，不自己 timer add，然后只回 NO_REPLY。"
            # #1188：兜底是系统内部检查，不对用户汇报进度；只有卡住要用户拍板或动手时才说
            f"只有卡住、非用户拍板或动手不可时，才跟用户说一句要用户做什么，并写明这是兜底检查发现的、不是用户要求的。")


def _del_timer(tid):
    cc = _cc_bin()
    if not tid or not cc:
        return
    try:
        p = subprocess.run([cc, "timer", "del", tid], capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=WS_TIMEOUT)
    except (OSError, subprocess.SubprocessError) as e:
        print(f"board: 兜底定时器 {tid} 没撤掉（{e}）", file=sys.stderr)
        return
    if p.returncode and "not found" not in (p.stderr + p.stdout).lower():  # 已经到点触发过：不用撤
        print(f"board: 兜底定时器 {tid} 没撤掉（{p.stderr.strip()[:200]}）", file=sys.stderr)


def disarm_guard(nid):
    """撤掉 #nid 的兜底定时器（没有就什么都不做）。"""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        tid = hit.pop("guard", None) if hit else None
        if tid:
            _write(cur)
    _del_timer(tid)


def arm_guard(nid, delay=None):
    """给 #nid 挂（或重挂）兜底定时器，返回 timer id；条目没记聊天频道、没桥、挂不上返回 None（只警告，不拦交活）。"""
    delay = delay or GUARD_DELAY
    disarm_guard(nid)
    cc = _cc_bin()
    it = next((i for i in _read() if i["id"] == nid), None)
    if not cc or it is None or not it.get("chat"):
        return None
    try:
        p = subprocess.run([cc, "timer", "add", "-s", it["chat"], "--delay", delay, "--timeout-mins", "0",
                            "--silent", "--guard", "--desc", f"兜底 #{nid}：工作区 {delay} 没交回就查", "--prompt", _guard_prompt(it, delay)],
                           capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=WS_TIMEOUT)
    except (OSError, subprocess.SubprocessError) as e:
        print(f"board: #{nid} 兜底定时器没挂上（{e}）", file=sys.stderr)
        return None
    m = TIMER_ID_RE.search(p.stdout)
    if p.returncode or not m:
        print(f"board: #{nid} 兜底定时器没挂上（{(p.stderr.strip() or p.stdout.strip())[:200]}）", file=sys.stderr)
        return None
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:  # 挂的时候条目已经结束了
            stale = True
        else:
            stale = False
            hit["guard"] = m.group(1)
            _write(cur)
    if stale:
        _del_timer(m.group(1))
        return None
    return m.group(1)


WS_NAME_RE = re.compile(r"^(工作区\d+)")  # 「谁」= 工作区名 + 主角色名（th give 写的 f"{name}{lead_name}"）


def _ws_id_by_name(cc, chat, name):
    """chat 所在分类的共享池里叫 name 的工作区 → <平台>:<id>；查询失败抛错，不能当成改派依据。"""
    try:
        p = subprocess.run([cc, "workspace", "list", "--session-key", chat, "--json"],
                           capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=WS_TIMEOUT)
    except (OSError, subprocess.SubprocessError) as e:
        raise ValueError(f"查询工作区列表失败（{e}）") from e
    if p.returncode != 0:
        err = (p.stderr.strip() or p.stdout.strip())[:200]
        raise ValueError(f"查询工作区列表失败（{err}）")
    try:
        pool = json.loads(p.stdout)["pool"]
        if not isinstance(pool, list):
            raise ValueError("pool 不是列表")
    except (ValueError, KeyError, TypeError) as e:
        raise ValueError("查询工作区列表失败：桥返回的数据无效") from e
    plat = chat.split(":", 1)[0]
    return next((f"{plat}:{w['id']}" for w in pool if isinstance(w, dict) and w.get("name") == name and w.get("id")), None)


def dispatch_roles(it):
    """Use the same project names for claims as the bridge's resume check."""
    return (it.get("dispatcher") or "").strip(), (it.get("executor") or "").strip()


def reoccupy(it, ws):
    """暂停或把「谁」改走时工作区已放回池子（park），可能已被别的聊天频道领走；这时恢复，工作区会同时归两个聊天频道、
    上报串到后来的频道。所以 resume / 把「谁」改回工作区之前，先以交活的聊天频道（it["chat"]）向桥认领它
    （<桥> workspace claim，core ClaimTeamWorkspace：归别的聊天频道就拒绝，没被领走就记回原聊天频道、加一件在做的交接）。
    返回 None 可以继续（已收回，或条目没记聊天频道、没桥：不涉及桥）/ 字符串：拒绝的原因，板子不改。"""
    cc, chat = _cc_bin(), it.get("chat")
    if not cc or not chat or not ws:
        return None
    dispatcher, executor = dispatch_roles(it)
    worker = executor or dispatcher
    env = dict(os.environ, CC_PROJECT=worker) if worker else None
    try:
        # --board：桥按编号把这件活记回「派出」（#699），看门恢复后只写这一条的进展
        p = subprocess.run([cc, "workspace", "claim", ws.split(":", 1)[-1], "--session-key", chat, "--board", str(it["id"])],
                           capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=WS_TIMEOUT, env=env)
    except (OSError, subprocess.SubprocessError) as e:
        return f"问不到桥这个工作区眼下归谁（{e}）"
    if p.returncode != 0:
        err = (p.stderr.strip() or p.stdout.strip())[:200]
        if "another chat channel" in err or "workspace-owned" in err:
            return f"工作区暂停后被别的聊天频道领走了（{err}）"
        return f"向桥收回工作区失败（{err}）"
    return None


def _refuse(nid, why):
    sys.exit(f"#{nid} 不能回到原工作区：{why}，板子没改。把「谁」改成「待接手」（board update {nid} <状态> \"\" 待接手），"
             f"或用 th again {nid} \"<要补的话>\" 另交一个工作区")


def bind_pr(nid, url, no_deploy):
    match = re.fullmatch(r"https://github\.com/([\w.-]+/[\w.-]+)/pull/([1-9]\d*)", url)
    if not match:
        raise ValueError("需要完整 GitHub PR 链接")
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        actor = os.environ.get("CC_PROJECT", "")
        if hit is None or not actor or actor not in (hit.get("dispatcher"), hit.get("executor")):
            raise ValueError("只有该条目的派活人可以绑定 PR 与部署范围")
        binding = {"url": url, "repo": match[1], "number": int(match[2]),
                   "no_deploy": no_deploy, "bound": hit.get("bound", "")}
        if hit.get("pr_binding") != binding:
            # A different PR is a different generation: the old merge/deploy state is not this one's
            # (#985 review 2.1: rebinding used to keep the old await_deploy and compare the wrong commit).
            hit.pop("pr_merge", None)
            hit.pop("await_deploy", None)
            hit.pop("deployed", None)
        hit["pr_binding"] = binding
        _write(cur)


def reconcile_merged_prs():
    """Query outside the board lock, then compare the binding/generation before recording."""
    for item in _read():
        binding = item.get("pr_binding") or {}
        if not binding or item.get("paused") or item.get("pr_merge") or binding.get("bound") != item.get("bound", ""):
            continue
        try:
            result = subprocess.run(["gh", "pr", "view", str(binding["number"]), "--repo", binding["repo"],
                                     "--json", "state,mergedAt,mergeCommit,statusCheckRollup"], capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=30)
            if result.returncode != 0:
                print(f"board: #{item['id']} PR 查询失败，保留原状态", file=sys.stderr)
                continue
            pr = json.loads(result.stdout)
        except (OSError, subprocess.TimeoutExpired, ValueError) as err:
            print(f"board: #{item['id']} PR 查询失败：{err}", file=sys.stderr)
            continue
        if pr.get("state") != "MERGED" or not pr.get("mergedAt"):
            continue
        with _locked():
            cur = _read_locked()
            hit = next((i for i in cur if i["id"] == item["id"]), None)
            if hit is None or hit.get("pr_binding") != binding or hit.get("bound", "") != binding["bound"] or hit.get("pr_merge") or hit.get("paused"):
                continue
            hit["pr_merge"] = {"url": binding["url"], "merged_at": pr["mergedAt"], "commit": (pr.get("mergeCommit") or {}).get("oid", "")}
            if binding.get("no_deploy"):
                hit.setdefault("returned_at", _bound_now())
                hit["reviewer"] = _handback_reviewer(hit)
                hit["status"] = "待收口：PR 已合并（不部署），等待验收"
            else:
                # 要部署的：合并前已审过（审过才合），现在等集中发布，不是卡住也不是待验收（#134 ③）。
                # 部署后 board deployed 转「待上线验收」，桥再自动派非作者去验。
                for key in ("returned_at", "review_rejected"):
                    hit.pop(key, None)
                _clear_reviewer(hit)
                hit["await_deploy"] = dict(hit["pr_merge"])
                hit["status"] = "等发布：PR 已合并，等集中发布上线"
            hit["at"] = _now()
            _write(cur)
            simple = REVIEW_TIERS.get(hit.get("review_tier") or "simple") != "complex"
        # 小活合并且检查都过就自动收口，大活（board tier complex）仍等人看
        # （用户 2026-11-04 23:2x「小活交回时，只要检查都过了就自动收口，大活才需要人看」）。
        # 只对不部署（no_deploy）的绑定生效：要部署的活合并后还要上线，先等发布、部署后转
        # 「待上线验收」再走这一遍自动收口，合并就关会把它整个跳过、await_deploy 永远挂着
        # （用户 2026-11-04 17:07「已合待部署的活单列等发布，部署后转待上线验收并自动派非作者验」）。
        if binding.get("no_deploy") and simple and not _protected(hit) and checks_green(pr.get("statusCheckRollup")):
            ended = done(item["id"], 0)
            if ended:
                _park_done(ended)
                print(f"board: #{item['id']} PR 已合并、检查全过，小活自动收口")


CHECK_OK = {"SUCCESS", "SKIPPED", "NEUTRAL"}


def checks_green(rollup):
    """GitHub statusCheckRollup 全部成功/跳过才算过；没有检查记录不算过（不能凭空收口）。"""
    if not rollup:
        return False
    for c in rollup:
        state = (c.get("conclusion") or c.get("state") or "").upper()
        if state not in CHECK_OK:
            return False
    return True


def _deploy_contains(repo, merge, deployed):
    """部署的提交是否已含合并提交：GitHub compare base...head，head 领先或相同即含。None = 查不到。"""
    try:
        result = subprocess.run(["gh", "api", f"repos/{repo}/compare/{merge}...{deployed}", "--jq", ".status"],
                                capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=GH_TIMEOUT)
    except (OSError, subprocess.TimeoutExpired):
        return None
    if result.returncode != 0:
        return None
    return {"ahead": True, "identical": True, "behind": False, "diverged": False}.get(result.stdout.strip())


def deployed_changes(previous, current, numbers):
    repo = "zuiho-kai/bothouse"
    result = {}
    for number in numbers:
        try:
            raw = subprocess.run(["gh", "pr", "view", number, "--repo", repo, "--json", "state,mergeCommit"],
                                 capture_output=True, text=True, encoding="utf-8", errors="replace",
                                 check=True, timeout=GH_TIMEOUT)
            pr = json.loads(raw.stdout)
            if not isinstance(pr, dict) or pr.get("state") != "MERGED" or not isinstance(pr.get("mergeCommit"), dict):
                continue
            merge = pr["mergeCommit"].get("oid")
            if not isinstance(merge, str) or not re.fullmatch(r"[0-9a-f]{40}", merge):
                continue
            if _deploy_contains(repo, merge, current) and _deploy_contains(repo, merge, previous) is False:
                result[number] = merge
        except (OSError, subprocess.SubprocessError, ValueError):
            continue
    return result


def mark_deployed(commit, nids=None):
    """部署成功（桥以 commit 版本起来）后：等发布的条目若已含在 commit 里，转「待上线验收」并记交回时刻，
    桥的验收调度据此自动挑非作者去做上线验收（用户 2026-11-04「可以」：部署成功自动转待上线验收并派肥鱼验）。
    gh 查询在锁外做，写回前再核一遍条目没变。返回转了的编号。"""
    moved = []
    for item in _read():
        wait = item.get("await_deploy") or {}
        binding = item.get("pr_binding") or {}
        if nids and item["id"] not in nids:
            continue
        if not wait:
            continue
        # Say why an item that IS waiting cannot be moved, instead of hanging silently (#985 review 2.4).
        if item.get("paused"):
            print(f"board: #{item['id']} 正在暂停（{item.get('pause_why') or '无原因'}），先不转待上线验收", file=sys.stderr)
            continue
        if not wait.get("commit") or not binding.get("repo"):
            print(f"board: #{item['id']} 等发布记的是 {wait.get('commit') or '(空提交)'}、仓库 {binding.get('repo') or '(没绑 PR)'}，"
                  f"没法核对是否已上线，先不动；重新 board pr 绑定后可再跑 board deployed", file=sys.stderr)
            continue
        has = _deploy_contains(binding["repo"], wait["commit"], commit)
        if has is None:
            print(f"board: #{item['id']} 查不到 {commit[:8]} 是否含合并提交，先不动", file=sys.stderr)
            continue
        if not has:
            continue
        with _locked():
            cur = _read_locked()
            hit = next((i for i in cur if i["id"] == item["id"]), None)
            # Re-read under the lock: the generation and the PAUSE must be the ones queried
            # (#985 review 2.3: an item paused meanwhile must not be written silently).
            if hit is None or hit.get("await_deploy") != wait or hit.get("pr_binding") != binding or hit.get("paused"):
                continue
            hit.pop("await_deploy")
            hit["deployed"] = {"commit": commit, "at": _bound_now()}
            hit["returned_at"] = _bound_now()
            hit["reviewer"] = _handback_reviewer(hit)
            hit["status"] = f"待上线验收：已随 {commit[:8]} 部署"
            hit["at"] = _now()
            _write(cur)
            event(hit["id"], "returned", hit)
        moved.append(item["id"])
    return moved


REVIEW_TIERS = {"simple": "simple", "简单": "simple", "complex": "complex", "复杂": "complex"}


def set_model(nid, model, effort=None):
    """这件活交活时指定的模型和推理强度（th give / th again --model，#2075）：任务板显示，接回、续做时照它再切。"""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return False
        if model:
            hit["model"] = model
        else:  # 没有模型（撤回一次没接回的换模型）：清掉，回到按工作区自己的模型跑
            hit.pop("model", None)
        if model and effort:
            hit["effort"] = effort
        else:
            hit.pop("effort", None)
        _write(cur)
    return True


def set_work_tier(nid, tier):
    """这件活按哪一档派的（th give --tier，记在 work_tier：work 普通、hard 难；角色配了难活档才有）。续做、返工时照这一档在接活角色的配置里取模型；
    手带 --model 的活没有档（tier 给空就清掉）。"""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return False
        if tier:
            hit["work_tier"] = tier
        else:
            hit.pop("work_tier", None)
        _write(cur)
        return True


def set_tier(nid, tier):
    """验收档位记在条目 review_tier 上，桥的复盘扫描（core/team_task_review.go）按它选审核人。"""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return False
        hit["review_tier"] = REVIEW_TIERS[tier]
        _write(cur)
    return True


# 计费机器一物一主（#2880）：一件活登记「占用：哪台机器、谁、几点必关」，同一台机器在必关时刻之前只认这一件。
# 12-11 那台 A3：工作区开机、鲸鱼娘挂定时防偷扣、龙娘转话，三只手碰一台机器，放行靠频道里一句「守护撤了没」，66 分钟一题没跑。
# 现成的 /tmp/a3_bench.lock 是远端机器上按单次跑分排队的 flock，只管同一时刻一条跑分，不管哪件活、谁、几点关；_deadline.py
# 只管 bgrun/later 什么时候回来看，不杀不关。所以占用记在任务板上（唯一的账），到点必关落在开机命令自带的超时上（OCCUPY_RUN）。
# 只在 board list 里显示，不进 fmt：fmt 是 ctxsvc 附进每个会话上下文的那份，这里不往上下文加字。
OCCUPY_RUN = ("开机那条命令自带到点必关，不另挂定时盯：bgrun <名字> {secs} sh -c "
              "'perl -e \"alarm shift; exec @ARGV\" {run_secs} <开机并跑>; <关机>'"
              "（跑的那段到点被 perl 的 alarm 杀掉，后面的关机照样跑；bgrun 的 {secs} 秒是整条的硬上限）")
OCCUPY_STOP_GRACE = 300  # 秒：留给关机那一步的时间（A3 release --stop-stage 实测一两分钟，放宽到 5 分钟）


def parse_until(text, ref=None):
    """「几点必关」→ epoch：HH:MM（之后第一个，跨午夜算明天）、MM-DD HH:MM、YYYY-MM-DD HH:MM。认不出返回 None。"""
    ref = time.time() if ref is None else ref
    s = str(text or "").strip()
    if re.fullmatch(r"\d{1,2}:\d{2}", s):
        return _deadline(s, ref)
    for f in ("%Y-%m-%d %H:%M", "%m-%d %H:%M"):
        try:
            d = datetime.strptime(s, f)
        except ValueError:
            continue
        if f == "%m-%d %H:%M":
            d = d.replace(year=time.localtime(ref).tm_year)
        return int(time.mktime(d.timetuple()))
    return None


def _occ_active(i, now):
    o = i.get("occupy") or {}
    return o if o.get("machine") and float(o.get("until") or 0) > now else None


def occupied(now=None):
    """板上还在占用期的：[(条目, 占用)]。条目离开任务板（done）或过了必关时刻就不算。"""
    now = time.time() if now is None else now
    return [(i, o) for i in items() for o in [_occ_active(i, now)] if o]


def _machine_re(machine):
    return re.compile(rf"(?<![A-Za-z0-9]){re.escape(machine)}(?![A-Za-z0-9])", re.I)


def occupy_clash(machine=None, text="", skip=None, now=None):
    """要派的活碰到别人占着的机器：返回 [(条目, 占用)]。machine：这次登记要占的；text：任务文件，里面点了名的占用机器也算，
    除非任务文件写了一行「不占 <机器>」（只读、只分析时用）。skip：这件活自己。"""
    hits = []
    for i, o in occupied(now):
        if skip is not None and i.get("id") == skip:
            continue
        m = str(o["machine"])
        named = bool(text) and _machine_re(m).search(text) and not re.search(rf"不占\s*{re.escape(m)}", text, re.I)
        if (machine and machine.lower() == m.lower()) or named:
            hits.append((i, o))
    return hits


def known_machines():
    """计费机器名单（#2880 补洞）：不另造名单，只认任务板自己登记过的——板上条目的占用栏，加 board-events.jsonl 里
    每一次 occupy / release 的机器名。登记过一次的机器，以后派活点到它就得写明占不占。"""
    names = {}
    for i in items():
        m = str((i.get("occupy") or {}).get("machine") or "").strip()
        if m:
            names.setdefault(m.lower(), m)
    try:
        with open(_path(EVENTS), encoding="utf-8") as fh:
            for line in fh:
                if '"occupy"' not in line and '"release"' not in line:
                    continue
                try:
                    rec = json.loads(line)
                except ValueError:
                    continue
                if rec.get("kind") not in ("occupy", "release"):
                    continue
                m = str(rec.get("note") or "").rpartition(" 到 ")[0 if rec["kind"] == "occupy" else 2].strip()
                if m:
                    names.setdefault(m.lower(), m)
    except OSError:
        pass
    return sorted(names.values())


def unclaimed_machines(text, hold=""):
    """任务文本里点了名、又没登记占用（--hold）也没写「不占 <机器>」的计费机器。"""
    return [m for m in known_machines()
            if m.lower() != str(hold or "").lower() and _machine_re(m).search(text or "")
            and not re.search(rf"不占\s*{re.escape(m)}", text or "", re.I)]


def occupy_line(i, o):
    return (f"#{i['id']} 占着 {o['machine']}（{o.get('who') or i.get('who') or '?'}，"
            f"{time.strftime('%m-%d %H:%M', time.localtime(float(o['until'])))} 必关）：{short(i)}")


def occupy(nid, machine, until, who="", now=None):
    """登记 #nid 占用 machine 到 until（epoch）。别的活占着同一台就不登，返回（False, 占着的那条说明）；成了返回（True, 开机命令写法）。"""
    now = time.time() if now is None else now
    if until <= now:
        return False, "必关时刻已经过了"
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return False, f"#{nid} 不在任务板上"
        for i in cur:
            o = _occ_active(i, now)
            if i is not hit and o and str(o["machine"]).lower() == machine.lower():
                return False, occupy_line(i, o)
        hit["occupy"] = {"machine": machine, "who": who or _member(hit.get("who")) or os.environ.get("CC_PROJECT", ""),
                         "until": int(until), "at": _bound_now()}
        _write(cur)
    secs = int(until - now)
    event(nid, "occupy", hit, f"{machine} 到 {time.strftime('%m-%d %H:%M', time.localtime(until))}")
    return True, OCCUPY_RUN.format(secs=secs, run_secs=max(60, secs - OCCUPY_STOP_GRACE))


def release(nid):
    """撤掉 #nid 的占用（机器已关）。返回撤掉的占用，没有返回 None。"""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        o = hit.pop("occupy", None) if hit else None
        if o:
            _write(cur)
    if o:
        event(nid, "release", hit, o.get("machine"))
    return o


def _iso_ts(value):
    if not isinstance(value, str) or not value.strip():
        return None
    try:
        dt = datetime.fromisoformat(re.sub(r"\.\d+", lambda m: m[0][:7].ljust(7, "0"), value.strip()).replace("Z", "+00:00"))
        return dt.timestamp(), dt.tzinfo is not None
    except ValueError:
        return None


def _ts_before(left, right):
    a, b = _iso_ts(left), _iso_ts(right)
    return a is not None and b is not None and a[1] == b[1] and a[0] < b[0]


def returned(nid, reviewer, at=None, bound=None, receipt=None):
    """Record a delivered report, not acceptance. Repeated reports keep the deadline."""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if bound is not None:
            if not bound or not receipt or hit is None or hit.get("bound") != bound:
                return False
            receipts = hit.setdefault("relay_returns", [])
            if receipt in receipts:
                return True
            if hit.get("paused"):
                return False  # A late relay must never undo an explicit pause.
            receipts.append(receipt)
        archived = None
        if hit is None:
            # Legacy workers may say "done" before their final report (#770). That is
            # execution completion, not dispatcher acceptance of a delivered artifact.
            archived = _read_locked("board-done.jsonl")
            hit = next((i for i in reversed(archived) if i["id"] == nid), None)
            if hit is None or not hit.get("chat"):
                return False
            if hit.get("review_accepted_at") or hit.get("archived"):
                return True  # a delayed report must not reopen an accepted or archived task
            hit = dict(hit)
            for key in ("done_at", "auto_pruned", "returned_at"):
                hit.pop(key, None)
            cur.append(hit)
        if hit.get('user_paused') or (at and _ts_before(at, hit.get("bound"))):
            return False
        needs_cleanup = bool(hit.get("ws") or hit.get("guard"))
        if hit.get("returned_at") and not needs_cleanup and not (hit.get("ws") and _ts_before(hit["returned_at"], hit.get("bound"))):
            if bound is not None:
                _write(cur)
            return True
        if not hit.get("returned_at") or (hit.get("ws") and _ts_before(hit["returned_at"], hit.get("bound"))):
            hit["returned_at"] = datetime.fromisoformat(re.sub(r"\.\d+", lambda m: m[0][:7].ljust(7, "0"), at).replace("Z", "+00:00")).isoformat() if at else _bound_now()
        has_active_swap = hit.get("swap_state") in _SWAP_GUARD_STATES
        hit["reviewer"] = _handback_reviewer(hit, reviewer)
        hit.pop("review_rejected", None)  # A new handback supersedes the earlier rejection.
        hit.pop("pause_req", None)  # 停手的那一轮交回了
        hit.pop("pause_req_at", None)
        _retire_ask(hit, '已交回')
        if not (has_active_swap and _is_swap_status(hit.get("status"))):
            hit["status"] = "已交回待验收"
        hit["at"] = _now()
        if hit.get("chat"):
            hit["sk"] = hit["chat"]
        if hit.get("ws"):
            hit["ws_was"] = hit.pop("ws")
        hit.pop("paused", None)
        hit.pop("pause_why", None)
        hit.pop("halted", None)
        for k in ("backlog", "backlog_why", "backlog_at", "backlog_by"):
            hit.pop(k, None)  # 真交回了：从待办回到待验收
        _back_to_chat(hit)
        tid = hit.pop("guard", None)
        _wake_dependents(cur, nid, "已交回")
        _write(cur)
        event(nid, "returned", hit)
        if archived is not None:
            _write([i for i in archived if i["id"] != nid], "board-done.jsonl")
    _del_timer(tid)
    return True


def reject(nid, reason, user_change=False):
    """Keep feedback for th again's occupancy-aware dispatch.

    user_change: the user changed the requirement after the handback. The work goes back the same way,
    but nobody judged it, so it is not a failed review round and never reaches REWORK_CAP."""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None or not hit.get("returned_at") or hit.get("paused") or hit.get("user_paused") or hit.get("halted"):
            return False
        _invalidate_whole(cur, nid)
        hit.pop("returned_at", None)
        _clear_reviewer(hit)
        for k in ("backlog", "backlog_why", "backlog_at", "backlog_by"):
            hit.pop(k, None)  # 打回要返工：从待办回到暂停（团队板「暂停」块，等你处理）
        # Rework is not the build already deployed for review (#985 review 2.2): the next handback
        # binds its own PR and deployment again.
        hit.pop("await_deploy", None)
        hit.pop("deployed", None)
        hit["paused"] = hit["at"] = _now()
        hit["paused_at"] = _bound_now()
        hit["paused_by"] = os.environ.get("CC_PROJECT", "")
        hit.pop("halted", None)
        if user_change:
            hit.pop("review_rejected", None)
            hit["status"] = hit["pause_why"] = "用户新要求：" + reason
            _write(cur)
            event(nid, "paused", hit, hit["pause_why"])
            return True
        hit["review_rejected"] = reason
        rounds = hit.get("reject_reasons") or []
        rounds.append(reason)
        hit["reject_reasons"] = rounds
        # 返工上限（11-06 用户：评审死循环）。#2483（用户 12-07 15:29「自动搞，自动批，不要每次我说做」、15:55「可以，做」）：
        # 第二次起理由不同、交的东西也变了，不再停下等用户，照常续做，th no 换一个干净工作区开新会话（主角色可同时 --model 换模型、在话里缩小范围）；
        # 文字相似只能提示可能在重复返工，先停下由主角色对照证据。
        handed = _handed_text(hit)
        prev = hit.get("reject_handed")
        hit["reject_handed"] = handed[:HANDED_KEEP]
        capped = len(rounds) >= REWORK_CAP
        match = next((r for r in reversed(rounds[:-1]) if same_reason(reason, r)), None) if capped else None
        stale = capped and match is None and prev is not None and no_real_change(prev, handed)
        if match is not None or stale:
            hit["rework_cap"] = True
            hit.pop("review_rejected", None)
            title = "连着两轮交回疑似没有实质改动" if stale else "两次打回理由相似"
            where = hit.get("where")
            report = str(Path(where).with_suffix(".report.md")) if where and Path(where).name else "未记录交回路径"
            review = (f"#{nid} 第 {len(rounds)} 次退回，{title}。已暂停，未再次派工。\n"
                      f"此前退回：{match or rounds[-2]}\n本次退回：{reason}\n交回：{report}\n"
                      f"主角色本轮核对两次缺口。原授权内有新证据或新办法就用 th again {nid} \"<新办法>\" 续做，"
                      f"否则保留暂停并说明未完成项。确需用户决定才用 th ask --id {nid} --file - 转问。")
            _save_ask_locked(hit, review, title)
            hit["pause_why"] = ASK_LEAD_WHY
        elif capped:
            # 理由不同、交的东西也变了：不锁、不问用户，th no 照常续做，换干净工作区
            hit["pause_why"] = f"{REROUTE_WHY}（第 {len(rounds)} 次）：" + reason
        else:
            hit["pause_why"] = "验收退回：" + reason
        hit["status"] = hit["pause_why"]
        _write(cur)
        event(nid, "rejected", hit, reason)
    if match is not None or stale:
        if where and os.path.isfile(where):
            append_forward(where, f"{_now()} #{nid} {title}，已暂停交主角色复核。本次退回：{reason}")
        return "stale" if stale else "same"
    if capped:
        return "reroute"
    return True


REWORK_CAP = 2
REVIEW_SWAP_LIMIT = 2
_SWAP_WS_PREFIX_RE = re.compile(r"^工作区\d*\s*")
_SWAP_GUARD_STATES = ("awaiting_author_verify", "escalated", "resolved")
_MENTION_ID_RE = re.compile(r"^<@!?([^>]+)>$")
_TEAM_IDENTITY_CACHE = {}


def _strip_ws_prefix(who):
    """Strip leading workspace prefix ('工作区<digits>') and surrounding whitespace."""
    return _SWAP_WS_PREFIX_RE.sub("", str(who or "").strip()).strip()


def _clean_author_who(who):
    val = _strip_ws_prefix(who)
    return "" if val in ("-", "待接手") else val


def _team_identity_index():
    """Load canonical member identity maps from gate-team.json and config.toml without mutating lead globals."""
    try:
        setup_dir = datadir.setup_dir()
    except SystemExit:
        return {}, {}
    team_env = os.environ.get("GATE_TEAM", "").strip()
    team_path = Path(team_env).expanduser() if team_env else (setup_dir / "gate-team.json")
    if not team_path.is_file():
        return {}, {}
    cfg_path = setup_dir / "config.toml"
    try:
        t_st = team_path.stat()
        t_key = (str(team_path), t_st.st_mtime_ns, t_st.st_size)
    except OSError:
        return {}, {}
    try:
        c_st = cfg_path.stat()
        c_key = (str(cfg_path), c_st.st_mtime_ns, c_st.st_size)
    except OSError:
        c_key = (str(cfg_path), 0, 0)
    cache_key = (t_key, c_key)
    cached = _TEAM_IDENTITY_CACHE.get(cache_key)
    if cached is not None:
        return cached
    try:
        raw_team = json.loads(team_path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {}, {}
    if not isinstance(raw_team, dict):
        return {}, {}

    subs = raw_team.get("subs") if isinstance(raw_team.get("subs"), dict) else {}
    lead_entry = raw_team.get("lead") if isinstance(raw_team.get("lead"), dict) else {}
    of = {k: m["team"] if isinstance(m, dict) and m.get("team") in subs else "" for k, m in subs.items()}
    members = {}
    if lead_entry:
        members[""] = lead_entry
    for k in sorted(subs, key=lambda key: of[key] != ""):
        if isinstance(subs[k], dict):
            members[k] = subs[k]

    cfg_projects = datadir.projects(cfg_path) if cfg_path.is_file() else []
    lead_name = str(lead_entry.get("name") or "").strip()
    lead_candidates = [
        p["name"] for p in cfg_projects
        if p.get("name") and lead_name and p.get("team_name") == lead_name and p["name"] not in members
    ]
    lead_project = lead_candidates[0] if len(lead_candidates) == 1 else ""

    token_hits = {}
    member_storage = {}
    member_team = {}
    for k, m in members.items():
        if k == "":
            canon = lead_project or "\x00lead"
            storage = lead_project
            member_team[canon] = ""
        else:
            canon = str(k).strip()
            storage = canon
            member_team[canon] = of.get(k, "")
        member_storage[canon] = storage
        tokens = []
        if k:
            tokens.append(k)
        elif lead_project:
            tokens.append(lead_project)
        name = str(m.get("name") or "").strip()
        if name:
            tokens.append(name)
        for alias in (m.get("aliases") or []):
            if str(alias or "").strip():
                tokens.append(str(alias).strip())
        mid = str(m.get("id") or "").strip()
        if mid:
            tokens.append(mid)
        if name:
            for p in cfg_projects:
                if p.get("name") and p.get("team_name") == name:
                    tokens.append(str(p["name"]).strip())
        for tok in tokens:
            low = tok.strip().lower()
            if not low:
                continue
            token_hits.setdefault(low, [])
            if canon not in token_hits[low]:
                token_hits[low].append(canon)

    token_map = {}
    for low, hits in token_hits.items():
        main_hits = [h for h in hits if not member_team.get(h)] or hits
        if len(main_hits) == 1:
            token_map[low] = main_hits[0]

    result = (token_map, member_storage)
    _TEAM_IDENTITY_CACHE.clear()
    _TEAM_IDENTITY_CACHE[cache_key] = result
    return result


def _resolve_member_token(who):
    """Resolve display name, alias, mention ID, workspace-prefixed name, or project key to (canonical_key, storage_key)."""
    s = str(who or "").strip()
    if not s:
        return None, ""
    token_map, member_storage = _team_identity_index()
    if not token_map:
        return None, ""
    candidates = [s]
    m = _MENTION_ID_RE.fullmatch(s)
    if m:
        candidates.append(m.group(1))
    stripped = _strip_ws_prefix(s)
    if stripped and stripped not in candidates:
        candidates.append(stripped)
        m2 = _MENTION_ID_RE.fullmatch(stripped)
        if m2:
            candidates.append(m2.group(1))
    for cand in list(candidates):
        if ":" in cand:
            suffix = cand.split(":", 1)[1].strip()
            if suffix and suffix not in candidates:
                candidates.append(suffix)
    for cand in candidates:
        canon = token_map.get(cand.lower())
        if canon is not None:
            return canon, member_storage.get(canon, "")
    return None, ""


def canonical_actor(who):
    """Normalize an actor string to its canonical project key when configured, else strip workspace prefix."""
    s = str(who or "").strip()
    if not s:
        return ""
    _, storage = _resolve_member_token(s)
    if storage:
        return storage
    stripped = _strip_ws_prefix(s)
    return stripped or s


def actor_matches(actor, viewer):
    """Return True if actor and viewer refer to the same member (direct, stripped prefix, or team identity map)."""
    a = str(actor or "").strip()
    v = str(viewer or "").strip()
    if not a or not v:
        return False
    if a.lower() == v.lower():
        return True
    sa = _strip_ws_prefix(a)
    sv = _strip_ws_prefix(v)
    if sa and sv and sa.lower() == sv.lower():
        return True
    ca, _ = _resolve_member_token(a)
    cv, _ = _resolve_member_token(v)
    return bool(ca is not None and cv is not None and ca == cv)


def _is_swap_status(status):
    s = str(status or "").strip()
    return s.startswith("待核增量(") or s in ("审改分歧待拍板", "审改互换达上限待拍板", "已拍板待复核")


def _has_swap_guard(item):
    if not isinstance(item, dict):
        return False
    state = item.get("swap_state")
    if state in ("escalated", "resolved"):
        return True
    return bool(state in _SWAP_GUARD_STATES and str(item.get("fix_author") or "").strip())


def _registered_verifier(row):
    """Verifier of a card with a swap record, or "" when there is none or it is the fix author."""
    if row.get("swap_state") not in _SWAP_GUARD_STATES:
        return ""
    verifier = str(row.get("reviewer") or "").strip()
    return "" if actor_matches(verifier, row.get("fix_author")) else verifier


def _clear_reviewer(row):
    """Forget who accepts the last handback; a registered swap verifier stays with the swap record."""
    if not _registered_verifier(row):
        row.pop("reviewer", None)


def _handback_reviewer(row, fallback=""):
    """Who accepts this handback: the registered swap verifier, else the dispatcher unless it wrote the fix."""
    verifier = _registered_verifier(row)
    if verifier:
        return verifier
    dispatcher = row.get("dispatcher") or fallback
    author = row.get("original_author")
    if (row.get("swap_state") in _SWAP_GUARD_STATES and actor_matches(dispatcher, row.get("fix_author"))
            and author and not actor_matches(author, row.get("fix_author"))):
        return author
    return dispatcher


def _linked_ref_id(row):
    """Return the referenced linked card ID (swap_target preferred over review_target), excluding self."""
    if not isinstance(row, dict):
        return None
    self_id = row.get("id")
    for field in ("swap_target", "review_target"):
        ref_id = _parse_board_ref(row.get(field))
        if ref_id is not None and ref_id != self_id:
            return ref_id
    return None


def _swap_commits(row):
    commits = [str(c).strip() for c in (row.get("fix_commits") or []) if str(c).strip()]
    latest = str(row.get("fix_commit") or "").strip()
    if latest and latest not in commits:
        commits.append(latest)
    return commits


def _latest_iso_ts(row, *fields):
    best = None
    for field in fields:
        parsed = _iso_ts(row.get(field))
        if parsed is None:
            continue
        if best is None or (parsed[1] == best[1] and parsed[0] > best[0]):
            best = parsed
    return best


def _collect_review_fix_chain(item, active_rows=None, done_rows=None):
    """Collect the full acyclic chain of (row, is_active) starting from item along swap_target/review_target."""
    if not isinstance(item, dict):
        return []
    if _linked_ref_id(item) is None:
        return [(item, True)]

    active = active_rows if active_rows is not None else _read()
    done = None
    item_id = item.get("id")
    if item_id is not None and any(isinstance(r, dict) and r.get("id") == item_id for r in active):
        item_active = True
    elif item.get("done_at") or item.get("review_accepted_at"):
        item_active = False
    else:
        item_active = True

    chain = [(item, item_active)]
    seen = set()
    if item_id is not None:
        seen.add(item_id)

    cur = item
    while True:
        ref_id = _linked_ref_id(cur)
        if ref_id is None or ref_id in seen:
            break
        seen.add(ref_id)
        hit = next((r for r in active if isinstance(r, dict) and r.get("id") == ref_id), None)
        if hit is not None:
            chain.append((hit, True))
            cur = hit
            continue
        if done is None:
            done = done_rows if done_rows is not None else _read("board-done.jsonl")
        hit = next(
            (r for r in reversed(done) if isinstance(r, dict) and r.get("id") == ref_id and not r.get("auto_pruned")),
            None,
        )
        if hit is None:
            break
        chain.append((hit, False))
        cur = hit
    return chain


def _archived_target_supersedes(cur, target):
    """Return True iff archived target's swap state supersedes cur (stale mirror), False if cur has a newer local fix."""
    cur_swap_ts = _latest_iso_ts(cur, "swap_updated_at", "swap_resolved_at")
    target_bound_ts = _latest_iso_ts(target, "review_accepted_at", "swap_updated_at", "swap_resolved_at", "returned_at")
    if cur_swap_ts and target_bound_ts and cur_swap_ts[1] == target_bound_ts[1] and cur_swap_ts[0] > target_bound_ts[0]:
        return False

    cur_commit = str(cur.get("fix_commit") or "").strip()
    target_commits = _swap_commits(target)
    cur_in_target = bool(cur_commit and cur_commit in target_commits)
    if cur_commit and not cur_in_target:
        cur_own_commits = [str(c).strip() for c in (cur.get("fix_commits") or []) if str(c).strip()]
        cur_ret_ts = _latest_iso_ts(cur, "returned_at")
        has_newer_return = bool(
            cur_ret_ts and target_bound_ts and cur_ret_ts[1] == target_bound_ts[1] and cur_ret_ts[0] > target_bound_ts[0]
        )
        if (cur_commit in cur_own_commits) or has_newer_return:
            return False

    t_rank = (int(target.get("swap_count") or 0), len(target_commits))
    c_rank = (int(cur.get("swap_count") or 0), len(_swap_commits(cur)))
    if t_rank > c_rank:
        return True
    if (
        t_rank == c_rank
        and cur.get("swap_state") == "awaiting_author_verify"
        and target.get("swap_state") in ("escalated", "resolved")
    ):
        return True
    target_latest = str(target.get("fix_commit") or "").strip()
    if cur_in_target and target_latest and cur_commit != target_latest:
        return True
    return False


def resolve_review_fix_item(item, active_rows=None, done_rows=None):
    """Resolve the single authoritative swap-guard item across linked review_target / swap_target cards."""
    chain = _collect_review_fix_chain(item, active_rows=active_rows, done_rows=done_rows)
    return _review_fix_authority(chain)


def _review_fix_authority(chain):
    if not chain:
        return {}
    guarded = [(idx, row, is_active) for idx, (row, is_active) in enumerate(chain) if _has_swap_guard(row)]
    if not guarded:
        return chain[0][0]
    if len(guarded) == 1:
        return guarded[0][1]

    active_guarded = [(idx, row) for idx, row, is_active in guarded if is_active]
    if active_guarded:
        best_idx, best_row = active_guarded[-1]
    else:
        best_idx, best_row, _ = guarded[0]

    for idx, row, is_active in guarded:
        if idx <= best_idx or is_active:
            continue
        if _archived_target_supersedes(best_row, row):
            best_idx, best_row = idx, row
    return best_row


def is_self_review_fix(item, viewer, active_rows=None, done_rows=None):
    """Return True iff the authoritative card (resolving swap_target/review_target) blocks viewer as fix_author."""
    auth = resolve_review_fix_item(item, active_rows=active_rows, done_rows=done_rows)
    if not _has_swap_guard(auth):
        return False
    return actor_matches(auth.get("fix_author"), viewer)


def _pending_stage_swap_sync_for(chain):
    """Compare each queued update to its own board row, including unguarded hops."""
    follow_path = _path("goal-follow.json")
    try:
        if not os.path.exists(follow_path):
            return None
        with open(follow_path, "r", encoding="utf-8") as f:
            book = json.load(f)
    except Exception:
        return None
    if not isinstance(book, dict):
        return None
    for ref_row, _ in chain:
        key = str(ref_row.get("id"))
        rec = book.get(key)
        if not isinstance(rec, dict):
            continue
        pending = rec.get("PendingSwapSync")
        if not isinstance(pending, dict) or not pending.get("swap_state"):
            continue
        already_applied = (
            ref_row.get("swap_state") == pending.get("swap_state")
            and int(ref_row.get("swap_count") or 0) == int(pending.get("swap_count") or 0)
            and str(ref_row.get("fix_author") or "") == str(pending.get("fix_author") or "")
            and (not pending.get("fix_commit") or str(ref_row.get("fix_commit") or "") == str(pending.get("fix_commit") or ""))
        )
        if not already_applied:
            return (key, pending)
    return None


def _commit_matches(a, b):
    ca = str(a or "").strip().lower()
    cb = str(b or "").strip().lower()
    if not ca or not cb:
        return False
    if ca == cb:
        return True
    short, full = (ca, cb) if len(ca) <= len(cb) else (cb, ca)
    return len(short) >= 7 and all(ch in "0123456789abcdef" for ch in short) and full.startswith(short)


def _check_review_fix_pass_allowed(item, viewer=None, active_rows=None, done_rows=None, fix_commit=None):
    """Reject approval while sync is pending or escalated, or on self-approval, unauthorized actors, or mismatched fix_commit."""
    who = (viewer if viewer is not None else os.environ.get("CC_PROJECT", "")).strip()
    chain = _collect_review_fix_chain(item, active_rows, done_rows)
    if len(chain) > 1:
        _check_linked_write_scope((row for row, _ in chain), item, tool="board")
    auth = _review_fix_authority(chain)
    pending_sync = _pending_stage_swap_sync_for(chain)
    if pending_sync is not None:
        card_id, pending = pending_sync
        raise ValueError(
            f"不能放行：#{card_id} 有待同步写板的审改状态（{pending.get('swap_state')}），请等待写板一致后再放行"
        )
    if isinstance(auth, dict) and auth.get("swap_state") == "escalated":
        target_id = auth.get("id") or (item.get("id") if isinstance(item, dict) else "")
        note = str(auth.get("swap_note") or "").strip()
        note_part = f"（{note}）" if note else ""
        fix_author = str(auth.get("fix_author") or "").strip()
        if fix_author and actor_matches(fix_author, who):
            raise ValueError(
                f"不能在升级待拍板态（escalated）自审放行：#{target_id} 尚未拍板解除{note_part}，"
                f"且 {fix_author} 是本次复审修复提交的作者，请先由非修复提交作者执行 board review-resolve {target_id} --note \"<拍板结论>\" 后再核验放行"
            )
        raise ValueError(
            f"不能在升级待拍板态（escalated）放行：#{target_id} 尚未拍板解除{note_part}，"
            f"请先由非修复提交作者执行 board review-resolve {target_id} --note \"<拍板结论>\" 后再核验放行"
        )
    if not _has_swap_guard(auth):
        return
    fix_author = str(auth.get("fix_author") or "").strip()
    if actor_matches(fix_author, who):
        verifier = next((v for v in (auth.get("reviewer"), auth.get("original_author"))
                         if v and not actor_matches(v, fix_author)), "主角色")
        commit = auth.get("fix_commit") or ""
        commit_part = f"（{commit}）" if commit else ""
        raise ValueError(
            f"不能自审放行：{fix_author} 是本次复审修复提交{commit_part}的作者，"
            f"不得自审通过自己的修复提交，请由 {verifier}（或非修复提交作者）核对增量 diff 后放行"
        )
    swap_state = str(auth.get("swap_state") or "").strip()
    if swap_state == "awaiting_author_verify":
        registered = str(auth.get("reviewer") or "").strip()
        if not registered:
            raise ValueError(
                f"不能放行：#{auth.get('id', '?')} 处于 awaiting_author_verify 但缺少登记核验人（reviewer），禁止代放"
            )
        if actor_matches(registered, fix_author):
            raise ValueError(
                f"不能放行：登记核验人 {registered} 与修复作者 {fix_author} 冲突，禁止放行"
            )
        if not who or not actor_matches(registered, who):
            who_part = f"（当前操作者：{who}）" if who else "（缺少操作者身份）"
            raise ValueError(
                f"不能代放：当前处于 awaiting_author_verify，仅登记核验人 {registered} 可核验并放行增量{who_part}"
            )
    req_commit = str(fix_commit or "").strip()
    if req_commit:
        expected = str(auth.get("fix_commit") or "").strip()
        if not expected or not _commit_matches(req_commit, expected):
            raise ValueError(
                f"不能放行：核验提交号 {req_commit} 与登记修复提交 {expected or '（无）'} 不符"
            )


def _resolve_review_fix_chain_state(hit, active_rows, done_rows):
    """Resolve full acyclic chain, authoritative guard row, and deepest active target row."""
    chain = _collect_review_fix_chain(hit, active_rows=active_rows, done_rows=done_rows)
    auth_guard = _review_fix_authority(chain)
    active_chain = [row for row, is_active in chain if is_active]
    active_target = active_chain[-1] if active_chain else hit
    return chain, auth_guard, active_target


def _linked_mirror_rows(cur, done_rows, target_id, chain_active_ids, *, include_predicate):
    """Collect active mirror rows (excluding target_id) that traverse target_id and match include_predicate or are in chain_active_ids."""
    mirrors = []
    seen = {target_id}
    for row in cur:
        rid = row.get("id")
        if rid in seen:
            continue
        if rid in chain_active_ids:
            mirrors.append(row)
            seen.add(rid)
            continue
        if not include_predicate(row):
            continue
        r_chain = _collect_review_fix_chain(row, active_rows=cur, done_rows=done_rows)
        if any(cr.get("id") == target_id for cr, _ in r_chain[1:]):
            mirrors.append(row)
            seen.add(rid)
    return mirrors


def _check_linked_write_scope(rows, hit, *, tool="board"):
    """Validate caller's trusted isolation and board scope against every row a linked transaction will read or modify."""
    iso = datadir.isolator()
    who = _viewer()
    hit_owner = owner_chat(hit) if isinstance(hit, dict) else ""
    seen = set()
    for row in rows:
        if not isinstance(row, dict):
            continue
        rid = row.get("id")
        if rid in seen:
            continue
        seen.add(rid)
        if not _visible_viewer(row, bot=who, iso=iso):
            raise ValueError(f"{tool}: #{rid} 无权查看或操作；本次关联更新已拒绝，未做任何修改")
        row_owner = owner_chat(row)
        if hit_owner and row_owner and row_owner != hit_owner and not visible_here(row, bot=who, iso=iso):
            raise ValueError(f"{tool}: #{rid} 属于 {_channel_name(row_owner)}，超出当前关联写范围；未做任何修改")


def rollback_review_fix(mutation_set):
    """Atomically undo only this review_fix transaction's changes under board lock without overwriting concurrent updates."""
    if not mutation_set:
        return False
    with _locked():
        cur = _read_locked()
        by_id = {row["id"]: row for row in cur}
        # A rebind, recorded handback or superseding decision invalidates the entire snapshot.
        version = {"bound", "goal_version", "halted", "ws", "guard", "returned_at", "relay_returns",
                   "swap_updated_at", "swap_state", "swap_count", "fix_author", "fix_commit"}
        missing = object()
        for entry in mutation_set:
            row = by_id.get(entry["id"])
            if row is None:
                return False
            before, after = entry["before"], entry["after"]
            changed = {k for k in before.keys() | after.keys() if before.get(k, missing) != after.get(k, missing)}
            if any(row.get(k, missing) != after.get(k, missing) for k in version | changed):
                return False
            for key in changed:
                if key in before:
                    row[key] = before[key]
                else:
                    row.pop(key, None)
        _write(cur)
        return True


def review_resolve(nid, note, by=None, reset_count=False):
    """Explicitly record a non-fix-author decision to clear escalated swap state without removing fix_author guard."""
    note_clean = str(note or "").strip()
    if not note_clean:
        raise ValueError("review-resolve: 必须提供明确的拍板结论（--note）")
    raw_by = by if by is not None else os.environ.get("CC_PROJECT", "")
    by_clean = canonical_actor(raw_by)
    if not by_clean:
        raise ValueError("review-resolve: 缺少拍板人身份（--by 或 CC_PROJECT）")

    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return None
        done_rows = _read_locked("board-done.jsonl")
        chain, auth_guard, active_target = _resolve_review_fix_chain_state(hit, cur, done_rows)

        if not (isinstance(auth_guard, dict) and auth_guard.get("swap_state") == "escalated"):
            ref_id = auth_guard.get("id") if isinstance(auth_guard, dict) else active_target["id"]
            cur_state = auth_guard.get("swap_state") if isinstance(auth_guard, dict) else active_target.get("swap_state")
            raise ValueError(f"review-resolve: #{ref_id} 当前不是 escalated 状态（当前：{cur_state or '无'}）")

        active_by_id = {r["id"]: r for r in cur}
        seed_from_archived = None
        if auth_guard.get("id") in active_by_id:
            target_hit = active_by_id[auth_guard["id"]]
        else:
            target_hit = active_target
            seed_from_archived = auth_guard

        target_id = target_hit["id"]
        chain_active_ids = {r["id"] for r, is_act in chain if is_act and r["id"] != target_id}
        mirrors = _linked_mirror_rows(
            cur,
            done_rows,
            target_id,
            chain_active_ids,
            include_predicate=lambda r: r.get("swap_state") == "escalated" or r.get("swap_target") == target_id,
        )
        scope_rows = [row for row, _ in chain] + mirrors
        _check_linked_write_scope(scope_rows, hit, tool="board review-resolve")

        fix_author = str((seed_from_archived or target_hit).get("fix_author") or "").strip()
        if fix_author and actor_matches(fix_author, by_clean):
            raise ValueError(
                f"不能自审解除升级：{fix_author} 是最近复审修复提交的作者，不得自行解除 escalated 状态，请由主角色或非修复提交作者拍板"
            )

        if seed_from_archived is not None:
            for k in ("original_author", "fix_author", "fix_commit", "swap_count", "swap_limit", "swap_note"):
                if seed_from_archived.get(k) is not None:
                    target_hit[k] = seed_from_archived[k]
                else:
                    target_hit.pop(k, None)
            if seed_from_archived.get("fix_commits"):
                target_hit["fix_commits"] = list(seed_from_archived["fix_commits"])
            else:
                target_hit.pop("fix_commits", None)
            target_hit["swap_target"] = seed_from_archived["id"]

        resolved_at = _bound_now()
        target_hit["swap_state"] = "resolved"
        target_hit["swap_resolution"] = note_clean
        target_hit["swap_resolved_by"] = by_clean
        target_hit["swap_resolved_at"] = resolved_at
        target_hit["swap_updated_at"] = resolved_at
        target_hit["status"] = "已拍板待复核"
        target_hit["at"] = _now()
        if reset_count:
            target_hit["swap_count"] = 0

        for row in mirrors:
            for k in ("original_author", "fix_author", "fix_commit", "swap_count", "swap_limit"):
                if target_hit.get(k) is not None:
                    row[k] = target_hit[k]
            if target_hit.get("fix_commits"):
                row["fix_commits"] = list(target_hit["fix_commits"])
            row["swap_target"] = target_id
            row["swap_state"] = "resolved"
            row["swap_resolution"] = note_clean
            row["swap_resolved_by"] = by_clean
            row["swap_resolved_at"] = resolved_at
            row["swap_updated_at"] = resolved_at
            row["status"] = "已拍板待复核"
            row["at"] = _now()

        _write(cur)
        event(target_id, "review_swap_resolved", target_hit, f"{by_clean}: {note_clean}")
        return {"outcome": "resolved", "target_id": target_id, "by": by_clean, "item": copy.deepcopy(target_hit)}


def review_fix(nid, by, commit=None, original_author=None, note=None, drift=False, limit=None, *, mark_returned=True):
    """Record a reviewer's appended fix commit (or drift escalation) and swap verification roles."""
    by_clean = canonical_actor(by)
    if not by_clean:
        raise ValueError("review-fix: --by 复审人不能为空")
    if limit is not None:
        try:
            parsed_limit = int(limit)
        except (TypeError, ValueError) as exc:
            raise ValueError(f"review-fix: --limit 必须是正整数（收到 {limit!r}）") from exc
        if parsed_limit < 1:
            raise ValueError(f"review-fix: 互换上限必须 >= 1（收到 {parsed_limit}）")
    else:
        parsed_limit = None

    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return None
        done_rows = _read_locked("board-done.jsonl")
        chain, auth_guard, active_target = _resolve_review_fix_chain_state(hit, cur, done_rows)

        auth_hit = active_target
        target_id = auth_hit["id"]
        mirror_hit = hit if hit["id"] != target_id else None
        tail_ref = _linked_ref_id(auth_hit)
        archived_tail = next((r for r, is_act in reversed(chain) if not is_act), None)
        set_swap_target = None

        if tail_ref is not None and archived_tail is not None:
            set_swap_target = archived_tail["id"]
            orig_raw = (
                original_author
                or auth_hit.get("original_author")
                or archived_tail.get("original_author")
                or archived_tail.get("executor")
                or _clean_author_who(archived_tail.get("who"))
                or archived_tail.get("dispatcher")
                or ""
            )
        elif tail_ref is not None:
            if original_author or auth_hit.get("original_author"):
                set_swap_target = tail_ref
                orig_raw = original_author or auth_hit.get("original_author") or ""
            else:
                raise ValueError(
                    f"review-fix: 复审卡 #{auth_hit['id']} 指向的被审目标 #{tail_ref} 不存在，"
                    f"无法确定原实现作者（请确认目标卡或显式提供 --original-author）"
                )
        elif auth_hit.get("task_kind") == "review":
            if not (original_author or auth_hit.get("original_author")):
                raise ValueError(
                    f"review-fix: 独立复审卡 #{auth_hit['id']} 缺少 review_target 且未提供 --original-author，"
                    f"不能将复审执行人当作原实现作者"
                )
            orig_raw = original_author or auth_hit.get("original_author") or ""
        else:
            orig_raw = (
                original_author
                or auth_hit.get("original_author")
                or auth_hit.get("executor")
                or _clean_author_who(auth_hit.get("who"))
                or auth_hit.get("dispatcher")
                or ""
            )

        chain_active_ids = {r["id"] for r, is_act in chain if is_act and r["id"] != target_id}
        mirrors = _linked_mirror_rows(
            cur,
            done_rows,
            target_id,
            chain_active_ids,
            include_predicate=lambda r: bool(r.get("swap_state") or r.get("fix_author") or r.get("swap_target") == target_id),
        )
        scope_rows = [row for row, _ in chain] + mirrors
        _check_linked_write_scope(scope_rows, hit, tool="board review-fix")

        if isinstance(auth_guard, dict) and auth_guard.get("swap_state") == "escalated":
            esc_id = auth_guard.get("id") or target_id
            raise ValueError(
                f"review-fix: #{esc_id} 当前处于升级待拍板态（escalated），"
                f"未经明确拍板解除（board review-resolve {esc_id} --note \"<拍板结论>\"）"
                f"不得继续登记复审修复或恢复互换"
            )

        # If auth_hit has no swap record yet but an active intermediate card in chain carried a legacy guard, inherit it.
        inherited_guard = None
        if (
            not _has_swap_guard(auth_hit)
            and isinstance(auth_guard, dict)
            and _has_swap_guard(auth_guard)
            and auth_guard.get("id") != target_id
            and any(r.get("id") == auth_guard.get("id") and is_act for r, is_act in chain)
        ):
            inherited_guard = auth_guard

        orig = canonical_actor(orig_raw or (inherited_guard.get("original_author") if inherited_guard else ""))

        # Validate non-drift inputs before mutating any row.
        commit_clean = ""
        prev_fix = str(auth_hit.get("fix_author") or (inherited_guard.get("fix_author") if inherited_guard else "") or "").strip()
        base_commits = list(auth_hit.get("fix_commits") or (inherited_guard.get("fix_commits") if inherited_guard else []) or [])
        base_count = int(auth_hit.get("swap_count") if auth_hit.get("swap_count") is not None else ((inherited_guard.get("swap_count") if inherited_guard else 0) or 0))
        base_limit = auth_hit.get("swap_limit") or (inherited_guard.get("swap_limit") if inherited_guard else None)

        if not drift:
            commit_clean = str(commit or "").strip()
            if not commit_clean or commit_clean.lower() == "--amend" or "--amend" in commit_clean.split():
                raise ValueError("review-fix: 必须提供追加的新提交 SHA/ref（--commit），不得为空或使用 --amend 改写历史")
            if not prev_fix and orig and actor_matches(orig, by_clean):
                raise ValueError("原作者不能作为首轮复审人登记顺手修")
            if prev_fix and actor_matches(prev_fix, by_clean):
                raise ValueError("同一修复提交作者不能连续自审互换")

            cap = parsed_limit if parsed_limit is not None else int(base_limit or REVIEW_SWAP_LIMIT)
            if cap < 1:
                raise ValueError(f"review-fix: 互换上限必须 >= 1（收到 {cap}）")
            next_count = base_count + 1
            if next_count <= cap:
                if prev_fix and not actor_matches(prev_fix, by_clean):
                    next_verifier = canonical_actor(prev_fix)
                else:
                    next_verifier = orig
                if not next_verifier or actor_matches(next_verifier, by_clean):
                    fallback = canonical_actor(auth_hit.get("dispatcher") or "")
                    if fallback and not actor_matches(fallback, by_clean):
                        next_verifier = fallback
                    else:
                        raise ValueError("review-fix: 无法确定非修复提交作者的核验人")
        else:
            cap = None
            next_count = None
            next_verifier = None

        mutated_rows = [auth_hit]
        seen_mut = {target_id}
        for row in mirrors:
            if row["id"] not in seen_mut:
                mutated_rows.append(row)
                seen_mut.add(row["id"])
        before_snaps = {r["id"]: copy.deepcopy(r) for r in mutated_rows}

        def _can_mark_returned(row):
            if row.get("ws") or row.get("guard"):
                return False
            if not mark_returned and row["id"] == nid:
                return False
            return True

        def _copy_swap_fields(dst, *, is_entry_mirror=False):
            dst["original_author"] = auth_hit.get("original_author") or orig
            if auth_hit.get("fix_author"):
                dst["fix_author"] = auth_hit["fix_author"]
            if auth_hit.get("fix_commit"):
                dst["fix_commit"] = auth_hit["fix_commit"]
            if auth_hit.get("fix_commits"):
                dst["fix_commits"] = list(auth_hit["fix_commits"])
            if auth_hit.get("swap_count") is not None:
                dst["swap_count"] = auth_hit["swap_count"]
            if auth_hit.get("swap_limit") is not None:
                dst["swap_limit"] = auth_hit["swap_limit"]
            dst["swap_state"] = auth_hit["swap_state"]
            dst["swap_note"] = auth_hit.get("swap_note", "")
            if auth_hit.get("swap_updated_at"):
                dst["swap_updated_at"] = auth_hit["swap_updated_at"]
            dst["swap_target"] = target_id
            dst["reviewer"] = auth_hit.get("reviewer") or orig
            if is_entry_mirror:
                if _can_mark_returned(dst) and not dst.get("returned_at"):
                    dst["returned_at"] = _bound_now()
                dst["status"] = auth_hit["status"]
            dst["at"] = _now()

        def _sync_mirrors():
            if mirror_hit is not None:
                auth_hit["review_card"] = nid
            for row in mirrors:
                _copy_swap_fields(row, is_entry_mirror=(row is mirror_hit or row["id"] in chain_active_ids))

        def _make_rollback():
            return [{"id": r["id"], "before": before_snaps[r["id"]], "after": copy.deepcopy(r)} for r in mutated_rows]

        if set_swap_target is not None:
            auth_hit["swap_target"] = set_swap_target

        if drift:
            if orig and not auth_hit.get("original_author"):
                auth_hit["original_author"] = orig
            if prev_fix and not auth_hit.get("fix_author"):
                auth_hit["fix_author"] = prev_fix
            if base_commits and not auth_hit.get("fix_commits"):
                auth_hit["fix_commits"] = list(base_commits)
                auth_hit.setdefault("fix_commit", base_commits[-1])
            now_iso = _bound_now()
            auth_hit["swap_state"] = "escalated"
            auth_hit["swap_note"] = str(note or "").strip() or "需求分歧"
            auth_hit["swap_updated_at"] = now_iso
            auth_hit["status"] = "审改分歧待拍板"
            auth_hit["at"] = _now()
            if _can_mark_returned(auth_hit) and not auth_hit.get("returned_at"):
                auth_hit["returned_at"] = now_iso
            auth_hit["reviewer"] = canonical_actor(auth_hit.get("dispatcher") or orig)
            _sync_mirrors()
            _write(cur)
            event(target_id, "review_swap_escalated", auth_hit, auth_hit["swap_note"])
            res = {
                "outcome": "escalated",
                "reason": "drift",
                "target_id": target_id,
                "review_id": nid,
                "item": copy.deepcopy(auth_hit),
                "rollback": _make_rollback(),
            }
            if mirror_hit is not None:
                res["review_item"] = copy.deepcopy(mirror_hit)
            return res

        if next_count > cap:
            if orig and not auth_hit.get("original_author"):
                auth_hit["original_author"] = orig
            note_clean = str(note or "").strip()
            now_iso = _bound_now()
            auth_hit["fix_author"] = by_clean
            auth_hit["fix_commit"] = commit_clean
            commits = list(base_commits)
            if commit_clean not in commits:
                commits.append(commit_clean)
            auth_hit["fix_commits"] = commits
            auth_hit["swap_count"] = cap
            auth_hit["swap_state"] = "escalated"
            auth_hit["swap_limit"] = cap
            auth_hit["swap_note"] = f"身份互换已达上限（{cap} 次）" + (f"：{note_clean}" if note_clean else "")
            auth_hit["swap_updated_at"] = now_iso
            auth_hit["status"] = "审改互换达上限待拍板"
            auth_hit["at"] = _now()
            if _can_mark_returned(auth_hit) and not auth_hit.get("returned_at"):
                auth_hit["returned_at"] = now_iso
            esc_reviewer = next(
                (
                    canonical_actor(c)
                    for c in (auth_hit.get("dispatcher"), prev_fix, orig)
                    if c and not actor_matches(c, by_clean)
                ),
                canonical_actor(auth_hit.get("dispatcher") or orig),
            )
            auth_hit["reviewer"] = esc_reviewer
            _sync_mirrors()
            _write(cur)
            event(target_id, "review_swap_escalated", auth_hit, auth_hit["swap_note"])
            res = {
                "outcome": "escalated",
                "reason": "limit",
                "target_id": target_id,
                "review_id": nid,
                "item": copy.deepcopy(auth_hit),
                "rollback": _make_rollback(),
            }
            if mirror_hit is not None:
                res["review_item"] = copy.deepcopy(mirror_hit)
            return res

        auth_hit["original_author"] = orig
        auth_hit["fix_author"] = by_clean
        auth_hit["fix_commit"] = commit_clean
        commits = list(base_commits)
        commits.append(commit_clean)
        auth_hit["fix_commits"] = commits
        auth_hit["swap_count"] = next_count
        auth_hit["swap_limit"] = cap
        now_iso = _bound_now()
        auth_hit["swap_state"] = "awaiting_author_verify"
        auth_hit["swap_note"] = str(note or "").strip()
        auth_hit["swap_updated_at"] = now_iso
        auth_hit["reviewer"] = next_verifier
        if _can_mark_returned(auth_hit):
            auth_hit["returned_at"] = now_iso
        auth_hit["status"] = f"待核增量({commit_clean[:7]})"
        auth_hit["at"] = _now()
        for k in ("review_rejected", "paused", "pause_why", "halted"):
            auth_hit.pop(k, None)
        _sync_mirrors()
        _write(cur)
        event(target_id, "review_fix_swap", auth_hit, f"{by_clean}->{next_verifier} {commit_clean}")
        res = {
            "outcome": "swapped",
            "verifier": next_verifier,
            "swap_count": next_count,
            "target_id": target_id,
            "review_id": nid,
            "item": copy.deepcopy(auth_hit),
            "rollback": _make_rollback(),
        }
        if mirror_hit is not None:
            res["review_item"] = copy.deepcopy(mirror_hit)
        return res
REROUTE_WHY = "验收退回，换路重开"
HANDED_KEEP = 4000  # 记下这次被打回的交回正文（前 4000 字），下次打回时比有没有实质改动
# 两轮交回算「没有实质改动」的门槛：去标点后 difflib 相似度 ≥ 0.9。原样再交一遍、只改几个字是 0.95 以上；
# 真改了做法、补了新证据的交回，正文段落换掉一大半，在 0.6 以下。
SAME_HANDED = 0.9


def _handed_text(it):
    """这次被打回的交回正文：交回草稿（<交接>.report.md）去标点；没有返回空。"""
    try:
        return _reason_norm(Path(it.get("where") or "").with_suffix(".report.md").read_text(encoding="utf-8"))
    except (OSError, ValueError):  # 没有交接路径（where 空）时 with_suffix 报 ValueError
        return ""


def no_real_change(prev, cur):
    """两轮交回没有实质改动：两份都在且几乎一样（见 SAME_HANDED）。读不到草稿的不算，照常换路。"""
    if not prev or not cur:
        return False
    return difflib.SequenceMatcher(None, prev[:HANDED_KEEP], cur[:HANDED_KEEP], autojunk=False).ratio() >= SAME_HANDED
SAME_QUOTE_MIN = 4  # 引号里去标点后至少几个字才算引了同一句：一两个字（「视频」）到处都有，不算
# 两次理由算「高度相近」的门槛：去标点后的字符 bigram Jaccard ≥ 0.6。
# 为什么是 0.6：中文没有分词，字符 bigram 是最便宜的近似。主要靠「引了同一句」认同一理由（打回一般引用户原话）；这个门槛只兜「几乎原样再打一次」：只换几个字、加一句客气话的两句在 0.75 上下，
# 换了一条真不同的理由在 0.3 以下（#2167 两次打回措辞不同，算出 0.26，测试里的两条不同理由 0.03），0.6 两边都留了余量。
SAME_JACCARD = 0.6


def _reason_norm(s):
    return re.sub(r"[\W_]+", "", s or "")


_QUOTE = r"「([^」]*)」|“([^”]*)”|『([^』]*)』"
# 标明是依据的引句：紧跟在「原话」「验收标准」后面的那一句（「用户 12-01 14:29 原话「…」」「验收标准「…」」）。
_CITED = re.compile(r"(?:原话|验收标准)[：:\s]*(?:" + _QUOTE + ")")


def _reason_quotes(s, pat=_QUOTE):
    qs = re.findall(pat, s or "")
    return {n for g in qs for n in [_reason_norm("".join(g))] if len(n) >= SAME_QUOTE_MIN}


def same_reason(a, b):
    """两次打回是不是同一个理由：引了同一句依据（去标点后相同且至少 SAME_QUOTE_MIN 字，且至少一次标明是
    「原话」或「验收标准」），或去标点后字符 bigram 的 Jaccard ≥ SAME_JACCARD。
    只认标明的依据：打回里还会给界面上的名字、搜索词打引号（#2221 两次都写了「你的回答」「h3 生成视频」），
    那是在说问题出在哪，不是理由；两次依据是「我们不需要很重什么注册…」和「回答输入框可以保留」，方向相反，
    却被当成同一理由转给用户（用户 12-01「为什么同一理由这不是不一样吗」）。"""
    if (_reason_quotes(a) & _reason_quotes(b)) & (_reason_quotes(a, _CITED) | _reason_quotes(b, _CITED)):
        return True
    na, nb = _reason_norm(a), _reason_norm(b)
    ga = {na[i:i + 2] for i in range(len(na) - 1)}
    gb = {nb[i:i + 2] for i in range(len(nb) - 1)}
    if not ga or not gb:
        return na == nb and bool(na)
    return len(ga & gb) / len(ga | gb) >= SAME_JACCARD


def unbind(nid, previous, why):
    """叫醒失败、没交出去（#1492 常识：失败了之前记的状态要退）：把 start() 前的绑定原样放回，状态写明没交出去。
    previous：start() 开头读到的那条记录。"""
    keys = ("ws", "sk", "who", "returned_at", "review_rejected", "ws_was", "bound", "chat")
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return False
        for k in keys:
            if k in previous:
                hit[k] = previous[k]
            else:
                hit.pop(k, None)
        hit["status"], hit["at"] = why, _now()
        _write(cur)
        event(nid, "unbound", hit, why)
    return True


def _retire_prior_wait(item):
    if (item.get('wait_until') and not item.get('paused') and not item.get('wait_kind')
            and not item.get('user_paused') and not item.get('halted')
            and _ts_before(item.get('paused_at'), item.get('bound'))):
        item.pop('wait_until')


def rebind(nid, ws, chat=None, step=None):
    """reoccupy 收回后，条目重新绑上工作区（之后 pause / 改走会再放回）。
    复审互换记录（original_author、fix_*、swap_*、review_card）跟着条目的提交走，换绑和换执行人都不清：
    升级态只由 review_resolve 解除，次数只由它的 reset_count 归零；要从零开始就另开新条目。
    chat：交活的聊天频道，同 add(ws=…, chat=…)；th give 先上板拿编号再 claim（#699）时由这里补上，pause 按它放工作区。"""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if step:
            snapshot, version = step
            if hit != snapshot or not _step_ready(cur, _read_locked('board-done.jsonl'), hit, version):
                sys.exit('步骤或所属目标已变化，放回工位')
            hit.pop('step_pending')
            hit.pop('step_digest', None)
            hit.pop('step_answer', None)
        elif hit and hit.get('step_pending'):
            sys.exit('排队步骤须核对前置验收后自动认领')
        if hit is not None:
            if hit.get('bound'):
                _invalidate_whole(cur, nid)
            ws = _norm_chat(ws)
            hit["ws"] = hit["sk"] = ws
            if chat and ":" in chat and not hit.get("chat"):  # 归属只补不改；改归属走 board move（#2010）
                hit["chat"] = _norm_chat(chat)
            elif chat and ":" in chat and _norm_chat(chat) != owner_chat(hit):
                print(f"board: #{nid} 归 {owner_chat(hit)}，这次交活从 {_norm_chat(chat)} 来，归属没改（要改用 board move）", file=sys.stderr)
            hit.pop("ch", None)  # 同 add：频道记工作区的，不记交活的聊天频道
            hit.pop("returned_at", None)
            _clear_reviewer(hit)
            hit.pop("review_rejected", None)
            hit.pop("pr_merge", None)  # Previous generation's merge is not this handback.
            # A new generation is not waiting on the old merge's deployment (#985 review 2.1).
            hit.pop("await_deploy", None)
            hit.pop("deployed", None)
            hit.pop("superseded_by", None)
            hit["bound"] = _bound_now()  # reoccupy 刚 claim 了一件新交接
            _retire_prior_wait(hit)
            hit.pop("ws_was", None)
            if ws.startswith("discord:"):
                hit["ch"] = ws.split(":", 1)[1]
            _write(cur)
            return hit["bound"]


def restore(snap, expected_ask=None, expected_bound=None):
    """整条换回改前的样子（snap 是改前从 items() 取的那条）。th give 交接/续做时叫醒工作区失败用：
    update + rebind 已把它记成「已交接」、绑上那个工作区，叫醒没成就得退回原样，不能停在「已交接」（#1492 L3）。
    返回 True 换回了 / False 板上已没有这条。"""
    with _locked():
        cur = _read_locked()
        k = next((n for n, i in enumerate(cur) if i["id"] == snap.get("id")), None)
        if k is None:
            return False
        if expected_bound is not None and (cur[k].get("bound", "") != expected_bound or cur[k].get("user_paused")):
            return False
        if expected_ask and not _same_lead_question(cur[k], expected_ask):
            return False
        if not expected_ask and cur[k].get("ask") and cur[k]["ask"] != snap.get("ask"):
            return False
        if cur[k].get('goal_version') != snap.get('goal_version') or cur[k].get('halted'):
            return False
        cur[k] = json.loads(json.dumps(snap))
        _write(cur)
    return True


def queued(nid):
    """Paused queue entries keep their place until explicitly resumed (user 2026-11-02)."""
    try:
        entries = json.loads((SETUP / "ws-queue.json").read_text(encoding="utf-8"))
    except FileNotFoundError:
        return False
    return any(isinstance(entry, dict) and entry.get("nid") == nid for entry in entries)


def hold(nids, why=None):
    """为集中发布暂停（用户 2026-11-04「可以」：发布前主动保存停点的活标「为发布暂停」，发布切完自动续，不计失败）。
    只打标记，不 park：会话和工作区留着，桥重启后原地续。返回标上的编号。"""
    with _locked():
        cur = _read_locked()
        picked = []
        for i in cur:
            if nids and i["id"] not in nids:
                continue
            if not nids and (not i.get("ws") or i.get("returned_at")):
                continue
            if i.get("paused") or i.get("backlog") or i.get("release_hold"):
                continue
            mark = {"at": _bound_now(), "by": os.environ.get("CC_PROJECT", "")}
            if why:
                mark["why"] = why
            i["release_hold"] = mark
            picked.append(i["id"])
        if picked:
            _write(cur)
    return picked


def unhold(nids, at=None, landed=None):
    """去掉「为发布暂停」。at：只去掉这一次打的标记（桥重启后续办时带上，免得撤掉重启后新打的）。返回去掉的编号。
    landed：发布已随这个提交上线、却没有开着的交接可续（#2095：#2069 修法 16:24 已上线，标记撤掉后落成「工作区已释放」，
    给用户发了「②停了」）。同 mark_deployed：转「待上线验收」、记交回时刻、验收人是派活人，由桥的验收调度叫派活人收口，不叫用户。"""
    with _locked():
        cur = _read_locked()
        cleared = []
        for i in cur:
            mark = i.get("release_hold")
            if not mark or (nids and i["id"] not in nids) or (at is not None and mark.get("at") != at):
                continue
            i.pop("release_hold")
            i["at"] = _now()
            if landed and not i.get("paused") and not i.get("returned_at"):
                i["deployed"] = {"commit": landed, "at": _bound_now()}
                i["returned_at"] = _bound_now()
                i["reviewer"] = _handback_reviewer(i)
                i["status"] = f"待上线验收：为发布暂停的活已随 {landed[:8]} 上线，没有交接可续"
                event(i["id"], "returned", i)
            cleared.append(i["id"])
        if cleared:
            _write(cur)
    return cleared


def _same_lead_question(item, stamp):
    question = item.get('ask') or {}
    return item.get('paused') and asking(item) and question.get('to') == 'lead' and question.get('at') == stamp


def resume(nid, checked=False, automatic=False, step_answer=None, expected_ask=None):
    """None：没有这条；False：它没在暂停也没在待办；True：已恢复。"""
    if not checked:
        check_task(nid, "resume")
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None or not (hit.get("paused") or hit.get("backlog")):
            return None if hit is None else False
        if expected_ask and not _same_lead_question(hit, expected_ask):
            return False
        if automatic and (hit.get('user_paused') or hit.get('halted')):
            sys.exit(f'目标 #{nid} 已叫停，先 board resume {nid}')
        if step_answer:
            stamp, answer, model = step_answer
            parent = next((row for row in cur if row['id'] == hit.get('step_goal')), None)
            if not parent or parent.get('paused') or parent.get('halted') or parent.get('user_paused') or (
                    hit.get('ask') or {}).get('at') != stamp:
                sys.exit('目标已停或提问已变化，未接续')
            hit.update(step_pending=True, step_answer=answer, status='已答复，待空位', who='待接手')
            if model:
                hit['model'] = model
                hit.pop('work_tier', None)
        hit.pop("paused", None)
        hit.pop("pause_why", None)
        hit.pop("halted", None)
        if hit.get('user_paused'):
            hit['user_paused'] = False
            hit['goal_version'] += 1
        _retire_ask(hit, '恢复')
        hit.pop("rework_cap", None)
        hit.pop("pr_news", None)  # 合并请求新动静已随交回带走（pr_seen 留着，不重复叫）
        hit.pop("backlog", None)
        hit.pop("backlog_why", None)
        # Resuming continues work, not the deployment or handback from an earlier round.
        for key in ('wait_event', 'wait_until', 'wait_task'):
            hit.pop(key, None)
        # Keep review_rejected until rebind() advances bound, so reconcileTaskReviews cannot
        # replay an older delivered-report receipt during the resume-to-rebind window.
        hit.pop("returned_at", None)
        _clear_reviewer(hit)
        hit.pop("await_deploy", None)
        hit.pop("deployed", None)
        hit.pop("superseded_by", None)
        hit["at"] = _now()
        _write(cur)
    return True


def backlog(nid, why=None):
    """条目挪进待办（用户 2026-11-05「任务板怎么还有一堆任务」：排在 bug 后面的小问题、非阻塞的验收发现）。
    和 pause 一样留在 board.jsonl、不进 board-done.jsonl、工作区里的活放回池子；区别是默认列表（lines）和置顶团队板
    都不列它们，只在末尾留一行「待办 N 件」，board backlog 才看得到。恢复同暂停：board resume <编号>。
    待办不参加自动收起（prune_candidates 只看 paused）：排下的事不能因为没人动就消失，只有 resume / update / done 才动它。
    返回 {**条目, "ws": 原工作区} / 条目 / None（没有这条）。"""
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return None
        if hit.get('user_paused'):
            sys.exit(f'目标 #{nid} 已叫停，先 board resume {nid}')
        _retire_ask(hit, '待办')
        hit["backlog"] = hit["at"] = _now()
        hit.pop("paused", None)  # 从暂停挪进待办：团队板的「暂停 N 件」不能再算它
        hit.pop("pause_why", None)
        hit.pop("halted", None)
        hit["backlog_at"] = _bound_now()
        hit["backlog_by"] = os.environ.get("CC_PROJECT", "")
        hit.pop("unpruned", None)
        ws = hit.pop("ws", None)  # 同 pause：工作区随后放回池子，ws_was 留着，resume 时向桥收回（reoccupy）
        if ws:
            hit["ws_was"] = ws
            _back_to_chat(hit)
        if why:
            hit["backlog_why"] = why
        else:
            hit.pop("backlog_why", None)
        tid = hit.pop("guard", None)  # 不在工作区做了：不再等工作区交回
        _write(cur)
        event(nid, "paused", hit, why or "挪进待办")  # 事件种类沿用 paused（工作台地图按它把这条从座位上收走）
    _del_timer(tid)
    return {**hit, "ws": ws} if ws else hit


# #699 D：状态文字不再结束一件活（删了收尾词 CLOSED_RE，和桥 watchBoardClosed、drift-check 同一组）；结束只有 board done / accepted。


def _protected(item):
    return bool(item.get('goal') or 'closure_original' in item or item.get('closure_original_file'))


def _check_closure_locked(hit, cur):
    plan = hit.get('milestones')
    if plan and (plan.get('achieved') != len(plan['items']) or not plan.get('confirmed_by') and not all(item.get('evidence') for item in plan['items'])):
        sys.exit('目标里程碑尚未全部核实达标，不能收口')
    if hit.get('step_pending'):
        sys.exit('排队步骤还没有执行，不能收口')
    if not _protected(hit):
        return
    nid = hit['id']
    _retire_prior_wait(hit)
    if any(hit.get(key) for key in ('paused', 'halted', 'user_paused', 'backlog', 'pause_req', 'ask',
                                    'release_hold', 'await_deploy', 'wait_kind', 'wait_event', 'wait_until',
                                    'wait_task', 'review_rejected')) or wait_kind_of(hit):
        sys.exit(f'#{nid} 暂停、等待或已退回，不能收口')
    deps = hit.get('depends_on') or []
    if deps:
        completed = {row['id']: row for row in _read_locked('board-done.jsonl')}
        if any(row['id'] in deps for row in cur) or not all(dep in completed and not _not_completed(completed[dep]) for dep in deps):
            sys.exit(f'#{nid} 前置任务尚未全部完成，不能收口')
    try:
        proof = json.loads(_path(f'closures/{nid}.json').read_text(encoding='utf-8'))
    except (OSError, ValueError):
        sys.exit(f'#{nid} 缺少有效的异模型终验凭据，不能收口')

    def nonempty(value):
        return isinstance(value, str) and bool(value.strip())

    if not isinstance(proof, dict):
        sys.exit(f'#{nid} 终验凭据格式错误')
    if hit.get('step_goal'):
        group = next((row for row in cur if row['id'] == hit['step_goal']), None)
        if (proof.get('step_goal') != hit['step_goal'] or not group or not group.get('whole_task') or
                group.get('chat') != hit.get('chat') or nid not in group.get('goal_steps', []) or
                not _iso_ts(hit.get('returned_at')) or not _iso_ts(hit.get('bound')) or hit.get('ws') or
                _ts_before(hit['returned_at'], hit['bound']) or
                any(group.get(key) for key in ('paused', 'halted', 'user_paused', 'pause_req', 'backlog', 'ask', 'wait_kind'))):
            sys.exit(f'#{nid} 子步骤分组或交回已失效，不能收口')
    if hit.get('whole_task'):
        if not (nonempty(proof.get('whole_receipt')) and nonempty(hit.get('chat')) and proof.get('whole_chat') == hit['chat']):
            sys.exit(f'#{nid} 缺少原频道整件汇报送达回执')
        if not deps or deps != hit.get('goal_steps') or not all(
                nonempty(completed[dep].get('review_accepted_at')) and not completed[dep].get('review_rejected')
                and completed[dep].get('chat') == hit['chat'] for dep in deps):
            sys.exit(f'#{nid} 子项未全部验收，不能收口')
    stages = proof.get('stages')
    required = proof.get('required')
    recorded = proof.get('deps')
    expected_original = closure_original_text(hit)
    if has_closure_original(hit) and not expected_original:
        sys.exit(f'#{nid} 原文外置文件缺失或无法读取，不能收口')
    if not (type(proof.get('board')) is int and proof['board'] == nid
            and type(proof.get('version')) is int and proof['version'] == hit.get('goal_version', 0)
            and proof.get('bound', '') == (hit.get('bound') or '')
            and proof.get('original') == (expected_original or hit.get('what'))
            and proof.get('changes', []) == hit.get('closure_changes', [])
            and (recorded is None or isinstance(recorded, list) and all(type(dep) is int for dep in recorded))
            and (recorded or []) == deps and proof.get('result') == 'final' and proof.get('posted') is True
            and all(nonempty(proof.get(key)) for key in ('worker', 'reviewer', 'report', 'coverage'))
            and proof['worker'].strip().casefold() != proof['reviewer'].strip().casefold()
            and isinstance(stages, dict) and stages and all(nonempty(stage) and nonempty(value) for stage, value in stages.items())
            and isinstance(required, list) and all(nonempty(name) for name in required) and set(required) == set(stages)
            and proof.get('remaining') == ''):
        sys.exit(f'#{nid} 终验凭据与当前交接不符、未独立验收、未播报或仍有缺项，不能收口')


ARCHIVE_KEYS = ("archived", "archived_at", "archived_by", "archive_why", "archived_from", "superseded_by")
CROSS_CHANNEL_KEYS = ("cross_channel_why", "cross_channel_by", "cross_channel_from")


def _not_completed(row):
    return bool(row.get("auto_pruned") or row.get("archived"))


def _unlink_archived_refs(rows, nid):
    """Remove references to an archived item from remaining open items.

    A queued step needs every original prerequisite. Remove its dependency list
    on any loss so it cannot start on a partial list or an empty one.
    Returns IDs of queued step_pending items whose references were detached.
    """
    affected_queued = []
    for other in rows:
        detached = False
        deps = other.get("depends_on")
        if isinstance(deps, list) and nid in deps:
            new_deps = [d for d in deps if d != nid]
            if other.get("step_pending"):
                # Losing any prerequisite invalidates the entire join, even if others passed.
                other.pop("depends_on", None)
                other["status"] = f"前置 #{nid} 已归档，待核对"
            elif new_deps:
                other["depends_on"] = new_deps
            else:
                other.pop("depends_on", None)
            detached = True
        steps = other.get("goal_steps")
        if isinstance(steps, list) and nid in steps:
            other["goal_steps"] = [s for s in steps if s != nid]
            other["goal_version"] = other.get("goal_version", 0) + 1
            if other.get("whole_task") and len(other["goal_steps"]) <= 1:
                other.pop("whole_task", None)
        if other.get("step_goal") == nid:
            other.pop("step_goal", None)
            detached = True
        if other.get("split_anchor") == nid:
            other.pop("split_anchor", None)
            detached = True
        if detached and other.get("step_pending"):
            affected_queued.append(other["id"])
    return affected_queued


def archive(nid, why, superseded_by=None, cross_channel_why=None, transition=False):
    """Audited retirement of an obsolete or superseded open item (including protected goals/steps)."""
    reason = (why or "").strip()
    if not reason:
        sys.exit('要写归档理由：board archive <编号> "<理由>" [--superseded-by <替代编号或依据>] [--cross-channel "<授权理由>"]')
    replaced = (superseded_by or "").strip() or None
    note = "；".join([reason]
                     + ([f"替代：{replaced}"] if replaced else [])
                     + ([f"跨频道：{cross_channel_why}"] if cross_channel_why else []))
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return False
        if unreturned_in_workspace(hit):
            sys.exit(NO_SILENT_ARCHIVE.format(nid=nid))
        rec_base = copy.deepcopy(hit)
        _retire_ask(rec_base, f"已归档：{reason}")
        tid = rec_base.pop("guard", None)
        occ = rec_base.pop("occupy", None)
        session = _session_key()
        rec = {
            **rec_base,
            "status": "已归档",
            "done_at": _now(),
            "archived": True,
            "archived_at": _bound_now(),
            "archived_by": _viewer(),
            "archive_why": reason,
        }
        rec.pop("review_accepted_at", None)
        if replaced:
            rec["superseded_by"] = replaced
        if session:
            rec["archived_from"] = session
        if cross_channel_why:
            rec["cross_channel_why"] = cross_channel_why
            rec["cross_channel_by"] = _viewer()
            if session:
                rec["cross_channel_from"] = session
        # Externalize and verify payload before transitioning state, persisting history, or pruning open board.
        _externalize_closure_original(rec)
        if transition:
            task_state(nid, "closed", f"归档：{note}", archive=True, cross_channel_why=cross_channel_why)
        rest = [i for i in cur if i["id"] != nid]
        if hit.get("goal"):
            _retire_step_questions(rest, hit, [])
        affected_queued = _unlink_archived_refs(rest, nid)
        _wake_dependents(rest, nid, f"已归档（{reason}）")
        _persist_archived_done_locked(rec)
        _write(rest)
        hit = rec_base
        event(nid, "archived", hit, note=note)
        if isinstance(occ, dict) and occ.get("machine"):
            event(nid, "release", hit, occ["machine"])
    _del_timer(tid)
    if affected_queued:
        ids = "、".join(f"#{i}" for i in affected_queued)
        print(f"提示：已摘除受影响排队步骤引用 {ids}（保持排队未唤醒，请确认是否继续或一并归档）")
    return hit


def done(nid, rework=None, why=None, cross_channel_why=None, transition=None, fix_commit=None):
    with _locked():
        cur = _read_locked()
        hit = next((i for i in cur if i["id"] == nid), None)
        if hit is None:
            return False
        ref_id = _linked_ref_id(hit)
        done_rows = _read_locked("board-done.jsonl") if ref_id is not None else ()
        try:
            _check_review_fix_pass_allowed(hit, active_rows=cur, done_rows=done_rows, fix_commit=fix_commit)
        except ValueError as e:
            sys.exit(str(e))
        _check_closure_locked(hit, cur)
        if transition is not None and unreturned_in_workspace(hit):
            sys.exit(NO_SILENT_DONE.format(nid=nid))
        rec_base = copy.deepcopy(hit)
        _retire_ask(rec_base, '已收口')
        tid = rec_base.pop("guard", None)  # 交回了：撤兜底
        rec = {**rec_base, "status": "已完成", "done_at": _now()}  # #597 N3：结束记录不带着原来的「进行中」
        chat = _this_chat()
        if hit.get("returned_at") or (chat and chat == owner_chat(hit)):
            rec["review_accepted_at"] = _bound_now()
        if rework is not None:  # 不填就不写这两项，汇总时算「未填」
            rec["rework"] = rework
            if why:
                rec["rework_why"] = why
        if cross_channel_why:
            rec["cross_channel_why"] = cross_channel_why
            rec["cross_channel_by"] = _viewer()
            session = _session_key()
            if session:
                rec["cross_channel_from"] = session
        # Externalize and verify payload before transitioning state, persisting history, or pruning open board.
        _externalize_closure_original(rec)
        if transition is not None:
            task_state(nid, 'closed', transition)
        rest = [i for i in cur if i["id"] != nid]
        if hit.get('goal'):
            _retire_step_questions(rest, hit, [])
        _wake_dependents(rest, nid, "已收口")
        _append_done_locked([rec])
        _write(rest)
        hit = rec_base
        event(nid, "done", hit, note=f"跨频道：{cross_channel_why}" if cross_channel_why else None)
    _del_timer(tid)
    return hit  # 移出板的条目（绑着工作区时 main 里 park 掉，_park_done）


# 返工汇总。用户同意橘的提议「任务收尾时在任务板上多记一项『返工了几次、为什么』……攒上两周就知道哪条规则真起了作用」（2026-10-23「可以的」）
REWORK_DAYS = 14  # 来源：同上「攒上两周」


def _done_time(s):
    """done_at 形如 10-23 14:30（没写年）：按今年算，比现在晚就是去年的。"""
    try:
        t = time.strptime(f"{time.localtime().tm_year}-{s}", "%Y-%m-%d %H:%M")
    except (TypeError, ValueError):
        return None
    ts = time.mktime(t)
    if ts > time.time() + 86400:
        ts = time.mktime(time.strptime(f"{time.localtime().tm_year - 1}-{s}", "%Y-%m-%d %H:%M"))
    return ts


def rework_report(days=REWORK_DAYS, bot=None):
    since = time.time() - days * 86400
    iso = datadir.isolator()
    recs = [r for r in _read("board-done.jsonl")
            if (_done_time(r.get("done_at")) or 0) >= since and not _not_completed(r) and _visible_viewer(r, bot, iso=iso)]  # 自动收起或作废归档不是做完，不算返工
    by, clean, unset = {}, [], []
    for r in recs:
        n = r.get("rework")
        if n is None:
            unset.append(r)
        elif n == 0:
            clean.append(r)
        else:
            by.setdefault(r.get("rework_why") or "（没写原因）", []).append(r)
    out = [f"最近 {days} 天结束 {len(recs)} 件：返工 {sum(len(v) for v in by.values())} 件，没返工 {len(clean)} 件，未填 {len(unset)} 件"]
    for why, rs in sorted(by.items(), key=lambda kv: -sum(r["rework"] for r in kv[1])):
        out.append(f"{why}：{sum(r['rework'] for r in rs)} 次｜" + "，".join(f"#{r['id']} {r['what']}（{r['rework']}）" for r in rs))
    return "\n".join(out)


# ---- 暂停条目自动收起（规则见文件头「暂停条目自动收起」）----
# 照本机任务板已验收的实现。10-26 手动清的 8 条回放：24 小时档选中 4 条，8 小时档选中 6 条（#583 #584 当时才暂停 22 分钟，
# 闲置从暂停时刻算后不收）；6 条保护项不误收。产品侧改动：闲置门槛默认 24 小时可调、
# 等用户只认「等用户/等待用户」、PR 仓库来自 BOARD_PR_REPO、去掉本机的「用户点名只提醒」子规则。
PRUNE_PR_AFTER = 2 * 3600  # 秒：规则「PR 已合或已关，且超过 2 小时」；按 PR 的 mergedAt/closedAt 算（方案二审第 3 条）
# 小时：闲置门槛默认 24 小时，board prune --idle 改
PRUNE_IDLE_DEFAULT_H = 24
PR_FINAL_RECHECK = 30 * 60  # 秒：沿用本机 board.py PR_FINAL_RECHECK；开着/查不到的 PR 半小时内不再问 gh，终态缓存后不再问
ASK_WHY = "等待用户答复"  # th ask 停下时写的原因
# 等用户：wait_kind_of 按它记 user
WAIT_USER_RE = re.compile(r"等待?用户")
_WAIT_USER_STRICT_RE = re.compile(r"等待?用户|待用户|等待?真人|待真人")
_WAIT_AUTH_RE = re.compile(r"等待?(?:授权|审批|确认)|待(?:授权|审批|确认)")
_WAIT_RELEASE_RE = re.compile(r"等待?(?:发布|上线|发版|重启窗口)|待(?:发布|上线|发版)|发版窗口|上线窗口|重启窗口")
_MERGED_INTO = re.compile(r"并入(?:主线)?\s*#(\d+)")
_NEG_MERGE_RE = re.compile(r"(?:没有|没|未|尚未|不要|别|暂不|不|非|无需|而非)\s*$")
_SUGGEST_SUPERSEDED_RE = re.compile(r"(?:已?并入(?:主线|工作区\S*)?|已?(?:合并|合入|收口|移交|归并|替代)到?|已由|改由)\s*#(\d+)")
_SUGGEST_COMPLETED_RE = re.compile(r"已(?:完成|收口|结单|合入主线|合并主线|合入\s*(?:origin/)?main|验收通过并合入|终验通过)")
_SUGGEST_PENDING_RE = re.compile(r"待|未完成|未合|剩余|后续|还缺|等待|阻塞|返工|继续|推进|进行中|在做|回滚|不能算|打回|请验收|请确认|一期")


# 开关和门槛是板子级设定（PR #457 二审）：多个角色共用一块板，按角色环境变量设会互相冲掉；桥跑定时用桥自己的环境，
# 也读不到角色环境。所以只存在 <BOARD_DIR>/board-prune.json，只有 board prune --off/--on/--idle 写；谁跑都只读它。
PRUNE_CONF = "board-prune.json"
_conf_warned = set()


def prune_conf():
    """{"on": 开关, "idle_hours": ③ 的门槛小时}。文件没有 = 默认（开、24 小时）；文件坏了 = 关并在 stderr 警告一次（宁可少收）。"""
    try:
        raw = _path(PRUNE_CONF).read_text()
    except FileNotFoundError:
        return {"on": True, "idle_hours": PRUNE_IDLE_DEFAULT_H}
    except OSError as e:
        raw, err = None, str(e)
    conf = None
    if raw is not None:
        try:
            got = json.loads(raw)
            on, h = got.get("on", True), got.get("idle_hours", PRUNE_IDLE_DEFAULT_H)
            if isinstance(on, bool) and isinstance(h, (int, float)) and not isinstance(h, bool) and h > 0:
                conf = {"on": on, "idle_hours": float(h)}
            err = "内容不对"
        except (ValueError, AttributeError):
            err = "不是 JSON 对象"
    if conf is None:
        if str(DIR) not in _conf_warned:
            _conf_warned.add(str(DIR))
            print(f"board: {_path(PRUNE_CONF)} 读不了（{err}），这次不自动收起；用 board prune --on / --idle 重写", file=sys.stderr)
        conf = {"on": False, "idle_hours": PRUNE_IDLE_DEFAULT_H, "broken": True}
    return conf


def set_prune_conf(on=None, idle_hours=None):
    """board prune --off/--on/--idle：改板子级设定（文件坏了从默认起），返回新设定。"""
    with _locked():
        conf = prune_conf()
        conf = {"on": True, "idle_hours": PRUNE_IDLE_DEFAULT_H} if conf.get("broken") else conf
        if on is not None:
            conf["on"] = on
        if idle_hours is not None:
            conf["idle_hours"] = float(idle_hours)
        tmp = _path(f"{PRUNE_CONF}.{os.getpid()}.tmp")
        tmp.write_text(json.dumps(conf))
        os.replace(tmp, _path(PRUNE_CONF))
    return conf


KEEP_RUNNING = "keep-running.json"  # 桥 core/team_lead_autowake.go 读同一个文件


def _session_key():
    return os.environ.get("CC_SESSION_KEY") or os.environ.get("CC_SESSION", "")


def _this_chat():
    key = _session_key()
    return datadir.norm_chat_key(key) if ":" in key else ""


def keep_running(on=None):
    """board keep-running：on=True/False 改本频道开关，"default" 去掉本频道设定，None 只看；
    返回 (频道, 本频道设定 dict 或 None=跟默认)。"""
    chat = _this_chat()
    if not chat:
        raise SystemExit("不知道是哪个频道（没有 CC_SESSION_KEY），在要持续推进的频道里跑")
    with _locked():
        try:
            conf = json.loads(_path(KEEP_RUNNING).read_text())
        except (FileNotFoundError, ValueError):
            conf = {}
        if on is True and (conf.get(chat) or {}).get("on") is not True:
            conf[chat] = {"on": True, "since": datetime.now().astimezone().isoformat(timespec="seconds")}
        elif on is False:
            conf[chat] = {"on": False}
        elif on == "default":
            conf.pop(chat, None)
        if on is not None:
            tmp = _path(f"{KEEP_RUNNING}.{os.getpid()}.tmp")
            tmp.write_text(json.dumps(conf))
            os.replace(tmp, _path(KEEP_RUNNING))
    return chat, conf.get(chat)


def prune_on():
    return prune_conf()["on"]


def prune_idle_after():
    """③ 的闲置门槛（秒），见 prune_conf。"""
    return prune_conf()["idle_hours"] * 3600


def _ts(s, now):
    """「MM-DD HH:MM」（没写年）→ epoch：按 now 那年算，比 now 晚一天以上就是去年的（同 _done_time 的跨年处理）。"""
    lt = time.localtime(now)
    try:
        ts = time.mktime(time.strptime(f"{lt.tm_year}-{s}", "%Y-%m-%d %H:%M"))
        if ts > now + 86400:  # 同 _done_time
            ts = time.mktime(time.strptime(f"{lt.tm_year - 1}-{s}", "%Y-%m-%d %H:%M"))
    except (TypeError, ValueError):
        return None
    return ts


def asking(i):
    """提问后让出的条目：等主角色定，或已转给用户等答复。"""
    return (i.get("pause_why") or "").startswith((ASK_WHY, ASK_LEAD_WHY))


_asking = asking


def _waiting_user(i):
    return says_wait(WAIT_USER_RE, i.get("pause_why"))


def _pr_ref_re(repo):
    """BOARD_PR_REPO 仓库的 PR 写法（同本机 board.py _PR_REF）：PR297 / PR#297、<name>#297 / <owner>/<name>#297、
    github.com/<owner>/<name>/pull/297。不认裸 #N（和任务板编号混）。边界用 ASCII：Python 的 \\w 含汉字，「已合PR297」也要认。"""
    owner, name = (re.escape(x) for x in repo.split("/", 1))
    return re.compile(r"(?<![A-Za-z0-9_])PR#?([1-9]\d*)(?!\d)"
                      rf"|(?<![A-Za-z0-9_/.-])(?:{owner}/)?{name}#([1-9]\d*)(?!\d)"
                      rf"|github\.com/{owner}/{name}/pull/([1-9]\d*)(?!\d)", re.IGNORECASE)


def _repo():
    r = (os.environ.get("BOARD_PR_REPO") or "").strip()
    return r if re.fullmatch(r"[\w.-]+/[\w.-]+", r) else None


def _where_prs(i, repo=None):
    """只认「分支/PR/路径」（where）里的 PR：状态里提到的 PR 常是中间一步（本机样本「PR341已合」后面还有活）。"""
    repo = repo or _repo()
    if not repo:
        return set()
    return {int(next(g for g in m if g)) for m in _pr_ref_re(repo).findall(" ".join(filter(None, (i.get("where"), i.get("where_link")))))}


def _idle_since(i, now):
    """暂停条目闲置的起点：暂停时刻、th back 上报（progress_at）、暂停之后的手改（at）取最晚的。
    不早于暂停时刻（PR #457 审查第 1 条）：progress_at 只在没暂停时写，总在暂停之前；只看它，刚暂停的会因为暂停前
    久没汇报被当场收走。"""
    ts = [t for t in (_ts(i.get("paused"), now), i.get("progress_at"), _ts(i.get("at"), now))
          if isinstance(t, (int, float))]
    return max(ts) if ts else None


def pr_final(numbers, now=None, repo=None):
    """{编号: {"state": MERGED/CLOSED/OPEN/None, "closed_at": epoch}}；缓存 board-prs-final.state，终态不再查，
    查不到（没 gh、失败、超时）的 state=None。"""
    now = time.time() if now is None else now
    repo = repo or _repo()
    if not repo or not numbers:
        return {}
    try:
        cache = json.loads(_path("board-prs-final.state").read_text())
        cache = cache if isinstance(cache, dict) and cache.get("repo") == repo else {"repo": repo}
    except (OSError, ValueError):
        cache = {"repo": repo}
    prs = cache.setdefault("prs", {})
    need = sorted(n for n in set(numbers) if not (str(n) in prs and (
        prs[str(n)].get("state") in ("MERGED", "CLOSED") or now - prs[str(n)].get("checked_at", 0) < PR_FINAL_RECHECK)))
    if need:
        owner, name = repo.split("/", 1)
        fields = " ".join(f"pr{n}:pullRequest(number:{n}){{number state mergedAt closedAt}}" for n in need)
        got = None
        try:
            p = subprocess.run(["gh", "api", "graphql", "-f", f'query=query{{repository(owner:"{owner}",name:"{name}"){{{fields}}}}}'],
                               capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=GH_TIMEOUT)
            got = json.loads(p.stdout)["data"]["repository"]
        except (OSError, subprocess.SubprocessError, ValueError, KeyError, TypeError):
            pass
        for n in need:
            pr = got.get(f"pr{n}") if isinstance(got, dict) else None
            rec = {"state": None, "checked_at": now}
            if isinstance(pr, dict) and pr.get("state") in ("MERGED", "CLOSED", "OPEN"):
                rec["state"] = pr["state"]
                raw = pr.get("mergedAt") if pr["state"] == "MERGED" else pr.get("closedAt")
                if raw:
                    rec["closed_at"] = datetime.fromisoformat(raw.replace("Z", "+00:00")).timestamp()
            prs[str(n)] = rec
        try:
            DIR.mkdir(parents=True, exist_ok=True)
            tmp = _path(f"board-prs-final.state.{os.getpid()}.tmp")
            tmp.write_text(json.dumps(cache))
            os.replace(tmp, _path("board-prs-final.state"))
        except OSError:
            pass
    return {n: prs.get(str(n), {}) for n in numbers}


def _iso_epoch(s):
    if not isinstance(s, str) or not s.strip():
        return None
    try:
        return datetime.fromisoformat(s.replace("Z", "+00:00")).timestamp()
    except ValueError:
        return None


def _returned_idle_since(i, now):
    """交回条目的闲置起点：returned_at、progress_at、最近手改（at）取最晚的。"""
    ts = [t for t in (_iso_epoch(i.get("returned_at")), i.get("progress_at"), _ts(i.get("at"), now))
          if isinstance(t, (int, float))]
    return max(ts) if ts else None


def _parse_board_ref(val):
    if isinstance(val, bool) or val is None:
        return None
    if isinstance(val, int):
        return val if val > 0 else None
    if isinstance(val, str):
        m = re.fullmatch(r"\s*#?([1-9]\d*)\s*", val)
        return int(m.group(1)) if m else None
    return None


def _superseded_cycle(start_id, target_id, rows_by_id):
    seen = {start_id}
    cur = target_id
    while cur is not None:
        if cur in seen:
            return True
        seen.add(cur)
        row = rows_by_id.get(cur)
        cur = _parse_board_ref(row.get("superseded_by")) if isinstance(row, dict) else None
    return False


def _open_dependent_ids(its):
    deps = set()
    for row in its:
        rid = row.get("id")
        for field in ("depends_on", "goal_steps", "wait_task"):
            for d in (row.get(field) or []):
                if isinstance(d, int) and d != rid:
                    deps.add(d)
        sg = row.get("step_goal")
        if isinstance(sg, int) and sg != rid:
            deps.add(sg)
    return deps


def _done_completed_ids(rows=None):
    recs = _read("board-done.jsonl") if rows is None else rows
    latest = {}
    for r in recs:
        if isinstance(r.get("id"), int):
            latest[r["id"]] = r
    closed = {nid for nid, r in latest.items()
              if not _not_completed(r) or (r.get("auto_pruned") and (r.get("review_accepted_at") or r.get("closure_final")))}
    changed = True
    while changed:
        changed = False
        for nid, r in latest.items():
            if nid in closed:
                continue
            ref = _parse_board_ref(r.get("superseded_by"))
            if ref and ref != nid and ref in closed:
                closed.add(nid)
                changed = True
    return closed


def _closure_receipt(nid):
    if not isinstance(nid, int):
        return None
    try:
        proof = json.loads(_path(f"closures/{nid}.json").read_text(encoding="utf-8"))
        return proof if isinstance(proof, dict) else None
    except (OSError, ValueError):
        return None


def _closure_original_for_prune(i):
    """Read closure original text, supporting externalized original files if present."""
    fn = globals().get("closure_original_text")
    if callable(fn):
        text = fn(i)
        if text:
            return text
    inline = i.get("closure_original")
    if isinstance(inline, str) and inline:
        return inline
    rel = i.get("closure_original_file")
    if isinstance(rel, str) and rel:
        norm = rel.replace("\\", "/").strip("/")
        name = Path(norm).name
        if name and norm == f"closure-originals/{name}":
            root = DIR / "closure-originals"
            target = root / name
            try:
                if not root.is_symlink() and root.is_dir() and not target.is_symlink() and target.is_file():
                    return target.read_text(encoding="utf-8")
            except OSError:
                pass
    return i.get("what")


def _closure_same_round(proof, i):
    if not isinstance(proof, dict) or type(proof.get("board")) is not int or proof["board"] != i.get("id"):
        return False
    p_bound = (proof.get("bound") or "").strip()
    i_bound = (i.get("bound") or "").strip()
    if p_bound and i_bound and p_bound != i_bound:
        return False
    return True


def _closure_has_remaining(i):
    """Conservative guard: keep any card with remaining receipt work or unaccepted user changes."""
    changes = i.get("closure_changes") or []
    proof = _closure_receipt(i.get("id"))
    if not _closure_same_round(proof, i):
        return bool(changes) and not _closure_is_final(i)
    if proof.get("result") != "final" or bool(str(proof.get("remaining") or "").strip()):
        return True
    if changes and (proof.get("changes") or []) != changes:
        return True
    if "original" in proof and proof.get("original") != _closure_original_for_prune(i):
        return True
    return False


def _closure_is_final(i):
    proof = _closure_receipt(i.get("id"))
    if not isinstance(proof, dict):
        return False
    nid = i.get("id")
    deps = i.get("depends_on") or []
    stages = proof.get("stages")
    required = proof.get("required")
    recorded = proof.get("deps")

    def nonempty(value):
        return isinstance(value, str) and bool(value.strip())

    return bool(
        type(proof.get("board")) is int and proof["board"] == nid
        and type(proof.get("version")) is int and proof["version"] == i.get("goal_version", 0)
        and (proof.get("bound") or "") == (i.get("bound") or "")
        and proof.get("original") == _closure_original_for_prune(i)
        and (proof.get("changes") or []) == (i.get("closure_changes") or [])
        and (recorded is None or isinstance(recorded, list) and all(type(dep) is int for dep in recorded))
        and (recorded or []) == deps
        and proof.get("result") == "final"
        and proof.get("posted") is True
        and proof.get("remaining") == ""
        and all(nonempty(proof.get(key)) for key in ("worker", "reviewer", "report"))
        and ("coverage" not in proof or nonempty(proof.get("coverage")))
        and proof["worker"].strip().casefold() != proof["reviewer"].strip().casefold()
        and isinstance(stages, dict) and stages
        and all(nonempty(stage) and nonempty(value) for stage, value in stages.items())
        and isinstance(required, list) and all(nonempty(name) for name in required)
        and set(required) == set(stages)
    )


def _paused_merge_target(i, live_by_id):
    nid = i.get("id")
    for field in ("pause_why", "status"):
        text = i.get(field) or ""
        for m in _MERGED_INTO.finditer(text):
            prefix = text[:m.start()]
            if _NEG_MERGE_RE.search(prefix):
                continue
            ref = int(m.group(1))
            target = live_by_id.get(ref)
            if target is not None and ref != nid and not target.get("review_rejected"):
                return ref
    return None


def _in_paused_merge_cycle(nid, ref_id, live_by_id):
    seen = {nid}
    cur = ref_id
    while cur is not None:
        if cur in seen:
            return True
        seen.add(cur)
        row = live_by_id.get(cur)
        if not row or not row.get("paused") or row.get("returned_at"):
            return False
        cur = _paused_merge_target(row, live_by_id)
    return False


def prune_why(i, its, now, prs, idle_after=None, done_completed=None):
    """可安全自动收起的条目返回原因；应保留的返回 None。prs = pr_final 的结果（{} = 不按 PR 判）。"""
    if (i.get("goal") or i.get("user_paused") or i.get("review_rejected") or i.get("backlog")
            or i.get("ws") or _asking(i) or queued(i.get("id"))
            or i.get("await_deploy") or i.get("release_hold") or i.get("deployed")
            or i.get("step_pending") or i.get("step_goal")
            or i.get("wait_kind") in ("user", "release")):
        return None
    nid = i.get("id")
    open_deps = _open_dependent_ids(its)
    if nid in open_deps or _closure_has_remaining(i):
        return None
    live_by_id = {x.get("id"): x for x in its if isinstance(x.get("id"), int)}
    if i.get("paused") and not i.get("returned_at"):
        if _protected(i):
            return None
        merge_by_id = live_by_id
        if i.get("unpruned"):
            prs, merge_by_id = {}, {}  # 手动找回过（resume 被拒仍暂停）：①② 的事实不会变，不再按它们收；③从找回时刻重新计，再暂停时清掉
        nums = _where_prs(i)
        if nums and prs:
            st = [prs.get(n) or {} for n in nums]
            if all(s.get("state") in ("MERGED", "CLOSED") and s.get("closed_at") and now - s["closed_at"] >= PRUNE_PR_AFTER for s in st):
                return "PR " + "、".join(f"#{n}{'已合' if prs[n]['state'] == 'MERGED' else '已关'}" for n in sorted(nums)) + "超过 2 小时"
        ref = _paused_merge_target(i, merge_by_id)
        if ref is not None and not _in_paused_merge_cycle(nid, ref, merge_by_id):
            return f"已并入 #{ref}"
        if i.get("wait_event") or i.get("wait_task"):
            return None  # 只等事件（#2052）：没排到点，等的那件交回/收口或合并请求有动静才叫醒；空闲也别自动收起
        if (i.get("wait_until") or 0) > now:
            return None  # 等外部、约好的时间还没到：不是闲着（#1993：等到 11-27 的被 24 小时截短重派）
        why_text = i.get("pause_why") or ""
        if (_waiting_user(i) or _WAIT_USER_STRICT_RE.search(why_text) or _WAIT_RELEASE_RE.search(why_text)
                or _WAIT_AUTH_RE.search(why_text) or "主线" in (i.get("what") or "")):
            return None  # 等用户/等发版/等授权：免③；主线条目闲着也不收
        idle_after = prune_idle_after() if idle_after is None else idle_after
        idle = _idle_since(i, now)
        if idle is not None and now - idle >= idle_after:
            return f"暂停后 {int((now - idle) // 3600)} 小时没汇报没更新"
        return None
    # 非暂停（或带 returned_at）且无活跃工作区的旧卡：只认结构化事实，绝不靠文案关键词或未验收闲置时间误收。
    if i.get("unpruned") or i.get("wait_kind") in ("user", "release", "lead", "external"):
        return None
    text_blob = f"{i.get('pause_why') or ''} {i.get('status') or ''}"
    if (_waiting_user(i) or _WAIT_USER_STRICT_RE.search(text_blob) or _WAIT_RELEASE_RE.search(text_blob)
            or _WAIT_AUTH_RE.search(text_blob) or "主线" in (i.get("what") or "")):
        return None
    if i.get("wait_event") or i.get("wait_task") or (i.get("wait_until") or 0) > now:
        return None
    if any(d in live_by_id for d in (i.get("depends_on") or [])):
        return None
    ref_id = _parse_board_ref(i.get("superseded_by"))
    if ref_id is not None and ref_id != nid and not _superseded_cycle(nid, ref_id, live_by_id):
        done_ids = _done_completed_ids() if done_completed is None else done_completed
        if ref_id in done_ids:
            return f"已由已完成的 #{ref_id} 替代"
    if i.get("review_accepted_at"):
        return "已通过验收（漏结单补收）"
    if _closure_is_final(i):
        return "已通过终验（漏结单补收）"
    return None


def prune_suggestions(its=None, now=None, done_completed=None):
    """只读建议清单：列出未满足结构化自动收起条件、但疑似已过时或已完成的历史旧卡，供人工核对后显式收口。"""
    now = time.time() if now is None else now
    its = _read() if its is None else its
    done_ids = _done_completed_ids() if done_completed is None else done_completed
    open_deps = _open_dependent_ids(its)
    live_by_id = {x.get("id"): x for x in its if isinstance(x.get("id"), int)}
    idle_after = prune_idle_after()
    out = []
    for i in its:
        if i.get("paused") and not i.get("returned_at"):
            continue
        if prune_why(i, its, now, {}, idle_after=idle_after, done_completed=done_ids):
            continue
        nid = i.get("id")
        if (i.get("goal") or i.get("user_paused") or i.get("review_rejected") or i.get("backlog")
                or i.get("ws") or _asking(i) or queued(nid)
                or i.get("await_deploy") or i.get("release_hold") or i.get("deployed")
                or i.get("step_pending") or i.get("step_goal")
                or i.get("wait_kind") in ("user", "release", "lead", "external")
                or i.get("wait_event") or i.get("wait_task") or (i.get("wait_until") or 0) > now
                or nid in open_deps or _closure_has_remaining(i)
                or any(d in live_by_id for d in (i.get("depends_on") or []))
                or "主线" in (i.get("what") or "")):
            continue
        status = i.get("status") or ""
        text_blob = f"{i.get('pause_why') or ''} {status}"
        if _waiting_user(i) or _WAIT_USER_STRICT_RE.search(text_blob) or _WAIT_RELEASE_RE.search(text_blob) or _WAIT_AUTH_RE.search(text_blob):
            continue
        m = _SUGGEST_SUPERSEDED_RE.search(status)
        if m and not _NEG_MERGE_RE.search(status[:m.start()]):
            ref_id = int(m.group(1))
            if ref_id != nid and ref_id in done_ids:
                out.append((i, f"文案提及 #{ref_id}（已完成），请核实后用 board update --superseded-by 或 board archive 收口"))
                continue
        if _SUGGEST_COMPLETED_RE.search(status) and not _SUGGEST_PENDING_RE.search(status):
            out.append((i, "状态文案似已完成/合入但缺结构化验收记录，请核实后 board done"))
            continue
        if i.get("returned_at"):
            idle = _returned_idle_since(i, now)
            if idle is not None and now - idle >= idle_after:
                out.append((i, f"交回后已逾 {int((now - idle) // 3600)} 小时且无剩余项回执，请人工核实结单或归档"))
    return out


def prune_candidates(its=None, now=None, prs=None, check_pr=True):
    """[(条目, 原因)]。prs 不给时 check_pr=True 就问 gh（pr_final），False 不按 PR 判。"""
    now = time.time() if now is None else now
    its = _read() if its is None else its
    paused = [i for i in its if i.get("paused") and not i.get("returned_at")]
    if prs is None:
        prs = pr_final({n for i in paused for n in _where_prs(i)}, now) if check_pr else {}
    done_ids = _done_completed_ids()
    return [(i, w) for i in its for w in [prune_why(i, its, now, prs, done_completed=done_ids)] if w]


def auto_prune(dry=False, now=None, check_pr=True, skip=()):
    """把该收的旧条目移进 board-done.jsonl（带 auto_pruned=原因，绝不物理删除，board resume 可找回），返回 [(条目, 原因)]。dry=True 只列不动。
    skip：这次命令正要操作的编号，先不收。板子设定关掉时什么都不做。"""
    if not prune_on():
        return []
    now = time.time() if now is None else now
    its = _read()
    paused = [i for i in its if i.get("paused") and not i.get("returned_at")]
    prs = pr_final({n for i in paused for n in _where_prs(i)}, now) if check_pr else {}  # gh 在锁外查
    picks = [(i, w) for i, w in prune_candidates(its, now, prs) if i["id"] not in skip]
    if dry or not picks:
        return picks
    out = []
    with _locked():
        cur = _read_locked()  # 锁外查 gh 时可能有人改过（update、改暂停原因）：重读，用同一份 PR 结果重判，只收仍该收的
        done_ids = _done_completed_ids(_read_locked("board-done.jsonl"))
        ids = {i["id"] for i, _ in picks}
        why = {i["id"]: w for i in cur if i["id"] in ids for w in [prune_why(i, cur, now, prs, done_completed=done_ids)] if w}
        hits = [i for i in cur if i["id"] in why]
        if not hits:
            return []
        recs = []
        for i in hits:
            rec = {**i, "done_at": _now(), "auto_pruned": why[i["id"]]}
            if why[i["id"]] == "已通过终验（漏结单补收）" and _closure_is_final(i):
                rec["closure_final"] = True
            else:
                rec.pop("closure_final", None)
            _externalize_closure_original(rec)
            recs.append(rec)
            out.append((i, why[i["id"]]))
        _append_done_locked(recs)
        rest = [i for i in cur if i not in hits]
        for i in hits:
            _wake_dependents(rest, i["id"], f"被自动收起（{why[i['id']]}）")
        _write(rest)
    return out


def unslim(dry=False):
    """Losslessly restore all externalized closure_original_file references back inline.

    Holds board.lock across both files, reads both boards strictly by physical LF line
    boundaries (never splitting on U+2028/U+2029 inside JSON strings), rejects any
    corrupt/unparseable physical line before any write, reads external files byte-exact
    (preserving CRLF/CR/LF and non-ASCII), saves atomically without re-externalizing,
    and verifies zero remaining external references and intact rows on disk.
    """
    stats = {}
    prepared = []
    with _locked():
        for name in ("board.jsonl", "board-done.jsonl"):
            path = _path(name)
            if not path.exists():
                stats[name] = {"rows": 0, "restored": 0, "remaining_external": 0, "before_bytes": 0, "after_bytes": 0}
                continue
            before_bytes = path.stat().st_size
            rows = _read_locked_strict(name)
            expected_by_index = {}
            est_added = 0
            for idx, row in enumerate(rows):
                rel = row.get("closure_original_file")
                if not rel:
                    continue
                text, raw_bytes = _read_external_closure_original(rel)
                existing_inline = row.get("closure_original")
                if isinstance(existing_inline, str) and existing_inline and existing_inline != text:
                    raise OSError(f"{name} row #{row.get('id')} has conflicting inline and external closure_original")
                expected_by_index[idx] = raw_bytes
                if dry:
                    est_added += max(0, len(json.dumps(text, ensure_ascii=False).encode("utf-8")) - len(rel.encode("utf-8")) - 32)
                else:
                    row["closure_original"] = text
                    row.pop("closure_original_file", None)
            prepared.append((name, path, before_bytes, rows, expected_by_index, est_added))

        for name, path, before_bytes, rows, expected_by_index, est_added in prepared:
            if dry:
                stats[name] = {
                    "rows": len(rows),
                    "restored": len(expected_by_index),
                    "remaining_external": len(expected_by_index),
                    "before_bytes": before_bytes,
                    "after_bytes": before_bytes + est_added,
                }
                continue
            if expected_by_index:
                _write(rows, name, externalize=False)
            reloaded = _read_locked_strict(name)
            if len(reloaded) != len(rows):
                raise OSError(f"unslim verification failed for {name}: row count mismatch ({len(reloaded)} != {len(rows)})")
            remaining = sum(1 for r in reloaded if r.get("closure_original_file"))
            if remaining != 0:
                raise OSError(f"unslim verification failed for {name}: {remaining} external references remain")
            for idx, expected_bytes in expected_by_index.items():
                restored_inline = reloaded[idx].get("closure_original")
                if not isinstance(restored_inline, str) or restored_inline.encode("utf-8") != expected_bytes:
                    raise OSError(f"unslim byte verification failed for {name} row index {idx}")
            if reloaded != rows:
                raise OSError(f"unslim integrity verification failed for {name}: row content mismatch")
            after_bytes = path.stat().st_size
            stats[name] = {
                "rows": len(reloaded),
                "restored": len(expected_by_index),
                "remaining_external": remaining,
                "before_bytes": before_bytes,
                "after_bytes": after_bytes,
            }
    return stats


def slim(dry=False):
    """Losslessly externalize oversized closure_original payloads across board.jsonl and board-done.jsonl.

    Holds board.lock across both files, strictly validates both boards and all existing
    external closure_original references (plus target external file paths) before any write
    for both dry=True and dry=False, rejects missing/mismatched/corrupt inputs without
    modifying either board or closure-originals/, and verifies post-write row counts, row
    contents, and restorable closure_original bytes on disk.
    """
    stats = {}
    prepared = []
    with _locked():
        folder = DIR / CLOSURE_ORIGINAL_DIR
        if folder.is_symlink():
            raise OSError(f"{folder} must not be a symlink")
        if folder.exists() and not folder.is_dir():
            raise OSError(f"{folder} must be a directory")
        for name in ("board.jsonl", "board-done.jsonl"):
            path = _path(name)
            if not path.exists():
                stats[name] = {"rows": 0, "externalized": 0, "before_bytes": 0, "after_bytes": 0}
                continue
            before_bytes = path.stat().st_size
            rows = _read_locked_strict(name)
            expected_by_index = {}
            to_externalize = set()
            est_saved = 0
            for idx, row in enumerate(rows):
                rel = row.get("closure_original_file")
                ext_text = None
                ext_raw = None
                if rel:
                    ext_text, ext_raw = _read_external_closure_original(rel)
                inline = row.get("closure_original")
                if isinstance(inline, str) and inline:
                    if rel and inline != ext_text:
                        raise OSError(f"{name} row #{row.get('id')} has conflicting inline and external closure_original")
                    inline_raw = inline.encode("utf-8")
                    expected_by_index[idx] = inline_raw
                    if len(inline_raw) > CLOSURE_ORIGINAL_INLINE_MAX:
                        digest = hashlib.sha256(inline_raw).hexdigest()[:16]
                        nid = row.get("id") or 0
                        target = folder / f"{nid}-{digest}.md"
                        if target.is_symlink():
                            raise OSError(f"{target} must not be a symlink")
                        if target.exists() and (not target.is_file() or target.read_bytes() != inline_raw):
                            raise OSError(f"verification failed for {target}")
                        to_externalize.add(idx)
                        est_saved += max(0, len(json.dumps(inline, ensure_ascii=False).encode("utf-8")) - 80)
                elif rel:
                    expected_by_index[idx] = ext_raw
            prepared.append((name, path, before_bytes, rows, expected_by_index, to_externalize, est_saved))

        if dry:
            for name, path, before_bytes, rows, expected_by_index, to_externalize, est_saved in prepared:
                stats[name] = {
                    "rows": len(rows),
                    "externalized": len(to_externalize),
                    "before_bytes": before_bytes,
                    "after_bytes": max(0, before_bytes - est_saved),
                }
            return stats

        changed_by_name = {}
        for name, path, before_bytes, rows, expected_by_index, to_externalize, _ in prepared:
            changed = 0
            for idx in sorted(to_externalize):
                if _externalize_closure_original(rows[idx]):
                    changed += 1
            if changed != len(to_externalize):
                raise OSError(f"slim externalization count mismatch for {name}: {changed} != {len(to_externalize)}")
            changed_by_name[name] = changed

        for name, path, before_bytes, rows, expected_by_index, to_externalize, _ in prepared:
            changed = changed_by_name[name]
            if changed:
                _write(rows, name, externalize=False)
            reloaded = _read_locked_strict(name)
            if len(reloaded) != len(rows):
                raise OSError(f"slim verification failed for {name}: row count mismatch ({len(reloaded)} != {len(rows)})")
            if reloaded != rows:
                raise OSError(f"slim integrity verification failed for {name}: row content mismatch")
            for idx in to_externalize:
                if reloaded[idx].get("closure_original") or not reloaded[idx].get("closure_original_file"):
                    raise OSError(f"slim verification failed for {name} row index {idx}: payload not externalized")
            for idx, expected_bytes in expected_by_index.items():
                rel = reloaded[idx].get("closure_original_file")
                if rel:
                    _, actual_bytes = _read_external_closure_original(rel)
                    inline_val = reloaded[idx].get("closure_original")
                    if isinstance(inline_val, str) and inline_val and inline_val.encode("utf-8") != actual_bytes:
                        raise OSError(f"slim verification failed for {name} row index {idx}: conflicting inline and external payload")
                else:
                    inline_val = reloaded[idx].get("closure_original")
                    actual_bytes = inline_val.encode("utf-8") if isinstance(inline_val, str) else None
                if actual_bytes != expected_bytes:
                    raise OSError(f"slim byte verification failed for {name} row index {idx}")
            after_bytes = path.stat().st_size
            stats[name] = {
                "rows": len(reloaded),
                "externalized": changed,
                "before_bytes": before_bytes,
                "after_bytes": after_bytes,
            }
    return stats


def _restore_candidate(nid):
    """Return the same latest record unprune would restore, including auto-pruned rows."""
    with _locked():
        if any(i.get("id") == nid for i in _read_locked()):
            return None
        recs = _read_locked("board-done.jsonl")
    return next((r for r in reversed(recs) if r.get("id") == nid), None)


def unprune(nid):
    """resume 从完成记录找回这个编号最后一条（含已验收完成），先拿回暂停态，再沿原流程恢复。
    保留原编号、帖子和交接信息。返回放回的条目，没有返回 None。"""
    with _locked():
        cur = _read_locked()
        if any(i.get("id") == nid for i in cur):
            return None
        recs = _read_locked("board-done.jsonl")
        k = next((k for k in range(len(recs) - 1, -1, -1) if recs[k].get("id") == nid), None)
        if k is None:
            return None
        prev = recs.pop(k)
        completed = (not prev.get("auto_pruned")) or bool(prev.get("review_accepted_at") or prev.get("closure_final"))
        rec = {x: v for x, v in prev.items() if x not in ("done_at", "auto_pruned", "closure_final", *ARCHIVE_KEYS, *CROSS_CHANNEL_KEYS)}
        # 找回算一次更新（PR #457 审查第 4 条）：resume 接着被 reoccupy 拒绝时条目留在板上暂停着，不能下一条命令又按③收走
        rec["at"] = _now()
        rec["unpruned"] = True
        if completed:
            if _protected(rec) or _closure_receipt(nid) is not None:
                rec['goal_version'] = rec.get('goal_version', 0) + 1
            # #779：完成后的返工仍是原任务；上一轮的完成/交回状态不能带进本轮。
            for key in ("review_accepted_at", "returned_at", "review_rejected"):
                rec.pop(key, None)
            _clear_reviewer(rec)
            rec["status"] = "待接续"
            rec["paused"] = rec["at"]
        _write(recs, "board-done.jsonl")  # 同样的唯一临时名 + 重试（#257；原来所有进程共抢 .tmp）
        _invalidate_whole(cur, nid)
        _write(cur + [rec])
    return rec


def take_back(nid, checked=False, automatic=False):
    """已完成或自动收起的条目拿回板上暂停着，board resume 和 th again 共用。完成后返工先让桥把这件从「已关」
    拿回暂停，桥拒绝就退出、板不动。返回放回的条目；本来就在板上、或没有它的记录返回 None。"""
    if not checked:
        check_task(nid, "resume")
    row = _restore_candidate(nid)
    if not row:
        return None
    if automatic and (row.get("halted") or row.get("user_paused")):
        sys.exit(f'#{nid} 已叫停，先 board resume {nid}')
    if not row.get("auto_pruned"):
        task_state(nid, "paused", "rework", reopen=True)
    return unprune(nid)


def schedule_prune_check(it):
    """暂停时挂两个定时跑 board refresh：PR 合/关满 PRUNE_PR_AFTER、闲置满门槛（③）各一个，没人动板也会收（方案二审第 C 条）。
    不要求条目绑工作区（暂停时 ws 已解绑）；只要有桥和条目所在频道的会话 key（sk），
    没有就跳过，靠每次 board 命令顺带清理兜底。挂失败只写 stderr，不拦 pause。到点晚一分钟跑，免得正好卡在门槛前。"""
    cc, sk = _cc_bin(), it.get("sk")
    if not prune_on() or not cc or not sk or _asking(it):
        return
    command = _timer_command()
    for minutes in sorted({PRUNE_PR_AFTER // 60 + 1, int(prune_idle_after() // 60) + 1}):  # +1：见上「晚一分钟」
        try:
            r = subprocess.run([cc, "timer", "add", "--session-key", sk, "--delay", f"{minutes}m",
                                "--exec", command, "--mute", "--desc", f"检查暂停的任务 #{it['id']} 要不要自动收起"],
                               capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=WS_TIMEOUT)
        except (OSError, subprocess.SubprocessError) as e:
            print(f"board: #{it['id']} 自动收起检查未安排：{e}", file=sys.stderr)
            return
        if r.returncode:
            print(f"board: #{it['id']} 自动收起检查未安排：{r.stderr.strip()[:200]}", file=sys.stderr)


def _say_pruned(out):
    for i, w in out:
        print(f"board: 自动收起 #{i['id']} {i.get('what', '')[:40]}（{w}），board resume {i['id']} 能找回", file=sys.stderr)


def _cc_bin():  # 同 ../lead/later：CC_BIN，否则 PATH 里的 bothouse / cc-connect
    return os.environ.get("CC_BIN") or shutil.which("bothouse") or shutil.which("cc-connect")


def task_state(nid, to, why="", in_workspace_ok=False, reopen=False, archive=False, cross_channel_why=None):
    """#699 D：这件活的状态只归桥（core/team_task_api.go POST /team/task/transition）。done / archive / reject / wait / pause
    先改桥里的状态，再写板；桥没起、或桥拒绝，命令直接报错退出，板一个字不动（设计第 7.1 条）。
    in_workspace_ok：活还在工作区里时桥回 409，由随后的 workspace park 去暂停（停轮、放回在同一次提交里）。
    返回桥回的 JSON（known=false：桥没记过这件，只动板）。"""
    cc = _cc_bin()
    if not cc:
        sys.exit("board: 找不到 bothouse 命令，状态归桥，没改")
    project = os.environ.get("CC_PROJECT", "").strip()
    session = (os.environ.get("CC_SESSION_KEY") or os.environ.get("CC_SESSION") or "").strip()
    args = ([cc, "workspace", "transition", "--board", str(nid), "--to", to]
            + (["--why", why] if why else [])
            + (["--project", project] if project else [])
            + (["--session-key", session] if session else [])
            + (["--reopen"] if reopen else [])
            + (["--archive"] if archive else [])
            + (["--cross-channel", cross_channel_why] if cross_channel_why else []))
    try:
        p = subprocess.run(args, capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=WS_TIMEOUT)
    except (OSError, subprocess.SubprocessError) as e:
        sys.exit(f"board: 桥没回（{e}），#{nid} 的状态没改，板也没动")
    if p.returncode != 0:
        err = (p.stderr or p.stdout).strip()
        if in_workspace_ok and "in a workspace" in err:
            return {"id": nid, "known": True}
        sys.exit(f"board: 桥没改 #{nid} 的状态（{err[:200]}），板也没动")
    try:
        return json.loads(p.stdout or "{}")
    except ValueError:
        return {}


WS_TIMEOUT = 5  # 秒：问桥工作区注册表的上限（本机 socket 调用，正常 1 秒内；桥卡住时不拖住 board 命令）


def _split_short(argv):
    if "--short" in argv:
        k = argv.index("--short")
        if k + 1 >= len(argv):
            sys.exit("--short 后面要写活名（≤20 字），比如 --short 任务板整理")
        return argv[:k] + argv[k + 2:], argv[k + 1]
    return argv, None


def _split_next(argv):
    if "--next" in argv:
        k = argv.index("--next")
        if k + 1 >= len(argv):
            sys.exit("--next 后面要写几点，比如 --next 14:30")
        if os.environ.get("BOARD_LATER") != "1":
            sys.exit("--next 只能由 later 写（它会同时挂定时）：later <编号> 10m \"<到点要做什么>\"")
        return argv[:k] + argv[k + 2:], argv[k + 1]
    return argv, None


# done 后提醒自己还开着的 PR（开了就该合）。只提醒，不阻塞 done；没设仓库、gh 不在、失败、超时都静默跳过。
GH_TIMEOUT = 10  # 秒：gh 走网络，正常 1–3 秒；超时就当没有，不拖慢 done


def open_pr_hint():
    repo = os.environ.get("BOARD_PR_REPO")
    if not repo:
        return None
    try:
        p = subprocess.run(["gh", "pr", "list", "--repo", repo, "--state", "open", "--author", "@me", "--limit", "100",
                            "--json", "number"], capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=GH_TIMEOUT)
        prs = json.loads(p.stdout) if p.returncode == 0 else []
    except (OSError, subprocess.SubprocessError, ValueError):
        return None
    if not prs:
        return None
    return f"还有 {len(prs)} 个 PR 没合：" + " ".join(f"#{x['number']}" for x in prs)


def _split_opt(argv, flag, cmd, label, example=""):
    out, val_out, i = [], None, 0
    while i < len(argv):
        arg = argv[i]
        if arg == flag:
            if i + 1 >= len(argv):
                tail = f"，例如 {example}" if example else ""
                sys.exit(f"board {cmd}: {flag} 必须写明{label}{tail}")
            val = argv[i + 1].strip()
            step = 2
        elif arg.startswith(flag + "="):
            val = arg.split("=", 1)[1].strip()
            step = 1
        else:
            out.append(arg)
            i += 1
            continue
        if not val:
            sys.exit(f"board {cmd}: {flag} {label}不能为空")
        if val_out is not None:
            sys.exit(f"board {cmd}: {flag} 不能重复指定")
        val_out = val
        i += step
    return out, val_out


def _split_cross_channel(argv, cmd="done"):
    return _split_opt(argv, "--cross-channel", cmd, "授权理由", f'board {cmd} 3 0 --cross-channel "授权跨频道清理"' if cmd == "done" else f'board {cmd} 3 "已替代" --cross-channel "授权跨频道清理"')


WRITE_CMDS = ("update", "depends", "kind", "done", "archive", "pause", "backlog", "resume", "reject", "hold", "unhold", "next", "stage", "approve", "compare", "occupy")  # 只能在派活频道改的命令


def main(argv):
    argv, nxt = _split_next(argv)
    argv, short_name = _split_short(argv)
    argv, depends_on = _split_depends(argv)
    cmd = argv[0] if argv else "list"
    if cmd == "deployed-changes":
        if (len(argv) < 4 or not all(re.fullmatch(r"[0-9a-f]{7,40}", rev) for rev in argv[1:3])
                or not all(re.fullmatch(r"[1-9][0-9]*", num) for num in argv[3:])):
            sys.exit("invalid deployment comparison")
        print(json.dumps(deployed_changes(argv[1], argv[2], argv[3:])))
        return
    cross_why = None
    superseded_by = None
    review_target = None
    task_kind = None
    pass_fix_commit = None
    if cmd in ("done", "archive"):
        argv, cross_why = _split_cross_channel(argv, cmd=cmd)
    if cmd in ("accepted", "done"):
        argv, pass_fix_commit = _split_opt(argv, "--fix-commit", cmd, "修复提交", f"board {cmd} 10 --fix-commit abc1234")
    if cmd in ("archive", "update"):
        argv, superseded_by = _split_opt(argv, "--superseded-by", cmd, "替代编号或依据", f'board {cmd} 3 "已由新方案替代" --superseded-by "#10"')
    if cmd in ("add", "kind"):
        argv, review_target = _split_opt(argv, "--review-target", cmd, "被复审编号", 'board kind 10 review --review-target "#5"' if cmd == "kind" else 'board add "非作者只读复审" "-" "排队" "待接手" --short "复审10" --review-target "#10"')
    if cmd == "add":
        argv, task_kind = _split_opt(argv, "--kind", cmd, "任务类型(review|task)", 'board add "修复阻塞" "-" "排队" "待接手" --short "修阻塞" --kind task')
    rf_drift = False
    rf_by = rf_commit = rf_orig = rf_note = rf_limit = None
    rr_reset = False
    if cmd == "review-fix":
        rf_drift = "--drift" in argv[1:]
        if rf_drift:
            argv = [argv[0]] + [a for a in argv[1:] if a != "--drift"]
        argv, rf_by = _split_opt(argv, "--by", cmd, "复审人", 'board review-fix 10 --by reviewer --commit abc1234')
        argv, rf_commit = _split_opt(argv, "--commit", cmd, "修复提交", 'board review-fix 10 --by reviewer --commit abc1234')
        argv, rf_orig = _split_opt(argv, "--original-author", cmd, "原作者", 'board review-fix 10 --by reviewer --commit abc1234 --original-author author')
        argv, rf_note = _split_opt(argv, "--note", cmd, "说明摘要", 'board review-fix 10 --by reviewer --commit abc1234 --note "修复边界条件"')
        argv, rf_limit = _split_opt(argv, "--limit", cmd, "互换上限", 'board review-fix 10 --by reviewer --commit abc1234 --limit 2')
    elif cmd == "review-resolve":
        rr_reset = "--reset-count" in argv[1:]
        if rr_reset:
            argv = [argv[0]] + [a for a in argv[1:] if a != "--reset-count"]
        argv, rf_note = _split_opt(argv, "--note", cmd, "拍板结论", 'board review-resolve 10 --note "按原方案继续"')
        argv, rf_by = _split_opt(argv, "--by", cmd, "拍板人", 'board review-resolve 10 --note "按原方案继续" --by lead')
    if cmd not in ("refresh", "prune", "done", "accepted", "archive", "slim", "unslim"):  # 每个命令顺带收一次（不查 gh，不拖慢命令）；这次要操作的编号先不收
        # 这次点到的编号全都不收：board backlog 1 2 3 一次挪几条时，别把后面那几条先收进完成记录
        ids = {int(x.lstrip("#")) for x in argv[1:] if x.lstrip("#").isdigit()}
        _say_pruned(auto_prune(check_pr=False, skip=ids))
    if cmd in WRITE_CMDS or cmd == 'goal-handoff':  # 别的频道派的活，这里不改（#836）
        refuse_foreign(
            [x for x in argv[1:] if x.lstrip("#").isdigit()][:None if cmd in ("backlog", "hold") else 1],
            allow_cross_channel=(cmd in ("done", "archive") and bool(cross_why)),
        )
    try:
        if cmd in ("list", "ls") and argv[1:] in ([], ["--all"]):
            print("\n".join(lines(argv[1:] == ["--all"])) or "（任务板是空的）")
        elif cmd == "add" and len(argv) == 5:
            if not (short_name or "").strip() or len(short_name.strip()) > SHORT_RUNES:
                sys.exit(f"不加：要写 --short 活名（≤{SHORT_RUNES} 字，任务帖标题和置顶任务表上显示的名字，写用户一眼认得出的一句话），不再从任务句截字")
            why = _lookback_reason(*argv[1:4])
            if why:
                sys.exit(f"不加：{why}。用完成通知，或在原条目上 board update / later <编号>")
            nid = add(*argv[1:5], nxt=nxt, short_name=short_name, depends_on=depends_on, review_target=review_target, task_kind=task_kind)
            print(f"#{nid}")
        elif cmd == 'goal-handoff' and len(argv) == 4:
            goal_handoff(int(argv[1].lstrip('#')), argv[2].strip(), argv[3])
            print(f'目标负责人 {argv[2]}')
        elif cmd == "depends" and len(argv) == 3:
            nid = int(argv[1].lstrip("#"))
            deps = [] if argv[2].strip().lower() == "none" else _parse_depends(argv[2])
            if not set_depends(nid, deps):
                sys.exit(f"没有 #{nid}，先跑 board 看编号")
            print(f"#{nid} 前置：" + ("、".join(f"#{d}" for d in deps) or "无"))
        elif cmd == "kind" and len(argv) == 3:
            nid = int(argv[1].lstrip("#"))
            hit = set_kind(nid, argv[2], review_target=review_target)
            if hit is None:
                sys.exit(f"没有 #{nid}，先跑 board 看编号")
            print(f"#{nid} 类型：{hit['task_kind']}" + (f"（目标 #{hit['review_target']}）" if hit.get("review_target") else ""))
        elif cmd == "goal" and len(argv) == 2 and argv[1].strip():
            # board goal "<用户原话>" --short 名 [--depends-on 当前一步]：给已经在做的长程目标补挂目标条目（#2475）
            if not (short_name or "").strip() or len(short_name.strip()) > SHORT_RUNES:
                sys.exit(f"不加：要写 --short 目标名（≤{SHORT_RUNES} 字）")
            if depends_on and len(depends_on) != 1:
                sys.exit("目标只挂当前一步：--depends-on 写一个编号")
            gid = add_goal(argv[1], short_name, step=depends_on[0] if depends_on else None)
            print(f"#{gid} 长程目标" + (f"，当前一步 #{depends_on[0]}：它收口桥就叫主角色派下一步" if depends_on else
                                    "：下一步交活写 th give --goal " + str(gid)))
        elif cmd == "move" and len(argv) >= 4 and argv[2] == "--to":
            nid = int(argv[1].lstrip("#"))
            refuse_foreign([nid], "board move")  # 只在它现在的归属频道里改
            r = move(nid, argv[3], " ".join(argv[4:]))
            if r is None:
                sys.exit(f"没有 #{nid}")
            print(f"#{nid} 归属：{r[0] or '（没记）'} → {r[1]}")
        elif cmd == "backfill-owner" and len(argv) in (1, 2):
            apply = argv[1:] == ["--apply"]
            rows = backfill_owner(apply)
            for nid, got in rows:
                print(f"#{nid} → {got or '归属未知'}")
            print(f"{'已补' if apply else '预演（加 --apply 才写）'}：{len(rows)} 条没记归属")
        elif cmd == "next" and len(argv) in (3, 4):
            if os.environ.get("BOARD_LATER") != "1":
                sys.exit("「下次看」只能由 later 写（它会同时挂定时）：later <编号> 10m \"<到点要做什么>\"")
            nid = int(argv[1].lstrip("#"))
            if len(argv) == 4 and argv[2] == "--restore":
                r = set_next(nid, restore=json.loads(argv[3]))
            elif len(argv) == 3 and re.fullmatch(r"\d\d:\d\d", argv[2]):
                try:
                    r = set_next(nid, argv[2])
                except LaterLimit as e:
                    sys.exit(f"later：#{nid} 这 24 小时已挂 {e.args[0]} 次，不再挂。在等外部的就 board pause {nid} \"等…\"，"
                             "有消息再接；真要接着盯，交给主角色定。")
            else:
                sys.exit("用法：board next <编号> <几点如 14:30> | board next <编号> --restore '<JSON>'")
            if r is None:
                sys.exit(f"没有 #{nid}：later 只能挂在任务板已有的条目上，先 board add 正经条目（事情、分支/PR/路径、状态、谁）")
            print(json.dumps(r[0], ensure_ascii=False))
            print(str(r[1]).replace("\n", " "))
        elif cmd == "update" and 3 <= len(argv) <= 5:
            nid = int(argv[1].lstrip("#"))
            cur = next((i for i in items() if i["id"] == nid), None)
            m = WS_NAME_RE.match(argv[4]) if len(argv) > 4 and argv[4] else None
            back = None  # 「谁」改回某个工作区（不是它眼下绑的那个）：先向桥收回，归别人就拒绝
            same = False  # 新「谁」点名的就是眼下绑的工作区：不收回、不解绑（#1111）
            if cur and m and not cur.get("paused") and argv[4] != cur.get("who") and cur.get("chat") and _cc_bin():
                try:
                    back = _ws_id_by_name(_cc_bin(), cur["chat"], m.group(1))
                except ValueError as e:
                    sys.exit(f"#{nid} {e}，板子和工作区绑定未改")
                if not back:
                    sys.exit(f"#{nid} 查询未找到{m.group(1)}，板子和工作区绑定未改")
                if back and back == cur.get("ws"):
                    back, same = None, True
                why = reoccupy(cur, back) if back else None
                if why:
                    _refuse(nid, why)
            before = update(nid, argv[2], *argv[3:5], nxt=nxt, same_ws=same, superseded_by=superseded_by)
            if before and back:
                rebind(nid, back)
            if not before:
                sys.exit(f"没有 #{argv[1].lstrip('#')}，先跑 board 看编号")
            print("已更新")
            if before.get("ws") and not any(i["id"] == nid and i.get("ws") == before["ws"] for i in items()):
                freed = park_workspace(before)  # 「谁」改走了：它在工作区的那件交接放回桥
                if freed:
                    print("工作区已放回池子，会话已清")
        elif cmd == "pr" and len(argv) == 4 and argv[3] in ("no-deploy", "deploy"):
            bind_pr(int(argv[1].lstrip("#")), argv[2], argv[3] == "no-deploy")
            print("已绑定 PR 与部署范围；合并不代表验收")
        elif cmd == "merged" and len(argv) == 1:
            reconcile_merged_prs()
        elif cmd == "deployed" and len(argv) >= 2 and re.fullmatch(r"[0-9a-f]{7,40}", argv[1]):
            got = mark_deployed(argv[1], [int(x.lstrip("#")) for x in argv[2:]])
            print("转待上线验收：" + ("、".join(f"#{n}" for n in got) if got else "没有已含在这次部署里的等发布条目"))
        elif cmd == "tier" and len(argv) == 3 and argv[2] in REVIEW_TIERS:
            if not set_tier(int(argv[1].lstrip("#")), argv[2]):
                sys.exit("条目不存在，未改档位")
            print("已改验收档位：" + REVIEW_TIERS[argv[2]])
        elif cmd in ("stage", "approve", "compare", "deliver"):
            sys.modules.setdefault("board", sys.modules[__name__])  # 本文件当脚本跑时，deliver 里的 import board 拿到的就是这一份
            import deliver  # 用到才载：gate 进程 import board 时不需要它（sync_gate.sh 不拷）
            print(deliver.cli(cmd, argv[1:]))
        elif cmd == "returned" and len(argv) in (3, 4, 6):
            if not returned(int(argv[1].lstrip("#")), *argv[2:]):
                sys.exit("条目不存在，未登记交回")
            print("已交回待验收")
        elif cmd == "review-fix":
            if len(argv) != 2:
                sys.exit('用法：board review-fix <编号> --by <复审人> [--commit <提交>] [--original-author <原作者>] [--note "<摘要>"] [--drift] [--limit <上限>]')
            nid = int(argv[1].lstrip("#"))
            refuse_foreign([nid], "board review-fix")
            limit_val = None
            if rf_limit is not None:
                try:
                    limit_val = int(rf_limit)
                except ValueError:
                    sys.exit(f"board review-fix: --limit 必须是正整数（收到 {rf_limit!r}）")
            try:
                res = review_fix(nid, by=rf_by, commit=rf_commit, original_author=rf_orig, note=rf_note, drift=rf_drift, limit=limit_val)
            except ValueError as e:
                sys.exit(str(e))
            if res is None:
                sys.exit(f"没有 #{nid}，先跑 board 看编号")
            target_part = f"（目标 #{res['target_id']}）" if res.get("target_id") and res["target_id"] != nid else ""
            if res["outcome"] == "escalated":
                print(f"#{nid}{target_part} 已升级待拍板（{res['reason']}）：{res['item'].get('swap_note', '')}")
            else:
                print(f"#{nid}{target_part} 已登记复审修复并互换身份（第 {res['swap_count']} 次）：待 {res['verifier']} 核验增量 {res['item'].get('fix_commit', '')}")
        elif cmd == "review-resolve":
            if len(argv) != 2:
                sys.exit('用法：board review-resolve <编号> --note "<拍板结论>" [--by <拍板人>] [--reset-count]')
            nid = int(argv[1].lstrip("#"))
            refuse_foreign([nid], "board review-resolve")
            try:
                res = review_resolve(nid, note=rf_note, by=rf_by, reset_count=rr_reset)
            except ValueError as e:
                sys.exit(str(e))
            if res is None:
                sys.exit(f"没有 #{nid}，先跑 board 看编号")
            print(f"#{res['target_id']} 已由 {res['by']} 拍板解除升级（resolved），保留防自审约束")
        elif cmd == "reject" and len(argv) in (3, 4) and argv[2].strip() and argv[3:] in ([], ["--user-change"]):
            user_change = bool(argv[3:])
            if any(i["id"] == int(argv[1].lstrip("#")) and i.get("returned_at") for i in _read()):
                task_state(int(argv[1].lstrip("#")), "paused", ("user change: " if user_change else "rejected: ") + argv[2].strip()[:100])
            got = reject(int(argv[1].lstrip("#")), argv[2].strip(), user_change)
            if not got:
                sys.exit("条目不在待验收状态，未退回")
            if user_change:
                print("已记录用户新要求（不算验收退回）；用 th again <编号> \"<要求>\" 续办")
                return
            if got in ("same", "stale"):
                print(ask_file(int(argv[1].lstrip("#"))).read_text(encoding="utf-8").strip())
            elif got == "reroute":
                print(f"第二次起退回、理由不同：不问用户，「{REROUTE_WHY}」——用 th again <编号> \"<问题>\" 接着做，可在话里缩小范围；"
                      "疑似重复返工时暂停交主角色复核")
            else:
                print("已记录退回问题；用 th again <编号> \"<问题>\" 续办")
        elif cmd == "accepted" and len(argv) == 2:
            # 主角色放行了交回的汇报（th ok，桥 team_report_accept_api.go）：那就是验收，当场收口。
            # 不收口时任务留在「已交回待验收」，几小时后「没人验收」再叫主角色验一遍，它拿 GitHub
            # 最新代码对旧报告，把已交付的活退回重做（agentm #35 11-10 07:16）。返工次数 = 退回轮数。
            nid = int(argv[1].lstrip("#"))
            hit = next((i for i in _read() if i["id"] == nid), None)
            if hit is None:
                print("不在板上（已收口），不用再收")
            elif unreturned_in_workspace(hit):
                sys.exit(NO_SILENT_DONE.format(nid=nid))
            else:
                rounds = hit.get("reject_reasons") or []
                ended = done(nid, len(rounds), ("；".join(rounds)[:200] or None), transition='accepted', fix_commit=pass_fix_commit)
                print("已验收收口" if ended else "不在板上（已收口），不用再收")
                if ended:
                    _park_done(ended)
        elif cmd == "done" and 2 <= len(argv) <= 4:
            # 返工次数必填、>0 时原因必填：不填就没法统计哪条规矩起了作用（board rework 汇总里的「未填」）
            nid = int(argv[1].lstrip("#"))
            if len(argv) < 3:
                sys.exit("要写返工次数：board done <编号> <返工次数> [原因]，没返工写 0，比如 board done 3 0")
            rework = int(argv[2])
            if rework < 0:
                sys.exit("返工次数要是 0 或正整数，比如 board done 3 1 \"没先读现有实现\"")
            why = argv[3].strip() if len(argv) > 3 else ""
            if rework > 0 and not why:
                sys.exit(f"返工 {rework} 次要写原因，比如 board done {nid} {rework} \"没先读现有实现\"")
            hit = next((i for i in _read() if i["id"] == nid), None)
            if hit is None:
                sys.exit(f"没有 #{argv[1].lstrip('#')}，先跑 board 看编号")
            if unreturned_in_workspace(hit):
                sys.exit(NO_SILENT_DONE.format(nid=nid))
            state_why = (f"{why}（跨频道：{cross_why}）" if why else f"跨频道：{cross_why}") if cross_why else why
            ended = done(nid, rework, why or None, cross_channel_why=cross_why, transition=state_why, fix_commit=pass_fix_commit)
            if not ended:
                sys.exit(f"没有 #{argv[1].lstrip('#')}，先跑 board 看编号")
            print("已结束")
            _park_done(ended)
            hint = open_pr_hint()
            if hint:
                print(hint)
        elif cmd == "archive":
            if len(argv) != 3:
                sys.exit('用法：board archive <编号> "<理由>" [--superseded-by <替代编号或依据>] [--cross-channel "<授权理由>"]')
            nid = int(argv[1].lstrip("#"))
            ended = archive(nid, argv[2], superseded_by=superseded_by, cross_channel_why=cross_why, transition=True)
            if not ended:
                sys.exit(f"没有 #{nid}，先跑 board 看编号")
            print("已归档")
            _park_done(ended)
        elif cmd == "backlog" and len(argv) == 1:
            print("\n".join(backlog_lines()) or "（没有待办）")
        elif cmd == "backlog" and len(argv) >= 2:
            rest, why = argv[1:], None
            if "--why" in rest:
                k = rest.index("--why")
                if k + 1 >= len(rest):
                    sys.exit("用法：board backlog <编号...> [--why 原因]")
                why, rest = rest[k + 1], rest[:k] + rest[k + 2:]
            if not rest:
                sys.exit("用法：board backlog <编号...> [--why 原因]")
            moved, missing = [], []
            for nid in [int(x.lstrip("#")) for x in rest]:
                hit = backlog(nid, why)
                if not hit:
                    missing.append(nid)
                    continue
                moved.append(nid)
                if not hit.get("step_pending") and os.path.isfile(hit.get("where") or ""):  # 工作区已接手才写进交接，工作区读得到
                    append_forward(hit["where"], f"{_now()} 挪进待办（#{nid}）{'：' + hit['backlog_why'] if hit.get('backlog_why') else ''}。"
                                                 "停手，不要再起后台命令，正在跑的停掉；上面更早的「接着做」作废，等主频道恢复再做。")
                # 同 pause：在别处下的命令连那一轮一起停；在那个工作区里自己下的不打断（会把正在跑的这一轮掐掉）
                freed = park_workspace(hit, stop=not _in_own_workspace(hit))
                if freed is not None:
                    print(f"#{nid} 工作区已放回池子，会话已清" if freed else f"#{nid} 工作区里还有别的活，先不放回")
            if missing:
                print(f"没有 #{'、#'.join(str(n) for n in missing)}，先跑 board 看编号", file=sys.stderr)
            if moved:
                print("已挪进待办：" + "、".join(f"#{n}" for n in moved) + "（board backlog 看，board resume <编号> 恢复）")
            if missing:
                sys.exit(1)
        elif cmd == "pause" and 2 <= len(argv) <= 3:
            nid = int(argv[1].lstrip("#"))
            why = argv[2] if len(argv) > 2 else None
            if next((i for i in _read() if i["id"] == nid), None) is None:
                sys.exit(f"没有 #{nid}，先跑 board 看编号")
            if not pause_conclusion_ok(why):
                sys.exit(PAUSE_HINT)
            req = self_pause(nid, why)
            if req:
                # 工作区在自己那一轮里 pause 自己：当场放回会清会话、把这一轮连同要写的 [report] 一起掐掉，
                # 暂停的条目又会让桥把交回扣在工作区（agentm #26，11-09）。改成记一笔「要停手」，不放回：
                # 这一轮照常写 [report] 交回，桥收到后放回工作区；没写，桥叫它补交，补不上就把最后一段话转给主角色。
                print(f"已记停手（#{nid}）：工作区里不自己暂停。把 [report] #{nid} 写进草稿文件，"
                      "说做到哪、卡在哪、要谁定，跑 th back --id {nid} --file <草稿文件> 交回；交回后桥自动放回工作区。")
                return
            before = next((i for i in _read() if i["id"] == nid), None)
            if not before:
                sys.exit(f"没有 #{nid}，先跑 board 看编号")
            # 若条目绑了工作区，暂停时连同工作区正在跑的一轮一起打断并放回（stop=True）。
            # 根因修复（#2086）：放回失败不得吞错，必须阻断并报错，确保未放回时不落盘 paused。
            freed = None
            if before.get("ws"):
                try:
                    freed = park_workspace(before, stop=True, raise_on_err=True)
                except RuntimeError as e:
                    sys.exit(f"工作区放回失败（{e}），未暂停；请重试 board pause")
            task_state(nid, "paused", why, in_workspace_ok=True)
            hit = pause(nid, why, ordered=True)
            if not hit:
                sys.exit(f"没有 #{nid}，先跑 board 看编号")
            print("已暂停")
            if not hit.get("step_pending") and os.path.isfile(hit.get("where") or ""):  # 工作区已接手才写进交接的转交结果节，工作区读得到
                append_forward(hit["where"], f"{_now()} 已暂停（#{nid}）{'：' + hit['pause_why'] if hit.get('pause_why') else ''}。"
                                             "停手，不要再起后台命令，正在跑的停掉；上面更早的「接着做」作废，等主频道恢复再做。")
            schedule_prune_check(hit)
            if freed is not None:
                print("工作区已放回池子，会话已清" if freed else "工作区里还有别的活，先不放回")
        elif cmd == "ask" and len(argv) == 2:
            # 工作区发了 [ask]（桥调，core/team_workspace_one.go endWorkspaceTask）：条目记「等你」，工作区放回池子、清会话，
            # 不打断这一轮；用户答复后 th again 找空工作区接着做（用户 2026-10-28 批第 3 条）
            nid = int(argv[1].lstrip("#"))
            hit = pause(nid, ASK_WHY)
            if not hit:
                sys.exit(f"没有 #{nid}，先跑 board 看编号")
            print("已记等你")
            if os.path.isfile(hit.get("where") or ""):
                append_forward(hit["where"], f"{_now()} 已提问、等用户答复（#{nid}）：工作区已放回，答复到了会另交一个空工作区接着做。")
            freed = park_workspace(hit)
            if freed is not None:
                print("工作区已放回池子，会话已清" if freed else "工作区里还有别的活，先不放回")
        elif cmd == "watch-pr" and len(argv) == 3:
            ok = watch_pr(int(argv[1].lstrip("#")), argv[2].strip())
            if ok is None:
                sys.exit(f"没有 #{argv[1].lstrip('#')}，先跑 board 看编号")
            if not ok:
                sys.exit("要完整的合并请求链接：https://github.com/<owner>/<repo>/pull/<编号>")
            print("已记：暂停在等外部时盯这个合并请求")
        elif cmd == "main-red" and len(argv) == 1:
            for line in main_red():
                print(line)
        elif cmd == "pr-events" and len(argv) == 1:
            for nid, n in pr_events():
                print(f"#{nid} 合并请求有新动静 {n} 条，交回工作区")
        elif cmd == "wait" and len(argv) >= 4:
            # 工作区 [report] 写了「等外部：…」（桥调，core/team_wait_external.go）：外部条件卡住（没空卡、等 CI、等对方），
            # 第 4 个参数起是交回正文里的合并请求链接，暂停期间盯它们（pr_events）。
            # 条目记「等外部」并带 wait_until，工作区放回池子、撤兜底；看门不再叫醒，到点桥 th again 接着做
            # （用户 11-09「没卡导致不断重复跑」→「修」）。
            raw_min = int(argv[3])
            event_only = raw_min <= 0  # 0 = 只等事件（#2052）：写了 #编号/合并请求、没约时间，桥不在到点重试，等事件叫醒
            nid, minutes = int(argv[1].lstrip("#")), max(1, raw_min)
            if any(i["id"] == nid for i in _read()):
                task_state(nid, "paused", WAIT_EXT + argv[2].strip()[:100], in_workspace_ok=True)
            hit = wait_external(nid, argv[2].strip(), minutes, argv[4:], event_only=event_only)
            if not hit:
                sys.exit(f"没有 #{nid}，先跑 board 看编号")
            if wait_kind_of(hit) != 'external':
                print('已记内部暂停，待原派出人接续')
            elif hit.get('wait_news'):
                print('等待条件已更新，已排入接续')
            else:
                print("已记等外部，只等事件叫醒（不排到点重试）" if event_only else f"已记等外部，{minutes} 分钟后接着做")
            freed = park_workspace(hit)
            if freed is not None:
                print("工作区已放回池子，会话已清" if freed else "工作区里还有别的活，先不放回")
        elif cmd == "wait-stop" and len(argv) == 3:
            # 等外部到点重试是配置错（th again 退出码 3），再试也一样：停重试，条目留暂停（#1972）
            if not wait_stop(int(argv[1].lstrip("#")), argv[2].strip()):
                sys.exit(f"没有 #{argv[1]}，先跑 board 看编号")
            print("已停到点重试，等人说接着做")
        elif cmd == "resume" and len(argv) == 2:
            nid = int(argv[1].lstrip("#"))
            check_task(nid, "resume")
            restored = take_back(nid, checked=True)  # 自动收起或已完成的：先拿回暂停态，再照常恢复
            if restored:
                print(f"#{nid} 已从{'完成记录' if restored.get('status') == '待接续' else '自动收起'}里找回")
            cur = next((i for i in items() if i["id"] == nid), None)
            in_queue = queued(nid)
            back = cur.get("ws_was") if not in_queue and cur and (cur.get("paused") or cur.get("backlog")) and WS_NAME_RE.match(cur.get("who") or "") else None
            why = reoccupy(cur, back) if back else None
            if why:
                _refuse(nid, why)
            r = resume(nid, checked=True)
            if r and back and cur.get("chat") and _cc_bin():
                rebind(nid, back)
            if r is None:
                sys.exit(f"没有 #{nid}，先跑 board 看编号")
            print("已恢复" if r else f"#{nid} 没在暂停")
        elif cmd == "link" and len(argv) == 3:
            nid = int(argv[1].lstrip("#"))
            try:
                ok = link(nid, argv[2].strip())
            except ValueError:
                sys.exit("卡片链接要是 https://discord.com/channels/<服务器>/<频道>/<消息>")
            if not ok:
                sys.exit(f"没有 #{nid}，先跑 board 看编号")
            print("已挂卡")
        elif cmd == "post" and len(argv) == 3:
            nid = int(argv[1].lstrip("#"))
            try:
                ok = link(nid, argv[2].strip(), "post")
            except ValueError:
                sys.exit("帖子链接要是 https://discord.com/channels/<服务器>/<帖子>/<首楼消息>")
            if not ok:
                sys.exit(f"没有 #{nid}，先跑 board 看编号")
            print("已挂帖子")
        elif cmd == "refresh" and len(argv) == 1:
            _say_pruned(auto_prune())
        elif cmd == "slim" and argv[1:] in ([], ["--dry-run"]):
            dry = argv[1:] == ["--dry-run"]
            stats = slim(dry=dry)
            for name in ("board.jsonl", "board-done.jsonl"):
                st = stats[name]
                verb = "预计外置" if dry else "已外置"
                print(f"{name}: {verb} {st['externalized']}/{st['rows']} 条，{st['before_bytes']:,} -> {st['after_bytes']:,} bytes")
        elif cmd == "unslim" and argv[1:] in ([], ["--dry-run"]):
            dry = argv[1:] == ["--dry-run"]
            stats = unslim(dry=dry)
            for name in ("board.jsonl", "board-done.jsonl"):
                st = stats[name]
                verb = "预计还原" if dry else "已还原"
                print(f"{name}: {verb} {st['restored']}/{st['rows']} 条（剩余外置 {st['remaining_external']}），{st['before_bytes']:,} -> {st['after_bytes']:,} bytes")
        elif cmd == "prune" and argv[1:2] in (["--off"], ["--on"], ["--idle"]):
            on, h = {"--off": False, "--on": True}.get(argv[1]), None
            if argv[1] == "--idle":
                try:
                    h = float(argv[2].lower().rstrip("h")) if len(argv) == 3 else 0
                except ValueError:
                    h = 0
                if not h > 0:
                    sys.exit("--idle 后面写小时数，比如 board prune --idle 24")
            elif len(argv) != 2:
                sys.exit("用法：board prune --off | --on | --idle <小时>")
            c = set_prune_conf(on, h)
            print(f"自动收起：{'开' if c['on'] else '关'}，闲置门槛 {c['idle_hours']:g} 小时（整块板子生效）")
        elif cmd == "prune" and argv[1:] in ([], ["--dry-run"], ["--suggest"]):
            if argv[1:] == ["--suggest"]:
                out = prune_suggestions()
                for i, w in out:
                    print(f"建议核实 #{i['id']} {i.get('what', '')}（{w}）")
                if not out:
                    print("没有待人工核实的历史旧卡建议")
            else:
                dry = argv[1:] == ["--dry-run"]
                out = auto_prune(dry=dry)
                for i, w in out:
                    print(f"{'会收' if dry else '已收起'} #{i['id']} {i.get('what', '')}（{w}）")
                if not out:
                    print("没有要收起的条目" if prune_on() else "自动收起已关（board prune --on 打开）")
        elif cmd in ("hold", "unhold"):
            rest, opt, landed = argv[1:], None, None
            if cmd == "unhold" and "--landed" in rest:  # --landed <提交>：已随它上线、没交接可续，转待上线验收（#2095）
                k = rest.index("--landed")
                if k + 1 >= len(rest) or not re.fullmatch(r"[0-9a-f]{7,40}", rest[k + 1]):
                    sys.exit("用法：board unhold [编号...] [--at 标记时刻] [--landed <提交>]")
                landed, rest = rest[k + 1], rest[:k] + rest[k + 2:]
            flag = "--why" if cmd == "hold" else "--at"  # --at：桥续办时只撤它看到的那次标记
            if flag in rest:
                k = rest.index(flag)
                if k + 1 >= len(rest):
                    sys.exit("用法：board hold [编号...] [--why 原因] ｜ board unhold [编号...] [--at 标记时刻]")
                opt, rest = rest[k + 1], rest[:k] + rest[k + 2:]
            nids = [int(x.lstrip("#")) for x in rest]
            got = hold(nids, opt) if cmd == "hold" else unhold(nids, opt, landed)
            word = "为发布暂停" if cmd == "hold" else "去掉为发布暂停"
            print(f"{word}：" + ("、".join(f"#{n}" for n in got) if got else "没有符合的条目"))
        elif cmd == "occupy" and len(argv) == 3 and argv[2] == "--off":
            o = release(int(argv[1].lstrip("#")))
            print(f"#{argv[1].lstrip('#')} 的占用已撤（{o['machine']}）" if o else f"#{argv[1].lstrip('#')} 没有登记占用")
        elif cmd == "occupy" and len(argv) in (4, 5):
            nid, until = int(argv[1].lstrip("#")), parse_until(argv[3])
            if until is None:
                sys.exit(f"几点必关写 HH:MM 或 MM-DD HH:MM，收到的是「{argv[3]}」")
            ok, msg = occupy(nid, argv[2].strip(), until, argv[4] if len(argv) == 5 else "")
            if not ok:
                sys.exit(f"不登：{msg}" + ("；同一台机器一件活一个主，等它关了或让它的主 board occupy <编号> --off" if "占着" in msg else ""))
            print(f"#{nid} 占用 {argv[2].strip()} 到 {time.strftime('%m-%d %H:%M', time.localtime(until))}。{msg}")
        elif cmd == "keep-running" and argv[1:] in ([], ["on"], ["off"], ["default"]):
            chat, c = keep_running({"on": True, "off": False, "default": "default"}.get(argv[1]) if len(argv) == 2 else None)
            state = "跟主角色项目的 keep_running（默认开）" if c is None else ("开（" + c.get("since", "") + " 起）" if c.get("on", True) else "关")
            print(f"{chat} 持续推进：{state}；开着时活都做完或都停了 20 分钟，桥叫主角色一轮续派或收工，只叫一次")
        elif cmd == "rework" and len(argv) <= 2:
            print(rework_report(int(argv[1]) if len(argv) > 1 else REWORK_DAYS))
        else:
            sys.exit(__doc__.split("用法：", 1)[1].rstrip())
    except ValueError:
        sys.exit("编号、返工次数、天数要是数字，比如 board done 3 1 \"原因\"")


if __name__ == "__main__":
    main(sys.argv[1:])
