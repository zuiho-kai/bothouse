"""_dispatch.py：批准后跟一句进度追问，批准仍然有效；多句被回复长消息整条当提议（#3141）。"""
import os
import re
import sys
import tempfile
import unittest
from pathlib import Path

# 先隔离再导入：_team 一载就按环境解析数据目录，会话里带着的变量指着线上。
_ISO = tempfile.mkdtemp(prefix='dispatch-test-')
for _key in ('BOTHOUSE_DATA_DIR', 'GATE_SETUP_DIR', 'CC_DATA_DIR'):
    os.environ[_key] = _ISO
os.environ['BOARD_DIR'] = os.path.join(_ISO, 'team')
os.environ['BOTHOUSE_TEST'] = '1'
os.environ.pop('GATE_TEAM', None)

sys.path.insert(0, str(Path(__file__).resolve().parent))
import _dispatch  # noqa: E402

PLAN = """| 加入板块相对强弱 | 能否抓到电力这种逆势行情 |
| 再加入二次入场 | 能否减少过早平仓造成的损失 |
| 加入成本模型 | 能否把滑点和手续费算进净收益 |
四组分别是：双向扫描、板块相对强弱、二次入场、再加一层成本模型。
同一批历史、同样的手续费和滑点，跑完把四组的曲线和回撤摆在一起看。
除了净收益，还要看最大回撤、交易成本、误报率。
以上是我核过现状后的优化方案，还没有改线上。
*gpt-6.3-astra · effort:high · out 1.5k*"""
REPLY = '[replying to 龙娘: ' + PLAN + ']'
TASK = '四组回放：双向扫描、板块相对强弱、二次入场，同批历史比净收益和回撤'


LIST_REPLY = '''[replying to bot: 分两组处理。
**① 怎么看进度？**
现在只能查看单项。应该改成：
- 每十分钟汇总项目进度。
- 阻塞时通知负责人。

**② 怎么继续？**
现在需要人工接手。
- 外部等待绑定唤醒条件。
- 自动解除相互等待。

旧的库存报表已经上线。]'''


def grams(value):
    value = re.sub(r'[\s，。：；、,.:;（）()「」“”/#]+', ' ', (value or '').lower())
    out = set()
    for word in value.split():
        if re.fullmatch(r'[a-z0-9_\-]+', word):
            out.add(word)
        else:
            out |= {word[i:i + 2] for i in range(len(word) - 1)}
    return out


def task_text(*lines):
    return ('## 用户原话\n' + '\n'.join(lines)
            + '\n\n## 验收标准\n1. 四组各跑一遍\n2. 交回结果\n\n## 停止条件\n不动线上\n')


