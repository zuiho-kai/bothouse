// Optional: node --test next/test/group-link-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { test } = require('node:test')
const { chromium } = require('playwright')

test('group links find the requested task once, keep history and surface pending work on small screens', async t => {
  const { start } = await import('../start.mjs')
  const house = await start({
    port: 0, config: { life: false, users: { me: { models: { Ana: {}, Bo: {}, Kai: {} } } } },
    async execute(job) {
      if (job.model === 'Kai') throw new Error('暂时无法查询列车时刻')
      return job.model === 'Ana' ? '需要决定：在南门还是北门集合？' : '周末票价 60 元。'
    },
  })
  let browser
  t.after(async () => {
    await browser?.close()
    await house.close()
  })
  browser = await chromium.launch({ channel: 'chrome', headless: true })
  const page = await browser.newPage({ viewport: { width: 375, height: 720 }, locale: 'zh-CN' })
  page.setDefaultTimeout(10_000)
  const errors = []
  page.on('pageerror', e => errors.push(e.message))
  const state = async view => (await page.request.get(house.url + '/api/state', { params: { view } })).json()
  async function act(payload) {
    const response = await page.request.post(house.url + '/api/hive', {
      data: { role: 'claude', requestId: crypto.randomUUID(), ...payload },
    })
    assert.ok(response.ok(), await response.text())
    return response.json()
  }
  const { agents } = (await state('hive')).hive
  const members = ['Ana', 'Bo', 'Kai'].map(name => agents.find(agent => agent.name === name).id)
  const { id } = await act({ op: 'create', title: '周末看海', members })
  const url = house.url + '/#group/' + id
  const pending = '出行 / 集合%23?#'
  const titles = ['核实票价', '先找日落角度', '询问住宿时间', '安排接送计划', '核对出行集合点']
  await act({ op: 'task', id, taskId: 'price', title: titles[0], assignee: members[1] })
  for (const title of titles.slice(1, -1)) await act({ op: 'task', id, title })
  await act({ op: 'task', id, taskId: pending, title: titles.at(-1), assignee: members[0] })
  await t.waitFor(async () => {
    const group = (await state('group/' + id)).hive.groups.find(g => g.id === id)
    assert.deepEqual(group.tasks.map(task => task.status), ['done', 'open', 'open', 'open', 'waiting'])
  })

  const view = page.locator('.bh-group')
  const dialog = view.getByRole('dialog')
  const button = name => view.getByRole('button', { name, exact: true })
  const opened = name => view.getByRole('dialog', { name, exact: true }).waitFor()
  async function visibleRow(title) {
    const row = button(title)
    await row.waitFor()
    assert.ok(await row.evaluate(node => {
      const bounds = node.closest('.g-tasks').getBoundingClientRect()
      const card = node.closest('.g-task').getBoundingClientRect()
      return card.top >= bounds.top - 1 && card.bottom <= bounds.bottom + 1
    }), title + ' must be in the visible part of the task board')
  }

  await page.goto(url)
  await visibleRow(titles.at(-1))
  assert.deepEqual(await view.locator('.g-task strong').allTextContents(), titles)
  assert.equal(await dialog.count(), 0)
  const draft = view.getByRole('textbox', { name: '群聊消息' })
  await draft.fill('先留在草稿里')
  await button('任务看板').click()
  await page.goto(url + '/' + encodeURIComponent(pending))
  await opened(titles.at(-1))
  await button('给出决定').waitFor()
  await button('关闭').click()
  await visibleRow(titles.at(-1))
  await view.locator('.g-tasks').evaluate(node => { node.scrollTop = 0 })
  await act({ op: 'message', id, text: '新消息到达' })
  await view.getByRole('log').getByText('新消息到达').waitFor()
  assert.equal(await dialog.count(), 0)
  await visibleRow(titles[0])
  assert.equal(await draft.inputValue(), '先留在草稿里')

  await page.setViewportSize({ width: 320, height: 680 })
  assert.ok(await view.locator('.g-boardbar').evaluate(node => node.scrollWidth <= node.clientWidth))
  await view.locator('.g-boardbar').getByRole('button', { name: /待处理/ }).click()
  await opened(titles.at(-1))
  await page.goto(url + '/price')
  await opened(titles[0])
  await dialog.getByText('周末票价 60 元。').waitFor()
  await page.goBack()
  await opened(titles.at(-1))
  await page.goForward()
  await opened(titles[0])
  // Navigate before the browser delivers the asynchronous close event.
  // A late close must not rewrite the destination selected by the user.
  const nextLink = url + '/next'
  await dialog.evaluate((node,link)=>new Promise(resolve=>{
    node.addEventListener('close',()=>resolve(),{once:true})
    node.close()
    history.pushState(null,'',link)
  }),nextLink)
  assert.equal(page.url(),nextLink)
  await visibleRow(titles[0])
  await page.goto(url + '/missing')
  await view.getByText(/找不到这项任务/).waitFor()
  assert.equal(await dialog.count(), 0)
  await button('任务看板').click()
  await act({ op: 'task', id, taskId: 'train', title: '查询列车时刻', assignee: members[2] })
  await button('待处理 2').click()
  await opened('待处理')
  await dialog.getByRole('button', { name: '查询列车时刻' }).click()
  await opened('查询列车时刻')
  await dialog.getByText(/未完成 · /).waitFor()
  await button('关闭').click()
  await visibleRow('查询列车时刻')
  await page.setViewportSize({ width: 1360, height: 840 })
  const taskLink = url + '/' + encodeURIComponent(pending)
  await page.goto(taskLink)
  // Closing the previous dialog can commit the group URL while goto is in flight.
  await page.waitForURL(taskLink)
  await page.reload()
  assert.equal(page.url(), taskLink)
  await opened(titles.at(-1))
  assert.ok(await dialog.evaluate(node => node.matches(':modal')))
  assert.deepEqual(errors, [])
})
