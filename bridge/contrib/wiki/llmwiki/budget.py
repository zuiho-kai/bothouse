"""Use the scheduler's existing deadline without detaching model descendants."""
import contextlib
import os
import shutil
import signal
import subprocess
import time

# 来源：bridge/core/hooks.go 的子进程 WaitDelay；同样预留两秒回收并保存本轮状态。
CLEANUP_TIMEOUT = 2
# 来源：沿用角色 wiki 白天定时任务现有的外层时限（crons/jobs.json 的 d7720660/06b19985/300007ef，timeout_mins=90）。
FALLBACK_WINDOW = 90 * 60
# 来源：沿用夜间两个任务现有的默认时限（jobs.json 的 daf7d694/cf68c6a3 没有 timeout_mins，即 bridge/core/cron.go
# defaultCronJobTimeout 的 30 分钟）。
FALLBACK_NIGHT_WINDOW = 30 * 60
# 每次模型调用的输入上限（字），以这里为准（#2047 第 11 条：原来 6 处各抄一份、没人比对）。ingest 直接读它；invalidate、profiles、
# manuals 会被单独装进主 wiki 的 bin/、gate 的 score_night/reflector 和 wiki 分开装，都读不到这里，各留一行，由 gate/test_wiki_limits.py 比对。
MAX_CHARS = 240_000

_fallback_end = None  # this run's own end (epoch), only when the scheduler passed no deadline
# window() writes the same value here as into CC_JOB_DEADLINE. A deadline that equals it came from the fallback, not
# the scheduler, so nothing says this run owns its process group: run() then only bounds time and never sweeps the
# group (PR #1594 审查 D — a hand-run ingest or a pre-#1467 bridge shares the group with unrelated processes).
FALLBACK_ENV = "CC_JOB_DEADLINE_FALLBACK"


# Kill guard copied verbatim from bridge/contrib/lead/_killguard.py (#2740); test_killguard.py keeps it identical.
class KillRefused(PermissionError):
    pass


def guarded_kill(pid, sig=signal.SIGTERM, group=False):
    """Send sig to the exact pid (group=True: to the process group whose id is pid) after the guard."""
    if isinstance(pid, bool) or not isinstance(pid, int):
        raise KillRefused(f"kill refused: not an exact pid: {pid!r}")
    if pid <= 1:
        raise KillRefused(f"kill refused: pid {pid} (0/1/negative would hit a whole group, launchd or every process)")
    if pid == os.getpid():
        raise KillRefused(f"kill refused: pid {pid} is this process")
    if pid == os.getppid():
        raise KillRefused(f"kill refused: pid {pid} is the parent of this process")
    if hasattr(os, "getpgrp") and pid == os.getpgrp():
        raise KillRefused(f"kill refused: pid {pid} leads this process's own process group")
    if group:
        os.killpg(pid, sig)
    else:
        os.kill(pid, sig)


def window(seconds=None):
    """Arm a fallback ceiling for a run the scheduler gave no deadline: the bridge installed before #1562 passes no
    CC_JOB_DEADLINE (the two role runs of 11-10 had only WIKI_DIR/WIKI_BOTS/WIKI_NEWEST_FIRST and ran 4h+), so such a
    run would otherwise go on forever. The value is written back as CC_JOB_DEADLINE, so the child ingest and every
    model call share this one window. Presence counts: an unlimited job is told "", which stays unlimited — only a
    missing variable falls back. WIKI_STOP_AT keeps its own soft-stop meaning and may end the run sooner."""
    global _fallback_end
    if os.environ.get("CC_JOB_DEADLINE") is not None:
        return None  # the scheduler answered, even with "" (this job has no limit): leave it unlimited
    if _fallback_end is None:
        _fallback_end = time.time() + (seconds or FALLBACK_WINDOW)
    os.environ["CC_JOB_DEADLINE"] = os.environ[FALLBACK_ENV] = f"{_fallback_end:.3f}"
    return _fallback_end


@contextlib.contextmanager
def cap(until):
    """Lower this run's hard deadline to `until` (epoch) inside the block, so every budget.run, model call and stopped()
    check there shares it (nightly: its stop_at; 12-01 a review pass ran 2 h past it because only admission saw the
    soft stop). A later or missing deadline is replaced; an earlier one stays. A scheduler deadline keeps owning the
    process group; otherwise the cap is marked as a fallback, which only bounds time (see FALLBACK_ENV). Both variables
    are restored on exit, so the git push and mirror after the block keep the run's own limit."""
    saved = {k: os.environ.get(k) for k in ("CC_JOB_DEADLINE", FALLBACK_ENV)}
    current = saved["CC_JOB_DEADLINE"]
    if not current or float(current) > until:
        owned = scheduler_deadline()
        os.environ["CC_JOB_DEADLINE"] = f"{until:.3f}"
        if not owned:
            os.environ[FALLBACK_ENV] = os.environ["CC_JOB_DEADLINE"]
    try:
        yield
    finally:
        for k, v in saved.items():
            if v is None:
                os.environ.pop(k, None)
            else:
                os.environ[k] = v


