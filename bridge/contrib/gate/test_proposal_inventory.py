import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path[:0] = [str(HERE), str(HERE.parent / "lead")]
import ctxsvc
import _existing


class ProposalInventory(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        notes = self.root / "old.md"
        notes.write_text("## 验收标准\n定制推荐按兴趣选帖，保留采纳反馈。", encoding="utf-8")
        self.records = [
            dict(id=100, what="开场推送", where=str(notes), done_at="12-01", status="已完成"),
            dict(id=101, what="定制推荐按兴趣选帖，改进分发", status="在做"),
            dict(id=102, what="定制推荐按兴趣选帖", paused=True),
            dict(id=103, what="定制推荐按兴趣选帖", probe=True),
            dict(id=104, what="外部系统对比，方案差别与新功能派工"),
            dict(id=105, what="推荐旅游路线"),
            dict(id=106, what="生成式推荐科普片投放", done_at="12-02"),
        ]
        for target, attrs in [(ctxsvc, dict(EXISTING=_existing, WIKI=self.root, EXP=self.root, board=None,
                                            FORUM=None, RERANK_URL="", _idx={}, _idx_at={})),
                              (_existing, dict(_board_records=lambda: self.records, SKILL_DIRS=[], about_caps=lambda *args, **kw: []))]:
            patches = patch.multiple(target, **attrs)
            patches.start()
            self.addCleanup(patches.stop)

    def test_comparison_only_uses_runtime_and_public_progress_fields(self):
        request = dict(comparison_only="1", key="chat:42", trigger="user", text="按偏好给读者选文章")
        self.records[:] = [
            dict(id=32, what="偏好选文章调研", status="已完成", done_at="12-01"),
            dict(id=33, what="偏好选文章核查", status="在做 /private/notes", where="/private/brief"),
            dict(id=34, what="偏好选文章", paused=True),
        ]
        with patch.object(ctxsvc, "role_wiki", return_value=None), patch.object(ctxsvc, "datadir") as directory:
            directory.is_chat_denied.return_value = False
            self.assertEqual(ctxsvc.context(request), {})
            (self.root / "bin").mkdir()
            (self.root / "bin/search.py").touch()
            with patch.object(_existing, "_goal_of", side_effect=AssertionError("private notes read")):
                result = ctxsvc.context(request)
            self.assertEqual(set(result), {"memory_comparison"})
            facts = result["memory_comparison"]
            self.assertEqual(facts["source"], "memory_runtime_v1")
            self.assertCountEqual(facts["progress"], ["#32 调研/核查已结束", "#33 调研/核查在办"])
            self.assertNotIn("private", str(facts))
            directory.is_chat_denied.return_value = True
            self.assertNotIn("memory_comparison", ctxsvc.context(request))

    def test_comparison_and_delegation(self):
        for question in ("外部系统的定制推荐跟我们有何不同？", "对比一下按兴趣选帖的效果", "安排开发按兴趣选帖",
                         "按兴趣选帖的定制推荐，召回比起我们现有的怎么样？https://example.org/post"):
            with self.subTest(question=question):
                block, = ctxsvc.proposal_items(question)
                self.assertIn("#100", block["desc"])
                self.assertIn("#101", block["desc"])
                self.assertIn("在做", block["desc"])
                for item in (102, 103, 104, 105, 106):
                    self.assertNotIn(f"#{item}", block["desc"])

    def test_existing_capability_details_survive_catalog_folding(self):
        caps = [{"desc": "说明\n- 画像按人选择\n- 会话开场推送\n- 引用反馈"}]
        block, = ctxsvc.proposal_items("定制推荐跟我们有何不同？", caps=caps)
        for detail in ("画像按人选择", "会话开场推送", "引用反馈"):
            self.assertIn(detail, ctxsvc.as_doc(block)["desc"])

    def test_external_claim_stays_separate_from_runtime_and_work(self):
        self.records[:] = [
            dict(id=221, what="多轨音画对齐调研", short="多轨音画对齐", status="已完成", done_at="12-01"),
            dict(id=222, what="多轨音画对齐核查", status="在做"),
        ]
        caps = [{"desc": "- 编辑器仅支持手动校准。操作提示：查询命令"}]
        block, = ctxsvc.proposal_items("对方按时间码做多轨音画对齐，跟我们比还差啥？安排开发多轨音画对齐", caps=caps)
        external, local, *tasks = [row["text"] for row in block["rows"]]
        self.assertIn("外部·用户描述", external)
        self.assertIn("按时间码", external)
        self.assertNotIn("手动校准", external)
        self.assertNotIn("安排开发", external)
        self.assertIn("未知", external)
        self.assertIn("本方·当前环境", local)
        self.assertIn("手动校准", local)
        self.assertNotIn("按时间码", local)
        self.assertNotIn("查询命令", local)
        self.assertTrue(any("调研/核查已结束" in row and "#221" in row for row in tasks))
        self.assertTrue(any("调研/核查在办" in row and "#222" in row for row in tasks))
        self.assertTrue(all("实现和启用未核实" in row for row in tasks))
        self.assertIn("在办接原单", block["head"])
        self.assertIn("只派确认缺的部分", block["head"])

    def test_question_does_not_supply_external_evidence(self):
        self.records.clear()
        for question in ("对比一下录音降噪", "对方是否支持录音降噪，和我们比差在哪？"):
            with self.subTest(question=question):
                block, = ctxsvc.proposal_items(question, caps=[{"desc": "- 录音降噪已启用"}])
                external, local = block["rows"]
                self.assertIn("外部情况未知", external["text"])
                self.assertNotIn("录音降噪", external["text"])
                self.assertIn("录音降噪已启用", local["text"])

    def test_empty_catalog_keeps_independent_runtime_evidence(self):
        search = self.root / "bin" / "search.py"
        search.parent.mkdir()
        search.touch()
        self.records.clear()
        for enabled, expected in ((True, "已配置每天"), (False, "夜间结算启用未核实")):
            with self.subTest(enabled=enabled), patch.multiple(ctxsvc, MEMVOTE=search, FORUM_NIGHT=enabled):
                caps = ctxsvc.memory_caps([self.root], None)
                block, = ctxsvc.proposal_items("别人家按兴趣给人挑帖子，和咱们比还差啥？", caps=caps)
                details = ctxsvc.as_doc(block)["desc"]
                self.assertNotIn("系统目录和同类事项未匹配", details)
                self.assertIn("不能据此认定新内容发布时会实时分发", details)
                self.assertNotIn("只派确认缺的部分", details)
                self.assertIn("自报只记引用，不算赞", details)
                self.assertNotIn("操作提示：", details)
                self.assertNotIn("查询命令", details)
                self.assertIn(expected, details)
                self.assertNotIn("能力未核实", details)
                if not enabled:
                    self.assertNotIn("已配置每天", details)

    def test_comparison_prioritizes_live_evidence_without_losing_tasks(self):
        caps = [{"desc": "- 当前运行情况"}]
        block, = ctxsvc.proposal_items("对比一下按兴趣选帖的效果", caps=caps)
        self.assertLess(block["desc"].index("当前运行情况"), block["desc"].index("#101"))
        self.records.clear()
        block, = ctxsvc.proposal_items("工具有什么差别？")
        self.assertIn("未匹配", block["desc"])
        block, = ctxsvc.proposal_items("对比后安排开发按兴趣选帖", caps=caps)
        self.assertIn("只派确认缺的部分", block["desc"])

    def test_comparison_facts_keep_their_own_subject_and_scope(self):
        self.records.clear()
        search = self.root / "bin" / "search.py"
        search.parent.mkdir()
        search.touch()
        profiles = self.root / "profiles"
        profiles.mkdir()
        (profiles / "profile-test.md").touch()
        with patch.multiple(ctxsvc, PROFILE=profiles.name, MEMVOTE=search, FORUM=object(), FORUM_NIGHT=False,
                            PUSH_EVERY_TURN=False):
            caps = ctxsvc.memory_caps([self.root], None)
            block, = ctxsvc.proposal_items("对方按车次分配座位，跟我们比有什么区别？", caps=caps)
        facts = [row["text"] for row in ctxsvc.as_doc(block)["rows"]]
        for number, fact in enumerate(facts, 1):
            self.assertTrue(fact.startswith(f"- [{number}] 【"), fact)
        external, delivery, profile, feedback, ranking = facts
        self.assertIn("按车次分配座位", external)
        self.assertIn("未知", external)
        self.assertNotIn("助手", external)
        self.assertIn("会话开场或用户换话题时", delivery)
        self.assertIn("按当前话题给助手", delivery)
        self.assertIn("夜里从本人原话重写", profile)
        self.assertIn("按发言人选其已有画像给助手", profile)
        self.assertIn("同一会话同一版只推一次", profile)
        self.assertIn("用户下一句是否纠正，给被引用的记忆计分", feedback)
        self.assertIn("夜间结算启用未核实", feedback)
        self.assertNotIn("助手", feedback)
        self.assertIn("记忆得分影响后续排序", ranking)
        self.assertNotIn("未启用", block["desc"])

    def test_comparison_uses_current_trigger_and_limits_missing_module_to_process(self):
        self.records.clear()
        search = self.root / "bin" / "search.py"
        search.parent.mkdir()
        search.touch()
        with patch.multiple(ctxsvc, PROFILE="", MEMVOTE=search, FORUM=None, PUSH_EVERY_TURN=True):
            caps = ctxsvc.memory_caps([self.root], None)
            block, = ctxsvc.proposal_items("对比两种排班方式", caps=caps)
        self.assertIn("每轮", block["desc"])
        self.assertNotIn("换话题", block["desc"])
        self.assertNotIn("画像", block["desc"])
        self.assertIn("当前进程未加载排序模块", block["desc"])
        self.assertNotIn("Reddit best", block["desc"])

    def test_previously_rejected_direction(self):
        folder = self.root / "feed"
        folder.mkdir()
        (folder / "README.md").write_text("feed", encoding="utf-8")
        (folder / "choice.md").write_text("# 内容分发\n## 决策与踩坑\n- 定制推荐按兴趣选帖，用户否决全员广播。\n", encoding="utf-8")
        block, = ctxsvc.decision_items("定制推荐按兴趣选帖和我们有什么区别？")
        self.assertIn("否决全员广播", block["desc"])
        self.assertIn("choice.md", block["desc"])

    def test_skips_small_talk_and_keeps_access_filter(self):
        with patch.object(_existing, "_board_records", side_effect=AssertionError("read board")):
            self.assertFalse(_existing.proposal_listing("今天吃什么"))
        with patch.object(_existing, "_allow_record", side_effect=lambda rec, *args, **kw: rec["id"] != 100):
            block, = ctxsvc.proposal_items("定制推荐按兴趣选帖有什么区别")
            self.assertNotIn("#100", block["desc"])
            self.assertIn("#101", block["desc"])

    def test_other_topic_and_workspace(self):
        notes = self.root / "new.md"
        notes.write_text("## 用户原话\n把多轨音画对齐做完", encoding="utf-8")
        self.records.extend([dict(id=200, what="多轨音画对齐", where=str(notes)), dict(id=201, what="多轨音画对齐")])
        with patch.object(ctxsvc, "ws_task", return_value=200):
            self.assertFalse(ctxsvc.proposal_items("继续做方案"))
            block, = ctxsvc.proposal_items(f"从主频道接手一整块大活：音画同步（任务板 #200）。\n任务文件全文在下面（{notes}）。")
            self.assertIn("#201", block["desc"])
            self.assertNotIn("#200", block["desc"])


if __name__ == "__main__":
    unittest.main()
