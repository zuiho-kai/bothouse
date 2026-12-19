// Optional: node --test next/test/group-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { readFile } = require('node:fs/promises')
const { after, before, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel: 'chrome', headless: true }) })
after(() => browser?.close())
const button = (root, name) => root.getByRole('button', { name, exact: typeof name === 'string' })

// Keep the real routes, polling loop, queue and SQLite projection. Control only model replies.
async function openHive(t, webToken) {
  const { start } = await import('../start.mjs')
  const calls = []
  const house = await start({
    port: 0, config: { life: false, users: { me: { webToken, models: { Ana: {}, Bo: {} } } } },
    execute(job, config, signal, report) {
      report?.('chat')
      return new Promise((resolve, reject) => {
        calls.push({ job, signal, resolve })
        signal.addEventListener('abort', () => reject(signal.reason), { once: true })
      })
    },
  })
  const page = await browser.newPage({ viewport: { width: 1360, height: 840 }, locale: 'zh-CN',
    permissions: ['clipboard-read', 'clipboard-write'] })
  page.setDefaultTimeout(10_000)
  const errors = []
  page.on('pageerror', e => errors.push(e.message))
  page.on('response', response => {
    if (response.status() >= 400) errors.push(response.status() + ' ' + response.url())
  })
  t.after(async () => {
    await page.close()
    await house.close()
    assert.deepEqual(errors, [])
  })
  if (webToken) {
    const login = await page.request.post(house.url + '/api/login', { data: { token: webToken } })
    assert.ok(login.ok(), await login.text())
  }
  await page.goto(house.url)
  await page.getByRole('navigation', { name: '主导航' }).locator('a[href="#hive"]').click()
  await button(page, '新建群').waitFor()
  const view = page.locator('.bh-group')
  const dialog = page.getByRole('dialog')
  const input = view.getByRole('textbox')
  const log = view.getByRole('log')
  async function send(text) {
    await input.fill(text)
    await button(view, /^(发送|发送并继续)$/).click()
    await log.getByText(text, { exact: true }).waitFor()
  }
  async function run(i) {
    await t.waitFor(() => assert.ok(calls[i]))
    return calls[i]
  }
  async function reply(i, text) {
    const call = await run(i)
    call.resolve(text)
  }
  async function group() {
    const view = new URL(page.url()).hash.slice(1)
    const response = await page.request.get(house.url + '/api/state', { params: { view } })
    assert.ok(response.ok(), await response.text())
    return (await response.json()).hive.groups.find(g => view === 'group/' + g.id)
  }
  return { page, view, dialog, input, log, send, run, reply, calls, group, url: house.url }
}

async function createGroup({ page, dialog, view }, members = ['Ana', 'Bo']) {
  await button(page, '新建群').click()
  for (const name of members) await button(dialog, new RegExp('^' + name)).click()
  await dialog.getByLabel('群名称').fill('周末出行')
  await button(dialog, '创建群聊').click()
  await view.getByRole('heading', { name: '周末出行' }).waitFor()
}

async function fit(page, view, width) {
  await page.setViewportSize({ width, height: width < 400 ? 680 : 840 })
  assert.ok(await view.evaluate(el => [document.documentElement, el, ...el.querySelectorAll('[role=log],dialog[open]')]
    .every(box => box.scrollWidth <= box.clientWidth)), 'horizontal overflow at ' + width)
  for (const control of [view.getByRole('textbox'), button(view, '发送')]) {
    const box = await control.boundingBox()
    assert.ok(box && box.x >= 0 && box.y >= 0 && box.x + box.width <= width &&
      box.y + box.height <= page.viewportSize().height, control + ' outside ' + width)
  }
}

