"""Kill guard (#2740): every script that sends a signal goes through guarded_kill.

12-10 21:26 a test script read an empty child pid, asked `ps -o pgid= -p 1`, got 1 and ran `kill -9 -1`:
every process of the user died (bridge, Chrome, Discord). guarded_kill refuses such a target before any
signal is sent: pid 0/1/negative (0 = own group, -1 = every process, 1 = launchd), this process, its
parent, and its own process group leader. It takes exact integer pids only; never a name or a pattern.

Files outside contrib/lead that cannot import this module keep a byte-identical copy of guarded_kill
(test_killguard.py compares the function bodies and fails on any drift).
"""
import os
import signal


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
