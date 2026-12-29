// Optional: node --test next/test/pet-session-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { randomUUID } = require('node:crypto')
const { test } = require('node:test')
const { chromium } = require('playwright')

for (const floating of [false,true]) test('a new account hides the last draft before the next poll in ' +
  (floating ? 'picture-in-picture' : 'the desktop window'), async t => {
  const { start } = await import('../start.mjs')
  const users = { me:{ webToken:randomUUID() }, other:{ webToken:randomUUID() } }
  const house = await start({ port:0, config:{ life:false, users } })
  let browser
  t.after(async () => {
    await browser?.close()
    await house.close()
  })
  browser = await chromium.launch({ channel:'chrome', headless:true })
  const context = await browser.newContext({ viewport:{ width:1440,height:900 }, locale:'zh-CN' })
  context.setDefaultTimeout(15000)
  const errors = []
  context.on('page', page => page.on('pageerror', e => errors.push(e.message)))
  async function login(owner) {
    const response = await context.request.post(house.url + '/api/login', { data:{ token:users[owner].webToken } })
    assert.ok(response.ok())
  }
  await login('me')
  const home = await context.newPage()
  await home.goto(house.url + '/#chat/gpt')
  await home.locator('#screenTitle').getByText('GPT',{ exact:true }).waitFor()
  const open = home.locator('#openPet')
  const [pet] = await Promise.all([home.waitForEvent('popup'),open.click()])
  await pet.locator('#figure').waitFor()
  await pet.locator('#draft').fill('账号甲的草稿')
  let pip
  if (floating) {
    if (!await pet.locator('#pin').isVisible()) return t.skip('Document Picture-in-Picture unavailable')
    const [window] = await Promise.all([context.waitForEvent('page'),pet.locator('#pin').click()])
    pip = window
    await pip.locator('#draft').waitFor()
  }
  // Keep the old session's conditional poll in flight across login. A fresh request still reaches the server.
  await pet.route('**/api/state?*', route => {
    if (!route.request().headers()['if-none-match']) return route.continue()
  })
  const visible = []
  await pet.exposeFunction('observeDraft', shown => visible.push(shown))
  await pet.evaluate(() => {
    const view = window.documentPictureInPicture?.window?.document || document
    const draft = view.querySelector('#draft')
    // Registered after the app's listener. Check synchronously before a navigation can hide the problem.
    addEventListener('message', event => {
      if (event.data?.type === 'bothouse:pet-role') window.observeDraft(draft.checkVisibility())
    })
  })

  await login('other')
  await home.reload()
  await home.locator('#identity').getByText('other',{ exact:true }).waitFor()
  if (floating) await home.locator('#roles').getByText('Claude',{ exact:true }).click()
  await home.locator('#screenTitle').getByText(floating ? 'Claude' : 'GPT',{ exact:true }).waitFor()
  assert.equal(await (pip || pet).locator('#draft').inputValue(), '账号甲的草稿')
  let snapshot
  pet.on('response', r => {
    if (r.url().includes('/api/state?') && r.status() === 200) snapshot = r
  })
  await open.click()
  await t.waitFor(() => assert.equal(visible.length,1),{ timeout:5000 })
  assert.deepEqual(visible,[false])
  await t.waitFor(() => assert.ok(snapshot),{ timeout:10000 })
  assert.equal((await snapshot.json()).owner,'other')
  await pet.locator('#name').getByText(floating ? 'Claude' : 'GPT',{ exact:true }).waitFor()
  await pet.locator('#figure').waitFor()
  assert.equal(await pet.locator('#draft').inputValue(),'')
  if (pip) assert.ok(pip.isClosed())
  assert.equal(context.pages().length,2)
  assert.deepEqual(errors,[])
})
