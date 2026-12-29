// Optional: node --test next/test/portrait-flow-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { test, before, after } = require('node:test')
const { randomUUID } = require('node:crypto')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel: 'chrome', timeout: 60_000 }) })
after(() => browser?.close())

const button = (root, name) => root.getByRole('button', { name, exact: true })
const editor = page => page.locator('#text')
const mainArt = '#portrait .talk-to-resident img'
const original = '/art/gpt-original-hero.webp'
const face = '/art/gpt-original-face.webp'

async function image(page, selector, src) {
  const picture = page.locator(selector)
  await page.waitForFunction(({ selector, src }) => {
    const node = document.querySelector(selector)
    return node?.complete && node.naturalWidth > 0 && node.getAttribute('src') === src
  }, { selector, src })
  assert.ok(await picture.isVisible(), selector)
}

async function publicImage(page, selector) {
  const img = page.locator(selector)
  await img.waitFor()
  await img.evaluate(node => node.decode())
  assert.match(await img.getAttribute('src'), /^\/art\/gpt-[a-z-]+\.webp$/)
}

async function setup(t) {
  const { start } = await import('../start.mjs')
  const calls = [], posts = [], errors = []
  const account = () => ({ webToken: randomUUID(), defaultModel: 'first',
    models: { first: { type: 'chat', model: 'first' }, second: { type: 'chat', model: 'second' } } })
  const users = { alice: account(), bob: account() }
  const house = await start({
    port: 0, config: { users, life: false },
    generate(model, input) {
      calls.push({ model: model.model, text: input.text, persona: input.persona })
      return '收到 ' + input.text
    },
  })
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: 'zh-CN' })
  t.after(async () => {
    await context.close()
    await house.close()
  })
  context.setDefaultTimeout(30_000)
  context.on('page', page => page.on('pageerror', error => errors.push(error.message)))
  context.on('request', req => {
    if (req.method() === 'POST') posts.push(new URL(req.url()).pathname)
  })
  const home = await context.newPage()
  const { url } = house
  async function login(owner) {
    await home.getByLabel('个人访问码').fill(users[owner].webToken)
    await button(home, '登录').click()
    await home.locator('#identity strong').filter({ hasText: owner }).waitFor()
    await home.locator('#actor').waitFor()
  }
  async function switchAccount(owner) {
    await home.locator('#settingsButton').click()
    await button(home, '退出账号').click()
    await login(owner)
  }
  await home.goto(url)
  await login('alice')
  return { home, switchAccount, context, calls, posts, errors, url }
}

test('selecting a resident and changing all three illustrations keeps the chosen model, drafts and conversation', async t => {
  const { home, context, calls, errors, url } = await setup(t)
  await image(home, mainArt, '/art/claude-original-hero.webp')
  await editor(home).fill('留给 Claude')
  await home.selectOption('#model', { label: 'second' })
  await button(home, '选择GPT').click()
  await image(home, mainArt, original)
  assert.equal(await home.inputValue('#actor'), 'gpt')
  assert.equal(await editor(home).inputValue(), '')
  await button(home, '和GPT聊聊').click()
  await home.waitForURL('**/#chat/gpt')
  await editor(home).fill('请确认今天的安排')
  await button(home, '发送').click()
  await home.getByRole('log').getByText('收到 请确认今天的安排').waitFor()
  assert.equal(calls[0].model, 'second')
  assert.match(calls[0].persona, /GPT/)
  await editor(home).fill('第二条还没发送')

  const desk = await context.newPage()
  await desk.goto(url)
  await button(desk, '切换到 GPT').click()
  await image(desk, mainArt, original)
  await button(home, '切换外观').click()
  await button(desk, '切换外观').click()
  for (const [mode, art, avatar] of [
    ['daily', '/art/gpt-walk.webp', face],
    ['paint', '/art/gpt-hero.webp', '/art/gpt-face.webp'],
    ['original', original, face],
  ]) {
    await desk.locator('[data-art="' + mode + '"]').click()
    await image(desk, mainArt, art)
    await image(home, '#chatSide .companion-photo img', art)
    await image(home, '#currentAvatar', avatar)
    await image(home, '#messages article.assistant img.avatar', avatar)
    assert.equal(await home.locator('#messages article.assistant .body > p').innerText(), '收到 请确认今天的安排')
    await home.getByRole('log').getByText('对话回复 · 本轮未派工',{exact:true}).waitFor()
    await home.locator('[data-art="' + mode + '"][aria-pressed=true]').waitFor()
    assert.equal(await home.inputValue('#actor'), 'gpt')
    assert.equal(await home.inputValue('#model'), 'second')
    assert.equal(await home.innerText('#screenTitle'), 'GPT')
    assert.equal(await editor(home).inputValue(), '第二条还没发送')
    assert.equal(home.url(), url + '/#chat/gpt')
    assert.equal(await home.locator('#messages article.assistant').count(), 1)
  }
  await button(home, '关闭外观').click()
  await home.locator('#roles button[title=Claude]').click()
  await home.waitForURL('**/#chat/claude')
  assert.equal(await editor(home).inputValue(), '留给 Claude')
  assert.equal(calls.length, 1)
  assert.deepEqual(errors, [])
})

