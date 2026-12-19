// Optional: node --test next/test/browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { join } = require('node:path')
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

async function workspace(t, width = 1360, { me = {}, ...adapters } = {}) {
  const { start } = await import('../start.mjs')
  const house = await start({ port: 0, config: { life: false, users: { me } }, ...adapters })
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
  await reply.locator(':scope > p, .body > p').filter({ hasText: expected }).waitFor()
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
      data: { role: 'gpt', kind: 'reminder', text: '校对第 ' + i + ' 页', readyAt },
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
    // The media query moves both desktop controls after the viewport changes.
    await page.locator(width <= 760 ? '#mobileTools #openStage' : '#toolbar #openStage').waitFor({ state: 'attached' })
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
  await send(page, '你好', /Claude/)
  await inViewport(page, button(page, '发送'))
})

test('editing a queued member from the desk changes only the duty and keeps one copy of the shared brief', async t => {
  const me = { devices:{ desk:{ models:['draft','check'], token:'synthetic-desk-browser' } } }
  const { page, url } = await workspace(t, 1360, { me })
  await page.goto(url)
  await button(page, '多模型分工').click()
  const dialog = page.getByRole('dialog')
  const goal = '周六 19:00 在一楼大厅试映。答一句话。'
  await dialog.getByLabel('内容', { exact:true }).fill(goal)
  await dialog.getByLabel('desk/draft 的分工').fill('只写时间')
  await dialog.getByLabel('desk/check 的分工').fill('只写地点')
  await dialog.getByLabel('最后由谁汇总').selectOption('desk/draft')
  await button(dialog,'开始 · 3 次派发').click()
  await dialog.waitFor({state:'hidden'})
  await navigate(page,'jobs')
  await button(page,/只写时间/).click()
  await button(page,'修改要求').click()
  const duty = dialog.getByLabel('本次分工')
  assert.equal(await duty.inputValue(),'只写时间')
  await duty.fill('只写几点')
  await button(dialog,'重新安排').click()
  const detail = page.getByRole('article')
  await detail.getByRole('heading',{name:'只写几点'}).waitFor()
  const task = await detail.locator('pre').innerText()
  assert.equal(task.split(goal).length,2)
  assert.ok(task.endsWith('只写几点'))
  assert.doesNotMatch(task,/只写时间|只写地点/)
  await button(page,/只写地点/).click()
  assert.ok((await detail.locator('pre').innerText()).endsWith('只写地点'))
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
  await reply.locator('.body > p').filter({ hasText: line }).waitFor()
  await button(reply, /交付手册\.md 第 2 行/).click()
  await page.getByRole('heading', { name: '交付手册.md' }).waitFor()
  assert.equal(await page.locator('#page [data-line="2"].hit').innerText(), line)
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
  await dialog.getByRole('checkbox', { name: 'Claude' }).uncheck()
  await dialog.getByRole('checkbox', { name: 'GPT' }).check()
  assert.ok(await dialog.getByRole('checkbox', { name: '青禾' }).isChecked())
  await button(dialog, '保存记录').click()
  await page.locator('.activity').getByText(note, { exact: true }).click()
  await button(dialog, '和青禾对话').click()
  const roles = page.getByRole('navigation', { name: '角色会话' })
  await roles.getByRole('button', { name: '青禾', pressed: true }).waitFor()
  await send(page, '最近我们有什么共同记录？', note)
  await button(roles, 'GPT').click()
  await roles.getByRole('button', { name: 'GPT', pressed: true }).waitFor()
  await send(page, '/小屋', note)
  await button(roles, 'Claude').click()
  await roles.getByRole('button', { name: 'Claude', pressed: true }).waitFor()
  const reply = await send(page, '/小屋', '还没有我的活动记录')
  assert.equal((await reply.innerText()).includes(note), false)
})

