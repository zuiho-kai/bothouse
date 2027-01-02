"""th 回归：任务文件缺节不派；派活上板、认领工作区、开工提示只给任务文件和一条交回命令；
交回首行自动带任务号。桥是假脚本，任务板和数据目录都在临时目录里。"""
import datetime, hashlib, json, os, subprocess, sys, tempfile, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
TASK = "## 用户原话\n把列表接口改成分页\n\n## 验收标准\n1. curl 返回 page 字段\n\n## 停止条件\n交回即可\n"


class ThTest(unittest.TestCase):
    def setUp(self):
        self.make_sandbox()

    def make_sandbox(self):
        self.root = root = Path(tempfile.mkdtemp())
        for d in ("setup", "board", "data", "bin"):
            (root / d).mkdir()
        self.calls = root / "calls.jsonl"
        fake = root / "bin" / "cc-connect"
        fake.write_text(f"#!{sys.executable}\nimport json,sys\nimport os,pathlib\na=sys.argv[1:]\n"
                        f"open({str(self.calls)!r},'a').write(json.dumps({{'argv':a,'stdin':sys.stdin.read() if a[:2]==['workspace','exit'] else '','project':os.environ.get('CC_PROJECT')}})+'\\n')\n"
                        # fail-<命令>-<子命令>：内容「项目|报错」，这个项目（* 是谁都算）跑这条就报错
                        f"bad=pathlib.Path({str(root)!r})/('fail-'+'-'.join(a[:2]))\n"
                        "who,_,err=bad.read_text().partition('|') if bad.exists() else ('','','')\n"
                        "if who in ('*',os.environ.get('CC_PROJECT')): sys.exit(err)\n"
                        f"tiers=pathlib.Path({str(root)!r})/'tiers.json'\n"
                        f"pool=pathlib.Path({str(root)!r})/'pool.json'\n"
                        "if a[:2]==['workspace','list'] and pool.exists(): print(pool.read_text()); sys.exit()\n"
                        "if a[:2]==['workspace','list']: print(json.dumps({'parent':'test:100','pool':[{'id':'900','name':'工作区1','open':0}]}))\n"
                        "elif a[:2]==['workspace','check']: print(json.dumps({'allowed':True,'message':'current task verified'}))\n"
                        "elif a[:2]==['model','list']: print(json.dumps({'models':[{'Name':'opus-x'},{'Name':'haiku-y'}],**(json.loads(tiers.read_text()) if tiers.exists() else {})}))\n"
                        "elif a[:2]==['model','set']: print(json.dumps({'ok':True}))\n"
                        "else: print('ok')\n")
        fake.chmod(0o755)
        self.env = {"PATH": f"{root / 'bin'}:/usr/bin:/bin", "HOME": str(root), "GATE_SETUP_DIR": str(root / "setup"),
                    "BOARD_DIR": str(root / "board"), "BOTHOUSE_DATA_DIR": str(root / "data"), "CC_DATA_DIR": str(root / "data"),
                    "CC_BIN": str(fake), "CC_PROJECT": "lead-proj", "CC_SESSION_KEY": "test:100"}
        self.human('把列表接口改成分页')

    def human(self, content, **metadata):
        event = dict(source='bridge', type='message', project='lead-proj', session_key='test:100',
                     time=datetime.datetime.now().astimezone().isoformat(), text=content,
                     data={'human': True, 'trigger': 'user', **metadata})
        (self.root / 'data' / 'events.jsonl').write_text(json.dumps(event, ensure_ascii=False) + '\n')

    def request(self, path, words, acceptance='核对结果'):
        self.human(words)
        path.write_text(f'## 用户原话\n{words}\n\n## 验收标准\n{acceptance}\n\n## 停止条件\n交回即可\n')

    def test_soft_dispatch_failures_are_logged_and_still_dispatched(self):
        cases = [('（附图 1 张）', '修改列表接口'), ('为什么列表接口失败？', '为什么列表接口失败？'),
                 ('同事说「修改列表接口」', '同事说「修改列表接口」'), ('看看列表接口', '看看列表接口\n内部建议：修改列表接口'),
                 ('[replying to bot: 建议修改导出接口]\ngo', 'go'), ('go', 'go')]
        for words, quote in cases:
            with self.subTest(words=words):
                self.soft_case('request.md', words, '修改列表接口', acceptance='修改列表接口', quote=quote)
        self.make_sandbox()
        path = self.root / 'request.md'
        self.request(path, '修改列表接口')
        self.human('修改列表接口', human=False)
        result = self.th('give', '--notes', str(path), '修改列表接口')
        self.assert_soft_dispatch(result, '修改列表接口')

    def test_deliverable_discussion_misses_are_logged_not_blocked(self):
        for words in ('先讨论怎么做会议材料', '给我讨论一下会议材料', '给我做会议材料可以吗？'):
            with self.subTest(words=words):
                self.soft_case('deliverable.md', words, '制作会议材料')
        self.make_sandbox()
        path = self.root / 'deliverable.md'
        words = '给我做一张会议议程卡，留时间讨论计划。'
        self.request(path, words)
        result = self.th('give', '--notes', str(path), words)
        self.assert_clean_dispatch(result)

    def test_reuse_preface_misses_are_logged_not_blocked(self):
        for words in ('沿用旧版样式，先讨论要做什么', '参考旧版，帮团队分析制作议程卡的成本',
                      '复用旧版，帮我确认团队是否制作议程卡', '按照旧版，帮团队判断制作议程卡的成本',
                      '参考旧版，帮团队先别做议程卡', '沿用旧版，帮团队讨论制作议程卡的成本',
                      '复用旧版，帮团队做一张议程卡可以吗？', '参照旧版，不要帮团队做议程卡',
                      '同事说，沿用旧版，帮团队做议程卡', '如果沿用旧版，帮团队做议程卡，留时间讨论计划'):
            with self.subTest(words=words):
                self.soft_case('reuse.md', words, '制作议程卡', acceptance='制作议程卡')
        self.make_sandbox()
        path = self.root / 'reuse.md'
        words = '沿用旧版样式，帮设计组做一张议程卡，留时间讨论计划。'
        self.request(path, words, '制作议程卡')
        result = self.th('give', '--notes', str(path), words)
        self.assert_clean_dispatch(result)

    def test_embedded_topic_misses_are_logged_not_blocked(self):
        for words in ('参考模板，帮小组做一份讲义可以吗，讨论水为什么结冰',
                      '先讨论为什么要做讲义', '做一份讲义，讨论水为什么结冰，可以吗？',
                      '做一份讲义，讨论水为什么结冰，先别做', '做一份讲义，怎么分配时间？',
                      '做一份讲义，能不能改成讨论水为什么结冰'):
            with self.subTest(words=words):
                self.soft_case('topic.md', words, '制作讲义', acceptance='制作讲义')
        words = '参考模板，帮小组做一份讲义，共三十分钟，回顾实验并讨论水为什么结冰，怎么取舍交给负责人定。'
        self.soft_case('topic.md', words, '制作讲义', acceptance='制作讲义，回顾十分钟')
        self.make_sandbox()
        path = self.root / 'topic.md'
        self.request(path, words, '制作讲义，回顾实验并讨论结冰')
        result = self.th('give', '--notes', str(path), '制作讲义')
        self.assert_clean_dispatch(result)

    def test_reminder_misses_are_logged_not_blocked(self):
        reply = '[replying to bot: 当前导出缺字段。应该改成导出完整列表。]\n'
        for prefix in ('你改了吗', '你能不能改', '为什么没修好', '你不要改', '他说你直接改呀', '「你直接改呀」', '你可以改吗'):
            with self.subTest(prefix=prefix):
                words = prefix + '，为什么还要我说'
                self.soft_case('reminder.md', words, '修改导出完整列表', event=reply + words)
        words = '那你自动改呀，为什么还要我提醒？'
        self.soft_case('reminder.md', words, '修改导出完整列表')
        self.soft_case('reminder.md', words, '修改通知配色', event=reply + words)
        self.make_sandbox()
        path = self.root / 'reminder.md'
        self.request(path, words)
        self.human(reply + words)
        result = self.th('give', '--notes', str(path), '修改导出完整列表')
        self.assert_clean_dispatch(result)
        self.assertIn('应该改成导出完整列表', self.prompt())

    def test_reminder_after_explicit_subject(self):
        path = self.root / 'subject.md'
        self.request(path, '请修改列表接口，怎么还要我催？')
        result = self.th('give', '--notes', str(path), '修改列表接口')
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_notice_task_misses_are_logged_not_blocked(self):
        history = ('（频道里你上次看到之后的消息，按时间顺序）\n'
                   '[04:39，30 分钟前] assistant（bot）: 记忆夜里有拿不准的，你有空看一眼：\n'
                   '今晚新冒出的加规矩候选（不回就不加）：\n- 把「调整导出格式」加进规则\n\n（最新，回这条）\n')
        words = '这些事不要问我，我会看吗？把这产品改掉，太麻烦了'
        for task in ('调整导出格式', '关闭夜间账单推送', '关闭夜间规则候选推送并重启服务',
                     '修改通知机制，故障告警和规则候选不再推给用户'):
            with self.subTest(task=task):
                self.soft_case('notice.md', words, task, event=history + words)
        self.make_sandbox()
        path = self.root / 'notice.md'
        self.request(path, words)
        self.human(history + words)
        result = self.th('give', '--notes', str(path), '修改通知机制，内部疑项和加规矩候选不再推给用户，保留故障告警')
        self.assert_clean_dispatch(result)
        self.assertIn('仅限已确认事项', self.prompt())

    def test_colloquial_change_misses_are_logged_not_blocked(self):
        reply = '[replying to assistant: 上次提示有误。发一句「关闭夜间规则候选和记忆疑项推送，保留故障告警」即可。]\n'
        task = '关闭夜间规则候选和记忆疑项推送，保留故障告警'
        for words in ('先别改，把这个关掉', '把这个关掉，禁止修改', '为什么要把这个关掉？',
                      '只是问原因，把这个关掉吗？', '「把这个关掉」', '同事说，把这个关掉', '（附图 1 张）',
                      '截图里说，把这个关掉', '把这个关掉，可以吗？', '不要问我，我会看吗？'):
            with self.subTest(words=words):
                self.soft_case('close.md', words, task, event=reply + words)
        words = '这个东西也没人看的，产品上也把这个给它关掉，太烦了'
        self.soft_case('close.md', words, task)
        for other in ('关闭故障告警', '关闭夜间账单推送', '修改记忆疑项推送样式',
                      '关闭故障告警，保留规则候选推送', '关闭规则候选和故障告警'):
            with self.subTest(task=other):
                self.soft_case('close.md', words, other, event=reply + words)
        self.make_sandbox()
        path = self.root / 'close.md'
        self.request(path, words)
        self.human(reply + words)
        result = self.th('give', '--notes', str(path), task)
        self.assert_clean_dispatch(result)
        self.assertIn('仅限已确认事项', self.prompt())

    def test_read_scope_and_quoted_approval(self):
        path = self.root / 'read.md'
        self.request(path, '查一下列表接口失败原因', '说明原因，不改代码')
        result = self.th('give', '--notes', str(path), '调查列表接口失败原因')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('仅限只读调查', self.prompt())
        before = self.bridge_calls()
        self.assertEqual(self.th('say', '1', '修改列表接口').returncode, 3)
        self.assertEqual(self.th('say', '1', '把这个关掉').returncode, 3)
        self.assertEqual(self.bridge_calls(), before)
        path = self.root / 'approved.md'
        self.request(path, 'go', '核对导出格式')
        self.human('（最新，回这条）\n[replying to bot: 建议修改导出格式。]\ngo')
        result = self.th('give', '--notes', str(path), '修改导出格式')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('建议修改导出格式', self.prompt())

    def test_truncated_message_without_matching_body_is_logged_not_blocked(self):
        path, event = self.truncated_approval()
        result = self.th('give', '--notes', str(path), '修复列表接口')
        self.assert_soft_dispatch(result, '修复列表接口')

        self.make_sandbox()
        path, event = self.truncated_approval()
        sessions = self.root / 'data' / 'sessions'
        sessions.mkdir(exist_ok=True)
        tail = '[replying to bot: 先前有人给了建议。\n建议修复列表接口，避免重复提交。]\ngo'
        message = dict(timestamp=event['time'], role='user', content='旧消息' * 160 + '（最新，回这条）\n' + tail)
        (sessions / 'lead-proj_a.json').write_text(json.dumps({
            'user_sessions': {'test:100': ['s1']}, 'sessions': {'s1': {'history': [message]}}}))
        result = self.th('give', '--notes', str(path), '修复列表接口')
        self.assert_clean_dispatch(result)

    def test_read_scope_misses_are_logged_not_blocked(self):
        for words in ('只查有没有安排开发列表接口', '要不要安排开发列表接口？', '暂缓安排开发列表接口'):
            with self.subTest(words=words):
                self.soft_case('scope.md', words, '实现列表接口', acceptance='实现列表接口')
        self.make_sandbox()
        path = self.root / 'scope.md'
        self.request(path, '安排开发列表接口，已有的复用。另交一份新文件 列表差距核查表.md。', '写列表差距核查表')
        result = self.th('give', '--notes', str(path), '制作列表差距核查表')
        self.assert_clean_dispatch(result)

    def test_cross_role_dispatch_remains_hard_blocked(self):
        path = self.root / 'cross-role.md'
        self.request(path, '修改列表接口')
        event_path = self.root / 'data' / 'events.jsonl'
        event = json.loads(event_path.read_text())
        event['project'] = 'other-proj'
        event_path.write_text(json.dumps(event, ensure_ascii=False) + '\n')
        result = self.th('give', '--notes', str(path), '修改列表接口')
        self.assertEqual(result.returncode, 3, result.stderr)
        self.assertIn('最新真人消息属于另一个接话角色', result.stderr)
        self.assertEqual(self.board(), [])
        self.assertEqual(self.bridge_calls(), [])

    def test_unverified_user_forward_cannot_park_existing_work(self):
        self.give_one()
        before = self.bridge_calls()
        self.assertEqual(self.th('say', '--user', '1', '修改导出格式').returncode, 3)
        self.assertEqual(self.bridge_calls(), before)

    def th(self, *args, stdin=None):
        return subprocess.run([sys.executable, "-I", str(HERE / "th"), *args], input=stdin, capture_output=True, text=True,
                              env=self.env, cwd=self.root, timeout=30)

    def bridge_calls(self):
        return [json.loads(l) for l in self.calls.read_text(encoding="utf-8").splitlines()] if self.calls.exists() else []

    def board(self):
        f = self.root / "board" / "board.jsonl"
        return [json.loads(l) for l in f.read_text(encoding="utf-8").splitlines() if l.strip()] if f.exists() else []

    def soft_fails(self):
        f = self.root / "data" / "dispatch-soft-fails.jsonl"
        return [json.loads(l) for l in f.read_text(encoding="utf-8").splitlines() if l.strip()] if f.exists() else []

    def assert_soft_dispatch(self, result, task):
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('提醒（不拦）：派单校验没认出依据', result.stderr)
        self.assertEqual(len(self.board()), 1)
        self.assertTrue(any(c['argv'][:2] == ['workspace', 'claim'] for c in self.bridge_calls()))
        fails = self.soft_fails()
        self.assertTrue(fails)
        self.assertEqual(fails[-1]['task'], task)

    def assert_clean_dispatch(self, result):
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn('提醒（不拦）：派单校验没认出依据', result.stderr)

    def soft_case(self, filename, words, task, acceptance='核对结果', quote=None, event=None):
        self.make_sandbox()
        path = self.root / filename
        self.request(path, words if quote is None else quote, acceptance)
        self.human(words if event is None else event)
        result = self.th('give', '--notes', str(path), task)
        self.assert_soft_dispatch(result, task)

    def truncated_approval(self):
        path = self.root / 'approved.md'
        self.request(path, 'go')
        event_path = self.root / 'data' / 'events.jsonl'
        event = json.loads(event_path.read_text())
        event['time'] = datetime.datetime.now().astimezone().replace(microsecond=801720).isoformat().replace('.801720', '.80172')
        tail = '[replying to bot: 先前有人给了建议。\n建议修复列表接口，避免重复提交。]\ngo'
        event.update(text='旧消息' * 160 + '...', request_digest=hashlib.sha256(tail.encode()).hexdigest())
        event_path.write_text(json.dumps(event))
        return path, event

    def test_late_back_checks_state_before_reading_or_exiting(self):
        (self.root / "fail-workspace-check").write_text("*|task is closed; no remaining work")
        result = self.th("back", "--id", "2935", "--file", str(self.root / "missing.md"))
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("task is closed", result.stderr)
        self.assertFalse(any(call["argv"][:2] == ["workspace", "exit"] for call in self.bridge_calls()))

    def test_stale_again_checks_state_before_reopening(self):
        (self.root / "fail-workspace-check").write_text("*|old workspace cannot reopen this task")
        result = self.th("again", "2935", "continue old handoff")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("old workspace", result.stderr)
        self.assertEqual(self.board(), [])
        self.assertEqual([call["argv"][:2] for call in self.bridge_calls()], [["workspace", "check"]])

    def test_no_without_conclusion_refused(self):
        r = self.th("no", "1", "第 2 条没过")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn('th no 1 "能定：', r.stderr)
        self.assertNotIn("暂停", r.stderr)
        for part in ("现在能定什么", "还缺什么", "下一棒是谁"):
            self.assertIn(part, r.stderr)

    def test_give_refuses_a_task_file_without_acceptance(self):
        p = self.root / "t.md"
        p.write_text("## 用户原话\n改分页\n", encoding="utf-8")
        r = self.th("give", "--notes", str(p), "改分页")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("验收标准", r.stderr)
        self.assertEqual(self.board(), [])
        self.assertEqual(self.bridge_calls(), [])

    def test_give_puts_the_task_on_the_board_and_wakes_the_workspace(self):
        p = self.root / "t.md"
        p.write_text(TASK, encoding="utf-8")
        r = self.th("give", "--notes", str(p), "--short", "列表分页", "列表接口改分页")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("只能确认已接", r.stdout)
        self.assertIn("送达回执前不要报完成", r.stdout)
        items = self.board()
        self.assertEqual(len(items), 1)
        it = items[0]
        self.assertEqual(it["ws"], "test:900")
        calls = [c["argv"] for c in self.bridge_calls()]
        claim = next(a for a in calls if a[:2] == ["workspace", "claim"])
        self.assertIn(str(it["id"]), claim)
        timer = next(a for a in calls if a[:2] == ["timer", "add"])
        prompt = timer[timer.index("--prompt") + 1]
        self.assertIn("--handoff", timer)
        self.assertIn(f"th back --id {it['id']} --file", prompt)
        self.assertIn("把列表接口改成分页", prompt)
        for old in ("骨架", "旧定案", "我加的"):
            self.assertNotIn(old, prompt)

    def test_give_records_structured_review_target_and_kind(self):
        p = self.root / "t.md"
        p.write_text(TASK, encoding="utf-8")
        # Review-like title or short without explicit --review-target / --kind must be rejected cleanly before board add.
        for short, title in [
            ("示例模块复审加固", "示例模块复审加固两项"),
            ("复审按钮", "给看板加复审按钮"),
            ("终审检查", "发版前终审清单"),
            ("代码审查", "接口代码审查"),
            ("独立审查", "安全独立审查"),
            ("独立复核", "性能独立复核"),
            ("交叉审查", "策略交叉审查"),
            ("审稿改造", "审稿流程改造"),
            ("只读复核", "非作者只读复核模块改动"),
            ("模块审查", "配置变更只读审查"),
            ("独立评审", "接口设计独立评审"),
            ("方案评审", "示例模块列表改造"),
            ("数据复核", "示例模块列表改造"),
        ]:
            r_miss = self.th("give", "--notes", str(p), "--short", short, title)
            self.assertNotEqual(r_miss.returncode, 0, f"expected rejection for ({short!r}, {title!r})")
            self.assertIn("--review-target", r_miss.stderr)
            self.assertIn("--kind", r_miss.stderr)
        self.assertEqual(len(self.board()), 0)

        r = self.th("give", "--notes", str(p), "--short", "复审101", "--review-target", "#101", "非作者只读复审列表接口改分页")
        self.assertEqual(r.returncode, 0, r.stderr)
        it = self.board()[-1]
        self.assertEqual(it.get("review_target"), 101)
        self.assertEqual(it.get("task_kind"), "review")

        p2 = self.root / "t2.md"
        p2.write_text(TASK, encoding="utf-8")
        self.request(p2, "给看板加复审按钮")
        r_task = self.th("give", "--notes", str(p2), "--goal", "none", "--short", "复审按钮", "--kind", "task", "给看板加复审按钮")
        self.assertEqual(r_task.returncode, 0, r_task.stderr)
        it_task = self.board()[-1]
        self.assertNotIn("review_target", it_task)
        self.assertEqual(it_task.get("task_kind"), "task")

        p3 = self.root / "t3.md"
        p3.write_text(TASK, encoding="utf-8")
        self.request(p3, "独立审查权限方案文档")
        r_rev = self.th("give", "--notes", str(p3), "--goal", "none", "--short", "方案审查", "--kind", "review", "独立审查权限方案文档")
        self.assertEqual(r_rev.returncode, 0, r_rev.stderr)
        it_rev = self.board()[-1]
        self.assertNotIn("review_target", it_rev)
        self.assertEqual(it_rev.get("task_kind"), "review")

        r_bad = self.th("give", "--notes", str(p), "--short", "坏复审", "--review-target", "bad", "列表接口改分页")
        self.assertNotEqual(r_bad.returncode, 0)
        r_zero = self.th("give", "--notes", str(p), "--short", "坏复审", "--review-target", "0", "列表接口改分页")
        self.assertNotEqual(r_zero.returncode, 0)
        r_conflict = self.th("give", "--notes", str(p), "--short", "冲突", "--review-target", "#101", "--kind", "task", "列表接口改分页")
        self.assertNotEqual(r_conflict.returncode, 0)

    def test_give_stops_a_task_close_to_one_still_running_in_this_channel(self):
        # 12-09 #2628/#2629：同频道隔 2 分钟派了改同两处的活
        p = self.root / "t.md"
        p.write_text(TASK, encoding="utf-8")
        first = "九问版 BotHouse 修三处：队友消息露本机完整路径、进度卡上的内部词、应用卡片名被截断"
        self.request(p, '修复九问版 BotHouse 内部信息裸露')
        self.assertEqual(self.th("give", "--notes", str(p), first).returncode, 0)
        second = "修九问版 BotHouse 两处内部信息裸露：消息里的本机路径、进度卡上的 CC/运行次数"
        r = self.th("give", "--notes", str(p), second)
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("#1", r.stderr)
        self.assertIn("不重", r.stderr)
        self.assertEqual(len(self.board()), 1)
        self.request(p, '修复九问版 BotHouse 内部信息裸露', '和 #1 不重：这件只改应用卡片名')
        self.assertEqual(self.th("give", "--notes", str(p), second).returncode, 0, "写了不重的理由照常交")
        self.assertEqual(len(self.board()), 2)

    def test_give_lets_an_unrelated_task_through_and_kickoff_says_return_when_met(self):
        p = self.root / "t.md"
        p.write_text(TASK, encoding="utf-8")
        self.assertEqual(self.th("give", "--notes", str(p), "列表接口改分页").returncode, 0)
        self.request(p, '修改安装向导第一屏')
        r = self.th("give", "--notes", str(p), "安装向导第一屏列出没装的 CLI")
        self.assertEqual(r.returncode, 0, r.stderr)
        wake = [c for c in self.bridge_calls() if c["argv"][:2] == ["timer", "add"]]
        self.assertTrue(any("每一条都达到就当场交回" in " ".join(c["argv"]) for c in wake), wake)
        self.assertTrue(any("未知事实可省略、留空或标明待确认" in " ".join(c["argv"]) for c in wake), wake)

    def test_give_refuses_inside_a_workspace_session(self):
        """工作区会话里交新活会把归属记成工作区频道：拒绝，不上板、不认领、不叫醒；聊天频道照常。"""
        p = self.root / "t.md"
        p.write_text(TASK, encoding="utf-8")
        (self.root / "data" / "team_workspaces.json").write_text(
            json.dumps({"parents": {"test:100": [{"id": "900", "name": "工作区1"}]}, "handoffs": {"test:901": []}}))
        for key in ("test:900", "test:901", "test:900:u1"):
            self.env["CC_SESSION_KEY"] = key
            r = self.th("give", "--notes", str(p), "列表接口改分页")
            self.assertNotEqual(r.returncode, 0, key)
            self.assertIn('th again <编号> "<要补的话>"', r.stderr)
            self.assertIn("回聊天频道交", r.stderr)
            self.assertEqual(self.board(), [])
            self.assertEqual(self.bridge_calls(), [])
        self.env["CC_SESSION_KEY"] = "test:100"
        self.assertEqual(self.th("give", "--notes", str(p), "列表接口改分页").returncode, 0)
        self.assertEqual(self.board()[0]["chat"], "test:100")

    def test_back_sends_the_report_with_its_task_number_first(self):
        r = self.th("back", "--id", "7", "--file", "-", stdin="分页做好了\n1 curl 返回 page：见 /tmp/out.txt\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        call = next(c for c in self.bridge_calls() if c["argv"][:2] == ["workspace", "exit"])
        self.assertTrue(call["stdin"].startswith("#7 分页做好了"))

    def test_again_takes_work_the_bridge_parked_while_the_board_row_still_says_running(self):
        """看门暂停只改桥的状态，板上这条还挂着工作区：again 要能接上，say 不往放回的工作区送。"""
        p = self.root / "t.md"
        p.write_text(TASK, encoding="utf-8")
        self.assertEqual(self.th("give", "--notes", str(p), "列表接口改分页").returncode, 0)
        nid = str(self.board()[0]["id"])
        store = self.root / "data" / "team_workspaces.json"
        store.write_text(json.dumps({"tasks": {nid: {"id": int(nid), "state": "working", "ws": "test:900"}}}))
        self.assertIn("还在工作区里做着", self.th("again", nid, "接着做").stderr)
        store.write_text(json.dumps({"tasks": {nid: {"id": int(nid), "state": "paused", "by": "park"}}}))
        self.assertIn("th again", self.th("say", nid, "快点").stderr)
        r = self.th("again", nid, "接着做")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(sum(c["argv"][:2] == ["workspace", "claim"] for c in self.bridge_calls()), 2)

    def test_again_refuses_work_still_running_and_clears_the_pause_of_stopped_work(self):
        p = self.root / "t.md"
        p.write_text(TASK, encoding="utf-8")
        self.assertEqual(self.th("give", "--notes", str(p), "列表接口改分页").returncode, 0)
        nid = self.board()[0]["id"]
        r = self.th("again", str(nid), "再加一个总数字段")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("还在工作区里做着", r.stderr)
        self.assertIn(f"th say {nid}", r.stderr)
        f = self.root / "board" / "board.jsonl"
        rows = self.board()
        rows[0].update(paused="12-07 20:00", pause_why="等用户")
        f.write_text("".join(json.dumps(x, ensure_ascii=False) + "\n" for x in rows), encoding="utf-8")
        r = self.th("again", str(nid), "再加一个总数字段")
        self.assertEqual(r.returncode, 0, r.stderr)
        it = self.board()[0]
        self.assertNotIn("paused", it)
        self.assertEqual(it["status"], "已交接")
        self.assertIn("## 接着做", p.read_text(encoding="utf-8"))
        self.assertIn("再加一个总数字段", p.read_text(encoding="utf-8"))
        timers = [c["argv"] for c in self.bridge_calls() if c["argv"][:2] == ["timer", "add"]]
        self.assertEqual(len(timers), 2)
        self.assertIn("再加一个总数字段", timers[1][timers[1].index("--prompt") + 1])

    def test_back_leaves_a_blank_line_after_the_one_line_conclusion(self):
        self.th("back", "--id", "7", "--file", "-", stdin="分页做好了\n1 curl 返回 page\n")
        call = next(c for c in self.bridge_calls() if c["argv"][:2] == ["workspace", "exit"])
        self.assertEqual(call["stdin"].split("\n")[:2], ["#7 分页做好了", ""])

    def test_short_without_a_value_does_not_eat_the_next_flag(self):
        r = self.th("give", "--short", "--notes", "x.md", "改分页")
        self.assertNotEqual(r.returncode, 0)
        self.assertEqual(self.board(), [])
        r = self.th("give", "改分页", "--notes", "x.md", "--short")
        self.assertIn("--short 后面要有值", r.stderr)

    def give_one(self, *extra):
        p = self.root / "t.md"
        # 同一测试里连交几次同名活，写明不重，免得被撞车检查拦（clash）
        p.write_text(TASK + "\n" + "".join(f"和 #{n} 不重：测试连交\n" for n in range(1, 6)), encoding="utf-8")
        r = self.th("give", "--notes", str(p), *extra, "列表接口改分页")
        return p, r

    def goal_row(self, gid):
        return next(x for x in self.board() if x["id"] == gid)

    def new_goal(self, said):
        r = self.th("goal", said)
        self.assertEqual(r.returncode, 0, r.stderr)
        return max(x["id"] for x in self.board() if x.get("goal"))

    def test_give_hangs_on_the_only_open_goal_of_this_channel(self):
        gid = self.new_goal("一直压缩全链耗时")
        self.assertIn('一直压缩全链耗时', self.goal_row(gid)['closure_original'])
        _, r = self.give_one()
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn(f"已挂到本频道的长程目标 #{gid}", r.stdout)
        step = max(x["id"] for x in self.board() if not x.get("goal"))
        self.assertEqual(self.goal_row(gid)["depends_on"], [step])
        self.assertEqual(self.goal_row(gid)["goal_steps"], [step])

    def test_give_goal_none_stays_off_the_goal(self):
        gid = self.new_goal("一直压缩全链耗时")
        _, r = self.give_one("--goal", "none")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertNotIn("已挂到", r.stdout)
        self.assertFalse(self.goal_row(gid).get("goal_steps"))

    def test_give_with_several_open_goals_asks_which_one(self):
        a, b = self.new_goal("一直压缩全链耗时"), self.new_goal("持续提升召回命中")
        _, r = self.give_one()
        self.assertNotEqual(r.returncode, 0)
        for part in (f"--goal {a}", f"--goal {b}", "--goal none"):
            self.assertIn(part, r.stderr)
        self.assertEqual([x for x in self.board() if not x.get("goal")], [])
        _, r = self.give_one("--goal", str(b))
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertFalse(self.goal_row(a).get("goal_steps"))
        self.assertTrue(self.goal_row(b).get("goal_steps"))

    def test_give_ignores_goals_of_other_channels(self):
        gid = self.new_goal("一直压缩全链耗时")
        f = self.root / "board" / "board.jsonl"
        rows = self.board()
        rows[0]["chat"] = "test:999"
        f.write_text("".join(json.dumps(x, ensure_ascii=False) + "\n" for x in rows), encoding="utf-8")
        _, r = self.give_one()
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertNotIn("已挂到", r.stdout)
        self.assertFalse(self.goal_row(gid).get("goal_steps"))

    def chat_history(self):
        now = datetime.datetime.now().astimezone()
        hist = [{"timestamp": (now - datetime.timedelta(minutes=5)).isoformat(), "role": "user", "content": "分页要带总数，别忘了"}]
        (self.root / "data" / "sessions").mkdir(parents=True, exist_ok=True)
        (self.root / "data" / "sessions" / "lead-proj_a.json").write_text(json.dumps(
            {"user_sessions": {"test:100": ["s1"]}, "sessions": {"s1": {"history": hist}}}), encoding="utf-8")
        return now

    def test_give_attaches_the_chat_source_to_the_task_file(self):
        self.chat_history()
        p, r = self.give_one()
        self.assertEqual(r.returncode, 0, r.stderr)
        text = p.read_text(encoding="utf-8")
        self.assertIn("## 原话出处（程序附）", text)
        self.assertIn("分页要带总数", Path(p.with_suffix("").as_posix() + ".原话.md").read_text(encoding="utf-8"))
        timer = next(c["argv"] for c in self.bridge_calls() if c["argv"][:2] == ["timer", "add"])
        self.assertIn("原话出处（程序附）", timer[timer.index("--prompt") + 1])
        prompt = timer[timer.index("--prompt") + 1]
        self.assertIn("咨询只引用原话中的目标", prompt)
        self.assertIn("分项之和须符合总量", prompt)
        self.assertIn("原话未变就从失败步骤恢复", prompt)
        self.assertIn("送达不明先查收件记录", prompt)

    def test_give_separates_the_decision_source_from_proposed_allocations(self):
        words = '给我做一个活动计划，只有一小时，讲解和练习的时间你定。'
        for acceptance, short, title in [('讲解25分钟，练习35分钟', '计划', '做一个活动计划'),
                                         ('总计60分钟', '10/40/10', '做一个活动计划'),
                                         ('讲解和练习', '计划', '做一个活动计划，00–25分钟讲解')]:
            with self.subTest(acceptance=acceptance, short=short, title=title):
                self.make_sandbox()
                path = self.root / 'allocation.md'
                self.request(path, words, acceptance)
                result = self.th('give', '--notes', str(path), '--short', short, title)
                self.assert_soft_dispatch(result, title)
        self.make_sandbox()
        path = self.root / 'allocation.md'
        self.request(path, words, '讲解和练习合计60分钟')
        result = self.th('give', '--notes', str(path), '做一个活动计划')
        self.assert_clean_dispatch(result)
        self.assertIn('不承诺尚待取舍的方案', result.stdout)
        timer = next(call['argv'] for call in self.bridge_calls() if call['argv'][:2] == ['timer', 'add'])
        prompt = timer[timer.index('--prompt') + 1]
        before, after = prompt.split('【任务文件 ', 1)
        self.assertIn('【决策依据·用户原话】\n' + words, before)
        self.assertIn('先咨询再定分配', before)
        self.assertNotIn('25分钟', before)
        self.assertIn('讲解和练习合计60分钟', after)

    def test_give_preserves_existing_time_limits_and_unrelated_numbers(self):
        path = self.root / 'limits.md'
        words = '给我做一个活动计划，二十分钟，讲解五分钟，余下时间你定。'
        self.request(path, words, '讲解5分钟，总时长20分钟，手机宽度390，音量32')
        result = self.th('give', '--notes', str(path), '做一个活动计划')
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_give_still_wakes_the_workspace_when_the_export_fails(self):
        p, r = self.give_one()  # 没有会话记录文件，导出不出东西
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(len(self.board()), 1)
        self.assertTrue(any(c["argv"][:2] == ["timer", "add"] for c in self.bridge_calls()))

    def test_again_continues_a_closed_task_with_the_same_file_and_owner(self):
        p, r = self.give_one("--short", "列表分页")
        self.assertEqual(r.returncode, 0, r.stderr)
        old = self.board()[0]
        (self.root / "board" / "board.jsonl").write_text("", encoding="utf-8")
        (self.root / "board" / "board-done.jsonl").write_text(json.dumps(dict(old, done_at="12-08 10:00", status="已完成"), ensure_ascii=False) + "\n", encoding="utf-8")
        r = self.th("again", str(old["id"]), "再加一个总数字段")
        self.assertEqual(r.returncode, 0, r.stderr)
        rows = self.board()
        self.assertEqual(len(rows), 1)
        new = rows[0]
        self.assertEqual(new["id"], old["id"])  # 合并闸门按编号认修主线的合并请求（gate/_main_red.py is_fix）
        self.assertEqual((self.root / "board" / "board-done.jsonl").read_text(encoding="utf-8").strip(), "")
        self.assertTrue(any(c["argv"][:2] == ["workspace", "transition"] and "--reopen" in c["argv"] for c in self.bridge_calls()))
        self.assertEqual((new["where"], new["chat"], new["short"], new["ws"]), (old["where"], old["chat"], "列表分页", "test:900"))
        self.assertIn("再加一个总数字段", p.read_text(encoding="utf-8"))
        timers = [c["argv"] for c in self.bridge_calls() if c["argv"][:2] == ["timer", "add"]]
        self.assertIn(f"th back --id {new['id']} --file", timers[-1][timers[-1].index("--prompt") + 1])
        self.assertEqual(self.th("again", "999", "x").returncode, 1)

    def test_give_with_model_checks_the_list_and_switches_the_workspace(self):
        p, r = self.give_one("--model", "opus-x")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.board()[0]["model"], "opus-x")
        sets = [c["argv"] for c in self.bridge_calls() if c["argv"][:2] == ["model", "set"]]
        self.assertEqual(len(sets), 1)
        self.assertIn("opus-x", sets[0])
        self.assertIn("--handoff", sets[0])
        self.assertNotIn("--effort", sets[0])

    def tiered(self):
        """接活角色配了多档：管事和难活 opus-x，干活 haiku-y。"""
        (self.root / "tiers.json").write_text(json.dumps({"tier_lead": "opus-x", "tier_work": "haiku-y", "tier_hard": "opus-x"}), encoding="utf-8")

    def model_sets(self):
        return [c["argv"][2] for c in self.bridge_calls() if c["argv"][:2] == ["model", "set"]]

    def test_give_to_a_tiered_role_without_tier_is_refused_and_lists_the_tiers(self):
        self.tiered()
        p, r = self.give_one()
        self.assertNotEqual(r.returncode, 0)
        for part in ("--tier 普通", "haiku-y", "--tier 难", "opus-x"):
            self.assertIn(part, r.stderr)
        self.assertEqual(self.board(), [])
        self.assertEqual(self.model_sets(), [])

    def test_give_with_tier_runs_the_task_on_that_tiers_model(self):
        self.tiered()
        for word, tier, model in (("普通", "work", "haiku-y"), ("难", "hard", "opus-x")):
            p, r = self.give_one("--tier", word)
            self.assertEqual(r.returncode, 0, r.stderr)
            row = self.board()[-1]
            self.assertEqual((row["work_tier"], row["model"]), (tier, model))
            self.assertEqual('closure_original' in row, tier == 'hard')
            self.assertEqual(self.model_sets()[-1], model)
        self.assertNotEqual(self.give_one("--tier", "中")[1].returncode, 0)

    def test_hard_step_versions_parent_on_change(self):
        self.tiered()
        parent = self.new_goal('一直压缩全链耗时')
        _, result = self.give_one('--tier', '难', '--goal', str(parent))
        self.assertEqual(result.returncode, 0, result.stderr)
        before = self.goal_row(parent)
        child = self.goal_row(parent)['depends_on'][0]
        self.assertNotIn('closure_original', self.goal_row(child))
        self.human('验收改成不显示按钮')
        result = self.th('say', '--user', str(child), '验收改成不显示按钮')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn('closure_original', self.goal_row(child))
        after = self.goal_row(parent)
        self.assertEqual(after['closure_original'], before['closure_original'])
        self.assertEqual(after['goal_version'], before['goal_version'] + 1)
        self.assertEqual(after['closure_changes'], ['验收改成不显示按钮'])

    def test_whole_groups_one_event_only_and_explicit_supplements(self):
        _, result = self.give_one()
        self.assertEqual(result.returncode, 0, result.stderr)
        first, = self.board()
        self.assertNotIn('goal', first)
        self.assertNotIn('closure_original', first)
        _, result = self.give_one()
        self.assertEqual(result.returncode, 0, result.stderr)
        parent, = [row for row in self.board() if row.get('whole_task')]
        self.assertEqual(parent['depends_on'], [1, 2])
        self.human('把列表接口改成分页')
        _, result = self.give_one()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotEqual(first['whole_key'], self.board()[-1]['whole_key'])
        self.assertEqual(self.goal_row(parent['id'])['depends_on'], [1, 2])
        _, result = self.give_one('--goal', str(parent['id']))
        self.assertEqual(result.returncode, 0, result.stderr)
        updated = self.goal_row(parent['id'])
        self.assertEqual(updated['goal_steps'], [1, 2, 5])
        self.assertEqual(updated['depends_on'], updated['goal_steps'])
        self.assertGreater(updated['goal_version'], parent['goal_version'])

    def test_two_approved_steps_share_the_original_event_after_progress_question(self):
        words = '可以，尽快做'
        path = self.root / 'first.md'
        self.request(path, words)
        self.human('[replying to bot: 应该改成：\n- 汇总项目进度。\n- 修复预约提醒。]\n' + words, user='owner')
        first = self.th('give', '--notes', str(path), '实现项目进度汇总')
        self.assertEqual(first.returncode, 0, first.stderr)
        events = self.root / 'data' / 'events.jsonl'
        followup = json.loads(events.read_text())
        followup.update(time=datetime.datetime.now().astimezone().isoformat(), text='现在进度怎么样了？')
        with events.open('a') as stream:
            stream.write(json.dumps(followup) + '\n')
        second_path = self.root / 'second.md'
        second_path.write_text(TASK.replace('把列表接口改成分页', words))
        second = self.th('give', '--notes', str(second_path), '修复预约提醒')
        self.assertEqual(second.returncode, 0, second.stderr)
        parent, = [row for row in self.board() if row.get('whole_task')]
        self.assertEqual(parent['depends_on'], [1, 2])

    def test_mixed_sender_short_approval_is_logged_not_blocked(self):
        path = self.root / 'cross-user.md'
        self.request(path, '可以，尽快做')
        self.human('[replying to bot: 建议修改采购列表。]\n可以，尽快做', user='first')
        events = self.root / 'data' / 'events.jsonl'
        first = events.read_text()
        self.human('进度怎么样了？', user='second')
        events.write_text(first + events.read_text())
        result = self.th('give', '--notes', str(path), '修改采购列表')
        self.assert_soft_dispatch(result, '修改采购列表')
        self.assertTrue(any('无法核对频道真人消息' in row['error'] for row in self.soft_fails()))

    def test_new_explicit_goal_promotes_on_second_step_only(self):
        gid = self.new_goal('一直压缩全链耗时')
        for count in (1, 2, 3):
            _, result = self.give_one('--goal', str(gid))
            self.assertEqual(result.returncode, 0, result.stderr)
            parent = self.goal_row(gid)
            self.assertEqual(bool(parent.get('whole_task')), count > 1)
            self.assertEqual(parent['depends_on'], list(range(2, count + 2)))

    def test_long_stores_private_original_once_and_versions_verified_changes(self):
        path, result = self.give_one('--long')
        self.assertEqual(result.returncode, 0, result.stderr)
        before, = self.board()
        original = before['closure_original']
        self.assertIn(TASK.strip(), original)
        self.assertIn(before['dispatch_scope'], original)
        self.assertIn(path.with_suffix('.原话.md').read_text(encoding='utf-8'), original)
        self.assertNotIn('curl 返回 page 字段', self.board_cmd('list').stdout)
        self.assertNotIn('curl 返回 page 字段', (self.root / 'board' / 'board-events.jsonl').read_text())
        path.write_text(TASK.replace('page 字段', '任意内容'))
        self.human('验收改成不显示按钮')
        result = self.th('say', '--user', str(before['id']), '验收改成不显示按钮')
        self.assertEqual(result.returncode, 0, result.stderr)
        after, = self.board()
        self.assertEqual(after['closure_original'], original)
        self.assertEqual(after['closure_changes'], ['验收改成不显示按钮'])
        self.assertEqual(after['goal_version'], before['goal_version'] + 1)

    def test_legacy_hard_snapshots_before_redispatch_only(self):
        path = self.root / 'old.md'
        path.write_text(TASK)
        path.with_suffix('.原话.md').write_text('原始约定只交本地样品')
        stopped = self.board_row(path, work_tier='hard', halted=True)
        active = self.board_row(path, work_tier='hard', dispatch_scope='仅限已确认事项。')
        self.assertNotEqual(self.th('again', str(stopped), '接着做').returncode, 0)
        result = self.th('again', str(active), '接着做')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn('closure_original', self.goal_row(stopped))
        original = self.goal_row(active)['closure_original']
        self.assertIn('原始约定只交本地样品', original)
        self.assertIn('仅限已确认事项。', original)
        self.assertNotIn('接着做', original)


    def test_give_after_joins_parallel_deliverables_once_without_an_ask(self):
        words = '把列表接口改成分页，开发分页接口，准备测试样本，联调验证结果'
        self.human(words)
        goal = self.new_goal(words)
        for wid, title in [('900', '开发分页接口'), ('901', '准备测试样本'), ('902', '联调验证结果')]:
            (self.root / 'pool.json').write_text(json.dumps({'pool': [{'id': wid, 'open': 0}]}))
            path = self.root / f'{wid}.md'
            path.write_text(TASK.replace('把列表接口改成分页', words).replace('1. curl 返回 page 字段', title))
            after = ('--after', '2,3', '--model', 'opus-x') if wid == '902' else ()
            result = self.th('give', '--notes', str(path), '--goal', str(goal), *after, title)
            self.assertEqual(result.returncode, 0, result.stderr)
        claims = [c for c in self.bridge_calls() if c['argv'][:2] == ['workspace', 'claim']]
        self.assertEqual(len(claims), 2)
        self.assertEqual([self.goal_row(i)['ws'] for i in (2, 3)], ['test:900', 'test:901'])
        self.assertEqual(self.goal_row(goal)['goal_steps'], [2, 3, 4])
        self.assertTrue(self.goal_row(goal)['whole_task'])
        self.assertEqual(self.goal_row(4)['step_goal'], goal)
        self.assertEqual(self.goal_row(4)['depends_on'], [2, 3])
        for action, number in [('returned', '2'), ('accepted', '2'), ('returned', '3'), ('accepted', '3')]:
            ready = self.th('ready')
            self.assertEqual(ready.returncode, 0, ready.stderr)
            self.assertTrue(self.goal_row(4)['step_pending'])
            self.assertEqual(len(self.timers()), 2)
            result = self.board_cmd(action, number, *(['lead-proj'] if action == 'returned' else []))
            self.assertEqual(result.returncode, 0, result.stderr)
        for _ in range(2):
            ready = self.th('ready')
            self.assertEqual(ready.returncode, 0, ready.stderr)
        self.assertEqual(len(self.timers()), 3)
        self.assertEqual(self.goal_row(4)['ws'], 'test:902')
        self.assertEqual(self.goal_row(4)['model'], 'opus-x')
        self.assertIn('#2、#3', self.prompt())


    def test_give_after_rejects_invalid_dependencies_without_adding_or_claiming(self):
        goal = self.new_goal('交付列表接口及联调结果')
        for parent in (str(goal), 'none'):
            _, result = self.give_one('--goal', parent)
            self.assertEqual(result.returncode, 0, result.stderr)
        before = self.board()
        for after in ('', 'abc', '4', '1', '3', '2,99'):
            _, result = self.give_one('--goal', str(goal), '--after', after)
            self.assertNotEqual(result.returncode, 0, after)
            self.assertEqual(self.board(), before)
        self.assertEqual(len(self.timers()), 2)


    def test_give_after_binds_the_authorized_notes_worker_and_owner(self):
        _, first = self.give_one()
        self.assertEqual(first.returncode, 0, first.stderr)
        self.hooks("def pick_project(path, task):\n    return 'second'\n")
        path, result = self.give_one('--after', '1')
        self.assertEqual(result.returncode, 0, result.stderr)
        for command in [('backlog', '2', '--why', '先做其他事项'), ('resume', '2'),
                        ('returned', '1', 'lead-proj'), ('accepted', '1')]:
            result = self.board_cmd(*command)
            self.assertEqual(result.returncode, 0, result.stderr)
        original = path.read_text()
        path.write_text(original + '新增其他任务')
        self.env['CC_PROJECT'] = 'other'
        self.assertNotEqual(self.th('ready').returncode, 0)
        self.assertEqual(len(self.timers()), 1)
        path.write_text(original)
        self.hooks("def pick_project(path, task):\n    return 'third'\n")
        ready = self.th('ready')
        self.assertEqual(ready.returncode, 0, ready.stderr)
        step = self.goal_row(2)
        self.assertEqual((step['executor'], step['dispatcher']), ('second', 'lead-proj'))
        self.assertEqual(self.goal_row(3)['goal_owner'], 'lead-proj')
        self.assertEqual(self.timers()[-1][self.timers()[-1].index('-p') + 1], 'second')


    def test_give_after_rejected_prerequisite_stays_pending(self):
        for args in ((), ('--after', '1')):
            _, result = self.give_one(*args)
            self.assertEqual(result.returncode, 0, result.stderr)
        for command in [('returned', '1', 'lead-proj'), ('reject', '1', '缺少结果')]:
            result = self.board_cmd(*command)
            self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.th('ready').returncode, 0)
        self.assertTrue(self.goal_row(2)['step_pending'])
        self.assertEqual(len(self.timers()), 1)


    def test_give_after_auto_groups_and_archive_never_counts_as_acceptance(self):
        for args in ((), (), ('--after', '1,2')):
            _, result = self.give_one(*args)
            self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.goal_row(4)['step_goal'], 3)
        for command in [('returned', '1', 'lead-proj'), ('accepted', '1'), ('returned', '2', 'lead-proj'),
                        ('archive', '2', '取消第二项')]:
            result = self.board_cmd(*command)
            self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.th('ready').returncode, 0)
        self.assertTrue(self.goal_row(4)['step_pending'])
        self.assertEqual(len(self.timers()), 2)


    def test_give_with_model_to_a_tiered_role_keeps_the_hand_picked_model(self):
        self.tiered()
        p, r = self.give_one("--model", "haiku-y")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.board()[0]["model"], "haiku-y")
        self.assertNotIn("work_tier", self.board()[0])

    def test_tier_is_ignored_for_a_role_without_tiers(self):
        p, r = self.give_one("--tier", "难")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.model_sets(), [])
        self.assertNotIn("work_tier", self.board()[0])

    def redo_after(self, mark, *give):
        self.tiered()
        p, nid = self.asked(*give)
        mark(nid)
        r = self.th("again", nid, "接着做")
        self.assertEqual(r.returncode, 0, r.stderr)
        return p, r

    def rejected(self, nid):
        f = self.root / "board" / "board.jsonl"
        rows = self.board()
        rows[0]["reject_reasons"] = ["第 1 条没过"]
        f.write_text("".join(json.dumps(x, ensure_ascii=False) + "\n" for x in rows), encoding="utf-8")

    def watch_parked(self, nid):
        (self.root / "data" / "team_workspaces.json").write_text(json.dumps(
            {"tasks": {nid: {"id": int(nid), "state": "paused", "by": "park", "why": "watch: no progress"}}}), encoding="utf-8")

    def test_a_rejected_task_is_redispatched_on_the_hard_tier_with_a_record(self):
        p, r = self.redo_after(self.rejected, "--tier", "普通")
        self.assertEqual(self.model_sets(), ["haiku-y", "opus-x"])
        self.assertEqual((self.board()[0]["work_tier"], self.board()[0]["model"]), ("hard", "opus-x"))
        for text in (r.stdout, p.read_text(encoding="utf-8")):
            self.assertIn("升档", text)
            self.assertIn("验收打回 1 次", text)

    def repeated_rejection(self):
        _, result = self.give_one()
        self.assertEqual(result.returncode, 0, result.stderr)
        item, = self.board()
        reason = "能定：已读文件。还缺：依据未提供。下一棒：原工作区。"
        item.update(returned_at="2026-12-01T03:21:00+00:00", reject_reasons=[reason])
        (self.root / "board" / "board.jsonl").write_text(json.dumps(item) + "\n")
        before = self.timers()
        result = self.th("no", str(item["id"]), reason)
        self.assertEqual(result.returncode, 0, result.stderr)
        item, = self.board()
        nid = str(item["id"])
        self.assertTrue(item["rework_cap"])
        self.assertEqual((item["ask"]["to"], item["wait_kind"]), ("lead", "lead"))
        self.assertIn(f"th again {nid}", result.stdout)
        self.assertNotIn("--user", result.stdout)
        self.assertEqual(self.timers(), before)
        self.assertFalse(any(c["argv"][0] == "send" for c in self.bridge_calls()))
        return nid, reason

    def test_repeated_rejection_preserves_wait_without_redispatch(self):
        nid, reason = self.repeated_rejection()
        before = self.bridge_calls()
        self.assertNotEqual(self.th("no", nid, reason).returncode, 0)
        self.assertEqual(self.bridge_calls(), before)
        result = self.th("again", nid, "改从接口返回值核对分页")
        self.assertEqual(result.returncode, 0, result.stderr)
        item, = self.board()
        self.assertEqual(str(item["id"]), nid)
        self.assertNotIn("rework_cap", item)
        self.assertNotIn("ask", item)
        self.assertIn(reason, item["ask_history"][-1]["text"])
        self.assertIn("（不是用户说的）：改从接口返回值核对分页", self.prompt())
        self.assertNotEqual(self.th("no", nid, reason).returncode, 0)
        self.assertEqual(len(self.timers()), 2)

    def test_repeated_rejection_only_an_explicit_question_reaches_the_user(self):
        nid, reason = self.repeated_rejection()
        command = ("ask", "--id", nid, "--file", "-")
        self.break_cmd("send--p", "离线")
        self.assertNotEqual(self.th(*command, stdin="需要增加预算吗？").returncode, 0)
        self.assertEqual(self.board()[0]["wait_kind"], "lead")
        (self.root / "fail-send--p").unlink()
        before = len(self.bridge_calls())
        self.assertEqual(self.th(*command, stdin="需要增加预算吗？").returncode, 0)
        self.assertNotEqual(self.th(*command, stdin="再问").returncode, 0)
        self.assertNotEqual(self.th("no", nid, reason).returncode, 0)
        sent = [c["argv"] for c in self.bridge_calls()[before:] if c["argv"][0] == "send"]
        self.assertEqual(len(sent), 1)
        self.assertEqual(sent[0][-1], "需要增加预算吗？")
        self.assertEqual(self.board()[0]["wait_kind"], "user")
        self.assertEqual(len(self.timers()), 1)

    def test_no_of_external_progress_needs_a_held_report(self):
        nid = str(self.board_row("-", pause_why="等外部：CI 排队"))
        reason = "能定：已查。还缺：CI 证据。下一棒：原工作区。"
        self.break_cmd("report-reject", "没有待验汇报")
        self.assertNotEqual(self.th("no", nid, reason).returncode, 0)
        self.assertFalse(self.timers())
        (self.root / "fail-report-reject").unlink()
        result = self.th("no", nid, reason)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(len(self.timers()), 1)

    def test_no_preserves_legacy_user_wait_and_explicit_stop(self):
        reason = "能定：已查。还缺：截图。下一棒：原工作区。"
        old = self.board_row("-", rework_cap=True, pause_why="等待用户答复：两次打回同一个理由",
                             ask={"to": "user", "kind": "成品", "at": "old"}, wait_kind="user")
        stopped = self.board_row("-", user_paused=True, halted=True)
        rows = self.board()
        for nid in (old, stopped):
            self.assertNotEqual(self.th("no", str(nid), reason).returncode, 0)
            self.assertNotEqual(self.th("ask", "--id", str(nid), "--file", "-", stdin="再问").returncode, 0)
        self.assertEqual(self.board(), rows)
        self.assertEqual(self.bridge_calls(), [])

    def test_a_task_the_watch_parked_is_redispatched_on_the_hard_tier(self):
        p, r = self.redo_after(self.watch_parked, "--tier", "普通")
        self.assertEqual(self.model_sets(), ["haiku-y", "opus-x"])
        self.assertIn("看门判没进展", p.read_text(encoding="utf-8"))

    def test_a_plain_redo_or_a_hand_picked_model_is_not_upgraded(self):
        p, r = self.redo_after(lambda nid: None, "--tier", "普通")
        self.assertEqual(self.model_sets(), ["haiku-y", "haiku-y"])
        self.assertNotIn("升档", p.read_text(encoding="utf-8"))

    def test_a_rejected_task_with_a_hand_picked_model_keeps_it(self):
        p, r = self.redo_after(self.rejected, "--model", "haiku-y")
        self.assertEqual(self.model_sets(), ["haiku-y", "haiku-y"])
        self.assertNotIn("work_tier", self.board()[0])

    def test_give_with_a_model_not_in_the_list_gives_nothing(self):
        p, r = self.give_one("--model", "nope")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("opus-x", r.stderr)
        self.assertEqual(self.board(), [])
        self.assertFalse(any(c["argv"][:2] == ["timer", "add"] for c in self.bridge_calls()))

    def test_say_forwards_a_line_to_the_working_workspace_only(self):
        p, r = self.give_one()
        nid = self.board()[0]["id"]
        r = self.th("say", str(nid), "分页大小默认 20")
        self.assertEqual(r.returncode, 0, r.stderr)
        timers = [c["argv"] for c in self.bridge_calls() if c["argv"][:2] == ["timer", "add"]]
        self.assertEqual(timers[-1][timers[-1].index("-s") + 1], "test:900")
        self.assertIn("--forward", timers[-1])
        self.assertIn("--inject-if-busy", timers[-1])
        self.assertIn("分页大小默认 20", timers[-1][timers[-1].index("--prompt") + 1])
        self.assertIn("分页大小默认 20", p.read_text(encoding="utf-8"))
        self.assertNotEqual(self.th("say", "999", "x").returncode, 0)
        self.assertNotEqual(self.th("say", str(nid)).returncode, 0)

    def test_say_secretary_queues_only_the_numbered_supplement(self):
        self.chat_history()
        p, r = self.give_one()
        self.assertEqual(r.returncode, 0, r.stderr)
        nid = str(self.board()[0]["id"])
        words, other = f"补充给 #{nid} 保留原件", "补充给 #8 删掉原件"
        history = self.root / "data" / "sessions" / "lead-proj_a.history"
        history.mkdir()
        (history / "s1.jsonl").write_text("".join(json.dumps({
            "timestamp": datetime.datetime.now().astimezone().isoformat(), "role": "user",
            "content": '[bothouse sender_id=1 sender_name="Alice" platform=test chat_id=100]\n（最新，回这条）\n' + text,
        }) + "\n" for text in (other, words)), encoding="utf-8")

        bound = self.board()[0]["bound"]
        self.assertNotEqual(self.th("say", "--secretary", "test:900", "old", "12345", nid, words).returncode, 0)
        self.assertNotIn(words, p.read_text())
        r = self.th("say", "--secretary", "test:900", bound, "12345", nid, words)
        self.assertEqual(r.returncode, 0, r.stderr)
        timer = self.timers()[-1]
        self.assertEqual(timer[timer.index("-s") + 1], "test:900")
        self.assertIn("--forward", timer)
        self.assertNotIn("--inject-if-busy", timer)
        self.assertEqual(timer[timer.index("--supplement-to") + 1], nid + ":12345")
        self.assertEqual(self.prompt(), "用户补充：" + words)
        self.assertIn(self.prompt(), p.read_text(encoding="utf-8"))
        self.assertNotIn(other, p.read_text(encoding="utf-8"))
        self.assertNotIn(other, p.with_suffix(".原话.md").read_text(encoding="utf-8"))

        # 普通转话仍会补导同一批新增原话，且能插进当前轮。
        r = self.th("say", nid, "请核对分页")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn(other, self.prompt())
        self.assertIn("--inject-if-busy", self.timers()[-1])

    def timers(self):
        return [c["argv"] for c in self.bridge_calls() if c["argv"][:2] == ["timer", "add"]]

    def prompt(self):
        t = self.timers()[-1]
        return t[t.index("--prompt") + 1]

    def break_cmd(self, cmd, err, project="*"):
        """让假桥的这条命令报错。不叫 fail：那会盖掉 unittest 的 self.fail，断言失败时只剩 TypeError。"""
        (self.root / f"fail-{cmd}").write_text(f"{project}|{err}", encoding="utf-8")

    def asked(self, *give):
        """一件问了问题、暂停着等答复的活。"""
        p, r = self.give_one(*give)
        self.assertEqual(r.returncode, 0, r.stderr)
        nid = str(self.board()[0]["id"])
        r = self.th("ask", "--id", nid, "--file", "-", stdin="分页大小用多少？\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        return p, nid

    @staticmethod
    def quotes(p):
        return p.read_text(encoding="utf-8").split("## 用户原话\n", 1)[1].split("\n## ", 1)[0]

    def test_say_user_replaces_the_handoff_on_the_same_task(self):
        p, r = self.give_one()
        before = self.board()[0]
        self.human('验收改成不显示按钮')
        r = self.th("say", "--user", str(before["id"]), "验收改成不显示按钮")
        self.assertEqual(r.returncode, 0, r.stderr)
        after, = self.board()
        self.assertEqual(before['id'], after['id'])
        self.assertNotEqual(before['bound'], after['bound'])
        calls = [call['argv'] for call in self.bridge_calls() if call['argv'][:2] in (['workspace', 'park'], ['workspace', 'claim'])]
        self.assertEqual([call[1] for call in calls], ['claim', 'park', 'claim'])
        self.assertIn('--stop', calls[1])
        self.assertEqual(calls[1][calls[1].index('--before') + 1], before['bound'])
        self.assertIn('--handoff', self.timers()[-1])
        self.assertIn('验收改成不显示按钮', self.prompt())
        self.assertIn("「验收改成不显示按钮」", self.quotes(p))

    def test_change_cannot_start_a_second_round_when_stop_fails(self):
        self.give_one()
        before = self.board()
        self.break_cmd('workspace-park', 'offline')
        self.human('改成两页')
        result = self.th('say', '--user', str(before[0]['id']), '改成两页')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('offline', result.stderr)
        self.assertEqual(self.board(), before)
        self.assertEqual(len(self.timers()), 1)

    def test_stopped_task_refuses_automatic_redispatch(self):
        task = self.board_row('-', halted=True, pause_why='用户叫停')
        result = self.th('again', str(task), '上次的结果再发一次')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('已叫停', result.stderr)
        self.assertFalse(self.timers())
        self.assertFalse(any(call['argv'][:2] == ['workspace', 'claim'] for call in self.bridge_calls()))

    def test_user_stop_does_not_start_a_replacement(self):
        self.give_one()
        task = str(self.board()[0]['id'])
        result = self.th('say', '--user', task, '暂停！')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(self.board()[0]['halted'])
        self.assertEqual(sum('--handoff' in call for call in self.timers()), 1)
        self.assertEqual(sum(call['argv'][:2] == ['workspace', 'claim'] for call in self.bridge_calls()), 1)
        self.assertTrue(any('--stop' in call['argv'] for call in self.bridge_calls()))

    def test_again_user_answer_goes_into_the_users_words(self):
        p, nid = self.asked()
        for i, words in enumerate(("走 B", "分页")):  # 「分页」是前面那句里的字：照样记成新的一句
            if i:
                self.assertEqual(self.th("ask", "--id", nid, "--file", "-", stdin="再问？\n").returncode, 0)
            self.human(words)
            r = self.th("again", "--user", nid, words)
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertIn(f"「{words}」", self.quotes(p))
            self.assertIn("用户在聊天频道答复了这件活的提问（原话）：" + words, self.prompt())
            self.assertNotIn("不是用户说的", self.prompt())
            it = self.board()[0]
            self.assertNotIn("paused", it)
            self.assertEqual((it["status"], it["ws"]), ("已交接", "test:900"))

    def test_again_user_adds_the_section_an_old_task_file_lacks(self):
        p, nid = self.asked()
        p.write_text("# 旧活\n\n## 目标\n改分页\n\n## 验收标准\n1. 返回分页结果\n", encoding="utf-8")
        self.human('用 20 条')
        self.assertEqual(self.th("again", "--user", nid, "用 20 条").returncode, 0)
        self.assertIn("「用 20 条」", self.quotes(p))

    def test_again_user_updates_acceptance_section_with_latest_change(self):
        p, nid = self.asked()
        words = "验收改成不显示按钮"
        self.human(words)
        result = self.th("again", "--user", nid, words)
        self.assertEqual(result.returncode, 0, result.stderr)
        text = p.read_text(encoding="utf-8")
        self.assertIn("【用户最新变更", text)
        self.assertIn(words + "（与原验收标准冲突处以本条为准，不再按旧硬条件阻塞）", text)
        self.assertEqual(text.count(words + "（与原验收标准冲突处以本条为准，不再按旧硬条件阻塞）"), 1)

    def test_again_accept_replaces_acceptance_and_folds_old_standard(self):
        p, nid = self.asked()
        self.human("按新的验收要求继续")
        result = self.th("again", "--accept", "只显示分页结果", "--user", nid, "按新的验收要求继续")
        self.assertEqual(result.returncode, 0, result.stderr)
        text = p.read_text(encoding="utf-8")
        self.assertIn("【最新验收标准", text)
        self.assertIn("只显示分页结果", text)
        self.assertIn("<details>", text)
        self.assertIn("旧验收标准（已被最新要求覆盖，不再作为阻塞项）", text)
        self.assertIn("1. curl 返回 page 字段", text)

    def test_again_without_user_is_not_filed_as_the_users_words(self):
        p, nid = self.asked()
        self.assertEqual(self.th("again", nid, "用 20 条").returncode, 0)
        self.assertNotIn("用 20 条", self.quotes(p))
        self.assertIn("（不是用户说的）：用 20 条", self.prompt())

    def test_again_changes_nothing_when_no_workspace_is_claimed(self):
        p, nid = self.asked()
        board, text, woken = self.board(), p.read_text(encoding="utf-8"), len(self.timers())
        self.break_cmd("workspace-claim", "something odd")
        self.human('用 20 条')
        r = self.th("again", "--user", nid, "用 20 条")
        self.assertEqual(r.returncode, 1)
        self.assertTrue(r.stderr.strip().splitlines()[-1].startswith("th: "), r.stderr)
        self.assertEqual((self.board(), p.read_text(encoding="utf-8"), len(self.timers())), (board, text, woken))
        (self.root / "fail-workspace-claim").unlink()
        self.assertEqual(self.th("again", "--user", nid, "用 20 条").returncode, 0)

    def test_again_restores_the_task_when_the_wake_fails(self):
        p, nid = self.asked()
        board = self.board()
        self.break_cmd("timer-add", "timer 坏了")
        r = self.th("again", nid, "用 20 条")
        self.assertEqual(r.returncode, 1)
        self.assertIn("timer 坏了", r.stderr.strip().splitlines()[-1])
        self.assertEqual(self.board(), board)
        self.assertEqual(self.bridge_calls()[-1]["argv"][:2], ["workspace", "park"])
        self.assertIn("没送到工作区", p.read_text(encoding="utf-8"))

    def test_again_with_an_unusable_model_exits_config_and_changes_nothing(self):
        p, nid = self.asked("--model", "opus-x")
        rows = self.board()
        rows[0]["model"] = "gone"
        (self.root / "board" / "board.jsonl").write_text(json.dumps(rows[0], ensure_ascii=False) + "\n", encoding="utf-8")
        claims = sum(c["argv"][:2] == ["workspace", "claim"] for c in self.bridge_calls())
        r = self.th("again", nid, "接着做")
        self.assertEqual(r.returncode, 3)  # core/team_wait_external.go thExitConfig
        self.assertRegex(r.stderr.strip().splitlines()[-1], r"^th: .*gone 不能用")
        self.assertEqual(self.board(), rows)
        self.assertEqual(sum(c["argv"][:2] == ["workspace", "claim"] for c in self.bridge_calls()), claims)
        self.assertEqual(self.th("again", "--model", "haiku-y", nid, "接着做").returncode, 0)
        self.assertEqual(self.board()[0]["model"], "haiku-y")

    def test_again_with_a_model_that_does_not_switch_exits_config_and_restores(self):
        p, nid = self.asked("--model", "opus-x")
        board = self.board()
        self.break_cmd("model-set", "没切")
        r = self.th("again", nid, "接着做")
        self.assertEqual(r.returncode, 3)
        self.assertRegex(r.stderr.strip().splitlines()[-1], r"^th: .*没切成")
        self.assertEqual(self.board(), board)

    def test_exit_code_matches_the_bridge(self):
        go = (HERE.parent.parent / "core" / "team_wait_external.go").read_text(encoding="utf-8")
        th = (HERE / "th").read_text(encoding="utf-8")
        self.assertIn("thExitConfig = 3", go)
        self.assertIn("EXIT_FAIL, EXIT_CONFIG = 1, 3", th)

    def test_again_goes_back_to_the_tasks_own_workspace(self):
        """提问那一轮还没收尾：原工作区排第一，占着也能认领；另起一个会有两个会话做同一件（#933）。"""
        p, nid = self.asked()
        (self.root / "pool.json").write_text(json.dumps({"parent": "test:100", "pool": [
            {"id": "800", "name": "工作区0", "open": 0}, {"id": "900", "name": "工作区1", "open": 1, "running_task": int(nid)}]}))
        self.assertEqual(self.th("again", nid, "用 20 条").returncode, 0)
        self.assertEqual(self.board()[0]["ws"], "test:900")

    def test_again_keeps_the_worker_and_falls_back_when_it_is_cooling(self):
        p, nid = self.asked()
        self.env["CC_PROJECT"] = "other"  # 桥用别的角色的身份跑：不改派
        self.assertEqual(self.th("again", nid, "接着做").returncode, 0)
        self.assertEqual(self.board()[0]["dispatcher"], "lead-proj")
        self.assertEqual(self.timers()[-1][self.timers()[-1].index("-p") + 1], "lead-proj")
        self.assertEqual(self.th("ask", "--id", nid, "--file", "-", stdin="再问？\n").returncode, 0)
        self.break_cmd("workspace-claim", "project model is cooling down after quota exhaustion", "lead-proj")
        self.assertEqual(self.th("again", nid, "接着做").returncode, 0)
        self.assertEqual(self.board()[0]["dispatcher"], "other")

    def test_again_uses_the_fixed_executor_this_machine_names(self):
        p, nid = self.asked()
        (self.root / "hooks.py").write_text("def pick_project(path, task):\n    return 'second'\n")
        self.env["LEAD_LOCAL_HOOKS"] = str(self.root / "hooks.py")
        self.assertEqual(self.th("again", nid, "接着做").returncode, 0)
        it = self.board()[0]
        self.assertEqual((it["executor"], it["dispatcher"]), ("second", "lead-proj"))
        claim = [c for c in self.bridge_calls() if c["argv"][:2] == ["workspace", "claim"]][-1]
        self.assertEqual(claim["project"], "second")

    def test_again_by_executor_preserves_dispatcher_and_executor_on_non_paused_card(self):
        p, _ = self.give_one()
        nid = str(self.board()[0]["id"])
        rows = self.board()
        rows[0].pop("ws", None)
        rows[0].pop("paused", None)
        rows[0].update(
            dispatcher="lead-proj",
            executor="second",
            returned_at="2026-12-07T20:00:00+00:00",
            status="待返工",
            swap_state="awaiting_author_verify",
            fix_author="second",
            original_author="lead-proj",
            reviewer="lead-proj",
        )
        (self.root / "board" / "board.jsonl").write_text(json.dumps(rows[0], ensure_ascii=False) + "\n", encoding="utf-8")
        # Even when dispatcher is cooling down and no pick_project hook is configured,
        # executor resuming must keep itself as executor and never clobber dispatcher or swap reviewer.
        self.break_cmd("workspace-claim", "project model is cooling down after quota exhaustion", "lead-proj")
        self.env["CC_PROJECT"] = "second"
        r = self.th("again", nid, "继续修")
        self.assertEqual(r.returncode, 0, r.stderr)
        it = self.board()[0]
        self.assertEqual((it.get("executor"), it.get("dispatcher")), ("second", "lead-proj"))
        self.assertEqual(it.get("reviewer"), "lead-proj")
        self.assertEqual(it.get("swap_state"), "awaiting_author_verify")
        claim = [c for c in self.bridge_calls() if c["argv"][:2] == ["workspace", "claim"]][-1]
        self.assertEqual(claim["project"], "second")

    def test_again_by_executor_normalizes_board_roles(self):
        nid = self.board_row("-", dispatcher=" lead-proj ", executor=" second ", paused=None)
        self.env["CC_PROJECT"] = "second"
        result = self.th("again", str(nid), "continue")
        self.assertEqual(result.returncode, 0, result.stderr)
        row = self.board()[0]
        self.assertEqual((row.get("dispatcher"), row.get("executor")), ("lead-proj", "second"))
        claims = [c["project"] for c in self.bridge_calls() if c["argv"][:2] == ["workspace", "claim"]]
        self.assertEqual(claims, ["second"])

    def test_again_does_not_reopen_stopped_archive(self):
        archive = self.root / "board" / "board-done.jsonl"
        self.env["CC_PROJECT"] = "second"
        for flag in ("halted", "user_paused"):
            with self.subTest(flag=flag):
                row = dict(id=1, chat="test:100", dispatcher="lead-proj", executor="second",
                           archived=True, done_at="12-08 10:00", **{flag: True})
                archive.write_text(json.dumps(row) + "\n", encoding="utf-8")
                result = self.th("again", "1", "continue")
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("已叫停", result.stderr)
                self.assertEqual(self.board(), [])
                self.assertEqual(json.loads(archive.read_text(encoding="utf-8")), row)
                self.assertFalse(any(c["argv"][:2] in (["workspace", "transition"], ["workspace", "claim"])
                                     for c in self.bridge_calls()))

    def test_again_by_executor_still_refuses_halted_card(self):
        _, nid = self.asked()
        rows = self.board()
        rows[0].update(dispatcher="lead-proj", executor="second", halted=True)
        (self.root / "board" / "board.jsonl").write_text(json.dumps(rows[0], ensure_ascii=False) + "\n", encoding="utf-8")
        self.env["CC_PROJECT"] = "second"
        r = self.th("again", nid, "尝试绕过叫停")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("已叫停", r.stderr)

    def test_isolated_channel_is_not_sent_to_the_denied_worker(self):
        p, r = self.give_one()
        nid = str(self.board()[0]["id"])
        (self.root / "setup" / "config.toml").write_text("[channel_isolation]\nenabled = true\n")
        (self.root / "data" / "channel_isolation.json").write_text(json.dumps({"channels": {"test:100": {"deny_bots": ["lead-proj"]}}}))
        woken = len(self.timers())
        self.assertEqual(self.th("say", nid, "x").returncode, 3)
        rows = self.board()
        rows[0].update(paused="12-07 20:00", pause_why="等用户")
        (self.root / "board" / "board.jsonl").write_text(json.dumps(rows[0], ensure_ascii=False) + "\n", encoding="utf-8")
        self.assertEqual(self.th("again", nid, "x").returncode, 3)
        self.assertEqual(len(self.timers()), woken)
        self.assertEqual(self.board(), rows)

    def test_secretary_conflict_never_appends_rejected_words(self):
        path, _ = self.give_one()
        it = self.board()[0]
        self.break_cmd("timer-add", "handoff changed")
        before = path.read_bytes()
        sent = self.th("say", "--secretary", it["ws"], it["bound"], "12345", str(it["id"]), "拒绝的补充")
        self.assertIn("handoff changed", sent.stderr)
        self.assertEqual(path.read_bytes(), before)

    def test_failed_ask_preserves_live_guard_until_acceptance(self):
        self.give_one()
        row = self.board()[0]
        row["guard"] = "pending-guard"
        (self.root / "board" / "board.jsonl").write_text(json.dumps(row) + "\n")
        self.break_cmd("timer-add", "unavailable")
        args = ("ask", "--id", str(row["id"]), "--file", "-")
        self.assertIn("unavailable", self.th(*args, stdin="请确认").stderr)
        self.assertEqual(self.board(), [row])
        deleted = ["timer", "del", "pending-guard"]
        self.assertNotIn(deleted, [c["argv"] for c in self.bridge_calls()])
        self.break_cmd("timer-add", "unused", "another")
        retry = self.th(*args, stdin="请确认")
        self.assertEqual(retry.returncode, 0, retry.stderr)
        self.assertNotIn("guard", self.board()[0])
        self.assertEqual([c["argv"] for c in self.bridge_calls()].count(deleted), 1)

    def check_replaced_question(self, split):
        path, nid = self.asked()
        row = self.board()[0]
        stamp = row["ask"]["at"]
        if split:
            row["step_goal"] = 2
            parent = {"id": 2, "goal": True, "goal_steps": [1], "chat": "test:100"}
            (self.root / "board" / "board.jsonl").write_text(json.dumps(row) + "\n" + json.dumps(parent) + "\n")
        # Interleave Q2 after the initial --at check. The ordinary path has already claimed a slot.
        self.env["REPLACE_AT"] = "check" if split else "claim"
        fake = Path(self.env["CC_BIN"])
        fake.write_text(fake.read_text() + """
if a[:2] == ['workspace', os.environ['REPLACE_AT']]:
    p = pathlib.Path(os.environ['BOARD_DIR']) / 'board.jsonl'
    rows = [json.loads(s) for s in p.read_text().splitlines()]
    rows[0].update(ask=dict(at='second', title='Q2', to='lead'), paused='now', pause_why='等主角色定')
    p.write_text(''.join(json.dumps(row) + '\\n' for row in rows))
""")
        original = path.read_bytes()
        timers = self.timers()
        again = self.th("again", nid, "--at", stamp, "Q1 answer")
        self.assertNotEqual(again.returncode, 0, again.stdout)
        self.assertEqual(self.goal_row(1)["ask"]["at"], "second")
        self.assertTrue(self.goal_row(1)["paused"])
        self.assertEqual(self.timers(), timers)
        self.assertEqual(path.read_bytes(), original)

    def test_ask_forward_does_not_replace_new_question_during_send(self):
        _, nid = self.asked()
        stamp = self.board()[0]["ask"]["at"]
        fake = Path(self.env["CC_BIN"])
        fake.write_text(fake.read_text() + """
if a[0] == 'send':
    p = pathlib.Path(os.environ['BOARD_DIR']) / 'board.jsonl'
    row = json.loads(p.read_text())
    row['ask'].update(at='second', title='Q2')
    p.write_text(json.dumps(row))
""")
        result = self.th("ask", "--id", nid, "--at", stamp, "--file", "-", stdin="Q1")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.board()[0]["ask"], {"title": "Q2", "at": "second", "to": "lead"})

    def test_again_stamped_claim_failure_keeps_the_original_question(self):
        _, nid = self.asked()
        original = self.board()[0]
        self.break_cmd("workspace-claim", "temporarily unavailable")
        result = self.th("again", nid, "--at", original["ask"]["at"], "请继续")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.board()[0], original)

    def test_again_stamped_validation_failure_preserves_successful_handoff(self):
        _, nid = self.asked()
        original = self.board()[0]
        timers = len(self.timers())
        fake = Path(self.env["CC_BIN"])
        fake.write_text(fake.read_text() + f"""
if a[:2] == ['model', 'list'] and not os.environ.get('SECOND_AGAIN'):
    import subprocess
    subprocess.run([sys.executable, '-I', {str(HERE / "th")!r}, 'again', {nid!r}, '继续新交接'],
                   env=dict(os.environ, SECOND_AGAIN='1'), stdout=subprocess.DEVNULL, check=True)
    p = pathlib.Path(os.environ['BOARD_DIR']) / 'board.jsonl'
    p.with_suffix('.accepted').write_bytes(p.read_bytes())
""")
        result = self.th("again", "--model", "missing", nid, "--at", original["ask"]["at"], "旧答复")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(len(self.timers()), timers + 1)
        accepted = json.loads((self.root / "board" / "board.accepted").read_text())
        self.assertNotEqual(accepted["bound"], original.get("bound"))
        self.assertEqual(self.board(), [accepted])

    def test_again_stamped_failed_wake_preserves_new_binding(self):
        _, nid = self.asked()
        stamp = self.board()[0]["ask"]["at"]
        fake = Path(self.env["CC_BIN"])
        fake.write_text(fake.read_text() + """
if a[:2] == ['timer', 'add']:
    p = pathlib.Path(os.environ['BOARD_DIR']) / 'board.jsonl'
    row = json.loads(p.read_text())
    row.update(bound='new', ws='test:901')
    p.write_text(json.dumps(row))
    sys.exit("handoff changed")
""")
        result = self.th("again", nid, "--at", stamp, "旧答复")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.board()[0]["bound"], "new")
        self.assertNotIn("ask", self.board()[0])

    def check_stop_during_claim(self, flag):
        path, nid = self.asked()
        stamp = self.board()[0]["ask"]["at"]
        before = path.read_bytes()
        timers, calls = self.timers(), len(self.bridge_calls())
        fake = Path(self.env["CC_BIN"])
        fake.write_text(fake.read_text() + f"""
if a[:2] == ['workspace', 'claim']:
    p = pathlib.Path(os.environ['BOARD_DIR']) / 'board.jsonl'
    row = json.loads(p.read_text())
    row.update({flag}=True, paused='now', pause_why='用户叫停')
    p.write_text(json.dumps(row))
""")
        result = self.th("again", nid, "--at", stamp, "旧答复")
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertTrue(self.board()[0][flag])
        self.assertTrue(any(c["argv"][:2] == ["workspace", "park"] for c in self.bridge_calls()[calls:]))
        self.assertEqual(self.timers(), timers)
        self.assertEqual(path.read_bytes(), before)

    def test_again_stamped_halted_during_claim(self):
        self.check_stop_during_claim("halted")

    def test_again_stamped_user_paused_during_claim(self):
        self.check_stop_during_claim("user_paused")

    def test_again_retains_newer_question_after_claim(self):
        self.check_replaced_question(False)

    def test_again_retains_newer_question_on_split_step(self):
        self.check_replaced_question(True)

    def test_ask_visible_at_timer_creation_and_retryable_on_failure(self):
        self.give_one()
        row = self.board()[0]
        fake = Path(self.env["CC_BIN"])
        fake.write_text(fake.read_text() + """
if a[:2] == ['timer', 'add']:
    row = json.loads((pathlib.Path(os.environ['BOARD_DIR']) / 'board.jsonl').read_text())
    assert row.get('paused') and row['ask']['at'] in a[a.index('--prompt')+1], row
""")
        self.break_cmd("timer-add", "timer unavailable")
        ask = ("ask", "--id", str(row["id"]), "--file", "-")
        self.assertIn("timer unavailable", self.th(*ask, stdin="请确认").stderr)
        self.assertFalse(self.board()[0].get("paused"))
        self.assertEqual(self.board()[0]["ws"], row["ws"])
        (self.root / "fail-timer-add").write_text("another|inactive")
        again = self.th(*ask, stdin="请确认")
        self.assertEqual(again.returncode, 0, again.stderr)
        self.assertTrue(self.board()[0]["paused"])

    def test_ask_sends_the_question_to_the_lead_and_frees_the_workspace(self):
        p, r = self.give_one()
        nid = self.board()[0]["id"]
        r = self.th("ask", "--id", str(nid), "--file", "-", stdin="分页大小用多少？\n默认 20 还是 50\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        timers = [c["argv"] for c in self.bridge_calls() if c["argv"][:2] == ["timer", "add"]]
        ask = timers[-1]
        self.assertEqual(ask[ask.index("-s") + 1], "test:100")
        self.assertNotIn("--inject-if-busy", ask)
        self.assertIn("--silent", ask)
        self.assertIn("--forward", ask)
        self.assertEqual(ask[ask.index("--reply-board") + 1], str(nid))
        self.assertEqual(ask[ask.index("--session-mode") + 1], "reuse")
        self.assertNotIn("分页大小用多少", ask[ask.index("--prompt") + 1])
        self.assertIn(f"th again {nid} --at {self.board()[0]['ask']['at']}", self.prompt())
        it = self.board()[0]
        self.assertTrue(it.get("paused"))
        self.assertTrue(any(c["argv"][:2] == ["workspace", "park"] for c in self.bridge_calls()))
        self.env["CC_SESSION_KEY"] = "test:900"
        again = self.th("ask", "--id", str(nid), "--file", "-", stdin="再问一次\n")
        self.assertNotEqual(again.returncode, 0)
        self.assertEqual(self.th("again", str(nid), "用 20").returncode, 0)

    def test_queued_question_checks_owner_stamp_and_pending_state(self):
        _, nid = self.asked()
        stamp = self.board()[0]["ask"]["at"]
        read = ("ask", "--id", nid, "--at", stamp)
        self.assertIn("th " + " ".join(read), self.prompt())
        first = self.th(*read)
        self.assertEqual(first.returncode, 0, first.stderr)
        self.assertIn("分页大小用多少", first.stdout)
        self.env["CC_SESSION_KEY"] = "test:other"
        self.assertNotEqual(self.th(*read).returncode, 0)
        self.env["CC_SESSION_KEY"] = "test:100"
        self.assertEqual(self.th("again", nid, "分页大小 20").returncode, 0)
        self.assertNotEqual(self.th(*read).returncode, 0)
        self.assertEqual(self.th("ask", "--id", nid, "--file", "-", stdin="新问题").returncode, 0)
        before = self.bridge_calls()
        self.assertNotEqual(self.th(*read).returncode, 0)
        self.assertEqual(self.bridge_calls(), before)
        stamp = self.board()[0]["ask"]["at"]
        self.assertEqual(self.th("ask", "--id", nid, "--at", stamp, "--file", "-", stdin="请决定").returncode, 0)
        self.assertNotEqual(self.th("ask", "--id", nid, "--at", stamp).returncode, 0)

    def test_late_decision_cannot_answer_or_forward_the_next_question(self):
        path, nid = self.asked()
        first = self.board()[0]["ask"]["at"]
        self.assertEqual(self.th("ask", "--id", nid, "--at", first).returncode, 0)
        self.assertEqual(self.th("again", nid, "默认 20 条").returncode, 0)
        self.env["CC_SESSION_KEY"] = "test:900"
        self.assertEqual(self.th("ask", "--id", nid, "--file", "-", stdin="排序顺序？").returncode, 0)
        self.env["CC_SESSION_KEY"] = "test:100"
        before = self.board(), self.bridge_calls(), path.read_text()
        for command in (("ask", "--id", nid, "--at", first, "--file", "-"),
                        ("again", nid, "--at", first, "默认 50 条")):
            late = self.th(*command, stdin="一页几条？")
            self.assertNotEqual(late.returncode, 0)
            self.assertIn("已失效", late.stderr)
            self.assertEqual((self.board(), self.bridge_calls(), path.read_text()), before)
        current = self.board()[0]["ask"]["at"]
        self.assertIn("排序顺序", self.th("ask", "--id", nid, "--at", current).stdout)
        result = self.th("again", nid, "--at", current, "按时间倒序")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("按时间倒序", self.prompt())

    def test_local_steps_wait_for_answer_accepted_dependencies_and_idle_capacity(self):
        path, nid = self.asked()
        stamp = self.board()[0]['ask']['at']
        command = ('steps', '--id', nid, '--at', stamp, '--file', '-')
        self.assertIn(f'th steps --id {nid} --at {stamp}', self.prompt())
        plan = {'blocked': '确定列表接口分页大小', 'steps': [
            {'key': 'prep', 'what': '准备列表接口分页样本', 'after': []},
            {'key': 'check', 'what': '验证列表接口分页结果', 'after': ['blocked', 'prep']}]}
        for invalid in (None, ['unknown'], ['check']):
            plan['steps'][0]['after'] = invalid
            self.assertNotEqual(self.th(*command, stdin=json.dumps(plan)).returncode, 0)
            self.assertEqual(len(self.board()), 1)
        plan['steps'][0]['after'] = []
        for _ in range(2):
            result = self.th(*command, stdin=json.dumps(plan))
            self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(len(self.board()), 4)
        self.assertEqual(self.goal_row(2)['depends_on'], [1, 3, 4])
        self.assertEqual(Path(self.goal_row(2)['where']), path.resolve())
        self.assertEqual(self.goal_row(4)['depends_on'], [1, 3])
        self.assertNotEqual(self.board_cmd('done', '2', '0').returncode, 0)
        self.assertNotEqual(self.th('again', '4', '提前执行').returncode, 0)
        pool = self.root / 'pool.json'
        pool.write_text(json.dumps({'pool': [{'id': '901', 'open': 1}]}))
        initial = len(self.timers())
        self.th('ready')
        self.assertEqual(len(self.timers()), initial)
        self.assertFalse(any(call['argv'][:2] == ['workspace', 'new'] for call in self.bridge_calls()))
        pool.write_text(json.dumps({'pool': [{'id': '901', 'open': 0}]}))
        for _ in range(2):
            result = self.th('ready')
            self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.goal_row(3).get('ws'), 'test:901', result.stderr)
        self.assertTrue(self.goal_row(1)['paused'])
        self.assertTrue(self.goal_row(4)['step_pending'])
        self.assertEqual(len(self.timers()), initial + 1)
        result = self.th('again', nid, '分页大小 20')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(self.goal_row(1)['step_pending'])
        self.assertEqual(self.th('ready').returncode, 0)
        self.assertIn('分页大小 20', self.prompt())
        self.assertEqual(self.goal_row(1)['ws'], 'test:901')
        for number in ('1', '3'):
            self.assertTrue(self.goal_row(4)['step_pending'])
            result = self.board_cmd('returned', number, 'lead-proj')
            self.assertEqual(result.returncode, 0, result.stderr)
            self.th('ready')
            self.assertTrue(self.goal_row(4)['step_pending'])
            result = self.board_cmd('accepted', number)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.th('ready')
        self.assertEqual(self.goal_row(4).get('ws'), 'test:901')
        self.assertEqual(len(self.timers()), initial + 3)

    def test_ready_keeps_original_routing_and_refreshes_sibling_version(self):
        _, nid = self.asked()
        stamp = self.board()[0]['ask']['at']
        plan = {'blocked': '确定列表接口分页大小', 'steps': [
            {'key': 'prep', 'what': '准备列表接口分页样本', 'after': []}]}
        result = self.th('steps', '--id', nid, '--at', stamp, '--file', '-', stdin=json.dumps(plan))
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.th('again', nid, '分页大小 20').returncode, 0)
        self.hooks("def pick_project(path, task):\n    return 'second'\n")
        self.env['CC_PROJECT'] = 'other'
        (self.root / 'pool.json').write_text(json.dumps({'pool': [{'id': '901', 'open': 0}]}))
        result = self.th('ready')
        self.assertEqual(result.returncode, 0, result.stderr)
        for number in (1, 3):
            step = self.goal_row(number)
            self.assertEqual(step['dispatcher'], 'lead-proj')
            self.assertFalse(step.get('executor'))
            self.assertFalse(step.get('step_pending'))
            self.assertTrue(step.get('ws'))

    def test_automatic_step_inherits_fixed_worker_without_reassigning_owner(self):
        self.hooks("def pick_project(path, task):\n    return 'second'\n")
        _, nid = self.asked()
        stamp = self.board()[0]['ask']['at']
        plan = {'blocked': '确定列表接口分页大小', 'steps': [
            {'key': 'prep', 'what': '准备列表接口分页样本', 'after': []}]}
        result = self.th('steps', '--id', nid, '--at', stamp, '--file', '-', stdin=json.dumps(plan))
        self.assertEqual(result.returncode, 0, result.stderr)
        self.env['CC_PROJECT'] = 'other'
        (self.root / 'pool.json').write_text(json.dumps({'pool': [{'id': '901', 'open': 0}]}))
        result = self.th('ready')
        self.assertEqual(result.returncode, 0, result.stderr)
        item = self.goal_row(3)
        self.assertEqual((item['executor'], item['dispatcher']), ('second', 'lead-proj'))
        self.assertTrue(item.get('ws'))

    def test_local_steps_stop_and_unknown_dependencies_survive_rescan(self):
        _, nid = self.asked()
        stamp = self.board()[0]['ask']['at']
        command = ('steps', '--id', nid, '--at', stamp, '--file', '-')
        plan = json.dumps({'blocked': '确定列表接口分页大小', 'steps': [
            {'key': 'prep', 'what': '准备列表接口分页样本', 'after': []}]})
        self.assertEqual(self.th(*command, stdin=plan).returncode, 0)
        initial = len(self.timers())
        rows = self.board()
        for field in ('user_paused', 'halted'):
            rows[1][field] = True
            (self.root / 'board' / 'board.jsonl').write_text(''.join(json.dumps(row) + '\n' for row in rows))
            self.th('ready')
            self.assertEqual(len(self.timers()), initial)
            rows[1][field] = False
        rows[2].pop('depends_on')
        (self.root / 'board' / 'board.jsonl').write_text(''.join(json.dumps(row) + '\n' for row in rows))
        self.th('ready')
        self.assertEqual(len(self.timers()), initial)

    def test_steps_validates_and_records_task_kind_and_review_target(self):
        _, nid = self.asked()
        stamp = self.board()[0]['ask']['at']
        command = ('steps', '--id', nid, '--at', stamp, '--file', '-')

        # Steps with review/audit/verification synonyms and no explicit kind/review_target must be rejected cleanly.
        for title in (
            '非作者只读复审列表接口分页',
            '非作者只读复核列表接口分页',
            '列表接口分页只读审查',
            '列表接口分页独立评审',
        ):
            plan = {'blocked': '确定列表接口分页大小', 'steps': [
                {'key': 'prep', 'what': '准备列表接口分页样本', 'after': []},
                {'key': 'rev', 'what': title, 'after': ['prep']}]}
            res = self.th(*command, stdin=json.dumps(plan, ensure_ascii=False))
            self.assertNotEqual(res.returncode, 0, f'expected rejection for step title {title!r}')
            self.assertIn('--review-target', res.stderr)
            self.assertIn('--kind', res.stderr)
            self.assertEqual(len(self.board()), 1)

        # Invalid kind, conflicting kind/review_target, unknown/forward/self review_target, or unknown keys must fail cleanly.
        bad_plans = [
            {'blocked': '确定列表接口分页大小', 'steps': [
                {'key': 'prep', 'what': '列表接口分页复审按钮', 'after': [], 'kind': 'invalid'}]},
            {'blocked': '确定列表接口分页大小', 'steps': [
                {'key': 'prep', 'what': '列表接口分页复审', 'after': [], 'kind': 'task', 'review_target': '#101'}]},
            {'blocked': '确定列表接口分页大小', 'steps': [
                {'key': 'prep', 'what': '列表接口分页复审', 'after': [], 'kind': 'task', 'task_kind': 'review'}]},
            {'blocked': '确定列表接口分页大小', 'steps': [
                {'key': 'prep', 'what': '列表接口分页复审', 'after': [], 'review_target': '0'}]},
            {'blocked': '确定列表接口分页大小', 'steps': [
                {'key': 'prep', 'what': '列表接口分页复审', 'after': [], 'review_target': 'later'},
                {'key': 'later', 'what': '准备列表接口分页样本', 'after': []}]},
            {'blocked': '确定列表接口分页大小', 'steps': [
                {'key': 'prep', 'what': '列表接口分页复审', 'after': [], 'review_target': 'prep'}]},
            {'blocked': '确定列表接口分页大小', 'steps': [
                {'key': 'prep', 'what': '准备列表接口分页样本', 'after': [], 'extra': 1}]},
            {'blocked': '列表接口分页复核确认', 'steps': [
                {'key': 'prep', 'what': '准备列表接口分页样本', 'after': []}]},
            {'blocked': '列表接口分页复核确认', 'blocked_review_target': 'blocked', 'steps': [
                {'key': 'prep', 'what': '准备列表接口分页样本', 'after': []}]},
        ]
        for bad in bad_plans:
            res = self.th(*command, stdin=json.dumps(bad, ensure_ascii=False))
            self.assertNotEqual(res.returncode, 0, f'expected failure for {bad!r}')
            self.assertEqual(len(self.board()), 1)

        # Valid explicit declarations: blocked_kind=task, step kind=task, step review_target=prior key, and step review_target=#N.
        good_plan = {
            'blocked': '列表接口分页复核方案定稿',
            'blocked_kind': 'task',
            'steps': [
                {'key': 'prep', 'what': '实现列表接口分页审查开关', 'after': [], 'kind': 'task'},
                {'key': 'rev_prep', 'what': '非作者只读复核列表接口分页实现', 'after': ['prep'], 'review_target': 'prep'},
                {'key': 'rev_ext', 'what': '列表接口分页独立评审', 'after': ['blocked', 'prep'], 'review_target': '#101'},
            ],
        }
        ok = self.th(*command, stdin=json.dumps(good_plan, ensure_ascii=False))
        self.assertEqual(ok.returncode, 0, ok.stderr)
        self.assertEqual(len(self.board()), 5)
        blocked_row = self.goal_row(1)
        prep_row = self.goal_row(3)
        rev_prep_row = self.goal_row(4)
        rev_ext_row = self.goal_row(5)
        self.assertEqual(blocked_row.get('task_kind'), 'task')
        self.assertNotIn('review_target', blocked_row)
        self.assertEqual(prep_row.get('task_kind'), 'task')
        self.assertNotIn('review_target', prep_row)
        self.assertEqual(rev_prep_row.get('task_kind'), 'review')
        self.assertEqual(rev_prep_row.get('review_target'), prep_row['id'])
        self.assertEqual(rev_ext_row.get('task_kind'), 'review')
        self.assertEqual(rev_ext_row.get('review_target'), 101)

    def test_ask_from_the_chat_passes_the_pending_question_to_the_user(self):
        p, nid = self.asked()
        self.assertEqual(self.board()[0]["ask"]["to"], "lead")
        self.assertIn(f"th ask --id {nid} --at {self.board()[0]['ask']['at']} --file - 问用户", self.prompt())
        self.break_cmd("send--p", "没连上")
        self.assertEqual(self.th("ask", "--id", nid, "--file", "-", stdin="一页几条？\n推荐 20\n").returncode, 1)
        self.assertEqual(self.board()[0]["ask"]["to"], "lead")  # 没发出去就不标
        (self.root / "fail-send--p").unlink()
        r = self.th("ask", "--id", nid, "--file", "-", stdin="一页几条？\n推荐 20\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        sent = self.bridge_calls()[-1]["argv"]
        self.assertEqual((sent[0], sent[sent.index("-s") + 1], sent[sent.index("--message") + 1]), ("send", "test:100", "一页几条？\n推荐 20"))
        it = self.board()[0]
        self.assertEqual((it["ask"]["to"], it["ask"]["title"], it["wait_kind"]), ("user", "一页几条？", "user"))
        self.assertNotEqual(self.th("ask", "--id", nid, "--file", "-", stdin="再问？\n").returncode, 0)  # 已经在等用户，不重发
        self.human('20 条')
        self.assertEqual(self.th("again", "--user", nid, "20 条").returncode, 0)
        self.assertNotIn("paused", self.board()[0])

    def hooks(self, code):
        (self.root / "hooks.py").write_text(code, encoding="utf-8")
        self.env["LEAD_LOCAL_HOOKS"] = str(self.root / "hooks.py")

    def test_give_uses_the_fixed_executor_and_falls_back_when_it_is_cooling(self):
        self.hooks("def pick_project(path, task):\n    return 'second'\n")
        _, r = self.give_one()
        self.assertEqual(r.returncode, 0, r.stderr)
        it = self.board()[-1]
        self.assertEqual((it["executor"], it["dispatcher"]), ("second", "lead-proj"))
        self.assertEqual(self.timers()[-1][self.timers()[-1].index("-p") + 1], "second")
        self.break_cmd("workspace-claim", "project model is cooling down after quota exhaustion", "second")
        _, r = self.give_one()
        self.assertEqual(r.returncode, 0, r.stderr)
        it = self.board()[-1]
        self.assertEqual((it.get("executor") or "", it["dispatcher"]), ("", "lead-proj"))
        self.assertEqual(self.timers()[-1][self.timers()[-1].index("-p") + 1], "lead-proj")

    def test_ok_with_files_goes_through_the_machines_pass_gate(self):
        p, r = self.give_one()
        nid = str(self.board()[0]["id"])
        shot, side = self.root / "out.png", self.root / "side.png"
        shot.write_bytes(b"png")
        side.write_bytes(b"png")
        self.hooks(f"def pass_gate(rec, notes, have, shots, rng):\n"
                   f"    open({str(self.root / 'gate.txt')!r}, 'a').write(repr((rec['file'], notes, have, shots, rng)) + '\\n')\n"
                   f"    import os\n    return [{str(side)!r}], (['不像'] if os.path.exists({str(self.root / 'bad')!r}) else [])\n")
        (self.root / "bad").write_text("")
        before = len(self.bridge_calls())
        r = self.th("ok", nid, "都做到", str(shot))
        self.assertEqual(r.returncode, 1)
        self.assertIn("不像", r.stderr)
        self.assertIn(f"th no {nid}", r.stderr)
        self.assertEqual(self.bridge_calls()[before:], [])  # 判没过：文字、成品都没放行
        (self.root / "bad").unlink()
        r = self.th("ok", nid, "都做到", str(shot), "--no-video")
        self.assertEqual(r.returncode, 0, r.stderr)
        where, files = str(p.resolve()), [str(shot.resolve())]
        self.assertEqual((self.root / "gate.txt").read_text().splitlines()[-1], repr((where, where, [], files, "")))
        passed, sent = [c["argv"] for c in self.bridge_calls()[before:]]
        self.assertEqual(passed, ["report", "pass", "--id", nid, "--verdict", "都做到", "--no-video", "--with-files", "--carries", *files])
        self.assertEqual(sent[:sent.index("--message")], ["send", "-p", "lead-proj", "-s", "test:100", "--board-id", nid,
                                                          "--image", str(side), "--image", *files])
        self.assertNotEqual(self.th("ok", nid, "都做到", str(self.root / "gone.png")).returncode, 0)

    def test_ok_with_files_without_a_machine_gate_needs_a_comparison(self):
        p, r = self.give_one()
        nid = str(self.board()[0]["id"])
        shot = self.root / "out.png"
        shot.write_bytes(b"png")
        p.write_text(p.read_text(encoding="utf-8") + "\n## 原件\n- 封面：原件=静图；我们=静图；证据=/x.png\n", encoding="utf-8")
        before = len(self.bridge_calls())
        r = self.th("ok", nid, "都做到", str(shot))
        self.assertEqual(r.returncode, 1)
        self.assertIn("有原件没登记", r.stderr)
        self.assertEqual(self.bridge_calls()[before:], [])

    def test_give_warns_numeric_threshold_with_forbidden_zone_and_back_blocks_unnumbered_self_hold(self):
        p = self.root / "t2662.md"
        p.write_text("## 用户原话\n压低延迟\n\n## 验收标准\n1. 白等 <= 0.3s\n\n禁区：不碰 9931 排序服务\n\n## 停止条件\n交回即可\n", encoding="utf-8")
        self.human('压低延迟')
        r = self.th("give", "--notes", str(p), "压低延迟")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("数字验收线", r.stderr)
        nid = str(self.board()[-1]["id"])
        bad = self.root / "bad_back.md"
        bad.write_text("完成了，剩两件小的我自己收。\n", encoding="utf-8")
        rb = self.th("back", "--id", nid, "--file", str(bad))
        self.assertNotEqual(rb.returncode, 0)
        self.assertIn("剩余项表", rb.stderr)
        good = self.root / "good_back.md"
        good.write_text("完成了。\n\n剩余项：项｜待开卡｜橘｜明天；剩下两件小的我自己收。\n", encoding="utf-8")
        rg = self.th("back", "--id", nid, "--file", str(good))
        self.assertEqual(rg.returncode, 0, rg.stderr)

    def test_back_blocks_pushing_owner_choice_back(self):
        """12-12 反思 a 类 #5：交回写「这两件都还没开卡，要主角色定谁做」被拦；写清负责人或引号引用可过。"""
        p = self.root / "t2969.md"
        p.write_text("## 用户原话\n清旧桥\n\n## 验收标准\n旧桥退出\n\n## 停止条件\n交回即可\n", encoding="utf-8")
        self.human('清旧桥')
        self.assertEqual(self.th("give", "--notes", str(p), "清旧桥").returncode, 0)
        nid = str(self.board()[-1]["id"])
        for i, bad_text in enumerate(("完成了。\n\n这两件都还没开卡，要主角色定谁做。\n",
                                      "完成了。\n\n剩下的谁来做请主角色定。\n")):
            bad = self.root / f"bad{i}.md"
            bad.write_text(bad_text, encoding="utf-8")
            rb = self.th("back", "--id", nid, "--file", str(bad))
            self.assertNotEqual(rb.returncode, 0, bad_text)
            self.assertIn("负责人和检查时间", rb.stderr)
        good = self.root / "good.md"
        good.write_text("完成了。\n\n反思原句「要主角色定谁做」已拦。剩余项：装线上后看日志｜#3001｜龙娘｜12-14 10:00\n", encoding="utf-8")
        rg = self.th("back", "--id", nid, "--file", str(good))
        self.assertEqual(rg.returncode, 0, rg.stderr)


    # —— #2845：参照路径、上一棒留下的 ——
    REFS = ("## 用户原话\n先抢救一下\n\n## 验收标准\n参照 scripts/chrome_user_driver.py:434、:570、:1160 和 "
            "notes/2823-client-timing/README.md，底分支待工作区查。\n\n## 停止条件\n交回即可\n")

    def test_give_refuses_reference_paths_nobody_can_find(self):
        """12-11 #2836 那份任务单的写法：参照没写根目录，点名每一条，不上板不认领。"""
        p = self.root / "t.md"
        p.write_text(self.REFS, encoding="utf-8")
        r = self.th("give", "--notes", str(p), "R6 单实例实测")
        self.assertEqual(r.returncode, 3, r.stderr)
        for part in ("scripts/chrome_user_driver.py:434、:570、:1160", "notes/2823-client-timing/README.md", "不是完整路径", "待工作区查"):
            self.assertIn(part, r.stderr)
        self.assertEqual(self.board(), [])
        self.assertEqual(self.bridge_calls(), [])

    def test_give_passes_references_that_exist_or_are_left_to_the_workspace(self):
        repo = self.root / "repo"
        (repo / "scripts").mkdir(parents=True)
        (repo / "scripts" / "driver.py").write_text("x")
        for n, body in enumerate((
                "参照：无（新建）。底分支待工作区查。",
                f"参照 {repo}/scripts/driver.py:12 的做法。",
                f"仓库 {repo} 。参照 scripts/driver.py:12、:40 的做法。",          # 相对路径在文件里写的目录下找得到
                "这句没说照谁做，scripts/nope.py 不查。用户说「参照 a/b.py」也不查。")):
            p = self.root / f"ok{n}.md"
            title = ("列表接口改分页", "登录页换配色", "导出报表加水印", "清理过期缓存")[n]
            self.request(p, '请修改' + title, body)
            r = self.th("give", "--notes", str(p), title)
            self.assertEqual(r.returncode, 0, body + r.stderr)
        p = self.root / "gone.md"
        p.write_text(f"## 用户原话\n改\n\n## 验收标准\n参照 {repo}/scripts/gone.py\n\n## 停止条件\n交回即可\n", encoding="utf-8")
        r = self.th("give", "--notes", str(p), "升级依赖版本")
        self.assertEqual(r.returncode, 3)
        self.assertIn("盘上不存在", r.stderr)

    def test_again_refuses_a_task_file_whose_references_went_bad(self):
        p = self.root / "t.md"
        p.write_text(TASK, encoding="utf-8")
        self.assertEqual(self.th("give", "--notes", str(p), "列表接口改分页").returncode, 0)
        nid = str(self.board()[0]["id"])
        (self.root / "data" / "team_workspaces.json").write_text(json.dumps({"tasks": {nid: {"id": int(nid), "state": "paused", "by": "park"}}}))
        before = sum(c["argv"][:2] == ["workspace", "claim"] for c in self.bridge_calls())
        r = self.th("again", nid, "参照 core/list.go:30 改")
        self.assertEqual(r.returncode, 3, r.stderr)
        self.assertIn("core/list.go:30", r.stderr)
        self.assertEqual(sum(c["argv"][:2] == ["workspace", "claim"] for c in self.bridge_calls()), before)

    def _moved(self, events, to="test:901"):
        """派一件活（工作区 900），桥记它 20 分钟前到 10 分钟前在 900、之后停下；流水里放 events；再把池子换成只有工作区 901。返回任务文件和编号。"""
        p = self.root / "t.md"
        p.write_text(TASK, encoding="utf-8")
        self.assertEqual(self.th("give", "--notes", str(p), "列表接口改分页").returncode, 0)
        nid = self.board()[0]["id"]
        # 时间按现在往前推：上一棒 20 分钟前开工、10 分钟前停。写死钟点（旧写法「今天 10:00」）时，
        # 早上 10 点前跑，测试里刚写的文件改动时间早于「开工」，不算上一棒改的，用例就红了（#2970）。
        t0 = datetime.datetime.now().astimezone().replace(microsecond=500000) - datetime.timedelta(minutes=20)
        at = lambda minutes: (t0 + datetime.timedelta(minutes=minutes)).isoformat()  # noqa: E731
        data = self.root / "data"
        (data / "team_task_events.jsonl").write_text("".join(json.dumps(e) + "\n" for e in (
            {"at": at(0), "id": nid, "to": "dispatched", "ws": "test:900"},
            {"at": at(0.03), "id": nid, "to": "working", "ws": "test:900"},
            {"at": at(10), "id": nid, "to": "paused", "ws": ""},
            {"at": at(11), "id": nid, "to": "dispatched", "ws": to})))
        (data / "events.jsonl").write_text("".join(json.dumps(dict(e, time=at(k + 1))) + "\n" for k, e in enumerate(events)))
        (data / "team_workspaces.json").write_text(json.dumps({
            "parents": {"test:100": [{"id": "900", "name": "工作区1"}, {"id": "901", "name": "工作区2"}]},
            "tasks": {str(nid): {"id": nid, "state": "paused", "by": "park"}}}))
        wid = to.split(":")[1]
        (self.root / "pool.json").write_text(json.dumps({"parent": "test:100", "pool": [{"id": wid, "name": f"工作区{wid}", "open": 0}]}))
        return p, nid

    def test_again_in_another_workspace_carries_what_the_last_one_left(self):
        """换工作区重派：上一棒工具调用里写到、在它干活期间改过的文件（完整路径）和最后几步由程序附进任务文件和开工提示。"""
        work = self.root / "work"
        work.mkdir()
        made, old = work / "entry.py", work / "read-only.md"
        made.write_text("x")
        old.write_text("x")
        import os
        os.utime(old, (0, 0))  # 上一棒只读过它，没改
        tool = lambda name, text, **data: {"type": "tool", "project": "w", "session_key": "test:900", "text": text, "data": dict(data, tool=name)}  # noqa: E731
        p, nid = self._moved([
            tool("Bash", f"sed -n 1,5p {old}"),
            tool("Patch", '[{"diff":"@@ long…', paths=["entry.py", str(work / "deleted.py")], dir=str(work)),   # 路径在截掉的正文之后，靠 data.paths
            {"type": "tool", "project": "x", "session_key": "test:777", "text": f"touch {work}/other.txt", "data": {"tool": "Bash"}},
            {"type": "reply", "project": "w", "session_key": "test:900", "text": "入口写了一半，开机请求还没发"},
        ])
        r = self.th("again", str(nid), "接着做")
        self.assertEqual(r.returncode, 0, r.stderr)
        text = p.read_text(encoding="utf-8")
        sec = text.split("## 上一棒留下的（程序附）", 1)[1].split("## 接着做", 1)[0]
        self.assertIn("工作区1（w）", sec)
        self.assertIn(f"- {made}（", sec)
        self.assertIn(f"- {work / 'deleted.py'}（上一棒写过，已不在盘上）", sec)
        self.assertNotIn(str(old) + "（", sec)
        self.assertNotIn("other.txt", sec)
        self.assertIn(f"Bash sed -n 1,5p {old}", sec)
        self.assertIn("最后说的话：入口写了一半，开机请求还没发", sec)
        timer = [c["argv"] for c in self.bridge_calls() if c["argv"][:2] == ["timer", "add"]][-1]
        self.assertIn(str(made), timer[timer.index("--prompt") + 1])

    def test_again_in_another_workspace_says_so_when_nothing_was_left(self):
        p, nid = self._moved([])
        r = self.th("again", str(nid), "接着做")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("上一棒没有留下文件。它一次工具都没调用过。", p.read_text(encoding="utf-8"))

    def test_again_in_the_same_workspace_adds_no_such_section(self):
        p, nid = self._moved([], to="test:900")  # 接回原工作区，会话还在
        r = self.th("again", str(nid), "接着做")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertNotIn("上一棒", p.read_text(encoding="utf-8"))

    # —— #2880：停止条件、补话熔断、计费机器一物一主 ——
    def test_give_refuses_a_task_file_without_a_stop_section_and_says_how_to_write_it(self):
        p = self.root / "t.md"
        p.write_text("## 用户原话\n改分页\n\n## 验收标准\n1. curl 返回 page\n", encoding="utf-8")
        r = self.th("give", "--notes", str(p), "改分页")
        self.assertEqual(r.returncode, 1)
        self.assertIn("停止条件", r.stderr)
        self.assertIn("交回即可", r.stderr)
        self.assertEqual(self.board(), [])
        self.assertEqual(self.bridge_calls(), [])
        p.write_text(p.read_text(encoding="utf-8") + "\n## 停止条件\n做一小时没合就交回已做的\n", encoding="utf-8")
        self.human('改分页')
        self.assertEqual(self.th("give", "--notes", str(p), "改分页").returncode, 0)

    def test_again_on_an_old_task_file_without_a_stop_section_is_not_refused(self):
        p = self.root / "old.md"
        p.write_text("## 用户原话\n改分页\n\n## 验收标准\n1. curl\n", encoding="utf-8")
        nid = self.board_row(p)
        r = self.th("again", str(nid), "接着做")
        self.assertEqual(r.returncode, 0, r.stderr)

    def board_row(self, p, **extra):
        f = self.root / "board" / "board.jsonl"
        rows = self.board()
        nid = max([0] + [x["id"] for x in rows]) + 1
        rows.append({"id": nid, "what": "旧活", "where": str(p), "status": "暂停", "who": "-", "chat": "test:100",
                     "dispatcher": "lead-proj", "paused": "12-11 20:00", "pause_why": "等用户", **extra})
        f.write_text("".join(json.dumps(x, ensure_ascii=False) + "\n" for x in rows), encoding="utf-8")
        return nid

    def board_cmd(self, *args):
        return subprocess.run([sys.executable, "-I", str(HERE.parent / "gate" / "board.py"), *args],
                              capture_output=True, text=True, env=self.env, cwd=self.root, timeout=30)

    def fuse_log(self):
        f = self.root / "board" / "nudge-fuse.jsonl"
        return [json.loads(l) for l in f.read_text(encoding="utf-8").splitlines()] if f.exists() else []

    def test_the_third_nudge_on_one_task_reminds_the_sender_with_the_users_words_and_logs_it(self):
        p, r = self.give_one()
        nid = self.board()[0]["id"]
        r1 = self.th("say", str(nid), "先别开机")
        r2 = self.th("say", str(nid), "等守护撤了再开")
        for r in (r1, r2):
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertNotIn("熔断", r.stdout + r.stderr)
        r3 = self.th("say", str(nid), "确认撤了没")
        self.assertEqual(r3.returncode, 0, r3.stderr)  # 第一周只提醒，不拦
        self.assertIn(f"#{nid} 第 3 次补话", r3.stdout)
        self.assertIn("把列表接口改成分页", r3.stdout)  # 用户原话
        self.assertIn("等守护撤了再开", r3.stdout)
        self.assertIn("改目标", r3.stdout)
        timers = [c for c in self.bridge_calls() if c["argv"][:2] == ["timer", "add"]]
        self.assertIn("确认撤了没", timers[-1]["argv"][timers[-1]["argv"].index("--prompt") + 1])  # 照样送到
        log = self.fuse_log()
        self.assertEqual([x["n"] for x in log], [1, 2, 3])
        self.assertEqual([x["trip"] for x in log], [False, False, True])
        self.assertFalse(any(x["blocked"] for x in log))

    def test_again_counts_with_say(self):
        p = self.root / "t.md"
        p.write_text(TASK, encoding="utf-8")
        nid = self.board_row(p)
        f = self.root / "board" / "board.jsonl"
        for k, words in enumerate(("补一", "补二", "补三")):
            rows = self.board()
            rows[0].update(paused="12-11 20:00", pause_why="等用户")
            rows[0].pop("ws", None)
            f.write_text("".join(json.dumps(x, ensure_ascii=False) + "\n" for x in rows), encoding="utf-8")
            r = self.th("again", str(nid), words)
            self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("第 3 次补话", r.stdout)
        self.assertEqual([x["cmd"] for x in self.fuse_log()], ["again"] * 3)

    def test_say_again_and_hold_never_append_to_a_non_handoff_where(self):
        """where 指向代码或普通非交接 Markdown 时，say 转话与 again 续派都不往里写，且 say 提示不误报已写入。"""
        cases = [
            ("worker.py", "def run():\n    return 1\n"),
            ("README.md", "# 项目说明\n这里没有交接节标题。\n"),
        ]
        for filename, body in cases:
            with self.subTest(filename=filename):
                target = self.root / filename
                target.write_text(body, encoding="utf-8")
                before = target.read_bytes()
                nid = self.board_row(target, ws="test:900", status="已交接", paused=None, pause_why=None)
                r = self.th("say", str(nid), "分页大小默认 20")
                self.assertEqual(r.returncode, 0, r.stderr)
                self.assertIn("不是交接文件", r.stderr)
                prompt = self.timers()[-1][self.timers()[-1].index("--prompt") + 1]
                self.assertIn("分页大小默认 20", prompt)  # 话照样送到
                self.assertIn("未写入任务文件", prompt)
                self.assertNotIn("已记进", prompt)
                rows = self.board()
                row = next(x for x in rows if x["id"] == nid)
                row.update(paused="12-11 20:00", pause_why="等用户")
                row.pop("ws", None)
                (self.root / "board" / "board.jsonl").write_text(
                    "".join(json.dumps(x, ensure_ascii=False) + "\n" for x in rows), encoding="utf-8")
                r = self.th("again", str(nid), "再加一个总数字段")
                self.assertEqual(r.returncode, 0, r.stderr)
                self.assertIn("不是交接文件", r.stderr)
                after_row = next(x for x in self.board() if x["id"] == nid)
                self.assertEqual(after_row["status"], "已交接")  # 续派本身照常完成
                self.assertEqual(target.read_bytes(), before)

    def test_say_appends_to_handoff_md_and_reports_skip_when_append_forward_returns_false(self):
        """合规交接 .md 正常追加并提示已记进；append_forward 返回 False 或无路径时不误报已写入。"""
        task_md = self.root / "handoff.md"
        task_md.write_text(TASK, encoding="utf-8")
        nid = self.board_row(task_md, ws="test:900", status="已交接", paused=None, pause_why=None)
        r = self.th("say", str(nid), "先核对分页参数")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("先核对分页参数", task_md.read_text(encoding="utf-8"))
        prompt = self.timers()[-1][self.timers()[-1].index("--prompt") + 1]
        self.assertIn(f"已记进 {task_md}「转交结果」节", prompt)

        empty_nid = self.board_row("", ws="test:900", status="已交接", paused=None, pause_why=None)
        r_empty = self.th("say", str(empty_nid), "补充无文件路径")
        self.assertEqual(r_empty.returncode, 0, r_empty.stderr)
        self.assertIn("没有交接文件", r_empty.stderr)
        empty_prompt = self.timers()[-1][self.timers()[-1].index("--prompt") + 1]
        self.assertIn("补充无文件路径", empty_prompt)
        self.assertIn("未写入任务文件", empty_prompt)
        self.assertNotIn("已记进", empty_prompt)

        fake_gate = self.root / "fake_gate"
        fake_gate.mkdir()
        real_gate = str(HERE.parent / "gate")
        (fake_gate / "board.py").write_text(
            "import importlib.util, pathlib\n"
            f"_spec = importlib.util.spec_from_file_location('_real_board', {str(Path(real_gate) / 'board.py')!r})\n"
            "_real = importlib.util.module_from_spec(_spec)\n"
            "_spec.loader.exec_module(_real)\n"
            "for _k, _v in vars(_real).items():\n"
            "    if not _k.startswith('__'):\n"
            "        globals()[_k] = _v\n"
            "def append_forward(path, line):\n"
            "    return False\n",
            encoding="utf-8",
        )
        env = dict(self.env, GATE_DIR=str(fake_gate))
        r_skip = subprocess.run(
            [sys.executable, "-I", str(HERE / "th"), "say", str(nid), "返回值拒绝测试"],
            capture_output=True, text=True, env=env, cwd=self.root, timeout=30,
        )
        self.assertEqual(r_skip.returncode, 0, r_skip.stderr)
        skip_prompt = self.timers()[-1][self.timers()[-1].index("--prompt") + 1]
        self.assertIn("返回值拒绝测试", skip_prompt)
        self.assertIn("未写入任务文件", skip_prompt)
        self.assertNotIn("已记进", skip_prompt)

    def test_is_handoff_fallback_matches_board_rules(self):
        """当运行中的 board 没有 is_handoff_file 时，th 兜底判断与新版规则一致（原始路径不 strip）。"""
        code = (
            "import importlib.machinery, importlib.util, os, sys\n"
            f"sys.path.insert(0, {str(HERE)!r})\n"
            f"sys.path.insert(0, {str(HERE.parent / 'gate')!r})\n"
            "import board\n"
            "delattr(board, 'is_handoff_file')\n"
            f"loader = importlib.machinery.SourceFileLoader('th_mod', {str(HERE / 'th')!r})\n"
            "spec = importlib.util.spec_from_loader('th_mod', loader)\n"
            "th_mod = importlib.util.module_from_spec(spec)\n"
            "spec.loader.exec_module(th_mod)\n"
            f"os.chdir({str(self.root)!r})\n"
            "import json\n"
            "print(json.dumps({p: th_mod.is_handoff(p) for p in sys.argv[1:]}))\n"
        )
        (self.root / "plain.md").write_text("# 标题\n正文\n", encoding="utf-8")
        (self.root / "heading.md").write_text("###  用户原话  \n内容\n\n### 验收标准\n1. ok\n", encoding="utf-8")
        (self.root / "single_acceptance.md").write_text("# 报告\n\n## 验收标准\n1. ok\n", encoding="utf-8")
        (self.root / "inline_code.md").write_text("```inline``` text\n\n## 用户原话\n内容\n\n## 验收标准\n1. ok\n", encoding="utf-8")
        (self.root / "indented_four_open.md").write_text("    ```\n\n## 用户原话\n内容\n\n## 验收标准\n1. ok\n", encoding="utf-8")
        (self.root / "indented_four_close.md").write_text("   ```\n    ```\n## 用户原话\n示例\n\n## 验收标准\n示例\n", encoding="utf-8")
        (self.root / " lead.md").write_text("## 用户原话\n内容\n\n## 验收标准\n1. ok\n", encoding="utf-8")
        (self.root / "legacy_noext").write_text("## 转交结果\n- 1\n", encoding="utf-8")
        (self.root / "plain_noext").write_text("普通文本\n", encoding="utf-8")
        (self.root / "old.prompt").write_text("无标题的旧交接\n", encoding="utf-8")
        (self.root / "code.py").write_text("## 用户原话\n# comment\n", encoding="utf-8")
        inputs = [
            "plain.md", "heading.md", "single_acceptance.md", "inline_code.md",
            "indented_four_open.md", "indented_four_close.md", " lead.md", "legacy_noext",
            "plain_noext", "old.prompt", "code.py", "   ", "",
            "https://example.com/a.md", "missing.md",
        ]
        r = subprocess.run([sys.executable, "-I", "-c", code, *inputs],
                           capture_output=True, text=True, env=self.env, cwd=self.root, timeout=30)
        self.assertEqual(r.returncode, 0, r.stderr)
        got = json.loads(r.stdout)
        self.assertEqual(got, {
            "plain.md": False,
            "heading.md": True,
            "single_acceptance.md": False,
            "inline_code.md": True,
            "indented_four_open.md": True,
            "indented_four_close.md": False,
            " lead.md": True,
            "legacy_noext": True,
            "plain_noext": False,
            "old.prompt": True,
            "code.py": False,
            "   ": False,
            "": False,
            "https://example.com/a.md": False,
            "missing.md": False,
        })

    def test_hold_on_a_non_handoff_task_file_still_dispatches_without_writing_it(self):
        p = self.root / "notes.txt"
        p.write_text(TASK.replace("把列表接口改成分页", "A3 上跑一轮出图"), encoding="utf-8")
        before = p.read_bytes()
        self.human('A3 上跑一轮出图')
        r = self.th("give", "--notes", str(p), "--hold", "A3@23:59", "A3 上跑一轮出图")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("不是交接文件", r.stderr)
        self.assertIn("聊天原文和占用说明", r.stderr)
        self.assertEqual(p.read_bytes(), before)
        self.assertEqual(self.board()[0]["occupy"]["machine"], "A3")

        q = self.root / "plain_task.txt"
        self.request(q, "写一份接口示例清单", "1. 文件包含示例字段")
        q_before = q.read_bytes()
        r2 = self.th("give", "--notes", str(q), "写一份接口示例清单")
        self.assertEqual(r2.returncode, 0, r2.stderr)
        self.assertIn("不是交接文件", r2.stderr)
        self.assertIn("聊天原文", r2.stderr)
        self.assertEqual(q.read_bytes(), q_before)

    def test_a_machine_with_an_owner_refuses_a_second_task_until_it_is_released(self):
        p = self.root / "a.md"
        p.write_text(TASK.replace("把列表接口改成分页", "A3 上跑一轮出图"), encoding="utf-8")
        self.human('A3 上跑一轮出图')
        r = self.th("give", "--notes", str(p), "--hold", "A3@23:59", "A3 上跑一轮出图")
        self.assertEqual(r.returncode, 0, r.stderr)
        first = self.board()[0]
        self.assertEqual(first["occupy"]["machine"], "A3")
        self.assertIn("perl", r.stdout)  # 开机命令自带到点必关的写法
        self.assertIn("## 占用（程序附）", p.read_text(encoding="utf-8"))
        lst = self.board_cmd("list")
        self.assertIn("占用 A3", lst.stdout)
        before = len(self.bridge_calls())
        q = self.root / "b.md"
        q.write_text(TASK.replace("把列表接口改成分页", "a3 开机测速度"), encoding="utf-8")
        for args in (("--hold", "A3@23:30", "换一种量法"), ("A3 再开机测一次",)):
            r = self.th("give", "--notes", str(q), *args)
            self.assertEqual(r.returncode, 1, r.stderr)
            self.assertIn(f"#{first['id']} 占着 A3", r.stderr)
            self.assertIn("23:59 必关", r.stderr)
        self.assertEqual(len(self.board()), 1)
        self.assertEqual(len(self.bridge_calls()), before)
        self.request(q, '查看 A3 日志', '不占 A3：只读它的日志')
        self.assertEqual(self.th("give", "--notes", str(q), "A3 读日志").returncode, 0)
        # 机器关了撤占用，第二件就能占
        r = self.board_cmd("occupy", str(first["id"]), "--off")
        self.assertEqual(r.returncode, 0, r.stderr)
        q2 = self.root / "c.md"
        q2.write_text(TASK.replace("把列表接口改成分页", "换上新卡跑一轮"), encoding="utf-8")
        self.human('换上新卡跑一轮')
        self.assertEqual(self.th("give", "--notes", str(q2), "--hold", "A3@23:30", "换上新卡跑一轮").returncode, 0)

    def test_hold_with_a_bad_time_is_refused(self):
        p = self.root / "a.md"
        p.write_text(TASK, encoding="utf-8")
        r = self.th("give", "--notes", str(p), "--hold", "A3", "跑")
        self.assertEqual(r.returncode, 1)
        self.assertIn("机器@几点必关", r.stderr)
        self.assertEqual(self.board(), [])

    def test_ok_blocks_fix_author_and_allows_original_author_after_review_fix(self):
        p = self.root / "swap.md"
        p.write_text(TASK, encoding="utf-8")
        nid = self.board_row(
            p,
            status="待核增量(abc1234)",
            who="工作区1author-a",
            executor="author-a",
            original_author="author-a",
            fix_author="reviewer-b",
            fix_commit="abc1234",
            fix_commits=["abc1234"],
            swap_count=1,
            swap_limit=2,
            swap_state="awaiting_author_verify",
            reviewer="author-a",
            returned_at="2026-12-20T10:00:00+00:00",
            paused=None,
            pause_why=None,
        )
        before = len(self.bridge_calls())
        self.env["CC_PROJECT"] = "reviewer-b"
        r_block = self.th("ok", str(nid), "looks good")
        self.assertNotEqual(r_block.returncode, 0)
        self.assertIn("自审", r_block.stderr)
        self.assertEqual(self.bridge_calls()[before:], [])

        self.env["CC_PROJECT"] = "author-a"
        r_pass = self.th("ok", str(nid), "verified incremental diff")
        self.assertEqual(r_pass.returncode, 0, r_pass.stderr)
        self.assertTrue(any(c["argv"][:2] == ["report", "pass"] for c in self.bridge_calls()[before:]))

    def test_ok_awaiting_author_verify_blocks_third_party_and_fix_commit_mismatch(self):
        p = self.root / "swap-strict.md"
        p.write_text(TASK, encoding="utf-8")
        nid = self.board_row(
            p,
            status="待核增量(7ce377f)",
            who="工作区1author-a",
            executor="author-a",
            dispatcher="reviewer-b",
            original_author="author-a",
            fix_author="reviewer-b",
            fix_commit="7ce377ffa",
            fix_commits=["7ce377ffa"],
            swap_count=1,
            swap_limit=2,
            swap_state="awaiting_author_verify",
            reviewer="author-a",
            returned_at="2026-12-20T10:00:00+00:00",
            paused=None,
            pause_why=None,
        )
        before = len(self.bridge_calls())

        # Third-party proxy is rejected before calling the bridge.
        self.env["CC_PROJECT"] = "peer-c"
        r_third = self.th("ok", str(nid), "proxy pass")
        self.assertNotEqual(r_third.returncode, 0)
        self.assertIn("author-a", r_third.stderr)
        self.assertEqual(self.bridge_calls()[before:], [])

        # Registered reviewer with mismatched --fix-commit is rejected before calling the bridge.
        self.env["CC_PROJECT"] = "author-a"
        r_bad_commit = self.th("ok", str(nid), "wrong sha", "--fix-commit", "deadbeef")
        self.assertNotEqual(r_bad_commit.returncode, 0)
        self.assertIn("提交号", r_bad_commit.stderr)
        self.assertEqual(self.bridge_calls()[before:], [])

        # Registered reviewer with matching --fix-commit forwards the flag to report pass.
        r_ok = self.th("ok", str(nid), "verified increment", "--fix-commit", "7ce377f")
        self.assertEqual(r_ok.returncode, 0, r_ok.stderr)
        pass_calls = [c["argv"] for c in self.bridge_calls()[before:] if c["argv"][:2] == ["report", "pass"]]
        self.assertTrue(pass_calls and "--fix-commit" in pass_calls[-1] and "7ce377f" in pass_calls[-1], pass_calls)

    def test_back_with_fix_commit_records_review_fix_swap_and_blocks_self_review(self):
        p = self.root / "swap-back.md"
        p.write_text(TASK, encoding="utf-8")
        nid = self.board_row(
            p,
            status="已交回待验收",
            who="工作区1author-a",
            executor="author-a",
            dispatcher="lead-proj",
            paused=None,
            pause_why=None,
        )
        before = len(self.bridge_calls())
        self.env["CC_PROJECT"] = "author-a"
        r_self = self.th("back", "--id", str(nid), "--file", "-", "--fix-commit", "abc1234", stdin="fixed issue\n")
        self.assertNotEqual(r_self.returncode, 0)
        self.assertIn("原作者", r_self.stderr)
        self.assertFalse(any(c["argv"][:2] == ["workspace", "exit"] for c in self.bridge_calls()[before:]))

        self.env["CC_PROJECT"] = "reviewer-b"
        r_ok = self.th(
            "back", "--id", str(nid), "--file", "-",
            "--fix-commit", "abc1234",
            "--fix-note", "fixed null check",
            stdin="applied small fix\n1. tests pass\n",
        )
        self.assertEqual(r_ok.returncode, 0, r_ok.stderr)
        self.assertTrue(any(c["argv"][:2] == ["workspace", "exit"] for c in self.bridge_calls()[before:]))
        row = self.goal_row(nid)
        self.assertEqual(row["original_author"], "author-a")
        self.assertEqual(row["fix_author"], "reviewer-b")
        self.assertEqual(row["fix_commit"], "abc1234")
        self.assertEqual(row["swap_count"], 1)
        self.assertEqual(row["swap_state"], "awaiting_author_verify")
        self.assertEqual(row["reviewer"], "author-a")
        self.assertEqual(row["swap_note"], "fixed null check")

    def test_back_with_drift_escalates_and_rolls_back_on_exit_failure(self):
        p = self.root / "swap-drift.md"
        p.write_text(TASK, encoding="utf-8")
        nid = self.board_row(
            p,
            status="已交回待验收",
            who="工作区1author-a",
            executor="author-a",
            dispatcher="lead-proj",
            paused=None,
            pause_why=None,
        )
        self.env["CC_PROJECT"] = "reviewer-b"
        r_drift = self.th(
            "back", "--id", str(nid), "--file", "-",
            "--drift", "--fix-note", "requirement split",
            stdin="found requirement drift\n",
        )
        self.assertEqual(r_drift.returncode, 0, r_drift.stderr)
        row = self.goal_row(nid)
        self.assertEqual(row["swap_state"], "escalated")
        self.assertEqual(row["status"], "审改分歧待拍板")
        self.assertEqual(row["swap_note"], "requirement split")

        nid2 = self.board_row(
            p,
            status="已交回待验收",
            who="工作区1author-a",
            executor="author-a",
            dispatcher="lead-proj",
            paused=None,
            pause_why=None,
        )
        before_row = self.goal_row(nid2)
        self.break_cmd("workspace-exit", "bridge error")
        r_fail = self.th(
            "back", "--id", str(nid2), "--file", "-",
            "--fix-commit", "def5678",
            stdin="applied fix\n",
        )
        self.assertNotEqual(r_fail.returncode, 0)
        after_row = self.goal_row(nid2)
        self.assertEqual({k: v for k, v in after_row.items() if k != "wait_kind"}, before_row)
        for key in ("fix_author", "fix_commit", "swap_state", "swap_count"):
            self.assertNotIn(key, after_row)

    def test_th_ok_blocks_display_name_alias_and_escalated_self_approval(self):
        team = {
            "lead": {"name": "Lead C", "aliases": ["lead-proj"], "id": "lead-id"},
            "subs": {
                "reviewer-b": {"name": "Reviewer B", "aliases": ["reviewer-b"], "id": "reviewer-id"},
                "author-a": {"name": "Author A", "aliases": ["author-a"], "id": "author-id"},
            },
        }
        (self.root / "setup" / "gate-team.json").write_text(json.dumps(team), encoding="utf-8")
        p = self.root / "swap_alias.md"
        p.write_text(TASK, encoding="utf-8")
        nid = self.board_row(
            p,
            status="已交回待验收",
            who="工作区1author-a",
            executor="author-a",
            dispatcher="lead-proj",
            paused=None,
            pause_why=None,
        )
        # Register review-fix with display name via board.py CLI.
        board_cli = HERE.parent / "gate" / "board.py"
        reg = subprocess.run(
            [sys.executable, "-I", str(board_cli), "review-fix", str(nid), "--by", "Reviewer B", "--commit", "abc1234"],
            env={**self.env, "CC_PROJECT": "reviewer-b"},
            text=True,
            capture_output=True,
            timeout=15,
        )
        self.assertEqual(reg.returncode, 0, reg.stderr)

        # Same member using project key must be rejected by th ok.
        self.env["CC_PROJECT"] = "reviewer-b"
        r_self = self.th("ok", str(nid), "verified diff")
        self.assertNotEqual(r_self.returncode, 0)
        self.assertIn("自审", r_self.stderr)
        self.assertEqual([c for c in self.bridge_calls() if c["argv"][:2] == ["report", "pass"]], [])

        # Author records drift -> escalated; fix_author still rejected by th ok, and unapproved fix-commit is rejected.
        self.env["CC_PROJECT"] = "author-a"
        r_drift = self.th("back", "--id", str(nid), "--file", "-", "--drift", stdin="requirement drift\n")
        self.assertEqual(r_drift.returncode, 0, r_drift.stderr)

        self.env["CC_PROJECT"] = "reviewer-b"
        r_esc_self = self.th("ok", str(nid), "try pass during escalation")
        self.assertNotEqual(r_esc_self.returncode, 0)
        self.assertIn("自审", r_esc_self.stderr)

        self.env["CC_PROJECT"] = "author-a"
        r_unapproved = self.th("back", "--id", str(nid), "--file", "-", "--fix-commit", "def5678", stdin="try resume\n")
        self.assertNotEqual(r_unapproved.returncode, 0)
        self.assertIn("escalated", r_unapproved.stderr)

    def test_th_back_independent_review_card_updates_target_and_rolls_back_both(self):
        p = self.root / "two_card.md"
        p.write_text(TASK, encoding="utf-8")
        target_id = self.board_row(
            p,
            status="已交回",
            who="工作区1author-a",
            executor="author-a",
            dispatcher="lead-proj",
            paused=None,
            pause_why=None,
        )
        review_id = self.board_row(
            p,
            status="在做",
            who="工作区2reviewer-b",
            executor="reviewer-b",
            dispatcher="lead-proj",
            task_kind="review",
            review_target=target_id,
            paused=None,
            pause_why=None,
        )

        self.env["CC_PROJECT"] = "reviewer-b"
        r_back = self.th(
            "back", "--id", str(review_id), "--file", "-",
            "--fix-commit", "def5678",
            "--fix-note", "fixed boundary check",
            stdin="Review fix applied.\n",
        )
        self.assertEqual(r_back.returncode, 0, r_back.stderr)

        target_row = self.goal_row(target_id)
        review_row = self.goal_row(review_id)
        self.assertEqual(target_row["original_author"], "author-a")
        self.assertEqual(target_row["fix_author"], "reviewer-b")
        self.assertEqual(target_row["fix_commit"], "def5678")
        self.assertEqual(target_row["swap_state"], "awaiting_author_verify")
        self.assertEqual(target_row["reviewer"], "author-a")
        self.assertEqual(review_row["original_author"], "author-a")
        self.assertEqual(review_row["fix_author"], "reviewer-b")
        self.assertEqual(review_row["swap_target"], target_id)

        # workspace check and exit remained bound to the review card.
        exits = [c for c in self.bridge_calls() if c["argv"][:2] == ["workspace", "exit"]]
        self.assertEqual(len(exits), 1)
        self.assertTrue(exits[0]["stdin"].startswith(f"#{review_id} "))

        # Fix author cannot approve either target card or review card.
        for card_id in (target_id, review_id):
            r_self = self.th("ok", str(card_id), "try self approve")
            self.assertNotEqual(r_self.returncode, 0, card_id)
            self.assertIn("自审", r_self.stderr)

        # Original author can approve target card.
        self.env["CC_PROJECT"] = "author-a"
        r_ok = self.th("ok", str(target_id), "incremental diff verified")
        self.assertEqual(r_ok.returncode, 0, r_ok.stderr)

        # Rollback restores BOTH target card and review card if workspace exit fails.
        target2 = self.board_row(
            p,
            status="已交回",
            who="工作区1author-a",
            executor="author-a",
            dispatcher="lead-proj",
            paused=None,
            pause_why=None,
        )
        review2 = self.board_row(
            p,
            status="在做",
            who="工作区2reviewer-b",
            executor="reviewer-b",
            dispatcher="lead-proj",
            task_kind="review",
            review_target=target2,
            paused=None,
            pause_why=None,
        )
        before_target = self.goal_row(target2)
        before_review = self.goal_row(review2)
        self.break_cmd("workspace-exit", "bridge failure")
        self.env["CC_PROJECT"] = "reviewer-b"
        r_fail = self.th(
            "back", "--id", str(review2), "--file", "-",
            "--fix-commit", "aaa9999",
            stdin="Review fix rollback test.\n",
        )
        self.assertNotEqual(r_fail.returncode, 0)
        self.assertEqual({k: v for k, v in self.goal_row(target2).items() if k != "wait_kind"}, before_target)
        self.assertEqual({k: v for k, v in self.goal_row(review2).items() if k != "wait_kind"}, before_review)

    def test_back_with_fix_commit_rolls_back_on_bridge_oserror_and_keeps_guard_after_recorded_exit(self):
        p = self.root / "swap_exit_edge.md"
        p.write_text(TASK, encoding="utf-8")

        # 1. Process-start OSError (bridge executable cannot be launched after workspace check) must roll back.
        t1 = self.board_row(p, executor="author-a", who="工作区1author-a", status="在做", paused=None, pause_why=None)
        r1 = self.board_row(
            p, executor="reviewer-b", who="工作区2reviewer-b", status="在做",
            task_kind="review", review_target=t1, paused=None, pause_why=None,
        )
        before_t1 = self.goal_row(t1)
        before_r1 = self.goal_row(r1)
        bridge_bin = self.root / "bin" / "cc-connect"
        orig_bridge = bridge_bin.read_text(encoding="utf-8")
        try:
            # Succeed on workspace check, then chmod 000 itself so workspace exit raises OSError (PermissionError).
            bridge_bin.write_text(
                f"#!/bin/sh\nif [ \"$1\" = \"workspace\" ] && [ \"$2\" = \"check\" ]; then chmod 000 \"{bridge_bin}\"; echo '{{\"allowed\":true}}'; exit 0; fi\nexit 0\n",
                encoding="utf-8",
            )
            bridge_bin.chmod(0o755)
            self.env["CC_PROJECT"] = "reviewer-b"
            fail_os = self.th("back", "--id", str(r1), "--file", "-", "--fix-commit", "bbb1111", stdin="oserror rollback\n")
            self.assertNotEqual(fail_os.returncode, 0)
            self.assertEqual({k: v for k, v in self.goal_row(t1).items() if k != "wait_kind"}, before_t1)
            self.assertEqual({k: v for k, v in self.goal_row(r1).items() if k != "wait_kind"}, before_r1)
        finally:
            bridge_bin.chmod(0o755)
            bridge_bin.write_text(orig_bridge, encoding="utf-8")

        # 2. Transport failure AFTER server already executed board.returned must keep the swap guard intact.
        t2 = self.board_row(p, executor="author-a", who="工作区1author-a", status="在做", paused=None, pause_why=None)
        r2 = self.board_row(
            p, executor="reviewer-b", who="工作区2reviewer-b", status="在做",
            task_kind="review", review_target=t2, paused=None, pause_why=None,
        )
        board_cli = HERE.parent / "gate" / "board.py"
        try:
            bridge_bin.write_text(
                f"#!/bin/sh\n"
                f"if [ \"$1\" = \"workspace\" ] && [ \"$2\" = \"check\" ]; then echo '{{\"allowed\":true}}'; exit 0; fi\n"
                f"if [ \"$1\" = \"workspace\" ] && [ \"$2\" = \"exit\" ]; then\n"
                f"  \"{sys.executable}\" -I \"{board_cli}\" returned {r2} lead-proj || exit 99\n"
                f"  echo 'connection reset after server persisted handback' >&2\n"
                f"  exit 1\n"
                f"fi\n"
                f"exit 0\n",
                encoding="utf-8",
            )
            bridge_bin.chmod(0o755)
            self.env["CC_PROJECT"] = "reviewer-b"
            fail_tr = self.th("back", "--id", str(r2), "--file", "-", "--fix-commit", "ccc2222", stdin="transport loss\n")
            self.assertNotEqual(fail_tr.returncode, 0)
            for cid in (t2, r2):
                row = self.goal_row(cid)
                self.assertEqual(row.get("fix_author"), "reviewer-b", cid)
                self.assertEqual(row.get("fix_commit"), "ccc2222", cid)
                self.assertEqual(row.get("swap_state"), "awaiting_author_verify", cid)
        finally:
            bridge_bin.chmod(0o755)
            bridge_bin.write_text(orig_bridge, encoding="utf-8")

    def test_again_then_back_registers_second_swap_on_both_cards(self):
        p = self.root / "swap_again.md"
        p.write_text(TASK, encoding="utf-8")
        common = dict(dispatcher="lead-proj", paused=None, pause_why=None)
        target = self.board_row(p, status="已交回", who="工作区1author-a", executor="author-a",
                                returned_at="2026-12-20T10:00:00+00:00", **common)
        review = self.board_row(p, status="在做", who="工作区2reviewer-b", executor="reviewer-b",
                                task_kind="review", review_target=target, **common)
        self.env["CC_PROJECT"] = "reviewer-b"
        r1 = self.th("back", "--id", str(review), "--file", "-", "--fix-commit", "111aaaa", stdin="fixed\n")
        self.assertEqual(r1.returncode, 0, r1.stderr)

        self.env["CC_PROJECT"] = "author-a"
        cont = self.th("again", str(target), "one edge case is still missing")
        self.assertEqual(cont.returncode, 0, cont.stderr)
        self.assertEqual(self.goal_row(target)["swap_count"], 1)
        self.env["CC_PROJECT"] = "reviewer-b"
        cont = self.th("again", str(review), "verify the next increment")
        self.assertEqual(cont.returncode, 0, cont.stderr)
        self.assertEqual((self.goal_row(review)["swap_count"], self.goal_row(review)["fix_author"]), (1, "reviewer-b"))
        self.env["CC_PROJECT"] = "author-a"

        r2 = self.th("back", "--id", str(target), "--file", "-", "--fix-commit", "222bbbb", stdin="appended\n")
        self.assertEqual(r2.returncode, 0, r2.stderr)
        self.assertIn("第 2 次互换", r2.stdout)
        self.assertIn("待 reviewer-b 核验", r2.stdout)
        for card in (target, review):
            row = self.goal_row(card)
            self.assertEqual((row["original_author"], row["fix_author"], row["fix_commit"], row["swap_count"], row["reviewer"]),
                             ("author-a", "author-a", "222bbbb", 2, "reviewer-b"), card)
            blocked = self.th("ok", str(card), "looks good")
            self.assertNotEqual(blocked.returncode, 0, card)
            self.assertIn("自审", blocked.stderr)

    def test_linked_review_card_guard_consistent_across_th_ok_and_board_close(self):
        board_cli = HERE.parent / "gate" / "board.py"

        def run_board(project, *args):
            return subprocess.run(
                [sys.executable, "-I", str(board_cli), *args],
                env={**self.env, "CC_PROJECT": project},
                text=True,
                capture_output=True,
                timeout=15,
            )

        p_impl = self.root / "impl_guard.md"
        p_impl.write_text(TASK, encoding="utf-8")
        p_rev = self.root / "rev_guard.md"
        p_rev.write_text(TASK, encoding="utf-8")

        # Scenario (a): review-fix on target card 1; review card 2 has no mirror fields.
        for close_args in (["accepted"], ["done", "0"]):
            t = self.board_row(
                p_impl,
                executor="author-a",
                who="工作区1author-a",
                status="已交回",
                paused=None,
                pause_why=None,
            )
            v = self.board_row(
                p_rev,
                executor="reviewer-b",
                who="工作区2reviewer-b",
                status="已交回",
                task_kind="review",
                review_target=t,
                paused=None,
                pause_why=None,
            )
            r_reg = run_board("reviewer-b", "review-fix", str(t), "--by", "reviewer-b", "--commit", "111aaaa")
            self.assertEqual(r_reg.returncode, 0, r_reg.stderr)

            self.env["CC_PROJECT"] = "reviewer-b"
            r_th_self = self.th("ok", str(v), "increment verified")
            self.assertNotEqual(r_th_self.returncode, 0)
            self.assertIn("自审", r_th_self.stderr)

            r_bd_self = run_board("reviewer-b", close_args[0], str(v), *close_args[1:])
            self.assertNotEqual(r_bd_self.returncode, 0, close_args)
            self.assertIn("自审", r_bd_self.stderr)

            self.env["CC_PROJECT"] = "author-a"
            r_th_ok = self.th("ok", str(v), "increment verified")
            self.assertEqual(r_th_ok.returncode, 0, r_th_ok.stderr)
            r_bd_ok = run_board("author-a", close_args[0], str(v), *close_args[1:])
            self.assertEqual(r_bd_ok.returncode, 0, r_bd_ok.stderr)

        # Scenario (b): round 1 on review card -> round 2 on target card (plus explicit stale mirror).
        for close_args in (["accepted"], ["done", "0"]):
            t = self.board_row(
                p_impl,
                executor="author-a",
                who="工作区1author-a",
                status="已交回",
                paused=None,
                pause_why=None,
            )
            v = self.board_row(
                p_rev,
                executor="reviewer-b",
                who="工作区2reviewer-b",
                status="已交回",
                task_kind="review",
                review_target=t,
                paused=None,
                pause_why=None,
            )
            self.assertEqual(run_board("reviewer-b", "review-fix", str(v), "--by", "reviewer-b", "--commit", "111aaaa").returncode, 0)
            self.assertEqual(run_board("author-a", "review-fix", str(t), "--by", "author-a", "--commit", "222bbbb").returncode, 0)

            # Force a stale mirror on review card v to prove read-time authority beats stale mirrors everywhere.
            rows = self.board()
            for row in rows:
                if row["id"] == v:
                    row["fix_author"] = "reviewer-b"
                    row["fix_commit"] = "111aaaa"
                    row["swap_count"] = 1
                    row["reviewer"] = "author-a"
            (self.root / "board" / "board.jsonl").write_text(
                "\n".join(json.dumps(r, ensure_ascii=False) for r in rows) + "\n",
                encoding="utf-8",
            )

            self.env["CC_PROJECT"] = "author-a"
            r_th_self = self.th("ok", str(v), "verified")
            self.assertNotEqual(r_th_self.returncode, 0)
            self.assertIn("自审", r_th_self.stderr)

            r_bd_self = run_board("author-a", close_args[0], str(v), *close_args[1:])
            self.assertNotEqual(r_bd_self.returncode, 0, close_args)
            self.assertIn("自审", r_bd_self.stderr)

            # Non-fix-author (reviewer-b) must NOT be falsely blocked by stale mirror on card v.
            self.env["CC_PROJECT"] = "reviewer-b"
            r_th_ok = self.th("ok", str(v), "verified round 2")
            self.assertEqual(r_th_ok.returncode, 0, r_th_ok.stderr)
            r_bd_ok = run_board("reviewer-b", close_args[0], str(v), *close_args[1:])
            self.assertEqual(r_bd_ok.returncode, 0, r_bd_ok.stderr)

    def test_linked_review_card_54_case_authority_matrix(self):
        """Verify all 9 linked-card scenarios x 3 close entry paths x 2 roles (54 cases)."""
        board_cli = HERE.parent / "gate" / "board.py"
        # Wire fake bridge 'report pass' to board.py accepted so th ok exercises full persistence end-to-end.
        fake = Path(self.env["CC_BIN"])
        content = fake.read_text(encoding="utf-8")
        handler = (
            "elif a[:2]==['report','pass']:\n"
            " import subprocess\n"
            " nid=a[a.index('--id')+1]\n"
            f" sys.exit(subprocess.run([sys.executable,'-I',{str(board_cli)!r},'accepted',nid],env=os.environ).returncode)\n"
        )
        fake.write_text(content.replace("else: print('ok')\n", handler + "else: print('ok')\n"), encoding="utf-8")

        team = {
            "lead": {"name": "Lead C", "aliases": ["lead-proj"], "id": "lead-id"},
            "subs": {
                "reviewer-b": {"name": "Reviewer B", "aliases": ["rev-b"], "id": "reviewer-id"},
                "author-a": {"name": "Author A", "aliases": ["auth-a"], "id": "author-id"},
            },
        }
        (self.root / "setup" / "gate-team.json").write_text(json.dumps(team), encoding="utf-8")
        scope = self.root / "matrix_scope.md"
        scope.write_text(TASK, encoding="utf-8")

        def run_board(project, *args):
            return subprocess.run(
                [sys.executable, "-I", str(board_cli), *map(str, args)],
                env={**self.env, "CC_PROJECT": project},
                text=True,
                capture_output=True,
                timeout=15,
            )

        def read_rows(name="board.jsonl"):
            p = self.root / "board" / name
            if not p.exists():
                return []
            return [json.loads(line) for line in p.read_text(encoding="utf-8").splitlines() if line.strip()]

        def write_rows(rows, name="board.jsonl"):
            (self.root / "board" / name).write_text(
                "".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows),
                encoding="utf-8",
            )

        scenarios = (
            "active-empty",
            "archive-empty",
            "active-stale",
            "archive-stale",
            "archive-new-local",
            "multihop-empty",
            "multihop-stale-leaf",
            "multihop-archive-middle",
            "multihop-five-links",
        )
        checked = 0
        for scenario in scenarios:
            for action in ("th-ok", "accepted", "done"):
                for role in ("self", "other"):
                    with self.subTest(scenario=scenario, action=action, role=role):
                        write_rows([], "board.jsonl")
                        write_rows([], "board-done.jsonl")
                        t = self.board_row(
                            scope,
                            executor="author-a",
                            who="工作区1author-a",
                            status="已交回",
                            paused=None,
                            pause_why=None,
                        )
                        v = self.board_row(
                            scope,
                            executor="reviewer-b",
                            who="工作区2reviewer-b",
                            status="已交回",
                            task_kind="review",
                            review_target=t,
                            paused=None,
                            pause_why=None,
                        )
                        if scenario == "active-empty":
                            self.assertEqual(run_board("reviewer-b", "review-fix", t, "--by", "reviewer-b", "--commit", "111aaaa").returncode, 0)
                            fix, other = "reviewer-b", "author-a"
                        elif scenario == "archive-empty":
                            self.assertEqual(run_board("reviewer-b", "review-fix", t, "--by", "reviewer-b", "--commit", "111aaaa").returncode, 0)
                            self.assertEqual(run_board("author-a", "accepted", t).returncode, 0)
                            fix, other = "reviewer-b", "author-a"
                        elif scenario in ("active-stale", "archive-stale", "archive-new-local"):
                            first = t if scenario == "archive-new-local" else v
                            self.assertEqual(run_board("reviewer-b", "review-fix", first, "--by", "reviewer-b", "--commit", "111aaaa").returncode, 0)
                            self.assertEqual(run_board("author-a", "review-fix", t, "--by", "author-a", "--commit", "222bbbb").returncode, 0)
                            if scenario != "archive-new-local":
                                cur = read_rows()
                                r = next(x for x in cur if x["id"] == v)
                                r.update(fix_author="reviewer-b", fix_commit="111aaaa", swap_count=1, reviewer="author-a")
                                write_rows(cur)
                            if scenario.startswith("archive-"):
                                self.assertEqual(run_board("reviewer-b", "accepted", t).returncode, 0)
                            if scenario == "archive-new-local":
                                self.assertEqual(run_board("reviewer-b", "review-fix", v, "--by", "reviewer-b", "--commit", "333cccc").returncode, 0)
                                fix, other = "reviewer-b", "author-a"
                            else:
                                fix, other = "author-a", "reviewer-b"
                        else:
                            self.assertEqual(run_board("reviewer-b", "review-fix", t, "--by", "reviewer-b", "--commit", "111aaaa").returncode, 0)
                            fix, other = "reviewer-b", "author-a"
                            cur = read_rows()
                            leaf = next(x for x in cur if x["id"] == v)
                            hops = 4 if scenario == "multihop-five-links" else 1
                            prev = t
                            first_mid = max(x["id"] for x in cur) + 10
                            for idx in range(hops):
                                mid = first_mid + idx
                                cur.append({
                                    "id": mid,
                                    "what": "intermediate review",
                                    "executor": "reviewer-b",
                                    "who": "工作区2reviewer-b",
                                    "dispatcher": "lead-proj",
                                    "chat": "test:100",
                                    "status": "已交回",
                                    "task_kind": "review",
                                    "review_target": prev,
                                })
                                prev = mid
                            leaf["review_target"] = prev
                            if scenario == "multihop-stale-leaf":
                                leaf.update(
                                    fix_author="author-a",
                                    fix_commit="000dddd",
                                    swap_count=1,
                                    swap_state="awaiting_author_verify",
                                    reviewer="reviewer-b",
                                )
                            write_rows(cur)
                            if scenario == "multihop-archive-middle":
                                self.assertEqual(run_board("author-a", "accepted", first_mid).returncode, 0)

                        who = fix if role == "self" else other
                        before_active = read_rows("board.jsonl")
                        before_done = read_rows("board-done.jsonl")
                        if action == "th-ok":
                            self.env["CC_PROJECT"] = who
                            res = self.th("ok", str(v), "verified increment")
                        elif action == "accepted":
                            res = run_board(who, "accepted", v)
                        else:
                            res = run_board(who, "done", v, "0")

                        after_active = read_rows("board.jsonl")
                        after_done = read_rows("board-done.jsonl")
                        closed = (not any(x["id"] == v for x in after_active)) and any(x["id"] == v for x in after_done)
                        if role == "self":
                            self.assertNotEqual(res.returncode, 0, f"{scenario}/{action}/{role} should reject {who}: {res.stdout} {res.stderr}")
                            self.assertEqual(before_active, after_active)
                            self.assertEqual(before_done, after_done)
                        else:
                            self.assertEqual(res.returncode, 0, f"{scenario}/{action}/{role} should allow {who}: {res.stderr}")
                            self.assertTrue(closed, f"{scenario}/{action}/{role} should archive card {v}")
                        checked += 1
        self.assertEqual(checked, 54)

    def test_th_back_fix_commit_runs_returned_cleanup_and_preserves_verifier(self):
        board_cli = HERE.parent / "gate" / "board.py"
        # Wire fake bridge workspace exit to invoke board returned <id> <reviewer>, matching core/team_workspace_one.go.
        fake = Path(self.env["CC_BIN"])
        content = fake.read_text(encoding="utf-8")
        handler = (
            "elif a[:2]==['workspace','exit']:\n"
            " import subprocess\n"
            " body=open(" + repr(str(self.calls)) + ").read().splitlines()[-1]\n"
            " txt=json.loads(body)['stdin']\n"
            " tid=txt.split()[0].lstrip('#')\n"
            f" sys.exit(subprocess.run([sys.executable,'-I',{str(board_cli)!r},'returned',tid,'lead-proj'],env=os.environ).returncode)\n"
        )
        fake.write_text(content.replace("else: print('ok')\n", handler + "else: print('ok')\n"), encoding="utf-8")

        p = self.root / "fix_cleanup.md"
        p.write_text(TASK, encoding="utf-8")
        nid = self.board_row(
            p,
            status="在做",
            who="工作区1author-a",
            executor="author-a",
            dispatcher="lead-proj",
            ws="test:900",
            sk="test:900",
            bound="2026-12-20T09:00:00+00:00",
            guard="guard-timer-1",
            paused=None,
            pause_why=None,
        )
        self.env["CC_PROJECT"] = "reviewer-b"
        r = self.th("back", "--id", str(nid), "--file", "-", "--fix-commit", "abc1234", stdin="fixed bug\n")
        self.assertEqual(r.returncode, 0, r.stderr)

        row = self.goal_row(nid)
        self.assertNotIn("ws", row)
        self.assertEqual(row.get("ws_was"), "test:900")
        self.assertNotIn("guard", row)
        self.assertTrue(row.get("returned_at"))
        self.assertEqual(row.get("reviewer"), "author-a")
        self.assertEqual(row.get("fix_author"), "reviewer-b")
        self.assertEqual(row.get("fix_commit"), "abc1234")
        self.assertEqual(row.get("swap_state"), "awaiting_author_verify")
        events_path = self.root / "board" / "board-events.jsonl"
        events = [json.loads(line) for line in events_path.read_text(encoding="utf-8").splitlines() if line.strip()]
        self.assertTrue(any(e.get("id") == str(nid) and e.get("kind") == "returned" for e in events))

    def test_th_back_exit_failure_rolls_back_reverse_mirror_atomically(self):
        p = self.root / "reverse_mirror.md"
        p.write_text(TASK, encoding="utf-8")
        target = self.board_row(
            p,
            status="待核增量(111aaaa)",
            who="工作区1author-a",
            executor="author-a",
            dispatcher="lead-proj",
            original_author="author-a",
            fix_author="reviewer-b",
            fix_commit="111aaaa",
            fix_commits=["111aaaa"],
            swap_count=1,
            swap_limit=2,
            swap_state="awaiting_author_verify",
            reviewer="author-a",
            paused=None,
            pause_why=None,
        )
        mirror = self.board_row(
            p,
            status="待核增量(111aaaa)",
            who="工作区2reviewer-b",
            executor="reviewer-b",
            dispatcher="lead-proj",
            task_kind="review",
            review_target=target,
            swap_target=target,
            original_author="author-a",
            fix_author="reviewer-b",
            fix_commit="111aaaa",
            fix_commits=["111aaaa"],
            swap_count=1,
            swap_limit=2,
            swap_state="awaiting_author_verify",
            reviewer="author-a",
            paused=None,
            pause_why=None,
        )
        before_target = self.goal_row(target)
        before_mirror = self.goal_row(mirror)

        self.break_cmd("workspace-exit", "exit failed")
        self.env["CC_PROJECT"] = "author-a"
        r = self.th("back", "--id", str(target), "--file", "-", "--fix-commit", "222bbbb", stdin="round 2 fix\n")
        self.assertNotEqual(r.returncode, 0)
        self.assertEqual({k: v for k, v in self.goal_row(target).items() if k != "wait_kind"}, before_target)
        self.assertEqual({k: v for k, v in self.goal_row(mirror).items() if k != "wait_kind"}, before_mirror)

    def test_th_back_rejects_isolated_linked_target_before_write_or_exit(self):
        (self.root / "setup" / "config.toml").write_text("[channel_isolation]\nenabled = true\n", encoding="utf-8")
        (self.root / "data" / "channel_isolation.json").write_text(
            json.dumps({"enabled": True, "channels": {"test:secret": {"deny_bots": ["reviewer-b"]}}}),
            encoding="utf-8",
        )
        p = self.root / "iso_back.md"
        p.write_text(TASK, encoding="utf-8")
        target = self.board_row(
            p,
            status="已交回",
            who="工作区1author-a",
            executor="author-a",
            dispatcher="lead-proj",
            chat="test:secret",
            paused=None,
            pause_why=None,
        )
        review = self.board_row(
            p,
            status="在做",
            who="工作区2reviewer-b",
            executor="reviewer-b",
            dispatcher="lead-proj",
            task_kind="review",
            review_target=target,
            chat="test:100",
            paused=None,
            pause_why=None,
        )
        before_rows = self.board()
        before_calls = len(self.bridge_calls())
        self.env["CC_PROJECT"] = "reviewer-b"
        r = self.th("back", "--id", str(review), "--file", "-", "--fix-commit", "111aaaa", stdin="fix\n")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("无权", r.stderr)
        self.assertEqual(self.board(), before_rows)
        self.assertFalse(any(c["argv"][:2] == ["workspace", "exit"] for c in self.bridge_calls()[before_calls:]))

    def test_th_ok_blocks_escalated_for_non_fixer_including_initial_drift(self):
        p = self.root / "esc_ok.md"
        p.write_text(TASK, encoding="utf-8")
        nid = self.board_row(
            p,
            status="已交回",
            who="工作区1author-a",
            executor="author-a",
            dispatcher="lead-proj",
            paused=None,
            pause_why=None,
        )
        self.env["CC_PROJECT"] = "reviewer-b"
        self.assertEqual(self.th("back", "--id", str(nid), "--file", "-", "--drift", stdin="scope conflict\n").returncode, 0)
        before_calls = len(self.bridge_calls())
        for actor in ("author-a", "lead-proj"):
            self.env["CC_PROJECT"] = actor
            r = self.th("ok", str(nid), "looks good")
            self.assertNotEqual(r.returncode, 0, actor)
            self.assertIn("escalated", r.stderr)
        self.assertEqual([c for c in self.bridge_calls()[before_calls:] if c["argv"][:2] == ["report", "pass"]], [])


