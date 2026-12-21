"""Smoke-test native plugin installation and prompt integration in a real JiuwenSwarm host."""

import argparse
import asyncio
import os
import subprocess
import sys
from pathlib import Path


REPO = Path(__file__).resolve().parents[2]
INSTALLER = REPO / "jiuwenswarm/plugin-pkg/install.py"


async def check_prompt(plugin: Path, persona: Path) -> None:
    from openjiuwen.core.single_agent.schema.agent_card import AgentCard
    from openjiuwen.harness.deep_agent import DeepAgent
    from openjiuwen.harness.schema.config import DeepAgentConfig

    card = AgentCard(id="bothouse-ci", name="bothouse-ci")
    agent = DeepAgent(card).configure(DeepAgentConfig(card=card))
    record = await agent.load_plugin(str(plugin))
    rail = agent.find_rail_by_name("BothouseRoleRail")
    assert rail is not None, "Host did not load BothouseRoleRail"
    builder = agent.system_prompt_builder
    await rail.before_model_call(None)
    assert persona.read_text(encoding="utf-8").strip() in builder.build(), "Persona and wiki missing from system prompt"

    persona.write_text("CI updated persona", encoding="utf-8")
    await rail.before_model_call(None)
    assert "CI updated persona" in builder.build(), "Edited persona missing from system prompt"
    await agent.unload_extension(record)
    assert "CI updated persona" not in builder.build(), "Unloading the plugin left persona in the prompt"
    print("PASS: native host loaded, refreshed and unloaded the persona rail", flush=True)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", type=Path, required=True)
    out = parser.parse_args().out.resolve()
    out.mkdir(parents=True)
    home = out / "home"
    home.mkdir()
    (home / "AppData/Roaming").mkdir(parents=True)
    (home / "AppData/Local").mkdir(parents=True)
    data = out / "jiuwen-data"
    os.environ.update({
        "HOME": str(home), "USERPROFILE": str(home),
        "APPDATA": str(home / "AppData/Roaming"), "LOCALAPPDATA": str(home / "AppData/Local"),
        "JIUWENSWARM_HOME": str(home), "JIUWENSWARM_DATA_DIR": str(data),
        "OPENJIUWEN_HOME": str(home / ".openjiuwen"), "BOTHOUSE_DATA_DIR": str(home / ".bothouse"),
    })
    os.chdir(out)
    subprocess.run([sys.executable, "-I", "-B", "-m", "jiuwenswarm.init_workspace"], check=True,
                   input="", text=True, timeout=120)

    from jiuwenswarm.server.runtime import extension_package_manager as packages
    import jiuwenswarm

    host_rail = Path(jiuwenswarm.__file__).resolve().parent / "agents/harness/common/rails/runtime_prompt_rail.py"
    original = host_rail.read_bytes()
    command = [sys.executable, "-I", "-B", str(INSTALLER)]
    subprocess.run(command, check=True, timeout=180)
    plugin = packages.resolve_plugin_dir("bothouse")
    assert packages.plugin_package_exists("bothouse"), "Native plugin is absent from the host package manager"
    role = data / "bothouse/roles/jiuwenswarm"
    persona = role / "AGENTS.md"
    text = persona.read_text(encoding="utf-8")
    assert "# 角色：橘" in text and "## 记忆 wiki" in text, "Default persona and wiki instructions missing"
    assert (role / "wiki/config.json").is_file(), "Memory wiki was not initialized"

    custom = text + "\nCI custom persona text\n"
    persona.write_text(custom, encoding="utf-8")
    subprocess.run(command, check=True, timeout=180)
    assert persona.read_text(encoding="utf-8") == custom, "Reinstall changed the existing persona"
    assert host_rail.read_bytes() == original, "Native installation changed the host's runtime prompt rail"
    print("PASS: native plugin installation, wiki initialization and reinstallation", flush=True)

    asyncio.run(check_prompt(plugin, persona))


if __name__ == "__main__":
    main()
