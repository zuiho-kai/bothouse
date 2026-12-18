// node --test next/test/dual-entry-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const test = require('node:test')
const { spawnSync } = require('node:child_process')
const { PassThrough } = require('node:stream')
const { setTimeout: delay } = require('node:timers/promises')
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
  await qq.setViewportSize({ width:320, height:680 })
  assert.ok(await qq.locator('header').evaluate(el => el.scrollWidth <= el.clientWidth))
  await button(qq,'以后晚上喝绿茶').click()
  assert.ok(await button(qq,'/盘点').isDisabled(), 'a shortcut must not overwrite a draft')
  await button(qq,'发送').click()
  await log(qq).locator('article.claude').getByText(/绿茶/).waitFor()
  await log(lab).locator('article.claude').getByText(/绿茶/).waitFor()

  const chatWindow = qq.waitForEvent('popup')
  const resume = qq.getByRole('link', { name:'在客户端接着聊' })
  assert.match(await resume.innerText(), /Claude/)
  await resume.click()
  const chat = await chatWindow
  await chat.waitForURL(room.url + '/#chat/claude')
  const fromQQ = log(chat).locator('article.user').getByText(/^(模拟 )?QQ$/)
  await fromQQ.waitFor()
  const editor = chat.getByRole('textbox',{name:'消息', exact:true})
  const actor = chat.locator('#actor')
  const draft = '留给 GPT 的行程草稿'
  await editor.fill('今晚喝什么？')
  await actor.selectOption('gpt')
  await chat.waitForURL(room.url + '/#chat/gpt')
  await editor.fill(draft)
  await resume.click()
  await chat.waitForURL(room.url + '/#chat/claude')
  await fromQQ.waitFor()
  assert.equal(await actor.inputValue(), 'claude')
  assert.equal(await editor.inputValue(), '今晚喝什么？')
  assert.equal(qq.context().pages().length, 3, 'handoff should reuse the existing client')
  await button(chat,'发送').click()
  await log(chat).locator('article.assistant').nth(1).getByText(/绿茶/).first().waitFor()
  assert.equal(delivered.length, 1)
  assert.equal(await log(qq).locator('article').count(), 2)

  await actor.selectOption('gpt')
  await chat.waitForURL(room.url + '/#chat/gpt')
  assert.equal(await editor.inputValue(), draft)
  assert.doesNotMatch(await log(chat).innerText(), /今晚喝什么|绿茶/)
  await chat.locator('#progressButton').click()
  await chat.waitForURL(room.url + '/#progress')
  await resume.click()
  await log(chat).locator('article.user').getByText('今晚喝什么？', { exact:true }).waitFor()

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

async function openLauncher(t) {
  const { runDemo } = await import('../examples/dual-entry.mjs')
  const input = new PassThrough(), output = new PassThrough()
  const launch = Promise.withResolvers()
  const running = runDemo({ input, output, open:launch.resolve })
  t.after(async () => { input.end(); await running })
  const url = await Promise.race([launch.promise,running])
  assert.ok(url.endsWith('/#popup'))
  return { input, output, running, url }
}

test('the open launcher accepts Enter to finish the exercise', { timeout: 15_000 }, async t => {
  const { input, output, running, url } = await openLauncher(t)
  assert.match(output.read().toString(), /回车.*Ctrl\+C/)
  input.write('\n')
  await running
  await assert.rejects(fetch(url), /fetch failed/)
})

test('closing simulated QQ keeps the client and draft alive until the launcher exits', async t => {
  const { input, running, url } = await openLauncher(t)
  const browser = await chromium.launch({ channel:'chrome', headless:true })
  t.after(() => browser.close())
  // A page created directly by browser.newPage owns its whole context, including popups.
  const context = await browser.newContext({ viewport:{width:420,height:720} })
  context.setDefaultTimeout(15_000)
  const qq = await context.newPage()
  await qq.goto(url)
  await qq.getByText('Claude · 本机演练').waitFor()
  await qq.getByRole('button', { name:'以后晚上喝绿茶' }).click()
  await qq.getByRole('button', { name:'发送', exact:true }).click()
  await qq.locator('article.claude').getByText(/绿茶/).waitFor()
  const link = qq.getByRole('link', { name:'在客户端接着聊' })
  const client = await link.getAttribute('href')
  const clicked = qq.waitForEvent('popup')
  await link.click()
  const chat = await clicked
  await chat.waitForURL(client)
  const editor = chat.getByRole('textbox', { name:'消息', exact:true })
  await editor.fill('今晚喝什么？')
  await qq.reload()
  await qq.getByText('Claude · 本机演练').waitFor()
  await qq.close()
  // The old launcher killed both endpoints five seconds after the last QQ stream closed.
  await delay(5500)
  assert.equal((await fetch(url)).status, 200)
  assert.equal(await editor.inputValue(), '今晚喝什么？')
  await chat.getByRole('button', { name:'发送', exact:true }).click()
  await chat.locator('article.assistant').nth(1).getByText(/绿茶/).first().waitFor()
  input.write('/退出\n')
  await running
  await assert.rejects(fetch(url),/fetch failed/)
  await assert.rejects(fetch(client),/fetch failed/)
})
