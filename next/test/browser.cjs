// Optional: node --test next/test/browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { after, before, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => {
  browser = await chromium.launch({ channel: 'chrome', headless: true })
})
after(() => browser?.close())

const button = (root, name) => root.getByRole('button', { name, exact: typeof name === 'string' })
const editor = page => page.getByRole('textbox', { name: '消息', exact: true })
const replies = page => page.getByRole('log').locator('article.assistant')

async function workspace(t, width = 1360) {
  const { start } = await import('../start.mjs')
  const house = await start({ port: 0, config: { life: false } })
  const context = await browser.newContext({ viewport: { width, height: 820 }, locale: 'zh-CN' })
  context.setDefaultTimeout(10_000)
  const errors = []
  context.on('page', page => page.on('pageerror', error => errors.push(error.message)))
  context.on('response', response => {
    if (response.status() >= 400) errors.push(response.status() + ' ' + response.url())
  })
  t.after(async () => {
    // Stop both windows' polling before closing the in-memory service.
    await context.close()
    await house.close()
    assert.deepEqual(errors, [])
  })
  return { page: await context.newPage(), url: house.url }
}

async function navigate(page, route) {
  const nav = page.getByRole('navigation', { name: '主导航' })
  if (!await nav.isVisible()) await button(page, '主菜单').click()
  await nav.locator('a[href="#' + route + '"]').click()
}

async function send(page, text, expected) {
  await editor(page).fill(text)
  await button(page, '发送').click()
  const reply = replies(page).last()
  await reply.locator('p').filter({ hasText: expected }).waitFor()
  return reply
}

async function inViewport(page, control) {
  const box = await control.boundingBox()
  const { width, height } = page.viewportSize()
  assert.ok(box && box.x >= 0 && box.y >= 0 && box.x + box.width <= width && box.y + box.height <= height,
    control + ' outside ' + width + '×' + height + ' at ' + JSON.stringify(box))
}

test('15 queued tasks stay scrollable and can be opened and cancelled from a narrow screen', async t => {
  const { page, url } = await workspace(t)
  const readyAt = Date.now() + 3_600_000
  for (let i = 1; i <= 15; i++) {
    const response = await page.request.post(url + '/api/jobs', {
      data: { role: 'yu', kind: 'reminder', text: '校对第 ' + i + ' 页', readyAt },
    })
    assert.ok(response.ok(), 'scheduling task ' + i + ' returned ' + response.status())
  }
  await page.goto(url)
  await editor(page).waitFor()
  await navigate(page, 'jobs')
  const tasks = button(page, /校对第 \d+ 页/)
  await tasks.nth(14).waitFor()
  assert.equal(await tasks.count(), 15)
  for (const width of [1360, 960, 860, 390, 320]) {
    await page.setViewportSize({ width, height: width <= 390 ? 680 : 820 })
    assert.ok(await page.locator('#surface').evaluate(surface =>
      document.documentElement.scrollWidth <= innerWidth && surface.scrollWidth <= surface.clientWidth),
    'overflow at ' + width)
    assert.ok(await tasks.first().evaluate(row => row.parentElement.scrollHeight > row.parentElement.clientHeight),
      'task list is not independently scrollable at ' + width)
  }
  const last = tasks.last()
  const title = await last.locator('strong').innerText()
  await last.click()
  const detail = page.getByRole('article')
  await detail.getByRole('heading', { name: title, exact: true }).waitFor()
  await inViewport(page, button(detail, '取消任务'))
  await button(detail, '取消任务').click()
  await button(page.getByRole('dialog'), '确认取消').click()
  await detail.getByText('已取消', { exact: true }).waitFor()

  await navigate(page, 'home')
  await editor(page).waitFor()
  await inViewport(page, editor(page))
  await inViewport(page, button(page, '发送'))
  await send(page, '你好', /小夏/)
  await inViewport(page, button(page, '发送'))
})

test('a saved note is cited in chat and its citation returns to the source', async t => {
  const { page, url } = await workspace(t)
  await page.goto(url)
  await editor(page).waitFor()
  await navigate(page, 'library')
  await button(page, '新建笔记').click()
  const dialog = page.getByRole('dialog')
  const line = '星湖项目请到松林厅 27 号柜登记。'
  await dialog.getByLabel('资料名称').fill('交付手册')
  await dialog.getByLabel('自动查证的主题').fill('星湖')
  await dialog.getByLabel('正文').fill('# 登记地点\n' + line)
  await button(dialog, '保存到知识库').click()
  await button(page, '查原文').click()
  const reply = replies(page).last()
  await reply.getByText(line).waitFor()
  await button(reply, /交付手册\.md 第 2 行/).click()
  await page.getByRole('heading', { name: '交付手册.md' }).waitFor()
  await page.getByText(line, { exact: true }).waitFor()
})

test('a newly added role recalls a shared record while a nonparticipant cannot', async t => {
  const { page, url } = await workspace(t)
  await page.goto(url)
  await button(page, '添加角色').click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('名字', { exact: true }).fill('青禾')
  await dialog.getByLabel('角色设定', { exact: true }).fill('负责展览设计')
  await button(dialog, '添加并开始对话').click()
  await page.getByRole('log').getByText('负责展览设计').waitFor()
  await navigate(page, 'space')
  await button(page, '新建共同记录').click()
  const note = '秋季展览的主色确定为雾蓝。'
  await dialog.getByRole('textbox').fill(note)
  await dialog.getByRole('checkbox', { name: '小夏' }).uncheck()
  await dialog.getByRole('checkbox', { name: '小雨' }).check()
  assert.ok(await dialog.getByRole('checkbox', { name: '青禾' }).isChecked())
  await button(dialog, '保存记录').click()
  await page.locator('.activity').getByText(note, { exact: true }).click()
  await button(dialog, '和青禾对话').click()
  const roles = page.getByRole('navigation', { name: '角色会话' })
  await roles.getByRole('button', { name: '青禾', pressed: true }).waitFor()
  await send(page, '最近我们有什么共同记录？', note)
  await button(roles, '小雨').click()
  await roles.getByRole('button', { name: '小雨', pressed: true }).waitFor()
  await send(page, '/小屋', note)
  await button(roles, '小夏').click()
  await roles.getByRole('button', { name: '小夏', pressed: true }).waitFor()
  const reply = await send(page, '/小屋', '还没有我的活动记录')
  assert.equal((await reply.innerText()).includes(note), false)
})

test('a preference sent from the workbench can be corrected in the desktop assistant and recalled in chat', async t => {
  const { page, url } = await workspace(t, 390)
  await page.goto(url)
  await send(page, '以后晚上喝咖啡', /晚上饮品选咖啡/)
  const opened = page.waitForEvent('popup')
  await button(page, '打开桌面助手').click()
  const pet = await opened
  await replies(pet).last().getByText(/晚上饮品选咖啡/).waitFor()
  await send(pet, '改成绿茶', /晚上饮品选绿茶/)
  await page.bringToFront()
  await replies(page).last().getByText(/晚上饮品选绿茶/).waitFor()
  const reply = await send(page, '晚上喝什么？', /晚上饮品 · 绿茶/)
  assert.doesNotMatch(await reply.innerText(), /咖啡/)
  await replies(pet).last().getByText(/晚上饮品 · 绿茶/).waitFor()
  await button(reply, /晚上饮品 v\d+/).click()
  await page.getByRole('article').getByText('绿茶', { exact: true }).waitFor()
})
