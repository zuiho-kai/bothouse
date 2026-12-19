import ast, importlib.util, json, os, shutil, sys, tempfile, time, types, unittest
from pathlib import Path
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("manuals_under_test", HERE / "manuals.py")
manuals = importlib.util.module_from_spec(spec)
spec.loader.exec_module(manuals)


class ManualsPending(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp())
        self.saved = {key: getattr(manuals, key) for key in (
            'STATE', 'PENDING', 'SKILLS', 'LINKS', 'WIKI', 'MAPS', 'ROLE', 'OPEN_ROOTS')}
        manuals.PENDING = self.root / 'pending' / 'writer'
        manuals.SKILLS = self.root / 'library'
        manuals.LINKS = []
        manuals.OPEN_ROOTS = []
        self.addCleanup(lambda: [setattr(manuals, key, value) for key, value in self.saved.items()])

    def approved(self):
        path = manuals.SKILLS / 'guide' / 'SKILL.md'
        path.parent.mkdir(parents=True)
        path.write_text('---\nname: guide\ndescription: A guide\n---\nOriginal.\n')
        return path

    def test_append_stages_revision_and_keeps_active_body(self):
        active = self.approved()
        old = active.read_text()
        have = manuals.existing()
        manuals.write_append({'append': 'guide', 'add': 'First addition.'}, '2026-11-11', have)
        manuals.write_append({'append': 'guide', 'add': 'Second addition.'}, '2026-11-11', have)
        self.assertEqual(active.read_text(), old)
        pending = manuals.PENDING / 'guide.md'
        self.assertIn('First addition.', pending.read_text())
        self.assertIn('Second addition.', pending.read_text())
        self.assertEqual(manuals.existing()['guide'][1], pending)

    def test_tidy_stages_revision_instead_of_rewriting_approved_skill(self):
        active = self.approved()
        active.write_text(active.read_text() + '\n## 补充\nDuplicate.\n')
        old = active.read_text()
        def rewrite(path, _day, **_kwargs):
            path.write_text('TIDIED')
            return True
        with patch.object(manuals, 'tidy', rewrite):
            self.assertEqual(manuals.tidy_all('2026-11-11', ['guide']), [('tidy', 'guide')])
        self.assertEqual(active.read_text(), old)
        self.assertEqual((manuals.PENDING / 'guide.md').read_text(), 'TIDIED')

    def test_tidy_keeps_old_text_in_wiki_history_not_bak_beside_skill(self):
        manuals.WIKI = self.root / 'wiki'
        active = self.approved()
        active.write_text(active.read_text() + '\n## 补充\nDuplicate.\n')
        old = active.read_text()
        with patch.object(manuals, 'check_tidy', lambda *_a: []):
            self.assertTrue(manuals.tidy(active, '2026-11-27', ask_fn=lambda _p: {'body': 'TIDIED'}))
        self.assertEqual(sorted(p.name for p in active.parent.iterdir()), ['SKILL.md'])
        self.assertEqual((manuals.WIKI / manuals.HISTORY / 'guide.md').read_text(), old)
        self.assertIn('rules/history/manuals/guide.md', active.read_text())

    def test_second_rewrite_appends_history_and_refused_commit_leaves_nothing(self):
        # #2492: overwriting the history page dropped the previous version's lines; the lossless hook refused the
        # commit and the edit stayed uncommitted in the main wiki from 12-01 on
        import subprocess
        manuals.WIKI = self.root / 'wiki'
        manuals.WIKI.mkdir()
        env = {**os.environ, 'GIT_AUTHOR_NAME': 't', 'GIT_AUTHOR_EMAIL': 't@t', 'GIT_COMMITTER_NAME': 't',
               'GIT_COMMITTER_EMAIL': 't@t', 'GIT_CONFIG_GLOBAL': os.devnull}
        sh = lambda *a: subprocess.run(['git', '-C', str(manuals.WIKI), *a], capture_output=True, text=True, env=env)
        sh('init', '-q')
        with patch.dict(os.environ, env):
            first = '---\nname: guide\n---\n- first version line\n'
            manuals.keep_old('guide', first, '2026-12-01')
            manuals.keep_old('guide', '---\nname: guide\n---\n- second version line\n', '2026-12-04')
            page = (manuals.WIKI / manuals.HISTORY / 'guide.md').read_text()
            self.assertIn('- first version line', page)
            self.assertIn('## 2026-12-04 改写前\n\n- second version line', page)
            self.assertEqual(sh('status', '--porcelain').stdout, '')
            hook = manuals.WIKI / '.git' / 'hooks' / 'pre-commit'
            hook.write_text('#!/bin/sh\nexit 1\n')
            hook.chmod(0o755)
            manuals.keep_old('guide', '- third version line\n', '2026-12-07')
            self.assertEqual((manuals.WIKI / manuals.HISTORY / 'guide.md').read_text(), page)
            self.assertEqual(sh('status', '--porcelain').stdout, '')

    def test_standalone_ask_uses_configured_wiki_runner(self):
        calls = []
        engine = types.SimpleNamespace(profile_ask=lambda text: calls.append(text) or {'groups': []})
        with patch.dict(sys.modules, ingest=engine), patch.object(manuals.subprocess, 'run', side_effect=AssertionError('unexpected CLI')):
            self.assertEqual(manuals.ask('draft a guide'), {'groups': []})
        self.assertEqual(calls, ['draft a guide'])

    def test_nightly_shares_role_identity_runner_transcripts_and_budget(self):
        tree = ast.parse((HERE / 'ingest.py').read_text())
        entries = [node for node in tree.body if isinstance(node, ast.FunctionDef)
                   and node.name in ('nightly', 'night_stages', '_night_steps')]
        repo = self.root / 'wiki'
        repo.mkdir()
        transcripts = self.root / 'transcripts' / 'writer'
        calls = []
        ask_fn = lambda text: {'groups': []}
        noop = lambda *args, **kwargs: None

        class _Cap:
            def __enter__(self): return None
            def __exit__(self, *a): return False

        stub_budget = types.SimpleNamespace(
            remaining=lambda: 60, cap=lambda _d: _Cap(), stopped=lambda: False)
        env = dict(os=os, Path=Path, time=time, WORK=repo, REPO=repo, NIGHT_BUDGET=1,
                   NIGHT_ENGINE='dsh', ROOT=transcripts, CFG={'assistant': '显示名'},
                   ROUTE_DOWN=False, budget=stub_budget, log=noop,
                   bridge_data_dir=lambda: os.environ['BOTHOUSE_DATA_DIR'],
                   scold_watch=noop, scold_pass=lambda: {},
                   run=noop, split_pass=noop, state=noop, dream=noop, review=noop, restate_pass=noop, profile_ask=ask_fn)
        exec(compile(ast.Module(body=entries, type_ignores=[]), str(HERE / 'ingest.py'), 'exec'), env)
        stub_gaps = types.SimpleNamespace(night=noop, close_todos=noop)
        with patch.dict(os.environ, BOTHOUSE_DATA_DIR=str(self.root / 'data'), MANUALS_ROLE='writer'), \
             patch.dict(sys.modules, manuals=manuals, gaps=stub_gaps), \
             patch.object(manuals, 'run', side_effect=lambda **kwargs: calls.append(kwargs)):
            env['nightly'](None)
        self.assertEqual(manuals.ROLE, 'writer')
        self.assertEqual(manuals.PENDING, self.root / 'data' / 'skills' / 'pending' / 'writer')
        self.assertEqual(len(calls), 1)
        self.assertIs(calls[0]['ask_fn'], ask_fn)
        self.assertEqual(calls[0]['transcripts'], transcripts)
        self.assertGreater(calls[0]['deadline'], time.time() - 1)

    def test_marker_resolves_bot_key_to_project_and_unmarked_stays_personal(self):
        wiki = self.root / 'wiki'
        wiki.mkdir()
        data = self.root / 'data'
        (data / 'wiki').mkdir(parents=True)
        (data / 'wiki/bots.json').write_text(json.dumps({'whale': {'project': 'proj-whale'}}))
        with patch.dict(os.environ, {}, clear=True):
            self.assertEqual(manuals.role_project(wiki, data), '')
            for marker in ('.bothouse-role', '.bothouse-main'):
                with self.subTest(marker=marker):
                    marked = wiki / marker.lstrip('.')
                    marked.mkdir()
                    target = marked / marker
                    target.write_text('whale')
                    self.assertEqual(manuals.role_project(marked, data), 'proj-whale')
                    target.write_text('missing')
                    with self.assertRaises(ValueError):
                        manuals.role_project(marked, data)
                    target.write_text('')

    def test_exported_role_tools_create_pending_document_without_skill_root_file(self):
        root = Path(tempfile.mkdtemp(prefix=".manuals-test-", dir=HERE))
        self.addCleanup(shutil.rmtree, root, True)
        transcripts = root / "transcripts" / "dsh-role"
        transcripts.mkdir(parents=True)
        stamp = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
        for sid in ("session-one", "session-two"):
            rows = [
                {"type": "assistant", "timestamp": stamp, "message": {"content": [
                    {"type": "tool_use", "name": "exec", "input": {"command": "which alpha-cli"}},
                    {"type": "tool_use", "name": "exec", "input": {"command": "which alpha-cli"}},
                ]}},
            ]
            (transcripts / f"{sid}.jsonl").write_text("\n".join(json.dumps(row) for row in rows) + "\n")

        manuals.STATE = root / "state.json"
        manuals.PENDING = root / "skills" / "pending" / "dsh-role"
        manuals.SKILLS = root / "skills" / "library"
        manuals.LINKS = []
        manuals.WIKI = root / "wiki"
        manuals.MAPS = root / "maps"
        manuals.ROLE = "dsh-role"
        old_ask = manuals.ask
        manuals.ask = lambda _prompt: {"groups": [{"id": 0, "name": "alpha-cli", "description": "Use alpha-cli when needed.", "body": "Run it."}]}
        iso_env = {
            "MANUALS_TRANSCRIPTS": str(transcripts),
            "BOTHOUSE_DATA_DIR": str(root / "data"),
            "GATE_SETUP_DIR": str(root / "data"),
            "CC_DATA_DIR": str(root / "data"),
            "BOARD_DIR": str(root / "data"),
        }
        try:
            with patch.dict(os.environ, iso_env):
                result = manuals.run()
        finally:
            manuals.ask = old_ask

        draft = manuals.PENDING / "alpha-cli.md"
        self.assertTrue(draft.exists(), result)
        self.assertIn("name: alpha-cli", draft.read_text())
        self.assertFalse((manuals.SKILLS / "alpha-cli" / "SKILL.md").exists())
        self.assertTrue((manuals.WIKI / manuals.INDEX).exists())

    def test_tool_name_adapters_keep_existing_search_predicate(self):
        self.assertTrue(manuals.is_search("exec", "which alpha-cli"))
        self.assertTrue(manuals.is_search("search_files", "alpha-cli"))
        self.assertFalse(manuals.is_search("exec", "echo hello"))