test('a preference sent from the workbench can be corrected in the desktop assistant and recalled in chat', async t => {
  const { page, url } = await workspace(t, 390)
  await page.goto(url)
  await send(page, '以后晚上喝咖啡', /晚上饮品选咖啡/)
  await button(page, '主菜单').click()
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

test('a person can click either figure and import a PNG resident without losing their seat on mobile', async t => {
  const { page, url } = await workspace(t, 320)
  await page.goto(url + '/#space')
  const studio = page.locator('.studio')
  await studio.waitFor()
  for (const [value, file] of [['day','day.webp'],['night','studio.webp']]) {
    await studio.getByLabel('房间光线').selectOption(value)
    const image = studio.locator(':scope > img')
    assert.equal(await image.getAttribute('src'), '/art/' + file)
    assert.equal(await image.evaluate(async img=>{await img.decode();return img.naturalWidth}),2160)
  }
  const dialog = page.getByRole('dialog')
  await button(page.locator('.people-list'), '添加角色').click()
  await dialog.getByLabel(/从角色卡导入/).setInputFiles(join(__dirname, '../examples/遥川.png'))
  await dialog.locator('canvas').waitFor()
  assert.equal(await dialog.getByLabel('名字').inputValue(), '遥川')
  assert.match(await dialog.getByLabel('角色设定').inputValue(), /音乐人/)
  assert.ok(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth))
  await button(dialog, '加入共居空间').click()
  await button(studio, '和遥川对话').waitFor()
  for (const name of ['向阳', '阿树']) {
    await button(page.locator('.people-list'), '添加角色').click()
    await dialog.getByLabel('名字').fill(name)
    await dialog.getByLabel('角色设定').fill('喜欢沿河散步')
    await button(dialog, '加入共居空间').click()
    await button(studio, '和' + name + '对话').waitFor()
  }
  const selected = page.locator('.residents [aria-pressed=true]')
  assert.match(await selected.innerText(), /阿树/)
  assert.ok(await selected.evaluate(item => item.getBoundingClientRect().bottom <= item.parentElement.getBoundingClientRect().bottom + 1))
  await page.locator('.residents').getByText('遥川', { exact: true }).click()
  await button(studio, '和遥川对话').waitFor()
  for (const [width, name, x, y] of [[320,'Claude',.26,.49],[910,'GPT',.71,.58],[1440,'Claude',.26,.49]]) {
    await page.setViewportSize({ width, height: 820 })
    const seats = await studio.locator('.seat').evaluateAll(nodes => nodes.map(node=>node.getBoundingClientRect().toJSON()))
    assert.equal(seats.length, 4)
    for (const [i, a] of seats.entries()) for (const b of seats.slice(i+1))
      assert.ok(a.right<=b.left || b.right<=a.left || a.bottom<=b.top || b.bottom<=a.top, 'overlapping names at ' + width)
    const box = await studio.boundingBox()
    await page.mouse.click(box.x + x * box.width, box.y + y * box.height)
    await page.getByRole('log').getByRole('heading', { name }).waitFor()
    await navigate(page, 'space')
    await studio.waitFor()
  }
  await page.locator('.residents').getByText('遥川', { exact: true }).click()
  await button(studio, '和遥川对话').click()
  await page.getByRole('log').getByText(/独立音乐人/).waitFor()
})

test('continuing a discussion preserves the decision, leaves room for a new question and warns about excerpts', async t => {
  const calls = []
  const { page, url } = await workspace(t, 320, {
    me: { models: { first: {}, second: {} } },
    execute(job) {
      calls.push(job)
      return '建议去海边。' + '看天气。'.repeat(calls.length <= 2 ? 46 : 280) + '最终建议取消。'
    },
  })
  await page.goto(url + '/#space')
  const dialog = page.getByRole('dialog')
  await button(page, '一起聊').click()
  const topic = '周末出行方案\n仅讨论，不代表同意预订。'
  await dialog.getByLabel('话题').fill(topic)
  await dialog.locator('.invite-list select').nth(1).selectOption('second')
  assert.ok(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth))
  await button(dialog, '邀请 · 2 次调用').click()
  const round = page.locator('.discussion').first()
  await button(round,'写入共同记录').click()
  const note = await dialog.getByLabel('发生了什么？').inputValue()
  assert.ok(note.startsWith(topic))
  assert.equal(note.match(/最终建议取消/g).length, 2)
  await button(dialog,'保存记录').click()
  await button(round,'接着聊').click()
  assert.equal(await dialog.getByLabel(/上一轮内容/).inputValue(), note)
  await dialog.getByLabel('话题').fill('改去图书馆可以吗？')
  await button(dialog,'邀请 · 2 次调用').click()
  await round.getByText('改去图书馆可以吗？', { exact:true }).waitFor()
  await button(round,'接着聊').click()
  await dialog.getByText(/超过 1200 字/).waitFor()
  const prior = await dialog.getByLabel(/上一轮内容/).inputValue()
  assert.ok(prior.length <= 1200)
  assert.equal(prior.match(/最终建议取消/g).length,2)
  assert.doesNotMatch(prior,/同意预订/)
  assert.equal(await dialog.getByLabel('话题').inputValue(),'')
  await button(dialog,'关闭').click()
  await button(round,'写入共同记录').click()
  await dialog.getByText(/超过 800 字/).waitFor()
  assert.equal(calls.length,4)
  assert.ok(calls.slice(2).every(j=>j.input.text.includes(note)))
  const { messages } = await (await page.request.get(url + '/api/state')).json()
  assert.equal(messages.length,0)
})

test('an explicit page model choice can send unmodified text and can revert to local tools', async t => {
  const calls = []
  const { page, url } = await workspace(t, 1280, {
    me: { models: { writer: {} } },
    generate(_, input) { calls.push(input); return '只接收了原文' },
  })
  await page.goto(url)
  await page.locator('#settingsButton').click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('当前页面的聊天模型').selectOption({ label: 'writer · 直达' })
  await button(dialog, '完成').click()
  await send(page, '半小时后提醒我回电话', '只接收了原文')
  assert.equal(calls.length,1)
  assert.equal(calls[0].persona, undefined)
  await page.getByLabel('聊天模型', {exact:true}).selectOption('')
  const proposal = await send(page, '半小时后提醒我回电话', /尚未设置提醒/)
  await button(proposal,'确认设置提醒').click()
  await replies(page).last().getByText(/提醒你「回电话」/).waitFor()
  const edit = await send(page, '改成一分钟后提醒我开窗', /原任务未修改/)
  await button(edit,'确认修改').click()
  await replies(page).last().getByText(/第 2 版.*开窗/).waitFor()
  await send(page, '取消刚才的开窗提醒', /已取消/)
  await navigate(page, 'jobs')
  await page.getByRole('article').getByText('已取消', {exact:true}).waitFor()
  await button(page,'历史版本').click()
  await button(dialog,/v1 .*回电话/).click()
  await dialog.getByRole('heading',{name:'任务记录 · v1'}).waitFor()
  assert.equal(calls.length,1)
})