test('private art syncs across tabs, survives reload and stays out of the public stage and another account', async t => {
  const { home, context, errors, posts, url, switchAccount } = await setup(t)
  await button(home, '选择GPT').click()
  await image(home, mainArt, original)
  const other = await context.newPage()
  await other.goto(url + '/#chat/gpt')
  await image(other, '#chatSide .companion-photo img', original)
  const pet = await context.newPage()
  await pet.setViewportSize({ width: 384, height: 595 })
  await pet.goto(url + '/pet?role=gpt')
  await image(pet, '#portrait', face)
  await button(other, '切换外观').click()
  await button(home, '切换外观').click()
  assert.equal(await home.inputValue('#artRole'), 'gpt')
  const picker = home.locator('#artUpload')
  const png = await home.evaluate(() => {
    const canvas = document.createElement('canvas')
    canvas.width = 64
    canvas.height = 128
    canvas.getContext('2d').fillRect(8, 8, 48, 112)
    return canvas.toDataURL().split(',')[1]
  })
  await picker.setInputFiles({ name: '本机私人图片.png', mimeType: 'image/png', buffer: Buffer.from(png, 'base64') })
  await home.locator(mainArt + '[src^="data:image/"]').waitFor()
  const personal = await home.locator(mainArt).getAttribute('src')
  await image(other, '#chatSide .companion-photo img', personal)
  await image(other, '#currentAvatar', personal)
  await image(pet, '#portrait', personal)
  assert.equal(await pet.locator('#name').innerText(), 'GPT')
  await pet.close()
  assert.ok(await other.locator('#restoreArt').isEnabled(), 'the open picker should offer to reset the new portrait')
  await button(other, '关闭外观').click()
  await home.locator('[data-art=paint]').click()
  await button(home, '关闭外观').click()
  await image(home, mainArt, personal)
  assert.equal(await home.inputValue('#actor'), 'gpt')
  assert.equal(await home.inputValue('#model'), 'first')
  await other.reload()
  await image(other, '#chatSide .companion-photo img', personal)
  const state = await (await home.request.get(url + '/api/state')).json()
  assert.equal(state.roles.find(role => role.id === 'gpt').avatar, face)
  assert.deepEqual(posts, ['/api/login'])

  await button(home, '直播字幕').click()
  const publicUrl = await home.locator('#fields pre').innerText()
  const stage = await context.newPage()
  await stage.goto(publicUrl)
  assert.equal(await home.getByLabel('公开角色').inputValue(), 'gpt')
  await home.getByLabel('只写可以公开的内容').fill('公开演示')
  await button(home, '发布 20 秒').click()
  await home.locator('#fields [role=status]').getByText('公开演示').waitFor()
  await button(home, '关闭').click()
  await stage.locator('#subtitle').filter({ hasText: '公开演示' }).waitFor()
  await image(stage, '#avatar', face)
  const feed = await (await home.request.get(url + '/stage?stage=' + state.stageId)).json()
  assert.equal(feed.cue.role, 'gpt')
  assert.doesNotMatch(JSON.stringify(feed), /data:image|本机私人图片/)
  await stage.goto(publicUrl + '&preview=1&role=gpt')
  await publicImage(stage, '#figure')
  await publicImage(stage, '#avatar')
  assert.equal(await stage.locator('img[src^="data:"]').count(), 0)
  await stage.close()
  await other.close()

  // Keep the browser profile and origin, changing only the signed-in account.
  for (const owner of ['bob', 'alice']) {
    await switchAccount(owner)
    await button(home, '切换到 GPT').click()
    await home.locator('#portrait[data-role=gpt]').waitFor()
    if (owner === 'bob') await publicImage(home, mainArt)
    else await image(home, mainArt, personal)
    await button(home, '切换外观').click()
    assert.equal(await home.locator('#restoreArt').isDisabled(), owner === 'bob')
    if (owner === 'alice') {
      const mirrored = await context.newPage()
      await mirrored.goto(url + '/#chat/gpt')
      await image(mirrored, '#chatSide .companion-photo img', personal)
      await button(mirrored, '切换外观').click()
      assert.ok(await mirrored.locator('#restoreArt').isEnabled())
      await button(home, '恢复默认').click()
      await image(home, mainArt, '/art/gpt-hero.webp')
      await image(mirrored, '#chatSide .companion-photo img', '/art/gpt-hero.webp')
      assert.ok(await mirrored.locator('#restoreArt').isDisabled(), 'another tab has already restored the portrait')
      await mirrored.close()
    }
    await button(home, '关闭外观').click()
  }
  await home.reload()
  await button(home, '切换到 GPT').click()
  await image(home, mainArt, '/art/gpt-hero.webp')
  assert.deepEqual(errors, [])
})

