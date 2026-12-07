"""新原话转到工作区后的回执检查（#2303，用户 12-03 17:44「同频道的给工作区的，或者别的频道说这个工作的然后给到工作区更新的」）。

ws-forward 转过用户新原话就挂一个 5 分钟后的定时（--exec 跑本文件 check）：这件活的任务板条目 progress_at
（工作区 ws-up 一条就记，board.progress）在转话之后有更新就什么都不做；没有就叫醒工作区催它回一句按新原话改了什么。
活已交回、暂停、挪进待办或工作区换了，不催。"""
import os, shlex, subprocess, sys, time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import _team  # noqa: E402

sys.path.insert(0, os.environ.get("GATE_DIR") or str(Path(__file__).resolve().parent.parent / "gate"))
import board  # noqa: E402

DELAY = "5m"


def _session(ws):
    return ws if ":" in str(ws) else f"discord:{ws}"


def schedule(nid, ws, project, path, since=None):
    """转话送到后挂检查；挂不上只提示，不拦转话。返回 timer add 的结果或 None。"""
    since = since or time.time()
    cc = _team.cc_bin()
    if not cc or not project:
        return None
    env = [f"BOARD_DIR={shlex.quote(str(board.DIR))}"]
    cmd = (f"env {' '.join(env)} {shlex.quote(sys.executable)} {shlex.quote(str(Path(__file__).resolve()))} "
           f"check {int(nid)} {since:.0f} {shlex.quote(_session(ws))} {shlex.quote(project)} {shlex.quote(path)}")
    r = subprocess.run([cc, "timer", "add", "-p", project, "-s", _session(ws), "--delay", DELAY, "--exec", cmd,
                        "--mute", "--desc", f"新原话回执检查 #{nid}"], capture_output=True, text=True)
    if r.returncode:
        print(f"ws-forward: #{nid} 新原话回执检查没挂上：{(r.stderr or r.stdout).strip()[:200]}", file=sys.stderr)
    return r


def due(nid, since, ws):
    """要不要催：条目还在这个工作区做着，且转话之后没 ws-up 过。"""
    it = board.item_by_id(int(nid))
    if not it or it.get("paused") or it.get("backlog") or it.get("done") or it.get("done_at") or it.get("returned_at"):
        return False
    if str(it.get("ws") or "").split(":")[-1] != str(ws).split(":")[-1]:
        return False
    return float(it.get("progress_at") or 0) < float(since)


def nag_prompt(nid, path):
    return (f"看门：用户新原话转到 #{nid} 已经 {DELAY.rstrip('m')} 分钟，你还没回按新原话改了什么。"
            f"先读 {path}「用户原话」节全部原话（后来说的和前面各句一起算），合起来改计划，马上用 "
            f"ws-up --notes {path} \"按新原话改了：<新话改了哪一点、前面哪几句还管着>\" 回一句，再接着做。")


def check(nid, since, ws, project, path):
    if not due(nid, since, ws):
        return 0
    cc = _team.cc_bin() or "cc-connect"
    r = subprocess.run([cc, "timer", "add", "-p", project, "-s", _session(ws), "--delay", "1s", "--timeout-mins", "0",
                        "--forward", "--inject-if-busy", "--desc", f"新原话没回执 #{nid}", "--prompt", nag_prompt(nid, path)],
                       capture_output=True, text=True)
    return r.returncode


if __name__ == "__main__":
    a = sys.argv[1:]
    if len(a) == 6 and a[0] == "check":
        sys.exit(check(a[1], a[2], a[3], a[4], a[5]))
    sys.exit("用法：_ack.py check <任务号> <转话时刻 epoch> <工作区会话> <项目> <交接文件>")
