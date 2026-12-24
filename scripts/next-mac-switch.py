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
# Only the retiring worker pauses its clock. Never turn a normal timeout
# into permission to interrupt work.
IDLE_TIMEOUT = 120
FORCE = os.environ.get("FORCE_SWITCH") == "true" and os.environ.get("MODE") == "install"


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


def verify_app(app, commit, runtime):
    require(app.is_dir() and not app.is_symlink(), "missing app")
    command("/usr/bin/codesign", "--verify", "--strict", "-R=" + IDENTITY, app)
    version = command(app / PROGRAM, "--version")
    require(re.findall(r"^commit:[ \t]*(\S+)$", version, re.M) == [commit], "wrong app commit")
    resources = app / "Contents/Resources"
    node = resources / "bin/node"
    core = resources / "next/core.js"
    if runtime == "in_process":
        require(core.is_file() and not core.is_symlink() and core.stat().st_size
                and list(core.parent.iterdir()) == [core], "missing or unexpected Next core")
        require(not node.exists() and not node.is_symlink(), "unexpected bundled Node runtime")
        probe = json.loads(command(app / PROGRAM, "next-self-check"))
        require(isinstance(probe, dict) and probe.get("next_ready") is True and probe.get("next_clock") is True
                and probe.get("next_runtime") == runtime, "Next self-check failed")
    elif runtime == "node":
        # A previous signed Mac bundle may still depend on its own Node.
        require(command(node, "--version").startswith("v24."), "wrong Node runtime")
        command(node, "--check", resources / "next/runtime/serve.mjs")
    if runtime != "none":
        command(app / PROGRAM, "web", "--check")


def swap(staged):
    # macOS sys/stdio.h RENAME_SWAP. Either both names change or neither does.
    rename = ctypes.CDLL(None, use_errno=True).renamex_np
    if rename(os.fsencode(APP), os.fsencode(staged), 0x00000002) != 0:
        raise OSError(ctypes.get_errno(), "atomic application exchange failed")


def worker(allow_retiring=False):
    state = command("/bin/launchctl", "print", SERVICE)
    keeper = int((DATA / "run/keeper.pid").read_text())
    child = int((DATA / ".config.toml.lock").read_text())
    fields = {line.strip() for line in state.splitlines()}
    require(keeper > 1 and child > 1 and f"pid = {keeper}" in fields
            and f"program = {APP / PROGRAM}" in fields, "unexpected keeper")
    children = set(map(int, command("/usr/bin/pgrep", "-P", str(keeper)).split()))
    require(child in children, "the instance lock does not belong to this keeper")
    for pid in children - {child}:
        require(allow_retiring, "another worker is still finishing")
        # The former worker can finish an in-flight turn after giving up its
        # listeners, scheduler and lock. See core/handover.go BeginRetire.
        state = json.loads((DATA / "run/handover" / f"{pid}.json").read_bytes())
        require(isinstance(state, dict) and state.get("pid") == pid and state.get("released") is True,
                "unverified retiring worker")
    return child


def check(phase, proof, commit=None):
    args = [sys.executable, "-IB", CHECK, phase, "--proof", proof]
    if phase == "before" and os.environ.get("MODE") == "install":
        args.append("--handover")
        if FORCE:
            args.append("--allow-busy")
    if commit:
        args.extend(["--expect-commit", commit])
    result = subprocess.run(args, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=30)
    return result.returncode, json.loads(result.stdout)


