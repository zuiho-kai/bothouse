"""Exchange the complete signed app and let its existing launchd keeper hand over."""
import ctypes
import fcntl
import json
import os
from pathlib import Path
import re
import signal
import stat
import subprocess
import sys
import time

HOME = Path.home()
BASE = HOME / "Library/Application Support/BotHouse Next"
DATA = HOME / ".bothouse"
APP = Path("/Applications/Bothouse.app")
PROGRAM = Path("Contents/MacOS/bothouse")
CHECK = Path(__file__).with_name("next-mac-check.py")
SERVICE = f"gui/{os.getuid()}/com.bothouse.service"
# Same bundle identity as release.yml. Both the old and the new app must pass.
IDENTITY = 'identifier "ai.bothouse.desktop" and certificate leaf = H"90C081464BA60F81CE7FF6E18767F40D5E650CD1"'
# Leave the existing keeper's 30-second release window plus time to start.
RESERVE = 40
START_TIMEOUT = 90  # core.UpdateGuardTimeout
IDLE_TIMEOUT = 900


class Refused(Exception):
    pass


def require(ok, reason):
    if not ok:
        raise Refused(reason)


def command(*args):
    return subprocess.run(args, check=True, stdout=subprocess.PIPE,
                          stderr=subprocess.DEVNULL, text=True, timeout=30).stdout


def private(path, mode=0o700):
    info = path.lstat()
    kind = stat.S_ISDIR if mode == 0o700 else stat.S_ISREG
    require(kind(info.st_mode) and stat.S_IMODE(info.st_mode) == mode
            and info.st_uid == os.getuid(), "unexpected deployment path permissions")


def authorize(root, sha, action):
    env = os.environ
    require(sys.platform == "darwin" and env.get("GITHUB_ACTIONS") == "true"
            and env.get("GITHUB_REPOSITORY") == "zuiho-kai/bothouse"
            and env.get("GITHUB_REF") == "refs/heads/main"
            and env.get("GITHUB_EVENT_NAME") == "workflow_dispatch"
            and action in ("install", "rollback") and re.fullmatch("[0-9a-f]{40}", sha)
            and sha == env.get("GITHUB_SHA"), "requires the main Mac workflow")
    run = f"{env.get('GITHUB_RUN_ID')}-{env.get('GITHUB_RUN_ATTEMPT')}"
    require(re.fullmatch("[0-9]+-[0-9]+", run)
            and root == BASE / "releases" / f"{sha}-{run}", "wrong release directory")
    for path in (BASE, root.parent, root):
        private(path)
    approval = root / f"{action}-approved-sha"
    private(approval, 0o600)
    require(approval.read_bytes() in (sha.encode(), (sha + "\n").encode())
            and (root / "VERSION").read_bytes() == (sha + "\n").encode(),
            "missing approval or wrong build")
    return run


def verify_app(app, commit, next_required):
    require(app.is_dir() and not app.is_symlink(), "missing app")
    command("/usr/bin/codesign", "--verify", "--strict", "-R=" + IDENTITY, app)
    version = command(app / PROGRAM, "--version")
    require(re.findall(r"^commit:[ \t]*(\S+)$", version, re.M) == [commit], "wrong app commit")
    if next_required:
        resources = app / "Contents/Resources"
        node = resources / "bin/node"
        require(command(node, "--version").startswith("v24."), "wrong Node runtime")
        command(node, "--check", resources / "next/runtime/serve.mjs")
        command(app / PROGRAM, "web", "--check")


def swap(staged):
    # macOS sys/stdio.h RENAME_SWAP. Either both names change or neither does.
    rename = ctypes.CDLL(None, use_errno=True).renamex_np
    if rename(os.fsencode(APP), os.fsencode(staged), 0x00000002) != 0:
        raise OSError(ctypes.get_errno(), "atomic application exchange failed")


def worker():
    state = command("/bin/launchctl", "print", SERVICE)
    keeper = int((DATA / "run/keeper.pid").read_text())
    child = int((DATA / ".config.toml.lock").read_text())
    fields = {line.strip() for line in state.splitlines()}
    require(keeper > 1 and child > 1 and f"pid = {keeper}" in fields
            and f"program = {APP / PROGRAM}" in fields
            and command("/usr/bin/pgrep", "-P", str(keeper)).split() == [str(child)],
            "expected one bridge worker under the existing keeper")
    return child


def check(phase, proof, commit=None):
    args = [sys.executable, "-IB", CHECK, phase, "--proof", proof]
    if commit:
        args.extend(["--expect-commit", commit])
    result = subprocess.run(args, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=30)
    return result.returncode, json.loads(result.stdout)


