// Optional: node --test next/test/hive-attention-browser.cjs with Playwright and local Chrome.
// Real queue, board and browser. The in-memory service does not call external models.
const assert = require('node:assert/strict')
const { test } = require('node:test')
const { chromium } = require('playwright')

test('a buried decision and failed or running tasks open directly from the first hive screen', async t => {
  const { start } = await import('../start.mjs')
  const { promise, resolve } = Promise.withResolvers()
  let first = true, failed = false
  const house = await start({
    port:0, config:{ life:false, users:{ me:{ models:{ Ana:{}, Bo:{}, Cy:{} } } } },
    execute:async (job,config,signal,report) => {
      if (job.model==='Ana' && first) {
        first = false
        return '需要决定：在南门还是北门集合？'
      }
      if (job.model==='Bo' && !failed) {
        failed = true
        throw new Error('票价表缺少日期列')
      }
      if (job.model==='Cy') {
        report('chat')
        return promise
      }
      return '已核对'
    },
  })
  let browser
  t.after(async () => {
    resolve('已完成')
    await browser?.close()
    await house.close()
  })
  browser = await chromium.launch({ channel:'chrome',headless:true })
  const page = await browser.newPage({ viewport:{ width:375,height:720 },locale:'zh-CN' })
  page.setDefaultTimeout(15000)
  const errors = []
  page.on('pageerror', e=>errors.push(e.message))
  page.on('response', r=>{ if (r.status()>=400) errors.push(r.status()+' '+r.url()) })
  const snapshot = async () => (await (await page.request.get(house.url+'/api/state?view=hive')).json()).hive
  async function act(payload) {
    const response = await page.request.post(house.url+'/api/hive',{
      data:{ role:'claude', requestId:crypto.randomUUID(), ...payload },
    })
    assert.ok(response.ok(), await response.text())
    return response.json()
  }
  const { agents } = await snapshot()
  const members = ['Ana','Bo','Cy'].map(name=>agents.find(a=>a.name===name).id)
  const { id } = await act({ op:'create', title:'周末看海', members })
  const task = (taskId,title,assignee) => act({ op:'task', id, taskId, title, assignee })
  for (const name of ['住宿','返程','租车','集合提醒']) await task(name,name)
  const pending = '出行 / 集合%23?#'
  await task(pending,'核对集合点',members[0])
  await task('pricing','检查票价',members[1])
  await task('ride','安排接送计划',members[2])
  for (let i=0; i<14; i++) await act({ op:'message', id, text:'讨论记录 '+i })
  await t.waitFor(async () => {
    const { groups } = await snapshot()
    assert.deepEqual(groups[0].tasks.slice(4).map(t=>t.status),['waiting','failed','running'])
  },{timeout:5000})

  await page.goto(house.url+'/#hive')
  const focus = page.getByRole('region',{ name:'协作任务' })
  const entries = focus.getByRole('button')
  await entries.nth(2).waitFor()
  assert.equal(await entries.count(),3)
  assert.match(await entries.nth(0).innerText(),/待决定[\s\S]*核对集合点[\s\S]*南门还是北门/)
  assert.match(await entries.nth(1).innerText(),/执行失败[\s\S]*检查票价[\s\S]*票价表缺少日期列/)
  assert.match(await entries.nth(2).innerText(),/执行中[\s\S]*安排接送计划[\s\S]*Chat Completions/)
  assert.doesNotMatch(await focus.innerText(),/%/)
  assert.ok(await focus.evaluate(el=>el.getBoundingClientRect().bottom<=innerHeight-60))
  assert.ok(await page.locator('.bh-hive').evaluate(el=>el.clientWidth===el.scrollWidth))
  await act({ op:'progress',id,taskId:'ride',progress:35,detail:'已联系两位司机' })
  await focus.getByText('35% · 已联系两位司机',{exact:true}).waitFor()

  async function open(button,taskId,title) {
    await button.click()
    await page.waitForURL(url=>url.hash==='#group/'+id+'/'+encodeURIComponent(taskId))
    await page.getByRole('dialog',{ name:title,exact:true }).waitFor()
  }
  await open(entries.first(),pending,'核对集合点')
  await page.getByRole('button',{name:'给出决定'}).waitFor()
  await page.goBack()
  await open(entries.nth(1),'pricing','检查票价')
  await page.goBack()
  await open(entries.nth(2),'ride','安排接送计划')
  await page.goBack()
  await page.getByRole('button',{name:'卡点 2'}).click()
  await open(page.locator('.hv-feed .hv-event').filter({hasText:'南门还是北门'}),pending,'核对集合点')
  await page.goBack()

  await task('meeting','预订场地',members[2])
  await focus.getByRole('button',{name:/查看其余 1 项任务/}).click()
  assert.equal(await entries.count(),5)
  await focus.getByRole('button',{name:'收起任务'}).click()
  resolve('已完成')
  await act({op:'decide',id,taskId:pending,text:'南门'})
  await act({op:'supplement',id,taskId:'pricing',text:'补上日期列后再查'})
  await focus.waitFor({state:'hidden'})
  await page.locator('.hv-group').click()
  await page.waitForURL(url=>url.hash==='#group/'+id)
  await page.locator('.bh-group').waitFor()
  assert.equal(await page.getByRole('dialog').count(),0)
  assert.deepEqual(errors,[])
})
