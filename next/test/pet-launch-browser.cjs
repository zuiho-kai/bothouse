// Optional: node --test next/test/pet-launch-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { test } = require('node:test')
const { chromium } = require('playwright')

async function workspace(t) {
  const { start } = await import('../start.mjs')
  const house = await start({ port:0, config:{ life:false } })
  let browser
  const load = Promise.withResolvers()
  const errors = []
  t.after(async () => {
    load.resolve()
    await browser?.close()
    await house.close()
    assert.deepEqual(errors, [])
  })
  browser = await chromium.launch({ channel:'chrome', headless:true })
  const context = await browser.newContext({ viewport:{ width:1440, height:900 }, locale:'zh-CN' })
  context.setDefaultTimeout(15_000)
  context.on('page', page => page.on('pageerror', e => errors.push(e.message)))
  const main = await context.newPage()
  await main.goto(house.url + '/#chat/gpt')
  await main.locator('#screenTitle').getByText('GPT',{ exact:true }).waitFor()
  return { main, open:main.locator('#openPet'), load }
}

test('opening a newly added resident in the same pet protects the old draft and sends to the new resident', async t => {
  const { main, open, load } = await workspace(t)
  const [pet] = await Promise.all([main.waitForEvent('popup'), open.click()])
  await pet.locator('#name').getByText('GPT',{ exact:true }).waitFor()
  const draft = pet.locator('#draft')
  await draft.fill('只给 GPT 的草稿')

  // Hold all pet snapshots while the main window creates and opens the new resident.
  await pet.route('**/api/state?**', async route => {
    await load.promise
    await route.continue()
  })
  await main.locator('#addRole').click()
  const dialog = main.getByRole('dialog')
  await dialog.getByLabel('名字').fill('小舟')
  await dialog.getByLabel('角色设定').fill('喜欢散步')
  await dialog.getByRole('button',{ name:'添加并开始对话' }).click()
  await main.locator('#screenTitle').getByText('小舟',{ exact:true }).waitFor()
  const id = new URL(main.url()).hash.split('/').at(-1)
  await pet.evaluate(() => {
    addEventListener('message', event => { window.reopened = event.data.role }, { once:true })
  })
  await open.click()
  await pet.waitForFunction(id => window.reopened === id, id)
  assert.ok(await pet.locator('#send').isDisabled(), 'old draft must not be sendable while switching residents')
  assert.ok(await draft.isDisabled())
  load.resolve()
  await pet.locator('#name').getByText('小舟',{ exact:true }).waitFor()
  await pet.locator('#status').waitFor({ state:'hidden' })
  assert.equal(await draft.inputValue(), '')
  await draft.fill('/帮助')
  const [response] = await Promise.all([pet.waitForResponse('**/api/chat'), pet.locator('#send').click()])
  assert.ok(response.ok())
  assert.deepEqual(response.request().postDataJSON(), { role:id, text:'/帮助', source:'pet' })
  await pet.locator('#switcher').click()
  await pet.locator('#roles').getByText('GPT',{ exact:true }).click()
  await pet.locator('#name').getByText('GPT',{ exact:true }).waitFor()
  assert.equal(await draft.inputValue(), '只给 GPT 的草稿')
})

test('reopening the pet before its first snapshot selects the latest resident', async t => {
  const { main, open, load } = await workspace(t)
  const first = '**/api/state?role=gpt&view=pet'
  await main.context().route(first, async route => {
    await load.promise
    await route.continue()
  })
  const [pet] = await Promise.all([main.waitForEvent('popup'), main.context().waitForEvent('request', {
    predicate:request => request.url().endsWith('/api/state?role=gpt&view=pet'),
  }), open.click()])
  await main.locator('#roles').getByText('Claude',{ exact:true }).click()
  await main.locator('#screenTitle').getByText('Claude',{ exact:true }).waitFor()
  await open.click()
  await pet.locator('#name').getByText('Claude',{ exact:true }).waitFor()
  const late = pet.waitForResponse(first)
  load.resolve()
  await (await late).finished()
  assert.equal(await pet.locator('#name').textContent(), 'Claude')
  assert.equal(main.context().pages().length, 2)
})
