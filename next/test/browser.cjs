// Optional UI smoke test. Run with Playwright and a local Chrome installation.
const assert = require('node:assert/strict')
const { test } = require('node:test')
const { chromium } = require('playwright')

test('a crowded notebook cannot push chat off screen or prevent a shared memory', async t => {
  const { start } = await import('../start.mjs')
  const browser = await chromium.launch({ channel:'chrome', headless:true })
  // Close the polling tab and Chrome's preconnected sockets before draining HTTP.
  t.after(() => browser.close())
  const house = await start({ port:0 })
  t.after(() => house.close())
  const page = await browser.newPage()
  const errors = []
  page.on('pageerror', error => errors.push(error.message))
  for (let i = 0; i < 15; i++) {
    const response = await page.request.post(house.url + '/api/jobs', { data:{ role:'yu', kind:'inventory' } })
    assert.ok(response.ok())
  }
  await page.goto(house.url)
  await page.locator('#roles button').first().waitFor()
  await page.locator('[data-page=jobs]').click()
  await page.locator('#notices .log').nth(14).waitFor()
  for (const width of [1360, 960, 860, 390, 320]) {
    await page.setViewportSize({ width, height:868 })
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    if (width > 820) {
      assert.ok(await page.locator('#composer').evaluate(el => el.getBoundingClientRect().bottom <= innerHeight))
      assert.ok(await page.locator('#notices').evaluate(el => el.scrollHeight > el.clientHeight))
    }
  }

  await page.setViewportSize({width:1360, height:868})
  await page.getByRole('button',{name:'小雨',exact:true}).click()
  await page.locator('#menuTip').click()
  await page.locator('#messages').getByText('茶单.md 第 3 行',{exact:false}).waitFor()
  await page.locator('#brew').click()
  await page.locator('[data-cup=yu]').click()
  await page.locator('#fields').getByText('小雨',{exact:false}).waitFor()
  await page.locator('#confirm').click()
  await page.locator('#addRole').click()
  await page.getByLabel('名字',{exact:true}).fill('青禾')
  await page.getByLabel('角色设定',{exact:true}).fill('喜欢画画')
  await page.locator('#confirm').click()
  await page.locator('#visitor').click()
  await page.locator('#confirm').click()
  await page.locator('#sheet').waitFor({ state:'hidden' })
  await page.locator('#notices').getByText('小夏和青禾',{exact:false}).waitFor()
  await page.locator('#text').fill('/小屋')
  await page.locator('#text').press('Enter')
  await page.locator('#messages').getByText('小夏和青禾',{exact:false}).waitFor()
  assert.deepEqual(errors,[])
})
