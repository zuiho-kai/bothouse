import json
import os


def session_scope(env):
    raw = env.get("CC_TEAM_RUNTIME")
    if not raw:
        return None
    scope = json.loads(raw)
    if (not isinstance(scope, dict) or scope.get("version") != 1
            or scope.get("project") != env.get("CC_PROJECT")
            or scope.get("session_key") != env.get("CC_SESSION_KEY")
            or scope.get("handoff", "") != env.get("CC_HANDOFF", "")):
        raise ValueError("inconsistent bridge team runtime scope")
    return scope


def topic_link(scope, path):
    if scope is not None and not scope.get("handoff"):
        return None
    try:
        with open(path, encoding="utf-8") as source:
            link = json.load(source)
    except (OSError, ValueError):
        return None
    if not isinstance(link, dict):
        return None
    if scope is not None:
        if (scope.get("workspace") != scope["channel"] or link.get("parent") != scope.get("parent")
                or link.get("board") != scope.get("board") or not scope.get("board")
                or link.get("handoff", scope["handoff"]) != scope["handoff"]):
            return None
    return link


def memory_root(scope, env):
    if env.get("JW_WIKI"):
        return env["JW_WIKI"]
    if scope and scope.get("memory_index"):
        return os.path.dirname(scope["memory_index"])
    return os.path.join(os.path.dirname(env["JW_CONFIG"]), "wiki") if env.get("JW_CONFIG") else ""
