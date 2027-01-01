// Optional: node --test next/test/pet-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { join } = require('node:path')
const { before, after, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel:'chrome' }) })
after(() => browser?.close())

async function workspace(t, width = 384, height = 594) {
  const { start } = await import('../start.mjs')
  const house = await start({ port:0, config:{ life:false } })
  const context = await browser.newContext({ viewport:{ width, height }, locale:'zh-CN' })
  context.setDefaultTimeout(12_000)
  const errors = []
  const page = await context.newPage()
  page.on('pageerror', e => errors.push(e.message))
  t.after(async () => {
    await context.close()
    await house.close()
    assert.deepEqual(errors, [])
  })
  async function post(action, data) {
    const response = await context.request.post(house.url + '/api/' + action, { data })
    assert.ok(response.ok(), action + ' returned ' + response.status())
    return response.json()
  }
  return { page, post, url:house.url }
}

async function shot(page, file) {
  if (!process.env.BH_PET_SHOTS) return
  await page.locator('img:visible').evaluateAll(images => Promise.all(images.map(image => image.decode())))
  await page.screenshot({ path:join(process.env.BH_PET_SHOTS, file + '.png'), omitBackground:true })
}

async function fits(page, target) {
  const box = await page.locator(target).boundingBox()
  const { width, height } = page.viewportSize()
  assert.ok(box && box.x >= 0 && box.y >= 0 && box.x + box.width <= width + .5 &&
    box.y + box.height <= height + .5, target + ' clipped at ' + width + 'x' + height + ' ' + JSON.stringify(box))
}

async function choose(page, name) {
  await page.locator('#switcher').click()
  await page.getByRole('navigation').getByRole('button', { name:new RegExp(name) }).click()
  await page.locator('#name').getByText(name, { exact:true }).waitFor()
  await page.locator('#status').waitFor({ state:'hidden' })
}

test('pet keeps a private draft per resident and hides messages during quiet company', async t => {
  const { page, post, url } = await workspace(t)
  const urls = []
  page.on('request', request => urls.push(new URL(request.url())))
  await page.goto(url + '/pet?role=deepseek')
  const input = page.getByRole('textbox', { name:'消息' })
  await page.locator('#figure').waitFor()
  assert.equal(await page.locator('#figure').getAttribute('src'), '/art/deepseek-talk.webp')
  await page.locator('#figure').evaluate(img => img.decode())
  await shot(page, 'pet-day')
  await input.fill('还没发送的草稿')
  await page.locator('#switcher').click()
  await shot(page,'pet-menu')
  await page.keyboard.press('Escape')
  await choose(page, 'GPT')
  assert.equal(await page.locator('#figure').getAttribute('src'), '/art/gpt-original-hero.webp')
  await page.locator('#figure').evaluate(img => img.decode())
  assert.equal(await input.inputValue(), '')
  await input.fill('你好')
  await input.press('Enter')
  await page.locator('article.assistant p').filter({ hasText:'GPT' }).waitFor()
  await shot(page, 'pet-conversation')
  await page.locator('#theme').click()
  await page.getByRole('button', { name:'陪伴', exact:true }).click()
  await page.locator('#resume').waitFor()
  await shot(page, 'pet-night')
  assert.equal(await page.getByRole('log').count(), 0)
  assert.equal(await input.isVisible(), false)
  await post('chat', { role:'gpt', text:'会议记录仅对我可见' })
  await page.getByRole('button', { name:'查看新消息' }).waitFor()
  assert.doesNotMatch(await page.locator('body').innerText(), /会议记录/)
  await choose(page, 'Claude')
  assert.equal(await page.locator('#figure').getAttribute('src'), '/art/claude-original-hero.webp')
  await page.locator('#figure').evaluate(img => img.decode())
  await page.setViewportSize({ width:268, height:334 })
  for (const target of ['#mode','#resume','#switcher','#figure']) await fits(page, target)
  await shot(page, 'pet-compact')
  await choose(page, 'DeepSeek')
  await page.locator('#resume').click()
  assert.equal(await input.inputValue(), '还没发送的草稿')
  await fits(page, '#send')
  await fits(page, '#draft')
  await input.fill('')
  await page.getByRole('button', { name:'提醒', exact:true }).click()
  assert.match(await input.inputValue(), /^\/提醒 /)
  await page.getByRole('button', { name:'发送', exact:true }).click()
  await page.locator('article.assistant').waitFor()
  await page.locator('#status').waitFor({state:'hidden'})
  await shot(page, 'pet-compact-conversation')
  assert.ok(urls.every(u => u.pathname !== '/api/state' || u.searchParams.get('view') === 'pet'))
  assert.ok(!urls.some(u => ['/stage','/api/stage'].includes(u.pathname)))
})

