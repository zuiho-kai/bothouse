// Optional: node --test next/test/live-identity-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { before, after, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel:'chrome' }) })
after(() => browser?.close())

test('preview follows the selected public identity without publishing or loading private portraits', async t => {
  const { start } = await import('../start.mjs')
  const house = await start({ port:0, config:{ life:false } })
  const context = await browser.newContext({ viewport:{ width:1280, height:800 }, locale:'zh-CN' })
  t.after(async () => {
    await context.close()
    await house.close()
  })
  const main = await context.newPage()
  const guest = await (await main.request.post(house.url + '/api/roles', {
    data:{ name:'星河', description:'私人设定' },
  })).json()
  await main.goto(house.url + '/#chat/gpt')
  await main.locator('#screenTitle').getByText('GPT', { exact:true }).waitFor()
  await main.evaluate(async () => {
    localStorage.setItem('bh-illustration','paint')
    const { savePersonalArt } = await import('/personal-art.mjs')
    const image = await (await fetch('/art/claude-original-face.webp')).blob()
    await savePersonalArt('me', 'gpt', new File([image], 'private.webp', { type:'image/webp' }))
  })
  await main.locator('#openStage').click()
  const status = main.locator('#fields [role=status]')
  await status.getByText('本账号暂无公开字幕').waitFor()
  const picker = main.locator('#fields select')
  const link = main.locator('#fields a')
  const source = await main.locator('#fields pre').innerText()
  const requests = []
  context.on('page', page => page.on('request', r => requests.push(new URL(r.url()).pathname)))
  async function preview(name) {
    const [sample] = await Promise.all([context.waitForEvent('page'), link.click()])
    await sample.locator('#speaker').waitFor()
    assert.equal(await sample.locator('#speaker').innerText(), name)
    return sample
  }
  assert.equal(await picker.inputValue(), 'gpt')
  const sample = await preview('GPT')
  await sample.getByText(/不会改变发布角色/).waitFor()
  for (const id of ['gpt','claude','deepseek']) {
    const button = sample.locator('button[data-role=' + id + ']')
    await button.click()
    const avatar = '/art/' + id + '-original-face.webp'
    assert.equal(await button.locator('img').getAttribute('src'), avatar)
    assert.equal(await sample.locator('#avatar').getAttribute('src'), avatar)
    assert.equal(await sample.locator('#figure').getAttribute('src'), '/art/' + id + '-original-hero.webp')
    await sample.locator('img:visible').evaluateAll(images => Promise.all(images.map(image => image.decode())))
  }
  await sample.close()
  assert.equal(await picker.inputValue(), 'gpt')
  await picker.selectOption('deepseek')
  const changed = await preview('DeepSeek')
  await changed.close()
  await picker.selectOption(guest.id)
  await main.locator('#fields').getByText(/完整角色名.*自选图片/).waitFor()
  const guestUrl = new URL(await link.getAttribute('href'), house.url)
  assert.ok(!guestUrl.href.includes(guest.id) && !guestUrl.search.includes(encodeURIComponent(guest.name)))
  const custom = await preview('星河')
  assert.equal(await custom.locator('#initial').textContent(), '星')
  assert.equal(await custom.locator('#avatar').getAttribute('src'), null)
  assert.doesNotMatch(await custom.locator('body').innerText(), /私人设定/)
  await custom.close()
  assert.ok(!requests.includes('/stage'))
  assert.equal(await main.locator('#fields pre').innerText(), source)
  await picker.selectOption('gpt')
  await main.locator('#fields textarea').fill('这是唯一允许公开的台词。')
  await main.locator('#confirm').click()
  await status.getByText('这是唯一允许公开的台词。').waitFor()
  assert.match(await status.innerText(), /正在公开.*GPT/)
  assert.equal(await main.locator('#fields textarea').inputValue(), '')
  const live = await context.newPage()
  await live.goto(source)
  await live.getByText('这是唯一允许公开的台词。').waitFor()
  assert.equal(await live.locator('#speaker').innerText(), 'GPT')
  assert.equal(await live.locator('#avatar').getAttribute('src'), '/art/gpt-original-face.webp')
  assert.ok(requests.includes('/stage'))
  assert.ok(requests.every(path => !path.startsWith('/api/')))
  await main.locator('#dismiss').click()
  await main.goto(house.url + '/#chat/deepseek')
  await main.locator('#screenTitle').getByText('DeepSeek', { exact:true }).waitFor()
  await main.locator('#openStage').click()
  await status.getByText('这是唯一允许公开的台词。').waitFor()
  assert.equal(await picker.inputValue(), 'deepseek')
  const withdraw = main.getByRole('button', { name:'撤下 GPT 的台词' })
  await withdraw.waitFor()
  if (process.env.BH_STAGE_SHOTS) {
    await main.locator('#sheet').screenshot({ path:process.env.BH_STAGE_SHOTS + '/published.png',
      mask:[main.locator('#fields pre')], maskColor:'#dce7ef' })
  }
  await main.locator('#fields textarea').fill('下一句仍然是草稿')
  await picker.selectOption(guest.id)
  await withdraw.click()
  await status.getByText('本账号暂无公开字幕').waitFor()
  await live.locator('#stage').waitFor({state:'hidden'})
  assert.equal(await main.locator('#fields textarea').inputValue(), '下一句仍然是草稿')
  await main.locator('#confirm').click()
  await status.getByText(/正在公开.*星河/).waitFor()
  await live.getByText('星河').waitFor()
  assert.equal(await live.locator('#avatar').getAttribute('src'), null)
  await main.setViewportSize({ width:320, height:640 })
  const sheet = main.locator('#sheet')
  assert.ok(await sheet.evaluate(node => node.scrollWidth <= node.clientWidth))
  await main.getByRole('button', { name:'撤下 星河 的台词' }).click()
  await status.getByText('本账号暂无公开字幕').waitFor()
})

