// node --test next/test/switch-browser.cjs with local Playwright and Chrome.
const assert = require('node:assert/strict')
const { after, before, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel: 'chrome', headless: true }) })
after(() => browser.close())

const names = { claude:'Claude', gpt:'GPT', deepseek:'DeepSeek' }
const gptState = url => url.pathname === '/api/state' && url.searchParams.get('role') === 'gpt'

async function setup(t) {
  const { start } = await import('../start.mjs')
  const calls = []
  const room = await start({
    port: 0, config: { life:false, users:{ me:{ defaultModel:'sim', models:{ sim:{type:'chat'} } } } },
    async generate(_model, input) {
      calls.push(input)
      return '收到 ' + input.text
    },
  })
  const page = await browser.newPage()
  t.after(async () => {
    await page.close()
    await room.close()
  })
  page.setDefaultTimeout(15_000)
  await page.goto(room.url + '/#chat/claude')
  await page.locator('#messages').waitFor()
  const editor = page.locator('#text')
  const submit = page.locator('#composer .submit')
  const role = id => page.locator('#roles button[title="' + names[id] + '"]')
  async function ready(id, draft) {
    await page.waitForURL('**/#chat/' + id)
    await page.waitForFunction(() => !document.querySelector('#text').disabled)
    assert.equal(await page.innerText('#screenTitle'), names[id])
    assert.equal(await page.inputValue('#actor'), id)
    assert.equal(await role(id).getAttribute('aria-pressed'), 'true')
    assert.equal(await editor.inputValue(), draft)
  }
  async function send(id, text) {
    await editor.fill(text)
    const posting = page.waitForRequest('**/api/chat')
    await editor.press('Enter')
    assert.equal((await posting).postDataJSON().role, id)
    await page.locator('#messages article.assistant').filter({ hasText:'收到 ' + text }).waitFor()
    assert.equal(calls.at(-1).text, text)
    assert.ok(calls.at(-1).persona.includes(names[id]))
    const state = await (await page.request.get(room.url + '/api/state?view=desk&role=' + id)).json()
    assert.deepEqual(state.messages.map(m=>[m.role,m.text]), [[id,text],[id,'收到 ' + text]])
  }
  await ready('claude', '')
  return { page, editor, submit, role, ready, send, calls }
}

// Hold the whole class of matching requests, including polls, until explicitly released.
async function hold(page, match, reject = false) {
  const gate = Promise.withResolvers()
  await page.route(match, async route => {
    await gate.promise
    if (reject) await route.fulfill({ status:503, json:{ error:'模拟暂时不可用' } })
    else await route.continue()
  })
  return gate.resolve
}

test('a delayed selection cannot send or delegate to a different role than the visible one', async t => {
  const { page, editor, submit, role, ready, send, calls } = await setup(t)
  await editor.fill('留给 Claude')
  const release = await hold(page, gptState)
  try {
    const loading = page.waitForRequest(req => gptState(new URL(req.url())))
    await role('gpt').click()
    await loading
    assert.equal(await page.innerText('#screenTitle'), 'Claude')
    assert.equal(await page.inputValue('#actor'), 'claude')
    assert.equal(await editor.inputValue(), '留给 Claude')
    assert.ok(await editor.isDisabled())
    assert.ok(await submit.isDisabled())
    assert.ok(await page.isDisabled('#assign'))
    assert.equal(calls.length, 0)
  } finally { release() }
  await ready('gpt', '')
  await send('gpt', '请帮我看看这行字')
  await role('claude').click()
  await ready('claude', '留给 Claude')
})

test('a failed role switch leaves the original route and draft usable, then allows retry', async t => {
  const { page, editor, ready, send } = await setup(t)
  await editor.fill('只给 Claude')
  await page.route(gptState, route => route.fulfill({ status:503, json:{error:'测试失败'} }))
  const failed = page.waitForResponse(response => gptState(new URL(response.url())) && response.status() === 503)
  await page.selectOption('#actor', 'gpt')
  await failed
  await page.locator('#toast').waitFor()
  await ready('claude', '只给 Claude')
  await send('claude', '只给 Claude')
  await page.unroute(gptState)
  await page.selectOption('#actor', 'gpt')
  await ready('gpt', '')
})

