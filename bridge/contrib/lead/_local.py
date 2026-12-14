# 本机私货的口子（#2051）：发布包里只有这个文件，本机自己加的关卡放在 <数据目录>/collaboration/local/hooks.py。
# 那个文件不存在、或没写某个函数，就什么都不做（返回 None）；写了就按固定几个点调：
#   pick_project(notes, task) -> 项目名或 None               th give / again / no 定工作区固定执行者（交回、验收仍找当前主角色）
#   pass_gate(rec, notes, have, files, rng) -> (并排图, 拦下理由)  th ok 放行照原件做的活、带成品前
# 开关照旧放 <数据目录>/collaboration/handoff-rules.local.json，代码放它隔壁的 local/，线上脚本不用再手改。
import importlib.util, os, sys
from pathlib import Path

sys.path.insert(0, str(Path(os.environ.get("GATE_DIR") or Path(__file__).resolve().parent.parent / "gate").expanduser()))
import datadir  # noqa: E402

_MOD = False


def _hooks():
    global _MOD
    if _MOD is False:
        _MOD = None
        p = Path(os.environ.get("LEAD_LOCAL_HOOKS") or datadir.data_dir() / "collaboration" / "local" / "hooks.py")
        if p.is_file():
            sys.path.insert(0, str(p.parent))
            spec = importlib.util.spec_from_file_location("lead_local_hooks", p)
            _MOD = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(_MOD)
    return _MOD


def call(name, *args):
    fn = getattr(_hooks(), name, None)
    return fn(*args) if callable(fn) else None
