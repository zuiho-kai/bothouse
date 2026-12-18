// Optional: node --test next/test/pet-window-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { randomUUID } = require('node:crypto')
const { test } = require('node:test')
const { chromium } = require('playwright')

test('reopening the named pet keeps each unsent draft inside the current account and window', async t => {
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
    assert.ok(response.ok(), await response.text())
  }
  await login('me')
  const main = await context.newPage()
  await main.goto(house.url + '/#chat/gpt')
  const selected = name => main.locator('#screenTitle').getByText(name,{ exact:true }).waitFor()
  await selected('GPT')
  const open = main.locator('#openPet')
  const [pet] = await Promise.all([main.waitForEvent('popup'), open.click()])
  await pet.setViewportSize({ width:384,height:594 })
  const draft = pet.locator('#draft')
  const ready = async name => {
    await pet.locator('#name').getByText(name,{ exact:true }).waitFor()
    await pet.locator('#status').waitFor({ state:'hidden' })
  }
  const choose = async name => {
    await pet.locator('#switcher').click()
    await pet.locator('#roles').getByText(name,{ exact:true }).click()
    await ready(name)
  }
  await ready('GPT')
  await draft.fill('给 GPT 的草稿')
  await pet.evaluate(() => {
    addEventListener('message', event => { window.reopened = event.data },{ once:true })
  })
  await open.click()
  await pet.waitForFunction(() => window.reopened)
  assert.deepEqual(await pet.evaluate(() => window.reopened), { type:'bothouse:pet-role', role:'gpt', owner:'me' })
  assert.equal(await draft.inputValue(), '给 GPT 的草稿')
  assert.equal(context.pages().length, 2)
  await main.reload()
  await selected('GPT')
  await open.click()
  await ready('GPT')
  assert.equal(await draft.inputValue(), '给 GPT 的草稿')
  assert.equal(context.pages().length, 2)

  await pet.evaluate(() => {
    const data = { type:'bothouse:pet-role', role:'claude', owner:'me' }
    dispatchEvent(new MessageEvent('message',{ origin:'https://example.invalid', data }))
    dispatchEvent(new MessageEvent('message',{ origin:location.origin, data:{ ...data, owner:'other' } }))
  })
  assert.equal(await pet.locator('#name').textContent(), 'GPT')
  await main.locator('#roles').getByText('Claude',{ exact:true }).click()
  await selected('Claude')
  await open.click()
  await ready('Claude')
  assert.equal(await draft.inputValue(), '')
  await draft.fill('给 Claude 的草稿')
  await choose('GPT')
  assert.equal(await draft.inputValue(), '给 GPT 的草稿')
  await open.click()
  await ready('Claude')
  assert.equal(await draft.inputValue(), '给 Claude 的草稿')

  await Promise.all([pet.waitForEvent('load'), login('other')])
  await ready('Claude')
  assert.equal(await draft.inputValue(), '')
  await choose('GPT')
  assert.equal(await draft.inputValue(), '')
  assert.ok(await pet.evaluate(() => [localStorage,sessionStorage].every(store => !JSON.stringify(store).includes('草稿'))))
  assert.deepEqual(errors, [])
})
