// node --test next/test/dual-entry-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const test = require('node:test')
const { spawnSync } = require('node:child_process')
const { chromium } = require('playwright')

test('a simulated OneBot popup can hand off to Claude and receive a real task result', async t => {
  const { dualEntry } = await import('../examples/dual-entry.mjs')
  const delivered = []
  const room = await dualEntry(reply => delivered.push(reply.message))
  t.after(room.close)
  const browser = await chromium.launch({ channel: 'chrome', headless: true })
  t.after(() => browser.close())
  const lab = await browser.newPage({ viewport: { width:1280, height:800 } })
  lab.context().setDefaultTimeout(15000)
  const button = (page, name) => page.getByRole('button', { name, exact:true })
  const log = page => page.getByRole('log')
  const errors = []
  lab.context().on('weberror', err => errors.push(err.error().message))
  await lab.goto(room.demoUrl)
  await lab.getByText('Claude · 本机演练').waitFor()
  assert.equal(await log(lab).locator('article').count(), 0)
  const opened = lab.waitForEvent('popup')
  await button(lab,'弹出模拟 QQ').click()
  const qq = await opened
  await qq.getByText('Claude · 本机演练').waitFor()
  assert.equal(await qq.getByRole('heading', { name:'模拟 QQ' }).count(), 1)
  await button(qq,'以后晚上喝绿茶').click()
  assert.ok(await button(qq,'/盘点').isDisabled(), 'a shortcut must not overwrite a draft')
  await button(qq,'发送').click()
  await log(qq).locator('article.claude').getByText(/绿茶/).waitFor()
  await log(lab).locator('article.claude').getByText(/绿茶/).waitFor()

  const chatWindow = qq.waitForEvent('popup')
  await qq.getByRole('link', { name:'在客户端接着聊' }).click()
  const chat = await chatWindow
  await chat.waitForURL(room.url + '/#chat/claude')
  await log(chat).locator('article.user').getByText('QQ', { exact:true }).waitFor()
  await chat.getByRole('textbox',{name:'消息', exact:true}).fill('今晚喝什么？')
  await button(chat,'发送').click()
  await log(chat).locator('article.assistant').nth(1).getByText(/绿茶/).first().waitFor()
  assert.equal(delivered.length, 1)
  assert.equal(await log(qq).locator('article').count(), 2)

  await button(qq,'/盘点').click()
  await qq.getByRole('textbox',{name:'模拟私聊输入'}).press('Enter')
  await log(qq).locator('article.claude').getByText(/茶单\.md/).waitFor()
  await log(chat).locator('article.notice').getByText(/茶单\.md/).waitFor()
  const state = await (await chat.request.get(room.url + '/api/state?role=claude&view=desk')).json()
  assert.equal(state.jobs.length, 1)
  assert.equal(state.jobs[0].status, 'done')
  assert.equal(delivered.length, 3)
  assert.equal(delivered[2], state.messages.at(-1).text)
  assert.deepEqual(await log(qq).locator('article.claude p').allTextContents(), delivered)
  await qq.reload()
  await log(qq).locator('article.claude').getByText(/茶单\.md/).waitFor()
  assert.deepEqual(await log(qq).locator('article.claude p').allTextContents(), delivered)
  assert.doesNotMatch(await log(qq).innerText(),/今晚喝什么/)
  assert.deepEqual(errors, [])
})

test('the simulated sender only accepts same-session JSON, and has no real platform settings', async t => {
  const { dualEntry } = await import('../examples/dual-entry.mjs')
  const delivered = []
  const room = await dualEntry(reply => delivered.push(reply))
  t.after(room.close)
  const { origin,hostname } = new URL(room.demoUrl)
  assert.equal(hostname, '127.0.0.1')
  const send = (url, headers, body) => fetch(url, { method:'POST', headers, body:JSON.stringify(body) })
  const headers = { origin,'content-type':'application/json' }
  const msg = { message:'以后晚上喝绿茶' }
  assert.equal((await send(room.demoUrl+'send', { ...headers,origin:room.url },msg)).status,403)
  assert.equal((await send(room.demoUrl+'send', { origin },msg)).status,415)
  assert.equal((await send(room.demoUrl+'send', headers,{message:' '})).status,400)
  assert.equal((await send(room.demoUrl+'send', headers,{message:'a'.repeat(4001)})).status,400)
  assert.equal((await send(origin+'/send', headers,msg)).status,404)
  assert.equal((await send(origin+'/send_private_msg',headers,msg)).status,403)
  assert.equal((await fetch(room.url+'/dual-entry.mjs')).status,404)
  assert.equal(delivered.length,0)
})

test('terminal mode drains queued messages even when stdin closes during a reply', () => {
  const { status, stdout, stderr } = spawnSync(process.execPath, [require.resolve('../examples/dual-entry.mjs')], {
    input: '以后晚上喝绿茶\n今晚喝什么？\n/退出\n',
    encoding: 'utf8', windowsHide: true, timeout: 15_000,
  })
  assert.equal(status, 0, stderr)
  const replies = stdout.split('Claude · 模拟 QQ').slice(1)
  assert.equal(replies.length, 2, stdout)
  assert.match(replies[1], /绿茶/)
})
