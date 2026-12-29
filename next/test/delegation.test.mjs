import test from 'node:test'
import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import { compose } from '../app.mjs'
import { createEngines } from '../adapters/engines.mjs'

const propose = args => ({tool:'propose_work',args})
const solo = propose({mode:'single',lead:'desk/blue'})

async function open(t) {
  const db = new DatabaseSync(':memory:')
  const outputs = [], turns = [], sent = []
  const models = { music:{type:'chat',supportsTools:true}, story:{type:'anthropic',supportsTools:true} }
  const devices = { desk:{token:crypto.randomUUID(),models:['blue','orange','green']} }
  const users = { me:{models,defaultModel:'music',devices} }
  const onebot = {url:'http://127.0.0.1',inboundToken:crypto.randomUUID(),
    bindings:{1001:{owner:'me',role:'gpt'},1002:{owner:'me',role:'gpt'}}}
  let at=Date.now(), n=0
  const start = ()=>compose(db,{life:false,users,im:{onebot}},{
    createEngines, now:()=>at,
    generate(model,input){turns.push(input);return outputs.shift() ?? '模型说已完成'},
    execute:assert.fail,
    fetchImpl:async(url,{body})=>{
      sent.push(JSON.parse(body))
      return Response.json({status:'ok',retcode:0})
    },
  })
  let app = await start()
  t.after(async()=>{await app.stop();db.close()})
  const chat=async(text,opts={})=>{
    const body={role:'gpt',text,...opts}
    await app.handle('me','chat',body)
    return app.state('me',body.role).messages.at(-1)
  }
  const qq=async(text,user_id=1001,self_id=99)=>{
    await app.onebot({post_type:'message',message_type:'private',message_id:++n,user_id,self_id,message:text})
    return sent.at(-1).message
  }
  return { outputs, turns, chat, qq, sent, advance:ms=>{at+=ms}, restart:async()=>{await app.stop();app=await start()},
    tools:supportsTools=>app.handle('me','engine',{op:'tools',name:'music',supportsTools}),
    jobs:()=>db.prepare('SELECT model,id FROM work_jobs ORDER BY rowid').all(),
    groups:()=>app.state('me','gpt','hive').hive.groups,
    claim:()=>app.accept({owner:'me',device:'desk'},'claim',{}).job,
    finish:(job,result)=>app.accept({owner:'me',device:'desk'},'finish',{id:job.id,revision:job.revision,result}) }
}

test('a single model turn can suggest work in any language but only its owner can release it once',async t=>{
  const {outputs,turns,chat,jobs,claim}=await open(t)
  outputs.push(solo)
  const original='Offload sorting 7, 3, 5 to blue on desk and let me know later.'
  const plan=await chat(original)
  assert.equal(plan.trace?.mode,'proposal')
  const {code}=plan.trace
  assert.match(code,/^[a-f0-9]{8}$/)
  assert.match(plan.text,/desk\/blue/)
  assert.ok(plan.text.includes(original))
  assert.ok(plan.text.includes('/确认 '+code))
  assert.equal(turns.length,1)
  assert.equal(turns[0].tools.filter(t=>t.name==='propose_work').length,1)
  assert.doesNotMatch(JSON.stringify(turns),/token|inboundToken|workspace|1001/)
  const command='/确认 '+code
  assert.equal((await chat(command,{role:'claude'})).trace.mode,'expired')
  assert.equal((await chat(command,{source:'pet'})).trace.mode,'expired')
  assert.deepEqual(jobs(),[])
  const ok=await chat(command,{model:''})
  assert.equal(ok.trace.mode,'resolved')
  assert.equal(ok.task.id,jobs()[0].id)
  assert.match(ok.text,/已排队/)
  await chat(command)
  assert.equal(jobs().length,1)
  assert.equal(turns.length,1)
  const job=claim()
  assert.equal(job.model,'blue')
  assert.deepEqual(job.input,{text:original})
})