class ToolGaps(unittest.TestCase):
    """11-28: watchvid was written up in the wiki but no manual's name or description named it (only one body did),
    so a role sent a video link never used it. Tools with wiki usage and no manual entry get a drafted manual."""
    def setUp(self):
        self.root = Path(tempfile.mkdtemp())
        self.saved = {key: getattr(manuals, key) for key in ('PENDING', 'SKILLS', 'LINKS', 'WIKI')}
        self.addCleanup(lambda: [setattr(manuals, key, value) for key, value in self.saved.items()])
        manuals.PENDING, manuals.SKILLS, manuals.LINKS = None, self.root / 'skills', []
        manuals.WIKI = self.root / 'wiki'
        bin_ = self.root / 'bin'
        bin_.mkdir()
        for name in ('watchvid', 'covered', 'test_x', 'peek'):
            (bin_ / name).write_text('#!/bin/sh\n')
            (bin_ / name).chmod(0o755)
        (bin_ / 'notexec').write_text('x')
        manuals.WIKI.mkdir()
        (manuals.WIKI / 'video.md').write_text(
            f'- 看视频：`{bin_}/watchvid <链接>` 出抽帧和转写\n- `{bin_}/covered` 和 `{bin_}/test_x`、`{bin_}/notexec`、'
            f'`{bin_}/gone`、`{bin_}/peek`\n')
        (manuals.SKILLS / 'bothouse-peek').mkdir(parents=True)
        (manuals.SKILLS / 'bothouse-peek' / 'SKILL.md').write_text(
            '---\nname: bothouse-peek\ndescription: 看队友进度\n---\n')
        (manuals.SKILLS / 'other').mkdir(parents=True)
        (manuals.SKILLS / 'other' / 'SKILL.md').write_text(
            '---\nname: other\ndescription: uses covered for things\n---\nwatchvid cookie is in the body only\n')

    def test_only_wiki_tools_missing_from_every_name_and_description(self):
        gaps = manuals.tool_gaps(manuals.existing())
        self.assertEqual(sorted(gaps), ['watchvid'])
        self.assertIn('video.md:1', gaps['watchvid']['lines'][0])

    def test_pass_drafts_a_manual_and_does_not_ask_twice(self):
        asked = []
        def ask(prompt):
            asked.append(prompt)
            return {'groups': [{'id': 0, 'name': 'watch-video', 'description': '看视频 watchvid',
                                'body': 'run watchvid'}]}
        seen = set()
        have = manuals.existing()
        done, rows = manuals.tools_pass(have, '2026-11-29', seen, ask_fn=ask)
        self.assertEqual(done, [('new', 'watch-video ← tool watchvid')])
        self.assertIn('watchvid', asked[0])
        self.assertTrue((manuals.SKILLS / 'watch-video' / 'SKILL.md').exists())
        self.assertEqual(seen, {'watchvid'})
        self.assertEqual(manuals.tools_pass(manuals.existing(), '2026-11-29', set(), ask_fn=ask), ([], []))
        self.assertEqual(len(asked), 1)


