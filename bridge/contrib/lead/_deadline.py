"""定时+事件触发的统一规则（#2470）：后台命令（bgrun）和回看（later）都从这里取时间，不各写一套。

用户 12-07「老喜欢1个小时起步，实际3分钟，太慢了，并且定时巡查如果他返回了，到点依然在巡查，
这个应该自动延后，我希望定时+事件触发结合，并且能吸取社区上的优秀经验」。

照的做法：
- Temporal 活动的 heartbeat timeout：计时从「上一次心跳」算起，有心跳就往后推，超时只说明这段时间没动静。
  https://docs.temporal.io/encyclopedia/detecting-activity-failures#heartbeat-timeout
- systemd 看门狗：服务定期喂狗（sd_notify WATCHDOG=1）就重置计时，到点没喂才处理。
  https://www.freedesktop.org/software/systemd/man/latest/systemd.service.html#WatchdogSec=
- 还在推进就按倍数往后延：Temporal 重试策略的 backoffCoefficient，默认 2。
  https://docs.temporal.io/encyclopedia/retry-policies
本地不同处：到点只叫醒负责人看一眼，不自动催、不杀、不暂停（交接原文）。

规则：
1. 第一次检查 = 起命令的模型报的预计用时（bgrun --eta <分钟>）；没报就用同类命令最近几次成功用时的中位数 × 1.5，
   没有同类历史用 5 分钟。都夹在 3 到 30 分钟之间；跑着跑着发现估错了，bgrun eta <运行号> <分钟> 再报一次改，
   从改的那一刻重新算（用户 12-07「让模型按预估时间…不超过30分钟，最短3分钟，设置巡查时间，后续可以改」）。
2. 每次检查后间隔翻倍，翻到 10 分钟为止。这段时间里有动静（有新输出、任务板有新事件）就不出声。
3. 结束（命令退出、任务交回或收口）就不再检查。
"""
import re
import shlex
import time
from pathlib import Path

# 没有同类历史时的第一次检查。来源：交接「没有历史就用几分钟的短默认」；实测本机 1267 次 bgrun 用时中位 5.0 分钟（12-07）。
FIRST_DEFAULT = 300
# 第一次检查的下限、上限，秒。来源：用户 12-07「不超过30分钟，最短3分钟」。
CHECK_MIN = 180
CHECK_MAX = 1800
# 中位数放宽的倍数：同类下一次有 84% 在第一次检查前跑完（×1.0 时 50%，×2.0 时 91%，交接「再放宽一点」）。
# 来源：实测回放本机 bgrun 历史（notes/runs/2470/replay.txt），取同类最近 5 次中位
SLACK = 1.5
# 取最近几次。来源：交接「取最近几次」；同一回放里取 3/5/8 次差别在 3 个点以内，取中间。
HISTORY = 5
# 往后延的倍数。来源：Temporal 重试策略 backoffCoefficient 默认 2（见文件头链接）。
BACKOFF = 2
# 翻倍到这么长就不再翻。来源：沿用原 bgrun 卡住窗口 STALL_WINDOW 和桥十分钟看门（core watchCheckAfterDefault）。
INTERVAL_CAP = 600
# 回看到点时离上一次事件差这么一点就算满了，不为几十秒再挂一次。来源：沿用 board.py NEXT_GRACE（定时到点最多晚 59 秒）。
GRACE = 60

SHELLS = {"sh", "bash", "zsh"}
# 套在命令外面、不说明命令是什么的壳：名字 → 选项之后还要跳过的参数个数
WRAPPERS = {"env": 0, "nohup": 0, "nice": 0, "time": 0, "caffeinate": 0, "exec": 0,
            "timeout": 1, "gtimeout": 1, "testrun": 1}
ASSIGN = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*=")
# sh -c 里不说明命令是什么的段：换目录、设变量、打印、收尾、等一会儿
FILLER = re.compile(r"^(?:cd|export|set|source|echo|printf|exit|true|false|sleep|:)(?:\s|$)|^\.\s|^[A-Za-z_][A-Za-z0-9_]*=\S*$")


def _words(segment):
    try:
        return shlex.split(segment)
    except ValueError:
        return segment.split()