class DispatchUrgencyTest(unittest.TestCase):
    """_dispatch：批准后的纯催办仍认批准；没批准、纯提问都不放宽（#3147）。"""

    PLAN = ('[replying to 龙娘: 应该改成：\n'
            '- 每 10 分钟主动汇总整体进度。\n'
            '- 外部等待自动接续。]')
    TASK = '实现整体进度每10分钟主动汇总和外部等待自动接续'
    PUSH = '什么傻逼玩意，快速做啊，我10分钟内要看到做完'

    @classmethod
    def setUpClass(cls):
        cls._saved = {key: os.environ.get(key) for key in
                      ('BOTHOUSE_DATA_DIR', 'GATE_SETUP_DIR', 'CC_DATA_DIR', 'BOARD_DIR', 'CC_PROJECT')}
        root = tempfile.mkdtemp(prefix='dispatch-urgency-')
        for key in ('BOTHOUSE_DATA_DIR', 'GATE_SETUP_DIR', 'CC_DATA_DIR'):
            os.environ[key] = root
        os.environ['BOARD_DIR'] = os.path.join(root, 'team')
        os.environ['CC_PROJECT'] = 'longniang'
        sys.path.insert(0, str(HERE))
        import _dispatch
        cls.dispatcher = _dispatch

    @classmethod
    def tearDownClass(cls):
        for key, value in cls._saved.items():
            if value is None:
                os.environ.pop(key, None)
            else:
                os.environ[key] = value

    @staticmethod
    def grams(value):
        value = ''.join(ch for ch in value if ch.isalnum())
        return {value[i:i + 2] for i in range(len(value) - 1)} if value else set()

    @staticmethod
    def task_text(*lines):
        return ('## 用户原话\n' + '\n'.join(lines)
                + '\n\n## 验收标准\n1. 做完\n\n## 停止条件\n交回\n')

    def test_urgency_after_quick_approval_keeps_the_approved_plan(self):
        words = '可以，快速去做'
        self.assertTrue(self.dispatcher.is_approval(words))
        turns = [(words, self.PLAN, 'longniang', ''), (self.PUSH, '', 'longniang', '')]
        mode, source = self.dispatcher.check(
            self.task_text(words, self.PUSH), self.TASK, turns, self.grams)
        self.assertEqual(mode, 'execute')
        self.assertIn('每 10 分钟主动汇总整体进度', source)

    def test_urgency_without_an_approval_is_not_execution(self):
        turns = [(self.PUSH, '', 'longniang', '')]
        self.assertEqual(self.dispatcher.request_index(turns), 0)
        with self.assertRaises(ValueError):
            self.dispatcher.check(self.task_text(self.PUSH), self.TASK, turns, self.grams)

    def test_system_injected_messages_are_not_human_turns(self):
        data = Path(os.environ['CC_DATA_DIR'])
        now = datetime.datetime.now().astimezone()

        def event(text, user):
            return dict(source='bridge', type='message', project='longniang', session_key='discord:1',
                        time=now.isoformat(), text=text,
                        data={'human': True, 'trigger': 'user', 'user': user})

        events = [event('可以，快速去做', 'bob_dev')]
        events += [event(f'（{user} 注入）重启前在做：上一轮', user)
                   for user in ('timer', 'cron', 'system', 'bridge')]
        (data / 'events.jsonl').write_text(
            ''.join(json.dumps(item, ensure_ascii=False) + '\n' for item in events), encoding='utf-8')
        turns = self.dispatcher.human_turns('discord:1', now - datetime.timedelta(minutes=5))
        self.assertEqual([turn[0] for turn in turns], ['可以，快速去做'])

    def test_approval_survives_several_followup_questions(self):
        words = '可以，快速去做'
        turns = [(words, self.PLAN, 'longniang', ''),
                 ('做好没，在做没', '', 'longniang', ''),
                 ('什么情况', '', 'longniang', ''),
                 ('为什么，怎么避免，继续干', '', 'longniang', '')]
        mode, source = self.dispatcher.check(
            self.task_text(words, '做好没，在做没'), self.TASK, turns, self.grams)
        self.assertEqual(mode, 'execute')
        self.assertIn('每 10 分钟主动汇总整体进度', source)

    def test_an_unrelated_old_approval_is_not_borrowed(self):
        other = '[replying to 龙娘: 应该改成：把首页按钮改成大红色，字号加两号。]'
        turns = [('可以', other, 'longniang', ''),
                 ('为什么，怎么避免，继续干', '', 'longniang', '')]
        with self.assertRaises(ValueError):
            self.dispatcher.check(
                self.task_text('可以', '为什么，怎么避免，继续干'), self.TASK, turns, self.grams)

    def test_pure_questions_stay_read_only(self):
        for words in ('你改了吗', '为什么还要我说'):
            with self.subTest(words=words):
                self.assertFalse(self.dispatcher.is_approval(words))
                self.assertNotEqual(self.dispatcher.scope(words), 'execute')
        self.assertEqual(self.dispatcher.scope('为什么还要我说'), 'read')
        self.assertEqual(self.dispatcher.scope('你为什么还没改好'), 'read')
        self.assertEqual(self.dispatcher.request_index([('你为什么还没改好', '', 'longniang', '')]), 0)


if __name__ == "__main__":
    unittest.main()