test('a quoted order, negation and untrusted model prose cannot run work, direct and commands stay separate',async t=>{
  const {outputs,turns,chat,groups,jobs}=await open(t)
  for (const text of ['请在后台把这份清单整理好。','开群，让 blue 写登录页，再让 orange 审阅','请把“做好了叫我”翻译成英文']) {
    const reply=await chat(text)
    assert.ok(reply.chatOnly)
    assert.ok(turns.at(-1).tools)
  }
  assert.equal(turns.length,3)
  assert.deepEqual(groups(),[])
  assert.deepEqual(jobs(),[])
  outputs.push('直达回复')
  assert.equal((await chat('  /确认 12345678 ',{direct:true})).text,'直达回复')
  assert.equal(turns.at(-1).text,'  /确认 12345678 ')
  assert.equal(turns.at(-1).tools,undefined)
  await chat('/后台 desk/blue 只做这一次')
  assert.equal(jobs().length,1)
  outputs.push({tool:'get_progress',args:{}})
  const progress=await chat('Where are we?')
  assert.ok(progress.text.includes(jobs()[0].id.slice(0,8)))
  assert.equal(turns.length,5)
})

test('discard, timeout, replacement, model changes and process restart invalidate a pending offer',async t=>{
  const {outputs,chat,jobs,advance,restart,tools}=await open(t)
  async function offer(){
    outputs.push(solo)
    return (await chat('请在后台排序')).trace.code
  }
  const old=await offer(), current=await offer()
  assert.equal((await chat('/确认 '+old)).trace.mode,'expired')
  assert.equal((await chat('/放弃 '+current)).trace.mode,'resolved')
  assert.equal((await chat('/确认 '+current)).trace.mode,'expired')
  const expired=await offer()
  advance(11*60*1000)
  assert.equal((await chat('/确认 '+expired)).trace.mode,'expired')
  const removed=await offer()
  await tools(false)
  await tools(true)
  assert.equal((await chat('/确认 '+removed)).trace.mode,'expired')
  const lost=await offer()
  await restart()
  assert.equal((await chat('/确认 '+lost)).trace.mode,'expired')
  assert.deepEqual(jobs(),[])
})

test('declining without a code dismisses only the current offer, approval still needs a code',async t=>{
  const {outputs,qq,jobs,turns}=await open(t)
  outputs.push(solo,solo)
  const first=(await qq('Offload A')).match(/\/确认 [a-f0-9]{8}/)[0]
  const other=(await qq('Offload B',1002)).match(/\/确认 [a-f0-9]{8}/)[0]
  assert.match(await qq('/放弃'),/已放弃/)
  assert.match(await qq(first),/没有匹配/)
  assert.match(await qq('/确认',1002),/编号/)
  assert.deepEqual(jobs(),[])
  assert.match(await qq(other,1002),/已排队/)
  assert.equal(jobs().length,1)
  assert.equal(turns.length,2)
})

test('a proposal belongs to one original IM peer and bot and only their receipt goes back',async t=>{
  const {outputs,qq,chat,jobs,claim,finish,sent}=await open(t)
  outputs.push(solo)
  const plan=await qq('Please offload the sort.')
  const command=plan.match(/\/确认 [a-f0-9]{8}/)?.[0]
  assert.ok(command)
  assert.equal((await chat(command)).trace.mode,'expired')
  await qq(command,1002)
  await qq(command,1001,88)
  assert.deepEqual(jobs(),[])
  await qq(command)
  assert.equal(jobs().length,1)
  finish(claim(),'3 5 7')
  await t.waitFor(()=>assert.match(sent.at(-1).message,/3 5 7/))
  assert.equal(sent.at(-1).user_id,1001)
  assert.equal(sent.filter(s=>s.message.includes('3 5 7')).length,1)
})