test('picture-in-picture keeps the same draft and restores the chat when closed', async t => {
  const { page, url } = await workspace(t)
  await page.goto(url + '/pet?role=claude')
  await page.locator('#figure').waitFor()
  if (!await page.locator('#pin').isVisible()) return t.skip('Document Picture-in-Picture unavailable')
  const settings = await page.context().newPage()
  await settings.goto(url)
  await settings.evaluate(() => localStorage.setItem('bh-skin', 'signal'))
  await page.locator('html[data-skin=signal]').waitFor()
  await page.locator('#draft').fill('同一份草稿')
  await page.locator('#pin').click()
  await page.getByText('返回此窗口').waitFor()
  await page.waitForFunction(() => window.documentPictureInPicture.window.document.styleSheets.length > 0)
  const contents = await page.evaluate(() => {
    const view = window.documentPictureInPicture.window.document
    return [view.documentElement.dataset.skin, view.querySelector('#draft').value, view.querySelector('#name').textContent,
      view.defaultView.getComputedStyle(view.querySelector('main')).display]
  })
  assert.deepEqual(contents, ['signal','同一份草稿','Claude','flex'])
  await settings.evaluate(() => {
    localStorage.setItem('bh-skin', 'plain')
    localStorage.setItem('bh-theme', 'dark')
  })
  await page.waitForFunction(() => window.documentPictureInPicture.window.document
    .querySelector('html[data-skin=plain][data-theme=dark]'))
  await page.evaluate(() => window.documentPictureInPicture.window.document.querySelector('#theme').click())
  // The settings tab applies the change on its asynchronous storage event.
  await settings.locator('html[data-skin=plain][data-theme=light]').waitFor()
  assert.equal(await settings.evaluate(() => localStorage.getItem('bh-theme')), 'light')
  await page.getByText('返回此窗口').click()
  await page.locator('#draft').waitFor()
  assert.equal(await page.locator('#draft').inputValue(), '同一份草稿')
  assert.equal(await page.locator('html').getAttribute('data-skin'), 'plain')
  assert.equal(await page.locator('html').getAttribute('data-theme'), 'light')
})

test('a 340 by 512 floating window separates the quiet caption, full portrait and resume button', async t => {
  const { page, url } = await workspace(t)
  await page.goto(url + '/pet?role=gpt')
  await page.locator('#figure').waitFor()
  if (!await page.locator('#pin').isVisible()) return t.skip('Document Picture-in-Picture unavailable')
  await page.locator('#draft').fill('给 GPT 的草稿')
  await page.locator('#mode').click()
  const [pip] = await Promise.all([page.context().waitForEvent('page'), page.locator('#pin').click()])
  await pip.setViewportSize({ width:340,height:512 })
  await pip.locator('#invitation').getByText('聊天记录和草稿已隐藏').waitFor()
  await pip.locator('#figure').evaluate(image => image.decode())
  await pip.waitForFunction(() => document.styleSheets.length > 0)
  const caption = await pip.locator('.intro').boundingBox()
  const figure = await pip.locator('#figure').boundingBox()
  const resume = await pip.locator('#resume').boundingBox()
  assert.ok(caption.y + caption.height <= figure.y, 'portrait covers the quiet caption')
  assert.ok(figure.y + figure.height <= resume.y, 'resume button covers the portrait')
  await fits(pip, '#resume')
  await shot(pip, 'pip-gpt-quiet')
  await choose(pip, 'Claude')
  await pip.locator('#resume').click()
  assert.equal(await pip.locator('#draft').inputValue(), '')
  await choose(pip, 'GPT')
  assert.equal(await pip.locator('#draft').inputValue(), '给 GPT 的草稿')
  await page.getByText('返回此窗口').click()
  await page.locator('#draft').waitFor()
  assert.equal(await page.locator('#draft').inputValue(), '给 GPT 的草稿')
})

