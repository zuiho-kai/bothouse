// Optional: node --test next/test/town-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { after, before, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel: 'chrome', headless: true }) })
after(() => browser?.close())

const button = (root, name) => root.getByRole('button', { name, exact: typeof name === 'string' })

async function workspace(t) {
  const { start } = await import('../start.mjs')
  let now = Date.now()
  const service = await start({ port: 0, config: { life: false }, now: () => now })
  const page = await browser.newPage({ locale: 'zh-CN', viewport: { width: 1440, height: 900 }, reducedMotion: 'reduce' })
  page.setDefaultTimeout(10000)
  const errors = []
  page.on('pageerror', e => errors.push(e.message))
  page.on('response', r => { if (r.status() >= 400) errors.push(r.status() + ' ' + r.url()) })
  t.after(async () => {
    await page.close()
    await service.close()
    assert.deepEqual(errors, [])
  })
  await page.goto(service.url + '/#town')
  await page.locator('.town-map').waitFor()
  return { page, advance: async ms => {
    now += ms
    await page.reload()
    await page.locator('.town-map').waitFor()
  } }
}

test('the map remains interactive at mobile sizes and in expanded view', async t => {
  const { page } = await workspace(t)
  await page.getByLabel('小镇光景').selectOption('night')
  await button(page, '展开地图').click()
  assert.ok(await page.locator('.town-panel').isHidden())
  await button(page, '查看咖啡馆').click()
  await page.getByLabel('邀请哪位朋友').selectOption('gpt')
  await button(page, '约朋友见面').click()
  await page.locator('.town-feedback').waitFor()
  assert.equal(await page.locator('.town-actor[data-place=cafe]').count(), 2)
  for (const [width, height, skin] of [[1440, 900, 'coast'], [1024, 768, 'signal'], [768, 900, 'plain'], [375, 800, 'coast'], [320, 568, 'signal']]) {
    await page.setViewportSize({ width, height })
    await page.evaluate(value => { document.documentElement.dataset.skin = value }, skin)
    const map = page.locator('.town-page .town-map')
    await page.locator('#page').evaluate(node => { node.scrollTop = 0 })
    const missed = await map.evaluate(node =>
      [...node.querySelectorAll('.town-point,.town-actor')].filter(el => {
        const r = el.getBoundingClientRect()
        return !el.contains(document.elementFromPoint(r.left + r.width/2, r.top + r.height/2))
      }).map(el => el.getAttribute('aria-label')))
    assert.deepEqual(missed, [], 'map hit targets at ' + width)
    assert.equal(await page.locator('#page').evaluate(n => n.scrollWidth - n.clientWidth), 0)
  }
  const roster = page.getByRole('group', { name: '切换小镇角色' })
  await button(roster, 'GPT').click()
  assert.equal(await page.locator('.town-profile h2').textContent(), 'GPT')
  await button(page, '查看家').click()
  await button(page, '结束活动并回家').click()
  await page.locator('.town-feedback').waitFor()
  assert.equal(await page.locator('.town-actor[data-place=cafe]').count(), 0)
})

test('previewing a destination leaves feet, current location and all landmarks in place', async t => {
  const { page } = await workspace(t)
  const current = page.locator('.town-point[aria-current=location]')
  const destination = page.locator('.town-point[aria-pressed=true]')
  const marks = () => page.locator('.town-point').evaluateAll(points =>
    points.map(p => [p.dataset.place, p.offsetLeft, p.offsetTop]))
  await button(page, '查看家').click()
  const before = await marks()
  await button(page, '查看钓鱼台').click()
  assert.equal(await current.getAttribute('data-place'), 'home')
  assert.equal(await destination.getAttribute('data-place'), 'fish')
  assert.deepEqual(await marks(), before)
  await button(page, '开始钓鱼').click()
  await page.locator('.town-feedback').waitFor()
  assert.equal(await current.getAttribute('data-place'), 'fish')
  assert.deepEqual(await marks(), before)
  for (const [width, height] of [[1440, 900], [375, 800]]) {
    await page.setViewportSize({ width, height })
    const [x, y] = await page.locator('.town-actor[aria-pressed=true]').evaluate(actor => {
      const art = document.querySelector('.town-land').getBoundingClientRect()
      const r = actor.getBoundingClientRect()
      return [(r.x + r.width/2 - art.x) / art.width, (r.bottom - art.y) / art.height]
    })
    assert.ok(x >= .64 && x <= .83 && y >= .66 && y <= .70, 'feet rest on the pier at ' + width)
  }
})

test('fish, sell, cook and revisit the same resident’s journal in chat', async t => {
  const { page, advance } = await workspace(t)
  await page.getByLabel('小镇光景').selectOption('day')
  await button(page, '查看钓鱼台').click()
  await button(page, '开始钓鱼').click()
  await page.locator('.town-progress time').waitFor()
  await advance(61_000)
  assert.equal(await page.getByLabel('小镇光景').inputValue(), 'day')
  await button(page, '厨房').click()
  await button(page, /^出售.*6 小镇币/).click()
  await page.locator('.town-coins').filter({hasText: '6 币'}).waitFor()
  await button(page, /^烹饪/).click()
  await page.locator('.town-meal').waitFor()
  await button(page, '收藏').click()
  assert.equal(await page.locator('.town-collection section').first().locator('small').textContent(), '暂无记录')
  const entry = page.locator('.town-journal article').first()
  assert.match(await entry.locator('p').textContent(), /香煎/)
  await button(entry, '聊一聊').click()
  await page.locator('#chatEntry #text').waitFor()
  assert.equal(await page.locator('#text').inputValue(), '今天的小镇手记')
  assert.equal(await page.locator('#actor').inputValue(), 'claude')
})