test('rapid GPT → DeepSeek selection ignores a late GPT response and preserves drafts per role', async t => {
  const { page, editor, role, ready, send } = await setup(t)
  await role('gpt').click()
  await ready('gpt', '')
  await editor.fill('给 GPT 的草稿')
  await role('claude').click()
  await ready('claude', '')
  await editor.fill('给 Claude 的草稿')
  const release = await hold(page, gptState)
  const loading = page.waitForRequest(req => gptState(new URL(req.url())))
  try {
    await role('gpt').click()
    await loading
    await role('deepseek').click()
    await ready('deepseek', '')
  } finally { release() }
  await (await loading).response()
  await send('deepseek', '帮我整理今天的想法')
  await role('gpt').click()
  await ready('gpt', '给 GPT 的草稿')
  await role('claude').click()
  await ready('claude', '给 Claude 的草稿')
})

test('a failed send retains its own text while a newer unsent draft stays separate', async t => {
  const { page, editor, role, ready, calls } = await setup(t)
  const release = await hold(page, '**/api/chat', true)
  const failed = page.locator('#messages .failed-message')
  try {
    const posting = page.waitForRequest('**/api/chat')
    await editor.fill('一次没有发出的消息')
    await editor.press('Enter')
    await posting
    await editor.fill('另一条草稿')
  } finally { release() }
  await failed.filter({ hasText:'一次没有发出的消息' }).waitFor()
  assert.equal(await editor.inputValue(), '另一条草稿')
  await role('gpt').click()
  await ready('gpt', '')
  assert.equal(await failed.count(), 0)
  await role('claude').click()
  await ready('claude', '另一条草稿')
  assert.match(await failed.innerText(), /一次没有发出的消息/)
  assert.equal(calls.length, 0)
})

test('if a send fails after leaving Claude, its unsent draft returns only to Claude', async t => {
  const { page, editor, role, ready, send } = await setup(t)
  const release = await hold(page, '**/api/chat', true)
  try {
    const posting = page.waitForRequest('**/api/chat')
    await editor.fill('留到下次发送')
    await editor.press('Enter')
    await posting
    await role('gpt').click()
    await ready('gpt', '')
    await editor.fill('与前一条无关')
  } finally { release() }
  await page.locator('#toast').waitFor()
  await ready('gpt', '与前一条无关')
  await page.unroute('**/api/chat')
  await role('claude').click()
  await ready('claude', '留到下次发送')
  await send('claude', '留到下次发送')
  await role('gpt').click()
  await ready('gpt', '与前一条无关')
})

async function openQuestion(page) {
  const post = await page.request.post(new URL('/api/forum', page.url()).href, { data:{
    op:'post', topic:'夏日庆典', title:'夏日庆典几点集合？', text:'需要确认出发时间。',
  } })
  assert.ok(post.ok())
  await page.click('#navigation a[href="#forum"]')
  await page.getByLabel('提问对象').waitFor()
}

test('a forum handoff keeps the draft separate until the user chooses to combine them', async t => {
  const { page, editor, ready, calls } = await setup(t)
  await editor.fill('想先问一句')
  await openQuestion(page)
  assert.equal(await page.getByLabel('提问对象').inputValue(), 'claude')
  await page.getByRole('button', { name:'带到聊天', exact:true }).click()
  await page.locator('#messages').waitFor()
  await ready('claude', '想先问一句')
  await page.getByRole('button', { name:'加入草稿', exact:true }).click()
  await ready('claude', '想先问一句\n夏日庆典几点集合？')
  assert.equal(calls.length, 0)
})

test('a late forum handoff cannot append a question to another role’s draft', async t => {
  const { page, editor, role, ready, calls } = await setup(t)
  await openQuestion(page)
  await page.getByLabel('提问对象').selectOption('gpt')
  const release = await hold(page, gptState)
  const loading = page.waitForRequest(req => gptState(new URL(req.url())))
  try {
    await page.getByRole('button', { name:'带到聊天', exact:true }).click()
    await loading
    await role('deepseek').click()
    await ready('deepseek', '')
    await editor.fill('DeepSeek 仅此一行')
  } finally { release() }
  const late = await (await loading).response()
  await late?.finished()
  await ready('deepseek', 'DeepSeek 仅此一行')
  assert.equal(calls.length, 0)
})
