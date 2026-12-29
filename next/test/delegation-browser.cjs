// node --test next/test/delegation-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { after, before, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel:'chrome', headless:true }) })
after(() => browser?.close())
const button = (root,name) => root.getByRole('button',{name,exact:true})
const goal = 'Sort X9 and X1 in ascending order.'
const draft = '不用发送这条草稿。'

async function setup(t,second=false) {
  const { start } = await import('../start.mjs')
  const onebot = { url:'http://127.0.0.1:3000', inboundToken:crypto.randomUUID(),
    bindings:{101:{owner:'me',role:'claude'}} }
  const me = { models:{test:{type:'chat',supportsTools:true}}, defaultModel:'test' }
  if (second) me.models.other={type:'chat'}
  const calls = [], executed = [], sent = []
  const house = await start({
    port:0, config:{life:false, users:{me}, im:{onebot}},
    generate(_,input,_activity,onUsage) {
      calls.push(input.text)
      if (second) onUsage({input:709,output:82})
      if (second) return {tool:'propose_work',args:{mode:'review',lead:'test',assignments:[{model:'test'}],criteria:'1'}}
      if (input.text==='example') return '仅提议，未派出。/确认 12345678 或 /放弃 12345678'
      return { tool:'propose_work', args:{mode:'single',lead:'test'} }
    },
    execute(job) { executed.push(job.id); return 'X1, X9' },
    async fetchImpl(url) {
      assert.equal(url,onebot.url+'/send_private_msg')
      return Response.json({status:'ok',retcode:0})
    },
  })
  const page = await browser.newPage({locale:'zh-CN'})
  t.after(async()=>{ await page.close(); await house.close() })
  page.setDefaultTimeout(7000)
  page.on('request',r=>{ if (r.url()===house.url+'/api/chat') sent.push(r.postDataJSON()) })
  const replies = page.locator('#messages article.assistant')
  const editor = page.getByLabel('消息',{exact:true})
  const model = page.locator('#model')
  const state = async()=> (await page.request.get(house.url+'/api/state?role=claude&view=desk')).json()
  async function send(text) {
    const next = replies.nth(await replies.count())
    await editor.fill(text)
    await button(page,'发送').click()
    await next.waitFor()
  }
  return {page,url:house.url,onebot,editor,model,replies,state,send,calls,executed,sent}
}

test('only a web proposal can be accepted or discarded, independently of the direct picker and draft', async t => {
  const {page,url,editor,model,replies,state,send,calls,executed,sent} = await setup(t)
  await page.goto(url+'/#chat/claude')
  await send('example')
  assert.equal(await button(replies,'确认派出').count(),0)
  await send('Start with the first proposal.')
  const original = replies.nth(1)
  assert.equal(await button(original,'确认派出').count(),1)
  for (const accept of [false,true]) {
    const request = accept ? 'Handle the sort in the background.' : 'Make a sorting plan.'
    await model.selectOption({label:'test'})
    await send(request)
    const pending = await state()
    assert.deepEqual(pending.jobs,[])
    const proposal = pending.messages.at(-1)
    assert.equal(proposal.trace?.mode,'proposal',proposal.text)
    const code = proposal.trace.code
    const row = replies.last()
    assert.ok((await row.innerText()).includes(request))
    assert.match(await row.innerText(),/仅.*文本/)
    assert.match(proposal.text,/未派工|未派出/)
    assert.equal(await button(original,'确认派出').count(),0)
    assert.equal(await button(replies,'确认派出').count(),1)
    assert.equal(await button(replies,'放弃').count(),1)
    assert.equal(await row.locator('details.proof').count(),0)
    await model.selectOption({label:'test · 直达'})
    await editor.fill(draft)
    if (accept) await page.setViewportSize({width:360,height:740})
    const next = replies.nth(await replies.count())
    await button(row,accept ? '确认派出' : '放弃').click()
    await next.waitFor()
    assert.equal(await button(replies,'确认派出').count(),0)
    assert.equal(await button(replies,'放弃').count(),0)
    assert.equal(await editor.inputValue(),draft)
    assert.equal(await model.locator(':checked').textContent(),'test · 直达')
    assert.deepEqual(sent.at(-1),{role:'claude',text:(accept?'/确认 ':'/放弃 ')+code,model:'',direct:false})
    if (accept) {
      await page.locator('#messages article.notice').filter({hasText:'X1, X9'}).waitFor()
      assert.equal(await button(next,'查看任务 · v1').count(),1)
      const {jobs} = await state()
      assert.equal(jobs.length,1)
      assert.deepEqual(executed,[jobs[0].id])
    } else {
      assert.deepEqual((await state()).jobs,[])
      assert.deepEqual(executed,[])
    }
  }
  assert.deepEqual(calls,['example','Start with the first proposal.','Make a sorting plan.','Handle the sort in the background.'])
  await page.reload()
  await replies.last().waitFor()
  assert.equal(await button(replies,'确认派出').count(),0)
})

