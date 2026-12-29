// Chrome and the live HTTP service, with local model execution replaced.
const assert = require('node:assert/strict')
const test = require('node:test')
const { chromium } = require('playwright')

test('the approval page and transfer API keep all three review roles distinct', async t => {
  const { start } = await import('../start.mjs')
  const runs = []
  const house = await start({port:0,config:{life:false,users:{me:{models:{Ana:{},Bo:{},Cy:{}}}}},
    execute(job) {runs.push(job.model);return '已核实第 3 页'}})
  let browser
  t.after(async()=>{await browser?.close();await house.close()})
  browser = await chromium.launch({channel:'chrome',headless:true})
  const page = await browser.newPage({locale:'zh-CN',viewport:{width:360,height:760}})
  page.setDefaultTimeout(12000)
  const hive = async () => (await (await page.request.get(house.url+'/api/state?view=hive')).json()).hive
  const act = data => page.request.post(house.url+'/api/hive',{data:{role:'claude',requestId:crypto.randomUUID(),...data}})
  const members = (await hive()).agents.filter(a=>a.kind==='model').map(a=>a.id)
  const [author,first,second] = members
  const response = await act({op:'create',mode:'review',members,goal:'复查材料清单',
    workflow:{lead:author,limit:8,criteria:'对照第 3 页逐项核实'}})
  assert.ok(response.ok(),await response.text())
  const { id } = await response.json()
  const button = name => page.getByRole('button',{name,exact:typeof name==='string'})
  const dialog = page.getByRole('dialog')
  await page.goto(house.url+'/#group/'+id)
  await button(/目标验收.*待验收/).waitFor()
  for (const row of [button('独立复核').first(),button('完成初稿')]) {
    await row.click()
    await dialog.getByText(/初稿作者与各位复核者必须是不同成员/).waitFor()
    assert.equal(await dialog.getByRole('button',{name:'转派'}).count(),0)
    await dialog.getByRole('button',{name:'关闭'}).click()
  }
  for (const [taskId,assignee] of [['review-0',author],['draft',second],['review-0',second]]) {
    const refused = await act({id,op:'assign',taskId,assignee,revision:1})
    assert.equal(refused.status(),409)
    assert.match(await refused.text(),/不同成员/)
  }
  await button(/目标验收.*待验收/).click()
  await dialog.getByLabel('验收说明').fill('已核对第 3 页的明细')
  await button('验收通过').click()
  await button(/目标验收.*已通过/).waitFor()
  const group = (await hive()).groups[0]
  assert.deepEqual(group.tasks.map(t=>t.assignee),[author,first,second])
  assert.equal(group.workflow.used,3)
  assert.equal(runs.length,3)
})