test('each account can mix three resident styles across tabs without changing the model or drafts', async t => {
  const { home, context, calls, posts, errors, url, switchAccount } = await setup(t)
  const claude = await context.newPage()
  const deepseek = await context.newPage()
  await Promise.all([claude.goto(url), deepseek.goto(url + '/#chat/deepseek')])
  const claudeDaily = '/art/claude-walk.webp'
  const deepseekPaint = '/art/deepseek-hero.webp'
  const chatArt = '#chatSide .companion-photo img'
  await image(claude, mainArt, '/art/claude-original-hero.webp')
  await image(deepseek, chatArt, '/art/deepseek-talk.webp')
  await editor(claude).fill('另一页的 Claude 草稿')
  await editor(deepseek).fill('另一页的 DeepSeek 草稿')

  await home.selectOption('#model', { label: 'second' })
  await editor(home).fill('留给 Claude')
  await button(home, '切换到 GPT').click()
  await image(home, mainArt, original)
  await editor(home).fill('留给 GPT')
  await button(home, '切换外观').click()
  assert.equal(await home.inputValue('#artRole'), 'gpt')
  await home.selectOption('#artRole', 'claude')
  await home.locator('[data-art=daily]').click()
  await image(claude, mainArt, claudeDaily)
  await home.selectOption('#artRole', 'deepseek')
  await home.locator('[data-art=paint]').click()
  await image(deepseek, chatArt, deepseekPaint)
  await image(deepseek, '#currentAvatar', '/art/deepseek-face.webp')
  await home.selectOption('#artRole', 'gpt')
  await home.locator('[data-art=original][aria-pressed=true]').waitFor()
  await button(home, '关闭外观').click()

  // All three portraits are visible in their own tabs at the same time.
  await image(claude, mainArt, claudeDaily)
  await image(home, mainArt, original)
  await image(deepseek, chatArt, deepseekPaint)
  assert.equal(await editor(claude).inputValue(), '另一页的 Claude 草稿')
  assert.equal(await editor(deepseek).inputValue(), '另一页的 DeepSeek 草稿')
  await claude.close()
  await deepseek.close()

  async function checkResident(name, id, portrait, draft) {
    await button(home, '切换到 ' + name).click()
    await image(home, mainArt, portrait)
    assert.equal(await home.inputValue('#actor'), id)
    assert.equal(await home.inputValue('#model'), 'second')
    assert.equal(await editor(home).inputValue(), draft)
  }
  await checkResident('GPT', 'gpt', original, '留给 GPT')
  await checkResident('DeepSeek', 'deepseek', deepseekPaint, '')
  await editor(home).fill('留给 DeepSeek')
  await checkResident('Claude', 'claude', claudeDaily, '留给 Claude')
  await checkResident('GPT', 'gpt', original, '留给 GPT')
  await checkResident('DeepSeek', 'deepseek', deepseekPaint, '留给 DeepSeek')
  assert.deepEqual(posts, ['/api/login'])

  async function checkStyles(expected) {
    await button(home, '切换外观').click()
    for (const [id, mode] of Object.entries(expected)) {
      await home.selectOption('#artRole', id)
      assert.equal(await home.locator('[data-art][aria-pressed=true]').getAttribute('data-art'), mode, id)
    }
  }
  await switchAccount('bob')
  await checkStyles({ claude: 'original', gpt: 'original', deepseek: 'original' })
  await home.selectOption('#artRole', 'gpt')
  await home.locator('[data-art=daily]').click()
  await button(home, '关闭外观').click()
  await button(home, '切换到 GPT').click()
  await image(home, mainArt, '/art/gpt-walk.webp')
  await switchAccount('alice')
  await checkStyles({ claude: 'daily', gpt: 'original', deepseek: 'paint' })
  await button(home, '关闭外观').click()
  await image(home, mainArt, claudeDaily)
  await button(home, '切换到 GPT').click()
  await image(home, mainArt, original)
  await button(home, '切换到 DeepSeek').click()
  await image(home, mainArt, deepseekPaint)
  assert.equal(calls.length, 0)
  assert.deepEqual(errors, [])
})