test('the client can read an IM proposal but only the original private chat can confirm it', async t => {
  const {page,url,onebot,replies,state} = await setup(t)
  const response = await page.request.post(url+'/im/onebot',{
    headers:{Authorization:'Bearer '+onebot.inboundToken},
    data:{post_type:'message',message_type:'private',user_id:101,message_id:1,message:goal},
  })
  assert.equal((await response.json()).accepted,true)
  await page.goto(url+'/#chat/claude')
  await replies.first().waitFor()
  assert.equal((await state()).messages.at(-1).trace?.mode,'proposal')
  assert.ok((await replies.innerText()).includes('原私聊'))
  assert.equal(await button(replies,'确认派出').count(),0)
  assert.equal(await button(replies,'放弃').count(),0)
  assert.deepEqual((await state()).jobs,[])
})

test('a rejected plan can be split manually from the original message without a second intake call',async t=>{
  const {page,url,editor,replies,state,send,executed,calls}=await setup(t,true)
  await page.setViewportSize({width:360,height:740})
  await page.goto(url+'/#chat/claude')
  const brief='两人各交一份。\n  A  核对单号；B  核对总数。'
  await send(brief)
  assert.match(await replies.last().innerText(),/未派工/)
  assert.match(await replies.last().innerText(),/「test」既写初稿又复核/)
  assert.match(await replies.last().innerText(),/前台 · 输入 709 · 输出 82 Token/)
  await editor.fill(draft)
  const manual=button(replies.last(),'用原话分工')
  assert.ok(await manual.isVisible())
  await manual.click()
  const dialog=page.getByRole('dialog',{name:'新建协作群'})
  assert.equal(await dialog.getByLabel('工作目标').inputValue(),brief)
  assert.ok(await dialog.getByLabel('按目标验收').isChecked())
  await dialog.getByRole('button',{name:/other/}).click()
  await dialog.getByRole('button',{name:/test/}).click()
  assert.equal(await dialog.getByLabel('汇总者').inputValue(),'user')
  await dialog.getByText(/test、other 仅返回文本/).waitFor()
  assert.equal(await dialog.getByLabel('最多执行次数').inputValue(),'2')
  await dialog.getByLabel(/test 的职责/).fill('核对单号')
  await dialog.getByLabel(/other 的职责/).fill('核对总数')
  await dialog.getByLabel('验收标准').fill('与原始订单一致')
  assert.equal((await state()).hive.groups.length,0)
  assert.deepEqual(executed,[])
  await button(dialog,'创建并开始').click()
  await page.getByRole('button',{name:/目标验收.*待验收/}).waitFor()
  assert.equal(executed.length,2)
  assert.deepEqual(calls,[brief])
  await page.goBack()
  await page.goBack()
  await editor.waitFor()
  assert.equal(await editor.inputValue(),draft)
})

test('a missed request can go to the existing task form without copying a model answer or submitting twice',async t=>{
  const {page,url,editor,replies,state,send,executed,calls}=await setup(t)
  await page.goto(url+'/#chat/claude')
  await send('example')
  const reply=replies.last()
  assert.match(await reply.innerText(),/本轮未派工/)
  await page.setViewportSize({width:360,height:740})
  await editor.fill(draft)
  await button(reply,'改为后台任务').click()
  const dialog=page.getByRole('dialog')
  assert.equal(await dialog.getByLabel('内容',{exact:true}).inputValue(),'example')
  const limit=await dialog.getByText('test 仅返回文本，无法操作本机文件或运行测试。',{exact:true}).boundingBox()
  const actions=await dialog.locator('.actions').boundingBox()
  assert.ok(limit && limit.y>=0 && limit.y+limit.height<=actions.y,'show the limitation above the sticky submit bar')
  assert.deepEqual((await state()).jobs,[])
  await button(dialog,'开始 · 1 次派发').click()
  await page.locator('article.detail').getByText('X1, X9',{exact:true}).waitFor()
  await page.locator('article.detail').getByText(/未核验文件或测试结果/).waitFor()
  assert.deepEqual(calls,['example'])
  assert.equal(executed.length,1)
  assert.equal((await state()).jobs[0].input.text,'example')
  await page.goBack()
  await editor.waitFor()
  assert.equal(await editor.inputValue(),draft)
})
