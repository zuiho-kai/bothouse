#!/usr/bin/env python3
"""判定模型选哪个：回复出口对账（reply-check.py，[reply_check]）和交付前并排对照（gate/deliver.py，[exit_compare]）共用这一处。

解析顺序（全部为空时返回空，不静默连特定第三方）：
  1. 本节 [section]（base_url / api_key / api_key_env / model）；
  2. [aux_models.tasks.<section>] / [aux_models.judge] / [aux_models]；
  3. 显式配置的 project.workspace_ds_provider / workspace_ds_model；
  4. 环境变量 BOTHOUSE_AUX_BASE_URL / BOTHOUSE_AUX_API_KEY / BOTHOUSE_AUX_MODEL。
"""
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))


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


def _key_from(tbl):
    key = (tbl.get("api_key") or "").strip()
    if key:
        return key
    env_name = (tbl.get("api_key_env") or "").strip()
    return os.environ.get(env_name, "").strip() if env_name else ""


def pick(cfg, section):
    """(base_url, api_key, model)：按 [section] -> [aux_models] -> workspace_ds_provider -> BOTHOUSE_AUX_* 解析；未配返回空。"""
    sec = cfg.get(section) or {}
    aux = cfg.get("aux_models") or {}
    aux_tasks = aux.get("tasks") or {}
    sources = [sec, aux_tasks.get(section) or {}, aux.get("judge") or {}, aux]
    base = key = model = ""
    for src in sources:
        if not isinstance(src, dict):
            continue
        base = base or (src.get("base_url") or "").strip()
        key = key or _key_from(src)
        model = model or (src.get("model") or "").strip()
    projects = sorted(cfg.get("projects") or [], key=lambda p: p.get("name") != os.environ.get("CC_PROJECT"))
    for proj in projects if not model else []:
        want = proj.get("workspace_ds_provider")
        prov = next((p for p in (proj.get("agent") or {}).get("providers") or [] if want and p.get("name") == want), None)
        if prov:
            base = base or (prov.get("base_url") or "").strip()
            key = key or (prov.get("api_key") or "").strip()
            model = (proj.get("workspace_ds_model") or prov.get("model") or "").strip()
            break
    base = base or os.environ.get("BOTHOUSE_AUX_BASE_URL", "").strip()
    key = key or os.environ.get("BOTHOUSE_AUX_API_KEY", "").strip()
    model = model or os.environ.get("BOTHOUSE_AUX_MODEL", "").strip()
    return base, key, model


def ask(cfg, section, messages, parse=None, timeout=300, net_tries=2):
    """按 pick 选的模型问一次，要一个 JSON 结果：走同目录的 llmjson（只回 JSON、回坏了告诉模型哪里坏再问、截短）。
    messages 是 OpenAI 格式，图用 image_url。未配置或调不通抛异常，由调用方当作没判成。"""
    import importlib.util
    spec = importlib.util.spec_from_file_location("llmjson", os.path.join(HERE, "llmjson.py"))
    llmjson = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(llmjson)
    base, key, model = pick(cfg, section)
    return llmjson.ask(messages, parse=parse, label=section, base=base, model=model, timeout=timeout, net_tries=net_tries,
                       headers={"Authorization": f"Bearer {key}"} if key else None)
