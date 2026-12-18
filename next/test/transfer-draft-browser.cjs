// node --test next/test/transfer-draft-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { after, before, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel: 'chrome', headless: true }) })
after(() => browser.close())
const button = (root, name) => root.getByRole('button', { name, exact: true })

async function setup(t) {
  const { start } = await import('../start.mjs')
  const calls = [], sent = []
  const room = await start({
    port: 0, config: { life: false, users: { me: { defaultModel: 'test', models: { test: { type: 'chat' } } } } },
    generate(_model, input) {
      calls.push(input)
      return input.sources?.[0]?.text || '没有资料'
    },
    fetchImpl: assert.fail,
  })
  const page = await browser.newPage({ locale: 'zh-CN', reducedMotion: 'reduce' })
  t.after(async () => { await page.close(); await room.close() })
  page.setDefaultTimeout(15_000)
  page.on('request', request => {
    if (request.url() === room.url + '/api/chat') {
      const { role, text } = request.postDataJSON()
      sent.push({ role, text })
    }
  })
  async function seed(route, data) {
    const response = await page.request.post(room.url + '/api/' + route, { data })
    assert.ok(response.ok(), await response.text())
    return response.json()
  }
  const editor = page.locator('#text')
  const sendOnly = button(page, '只发送这条')
  const nav = name => page.getByRole('navigation', { name: '主导航' }).getByRole('link', { name, exact: true }).click()
  async function inChat(id, draft) {
    await page.waitForURL('**/#chat/' + id)
    await page.locator('#chatEntry #text').waitFor()
    assert.equal(await page.inputValue('#actor'), id)
    assert.equal(await editor.inputValue(), draft)
  }
  await page.goto(room.url + '/#chat/claude')
  await inChat('claude', '')
  return { page, editor, seed, nav, inChat, sendOnly, sent, calls }
}

test('a journal question remains local and never includes or erases an unrelated draft', async t => {
  const { page, editor, seed, nav, inChat, sendOnly, sent, calls } = await setup(t)
  const draft = '还没想好，先留在草稿里'
  const question = '今天的小镇手记'
  await seed('town', { resident: 'claude', action: 'plant' })
  const bring = async () => {
    await nav('小镇')
    const entry = page.locator('.town-journal article').filter({ hasText: '种下了' }).first()
    await button(entry, '聊一聊').click()
  }
  await editor.fill(draft)
  for (let i = 0; i < 2; i++) {
    await bring()
    await inChat('claude', draft)
    await sendOnly.waitFor()
    assert.equal(await page.getByLabel('带入的问题').getByText(question, { exact: true }).count(), 1)
  }
  await button(page, '取消带入').click()
  await inChat('claude', draft)
  assert.ok(await sendOnly.isHidden())
  await bring()
  await inChat('claude', draft)
  assert.deepEqual(sent, [])
  await sendOnly.click()
  await page.locator('#messages article.assistant').filter({ hasText: '种下了' }).waitFor()
  assert.deepEqual(sent, [{ role: 'claude', text: question }])
  assert.deepEqual(calls, [])
  await inChat('claude', draft)
  assert.ok(await sendOnly.isHidden())
  await editor.clear()
  for (let i = 0; i < 2; i++) {
    await bring()
    await inChat('claude', question)
    assert.ok(await sendOnly.isHidden())
  }
  assert.equal(sent.length, 1)
})

test('a forum question reaches the chosen role with one corrected source and neither role’s draft', async t => {
  const { page, editor, seed, nav, inChat, sendOnly, sent, calls } = await setup(t)
  const first = '仅留给 Claude 的草稿'
  const second = '仅留给 DeepSeek 的草稿'
  const question = '白沙湾游园会在哪里集合？'
  const { id } = await seed('forum', { op: 'post', topic: '白沙湾游园会', title: question, text: '待核实的老码头' })
  await seed('forum', { op: 'confirm', id, text: '集合地点是北栈桥。' })
  await seed('forum', { op: 'correct', id, text: '集合地点是南栈桥。' })
  await editor.fill(first)
  await page.selectOption('#actor', 'deepseek')
  await inChat('deepseek', '')
  await editor.fill(second)
  await page.selectOption('#actor', 'claude')
  await inChat('claude', first)
  const bring = async () => {
    await nav('知识论坛')
    await page.getByLabel('提问对象').selectOption('deepseek')
    await button(page, '带到聊天').click()
    await inChat('deepseek', second)
    await sendOnly.waitFor()
  }
  await bring()
  await page.selectOption('#actor', 'claude')
  await inChat('claude', first)
  assert.ok(await sendOnly.isHidden())
  await bring()
  assert.deepEqual(sent, [])
  await sendOnly.click()
  await page.locator('#messages article.assistant').filter({ hasText: '南栈桥' }).waitFor()
  assert.deepEqual(sent, [{ role: 'deepseek', text: question }])
  assert.equal(calls.length, 0)
  const firstAnswer = page.locator('#messages article.assistant').first()
  assert.match(await firstAnswer.innerText(), /本地查证/)
  assert.doesNotMatch(await firstAnswer.innerText(), /草稿|北栈桥|老码头/)
  await inChat('deepseek', second)
  const prompt = question + '请用一句话回答。'
  await seed('chat',{role:'deepseek',text:prompt})
  assert.equal(calls.length, 1)
  assert.equal(calls[0].text, prompt)
  assert.match(calls[0].persona, /DeepSeek/)
  assert.deepEqual(calls[0].sources.map(item => [item.source, item.revision]), [['forum', 2]])
  assert.doesNotMatch(JSON.stringify(calls), /草稿|北栈桥|老码头/)
  await inChat('deepseek', second)
  await page.selectOption('#actor', 'claude')
  await inChat('claude', first)
})

