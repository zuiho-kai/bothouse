// Optional: node --test next/test/hive-browser.cjs with Playwright and local Chrome.
// Exercise the real web UI, API, queue and event history. Only model execution is controlled.
const assert = require('node:assert/strict')
const { before, after, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel:'chrome', headless:true }) })
after(() => browser?.close())

const button = (root, name) => root.getByRole('button', { name, exact:typeof name === 'string' })
async function workspace(t, me = {}, execute) {
  const { start } = await import('../start.mjs')
  const service = await start({ port:0, config:{ life:false, users:{ me } }, execute })
  const page = await browser.newPage({ locale:'zh-CN', viewport:{ width:1360, height:860 } })
  const errors = []
  page.on('pageerror', e => errors.push(e.message))
  page.on('response', response => {
    if (response.status() >= 400) errors.push(response.url() + ' ' + response.status())
  })
  t.after(async () => {
    await page.close()
    await service.close()
    assert.deepEqual(errors, [])
  })
  page.setDefaultTimeout(15000)
  await page.goto(service.url + '/#hive')
  await page.locator('.hv-board').waitFor()
  const state = async () => (await (await page.request.get(service.url + '/api/state?view=hive')).json()).hive
  return { page, state }
}

async function fit(page, width) {
  await page.setViewportSize({ width, height:width>400 ? 860 : 740 })
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))))
  assert.ok(await page.locator('.bh-hive').evaluate(root =>
    document.documentElement.scrollWidth <= innerWidth && root.scrollWidth <= root.clientWidth &&
    root.querySelector('.hv-board').clientWidth === root.querySelector('.hv-map').clientWidth &&
    root.querySelector('.hv-tile').getBoundingClientRect().width >= 42), 'hive layout at ' + width)
}

test('first visit offers a model, and file inventory is limited to ordinary group chat', async t => {
  const { page } = await workspace(t)
  const setup = button(page, '接入模型')
  await setup.waitFor()
  for (const width of [1360, 960, 390, 320]) await fit(page, width)
  await button(page, '深色模式').click()
  assert.equal(await page.locator('html').getAttribute('data-theme'), 'dark')
  await button(page, '新建群').click()
  const dialog = page.getByRole('dialog')
  const files = button(dialog, /文件清单/)
  await files.click()
  assert.equal(await files.getAttribute('aria-pressed'), 'true')
  for (const mode of ['写作与审阅', '独立提案', '分工协作']) {
    await button(dialog, new RegExp(mode)).click()
    assert.equal(await files.count(), 0)
    await dialog.getByText(/至少需要两位/).waitFor()
  }
  await button(dialog, /^群聊/).click()
  assert.equal(await files.getAttribute('aria-pressed'), 'false')
  await page.keyboard.press('Escape')
  await setup.click()
  await page.waitForURL('**/#engines')
  await page.locator('.eng-layout').waitFor()
})

