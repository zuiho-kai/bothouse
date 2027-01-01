// Optional: node --test next/test/shared-demo-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { after, before, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel: 'chrome' }) })
after(() => browser?.close())

async function openClient(t, room) {
  const page = await browser.newPage({ locale: 'zh-CN', viewport: { width: 1360, height: 840 } })
  const errors = []
  page.context().setDefaultTimeout(15_000)
  page.context().on('weberror', err => errors.push(err.error().message))
  t.after(async () => {
    await page.context().close()
    await room.close()
    assert.deepEqual(errors, [])
  })
  await page.goto(room.url)
  await page.locator('#home').waitFor()
  return page
}

async function desk(page, room) {
  const response = await page.request.get(room.url + '/api/state?view=desk')
  assert.ok(response.ok())
  return response.json()
}

const button = (root, name) => root.getByRole('button', { name, exact: true })
const entry = root => root.getByRole('button', { name: /^打开模拟 QQ/ })

test('the temporary space and the one supported simulated contact stay clear after switching characters', async t => {
  const { dualEntry } = await import('../examples/dual-entry.mjs')
  const room = await dualEntry(() => {})
  const client = await openClient(t, room)
  assert.match(await client.locator('#identity').innerText(), /示例空间/)
  assert.match(await client.locator('.sample-label').innerText(), /清空/)
  await button(client, '切换到 DeepSeek').click()
  await client.locator('#hello').filter({ hasText: 'DeepSeek' }).waitFor()
  const link = button(client, '模拟 QQ 只连 Claude')
  await link.waitFor()
  for (const width of [390,320]) {
    await client.setViewportSize({ width, height: 710 })
    assert.ok(await link.locator('span').evaluate(s => s.clientWidth >= s.scrollWidth))
    assert.ok(await client.locator('#toolbar').evaluate(s => s.clientWidth >= s.scrollWidth))
    assert.ok(await client.locator('#composer .tools').evaluate(s => s.clientWidth >= s.scrollWidth))
  }
  await button(client.locator('#home'), '消息入口').click()
  await button(client, '在客户端继续与 Claude 的对话 · QQ').click()
  await client.waitForURL('**/#chat/claude')
})

test('home and channels open the same simulated QQ thread and the same completed inventory', async t => {
  const { dualEntry } = await import('../examples/dual-entry.mjs')
  const room = await dualEntry(() => {})
  const client = await openClient(t, room)
  assert.equal(new URL(room.demoUrl).hostname, '127.0.0.1')
  assert.ok((await desk(client, room)).demoChatUrl === room.demoUrl, 'desk did not advertise this local demo')

  async function openQQ(root) {
    const [qq] = await Promise.all([client.context().waitForEvent('page'), entry(root).click()])
    await qq.waitForURL(room.demoUrl + '#popup')
    await qq.getByText('Claude · 本机演练', { exact: true }).waitFor()
    return qq
  }
  const qq = await openQQ(client.locator('#home'))
  const thread = qq.getByRole('log')
  await button(qq, '以后晚上喝绿茶').click()
  await button(qq, '发送').click()
  await thread.locator('article.claude').getByText(/绿茶/).waitFor()

  await client.locator('#roles button[title="Claude"]').click()
  await client.waitForURL(room.url + '/#chat/claude')
  const messages = client.getByRole('log')
  await messages.locator('article.user').getByText('模拟 QQ', { exact: true }).waitFor()
  await client.getByRole('textbox', { name: '消息', exact: true }).fill('今晚喝什么？')
  await button(client, '发送').click()
  await messages.locator('article.assistant').nth(1).getByText(/绿茶/).first().waitFor()
  assert.equal(await thread.locator('article').count(), 2, 'client reply echoed to QQ')

  await button(qq, '/盘点').click()
  await button(qq, '发送').click()
  await client.locator('#progressButton').click()
  await client.waitForURL(room.url + '/#progress')
  await thread.locator('article.claude').getByText(/茶单\.md/).waitFor()
  const state = await desk(client, room)
  assert.equal(state.jobs.length, 1)
  const [job] = state.jobs
  assert.equal(job.status, 'done')
  assert.match(job.result, /茶单\.md/)
  const receipt = state.messages.at(-1).text
  assert.ok(receipt.includes(job.result))
  assert.equal(await thread.locator('article.claude p').last().textContent(), receipt)

  const panel = client.locator('#page')
  await panel.getByRole('button').filter({ hasText: job.title }).filter({ hasText: '已回执' }).click()
  await client.waitForURL(room.url + '/#jobs/' + job.id)
  assert.equal(await panel.locator('article.detail .deliverable').textContent(), job.result)
  await qq.close()
  await client.locator('#navigation a[href="#channels"]').click()
  const reopened = await openQQ(panel)
  const history = reopened.getByRole('log')
  await history.locator('article.claude').getByText(/茶单\.md/).waitFor()
  assert.equal(await history.locator('article.claude p').last().textContent(), receipt)
  assert.equal(await history.locator('article.me').count(), 2)
  assert.doesNotMatch(await history.innerText(), /今晚喝什么/)
})

test('normal start offers no simulated QQ shortcut on home or channels', async t => {
  const { start } = await import('../start.mjs')
  const room = await start({ port: 0, config: { life: false } })
  const client = await openClient(t, room)
  assert.ok(!(await desk(client, room)).demoChatUrl)
  assert.equal(await entry(client).count(), 0)
  await client.locator('#navigation a[href="#channels"]').click()
  await client.locator('#page .channel-page').waitFor()
  assert.equal(await entry(client).count(), 0)
})
