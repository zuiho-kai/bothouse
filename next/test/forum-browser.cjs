// Optional: node --test next/test/forum-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { join } = require('node:path')
const { after, before, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel: 'chrome', headless: true }) })
after(() => browser?.close())

const button = (root, name) => root.getByRole('button', { name, exact: typeof name === 'string' })
const shot = async (page, name) => {
  if (process.env.BH_FORUM_SHOTS)
    await page.screenshot({ path: join(process.env.BH_FORUM_SHOTS, name + '.png') })
}

async function workspace(t, width, me) {
  const { start } = await import('../start.mjs')
  const calls = [], errors = []
  const house = await start({
    port: 0, config: { life: false, users: { me } },
    generate(model, input) {
      calls.push({ engine: model.model, ...input })
      return input.sources ? input.sources[0].text + ' [1]' : '集合地点是北门大厅。'
    },
    fetchImpl: assert.fail,
  })
  const page = await browser.newPage({ viewport: { width, height: 820 }, locale: 'zh-CN' })
  page.setDefaultTimeout(10_000)
  page.on('pageerror', e => errors.push(e.message))
  page.on('response', r => { if (r.status() >= 400) errors.push(r.url() + ' ' + r.status()) })
  t.after(async () => {
    if (!t.passed) await shot(page, 'failure-' + width)
    await page.context().close()
    await house.close()
    assert.deepEqual(errors, [])
  })
  await page.goto(house.url)
  const nav = page.getByRole('navigation', { name: width < 700 ? '快捷导航' : '主导航' })
  await nav.getByRole('link', { name: '知识论坛' }).click()
  const dialog = page.getByRole('dialog')
  await button(page, '发布第一帖').click()
  await dialog.getByLabel('帖子标题').fill('海风影展在哪里集合？')
  await dialog.getByLabel('主题词').fill('海风影展')
  await dialog.getByLabel('正文').fill('初稿写的是中庭，请核实。')
  await dialog.getByLabel('来源').fill('策划草案')
  await button(dialog, '发布帖子').click()
  await dialog.waitFor({ state: 'hidden' })
  return { page, dialog, calls }
}