test('a private session keeps its history and the same recipient after ending and continuing', async t => {
  const { page, view, dialog, input, log, send, reply, group } = await openHive(t)
  await button(page, /^Ana · /).click()
  await button(dialog, '打开会话').click()
  await view.waitFor()
  assert.equal(await button(view, /^(大家|任务看板|添加成员|暂停)$/).count(), 0)
  await send('查周日的票')
  await reply(0, '下午有票')
  await log.getByText('下午有票', { exact: true }).waitFor()
  await button(view, '结束会话').click()
  await button(dialog, '确认结束').click()
  await button(view, '继续聊').waitFor()
  const ended = await group()
  assert.equal(ended.session.status, 'ended')
  await page.reload()
  await button(view, '继续聊').click()
  assert.ok(await input.evaluate(el => document.activeElement === el))
  await fit(page, view, 320)
  await send('还有几张')
  await reply(1, '还剩三张')
  await log.getByText('还剩三张').waitFor()
  await button(view, '结束会话').waitFor()
  assert.equal(await button(view, '转为论坛草稿').count(), 0)
  const current = await group()
  assert.equal(current.id, ended.id)
  assert.equal(current.messages.length, 4)
  assert.ok(current.messages.every(m => m.private && m.to !== 'all'))
  assert.deepEqual(current.messages.filter(m => m.from === 'user').map(m => m.wake), [current.members, current.members])
})

test('a group of one targets its only member privately on the first send', async t => {
  const hive = await openHive(t)
  await createGroup(hive, ['Bo'])
  await hive.send('出发时间')
  const first = await hive.group()
  assert.equal(first.messages[0].private, true)
  assert.deepEqual(first.messages[0].wake, first.members)
  await hive.reply(0, '十点')
  await hive.log.getByText('十点').waitFor()
})

test('public notes stay quiet, a named member can relay and private quotes stay private', async t => {
  const hive = await openHive(t)
  const { page, view, log, send, run, calls, group } = hive
  await createGroup(hive)
  await view.getByText(/2 位成员和你 · 1 台设备/).waitFor()
  await button(view, '群成员').click()
  await hive.dialog.getByText(/设置个人访问码/).waitFor()
  assert.equal(await button(hive.dialog, '同步到另一间小屋').count(), 0)
  await button(hive.dialog, '关闭').click()
  await button(view, '暂停').click()
  await send('@Ana 仅做记录')
  assert.deepEqual((await group()).messages[0].wake, [])
  assert.equal(calls.length, 0)
  await button(view, '恢复').waitFor()
  await button(view, 'Ana').click()
  await button(view, '发送并继续').waitFor()
  await send('问 Bo 怎么走')
  await button(view, '暂停').waitFor()
  const ana = await run(0)
  assert.equal(ana.job.model, 'Ana')
  ana.resolve('@Bo：请确认路线')
  const bo = await run(1)
  assert.equal(bo.job.model, 'Bo')
  const reply = '换乘方案\n' + '在南门坐车，北门下车。'.repeat(40) + '终点'
  bo.resolve(reply)
  await button(log, /看原文/).click()
  await button(log, '收起原文').waitFor()
  await button(log, '复制原文').last().click()
  const copied = await page.evaluate(() => navigator.clipboard.readText())
  assert.equal(copied.replaceAll('\r\n', '\n'), reply)
  await button(log, '引用回复').last().click()
  await view.getByLabel('单独传话').check()
  await send('只告诉我票价')
  await hive.reply(2, '五元')
  const answer = log.getByRole('article').filter({ hasText: '五元' })
  await button(answer, '引用回复').click()
  assert.equal(await button(answer, '转为论坛草稿').count(), 0)
  assert.ok(await view.getByLabel('单独传话').isDisabled())
  await button(view, 'Bo').click()
  await send('学生票呢')
  await hive.reply(3, '半价')
  await log.getByText('半价').waitFor()
  const messages = (await group()).messages
  assert.equal(messages.at(-2).replyTo, messages.at(-3).id)
  assert.ok(messages.slice(-4).every(m => m.private))
  await fit(page, view, 375)
})