def shell_running(pid, scheduled_pids=()):
    # Legacy cron/timer shells never enter the turn journal. Read only the
    # worker's direct children and descriptor types, never command arguments.
    lib = ctypes.CDLL(None, use_errno=True)
    children = (ctypes.c_int * 256)()
    count = lib.proc_listchildpids(pid, children, ctypes.sizeof(children))
    require(0 <= count < len(children), "cannot enumerate worker children")
    fd_info = ctypes.c_int * 2  # struct proc_fdinfo (fd, type)
    entries = (fd_info * 128)()
    for child in children[:count]:
        # A manual shell can replace a finished scheduled child between
        # preflight and swap without changing the total number of shells.
        if child in scheduled_pids:
            continue
        size = lib.proc_pidinfo(child, 1, ctypes.c_uint64(0), entries, ctypes.sizeof(entries))  # PROC_PIDLISTFDS
        if size <= 0:
            return True  # Could have exited during sampling. Retry before swapping.
        fds = dict(entries[:size // ctypes.sizeof(fd_info)])
        pipe = 6  # PROX_FDTYPE_PIPE
        if fds.get(0) == pipe:  # Persistent agent and Next RPC sessions use stdin.
            continue
        if pipe in (fds.get(1), fds.get(2)):  # Includes same-group poll shells.
            return True
        try:
            # ownScheduledShell creates a process group even if output is redirected.
            if os.getpgid(child) == child and os.getsid(child) != child:
                return True
        except ProcessLookupError:
            continue
    return False


def handover_limits(info):
    # --handover verified the outgoing worker's lease. The incoming clock
    # restores unclaimed deadlines, including ticks during the exchange.
    if (os.environ.get("MODE") == "install"
            and info.get("next_clock") is True
            and info.get("next_runtime") == "in_process"):
        return info.get("scheduled_shell_pids", ()), 0
    return (), 0 if FORCE else info["next_run_at"]


def idle(directory):
    deadline = time.monotonic() + IDLE_TIMEOUT

    def pause(seconds):
        time.sleep(min(seconds, max(0, deadline - time.monotonic())))

    while time.monotonic() < deadline:
        proof = directory / f"before-{time.time_ns()}.json"
        code, info = check("before", proof)
        require(code in (0, 3), "current service failed the preflight check")
        if code == 3:
            pause(5)
            continue
        scheduled, due = handover_limits(info)
        if not FORCE and shell_running(worker(), scheduled):
            pause(1)
            continue
        if due and due - time.time() < RESERVE:
            pause(max(1, due - time.time() + 2))
            continue
        return proof, info
    raise Refused("Still busy after 120s. Current service unchanged. Select force to interrupt pending work.")


def healthy(proof, commit, runtime, previous=None, due=0, restore_from=None):
    # A failed startup needs time to give the original scheduler its next tick.
    timeout = min(START_TIMEOUT, due - time.time() - 10) if due else START_TIMEOUT
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            pid = worker(allow_retiring=True)
            if pid != previous:
                code, info = check("after", proof, commit)
                if restore_from is not None and pid != restore_from and info.get("commit") != commit:
                    # We restored the app during a lock handoff. The worker
                    # that acquired it can still be running the failed build.
                    command("/bin/launchctl", "kill", "SIGHUP", SERVICE)
                    previous, restore_from = pid, None
                    continue
                if (code == 0 and info["commit"] == commit and info["next_runtime"] == runtime
                        and info["next_ready"] is (runtime != "none")
                        and worker(allow_retiring=True) == pid):
                    print(f"Verified {commit}, projects={info['projects']}, connected={info['connected']}, "
                          f"enabled={info['enabled']}, scheduled={info['scheduled']}, next={runtime}",
                          flush=True)
                    return
        except (OSError, ValueError, Refused, subprocess.SubprocessError):
            pass  # The instance lock and management API change owners during handover.
        time.sleep(1)
    raise Refused("handover failed the running service check")


def exchange(staged, proof, old, target, runtime):
    prior = worker()
    scheduled, due = handover_limits(old)
    require(FORCE or not shell_running(prior, scheduled), "shell started during preflight, current service unchanged")
    swap(staged)
    try:
        # The keeper waits for Released before exec. Never launch a second daemon.
        command("/bin/launchctl", "kill", "SIGHUP", SERVICE)
        healthy(proof, target, runtime, previous=prior, due=due)
    except BaseException:
        print("Handover failed. Restoring the previous signed application.", flush=True)
        swap(staged)
        try:
            pid = worker(allow_retiring=True)
        except (OSError, ValueError, Refused, subprocess.SubprocessError):
            # A startup failure may have stopped the job. Without -k this cannot
            # terminate a live worker, and launchd still owns the only service.
            try:
                command("/bin/launchctl", "kickstart", SERVICE)
            except subprocess.CalledProcessError:
                pass  # KeepAlive may have restarted it already. Verify the service below.
            healthy(proof, old["commit"], old["next_runtime"], restore_from=prior)
        else:
            if pid != prior:
                command("/bin/launchctl", "kill", "SIGHUP", SERVICE)
            healthy(proof, old["commit"], old["next_runtime"])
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
    command("/usr/bin/codesign", "--verify", "--strict", "-R=" + IDENTITY, APP)
    if action == "rollback":
        # The workflow and its proof belong to today's main. Look up the
        # predecessor under the actual running build, verified against disk.
        proof, old = idle(directory)
        active = old["commit"]
        require(re.fullmatch("[0-9a-f]{40}", active), "rollback requires the full commit")
        source = archive.parent / active
        private(source)
        saved = json.loads((source / "previous.json").read_bytes())
        require(re.fullmatch("install-[0-9]+-[0-9]+", saved["directory"]), "invalid backup")
        staged = source / saved["directory"] / APP.name
        private(staged.parent)
        target, needs_next = saved["commit"], saved["next_ready"]
        runtime = saved.get("next_runtime", "node" if needs_next else "none")
        require(re.fullmatch("[0-9a-f]{7,40}", target) and type(needs_next) is bool
                and active != target, "invalid backup commit")
        require(runtime in ("none", "node", "in_process") and needs_next == (runtime != "none"),
                "invalid backup runtime")
        if active != sha:
            # A different main must have a one-use local approval for the
            # exact workflow, running commit and signed predecessor.
            request = BASE / "rollback-approved-route"
            require(request.exists(), "missing rollback route")
            private(request, 0o600)
            route = f"{sha} {active} {target}".encode()
            require(request.read_bytes() in (route, route + b"\n"), "wrong rollback route")
            request.rename(root / request.name)
        verify_app(staged, target, runtime)
    else:
        staged = directory / APP.name
        command("/usr/bin/ditto", root / APP.name, staged)
        target, runtime = sha, "in_process"
        verify_app(staged, target, runtime)
        proof, old = idle(directory)
        require(old["commit"] != target, "target commit already active")
        # Record the exchange partner before the swap so an interrupted run
        # can use the same main-branch rollback workflow.
        record = directory / "previous.json"
        record.write_text(json.dumps({"directory": directory.name, "commit": old["commit"],
                                      "next_ready": old["next_ready"], "next_runtime": old["next_runtime"]}))
        record.replace(archive / "previous.json")
    exchange(staged, proof, old, target, runtime)


def main(root, sha, action="install"):
    run = authorize(root, sha, action)
    # Cooperate with the existing Mac deploy lock. Never displace an active job.
    with (DATA / "run/bh-deploy.flock").open("a") as lock:
        fcntl.lockf(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if action == "rollback":
            # A historical build may not know how to resume suspended deadlines.
            return switch(root, sha, action, run)
        hold = DATA / "run/next-clock-hold"
        now = int(time.time())
        lease = dict(pid=worker(), since=now, until=now + IDLE_TIMEOUT + START_TIMEOUT)
        # The deploy lock is exclusive. Replace a stale lease from a killed installer.
        tmp = hold.with_suffix(".new")
        tmp.write_text(json.dumps(lease))
        tmp.replace(hold)
        try:
            switch(root, sha, action, run)
        finally:
            hold.unlink(missing_ok=True)


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    try:
        main(Path(sys.argv[1]), *sys.argv[2:])
    except Refused as error:
        sys.exit(str(error))
    except (OSError, ValueError, KeyError, subprocess.SubprocessError) as error:
        sys.exit(f"Mac handover stopped ({type(error).__name__}). Verify the active release.")
