// Optional: node --test next/test/pet-receipt-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { join } = require('node:path')
const { before, after, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel:'chrome' }) })
after(() => browser?.close())

// Keep the real queue, receipt delivery and polling. Only the model is local test data.
async function workspace(t) {
  const { start } = await import('../start.mjs')
  const house = await start({
    port:0, config:{ life:false, users:{ me:{ models:{ Ana:{} } } } },
    execute:async () => '周六晚上七点，北门集合。',
  })
  const context = await browser.newContext({ viewport:{ width:384, height:594 }, locale:'zh-CN' })
  t.after(async () => {
    await context.close()
    await house.close()
  })
  const pet = await context.newPage()
  const requests = [], errors = []
  pet.on('pageerror', e => errors.push(e.message))
  pet.on('request', request => {
    const url = new URL(request.url())
    if (url.pathname.startsWith('/api/')) requests.push([url.pathname, url.searchParams.get('view')])
  })
  t.after(() => {
    assert.deepEqual(errors, [])
    assert.ok(requests.length && requests.every(([path,view]) => path === '/api/state' && view === 'pet'))
  })
  await pet.goto(house.url + '/pet?role=gpt')
  await pet.locator('#figure').waitFor()
  async function post(action, body) {
    const response = await context.request.post(house.url + '/api/' + action, { data:{ role:'gpt', ...body } })
    assert.ok(response.ok(), await response.text())
    return response.json()
  }
  return { pet, post, url:house.url }
}

async function shot(page, name) {
  if (process.env.BH_PET_SHOTS) await page.screenshot({ path:join(process.env.BH_PET_SHOTS, name + '.png') })
}

test('a pet receipt keeps its own version and opens the current task without losing a private draft', async t => {
  const { pet, post, url } = await workspace(t)
  await pet.locator('#draft').fill('还有话没写完')
  const task = { kind:'model', model:'Ana', device:'local', text:'核对放映时间' }
  const { id } = await post('jobs', task)
  const receipt = pet.locator('article.notice').first()
  await receipt.waitFor()
  const open = receipt.getByRole('link', { name:'查看当前任务' })
  assert.equal(await open.count(), 1)
  assert.equal(await open.getAttribute('href'), url + '/#jobs/' + id)
  await post('change', { id, revision:1, op:'revise', patch:{ text:'核对入场地点' } })
  await pet.locator('article.notice').nth(1).waitFor()
  assert.match(await receipt.innerText(), /回执 · v1/)
  assert.match(await pet.locator('article.notice').nth(1).innerText(), /回执 · v2/)
  await shot(pet,'pet-receipt')
  const [detail] = await Promise.all([pet.context().waitForEvent('page'), open.click()])
  await detail.waitForURL(url + '/#jobs/' + id)
  await detail.locator('.detail').getByRole('heading', { name:'核对入场地点' }).waitFor()
  assert.match(await detail.locator('.detail').innerText(), /v2/)
  await detail.close()
  assert.equal(await pet.locator('#draft').inputValue(), '还有话没写完')
  await post('jobs', { ...task, role:'claude', text:'仅 Claude 可见的通知' })
  await pet.locator('#unread').waitFor()
  assert.doesNotMatch(await pet.locator('body').innerText(), /仅 Claude/)
  assert.equal(await pet.locator('article.notice a').count(), 2)
  await pet.locator('#mode').click()
  assert.equal(await pet.getByRole('link').count(), 0)
  await pet.locator('#switcher').click()
  await pet.getByRole('navigation').getByRole('button', { name:/Claude/ }).click()
  await pet.locator('#resume').click()
  await pet.locator('.notice').filter({ hasText:'仅 Claude' }).waitFor()
  assert.equal(await pet.locator('article.notice a').count(), 1)
  assert.equal(await pet.locator('a[href$="' + id + '"]').count(), 0)
  await pet.setViewportSize({ width:268, height:334 })
  await pet.locator('#theme').click()
  const link = pet.locator('article.notice a')
  await link.scrollIntoViewIfNeeded()
  assert.ok(await link.evaluate(a => {
    const box = a.getBoundingClientRect()
    const log = document.querySelector('#history').getBoundingClientRect()
    return box.left >= log.left && box.right <= log.right && box.top >= log.top && box.bottom <= log.bottom
  }))
  await shot(pet,'pet-receipt-compact')
})

test('a newly delivered group receipt opens its exact collaboration group from the floating pet', async t => {
  const { pet, post, url } = await workspace(t)
  if (!await pet.locator('#pin').isVisible()) return t.skip('Document Picture-in-Picture unavailable')
  const { hive } = await (await pet.request.get(url + '/api/state?view=hive')).json()
  const agent = hive.agents.find(a => a.kind === 'model').id
  const group = await post('hive', { op:'create', mode:'chat', members:[agent], title:'海风影展', goal:'安排放映' })
  await pet.locator('#pin').click()
  await pet.getByText('返回此窗口').waitFor()
  await post('hive', { op:'task', id:group.id, assignee:agent, title:'集合地点', detail:'写下集合地点' })
  await pet.waitForFunction(() => window.documentPictureInPicture.window.document.querySelector('article.notice'))
  const info = await pet.evaluate(() => {
    const a = window.documentPictureInPicture.window.document.querySelector('.notice a')
    return a && [a.textContent, a.href]
  })
  assert.deepEqual(info, ['查看协作群', url + '/#group/' + group.id])
  const [groupPage] = await Promise.all([
    pet.context().waitForEvent('page'),
    pet.evaluate(() => window.documentPictureInPicture.window.document.querySelector('.notice a').click()),
  ])
  await groupPage.waitForURL(url + '/#group/' + group.id)
  await groupPage.locator('.bh-group').getByRole('heading', { name:'海风影展' }).waitFor()
  await groupPage.close()
  await pet.getByText('返回此窗口').click()
  await pet.getByRole('link', { name:'查看协作群' }).waitFor()
  await shot(pet,'pet-receipt-group')
})
