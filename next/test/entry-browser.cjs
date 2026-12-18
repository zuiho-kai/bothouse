// node --test next/test/entry-browser.cjs with Playwright and Chrome.
const assert = require('node:assert/strict')
const { randomUUID } = require('node:crypto')
const test = require('node:test')
const { chromium } = require('playwright')

test('QQ and web share one private thread, with one receipt to the original IM', async t => {
  const { dualEntry } = await import('../examples/dual-entry.mjs')
  const delivered = []
  const me = { webToken: randomUUID() }, other = { webToken: randomUUID() }
  const browser = await chromium.launch({ channel: 'chrome', headless: true })
  t.after(() => browser.close())
  const room = await dualEntry(payload => delivered.push(payload), { me, other })
  t.after(room.close)

  async function login(user) {
    const page = await browser.newPage()
    page.setDefaultTimeout(15_000)
    await page.goto(room.url + '/#chat/claude')
    await page.getByLabel('个人访问码').fill(user.webToken)
    await page.getByRole('button', { name: '登录', exact: true }).click()
    await page.getByRole('log').waitFor()
    return page
  }
  async function ask(page, expected) {
    await page.getByRole('textbox', { name: '消息', exact: true }).fill('今晚喝什么？')
    await page.getByRole('button', { name: '发送', exact: true }).click()
    // Both the earlier QQ confirmation and the new client answer contain “绿茶”.
    const reply = page.getByRole('log').locator('article.assistant').filter({
      has: page.locator('.meta').getByText('客户端', { exact: true }),
    })
    await reply.getByText(expected).first().waitFor()
  }

  const page = await login(me)
  const log = page.getByRole('log')
  const editor = page.getByRole('textbox', { name: '消息', exact: true })
  await editor.fill('先别发出这行草稿')
  await room.send('以后晚上喝绿茶')
  await log.locator('article.user .meta').getByText('QQ', { exact: true }).waitFor()
  await log.locator('article.assistant .meta').getByText('QQ', { exact: true }).waitFor()
  assert.equal(await editor.inputValue(), '先别发出这行草稿')
  await ask(page, /绿茶/)
  assert.equal(await log.locator('article.assistant').count(), 2)
  assert.equal(delivered.length, 1, 'a web reply should not echo to QQ')
  assert.equal(await log.locator('article.assistant .meta').last().getByText('QQ', { exact: true }).count(), 0)

  await room.send('/盘点', 17)
  await log.locator('article.notice').filter({ hasText: /茶单\.md/ }).waitFor()
  await room.send('/盘点', 17) // simulate the gateway retrying the same event
  const state = await (await page.request.get(room.url + '/api/state?role=claude&view=desk')).json()
  assert.equal(state.jobs.length, 1)
  assert.equal(state.jobs[0].status, 'done')
  assert.deepEqual(state.messages.map(m => m.channel), ['onebot','onebot','web','web','onebot','onebot','job'])
  await t.waitFor(() => assert.equal(delivered.length, 3))
  assert.deepEqual(delivered.map(m => m.user_id), [101, 101, 101])
  assert.equal(delivered[2].message, state.messages.at(-1).text)
  assert.ok(delivered[2].message.includes(state.jobs[0].result))

  await page.locator('#actor').selectOption('gpt')
  await page.waitForURL('**/#chat/gpt')
  await ask(page, /没有找到相关约定/)
  assert.doesNotMatch(await log.innerText(), /绿茶|茶单\.md/)
  const second = await login(other)
  await ask(second, /没有找到相关约定/)
  assert.doesNotMatch(await second.getByRole('log').innerText(), /绿茶|茶单\.md/)
  const theirs = await (await second.request.get(room.url + '/api/state')).json()
  assert.deepEqual(theirs.jobs, [])
  assert.deepEqual(theirs.channels, [])
  assert.doesNotMatch(JSON.stringify(theirs), /绿茶|茶单\.md/)
})
