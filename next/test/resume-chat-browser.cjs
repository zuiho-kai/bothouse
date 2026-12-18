// node --test next/test/resume-chat-browser.cjs with Playwright and Chrome.
const assert = require('node:assert/strict')
const { after, before, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel: 'chrome' }) })
after(() => browser?.close())
const button = (root, name) => root.getByRole('button', { name, exact: true })

async function setup(t, options) {
  const { start } = await import('../start.mjs')
  const house = await start({ port: 0, config: { life: false }, generate: assert.fail, fetchImpl: assert.fail })
  const page = await browser.newPage({ locale: 'zh-CN', ...options })
  t.after(async () => { await page.close(); await house.close() })
  page.setDefaultTimeout(10_000)
  const editor = page.getByLabel('消息', { exact: true })
  const replies = page.locator('#messages article.assistant')
  const sent = []
  page.on('request', r => { if (r.method() === 'POST') sent.push(r.postDataJSON().text) })
  await page.goto(house.url)
  await editor.waitFor()
  async function send(text) {
    const next = replies.nth(sent.length)
    await editor.fill(text)
    await button(page, '发送').click()
    await next.waitFor()
  }
  return { page, editor, replies, send, sent }
}

test('local tools offer model setup and restore only the chosen question without sending or replacing drafts', async t => {
  const { page, editor, replies, send, sent } = await setup(t)
  const connect = button(page.locator('#composer'), '接入模型')
  assert.ok(await page.getByLabel('聊天模型', { exact: true }).isHidden(), 'no single-option model picker')
  await connect.click()
  await page.waitForURL('**/#engines')
  await page.goBack()
  const original = '推荐三道家常菜'
  const other = '帮我在家里的电脑上把发票整理成报销单，在后台做，做好了喊我一声。'
  await send(original)
  await send(other)
  await page.reload()
  await replies.nth(1).waitFor()
  assert.ok(await connect.isVisible())
  assert.equal(await replies.locator('details.proof').count(), 0)
  assert.equal(await button(replies.nth(1), '模型与设备').count(), 0)
  const restore = button(replies.first(), '放回输入框')
  assert.ok(await restore.isVisible(), 'the no-model reply must offer to restore the original question')
  await restore.click()
  assert.equal(await editor.inputValue(), original)
  await button(replies.first(), '模型与设备').click()
  await page.getByRole('heading', { name: '模型连接' }).waitFor()
  await page.goBack()
  await editor.waitFor()
  assert.equal(await editor.inputValue(), original)
  await button(replies.nth(1), '放回输入框').click()
  assert.equal(await editor.inputValue(), original)
  assert.equal(await page.getByLabel('带入的问题').locator('p').textContent(), other)
  assert.deepEqual(sent, [original, other])
})

test('forum action is quiet until hover or keyboard focus, and always available by touch', async t => {
  for (const hasTouch of [false, true]) {
    const { page, replies, send } = await setup(t, { hasTouch, viewport: { width: hasTouch ? 320 : 1280, height: 800 } })
    await send('/进度')
    const post = button(replies, '发到论坛')
    assert.ok(await page.locator('.tools').evaluate(el => el.scrollWidth <= el.clientWidth))
    const opacity = () => post.evaluate(b => getComputedStyle(b).opacity)
    await page.mouse.move(0, 0)
    if (!hasTouch) {
      assert.equal(await opacity(), '0')
      await replies.hover()
      assert.equal(await opacity(), '1')
      await page.mouse.move(0, 0)
      await button(replies, '复制消息').focus()
    }
    assert.equal(await opacity(), '1')
    if (hasTouch) await post.tap()
    else await post.click()
    await page.waitForURL('**/#forum')
  }
})
