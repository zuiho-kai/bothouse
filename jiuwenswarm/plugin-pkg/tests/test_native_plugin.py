"""Regression coverage for the native persona plugin and both host path APIs."""

import asyncio
import contextlib
import io
import importlib.util
import json
import shutil
import sys
import tempfile
import unittest
from pathlib import Path
from types import ModuleType, SimpleNamespace
from unittest.mock import Mock, patch

PACKAGE = Path(__file__).resolve().parents[1]
NATIVE = PACKAGE / "plugin" / "bothouse"


def load_module(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def host_modules(root, modern):
    modules = {}
    for name in ("jiuwenswarm", "jiuwenswarm.common"):
        package = ModuleType(name)
        package.__path__ = []
        modules[name] = package
    paths = ModuleType("jiuwenswarm.common.paths")
    utils = ModuleType("jiuwenswarm.common.utils")
    if modern:
        paths.get_user_workspace_dir = lambda: root
    else:
        utils.get_user_workspace_dir = lambda: root
    modules[paths.__name__] = paths if modern else None
    modules[utils.__name__] = utils
    return modules


def load_rail():
    builder = ModuleType("openjiuwen.core.single_agent.prompts.builder")
    builder.PromptSection = SimpleNamespace
    base = ModuleType("openjiuwen.harness.rails.base")
    base.DeepAgentRail = object
    with patch.dict(sys.modules, {builder.__name__: builder, base.__name__: base}):
        return load_module("bothouse_role_rail_test", NATIVE / "rails" / "bothouse_role_rail.py")


class NativePluginTests(unittest.TestCase):
    def test_manifest_and_download_list(self):
        manifest = json.loads((NATIVE / "manifest.json").read_text(encoding="utf-8"))
        self.assertEqual(manifest["package_type"], "plugin")
        self.assertEqual(manifest["id"], "bothouse")
        listed = (PACKAGE / "files.txt").read_text(encoding="utf-8").splitlines()
        for path in (NATIVE / "manifest.json", NATIVE / "README.md", NATIVE / manifest["rails"][0]["file"]):
            self.assertTrue(path.is_file())
            self.assertIn(path.relative_to(PACKAGE.parents[1]).as_posix(), listed)

    def test_data_root_on_modern_and_legacy_hosts(self):
        installer = load_module("bothouse_installer_test", PACKAGE / "install.py")
        rail = load_rail()
        for modern in (True, False):
            with self.subTest(modern=modern), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                with patch.dict(sys.modules, host_modules(root, modern)):
                    self.assertEqual(installer.data_root(), root)
                    self.assertEqual(rail.seed_persona_file(), root / "bothouse/roles/jiuwenswarm/AGENTS.md")

    def test_role_section_refresh_and_cleanup(self):
        rail_module = load_rail()
        sections = {}
        builder = SimpleNamespace(
            add_section=lambda section: sections.__setitem__(section.name, section),
            remove_section=lambda name: sections.pop(name, None),
        )
        agent = SimpleNamespace(system_prompt_builder=builder)
        rail = rail_module.BothouseRoleRail()
        rail.init(agent)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            persona = root / "bothouse/roles/jiuwenswarm/AGENTS.md"
            persona.parent.mkdir(parents=True)
            persona.write_text("first persona", encoding="utf-8")
            with patch.dict(sys.modules, host_modules(root, modern=True)), patch.object(
                rail_module, "bothouse_role_file", return_value=None
            ):
                asyncio.run(rail.before_model_call(None))
                self.assertEqual(sections["bothouse.role"].content["en"], "first persona")
                persona.write_text("updated persona", encoding="utf-8")
                asyncio.run(rail.before_model_call(None))
                self.assertEqual(sections["bothouse.role"].content["en"], "updated persona")
                persona.unlink()
                asyncio.run(rail.before_model_call(None))
                self.assertNotIn("bothouse.role", sections)
                persona.write_text("again", encoding="utf-8")
                asyncio.run(rail.before_model_call(None))
                rail.uninit(agent)
                self.assertNotIn("bothouse.role", sections)

    def test_native_install_reuses_identical_package(self):
        installer = load_module("bothouse_installer_test", PACKAGE / "install.py")
        rail = SimpleNamespace(bothouse_role_file=lambda: None)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            local = root / "plugins"
            local.mkdir()
            manager = Mock()
            manager.get_local_root.return_value = local
            manager.plugin_package_exists.side_effect = lambda name: (local / name).exists()

            def import_package(params):
                shutil.copytree(params["path"], local / "bothouse")
                return {"id": "bothouse"}

            manager.import_plugin_package.side_effect = import_package
            with (
                patch.dict(sys.modules, {"bothouse_role_rail": rail}),
                patch.object(installer, "report_role"),
                contextlib.redirect_stdout(io.StringIO()),
                patch.object(sys, "path", list(sys.path)),
                patch.object(sys, "dont_write_bytecode", sys.dont_write_bytecode),
            ):
                self.assertEqual(installer.install_plugin(manager, root), 0)
                self.assertEqual(installer.install_plugin(manager, root), 0)
                self.assertEqual(manager.import_plugin_package.call_count, 1)
                self.assertEqual(manager.install_plugin_package.call_count, 2)
                installed_rail = local / "bothouse/rails/bothouse_role_rail.py"
                installed_rail.write_text("locally modified", encoding="utf-8")
                self.assertEqual(installer.install_plugin(manager, root), 1)
                self.assertEqual(installed_rail.read_text(encoding="utf-8"), "locally modified")
                self.assertEqual(manager.import_plugin_package.call_count, 1)
                self.assertEqual(manager.install_plugin_package.call_count, 2)


if __name__ == "__main__":
    unittest.main()