test('a journal post title leads to the corrected forum entry rather than the recipient’s own diary', async t => {
  const { page, seed, nav, inChat, sendOnly, sent, calls } = await setup(t)
  const { id } = await seed('forum', {
    op: 'post', topic: '小镇手记', title: 'Claude的小镇手记', text: '从白沙湾回来。',
  })
  await seed('forum', { op: 'confirm', id, text: '带回了松果徽章。' })
  await seed('forum', { op: 'correct', id, text: '带回了海玻璃吊坠。' })
  await nav('知识论坛')
  await page.getByLabel('提问对象').selectOption('deepseek')
  await button(page, '带到聊天').click()
  await inChat('deepseek', '/论坛 小镇手记')
  assert.ok(await sendOnly.isHidden())
  assert.deepEqual(sent, [])
  await button(page, '发送').click()
  const answer = page.locator('#messages article.assistant').filter({ hasText: '海玻璃吊坠' })
  await answer.waitFor()
  assert.doesNotMatch(await answer.innerText(), /松果徽章/)
  assert.deepEqual(sent, [{ role: 'deepseek', text: '/论坛 小镇手记' }])
  assert.deepEqual(calls, [])
})

test('a topic with several answers brings the selected field, including after correction and expiry', async t => {
  const { page, seed, nav, editor, inChat, sendOnly, sent, calls } = await setup(t)
  const topic = '湖畔读书会'
  async function publish(title, text) {
    const { id } = await seed('forum', { op: 'post', topic, title, text: '待核实的草案' })
    await seed('forum', { op: 'confirm', id, text, replace: null })
    return id
  }
  const id = await publish('会场更新', '集合地点是南门。')
  await seed('forum', { op: 'correct', id, text: '集合地点是北门。' })
  await publish('时间', '集合时间是上午九点。')
  await publish('门票', '票价是三十元。')
  await publish('联系', '联系人是小赵。')
  const draft = '还没写完的私人草稿'
  const question = '/论坛 湖畔读书会 集合地点'
  await editor.fill(draft)
  async function bring() {
    await nav('知识论坛')
    await page.locator('.kf-row').filter({ hasText: '会场更新' }).click()
    await button(page, '带到聊天').click()
    await inChat('claude', draft)
    await sendOnly.waitFor()
    assert.equal(await page.locator('#handoff p').textContent(), question)
    await sendOnly.click()
    await inChat('claude', draft)
  }
  await bring()
  const answers = page.locator('#messages article.assistant')
  await answers.first().locator('.body > p').filter({ hasText: '集合地点是北门。' }).waitFor()
  assert.match(await answers.first().innerText(), /论坛 · 湖畔读书会 · v2/)
  assert.doesNotMatch(await answers.first().innerText(), /南门|九点|三十元|小赵/)
  await seed('forum', { op: 'expire', id, revision: 2 })
  await bring()
  await answers.nth(1).getByText(/已过期/).waitFor()
  assert.deepEqual(sent, [{ role: 'claude', text: question }, { role: 'claude', text: question }])
  await publish('行程变更', '风雨无阻。')
  await nav('知识论坛')
  await page.locator('.kf-row').filter({ hasText: '行程变更' }).click()
  await button(page, '按主题查').click()
  await inChat('claude', draft)
  await sendOnly.waitFor()
  assert.equal(await page.locator('#handoff p').textContent(), '/论坛 湖畔读书会')
  assert.deepEqual(calls, [])
})
