# 交活时指定工作区这件活的模型和推理强度（#2075，用户 11-22「改不了怎么指挥工作区切不同模型应对不同难度的问题呢」）。
# 用的是桥现有的切模型（<桥> model list / model set，core/model_command.go）：交活前按本项目的模型列表核对，
# 不在列表里就报错并列出可选项；交给工作区时 model set --handoff 排到工作区下一轮生效，工作区放回时桥换回它原来的
# 模型（core/session_model_scope.go QueueHandoffModelSwitch / restoreHandoffModels）。
import json

import _bridge


def _team():
    """用到时才载 _team：它一载就按环境解析数据目录并缓存（_team.py SETUP），只导入 _model 不该碰数据目录（审稿 #2076 第 4 条）。"""
    import _team as t
    return t


def check(model, effort, project=None, session=None):
    """模型 id 要在接活项目（project，不写是本项目）`model list` 里，强度要在它支持的级别里；
    不对返回一句带可选项的报错，对了返回 None。session 是接活的工作区会话，不写用调用者的。"""
    if not model and not effort:
        return None
    if not model:
        return "--effort 要和 --model 一起写（交活用法：--model <id> [--effort <级别>]）"
    if not _bridge.cc_bin():
        return "找不到桥程序（CC_BIN / bothouse / cc-connect），没法核对模型"
    cmd = ["model", "list", "--json", "--project", project or _team().project()]
    sk = session or _bridge.session_key()
    if sk:
        cmd += ["--session-key", sk]
    r = _bridge.run(*cmd)
    try:
        st = json.loads(r.stdout)
    except ValueError:
        return f"查模型列表失败：{(r.stderr or r.stdout).strip()}"
    names = [m.get("Name", "") for m in st.get("models") or []]
    if model and model not in names:
        return (f"模型 {model} 不在本项目的模型列表里，没交。可选：{'、'.join(names) or '（列表为空）'}"
                "（照抄其中一个 id，不要别名或近似写法）")
    levels = st.get("efforts") or []
    if effort and levels and effort.lower() not in [x.lower() for x in levels]:
        return f"推理强度 {effort} 不支持，没交。可选：{'、'.join(levels)}"
    if effort and not levels and st.get("effort_in_model"):
        return "这个项目的推理强度写在模型 id 里，没交：不写 --effort，换成带这档强度的模型 id"
    return None


def tiers(project=None):
    """接活项目的派活档位 {"lead": 管事档, "work": 干活档, "hard": 难活档}（桥配置 work_model / hard_model，
    model list 的 tier_*）；没配难活档返回 None，派活照旧。"""
    if not _bridge.cc_bin():
        return None
    cmd = ["model", "list", "--json", "--project", project or _team().project()]
    sk = _bridge.session_key()
    if sk:
        cmd += ["--session-key", sk]
    try:
        st = json.loads(_bridge.run(*cmd).stdout)
    except ValueError:
        return None
    if not isinstance(st, dict) or not st.get("tier_hard"):
        return None
    return {"lead": st.get("tier_lead") or "", "work": st.get("tier_work") or "", "hard": st["tier_hard"]}


def apply(ws_key, model, effort, project=None, behind_turn=False):
    """给工作区会话排上这件活的模型（下一轮生效，工作区放回时桥换回原来的）。成功返回 None，失败返回原因。"""
    if not model:
        return None
    cmd = ["model", "set", model, "--handoff", "--project", project or _team().project(), "--session-key", ws_key, "--json"]
    if effort:
        cmd += ["--effort", effort]
    if behind_turn:  # 叫醒那一轮排在正在跑的这一轮后面、不插队：工作区正忙也照排（#2410）
        cmd.append("--behind-turn")
    r = _bridge.run(*cmd)
    try:
        res = json.loads(r.stdout)
    except ValueError:
        res = {}
    if r.returncode != 0 or not res.get("ok"):
        cands = [c.get("Name", "") for c in res.get("candidates") or [] if c.get("Name")]
        if res.get("message") and cands:  # 桥按接活项目核出的可选项一并给出，不让主角色猜
            return f"{res['message']}；可选：{'、'.join(cands)}"
        return res.get("message") or (r.stderr or r.stdout).strip() or f"model set 退出码 {r.returncode}"
    return None
