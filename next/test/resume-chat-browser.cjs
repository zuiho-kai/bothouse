// node --test next/test/resume-chat-browser.cjs with Playwright and Chrome.
const assert = require('node:assert/strict')
const { after, before, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel: 'chrome' }) })
after(() => browser?.close())
const button = (root, name) => root.getByRole('button', { name, exact: true })
const brief = '帮我在家里的电脑上把发票整理成报销单，在后台做，做好了喊我一声。'

async function setup(t, options, me = {}) {
  const { start } = await import('../start.mjs')
  const house = await start({ port: 0, config: { life: false, users: { me } }, generate: assert.fail, fetchImpl: assert.fail })
  const page = await browser.newPage({ locale: 'zh-CN', ...options })
  t.after(async () => { await page.close(); await house.close() })
  page.setDefaultTimeout(10_000)
  const editor = page.getByLabel('消息', { exact: true })
  const replies = page.locator('#messages article.assistant')
  const sent = []
  page.on('request', r => { if (r.url() === house.url + '/api/chat') sent.push(r.postDataJSON().text) })
  await page.goto(house.url)
  await editor.waitFor()
  async function send(text) {
    const next = replies.nth(sent.length)
    await editor.fill(text)
    await button(page, '发送').click()
    await next.waitFor()
  }
  const jobs = async () => (await (await page.request.get(house.url + '/api/state?view=desk')).json()).jobs
  return { page, editor, replies, send, sent, jobs }
}

test('local tools offer model setup and restore only the chosen question without sending or replacing drafts', async t => {
  const { page, editor, replies, send, sent } = await setup(t)
  const connect = button(page.locator('#composer'), '接入模型')
  assert.ok(await page.getByLabel('聊天模型', { exact: true }).isHidden(), 'no single-option model picker')
  await connect.click()
  await page.waitForURL('**/#engines')
  await page.goBack()
  const original = '推荐三道家常菜'
  await send(original)
  await send(brief)
  await page.reload()
  await replies.nth(1).waitFor()
  assert.ok(await connect.isVisible())
  assert.equal(await replies.locator('details.proof').count(), 0)
  assert.equal(await button(replies.nth(1), '选择执行设备').count(), 0)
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
  assert.equal(await page.getByLabel('带入的问题').locator('p').textContent(), brief)
  assert.deepEqual(sent, [original, brief])
  assert.ok(await button(replies.nth(1), '模型与设备').isVisible(), 'an unavailable model should lead to setup')
  await button(replies.nth(1), '模型与设备').click()
  await page.waitForURL('**/#engines')
})

test('an unmatched device can be reassigned in the existing form without sending the chat draft', async t => {
  const devices = {
    desk: { token: crypto.randomUUID(), name: '书房', models: ['writer', 'tools/editor'] },
    lab: { token: crypto.randomUUID(), name: '工作室', models: ['writer', 'reviewer'] },
  }
  const { page, editor, replies, send, sent, jobs } = await setup(t, {}, { devices, legacyIntake:true, defaultModel: 'desk/tools/editor' })
  await send(brief)
  const retry = button(replies, '选择执行设备')
  assert.ok(await retry.isVisible(), 'the unassigned reply must open device selection')
  const dialog = page.getByRole('dialog')
  const device = dialog.getByLabel('执行设备')
  const text = dialog.getByLabel('内容', { exact: true })
  const model = name => dialog.getByRole('checkbox', { name, exact: true })
  await retry.click()
  assert.equal(await device.inputValue(), 'desk')
  assert.equal(await dialog.getByLabel('想做什么').inputValue(), 'model')
  assert.ok(await model('tools/editor').isChecked(), 'keep the full model name on the selected device')
  assert.equal(await text.inputValue(), brief)
  await text.fill('取消这一版')
  await button(dialog, '关闭').click()
  assert.equal(await editor.inputValue(), '')
  assert.deepEqual(await jobs(), [])

  const draft = '等会儿要问的另一件事'
  const revised = '按交通和餐饮两类整理报销单'
  await page.getByLabel('聊天模型', { exact: true }).selectOption('')
  await editor.fill(draft)
  await retry.click()
  assert.equal(await text.inputValue(), brief)
  await device.selectOption('lab')
  await model('writer').uncheck()
  await model('reviewer').check()
  await text.fill(revised)
  assert.deepEqual(await jobs(), [])
  await button(dialog, '开始 · 1 次调用').click()
  await page.locator('article.detail').getByText(revised, { exact: true }).first().waitFor()
  const queued = await jobs()
  assert.deepEqual(queued.map(j => [j.role, j.device, j.model, j.input.text]), [['claude', 'lab', 'reviewer', revised]])
  assert.deepEqual(sent, [brief])
  await page.goBack()
  await editor.waitFor()
  assert.equal(await editor.inputValue(), draft)
  assert.equal(await page.inputValue('#model'), '')

  await page.selectOption('#model', 'desk/writer')
  await button(page, '交给后台').click()
  assert.equal(await text.inputValue(), draft)
  await button(dialog, '开始 · 1 次调用').click()
  await page.locator('article.detail').getByText(draft, { exact: true }).first().waitFor()
  await page.goBack()
  await editor.waitFor()
  assert.equal(await editor.inputValue(), '')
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
