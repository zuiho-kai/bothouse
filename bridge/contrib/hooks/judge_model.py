#!/usr/bin/env python3
"""判定模型选哪个：回复出口对账（reply-check.py，[reply_check]）和交付前并排对照（gate/deliver.py，[exit_compare]）共用这一处。

用户 12-02「做，都行，用户可选自己配，默认关闭，进入统一控制页，然后我们用ds」；12-03「要考虑不同场景，包括别人单模型配置，
怎么选择模型」。先后：
  1. 用户在本节填了 model（可带 base_url、api_key）→ 用它；
  2. 没填 → 已配好的 DS 工作区供应商（workspace_ds_provider，先本角色、再同一份配置里别的角色）；
  3. 都没有 → DeepSeek 官方接口，key 取环境变量 DEEPSEEK_API_KEY。
只配了一家模型的人也走这条：没 DS 时在本节填自己那家的 OpenAI 兼容接口即可。
看图：12-03 实测本机中转的 deepseek-v4.1-flash 收 OpenAI 格式的图（image_url）能读出截图里的字（notes/runs/2287/ds-img.log）；
DeepSeek 官方接口没 key 没测。
"""
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
DEEPSEEK = ("https://api.deepseek.com/v1", "deepseek-chat")  # SPEC：DeepSeek 官方 OpenAI 兼容接口和模型名


def data_dir():
    return os.environ.get("CC_DATA_DIR") or os.environ.get("BOTHOUSE_DATA_DIR") or os.path.expanduser("~/.bothouse")


def toml_reader():
    """读 TOML 的模块：3.11+ 用标准库 tomllib，3.9/3.10 用随钩子装的 third_party/tomli（纯 Python，MIT）。
    python3 -I 不把脚本目录放进 sys.path，所以按路径加载这个包，不靠 import 找。"""
    try:
        import tomllib
        return tomllib
    except ImportError:
        pass
    import importlib.util
    pkg = os.path.join(HERE, "third_party", "tomli")
    spec = importlib.util.spec_from_file_location(
        "judge_model_tomli", os.path.join(pkg, "__init__.py"), submodule_search_locations=[pkg])
    mod = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = mod
    spec.loader.exec_module(mod)
    return mod


def config_path():
    return os.environ.get("CC_CONFIG_PATH") or os.path.join(data_dir(), "config.toml")


def load_config():
    """整份 config.toml；没有文件 = 全默认（{}）。读坏了抛出，由调用方决定怎么说。"""
    try:
        with open(config_path(), "rb") as f:
            return toml_reader().load(f)
    except FileNotFoundError:
        return {}


def pick(cfg, section):
    """(base_url, api_key, model)：[section] 里用户填的优先，没填用 DS（见文件头）。"""
    sec = cfg.get(section) or {}
    base, key, model = sec.get("base_url") or "", sec.get("api_key") or "", sec.get("model") or ""
    projects = sorted(cfg.get("projects") or [], key=lambda p: p.get("name") != os.environ.get("CC_PROJECT"))
    for proj in projects if not model else []:
        want = proj.get("workspace_ds_provider")
        prov = next((p for p in (proj.get("agent") or {}).get("providers") or [] if want and p.get("name") == want), None)
        if prov:
            base, key = base or prov.get("base_url") or "", key or prov.get("api_key") or ""
            model = proj.get("workspace_ds_model") or prov.get("model") or ""
            break
    if not model:
        base, model = base or DEEPSEEK[0], DEEPSEEK[1]
    return base, key or os.environ.get("DEEPSEEK_API_KEY", ""), model


def ask(cfg, section, messages, parse=None, timeout=300, net_tries=2):
    """按 pick 选的模型问一次，要一个 JSON 结果：走同目录的 llmjson（只回 JSON、回坏了告诉模型哪里坏再问、截短）。
    messages 是 OpenAI 格式，图用 image_url。调不通抛异常，由调用方当作没判成。"""
    import importlib.util
    spec = importlib.util.spec_from_file_location("llmjson", os.path.join(HERE, "llmjson.py"))
    llmjson = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(llmjson)
    base, key, model = pick(cfg, section)
    return llmjson.ask(messages, parse=parse, label=section, base=base, model=model, timeout=timeout, net_tries=net_tries,
                       headers={"Authorization": f"Bearer {key}"} if key else None)