test('follow a task through pause, revision, a human decision, delivery and export on desktop and mobile', async t => {
  const hive = await openHive(t)
  const { page, view, dialog, log, send, run, calls } = hive
  await createGroup(hive)
  const board = button(view, '任务看板')
  const title = '核对车次'
  const row = button(view, title)
  await button(view, '加一件事').click()
  await dialog.getByLabel('任务名称').fill(title)
  await dialog.getByLabel('具体要求').fill('周六上午')
  await button(dialog, '创建任务').click()
  await row.waitFor()
  await board.click()
  assert.ok(await row.isHidden())
  await send('看板折叠时也能留言')
  assert.equal(await board.getAttribute('aria-expanded'), 'false')
  assert.ok(await row.isHidden())
  await board.click()
  await button(view, '认领').click()
  await button(dialog, '确认认领').click()
  const first = await run(0)
  await row.getByText(/Chat Completions/).waitFor()
  await fit(page, view, 1360)
  await button(view, '暂停').click()
  await button(view, '恢复').waitFor()
  await t.waitFor(() => assert.ok(first.signal.aborted))
  await send('暂停时只留这一句')
  assert.equal(calls.length, 1)
  await row.click()
  await button(dialog, '修改要求').click()
  await dialog.getByLabel('具体要求').fill('改到周日上午')
  await button(dialog, '保存要求').click()
  await button(view, '恢复').click()
  const second = await run(1)
  assert.match(second.job.input.text, /改到周日上午/)
  await row.click()
  await dialog.getByText(/Chat Completions/).waitFor()
  second.resolve('需要决定：二等座还是一等座？')
  await button(dialog, '给出决定').click()
  await dialog.getByRole('textbox').fill('选二等座')
  await button(dialog, '提交').click()
  const last = await run(2)
  assert.match(last.job.input.text, /选二等座/)
  const result = '周日 09:30 出发，二等座。'
  last.resolve(result)
  await row.getByText('待核实').waitFor()
  await row.getByText(result, { exact:true }).waitFor()
  assert.match(await board.innerText(), /1 \/ 1/)
  assert.doesNotMatch(await view.innerText(), /Chat Completions|model-QW5h/)
  for (const theme of ['深色模式', '浅色模式']) {
    await fit(page, view, 1360)
    await button(page, theme).click()
    for (const width of [1360, 768, 375, 320]) await fit(page, view, width)
  }
  await button(log, /完成了「核对车次」/).click()
  await dialog.getByText(result).waitFor()
  await dialog.getByText(/来源 · Ana · 这台电脑/).waitFor()
  assert.ok(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth))
  const download = page.waitForEvent('download')
  await button(dialog, '下载文字回执').click()
  const file = await download
  assert.match(file.suggestedFilename(), /^核对车次-v\d+\.txt$/)
  assert.equal(await readFile(await file.path(), 'utf8'), result)
  await button(dialog, '转为论坛草稿').click()
  await dialog.getByLabel('帖子标题').waitFor()
  assert.equal(await dialog.getByLabel('正文').inputValue(), result)
  assert.match(await dialog.getByLabel(/来源/).inputValue(), /周末出行.*Ana.*这台电脑.*v\d+/)
})

test('the board shows actual current receipts from both members before opening details', async t => {
  const hive = await openHive(t)
  const { page, view, dialog, run } = hive
  await createGroup(hive)
  const rows = [['提取放映时间','周六 19:00'],['提取集合地点','北门大厅']]
  for (const [i, [title, result]] of rows.entries()) {
    await button(view, '加一件事').click()
    await dialog.getByLabel('任务名称').fill(title)
    await dialog.getByLabel('具体要求').fill('请核对后回复，不要照抄本行')
    await dialog.getByLabel('执行成员').selectOption({ index: i + 1 })
    await button(dialog, '创建任务').click()
    const call = await run(i)
    call.resolve(result)
  }
  const board = view.locator('.g-board')
  await board.getByText('2 / 2').waitFor()
  assert.equal(await dialog.count(), 0)
  assert.doesNotMatch(await board.innerText(), /不要照抄本行|已完成|已通过/)
  for (const width of [1360, 375, 320]) {
    await fit(page, view, width)
    for (const [title, result] of rows) {
      const row = button(board, title)
      assert.match(await row.innerText(), /已回执\s*待核实/)
      const receipt = row.getByText(result, { exact: true })
      assert.ok(await receipt.evaluate(node => {
        const area = node.closest('.g-tasks').getBoundingClientRect()
        const text = node.getBoundingClientRect()
        return text.top >= area.top && text.bottom <= area.bottom + 1 && node.scrollWidth <= node.clientWidth
      }), 'receipt should fit on the board at ' + width)
    }
    if (process.env.BH_GROUP_SHOTS) await page.screenshot({ path: process.env.BH_GROUP_SHOTS + '/delivery-' + width + '.png' })
  }
})