class DispatchTest(unittest.TestCase):
    def setUp(self):
        self._project = os.environ.get('CC_PROJECT')
        os.environ['CC_PROJECT'] = 'longniang'

    def tearDown(self):
        if self._project is None:
            os.environ.pop('CC_PROJECT', None)
        else:
            os.environ['CC_PROJECT'] = self._project

    def test_a_multi_sentence_reply_is_the_whole_proposal(self):
        got = _dispatch.proposal(REPLY)
        self.assertTrue(got)
        self.assertIn('板块相对强弱', got)
        self.assertNotIn('gpt-6.3-astra', got)

    def test_numeric_reply_narrows_one_verified_plan(self):
        words = '尽快12题'
        reply = '[replying to bot: **我的建议：拿缓存方案做对照。** 直接拿缓存方案跑 200 道题，比最终准确率。]'
        title = '跑缓存方案对照12题，比最终准确率'
        turn = (words, reply, 'longniang', '', True)
        mode, source = _dispatch.check(task_text(words), title, [turn], grams)
        self.assertEqual(mode, 'execute')
        self.assertIn('12 道题', source)
        self.assertNotIn('200', source)
        with self.assertRaises(ValueError):
            _dispatch.check(task_text(words), title.replace('12', '200'), [turn], grams)
        with self.assertRaises(ValueError):
            _dispatch.check(task_text(words), title, [(*turn[:-1], False)], grams)

    def test_polite_repair_then_run_the_verified_plan(self):
        words = '缓存能不能赶紧修一下，尽快，，接着跑'
        reply = '[replying to bot: 用 12 道题：\n\n- 性能对照\n- 正确率对照\n\n要跑吗？]'
        title = '修复缓存，再跑12题性能对照和正确率对照'
        mode, _ = _dispatch.check(task_text(words).replace('四组各跑一遍', title), title, [(words, reply, 'longniang', '', True)], grams)
        self.assertEqual(mode, 'execute')
        for refusal in ('缓存能不能赶紧修一下？', '缓存能不能修一下，不要执行，接着跑',
                        '「缓存能不能赶紧修一下，接着跑」', '缓存能不能修一下，接着跑？'):
            with self.subTest(refusal=refusal), self.assertRaises(ValueError):
                _dispatch.check(task_text(refusal), title, [(refusal, reply, 'longniang', '', True)], grams)

    def test_compact_group_title_uses_only_the_verified_list(self):
        words = '缓存能不能赶紧修一下，接着跑'
        reply = '[replying to bot: 用 12 道题：\n\n- 性能对照\n- 正确率对照\n\n一起测吗？]'
        title = '修复缓存误判，然后跑两组12题'
        turn = (words, reply, 'longniang', '', True)
        text = task_text(words).replace('四组各跑一遍', title)
        mode, source = _dispatch.check(text, title, [turn], grams)
        self.assertEqual(mode, 'execute')
        self.assertIn('性能对照', source)
        for bad in (title.replace('两组', '三组'), title + '并删除文件', title.replace('12题', '13题')):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                _dispatch.check(text, bad, [turn], grams)
        with self.assertRaises(ValueError):
            _dispatch.check(text, title, [(*turn[:-1], False)], grams)

    def test_a_later_progress_question_keeps_the_approval(self):
        turns = [('可以', REPLY, 'longniang', ''), ('回放结果怎么样', '', 'longniang', '')]
        mode, source = _dispatch.check(task_text('可以', '回放结果怎么样'), TASK, turns, grams)
        self.assertEqual(mode, 'execute')
        self.assertIn('板块相对强弱', source)

    def test_expedited_approval_covers_both_lists_not_surrounding_prose(self):
        words = '可以，快速去做'
        turns = [(words, LIST_REPLY, 'longniang', '')]
        for task in ('实现项目进度汇总', '修复外部等待，绑定唤醒条件'):
            with self.subTest(task=task):
                mode, source = _dispatch.check(task_text(words), task, turns, grams)
                self.assertEqual(mode, 'execute')
                self.assertIn('汇总项目进度', source)
                self.assertIn('自动解除相互等待', source)
                self.assertNotIn('库存报表', source)
        for task in ('修改库存报表', '实现项目进度汇总并删除库存报表'):
            with self.subTest(task=task), self.assertRaises(ValueError):
                _dispatch.check(task_text(words), task, turns, grams)

    def test_approval_does_not_choose_between_alternatives(self):
        choices = '[replying to bot: 应该改成：\n- A. 实现项目进度汇总\n- B. 实现库存报表]'
        for words, reply in [('可以，马上做', choices), ('可以，马上做？', LIST_REPLY),
                             ('可以，先别做', LIST_REPLY), ('可以，快速去做', '')]:
            with self.subTest(words=words), self.assertRaises(ValueError):
                _dispatch.check(task_text(words), '实现项目进度汇总', [(words, reply, 'longniang')], grams)

    def test_object_before_imperative_is_a_new_request(self):
        words = '排班系统你马上自己去修'
        turns = [('可以', REPLY, 'longniang'), (words, '', 'longniang')]
        self.assertEqual(_dispatch.check(task_text(words), '修复排班系统', turns, grams), ('execute', words))
        with self.assertRaises(ValueError):
            _dispatch.check(task_text('可以', words), TASK, turns, grams)
        for other in ('排班系统你能不能修', '排班系统你马上自己去修吗？', '排班系统你先别修',
                      '如果排班系统你马上自己去修', '同事说排班系统你马上自己去修', '「排班系统你马上自己去修」'):
            with self.subTest(other=other), self.assertRaises(ValueError):
                _dispatch.check(task_text(other), '修复排班系统', [(other, '', 'longniang')], grams)

    def test_retry_after_fix_keeps_approval_and_plan_executes(self):
        plan = '[replying to bot: 更好的方案是空闲时不查。登录、切换账号、额度异常时才刷新，平时直接复用已有结果。]'
        turns = [('做', plan, 'longniang'), ('修好了，你再试试', '', 'longniang')]
        text = task_text('用户：「做」', '用户：「修好了，你再试试」')
        mode, _ = _dispatch.check(text, '把账号查询改成空闲不查', turns, grams)
        self.assertEqual(mode, 'execute')
        with self.assertRaises(ValueError):
            _dispatch.check(text, '把账号查询改成空闲不查', [('修好了，你再试试', '', 'longniang')], grams)

    def test_progress_only_preserves_the_original_task_file(self):
        turns = [('可以', REPLY, 'longniang'), ('进度怎么样了？', '', 'longniang')]
        self.assertEqual(_dispatch.check(task_text('可以'), TASK, turns, grams)[0], 'execute')
        for followup in ('先别做', '只做第一组', '修改库存报表', '先停一下，进度怎么样'):
            with self.subTest(followup=followup), self.assertRaises(ValueError):
                _dispatch.check(task_text('可以'), TASK, turns + [(followup, '', 'longniang')], grams)
        with self.assertRaises(ValueError):
            _dispatch.check(task_text('可以'), TASK, [('可以', REPLY, 'other'), turns[-1]], grams)

    def test_an_explicit_stop_after_the_approval_voids_it(self):
        turns = [('可以', REPLY, 'longniang', ''),
                 ('回放结果怎么样', '', 'longniang', ''),
                 ('别做了', '', 'longniang', '')]
        with self.assertRaises(ValueError):
            _dispatch.check(task_text('可以', '回放结果怎么样', '别做了'), TASK, turns, grams)

    def test_an_approval_of_another_proposal_cannot_be_borrowed(self):
        turns = [('可以', '[replying to 龙娘: 把首页那个按钮改成大红色，字号加两号]', 'longniang', '')]
        with self.assertRaises(ValueError):
            _dispatch.check(task_text('可以'), TASK, turns, grams)

    def test_you_do_it_yourself_is_not_a_stop(self):
        turns = [('可以', REPLY, 'longniang', ''),
                 ('为什么你排，你自己做啊，这种事情别让他做', '', 'longniang', '')]
        mode, source = _dispatch.check(
            task_text('可以', '为什么你排，你自己做啊，这种事情别让他做'), TASK, turns, grams)
        self.assertEqual(mode, 'execute')
        self.assertIn('板块相对强弱', source)


if __name__ == '__main__':
    unittest.main()
