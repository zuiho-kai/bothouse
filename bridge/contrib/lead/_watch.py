"""d10's event-driven wake registration on the local bridge."""
import json
import os
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import _bridge  # noqa: E402


def socket_path():
    if os.environ.get("D10_API_SOCKET"):
        return Path(os.environ["D10_API_SOCKET"])
    base = os.environ.get("CC_DATA_DIR")
    try:
        import _team
    except ImportError:
        _team = None
    if base:
        if _team is not None:
            _team.datadir.guard(Path(base).expanduser())  # 测试不连线上桥（datadir.guard）
        return Path(base).expanduser() / "run" / "api.sock"
    try:
        import _team
    except ImportError:
        return Path.home() / ".cc-connect" / "run" / "api.sock"
    return _team.api_socket()


def request(action, project, session, owner, title, since):
    c = _bridge.UnixHTTP(socket_path(), 10)
    try:
        payload = dict(action=action, project=project, session_key=session,
                       owner=owner, title=title, since=int(since))
        c.request("POST", "/team/watch", json.dumps(payload),
                  {"Content-Type": "application/json"})
        r = c.getresponse()
        body = r.read().decode("utf-8", "replace")
        if r.status == 404:  # older bridge: retain the existing deadline timer
            return None
        if r.status != 200:
            raise OSError(f"看门登记失败（{r.status}）：{body.strip()}")
        return json.loads(body)
    finally:
        c.close()


if __name__ == "__main__":
    if sys.argv[1:] == ["socket"]:
        print(socket_path())
    else:
        result = request(*sys.argv[1:])
        print("covered" if result and result.get("covered") else "registered" if result else "legacy")