def idle(directory):
    deadline = time.monotonic() + IDLE_TIMEOUT
    while time.monotonic() < deadline:
        proof = directory / f"before-{time.time_ns()}.json"
        code, info = check("before", proof)
        require(code in (0, 3), "current service failed the preflight check")
        if code == 3:
            time.sleep(5)
            continue
        due = info["next_run_at"]
        if due and due - time.time() < RESERVE:
            time.sleep(max(1, due - time.time() + 2))
            continue
        return proof, info
    raise Refused("no idle handover window, current service unchanged")


def healthy(proof, commit, next_required, previous=None, due=0):
    # A failed startup needs time to give the original scheduler its next tick.
    timeout = min(START_TIMEOUT, due - time.time() - 10) if due else START_TIMEOUT
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            pid = worker()
            if pid != previous:
                code, info = check("after", proof, commit)
                if (code == 0 and info["commit"] == commit and info["next_ready"] is next_required
                        and worker() == pid):
                    print(f"Verified {commit}, projects={info['projects']}, connected={info['connected']}, "
                          f"enabled={info['enabled']}, scheduled={info['scheduled']}, next={next_required}",
                          flush=True)
                    return
        except (OSError, ValueError, Refused, subprocess.SubprocessError):
            pass  # The instance lock and management API change owners during handover.
        time.sleep(1)
    raise Refused("handover failed the running service check")


def exchange(staged, proof, old, target, needs_next):
    prior = worker()
    swap(staged)
    try:
        # The keeper waits for Released before exec. Never launch a second daemon.
        command("/bin/launchctl", "kill", "SIGHUP", SERVICE)
        healthy(proof, target, needs_next, previous=prior, due=old["next_run_at"])
    except BaseException:
        print("Handover failed. Restoring the previous signed application.", flush=True)
        swap(staged)
        try:
            pid = worker()
        except (OSError, ValueError, Refused, subprocess.SubprocessError):
            # A startup failure may have stopped the job. Without -k this cannot
            # terminate a live worker, and launchd still owns the only service.
            try:
                command("/bin/launchctl", "kickstart", SERVICE)
            except subprocess.CalledProcessError:
                pass  # KeepAlive may have restarted it already. Verify the service below.
        else:
            if pid != prior:
                command("/bin/launchctl", "kill", "SIGHUP", SERVICE)
        healthy(proof, old["commit"], old["next_ready"])
        raise Refused("handover failed, previous release restored and verified") from None


def switch(root, sha, action, run):
    require(not any(path.exists() for path in (
        APP.with_name(".Bothouse.app.update-pending"), DATA / "update-pending.json",
        DATA / "run/restart-drain", DATA / "run/safe-restart.pending/pid",
    )), "another update or restart is pending")
    archive = BASE / "backups" / sha
    for path in (archive.parent, archive):
        path.mkdir(mode=0o700, exist_ok=True)
        private(path)
    directory = archive / f"{action}-{run}"
    directory.mkdir(mode=0o700)
    previous = archive / "previous.json"
    if action == "install":
        staged = directory / APP.name
        command("/usr/bin/ditto", root / APP.name, staged)
        target, needs_next = sha, True
    else:
        saved = json.loads(previous.read_text())
        require(re.fullmatch("install-[0-9]+-[0-9]+", saved["directory"]), "invalid backup")
        staged = archive / saved["directory"] / APP.name
        private(staged.parent)
        target, needs_next = saved["commit"], saved["next_ready"]
    verify_app(staged, target, needs_next)
    command("/usr/bin/codesign", "--verify", "--strict", "-R=" + IDENTITY, APP)
    proof, old = idle(directory)
    require(old["commit"] != target, "target commit already active")
    if action == "rollback":
        require(old["commit"] == sha, "refusing to roll back a different release")
    else:
        # Record the exchange partner before the swap so an interrupted run
        # can use the same main-branch rollback workflow.
        record = directory / "previous.json"
        record.write_text(json.dumps({"directory": directory.name, "commit": old["commit"],
                                      "next_ready": old["next_ready"]}))
        record.replace(previous)
    exchange(staged, proof, old, target, needs_next)


def main(root, sha, action="install"):
    run = authorize(root, sha, action)
    # Cooperate with the existing Mac deploy lock. Never displace an active job.
    with (DATA / "run/bh-deploy.flock").open("a") as lock:
        fcntl.lockf(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        switch(root, sha, action, run)


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    try:
        main(Path(sys.argv[1]), *sys.argv[2:])
    except Refused as error:
        sys.exit(str(error))
    except (OSError, ValueError, KeyError, subprocess.SubprocessError) as error:
        sys.exit(f"Mac handover stopped ({type(error).__name__}). Verify the active release.")
