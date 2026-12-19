import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import { setImmediate } from 'node:timers/promises'
import test from 'node:test'
import { compose } from '../app.mjs'
import { createQueue } from '../work/queue.mjs'
import { createWork } from '../work/service.mjs'
import { receiptContext } from '../work/receipt-context.mjs'

async function house(t, generate) {
  const db = new DatabaseSync(':memory:')
  const devices = {
    desk:{models:['writer'],token:'fixture-desk-device'},
    lab:{models:['writer','check'],token:'fixture-lab-device'},
  }
  const onebot = {url:'http://127.0.0.1:3001',inboundToken:'fixture-inbound-message',
    bindings:{101:{owner:'me',role:'gpt'},102:{owner:'me',role:'gpt'},103:{owner:'me',role:'claude'}}}
  const sent = []
  const me = {devices,legacyIntake:true}
  if (generate) Object.assign(me,{models:{chat:{}},defaultModel:'chat'})
  const app = await compose(db,{life:false,users:{me},im:{onebot}},{
    execute:assert.fail,generate:generate ?? assert.fail,
    async fetchImpl(url,{body}) {
      assert.equal(url,onebot.url+'/send_private_msg')
      sent.push(JSON.parse(body))
      return Response.json({status:'ok',retcode:0})
    },
  })
  app.start()
  t.after(async()=>{ await app.stop(); db.close() })
  let serial = 0
  async function ask(message,user_id=101) {
    await app.onebot({post_type:'message',message_type:'private',user_id,message_id:++serial,message})
    await setImmediate()
    assert.equal(sent.at(-1).user_id,user_id)
    return sent.at(-1).message
  }
  const claim = device => app.accept({owner:'me',device},'claim',{}).job
  function finish(device,job,result) {
    assert.ok(app.accept({owner:'me',device},'finish',{...job,result}).accepted)
  }
  const web = async text => (await app.handle('me','chat',{role:'gpt',text})).reply
  return {ask,web,claim,finish,sent,app,work:createWork({queue:createQueue(db)})}
}

const trip = '/协作 desk/writer+lab/check 安排周末行程'

test('the final draft is quoted locally and rewritten only from the current IM summary, including on the web',async t=>{
  const calls = []
  const {ask,web,claim,finish,sent,app} = await house(t,(_,input)=>{
    calls.push(input)
    return input.sources?.[0].text ? '周六看展。' : '缺少终稿'
  })
  await ask(trip)
  const draft = claim('desk')
  finish('desk',draft,'未采纳的草案')
  finish('lab',claim('lab'),'独立建议')
  const lead = claim('desk')
  finish('desk',lead,'周六参观展览，周日休息。')
  await setImmediate()
  const final = sent.at(-1).message
  assert.equal(await ask('刚才的终稿是什么？'),final)
  assert.equal(calls.length,0)
  assert.match(await web('把刚才的终稿改成一句话'),/周六看展。/)
  assert.equal(calls.length,1)
  assert.deepEqual(calls[0].sources.map(s=>s.text),['周六参观展览，周日休息。'])
  assert.deepEqual(app.state('me','gpt').messages.at(-1).task,{id:lead.id,revision:1})
  assert.doesNotMatch(await ask('刚才的终稿是什么？',102),/周六参观|周六看展/)
  assert.equal(calls.length,1)
  assert.match(await ask('把刚才的终稿改成一句话'),/周六看展。/)
  assert.match(await ask('/结果 '+draft.id.slice(0,8)),/未采纳的草案/)
  assert.equal(await ask('刚才的终稿是什么？'),final)
  await ask('/后台 lab/check 核对报销单')
  finish('lab',claim('lab'),'不相关的报销单')
  assert.equal(await web('刚才的终稿是什么？'),final)
  assert.equal(calls.length,2)
  assert.deepEqual(calls[1].sources,calls[0].sources)
  assert.equal(claim('desk'),null)
  assert.equal(claim('lab'),null)
})

for (const [op,reason] of [['failed','车次查询失败'],['cancelled','已取消']]) {
  test(op+' part prevents a summary and both result questions give the reason without publishing drafts',async t=>{
    const {ask,web,claim,finish,app} = await house(t)
    await ask(trip)
    finish('desk',claim('desk'),'不完整草案')
    const check = claim('lab')
    if (op==='failed') {
      assert.ok(app.accept({owner:'me',device:'lab'},'finish',{...check,error:reason}).accepted)
    } else await app.handle('me','change',{id:check.id,revision:1,op:'cancel'})
    assert.equal(claim('desk'),null)
    for (const reply of [await ask('周末行程做好了吗？'),await web('刚才的任务结果是什么？')]) {
      assert.match(reply,/没有汇总|无法汇总/)
      assert.ok(reply.includes(reason),reply)
      assert.doesNotMatch(reply,/不完整草案|尚未汇总/)
    }
  })
}

test('a previous missing assignment cannot mask a later form submission or a named task',async t=>{
  const {web,app,claim,finish} = await house(t)
  const unresolved = '请在后台把任务交给未注册设备处理'
  assert.match(await web(unresolved),/尚未派出/)
  assert.match(await web('刚才的任务结果是什么？'),/没有派出/)
  await web(unresolved)
  await app.handle('me','jobs',{role:'gpt',kind:'model',model:'desk/writer',text:'核对报销单'})
  assert.match(await web('刚才的任务结果是什么？'),/等待中/)
  finish('desk',claim('desk'),'总额 315 元')
  await web(unresolved)
  assert.match(await web('报销单做好了吗？'),/总额 315 元/)
})