test('invite with one explicit model, confirm, consult from another role, correct and expire', async t => {
  const { page, dialog, calls } = await workspace(t, 1360, {
    defaultModel: 'chat', models: { chat: { model: 'chat-engine' }, review: { model: 'review-engine' } },
  })
  await button(page, '邀请角色').click()
  const choose = dialog.getByLabel('回复模型')
  const invite = button(dialog, /邀请回复/)
  assert.equal(await choose.inputValue(), '')
  assert.ok(await invite.isDisabled())
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'hidden' })
  await button(page, '邀请角色').click()
  await dialog.getByLabel('选择角色').selectOption('gpt')
  await choose.selectOption('review')
  await shot(page, 'invite-light')
  assert.equal(calls.length, 0)
  await invite.click()
  await page.locator('.kf-floor').filter({ hasText: 'GPT' }).getByText('受邀回复 · review').waitFor()
  assert.deepEqual(calls.map(c => c.engine), ['review-engine'])
  assert.match(calls[0].persona, /GPT/)
  await button(page, '邀请角色').click()
  assert.equal(await choose.inputValue(), '')
  assert.ok(await invite.isDisabled())
  await button(dialog, '取消').click()
  await button(page, '补充反例').click()
  await dialog.getByLabel('反例与适用条件').fill('雨天改道走西门。')
  await button(dialog, '发表反例').click()
  await page.locator('.kf-floor').getByText('雨天改道走西门。').waitFor()
  await button(page, '第 2 楼确认为结论').click()
  assert.equal(await dialog.getByLabel('当前结论').inputValue(), '集合地点是北门大厅。')
  await dialog.getByLabel('来源').fill('入口确认函')
  await button(dialog, '确认并启用').click()
  await page.getByText('入口确认函', { exact: true }).waitFor()
  await shot(page, 'confirmed-light')
  const question = '海风影展在哪里集合？'
  async function ask(expected, revision) {
    const before = calls.length
    await page.getByLabel('提问对象').selectOption('deepseek')
    await button(page, '带到聊天').click()
    await page.waitForURL('**/#chat/deepseek')
    assert.equal(await page.getByLabel('对话角色').inputValue(), 'deepseek')
    const editor = page.getByRole('textbox', { name: '消息', exact: true })
    assert.equal(await editor.inputValue(), question)
    assert.equal(await page.getByLabel('聊天模型').inputValue(), 'chat')
    assert.equal(calls.length, before)
    await button(page, '发送').click()
    const answers = page.getByRole('log').locator('article.assistant')
    const answer = answers.last()
    await answer.locator('.body > p').filter({ hasText: expected }).waitFor()
    assert.equal(calls.length, before)
    if (!revision) {
      await answers.first().locator('.claim-update').filter({hasText:'已过期'}).waitFor()
      await shot(page, 'expired-dark')
      return
    }
    await answer.locator('.proof summary').filter({hasText:'本地查证'}).waitFor()
    if (revision === 2) {
      const update = answers.first().locator('.claim-update')
      await update.filter({hasText:'已更新'}).waitFor()
      assert.match(await update.innerText(),/v2.*南门/)
      assert.ok(!await answers.first().locator('.proof').evaluate(details=>details.open))
    }
    await editor.fill(question + '请用一句话回答。')
    await button(page, '发送').click()
    const proof = answer.locator('.proof')
    await proof.getByText(/送入模型 1 条/).click()
    await proof.getByText(/本轮已送入/).waitFor()
    await proof.getByText(/实际引擎 · chat/).waitFor()
    assert.equal(calls.at(-1).engine, 'chat-engine')
    assert.match(calls.at(-1).persona, /DeepSeek/)
    assert.deepEqual(calls.at(-1).sources.map(s => [s.source, s.revision]), [['forum', revision]])
    assert.doesNotMatch(JSON.stringify(calls.at(-1)), /中庭|西门|策划草案|雨天改道/)
    await proof.scrollIntoViewIfNeeded()
    await shot(page, 'chat-v' + revision)
    if (revision === 1) await button(proof, /论坛 · 海风影展/).click()
    else await page.getByRole('navigation', { name: '主导航' }).getByRole('link', { name: '知识论坛' }).click()
    await page.locator('.kf-usage').filter({ hasText: /DeepSeek.*已送入/ }).waitFor()
  }
  await ask('北门大厅', 1)
  await button(page, '深色模式').click()
  await shot(page, 'confirmed-dark')
  await button(page, '修正结论').click()
  await dialog.getByLabel('当前结论').fill('集合地点是南门。')
  await button(dialog, '保存修正').click()
  await page.locator('.kf-claim').filter({ hasText: '集合地点是南门。' }).waitFor()
  await ask('南门', 2)
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /北门/)
  await button(page, '标为过期').click()
  await button(dialog, '确认过期').click()
  await page.getByText('结论已过期', { exact: true }).waitFor()
  await ask('过期')
  assert.equal(calls.length, 3)
})

test('a narrow dark forum without a model offers setup or manual replies without model calls', async t => {
  const { page, dialog, calls } = await workspace(t, 375, {})
  await button(page, '深色模式').click()
  await button(page, '邀请角色').click()
  await button(dialog, '前往模型与设备').waitFor()
  await shot(page, 'no-model-mobile')
  await button(dialog, '取消').click()
  await button(page, '跟帖').click()
  await dialog.getByLabel('回复内容').fill('可以查门票背面。')
  await button(dialog, '发表回复').click()
  await page.getByText('可以查门票背面。', { exact: true }).waitFor()
  await shot(page, 'discussion-mobile')
  assert.ok(await page.locator('#page').evaluate(root => root.scrollWidth <= root.clientWidth))
  await button(page, '帖子列表').click()
  await page.getByLabel('搜索论坛').fill('第 2 楼')
  await button(page, /可以查门票背面/).click()
  await page.locator('.kf-hit').getByText('可以查门票背面。').waitFor()
  await button(page, '邀请角色').click()
  await button(dialog, '前往模型与设备').click()
  await page.waitForURL('**/#engines')
  assert.deepEqual(calls, [])
})