def signature(command):
    """同类命令的名字：程序名 + 第一个非选项参数（路径只留文件名）。
    sh -c 'cd x && FOO=1 python3 -I run.py --n 3; echo exit=$?' → 「python3 run.py」；go test ./... → 「go test」。"""
    words = list(command)
    if len(words) >= 3 and Path(words[0]).name in SHELLS and words[1] in ("-c", "-lc"):
        parts = [p.strip() for p in re.split(r"&&|\|\||;|\||\n", words[2]) if p.strip()]
        parts = [p for p in parts if not FILLER.match(p)] or parts
        words = _words(parts[0]) if parts else []
    while words:
        head = Path(words[0]).name
        if ASSIGN.match(words[0]):
            words = words[1:]
        elif head == "perl" and len(words) > 3 and words[1] == "-e" and "alarm" in words[2]:
            words = words[4:]  # perl -e 'alarm shift; exec @ARGV' <秒> <命令…>
        elif head in WRAPPERS:
            rest = words[1:]
            while rest and rest[0].startswith("-"):
                rest = rest[1:]
            words = rest[WRAPPERS[head]:]
        else:
            break
    if not words:
        return ""
    prog = Path(words[0]).name
    arg = next((w for w in words[1:] if not w.startswith("-")), "")
    if "/" in arg:
        arg = Path(arg.rstrip("/")).name or arg
    return f"{prog} {arg}".strip()


def run_signature(run):
    """运行目录的同类名：新运行记在 sig 文件里，旧运行从 cmd 现算。"""
    try:
        return (run / "sig").read_text().strip()
    except OSError:
        pass
    try:
        return signature(_words((run / "cmd").read_text().split(" --then ")[0]))
    except OSError:
        return ""


def history(runs_dir, sig, exclude=None, limit=HISTORY):
    """同类命令最近 limit 次成功（退出码 0）的用时，秒，新的在前。"""
    if not sig:
        return []
    try:
        runs = sorted((p for p in Path(runs_dir).iterdir() if p.is_dir() and p != exclude),
                      key=lambda p: p.stat().st_mtime, reverse=True)
    except OSError:
        return []
    out = []
    for run in runs:
        try:
            if (run / "exit").read_text().strip() != "0":
                continue
            start, end = (run / "cmd").stat().st_mtime, (run / "exit").stat().st_mtime
        except OSError:
            continue
        if end < start or run_signature(run) != sig:
            continue
        out.append(end - start)
        if len(out) >= limit:
            break
    return out


def clamp(secs):
    """夹在 CHECK_MIN 到 CHECK_MAX 之间。"""
    return max(CHECK_MIN, min(CHECK_MAX, int(secs)))


def _bounded(secs, why):
    held = clamp(secs)
    if held != int(secs):
        why += f"，夹到 {held / 60:.0f} 分钟（只在 {CHECK_MIN // 60} 到 {CHECK_MAX // 60} 分钟之间）"
    return held, why


def first_check(durations, eta_mins=0):
    """第一次检查在几秒后，和依据（写给人看）。eta_mins：模型自己报的预计用时，报了就用它。"""
    if eta_mins and eta_mins > 0:
        return _bounded(eta_mins * 60, f"你报的预计 {eta_mins:g} 分钟")
    if not durations:
        return _bounded(FIRST_DEFAULT, f"没报预计用时、也没有同类历史，用默认 {FIRST_DEFAULT // 60} 分钟")
    xs = sorted(durations)  # 不 import statistics：它拖慢 bgrun 起步，同会话两条命令攒着叫醒靠起步快（#1972 测试）
    med = (xs[(len(xs) - 1) // 2] + xs[len(xs) // 2]) / 2
    secs = max(1, int(med * SLACK))
    return _bounded(secs, f"没报预计用时，按同类最近 {len(durations)} 次用时中位 {med / 60:.1f} 分钟放宽到 {secs / 60:.1f} 分钟")


def next_interval(interval, cap=INTERVAL_CAP):
    """还在推进：下一次按倍数往后延，翻到 cap 为止；本来就比它长的不再加。"""
    return max(interval, min(cap, interval * BACKOFF))


def wait_left(last_event, delay, now=None):
    """距上一次事件满 delay 秒（差 GRACE 以内也算满）返回 0；否则返回还要等几秒。"""
    now = time.time() if now is None else now
    left = last_event + delay - now
    return 0 if left <= GRACE else int(left)