test('review and split pass explicit responsibility, criteria and limit to the existing queue',async t=>{
  const {outputs,chat,groups,claim,finish,jobs}=await open(t)
  const preview=async(args,text)=>{
    outputs.push(propose(args))
    const plan=await chat(text,{model:'story'})
    assert.equal(plan.trace?.mode,'proposal',plan.text)
    const created=await chat('/确认 '+plan.trace.code)
    assert.ok(groups().some(g=>g.id===created.group))
    return plan.text
  }
  const review=await preview({mode:'review',criteria:'含闭店时间',limit:2,
    lead:'desk/blue',assignments:[{model:'desk/orange'}]},'先说审稿人 orange，再说作者 blue。两人协作。')
  assert.match(review,/desk\/blue/)
  assert.match(review,/desk\/orange/)
  assert.match(review,/含闭店时间/)
  assert.match(review,/2 次/)
  const draft=claim()
  assert.equal(draft.model,'blue')
  assert.equal(claim(),null)
  finish(draft,'周五 17 点闭店')
  const check=claim()
  assert.equal(check.model,'orange')
  finish(check,'收到')
  assert.equal(groups()[0].workflow.used,2)
  assert.equal(groups()[0].workflow.verdict,undefined)
  await preview({mode:'split',lead:'desk/green',criteria:'包含两项数据',
    assignments:[{model:'desk/blue',duty:'核对票价'},{model:'desk/orange',duty:'核对车次'}]},'分头比对，最后交给 green 汇总')
  const a=claim(),b=claim()
  assert.equal(claim(),null)
  assert.match(a.input.text,/核对票价/)
  assert.match(b.input.text,/核对车次/)
  finish(a,'60 元')
  finish(b,'D82')
  assert.equal(claim().model,'green')
  assert.equal(jobs().length,5)
})

test('two IM contributors can return both originals to the user with no third dispatch',async t=>{
  const {outputs,turns,qq,groups,claim,finish,jobs,sent}=await open(t)
  for (const mode of ['split','proposals']) {
    outputs.push(propose({mode,lead:null,criteria:'列出原文依据',limit:2,
      assignments:[{model:'desk/blue',duty:'核对金额'},{model:'desk/orange',duty:'核对时间'}]}))
    const count=jobs().length, start=sent.length
    const plan=await qq('Send blue and orange one assignment each. Return both answers to me. Limit: two runs.')
    assert.match(plan,/你.*核对/)
    assert.match(plan,/派发 2 次，上限 2 次/)
    assert.ok(turns.at(-1).tools[0].parameters.properties.lead.enum.includes(null))
    assert.equal(jobs().length,count)
    await qq(plan.match(/\/确认 [a-f0-9]{8}/)[0])
    const first=claim(),second=claim()
    assert.deepEqual([first.model,second.model],['blue','orange'])
    if (mode==='split') {
      assert.match(first.input.text,/核对金额/)
      assert.match(second.input.text,/核对时间/)
    }
    finish(second,'报价在周三截止')
    finish(first,'合同第 2 页为 59 元')
    await t.waitFor(()=>assert.equal(sent.slice(start).filter(s=>s.user_id===1001 &&
      s.message.includes('周三截止') && s.message.includes('59 元')).length,1))
    assert.equal(claim(),null)
    assert.equal(jobs().length,count+2)
    const group=groups().find(g=>g.mode===mode)
    assert.equal(group.workflow.lead,'user')
    assert.equal(group.workflow.used,2)
    assert.equal(group.workflow.verdict,undefined)
  }
  assert.equal(turns.length,2)
})

