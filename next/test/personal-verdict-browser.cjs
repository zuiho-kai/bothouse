// Real Chrome and task queue; only the model reply is supplied by the test.
const assert = require('node:assert/strict')
const test = require('node:test')
const { chromium } = require('playwright')

test('one model can resubmit after a human rejection while each receipt keeps its own decision', async t=>{
  const { start } = await import('../start.mjs')
  const calls = []
  const house = await start({port:0,config:{life:false,users:{me:{models:{Solo:{}}}}},
    execute(job,_config,_signal,_activity,onUsage) {
      calls.push([job.id,job.input.text])
      onUsage({input:45,output:job.revision===1 ? 8 : 13})
      return job.revision===1 ? '打车 36，午餐 24，共 60 元' : '打车 36，午餐 24，材料 80，共 140 元'
    }})
  t.after(()=>house.close())
  const browser = await chromium.launch({channel:'chrome'})
  t.after(()=>browser.close())
  const page = await browser.newPage({locale:'zh-CN',viewport:{width:360,height:760}})
  page.setDefaultTimeout(10000)
  const button = (root,name)=>root.getByRole('button',{name,exact:typeof name==='string'})
  const dialog = page.getByRole('dialog')
  const detail = page.locator('article.detail')
  const goal = '列明打车36元、午餐24元、材料80元并合计'
  await page.goto(house.url+'/#chat/claude')
  await page.getByLabel('消息',{exact:true}).fill('/后台 Solo '+goal)
  await button(page,'发送').click()
  await button(page.locator('#messages article.notice'),'查看任务 · v1').click()
  await detail.locator('.deliverable').filter({hasText:'60 元'}).waitFor()

  async function decide(action,reason,confirm,label) {
    await button(detail,action).click()
    await dialog.getByLabel('验收说明').fill(reason)
    await button(dialog,confirm).click()
    await detail.getByText(label,{exact:true}).waitFor()
    await page.locator('#progressButton').click()
    const row = page.locator('.progress-entry')
    await row.getByText(label,{exact:true}).waitFor()
    assert.ok(!(await row.innerText()).includes(reason))
    await row.click()
    await detail.getByText(reason,{exact:true}).waitFor()
    assert.ok(await detail.evaluate(el=>el.scrollWidth<=el.clientWidth))
  }
  const missing = '漏了材料费，明细只有两笔'
  await decide('退回',missing,'确认退回','已退回')
  const id = calls[0][0]
  assert.deepEqual(calls,[[id,goal]])
  await button(detail,'重新安排').click()
  const revised = goal+'。请补齐第三笔。'
  await dialog.getByLabel('新内容').fill(revised)
  await button(dialog,'重新安排').click()
  await detail.locator('.deliverable').filter({hasText:'140 元'}).waitFor()
  await detail.getByText('本版 · 输入 45 · 输出 13 Token',{exact:true}).waitFor()
  await decide('验收通过','已逐张核对三张发票','确认通过','已通过')
  await page.reload()
  await button(detail,'历史版本').click()
  await button(dialog,/v1.*已退回/).click()
  await dialog.getByText(missing,{exact:true}).waitFor()
  assert.match(await dialog.innerText(),/60 元/)
  assert.match(await dialog.innerText(),/本版 · 输入 45 · 输出 8 Token/)
  assert.deepEqual(calls,[[id,goal],[id,revised]])
})
