"""ingest.config_personas：主人画像也写进桥配置里各项目的说明文件，不只 bots.json 登记的队友（#2451：
主 wiki 自己的角色不在 bots.json，它的 owner-profile.md 停在了 11-27）。"""
import os, sys, tempfile, unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import consolidate  # noqa: E402
import profiles  # noqa: E402


class ConfigPersonas(unittest.TestCase):
    def test_lead_role_from_bridge_config_gets_the_profile(self):
        import ingest
        with tempfile.TemporaryDirectory() as d:
            d = Path(d)
            lead, mate, bare = d / "lead", d / "mate", d / "bare"
            for p in (lead, mate, bare):
                p.mkdir()
            (lead / "CLAUDE.md").write_text("# 橘\n\n@owner-profile.md\n", encoding="utf-8")
            (mate / "AGENTS.md").write_text("# 龙\n<!-- owner-profile:start -->\nold\n<!-- owner-profile:end -->\n",
                                            encoding="utf-8")
            fake = d / "bothouse"
            fake.write_text("#!/bin/sh\necho '[" + ",".join(
                f'{{"name":"{n}","agent":{{"options":{{"work_dir":"{p}"}}}}}}' for n, p in
                (("lead", lead), ("mate", mate), ("bare", bare))) + ',{"name":"x"}]\'\n')
            fake.chmod(0o755)
            with mock.patch.dict(os.environ, {"CC_BIN": str(fake)}):
                got = ingest.config_personas()
            self.assertEqual(got, {"lead": str(lead / "CLAUDE.md"), "mate": str(mate / "AGENTS.md")})
            page = d / "profile.md"
            page.write_text("# 懂你：主人\n\n## 现状\n### 判断标准\n- 先看原件\n", encoding="utf-8")
            roles = profiles.to_roles(page, "discord-1", got, d / "state.json")
            self.assertEqual(sorted(roles), ["lead", "mate"])
            self.assertIn("- 先看原件", (lead / "owner-profile.md").read_text(encoding="utf-8"))
            self.assertEqual((lead / "owner-profile.md").read_text(encoding="utf-8"),
                             (mate / "AGENTS.md").read_text(encoding="utf-8").split("-->\n", 1)[1].split("<!--")[0])

    def test_no_bridge_no_extra_personas(self):
        import ingest
        with mock.patch.dict(os.environ, {"CC_BIN": "/nonexistent/bothouse"}):
            self.assertEqual(consolidate.bridge_projects(), [])
            self.assertEqual(ingest.config_personas(), {})


if __name__ == "__main__":
    unittest.main()