test('private split uses the named duties without intake or a third model, even with smart intake enabled',async t=>{
  const {qq,turns,claim,finish,groups,sent,jobs}=await open(t)
  const brief='Saturday 16 + 22 tickets, 8 EUR each.'
  const text=['/分工 '+brief,'Show calculation and units.','desk/orange  Gross revenue only','desk/blue 只算票数'].join('\r\n')
  const plan=await qq(text)
  assert.ok(plan.includes(brief))
  assert.match(plan,/验收 · Show calculation and units\./)
  assert.match(plan,/前台未请求模型.*派发 2 次，上限 2 次/)
  const confirm=plan.match(/\/确认 [a-f0-9]{8}/)[0]
  assert.match(await qq(confirm,1002),/没有匹配/)
  assert.deepEqual(jobs(),[])
  assert.match(await qq(confirm),/已派发 2 次/)
  assert.match(await qq(confirm),/没有匹配/)
  const a=claim(),b=claim()
  assert.deepEqual([a.model,b.model],['orange','blue'])
  assert.match(a.input.text,/Gross revenue only/)
  assert.match(b.input.text,/只算票数/)
  for (const job of [a,b]) {
    assert.ok(job.input.text.includes(brief))
    assert.doesNotMatch(job.input.text,/\/分工/)
  }
  finish(b,'16 + 22 = 38 张')
  finish(a,'38 × 8 = 304 EUR')
  await t.waitFor(()=>assert.equal(sent.filter(s=>s.user_id===1001 && s.message.includes('304 EUR') && s.message.includes('38 张')).length,1))
  assert.equal(claim(),null)
  assert.equal(groups()[0].workflow.lead,'user')
  assert.equal(groups()[0].workflow.used,2)
  assert.deepEqual(turns,[])
})

test('an incomplete split gives an example and never sends the command to a model',async t=>{
  const {qq,turns,jobs,groups}=await open(t)
  for (const command of ['/分工','/分工 目标\n标准\ndesk/blue 写作','/分工 目标\n标准\ndesk/blue 写作\ndesk/orange',
    '/分工 目标\n标准\ndesk/blue 写作\ndesk/blue 配图','/分工 目标\n标准\ndesk/blue 写作\nwrong 配图']) {
    const reply=await qq(command)
    assert.doesNotMatch(reply,/\/确认 [a-f0-9]{8}/)
    assert.match(reply,/每行|不同的执行人|模型全名/)
    if (command==='/分工') assert.match(reply,/可用名称 .*desk\/blue/)
  }
  assert.deepEqual([turns,jobs(),groups()],[[],[],[]])
})

test('unavailable models, missing roles, over-budget plans and grants cannot become offers',async t=>{
  const {outputs,chat,groups,jobs}=await open(t)
  const base={mode:'split',lead:'desk/green',criteria:'给出依据',
    assignments:[{model:'desk/blue',duty:'查票价'},{model:'desk/orange',duty:'查车次'}]}
  for (const patch of [{limit:2},{lead:'ghost'},{lead:undefined},{lead:null,mode:'review'},{lead:null,limit:1},
    {assignments:[]},{criteria:''},{edit:true},
    {workspace:'any'},{assignments:[base.assignments[0],base.assignments[0]]},{assignments:[{},{}]}]){
    outputs.push(propose({...base,...patch}))
    const response=await chat('整理行程')
    assert.notEqual(response.trace?.mode,'proposal')
    assert.match(response.text,/未派工/)
  }
  assert.deepEqual(groups(),[])
  assert.deepEqual(jobs(),[])
})

test('ordinary API chat, local tools and the pet cannot dispatch on a Chinese phrase or a client flag',async t=>{
  const {tools,chat,jobs,groups,qq}=await open(t)
  await tools(false)
  for (const source of [{},{model:''},{source:'pet'},{legacyIntake:true}]) {
    await chat('帮我看看这句话有几个字：做好了叫我。',source)
    await chat('让 music 和 story 分别出方案再汇总。只讨论流程，不要实际运行。',source)
    assert.deepEqual(jobs(),[])
    assert.deepEqual(groups(),[])
  }
  await qq('请让 music 在后台整理报告')
  assert.match(await qq('测试通过了吗？'),/本轮未派工/)
  assert.deepEqual(jobs(),[])
  await qq('/后台 desk/blue 整理报告')
  assert.deepEqual(jobs().map(j=>j.model),['blue'])
})

