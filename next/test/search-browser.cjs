// Optional: node --test next/test/search-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { after, before, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel: 'chrome', headless: true }) })
after(() => browser?.close())

const button = (root, name) => root.getByRole('button', { name, exact: true })

async function workspace(t, provider, me = {}) {
  const { start } = await import('../start.mjs')
  const calls = [], errors = []
  const house = await start({
    port: 0, config: { life: false, users: { me } },
    fetchImpl(url) {
      calls.push(new URL(url))
      return provider(calls.length)
    },
  })
  const context = await browser.newContext({ locale: 'zh-CN', viewport: { width: 1280, height: 800 } })
  context.setDefaultTimeout(7000)
  const page = await context.newPage()
  page.on('pageerror', error => errors.push(error.message))
  t.after(async () => {
    await context.close()
    await house.close()
    assert.deepEqual(errors, [])
  })
  await page.goto(house.url)
  await page.getByRole('textbox', { name: '消息', exact: true }).waitFor()
  const search = page.locator('.house-search')
  const input = search.getByRole('searchbox')
  const state = async () => (await page.request.get(house.url + '/api/state')).json()
  return { page, search, input, state, calls, url: house.url }
}

test('empty local search leads to a real note, then offers its topic and returns to the original', async t => {
  const { page, search, input, calls } = await workspace(t, assert.fail)
  await page.locator('#globalSearch').click()
  await input.waitFor()
  assert.ok(await input.evaluate(node => document.activeElement === node))
  assert.match(await search.innerText(), /Claude/)
  assert.doesNotMatch(await search.innerText(), /小夏|相册|你好/)
  await button(search, '去资料库').click()
  await button(page, '新建笔记').click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('资料名称').fill('交付手册')
  await dialog.getByLabel('自动查证的主题').fill('星湖')
  await dialog.getByLabel('正文').fill('星湖项目到松林厅登记。')
  await button(dialog, '保存到知识库').click()
  await dialog.waitFor({ state: 'hidden' })
  await page.keyboard.press('Control+k')
  await button(search, '星湖').click()
  const note = search.getByRole('article')
  await note.getByText('交付手册.md').waitFor()
  assert.equal(await note.locator('mark').innerText(), '星湖')
  await button(note, '查看原文').click()
  await page.locator('.lines').getByText('星湖项目到松林厅登记。').waitFor()
  await page.keyboard.press('Control+k')
  assert.equal(await input.inputValue(), '星湖')
  await input.fill('不存在的项目')
  await input.press('Enter')
  await search.getByText(/没有找到.*不存在的项目/).waitFor()
  await input.fill('')
  await button(search, '星湖').waitFor()
  assert.doesNotMatch(await search.innerText(), /没有找到/)
  assert.equal(calls.length, 0)
})

test('custom role names and local suggestions follow renames without replacing the search draft', async t => {
  const { page, search, input, calls, url } = await workspace(t, assert.fail)
  await button(page, '添加角色').click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('名字', { exact: true }).fill('青禾')
  await dialog.getByLabel('角色设定', { exact: true }).fill('负责展览设计')
  await button(dialog, '添加并开始对话').click()
  await page.getByRole('log').getByText('负责展览设计').waitFor()
  const role = new URL(page.url()).hash.split('/')[1]
  const message = await page.request.post(url + '/api/chat', { data: { role, text: '你好' } })
  assert.ok(message.ok())
  await page.keyboard.press('Control+k')
  await input.fill('保留这行')
  assert.match(await search.innerText(), /青禾/)
  const edit = await page.request.post(url + '/api/edit-role', {
    data: { role, name: '青杉', description: '负责展览设计' },
  })
  assert.ok(edit.ok())
  await button(search, '青杉').waitFor()
  assert.equal(await input.inputValue(), '保留这行')
  assert.doesNotMatch(await search.innerText(), /青禾/)
  await button(search, '青杉').click()
  await search.getByRole('heading', { name: '青杉的对话' }).first().waitFor()
  assert.equal(calls.length, 0)
})

test('mixed results filter by source and retain the chosen forum post and private role', async t => {
  const { page, search, input, calls, url } = await workspace(t, assert.fail)
  for (const [action, data] of [
    ['forum', { op: 'post', title: '松林计划', topic: '松林', text: '周五在一楼集合。' }],
    ['forum', { op: 'post', title: '其他帖子', topic: '其他', text: '周六出发。' }],
    ['remember', { role: 'claude', key: '松林路线', value: '从西门进。' }],
    ['remember', { role: 'gpt', key: '松林路线', value: '不同角色的约定。' }],
    ['chat', { role: 'claude', text: '松林' + '山道'.repeat(180) + '尽头是木屋。' }],
  ]) assert.ok((await page.request.post(url + '/api/' + action, { data })).ok())
  await page.reload()
  await page.locator('#globalSearch').click()
  await input.fill('松林')
  await input.press('Enter')
  await button(search, '个人约定 1').click()
  const hit = search.getByRole('article')
  assert.equal(await hit.count(), 1)
  assert.match(await hit.innerText(), /从西门进/)
  assert.doesNotMatch(await hit.innerText(), /不同角色/)
  await search.getByRole('button', { name: /^聊天 \d+/ }).click()
  await button(search, '展开原文').click()
  await search.getByText(/尽头是木屋/).waitFor()
  await button(search, '论坛 1').click()
  await button(hit, '查看原文').click()
  await page.getByRole('heading', { name: '松林计划', exact: true }).waitFor()
  await page.keyboard.press('Control+k')
  assert.equal(await button(search, '论坛 1').getAttribute('aria-pressed'), 'true')
  assert.equal(calls.length, 0)
})