test('one split IM brief has one final receipt and numbered parts remain available in that conversation',async t=>{
  const {ask,claim,finish,sent,app} = await house(t)
  await ask('/协作 desk/writer+lab/writer 安排周末行程')
  const a = claim('desk'), b = claim('lab')
  finish('desk',a,'草案只去看展')
  assert.match(await ask('刚才的任务结果是什么？'),/尚未汇总/)
  finish('lab',b,'周日闭馆')
  const lead = claim('desk')
  finish('desk',lead,'周六去看展')
  await setImmediate()
  const summary = sent.at(-1).message
  assert.match(summary,/汇总了 2 份.*待核实。\n周六去看展/)
  assert.equal(await ask('刚才的任务结果是什么？'),summary)
  assert.deepEqual(app.state('me','gpt').messages.at(-1).task,{id:lead.id,revision:1})
  const part = '/结果 '+a.id.slice(0,8)
  assert.match(await ask(part),/草案只去看展/)
  for (const peer of [102,103]) {
    assert.doesNotMatch(await ask(part,peer),/草案只去看展/)
    assert.match(await ask('任务结果呢？',peer),/没有后台任务/)
  }
})

test('a named personal request uses the live receipt and leaves same-name jobs for the user to distinguish',async t=>{
  const {ask,claim,finish} = await house(t)
  await ask('/后台 desk/writer 核对报销单')
  assert.match(await ask('那个报销单弄好了吗？'),/等待中/)
  const first = claim('desk')
  finish('desk',first,'总额 315 元')
  await ask('/后台 lab/writer 查车次')
  finish('lab',claim('lab'),'七点出发')
  assert.match(await ask('那个报销单弄好了吗'),/总额 315 元/)
  assert.match(await ask('报销单总额'),/总额 315 元/)
  assert.doesNotMatch(await ask('报销单总额是多少？',102),/315/)
  await ask('/后台 lab/writer 核对报销单')
  const second = claim('lab')
  finish('lab',second,'总额 420 元')
  const askWhich = await ask('报销单总额是多少？')
  assert.match(askWhich,/\/结果/)
  for (const part of [first,second]) assert.ok(askWhich.includes(part.id.slice(0,8)))
  assert.doesNotMatch(askWhich,/315 元|420 元|车次/)
})

test('only an explicit follow-up receives one bounded current source, never drafts or IM metadata',async t=>{
  const {ask,claim,finish,app,work} = await house(t)
  await ask('/协作 desk/writer+lab/writer 安排周末行程')
  const first = claim('desk')
  finish('desk',first,'未采纳的草案')
  const progress = await receiptContext(work,{owner:'me',role:'gpt',source:{platform:'onebot',chatId:'101'},
    text:'解释上个结果',previous:()=>({channel:'job',task:{id:first.id,revision:1}}),generate:assert.fail})
  assert.match(progress.reply,/尚未汇总/)
  finish('lab',claim('lab'),'独立意见')
  const lead = claim('desk')
  finish('desk',lead,'先参观'+'细节'.repeat(1500)+'最终决定周日休息')
  const previous = ()=>app.state('me','gpt').messages.at(-1)
  const source = {platform:'onebot',chatId:'101'}
  const calls = []
  const generate = sources=>{ calls.push(sources); return '安排在周六。' }
  const follow = (text,options={})=>receiptContext(work,{owner:'me',role:'gpt',source,text,previous,generate,...options})
  for (const text of ['你好','请写一段安排','翻译“刚才的方案”','/后台 desk/writer 解释上个结果'])
    assert.equal(await follow(text,{rewrite:true,previous:assert.fail}),undefined)
  for (const options of [{role:'claude'},{source:{...source,chatId:'102'}},{source:{...source,platform:'telegram'}},
    {source:{...source,botId:'888'}},{previous:()=>({})}])
    assert.equal(await follow('解释上个结果',options),undefined)
  assert.equal(calls.length,0)
  const answer = await follow('能把刚才的方案改成一句话给我吗？',{rewrite:true})
  assert.equal(answer.generated,true)
  assert.deepEqual(answer.task,{id:lead.id,revision:1})
  assert.match(answer.reply,/安排在周六.*待核实/s)
  assert.equal(calls.length,1)
  assert.equal(calls[0].length,1)
  const [item] = calls[0]
  assert.equal(item.revision,1)
  assert.ok(item.text.length<=2400)
  assert.match(item.text,/先参观.*中间已截断.*周日休息/s)
  assert.doesNotMatch(JSON.stringify(item),/草案|独立意见|chatId|onebot|writer/)
  assert.match((await follow('解释上个结果',{generate:undefined})).reply,/最终决定周日休息/)
  assert.equal(calls.length,1)
})

test('a revised result is discarded both before and during a follow-up',async t=>{
  const {ask,claim,finish,app,work} = await house(t)
  await ask('/后台 desk/writer 核对报销单')
  const job = claim('desk')
  finish('desk',job,'总额 315 元')
  const previous = ()=>app.state('me','gpt').messages.at(-1)
  const follow = generate=>receiptContext(work,{owner:'me',role:'gpt',source:{platform:'onebot',chatId:'101'},
    text:'解释上个结果',previous,generate})
  const during = await follow(async()=>{
    await app.handle('me','change',{op:'revise',id:job.id,revision:1,patch:{text:'核对新报销单'}})
    return '旧金额 315 元'
  })
  assert.match(during.reply,/已改版/)
  assert.doesNotMatch(during.reply,/315/)
  assert.equal((await follow(assert.fail)).reply,during.reply)
})