@contextlib.contextmanager
def unlimited():
    """Lift this run's own limits inside the block (the night's cap and stop_at, the fallback window): 夜间反思 has no
    time limit (用户 12-09「没有限制」, #2607). A deadline the scheduler set stays — it kills the job then anyway.
    Yields True when lifted; everything is restored on exit."""
    if scheduler_deadline():
        yield False
        return
    names = ("CC_JOB_DEADLINE", FALLBACK_ENV, "WIKI_STOP_AT")
    saved = {k: os.environ.pop(k, None) for k in names}
    os.environ["CC_JOB_DEADLINE"] = ""  # present but empty = unlimited (window())
    try:
        yield True
    finally:
        os.environ.pop("CC_JOB_DEADLINE", None)
        os.environ.update({k: v for k, v in saved.items() if v is not None})


def scheduler_deadline():
    """True when CC_JOB_DEADLINE came from the scheduler, which starts each job in its own process group."""
    deadline = os.environ.get("CC_JOB_DEADLINE")
    return bool(deadline) and os.environ.get(FALLBACK_ENV) != deadline


def remaining():
    deadline = os.environ.get("CC_JOB_DEADLINE")
    return float(deadline) - time.time() - CLEANUP_TIMEOUT if deadline else None


def stopped():
    left = remaining()
    stop_at = os.environ.get("WIKI_STOP_AT")
    return (left is not None and left <= 0) or (bool(stop_at) and time.time() >= float(stop_at))


def exhausted():
    left = remaining()
    return left is not None and left <= 0


def processes():
    rows = subprocess.check_output(["ps", "-axo", "pid=,ppid=,pgid="], text=True,
                                   timeout=CLEANUP_TIMEOUT).splitlines()
    return [tuple(map(int, row.split())) for row in rows]


def run(cmd, **kw):
    """subprocess.run with a shared budget and tree cleanup before returning a timeout."""
    timeout = kw.pop("timeout", None)
    left = remaining()
    if left is not None:
        if left <= 0:
            raise subprocess.TimeoutExpired(cmd, 0)
        timeout = min(timeout, left) if timeout is not None else left
    data = kw.pop("input", None)
    if data is not None:
        kw["stdin"] = subprocess.PIPE
    if kw.pop("capture_output", False):
        kw["stdout"] = kw["stderr"] = subprocess.PIPE
    # Scheduled wiki jobs have their own group and run models serially. Snapshot
    # its existing members so an early-exiting model cannot hide an orphan by
    # reparenting it; the shell, orchestrator and existing processes stay protected.
    # Only a scheduler deadline proves the group is the job's own; the fallback window only bounds time.
    group = os.getpgrp() if os.name != "nt" and scheduler_deadline() else None
    before = None
    if group is not None:
        try:
            before = {pid for pid, _, pgid in processes() if pgid == group}
        except (OSError, subprocess.SubprocessError):
            # Snapshot is best-effort; without it, timeout cleanup avoids sweeping the shared group.
            pass
    left = remaining()
    if left is not None:
        if left <= 0:
            raise subprocess.TimeoutExpired(cmd, 0)
        timeout = min(timeout, left) if timeout is not None else left
    if os.name == "nt" and cmd and not os.path.dirname(cmd[0]):
        # npm installs codex/claude/gemini as .cmd shims; CreateProcess finds only .exe by bare name (WinError 2, #2184)
        cmd = [shutil.which(cmd[0]) or cmd[0], *cmd[1:]]
    # Stay in the cron shell's group: its hard cancellation must still reach us.
    with subprocess.Popen(cmd, **kw) as proc:
        try:
            stdout, stderr = proc.communicate(data, timeout=timeout)
        except subprocess.TimeoutExpired:
            try:
                if os.name == "nt":
                    subprocess.run(["taskkill", "/PID", str(proc.pid), "/T", "/F"],
                                   capture_output=True, timeout=CLEANUP_TIMEOUT)
                else:
                    # Enumerate before killing the parent and losing its ownership chain.
                    rows = processes()
                    children = {}
                    for pid, parent, _ in rows:
                        children.setdefault(parent, []).append(pid)
                    owned = [proc.pid]
                    for pid in owned:
                        owned.extend(children.get(pid, []))
                    if before is not None:
                        owned.extend(pid for pid, _, pgid in rows if pgid == group and pid not in before and pid not in owned)
                    for pid in reversed(owned):
                        try:
                            guarded_kill(pid, signal.SIGKILL)
                        except ProcessLookupError:
                            pass
            except (OSError, subprocess.SubprocessError):
                # The scheduler still owns the group if tree enumeration fails.
                pass
            finally:
                if proc.poll() is None:
                    proc.kill()
            try:
                proc.communicate(timeout=CLEANUP_TIMEOUT)
            except subprocess.TimeoutExpired:
                # Popen closes pipes on exit; do not wait on an uncollected child's EOF.
                pass
            raise
        return subprocess.CompletedProcess(cmd, proc.returncode, stdout, stderr)