test('appearance follows the house without clearing drafts or exposing quiet conversations', async t => {
  const { page, url } = await workspace(t)
  const settings = await page.context().newPage()
  await settings.goto(url)
  await page.goto(url + '/pet?role=deepseek')
  await page.locator('#figure').waitFor()
  assert.equal(await page.locator('html').getAttribute('data-skin'), 'coast')
  await page.locator('#draft').fill('还需要确认')
  for (const [width,height] of [[384,594],[268,334],[300,634]]) {
    await page.setViewportSize({width,height})
    assert.ok(await page.locator('.intro').evaluate(intro => {
      const text = intro.getBoundingClientRect()
      const figure = document.querySelector('#figure').getBoundingClientRect()
      return text.right <= figure.left || text.bottom <= figure.top
    }), 'greeting overlaps the illustration at ' + width)
  }
  await page.setViewportSize({width:384,height:594})
  await page.locator('#mode').click()
  for (const skin of ['coast', 'signal', 'plain']) {
    for (const theme of ['light','dark']) {
      await settings.evaluate(([skin,theme]) => {
        localStorage.setItem('bh-skin',skin)
        localStorage.setItem('bh-theme',theme)
      }, [skin,theme])
      await page.locator('html[data-skin=' + skin + '][data-theme=' + theme + ']').waitFor()
      assert.equal(await page.locator('#draft').isVisible(), false)
      assert.equal(await page.getByRole('log').count(), 0)
      for (const target of ['#resume','#mode','#figure']) await fits(page,target)
      await shot(page,'quiet-' + skin + '-' + theme)
    }
  }
  await page.locator('#resume').click()
  assert.equal(await page.locator('#draft').inputValue(), '还需要确认')
  await page.reload()
  await page.locator('#figure').waitFor()
  assert.equal(await page.locator('html').getAttribute('data-skin'), 'plain')
  assert.equal(await page.locator('html').getAttribute('data-theme'), 'dark')
})

