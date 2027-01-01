// node --test next/test/room-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { test } = require('node:test')
const { chromium } = require('playwright')

async function apartment(t) {
  const { start } = await import('../start.mjs')
  let now = new Date(2026, 3, 1, 16, 59, 50).getTime()
  const server = await start({ port:0, config:{ life:false }, now:()=>now })
  const browser = await chromium.launch({ channel:'chrome', headless:true })
  const page = await browser.newPage({ locale:'zh-CN' })
  const errors = []
  page.on('pageerror', e=>errors.push(e.message))
  page.setDefaultTimeout(15_000)
  t.after(async ()=>{
    await browser.close()
    await server.close()
    assert.deepEqual(errors, [])
  })
  const act = async (resident, action, partner)=>{
    const result = await page.request.post(server.url + '/api/town', { data:{ resident, action, partner } })
    assert.ok(result.ok(), await result.text())
  }
  const room = page.locator('.studio')
  const outside = page.locator('.room-outings')
  const enter = async ()=>{
    await page.goto(server.url + '/#space')
    await room.waitFor()
  }
  return { page, room, outside, enter, act, url:server.url, advance:ms=>{ now += ms } }
}

test('coming home replaces an old departure promise on the welcome page', async t=>{
  const { page, url, advance } = await apartment(t)
  const reply = await page.request.post(url + '/api/chat', { data:{ role:'gpt', text:'去旅行' } })
  assert.match((await reply.json()).reply,/三分钟后回来/)
  await page.goto(url)
  await page.getByRole('button',{name:'切换到 GPT'}).click()
  await page.locator('#hello').filter({hasText:'GPT'}).waitFor()
  const next = page.locator('#continuation .list-row')
  assert.match(await next.innerText(),/预计.*17:02/)
  advance(181_000)
  await next.filter({hasText:'带回了'}).waitFor()
  assert.doesNotMatch(await next.innerText(),/三分钟后|预计/)
  assert.match(await page.locator('#home .visit').innerText(),/GPT · 在家/)
  await next.click()
  await page.locator('.town-profile h2').getByText('GPT').waitFor()
})

test('a traveler leaves the apartment, can still chat and returns on the next poll', async t=>{
  const { page, room, outside, enter, act, advance } = await apartment(t)
  await act('deepseek','travel')
  await enter()
  const seat = room.getByRole('button',{ name:'和DeepSeek对话' })
  assert.equal(await seat.count(),0)
  await outside.getByText('去白沙湾旅行').waitFor()
  await outside.getByRole('button',{ name:'前往小镇查看DeepSeek' }).click()
  await page.locator('.town-profile h2').getByText('DeepSeek').waitFor()
  await enter()
  await outside.getByRole('button',{ name:'和DeepSeek对话' }).click()
  await page.waitForURL('**/#chat/deepseek')
  await enter()
  await outside.getByText('去白沙湾旅行').waitFor()
  advance(181_000)
  await seat.waitFor()
  assert.equal(await outside.getByText('去白沙湾旅行').count(),0)
  // The 17:00 walk sets place to fish without starting a fishing trip.
  await outside.getByText('在钓鱼台').waitFor()
  assert.equal(await outside.getByText('湖边钓鱼').count(),0)
})

test('a cafe visit moves both friends and a new resident can leave a growing plant behind', async t=>{
  const { page, room, outside, enter, act } = await apartment(t)
  await page.setViewportSize({ width:320, height:680 })
  await act('claude','visit','gpt')
  await act('deepseek','fish')
  await enter()
  assert.equal(await room.locator('.room-seat').count(),0)
  for (const note of ['和GPT喝咖啡','和Claude喝咖啡','湖边钓鱼']) await outside.getByText(note).waitFor()
  await page.locator('.people-list').getByRole('button',{ name:'添加角色' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('名字').fill('小舟')
  await dialog.getByLabel('角色设定').fill('喜欢散步')
  await dialog.getByRole('button',{ name:'加入共居空间' }).click()
  const guest = room.getByRole('button',{ name:'和小舟对话' })
  await guest.waitFor()
  // refresh() renders the new seat before select() finishes switching residents.
  const added = page.locator('.residents [aria-pressed=true]').filter({hasText:'小舟'})
  await added.waitFor()
  const id = await added.getAttribute('data-role')
  await act(id,'plant')
  await outside.getByText('在花园').waitFor()
  assert.equal(await guest.count(),0)
  assert.ok(await page.locator('#surface').evaluate(el=>el.scrollWidth<=el.clientWidth))
  await act(id,'home')
  await guest.click()
  await page.waitForURL('**/#chat/' + id)
})