for (const end of ['finished','cancelled']) {
  test('a reference to the last '+end+' assignment never falls back to another worker',async t=>{
    const {qq,claim,finish,turns}=await open(t)
    await qq('/后台 desk/blue 核对两天的票价')
    const earlier=claim()
    await qq('/后台 desk/orange 校对欢迎牌的法语')
    const latest=claim()
    if (end==='finished') assert.equal(finish(latest,'Bonjour').accepted,true)
    else await qq('/取消 '+latest.id.slice(0,8))
    assert.match(await qq('取消刚才的任务。'),/未改动.*\/取消/)
    assert.match(await qq('刚才的任务改为只校对欢迎牌的法语。'),/未改动.*\/改口/)
    assert.equal(claim(),null)
    assert.equal(finish(earlier,'周六 20 元、周日 25 元').accepted,true)
    assert.equal(turns.length,0)
  })
}

test('an implicit change needs the same peer and revision, even when only one job is active',async t=>{
  const {qq,chat,claim,finish}=await open(t)
  await qq('/后台 desk/blue 核对原句')
  const original=claim()
  assert.match(await qq('取消刚才的任务',1002),/未改动/)
  await chat('/改口 '+original.id.slice(0,8)+' 只核对第一行')
  const revised=claim()
  assert.equal(revised.revision,2)
  assert.match(await qq('取消刚才的任务'),/未改动/)
  assert.equal(finish(revised,'第一行无误').accepted,true)
})

test('a translation or a correction cannot overwrite an in-flight assignment without acceptance',async t=>{
  const {qq,claim,finish,tools}=await open(t)
  for (const enabled of [true,false]) {
    if (!enabled) await tools(false)
    await qq('/后台 desk/blue 核对周六和周日的票价，保留两天明细。')
    const first=claim()
    for (const suffix of ['，这句话翻成法语。','，先讨论一下可行性，别真改。','——这是群友的原话。']) {
      await qq('刚才的任务改为只核对周六的票价'+suffix)
      assert.equal(claim(),null,suffix)
    }
    const offer=await qq('刚才的任务改为只核对周六的票价')
    assert.ok(offer.includes(first.id.slice(0,8)))
    assert.match(offer,/第 1 版.*blue/)
    assert.match(offer,/只核对周六的票价/)
    const command=offer.match(/\/确认 [a-f0-9]{8}/)[0]
    assert.match(await qq(command,1002),/没有匹配/)
    assert.equal(claim(),null)
    assert.match(await qq(command),/第 2 版/)
    assert.match(await qq(command),/没有匹配/)
    const second=claim()
    assert.equal(second.id,first.id)
    assert.equal(second.input.text,'只核对周六的票价')
    assert.equal(finish(first,'周日 30 元').accepted,false)
    assert.equal(finish(second,'周六 20 元').accepted,true)
  }
})

test('a completed or superseded job cannot be restarted by an old proposal',async t=>{
  const {chat,claim,finish}=await open(t)
  for (const ended of [true,false]) {
    await chat('/后台 desk/blue 核对票价')
    const first=claim()
    const plan=await chat('刚才的任务改为只核对周六票价')
    if (ended) finish(first,'已经核对')
    else await chat('/改口 '+first.id.slice(0,8)+' 只核对周日票价')
    const result=await chat('/确认 '+plan.trace.code)
    assert.match(result.text,/已变化/)
    if (!ended) assert.equal(claim().input.text,'只核对周日票价')
    assert.equal(claim(),null)
  }
})

test('an unpunctuated example cannot schedule, edit or deliver an overdue reminder',async t=>{
  const {qq,advance,jobs,turns}=await open(t)
  const example=await qq('15分钟后提醒我核对周六票价这句话翻成法语')
  assert.deepEqual(jobs(),[])
  assert.match(await qq(example.match(/\/放弃 [a-f0-9]{8}/)[0]),/已放弃/)
  const due=await qq('5秒后提醒我核对票价')
  advance(6000)
  assert.match(await qq(due.match(/\/确认 [a-f0-9]{8}/)[0]),/时间已过/)
  assert.deepEqual(jobs(),[])
  await qq('/提醒 40分钟 核对周六和周日的票价')
  await qq('刚才的提醒改为核对周六票价，别真改。')
  const edit=await qq('刚才的提醒改为核对周六票价这句话翻成法语')
  await qq(edit.match(/\/放弃 [a-f0-9]{8}/)[0])
  assert.match(await qq('/进度'),/核对周六和周日的票价/)
  assert.equal(turns.length,1)
})