test('preview uses only local examples and the transparent source follows explicit publication and withdrawal', async t => {
  const { page, post, url } = await workspace(t, 970, 560)
  const paths = []
  page.on('request', request => paths.push(new URL(request.url()).pathname))
  await post('chat', { role:'claude', text:'这行私聊不能公开' })
  await post('stage', { role:'gpt', text:'可以公开的第一句' })
  await page.goto(url + '/live?preview=1&role=deepseek')
  await page.getByText('DeepSeek', { exact:true }).last().waitFor()
  assert.equal(await page.locator('#speaker').innerText(), 'DeepSeek')
  await shot(page,'preview-night')
  await fits(page, '#figure')
  await page.getByRole('button', { name:'Claude' }).click()
  await page.getByRole('button', { name:'浅色' }).click()
  await page.setViewportSize({ width:340, height:468 })
  await shot(page,'preview-day')
  assert.equal(await page.locator('#speaker').innerText(), 'Claude')
  assert.ok(!paths.includes('/stage'))
  assert.doesNotMatch(await page.locator('body').innerText(), /这行私聊|可以公开|ON AIR/)
  const state = await (await page.request.get(url + '/api/state')).json()
  await page.goto(url + '/live?stage=' + state.stageId)
  await page.getByText('可以公开的第一句').waitFor()
  assert.equal(await page.locator('#speaker').innerText(), 'GPT')
  assert.equal(await page.getByRole('button').count(), 0)
  await shot(page,'live-caption')
  await post('stage', { role:'deepseek', text:'海'.repeat(120) })
  await page.setViewportSize({ width:320, height:116 })
  await page.getByText('海'.repeat(120)).waitFor()
  await fits(page, '#stage')
  await shot(page,'live-compact')
  await post('stage', { clear:true })
  await page.locator('#stage').waitFor({ state:'hidden' })
  assert.equal(await page.locator('#subtitle').textContent(), '')
  const guest = await post('roles', { name:'晚晴', description:'私密设定' })
  await post('stage', { role:guest.id, text:'仅此一句公开' })
  await page.getByText('仅此一句公开').waitFor()
  assert.equal(await page.locator('#speaker').innerText(), '晚晴')
  assert.equal(await page.locator('#avatar').getAttribute('src'), null)
  assert.ok(paths.every(path => !path.startsWith('/api/')))
  assert.doesNotMatch(await page.locator('body').innerText(), /这行私聊|私密设定|ON AIR/)
  await page.route('**/stage?*', route => route.abort())
  await page.locator('#stage').waitFor({ state:'hidden' })
  assert.equal(await page.locator('#speaker').textContent(), '')
})

test('a brief public cue expires locally, including when the next feed response is late', async t => {
  const { page, url } = await workspace(t, 640, 360)
  const cue = { id:'test-public', role:'claude', text:'短暂显示的公开台词' }
  await page.route('**/stage', route => {
    if (cue.expiresAt) return // Leave the next poll pending until after the local deadline.
    cue.expiresAt = Date.now() + 1700
    return route.fulfill({ json:{ cue } })
  })
  await page.goto(url + '/live?theme=light')
  await page.getByText(cue.text).waitFor()
  await shot(page, 'live-light')
  await page.locator('#stage').waitFor({ state:'hidden' })
  assert.ok(Date.now() >= cue.expiresAt - 50 && Date.now() < cue.expiresAt + 750)
  assert.equal(await page.locator('#subtitle').textContent(), '')
})

test('a private resident keeps their own portrait and a failed send preserves the draft', async t => {
  const { page, url, post } = await workspace(t, 305, 438)
  const guest = await post('roles', { name:'南岸书坊的第一位读者', description:'喜欢读书' })
  await page.goto(url + '/pet?role=' + guest.id)
  await page.locator('#figure').waitFor()
  assert.equal(await page.locator('#figure').getAttribute('src'), '/art/guest.svg')
  await shot(page, 'pet-guest')
  await page.route('**/api/chat', route => route.abort())
  await page.locator('#draft').fill('请保留我的草稿')
  await page.locator('#send').click()
  await page.getByText(/草稿已保留/).waitFor()
  assert.equal(await page.locator('#draft').inputValue(), '请保留我的草稿')
})

test('a private reply is never read by a remote voice', async () => {
  const { createReader } = await import('../web/pet.mjs')
  const voices = [{ lang:'zh-CN', localService:false }]
  const spoken = [], events = []
  const reader = createReader({
    getVoices:() => voices,
    speak:line => spoken.push(line),
  }, class { constructor(text) { this.text = text } }, (...args) => events.push(args))
  reader.speak('私人消息')
  assert.deepEqual(spoken, [])
  assert.deepEqual(events, [[false,true]])
  voices.push({ lang:'zh-HK', localService:true })
  reader.speak('使用设备语音')
  assert.equal(spoken[0].voice, voices[1])
  assert.equal(spoken[0].lang, 'zh-HK')
})