test('private sessions expose real tool state, stop individually or together and resume the same history', async t => {
  const calls = []
  const { page, state } = await workspace(t, { models:{ claude:{}, codex:{} } }, (job, config, signal, report) => {
    report(job.model==='claude' ? 'read' : 'codex')
    return new Promise((resolve, reject) => {
      calls.push({ signal, resolve })
      signal.addEventListener('abort', () => reject(signal.reason), { once:true })
    })
  })
  const sessions = page.locator('.hv-sessions')
  const dialog = page.getByRole('dialog')
  const back = () => button(page, '返回蜂巢').click()
  const open = async (name,text) => {
    await button(page.locator('.hv-map'), new RegExp(name)).click()
    if (text) {
      await dialog.getByRole('textbox').fill(text)
      await button(dialog, '传话').click()
    } else await button(dialog, '打开会话').click()
    await page.waitForURL('**/#group/*')
    return page.url()
  }

  await open('Codex')
  assert.equal(calls.length, 0)
  await back()
  const first = await open('Claude Code','核对指标')
  await back()
  await page.locator('.hv-tool').filter({ hasText:'Read' }).waitFor()
  await sessions.getByText('工作中', { exact:true }).waitFor()
  assert.equal((await state()).sessions.length, 2)
  assert.equal(await page.locator('.hv-group').count(), 0)
  await fit(page, 390)
  await button(page, '深色模式').click()
  await fit(page, 320)
  await button(sessions, '结束与Claude Code的会话').click()
  await button(dialog, '取消').click()
  assert.equal(calls[0].signal.aborted, false)
  await button(sessions, '结束与Claude Code的会话').click()
  await button(dialog, '确认结束').click()
  await button(sessions, /查看已结束会话/).click()
  assert.equal(calls[0].signal.aborted, true)
  assert.equal(await page.locator('.hv-tool').count(), 0)
  assert.equal((await state()).sessions.filter(s=>s.status==='idle').length, 1)
  await button(sessions, '打开与Claude Code的会话').click()
  await page.waitForURL(first)
  await page.getByText('核对指标', { exact:true }).first().waitFor()
  assert.equal(calls.length, 1)
  await page.getByRole('textbox', {name:'私聊消息'}).fill('继续核对')
  await button(page, '发送').click()
  await back()
  await sessions.getByText('工作中', { exact:true }).waitFor()
  assert.equal(calls.length, 2)
  assert.equal((await state()).sessions.length, 2)
  calls[1].resolve('核对完成')
  await sessions.getByText(/核对完成/).waitFor()
  await button(sessions, /自动结束已关闭|空闲.*分钟结束/).click()
  await dialog.getByRole('spinbutton').fill('17')
  await button(dialog, '保存设置').click()
  await button(sessions, '空闲 17 分钟结束').waitFor()
  assert.equal((await state()).idleMinutes, 17)
  await button(sessions, '空闲 17 分钟结束').click()
  await dialog.getByRole('spinbutton').fill('0')
  await button(dialog, '保存设置').click()
  await button(sessions, '自动结束已关闭').waitFor()
  await open('Codex','等待取消')
  await back()
  await sessions.getByText('工作中', { exact:true }).waitFor()
  await button(sessions, '全部结束').click()
  await dialog.getByText(/协作群不受影响/).waitFor()
  await button(dialog, '确认结束').click()
  await button(sessions, /查看已结束会话（2）/).waitFor()
  const hive = await state()
  assert.equal(hive.idleMinutes, 0)
  assert.ok(hive.sessions.every(s=>s.status==='ended'))
  assert.ok(calls[2].signal.aborted)
  assert.ok(hive.groups.some(g=>g.messages.some(m=>m.text==='核对完成')))
})

test('offline work remains queued, group errors identify the actual blocker, and ending sessions leaves groups intact', async t => {
  const me = { models:{ Ana:{}, Bo:{} }, devices:{ desk:{ models:['Remote'],token:'synthetic-hive-browser-device' } } }
  const { page, state } = await workspace(t, me, async () => { throw new Error('样例数据缺少日期列') })
  const dialog = page.getByRole('dialog')
  await button(page.locator('.hv-map'), /Remote/).click()
  await dialog.getByRole('textbox').fill('等待设备接单')
  await button(dialog, '传话').click()
  await button(page, '返回蜂巢').click()
  const sessions = page.locator('.hv-sessions')
  await sessions.getByText('等待领取').waitFor()
  assert.equal(await page.locator('.hv-tool').count(), 0)

  await button(page, '新建群').click()
  await button(dialog, /写作与审阅/).click()
  await dialog.locator('textarea').fill('审阅日期表')
  await button(dialog, /Ana/).click()
  await button(dialog, /Bo/).click()
  await dialog.getByLabel('初稿作者').selectOption({label:'Ana · 这台电脑'})
  await button(dialog, '创建并开始').click()
  await button(page, '返回蜂巢').click()
  const group = page.locator('.hv-group')
  await group.getByText(/样例数据缺少日期列/).waitFor()
  await button(page, '卡点 1').click()
  await page.locator('.hv-feed .hv-event').getByText(/样例数据缺少日期列/).waitFor()
  await button(sessions, '全部结束').click()
  await button(dialog, '确认结束').click()
  await button(sessions, /查看已结束会话/).waitFor()
  const hive = await state()
  assert.equal(hive.sessions[0].status, 'ended')
  const review = hive.groups.find(g=>g.mode==='review')
  assert.equal(review.tasks[0].status, 'failed')
  assert.ok(review.members.every(id=>!id.startsWith('files-')))
  await group.click()
  await page.waitForURL('**/#group/' + review.id)
})