test('tool-capable chat keeps reminder operations local and does not believe model acknowledgements',async t=>{
  const {qq,turns,chat}=await open(t)
  await qq('/提醒 15分钟 关灯')
  assert.match(await qq('取消刚才的提醒'),/已取消/)
  const plan=await qq('15分钟后提醒我关窗')
  assert.match(await qq(plan.match(/\/确认 [a-f0-9]{8}/)[0]),/关窗/)
  const report=await chat('/进度')
  assert.match(report.text,/已取消.*关灯/)
  assert.match(report.text,/等待中.*关窗/)
  assert.deepEqual(turns,[])
})

test('a second clause cannot schedule a reminder in either chat mode, explicit commands preserve punctuation',async t=>{
  const {qq,jobs,turns,tools}=await open(t)
  for (const enabled of [true,false]) {
    if (!enabled) await tools(false)
    await qq('15分钟后提醒我关窗，这只是个例子，先聊聊措辞。')
    await qq('15分钟后提醒我关窗，这句话翻成法语。')
    assert.deepEqual(jobs(),[])
  }
  assert.equal(turns.length,4)
  assert.match(await qq('/提醒 15分钟 关窗，检查阳台。'),/关窗，检查阳台。/)
  const plan=await qq('15分钟后，提醒我关门。')
  assert.equal(jobs().length,1)
  assert.match(await qq(plan.match(/\/确认 [a-f0-9]{8}/)[0]),/关门/)
  assert.equal(jobs().length,2)
})

test('explicit assignment, correction, collaboration and summary keep embedded whitespace',async t=>{
  const {chat,claim,finish}=await open(t)
  const brief='逐行检查下方代码。\nif done:\n    print("A  B")\nelse:\n\tprint("C")'
  await chat('/后台 desk/blue '+brief)
  const assigned=claim()
  assert.equal(assigned.input.text,brief)
  const change=brief.replace('A  B','A   B')
  await chat('/改口 '+assigned.id.slice(0,8)+' '+change)
  const revised=claim()
  assert.equal(revised.input.text,change)
  assert.equal(finish(revised,'保留三个空格').accepted,true)
  await chat('/协作 desk/orange+desk/blue '+brief)
  for (let i=0;i<2;i++) {
    const part=claim()
    assert.ok(part.input.text.startsWith(brief+'\n\n'))
    assert.equal(finish(part,'已逐行检查').accepted,true)
  }
  const lead=claim()
  assert.equal(lead.model,'orange')
  assert.ok(lead.input.text.endsWith(brief))
})

test('a text-only executor cannot pass off its own assertion as a file check',async t=>{
  using db=new DatabaseSync(':memory:')
  const me={models:{writer:{type:'chat',supportsTools:true}},defaultModel:'writer'}
  const input='请在后台将两行文本写入计划文件，报告测试结果。'
  const app=await compose(db,{life:false,users:{me}},{
    generate(_,turn) {
      const spec=turn.tools.find(t=>t.name==='propose_work').parameters.properties
      assert.deepEqual(spec.mode.enum,['single'])
      assert.equal(spec.assignments,undefined)
      assert.equal(spec.goal,undefined)
      return propose({mode:'single',lead:'writer'})
    },
    execute(job){assert.equal(job.input.text,input);return '文件已写好，测试通过。'},
  })
  app.start()
  try {
    const chat=async text=>(await app.handle('me','chat',{role:'gpt',text})).reply
    const plan=await chat(input)
    assert.match(plan,/仅.*文本/)
    assert.match(plan,/前台.*1 次/)
    const code=app.state('me','gpt').messages.at(-1).trace.code
    await chat('/确认 '+code)
    await t.waitFor(()=>assert.equal(app.state('me').jobs[0].status,'done'))
    assert.match(app.state('me','gpt').messages.at(-1).text,/未核验文件.*测试/)
    assert.equal(app.state('me').jobs[0].textOnly,true)
  } finally {await app.stop()}
})