def _write_exec(path, content):
    path.write_text(content)
    path.chmod(0o755)
    return path


class CommandVerification(unittest.TestCase):
    """Verify generic CLI executable & subcommand checks across draft/append/tidy and trajectory extraction."""

    def setUp(self):
        self.root = Path(tempfile.mkdtemp())
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.saved = {key: getattr(manuals, key) for key in (
            'STATE', 'PENDING', 'SKILLS', 'LINKS', 'WIKI', 'MAPS', 'ROLE')}
        manuals.PENDING = None
        manuals.SKILLS = self.root / "skills"
        manuals.LINKS = []
        manuals.WIKI = self.root / "wiki"
        manuals.STATE = self.root / "state.json"
        self.addCleanup(lambda: [setattr(manuals, key, value) for key, value in self.saved.items()])
        self.addCleanup(manuals._clear_cmd_cache)

        # Fake board wrapper + board.py (mirrors real wrapper -> board.py dispatch)
        gate = self.root / "gate"
        gate.mkdir()
        (gate / "board.py").write_text(
            "#!/usr/bin/env python3\nimport sys\n"
            "USAGE = '  board list --all\\n  board add <t>\\n  board update <id> <s>\\n  board done <id>\\n'\n"
            "argv = sys.argv\n"
            "if len(argv) < 2 or argv[1] in ('-h', '--help'):\n"
            "    print(USAGE); sys.exit(1)\n"
            "cmd = argv[1]\n"
            "if cmd in ('list', 'ls'): pass\n"
            "elif cmd == 'add': pass\n"
            "elif cmd == 'update': pass\n"
            "elif cmd == 'done': pass\n"
            "else: print(USAGE); sys.exit(1)\n"
        )
        _write_exec(self.bin / "board", f"#!/bin/sh\nd={self.bin}\nexec {sys.executable} \"$d/../gate/board.py\" \"$@\"\n")

        # Fake th with CMDS table
        _write_exec(self.bin / "th", (
            f"#!{sys.executable}\nimport sys\n"
            "CMDS = {'give': 1, 'back': 1, 'ok': 1, 'no': 1, 'again': 1, 'say': 1, 'ask': 1, 'goal': 1}\n"
            "if len(sys.argv) < 2 or sys.argv[1] not in CMDS:\n"
            "    print('  th give --notes <f> \"<t>\"\\n  th back --id <n> --file <f>')\n"
            "    sys.exit(1)\n"
        ))

        # Fake bothouse multi-level CLI (with hidden top-level commands + level-2 closed sets + open vent)
        _write_exec(self.bin / "bothouse", (
            f"#!{sys.executable}\nimport sys\n"
            "ROOT = 'Usage:\\n  bothouse [flags]\\n  bothouse <command> [args]\\n\\nCommands:\\n"
            "  config   Manage config\\n    apply  Apply config\\n  cron     Manage cron\\n'\n"
            "SUBS = {\n"
            "  'config': 'Usage: bothouse config <subcommand>\\n\\nSubcommands:\\n"
            "  format  Format config (alias: fmt)\\n  apply   Apply config\\n  path    Show path\\n',\n"
            "  'channel': 'Usage: bothouse channel create <name>\\n\\n  create  create channel\\n',\n"
            "  'workspace': 'Usage: bothouse workspace <new|list|check> [<id>]\\n',\n"
            "  'vent': 'usage:\\n  bothouse vent \"<一句话>\"\\n  bothouse vent list\\n',\n"
            "  'cron': 'Usage: bothouse cron <command>\\n\\nCommands:\\n  add  Add\\n  list  List\\n',\n"
            "}\n"
            "args = sys.argv[1:]\n"
            "if not args or args[0] in ('-h', '--help'):\n"
            "    print(ROOT); sys.exit(0)\n"
            "sub = args[0]\n"
            "if sub not in SUBS:\n"
            "    print(f'Error: unknown top-level command: {sub}\\n\\n' + ROOT); sys.exit(1)\n"
            "if len(args) > 1 and args[1] in ('-h', '--help'):\n"
            "    print(SUBS[sub]); sys.exit(0)\n"
        ))

        # Fake open-arg1 tool (later <id> <delay> "<msg>")
        _write_exec(self.bin / "later", (
            "#!/bin/sh\n"
            "echo '用法：later <任务板编号> <延时如 10m> \"<到点要做什么>\"' >&2\n"
            "exit 1\n"
        ))

        # Fake grep/sh wrappers so standard pipeline commands resolve under isolated MANUALS_CMD_PATH
        for tool in ("grep", "sh", "zsh", "env", "ssh"):
            real = shutil.which(tool)
            if real:
                (self.bin / tool).symlink_to(real)

        self.env_patch = patch.dict(os.environ, MANUALS_CMD_PATH=str(self.bin), MANUALS_NO_COMMIT="1")
        self.env_patch.start()
        self.addCleanup(self.env_patch.stop)
        manuals._clear_cmd_cache()

    def test_positive_steps_intercept_fake_subcommands_and_missing_bins(self):
        body = (
            "先用 `board show 123` 看详情。\n\n"
            "## 起步\n"
            "- 子命令同样有 update / show / done / list（`board`）。\n"
            "- 状态查 `th status --id 123`。\n"
            "- 桥命令 `bothouse board list`、`bothouse channel history`。\n"
            "- 跑不存在工具 `ghost-cli --run`。\n"
            "```bash\n"
            "missing_tool --flag\n"
            "```\n\n"
            "## 坑\n"
            "- 别 grep jsonl，一律 `board show 999`。\n"
            "- `bothouse later --help` 也能出帮助。\n\n"
            "## 出处\n"
            "- aaaaaaaa.jsonl:1\n"
        )
        bad = manuals.bad_cmds(body)
        joined = "\n".join(bad)
        self.assertIn("board 无子命令 show", joined)
        self.assertIn("th 无子命令 status", joined)
        self.assertIn("bothouse 无子命令 board", joined)
        self.assertIn("bothouse channel 无子命令 history", joined)
        self.assertIn("命令不存在：ghost-cli", joined)
        self.assertIn("命令不存在：missing_tool", joined)
        self.assertIn("bothouse 无子命令 later", joined)
        # Positive section with negative wording still flagged (belongs in ## 坑, not ## 起步)
        pos_neg = "## 起步\n- 看一条：`board list --all`（没有 `board show` 子命令）。\n"
        self.assertTrue(any("board 无子命令 show" in x for x in manuals.bad_cmds(pos_neg)))

    def test_pitfall_counterexamples_not_false_positived(self):
        body = (
            "查单条用 `board list --all | grep '#<编号>'`。\n\n"
            "## 起步\n"
            "- `board list --all | grep '#123'`\n"
            "- `th give --notes task.md \"做这件事\"`\n\n"
            "## 坑\n"
            "- 没有 `board show` 子命令，查单条用 `board list --all | grep '#<编号>'`。\n"
            "- `th status --id <编号>` 不是 th 的子命令，不要用。\n"
            "- 别先 `bothouse board --help`，白走两步。\n"
            "- `bothouse channel history`、`bothouse history` 都不是桥的子命令，不要再试。\n"
            "- `ghost-cli --run` 不存在，别跑。\n\n"
            "## 出处\n"
            "- aaaaaaaa.jsonl:1\n"
        )
        self.assertEqual(manuals.bad_cmds(body), [])

    def test_valid_commands_env_prefix_and_non_command_prose_pass(self):
        body = (
            "用 `board list --all` 或 `th give --notes a.md \"task\"`。\n\n"
            "## 起步\n"
            "- `board list --all | grep '#3085'`\n"
            "- `FOO=1 BAR=2 th give --notes a.md \"task\"`\n"
            "- `env FOO=1 th back --id 1 --file back.md`\n"
            "- `W=$(board list --all | grep '#1'); N=$((a + 1)); echo \"$W\"`\n"
            "- `zsh -ic 'board list --all'`\n"
            "- `bothouse config apply`、`bothouse config fmt`、`bothouse channel create test`\n"
            "- `bothouse workspace check --board 1`、`bothouse vent \"卡住了\"`、`bothouse vent list`\n"
            "- `later 123 10m \"复查\"`\n"
            "- 聊天里发 `/model astra`；源码里以 `bothouse fork` 注释标出。\n"
            "- 查 VPS 状态：`systemctl is-active demo.timer` 或 `ssh vps 'docker ps'`。\n"
            "```\n"
            "[model_aliases]\n"
            "astra = \"gpt-6.3-astra\"\n"
            "```\n"
            "```bash\n"
            "FOO=1 th give --notes a.md \"ok\"\n"
            "./local-script.sh <<'PY'\n"
            "not_a_cmd_inside_heredoc\n"
            "PY\n"
            "```\n\n"
            "## 坑\n"
            "- 暂无。\n\n"
            "## 出处\n"
            "- aaaaaaaa.jsonl:1\n"
        )
        self.assertEqual(manuals.bad_cmds(body), [])
        # Env-prefixed and $(...) invalid subcommands MUST still be caught
        self.assertTrue(manuals.bad_cmds("## 起步\n- `FOO=1 BAR=2 th status --id 1`\n"))
        self.assertTrue(manuals.bad_cmds("## 起步\n- `W=$(board show 2902 | head -5)`\n"))
        self.assertTrue(manuals.bad_cmds("## 起步\n- `zsh -ic 'board show 1'`\n"))
        # Shell -c wrappers are unwrapped: the result must not depend on whether zsh/bash is installed
        for shell in ("zsh", "bash"):
            (self.bin / shell).unlink(missing_ok=True)
        manuals._clear_cmd_cache()
        self.assertEqual(manuals.bad_cmds("## 起步\n- `zsh -ic 'board list --all'`\n- `bash -lc 'th give --notes a.md x'`\n"), [])
        self.assertTrue(any("board 无子命令 show" in x for x in manuals.bad_cmds("## 起步\n- `bash -lc 'board show 1'`\n")))
        self.assertTrue(any("命令不存在：ghost-cli" in x for x in manuals.bad_cmds("## 起步\n- `zsh -c 'ghost-cli run'`\n")))

    def test_write_new_append_and_tidy_enforce_command_verification(self):
        bad_body = (
            "用 `board show <id>` 查详情。\n\n"
            "## 起步\n- `board show 123`\n\n## 坑\n- 暂无。\n\n## 出处\n- aaaaaaaa.jsonl:1\n"
        )
        good_body = (
            "用 `board list --all` 查详情。\n\n"
            "## 起步\n- `board list --all | grep '#123'`\n\n"
            "## 坑\n- 没有 `board show` 子命令，别用。\n\n## 出处\n- aaaaaaaa.jsonl:1\n"
        )
        # 1. write_new refuses invalid body without ask_fn
        with self.assertRaises(ValueError):
            manuals.write_new({"name": "btest", "description": "desc", "body": bad_body}, "2026-12-14", {"targets": {"board"}})
        self.assertFalse((manuals.SKILLS / "btest" / "SKILL.md").exists())

        # 2. write_new retries once with failure reason when ask_fn fixes it
        prompts = []
        def fix_ask(p):
            prompts.append(p)
            return {"body": good_body}
        name, _, path = manuals.write_new(
            {"name": "btest", "description": "desc", "body": bad_body},
            "2026-12-14", {"targets": {"board"}}, ask_fn=fix_ask,
        )
        self.assertEqual(name, "btest")
        self.assertTrue(path.exists())
        self.assertEqual(len(prompts), 1)
        self.assertIn("board 无子命令 show", prompts[0])

        # 3. write_append rejects positive bad command lines, keeps pitfall warnings
        have = manuals.existing()
        with self.assertRaises(ValueError):
            manuals.write_append({"append": "btest", "add": "- 查状态用 `th status --id 1`"}, "2026-12-14", have)
        manuals.write_append(
            {"append": "btest", "add": "- `th status` 不是子命令，不要用\n- 错行：`board show 1`"},
            "2026-12-14", have,
        )
        appended = path.read_text()
        self.assertIn("th status", appended)
        self.assertNotIn("错行：`board show 1`", appended)

        # 4. needs_tidy & check_tidy & tidy retry on fake commands
        bad_doc = "---\nname: btest\ndescription: desc\n---\n" + bad_body + "\n"
        path.write_text(bad_doc)
        self.assertTrue(manuals.needs_tidy(bad_doc))
        why = manuals.check_tidy(bad_doc, bad_body)
        self.assertTrue(any("board 无子命令 show" in w for w in why))

        tidy_prompts = []
        # Make doc slightly longer so tidy length check passes
        padded_old = "---\nname: btest\ndescription: desc\n---\n" + bad_body + "\n## 补充（2026-12-14，自动）\n- 重复说明很长很长很长很长很长很长很长。\n"
        path.write_text(padded_old)
        def tidy_ask(p):
            tidy_prompts.append(p)
            return {"body": bad_body if len(tidy_prompts) == 1 else good_body}
        self.assertTrue(manuals.tidy(path, "2026-12-14", ask_fn=tidy_ask))
        self.assertEqual(len(tidy_prompts), 2)
        self.assertIn("board 无子命令 show", tidy_prompts[1])
        self.assertEqual(manuals.bad_cmds(manuals.split_doc(path.read_text())[1]), [])

    def test_trajectory_marks_failed_trials_and_skips_them_as_got(self):
        ses = self.root / "8bcaa203.jsonl"
        ts = "2026-12-14T10:00:00Z"
        rows = [
            {"type": "assistant", "timestamp": ts, "message": {"content": [
                {"type": "tool_use", "id": "u1", "name": "Bash", "input": {"command": "which board"}},
                {"type": "tool_use", "id": "u2", "name": "Bash", "input": {"command": "board --help"}},
                {"type": "tool_use", "id": "u3", "name": "Bash", "input": {"command": "board show 2902 2>/dev/null; th status --id 2902 2>/dev/null"}},
                {"type": "tool_use", "id": "u4", "name": "Bash", "input": {"command": "board list --all | grep '#2902'"}},
            ]}},
            {"type": "user", "timestamp": ts, "message": {"content": [
                {"type": "tool_result", "tool_use_id": "u3", "is_error": True, "content": "Exit code 1"},
                {"type": "tool_result", "tool_use_id": "u4", "is_error": False, "content": "#2902 working"},
            ]}},
        ]
        ses.write_text("\n".join(json.dumps(r) for r in rows) + "\n")
        recs = manuals.records(ses, 0, time.time() + 86400)
        self.assertEqual(len(recs), 4)
        self.assertTrue(recs[2][4])  # tool_result is_error captured
        eps = manuals.episodes(recs)
        self.assertEqual(len(eps), 1)
        # got must skip failed u3 (board show) and select valid u4 (board list --all)
        last_cmd = eps[0]["calls"][-1][3]
        self.assertIn("board list --all", last_cmd)
        self.assertNotIn("board show", last_cmd)

        # Even if a failed call appears inside search calls (e.g. mixed with ls -d), evidence tags it
        bad_ep = {"line": 1, "t": recs[0][1], "targets": {"board"}, "calls": [recs[2], recs[3]]}
        ev = manuals.evidence({"sessions": {"8bcaa203": [(ses, bad_ep)]}}, 4000)
        self.assertIn("[失败试错，勿写进正面步骤：", ev)
        # Normalized sessionlog record without tool_result still flags invalid subcommand statically
        ev_static = manuals.evidence({"sessions": {"s2": [(ses, {
            "line": 1, "t": recs[0][1], "targets": {"board"},
            "calls": [(1, recs[0][1], "Bash", "board show 2902 2>/dev/null")],
        })]}}, 4000)
        self.assertIn("board 无子命令 show", ev_static)


if __name__ == "__main__":
    unittest.main()