test('manual public search can retry and cite a source in two unsent drafts without leaking local terms', async t => {
  const { page, search, input, calls, state } = await workspace(t, n => n === 1
    ? new Response(null, { status: 503 })
    : Response.json({ query: { pages: [{ title: '光合作用', extract: '植物利用光能。', index: 1 }] } }))
  const editor = page.getByRole('textbox', { name: '消息', exact: true })
  await editor.fill('原有草稿')
  await page.keyboard.press('Control+k')
  await input.fill('私人行程')
  await input.press('Enter')
  await search.getByText(/没有找到/).waitFor()
  await button(search, '联网搜索').click()
  assert.equal(await input.inputValue(), '')
  assert.doesNotMatch(await search.innerText(), /私人行程/)
  assert.equal(calls.length, 0)
  await button(search, '什么是光合作用？').click()
  await search.getByText(/维基百科.*503/).waitFor()
  await button(search, '重试').click()
  const source = search.getByRole('link', { name: /打开来源/ })
  const href = 'https://zh.wikipedia.org/wiki/' + encodeURIComponent('光合作用')
  assert.equal(await source.getAttribute('href'), href)
  assert.equal(await source.getAttribute('target'), '_blank')
  assert.match(await source.getAttribute('rel'), /noreferrer/)
  await button(search, '带回聊天').click()
  await editor.waitFor()
  assert.equal(await editor.inputValue(), '原有草稿')
  await button(page, '加入草稿').click()
  assert.ok((await editor.inputValue()).startsWith('原有草稿\n'))
  assert.ok((await editor.inputValue()).endsWith('植物利用光能。\n' + href))
  await page.keyboard.press('Control+k')
  await button(search, '转为论坛草稿').click()
  const dialog = page.getByRole('dialog')
  assert.equal(await dialog.getByLabel('正文').inputValue(), '植物利用光能。')
  assert.equal(await dialog.getByLabel('来源（可选）').inputValue(), href)
  await button(dialog, '取消').click()
  await page.keyboard.press('Control+k')
  await button(search, '本地搜索').click()
  assert.equal(await input.inputValue(), '私人行程')
  const snapshot = await state()
  assert.deepEqual([snapshot.messages, snapshot.forum], [[], []])
  assert.deepEqual(calls.map(url => url.searchParams.get('gsrsearch')), ['光合作用', '光合作用'])
  for (const url of calls) assert.doesNotMatch(decodeURIComponent(url.href), /私人行程|原有草稿/)
})

test('mobile dark mode keeps source controls visible and the chat opt-in independent of manual search', async t => {
  const { page, search, input, calls, state } = await workspace(t, () => Response.json({
    results: [{ title: '月亮', url: 'https://example.org/page', content: '月亮'.repeat(130), publishedDate: '2025-04-13' }],
  }), { search: { baseUrl: 'https://search.example.test', auto: false } })
  await page.setViewportSize({ width: 320, height: 680 })
  await page.locator('#theme').click()
  await page.locator('#topSearch').click()
  await button(search, '联网搜索').click()
  assert.match(await search.innerText(), /SearXNG/)
  const toggle = search.getByRole('checkbox')
  assert.equal(await toggle.isChecked(), false)
  await toggle.check()
  await page.waitForFunction(() => !document.querySelector('.house-search input[type=checkbox]').disabled)
  assert.equal((await state()).knowledge.search, 'auto')
  assert.equal(calls.length, 0)
  await input.fill('月亮')
  await input.press('Enter')
  await search.getByText('example.org').waitFor()
  assert.deepEqual(calls.map(url => url.href), ['https://search.example.test/search?q=%E6%9C%88%E4%BA%AE&format=json'])
  for (const width of [320, 390, 960]) {
    await page.setViewportSize({ width, height: 680 })
    assert.ok(await search.evaluate(node => document.documentElement.scrollWidth <= innerWidth &&
      node.scrollWidth <= node.clientWidth && getComputedStyle(node).backgroundColor ===
      getComputedStyle(document.querySelector('#main')).backgroundColor), 'theme or overflow at ' + width)
    const draft = button(search, '转为论坛草稿')
    await draft.scrollIntoViewIfNeeded()
    const box = await draft.boundingBox()
    assert.ok(box.x >= 0 && box.y >= 0 && box.x + box.width <= width && box.y + box.height <= 680)
  }
  await page.reload()
  await button(search, '联网搜索').click()
  assert.ok(await toggle.isChecked())
  assert.equal(calls.length, 1)
})

test('a chat lookup identifies the network request separately from a model call', async t => {
  const { page, calls } = await workspace(t, () => Response.json({
    tag_name: 'v30.1.0', published_at: '2026-03-26T14:00:00Z',
  }), { search: { publicAuto: true } })
  const input = page.getByRole('textbox', { name: '消息', exact: true })
  await input.fill('nodejs/node 最新版本是多少？')
  await button(page, '发送').click()
  const proof = page.locator('article.assistant .proof')
  await proof.locator('summary').waitFor()
  assert.deepEqual(calls.map(url => url.href), ['https://api.github.com/repos/nodejs/node/releases/latest'])
  assert.match(await proof.locator('summary').innerText(), /联网查证/)
  await proof.locator('summary').click()
  assert.match(await proof.innerText(), /未送入模型/)
  assert.doesNotMatch(await proof.innerText(), /本地查证|仅本地展示/)
  assert.equal(await proof.getByRole('link').getAttribute('href'), 'https://github.com/nodejs/node/releases/tag/v30.1.0')
})
