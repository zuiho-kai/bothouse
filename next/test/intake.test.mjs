import test from 'node:test'
import assert from 'node:assert/strict'
import { backgroundRequest } from '../work/intake.mjs'

const local = { id:'local', name:'这台电脑', models:['small'], actions:['deploy'] }
const home = { id:'home', name:'家里的电脑', models:['large'] }
const devices = [local, home]
const ask = (text, engine = 'small', available = devices) => backgroundRequest({ text, engine, devices:()=>available })

test('an explicit handoff keeps the complete brief and uses the current engine', () => {
  for (const text of [
    '帮我把这周的三笔开销整理成报销单，打车 36 元、午饭 24 元、材料 80 元，弄好了叫我。',
    '请在后台整理出差安排，列出换乘站和时间',
    '帮我把两版预算比一下，放到后台慢慢做吧。',
    '后台帮我写一份明天的议程',
    '请异步处理这份会议纪要',
    '帮我把报价单放到后台处理',
    '请把这周的账单在后台整理一下',
  ]) {
    assert.deepEqual(ask(text), { request:{ kind:'model', device:'local', model:'small', text } }, text)
    assert.deepEqual(ask(text, 'home/large'), { request:{ kind:'model', device:'home', model:'large', text } }, text)
  }
})

test('a named computer or engine overrides the foreground selection, without granting edits or actions', () => {
  for (const text of [
    '帮我在家里的电脑上把打车36、午饭24、材料80整理成报销单，在后台做，做好了喊我一声。',
    '让家里的电脑帮我把报销单按类别排一下，后台慢慢做就行，做好了通知我。',
    '请用 home/large 在后台检查这个方案',
    '在后台让 home 跑一下检查',
    '请把工作交给 home 在后台执行，做完告诉我',
    '家里的电脑在后台帮我查一下单据',
    '请在 home 上用 large 整理这封信，做完告诉我',
    '帮我用家里的电脑上的 large 在后台复核账目',
  ]) assert.deepEqual(ask(text), { request:{ kind:'model', device:'home', model:'large', text } }, text)
  assert.equal(ask('在这台电脑上后台检查部署记录', 'home/large').request.device, 'local')
  const duo = [{...local, models:['small','large']}]
  assert.equal(ask('在这台电脑上后台检查部署记录', 'large', duo).request.model, 'large')
  assert.match(ask('在这台电脑上后台检查部署记录', '', duo).prompt, /尚未派出/)
})

test('an unknown, conflicting or ambiguous target cannot silently fall back to the current model', () => {
  for (const text of [
    '帮我在公司的电脑上后台分析这段日志',
    '请让 home2 在后台检查配置',
    '在后台用 ghost/large 分析日报',
    '让家里的电脑和这台电脑在后台各写一份方案',
    '在家里的电脑上用 small 在后台分析日志',
    '用家里的电脑上的 missing 在后台整理账单',
    '后台帮我整理清单，在火星电脑上做',
    '请在后台把任务交给未注册设备处理',
    '帮我在后台把这份记录拿到办公室的电脑上处理',
    '旧笔记本在后台帮我检查配置',
  ]) {
    const result = ask(text)
    assert.match(result.prompt, /尚未派出/u, text)
    assert.match(result.prompt, /home\/large/u, text)
    assert.equal(result.request, undefined)
  }
  assert.match(ask('在 small 上后台检查配置').prompt, /尚未派出/u)
  const text = '让家里的电脑后台分析开销'
  assert.match(ask(text, 'small', [local, {...home,models:['small','large']}]).prompt, /尚未派出/u)
  assert.match(ask(text, 'small', [local, {...home,models:[]}]).prompt, /尚未派出/u)
  assert.match(ask(text, 'small', [...devices, {...home,id:'spare'}]).prompt, /尚未派出/u)
})

test('selecting local tools never infers permission to call the only model on the account', () => {
  const text = '请在后台核对账单'
  assert.match(ask(text, '', [home]).prompt, /尚未派出.*本地工具/u)
  assert.match(ask('请在家里的电脑上后台核对账单', '', [home]).prompt, /尚未派出.*本地工具/u)
  assert.match(ask(text, '').prompt, /尚未派出.*本地工具/u)
  assert.match(ask(text, '', []).prompt, /尚未派出.*模型/su)
})

test('chat, questions, quoted requests, refusals and software terms stay out of the queue', () => {
  for (const text of [
    '帮我算一下这周的开销', '做完告诉我', '你在后台做什么', '上个任务还在后台跑吗？',
    '后台', '帮我在后台', '后台任务进度', '在后台运行的是哪个任务', '后台还有几个任务',
    '后台处理账单太慢了，先聊聊原因。', '在后台跑任务挺费电的。',
    '后台做了多久了', '帮我翻译这句话，后台帮我审核账单', '帮我看看后台任务',
    '能不能帮我在后台检查这封信', '如何在后台执行程序', '你能在后台做事吗',
    '别在后台整理了', '先不用后台执行', '帮我核对账单，不要放到后台做',
    '请翻译“帮我在后台整理账单”', '他说让家里的电脑在后台跑测试', '举个例子：后台帮我分析日志',
    '帮我写一份后台开发岗位描述', '帮我在后台管理系统加个筛选框', '前端和后台怎么配合',
    '在后台服务里处理异步请求', '异步处理和同步处理有什么区别', '我在后台处理完了',
    '/后台 small 帮我整理会议记录', '如果让你在后台做，做好了告诉我就行',
  ]) assert.equal(ask(text), undefined, text)
})