test('a replaced or expired public line cannot be withdrawn using its stale button', async t => {
  const { start } = await import('../start.mjs')
  let now = Date.now()
  const house = await start({ port:0, config:{ life:false }, now:() => now })
  const page = await browser.newPage({ viewport:{ width:1100, height:760 }, locale:'zh-CN' })
  t.after(async () => {
    await page.close()
    await house.close()
  })
  const publish = async (role,text) => {
    const response = await page.request.post(house.url + '/api/stage', { data:{ role, text } })
    assert.ok(response.ok(), await response.text())
  }
  await publish('claude','第一句')
  await page.goto(house.url)
  await page.locator('#openStage').click()
  const status = page.locator('#fields [role=status]')
  await status.getByText('第一句').waitFor()
  const remove = page.getByRole('button', { name:'撤下 Claude 的台词' })
  const feed = '**/stage?stage=*'
  let replaced = false
  await page.route(feed, async route => {
    // Simulate another signed-in screen replacing the cue at the instant we try to clear it.
    if (!replaced && await page.locator('#fields textarea').isDisabled()) {
      replaced = true
      await publish('gpt','第二句')
    }
    await route.continue()
  })
  await remove.click()
  await page.locator('#formError').getByText(/公开字幕已变化/).waitFor()
  await status.getByText('第二句').waitFor()
  await page.unroute(feed)
  const current = page.getByRole('button', { name:'撤下 GPT 的台词' })
  await current.waitFor()
  await page.route(feed, route => route.abort())
  await status.getByText(/字幕状态未知/).waitFor()
  assert.equal(await current.count(), 0)
  assert.ok(await page.locator('#confirm').isDisabled())
  await page.unroute(feed)
  await current.waitFor()
  now += 20_001
  await status.getByText('本账号暂无公开字幕').waitFor()
  assert.equal(await current.count(), 0)
  assert.ok(await page.locator('#confirm').isEnabled())
})
