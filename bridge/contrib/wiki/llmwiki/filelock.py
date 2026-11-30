"""Exclusive lock on an open file, Mac / Linux / Windows (fcntl.flock there, msvcrt.locking on Windows); no
third-party package. Held until the file is closed."""
import os, time


def lock(f, wait=True, timeout=None):
    """Lock open file `f` exclusively. wait=False: raise BlockingIOError if another process holds it. timeout (seconds,
    with wait): raise TimeoutError if it is still held then, instead of waiting for ever (2026-11-30: an ingest stuck
    on a dead network mount held its lock 18 h and every waiter waited with it)."""
    if wait and timeout is not None:
        end = time.monotonic() + timeout
        while True:
            try:
                return lock(f, False)
            except BlockingIOError:
                if time.monotonic() >= end:
                    raise TimeoutError(f"still locked by another process after {timeout:.0f} s")
                time.sleep(min(1.0, max(0.0, end - time.monotonic())))
    if os.name == "nt":
        import msvcrt
        f.flush()
        pos = f.tell()
        f.seek(0)  # msvcrt locks bytes from the current position: always byte 0, whatever the file mode
        try:
            while True:
                try:
                    msvcrt.locking(f.fileno(), msvcrt.LK_NBLCK, 1)
                    return
                except OSError:
                    if not wait:
                        raise BlockingIOError("locked by another process")
                    time.sleep(0.2)
        finally:
            f.seek(pos)
    else:
        import fcntl
        fcntl.flock(f, fcntl.LOCK_EX | (0 if wait else fcntl.LOCK_NB))