test('a follow-up keeps earlier results and reassignment interrupts the superseded attempt', async t => {
  const hive = await openHive(t)
  const { view, dialog, run } = hive
  await createGroup(hive)
  await button(view, '加一件事').click()
  await dialog.getByLabel('任务名称').fill('安排接站')
  await dialog.getByLabel('执行成员').selectOption({ index: 1 })
  await button(dialog, '创建任务').click()
  const row = button(view, '安排接站')
  const first = await run(0)
  first.resolve('在南门见')
  await row.getByText('在南门见').waitFor()
  await row.click()
  await button(dialog, '补一句').click()
  await dialog.getByRole('textbox').fill('改成北门')
  await button(dialog, '提交').click()
  const previous = await run(1)
  assert.match(previous.job.input.text, /改成北门/)
  await row.getByText('在南门见').waitFor({ state: 'hidden' })
  assert.doesNotMatch(await row.innerText(), /待核实/)
  await row.click()
  await button(dialog, '转派').click()
  await button(dialog, '确认转派').click()
  const current = await run(2)
  assert.ok(previous.signal.aborted)
  assert.equal(current.job.model, 'Bo')
  assert.match(current.job.input.text, /改成北门/)
  current.resolve('在北门见')
  await row.getByText('在北门见').waitFor()
  assert.doesNotMatch(await row.innerText(), /在南门见/)
  await row.click()
  await dialog.getByText('历史回执 · v1').waitFor()
  await dialog.getByText('在南门见').waitFor()
  await dialog.getByText('交付回执 · v3').waitFor()
  await dialog.getByText('在北门见').waitFor()
})

test('the receiving node lets the owner read a mirrored task without inviting, replying or dispatching', async t => {
  const source = await openHive(t, 'synthetic-origin-browser')
  const token = 'synthetic-mirror-browser'
  const mirror = await openHive(t, token)
  await createGroup(source)
  await source.send('在北门等车')
  await button(source.view, '加一件事').click()
  await source.dialog.getByLabel('任务名称').fill('核对站名')
  await button(source.dialog, '创建任务').click()
  await button(source.view, '核对站名').waitFor()
  const { view, dialog } = source
  await button(view, '群成员').click()
  await button(dialog, '同步到另一间小屋').click()
  await dialog.getByText(/周末出行/).waitFor()
  await dialog.getByLabel('目标小屋地址').fill('http://example.invalid:4876')
  const code = dialog.getByLabel('对端个人访问码')
  await code.fill(token)
  await button(dialog, '确认同步').click()
  await dialog.getByRole('alert').filter({ hasText: /本机/ }).waitFor()
  await dialog.getByLabel('目标小屋地址').fill(mirror.url)
  await code.fill(token)
  await button(dialog, '确认同步').click()
  await dialog.getByText(/已同步 3 条记录/).waitFor()
  assert.doesNotMatch(await view.innerText(), new RegExp(token))
  await button(dialog, '关闭').click()
  await button(view, '群成员').click()
  await button(dialog, '同步到另一间小屋').click()
  assert.equal(await code.inputValue(), '')
  await dialog.getByLabel('目标小屋地址').fill(mirror.url)
  await code.fill(token)
  await button(dialog, '确认同步').click()
  await dialog.getByText(/已同步 0 条记录/).waitFor()
  await button(dialog, '关闭').click()
  await button(mirror.page, /^周末出行/).click()
  await mirror.log.getByText('在北门等车').waitFor()
  await mirror.view.getByText(/镜像群仅供查看/).waitFor()
  assert.ok(await mirror.input.isHidden())
  assert.doesNotMatch(await mirror.view.innerText(), /这台电脑/)
  assert.equal(await button(mirror.view, /^(转为论坛草稿|引用回复|暂停|认领|加一件事|添加成员)$/).count(), 0)
  await button(mirror.view, '核对站名').click()
  await mirror.dialog.getByText('待认领').waitFor()
  assert.equal(await button(mirror.dialog, /^(认领|补一句|修改要求|转派)$/).count(), 0)
  assert.equal(mirror.calls.length, 0)
  await button(view, 'Ana').click()
  await view.getByLabel('单独传话').check()
  await source.send('只发给 Ana')
  await button(view, '群成员').click()
  await dialog.getByText(/含有私聊/).waitFor()
  assert.equal(await button(dialog, '同步到另一间小屋').count(), 0)
})
