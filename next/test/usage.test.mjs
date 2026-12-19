import test from 'node:test'
import assert from 'node:assert/strict'
import { once } from 'node:events'
import { createServer } from 'node:http'
import { DatabaseSync } from 'node:sqlite'
import { compose } from '../app.mjs'

async function room(t, replies) {
  const calls = []
  const server = createServer(async (req,res)=>{
    let body = ''
    for await (const chunk of req.setEncoding('utf8')) body += chunk
    calls.push(JSON.parse(body))
    res.writeHead(200,{'Content-Type':'application/json'}).end(JSON.stringify(replies.shift()))
  }).listen(0,'127.0.0.1')
  await once(server,'listening')
  const baseUrl='http://127.0.0.1:'+server.address().port
  const models={
    maple:{type:'chat',baseUrl,model:'maple',supportsTools:true},
    cedar:{type:'anthropic',baseUrl,model:'cedar',sessionKey:()=>crypto.randomUUID()},
  }
  const db=new DatabaseSync(':memory:')
  let app
  async function open() {
    app=await compose(db,{life:false,users:{me:{models,defaultModel:'maple'}}})
    app.start()
  }
  await open()
  t.after(async()=>{ await app.stop(); db.close(); server.close() })
  const post=(op,body)=>app.handle('me',op,{role:'gpt',...body})
  return {calls,post,state:(view)=>app.state('me','gpt',view),reopen:async()=>{await app.stop();await open()}}
}

const response = (content,usage,finish_reason='stop')=>({usage,choices:[{message:{content},finish_reason}]})

test('a remote measurement belongs to the accepted device and revision only',async t=>{
  const db=new DatabaseSync(':memory:')
  const devices={desk:{token:crypto.randomUUID(),models:['check']},other:{token:crypto.randomUUID(),models:['check']}}
  const app=await compose(db,{life:false,users:{me:{devices}}})
  t.after(async()=>{ await app.stop(); db.close() })
  const send=(op,body,device='desk')=>app.accept({owner:'me',device},op,body)
  const chat=body=>app.handle('me','chat',{role:'gpt',...body})
  const state=()=>app.state('me','gpt')
  const usage={input:61,output:7,cached:40,written:5,details:'private'}
  const expected={input:61,output:7,cached:40,written:5}
  await chat({text:'/后台 desk/check 估算人数'})
  const claim=send('claim',{})
  assert.equal(claim.reportUsage,true)
  const id=claim.job.id
  const receipt={id,revision:1,result:'53 人',usage}
  assert.equal(send('finish',receipt,'other').accepted,false)
  await app.handle('me','change',{op:'revise',id,revision:1,patch:{text:'改查出席人数'}})
  assert.equal(send('finish',receipt).accepted,false)
  assert.equal(send('claim',{}).job.revision,2)
  assert.equal(send('finish',{...receipt,revision:2}).accepted,true)
  assert.equal(send('finish',{...receipt,revision:2,usage:{input:1,output:1}}).accepted,false)
  const versions=await app.handle('me','revisions',{id})
  assert.deepEqual(versions.map(v=>v.usage),[expected,undefined])
  for (const [i,counts] of [usage,{input:3,output:1,cached:3,written:2},{input:5,output:'1'},undefined].entries()) {
    const result=chat({model:'desk/check',text:'Question '+i,direct:true})
    let task
    await t.waitFor(()=>{task=send('claim',{foreground:true});assert.ok(task.job)})
    assert.equal(task.reportUsage,true)
    const answer={foreground:true,id:task.job.id,revision:1,result:'answer',usage:counts}
    assert.equal(send('finish',{...answer,revision:2}).accepted,false)
    assert.equal(send('finish',answer).accepted,true)
    assert.equal((await result).reply,'answer')
    assert.deepEqual(state().messages.at(-1).usage,i===0?expected:undefined)
  }
  assert.doesNotMatch(JSON.stringify(state()),/private/)
})

test('the original suggestion, truncated execution and a resubmission have separate reported usage', async t=>{
  const proposal = {type:'function',function:{name:'propose_work',arguments:JSON.stringify({mode:'single',lead:'maple'})}}
  const {calls,post,state,reopen}=await room(t,[
    {usage:{prompt_tokens:120,completion_tokens:20,prompt_tokens_details:{cached_tokens:75},unrelated:'do not retain'},
      choices:[{finish_reason:'tool_calls',message:{tool_calls:[proposal]}}]},
    response('partial',{prompt_tokens:45,completion_tokens:6},'length'),
    response('complete',{prompt_tokens:52,completion_tokens:9}),
  ])
  await post('chat',{text:'Please take this one offline.'})
  const plan=state().messages.at(-1)
  assert.equal(plan.trace.mode,'proposal')
  assert.deepEqual(plan.usage,{input:120,output:20,cached:75})
  assert.equal(calls.length,1)
  await post('chat',{text:'/确认 '+plan.trace.code})
  const job=()=>state().jobs[0]
  await t.waitFor(()=>assert.equal(job()?.status,'failed'))
  const id=job().id
  assert.deepEqual(job().usage,{input:45,output:6})
  await post('change',{op:'revise',id,revision:1,patch:{text:'Try just the first row.'}})
  await t.waitFor(()=>assert.equal(job()?.status,'done'))
  await reopen()
  assert.deepEqual(job().usage,{input:52,output:9})
  const versions=await post('revisions',{id})
  assert.deepEqual(versions.map(v=>v.usage),[{input:52,output:9},{input:45,output:6}])
  assert.deepEqual(state().messages.find(m=>m.id===plan.id).usage,plan.usage)
  assert.doesNotMatch(JSON.stringify(state()),/do not retain/)
  assert.equal(calls.length,3)
})

test('review reports cover only measured attempts and keep the first version after a correction', async t=>{
  const {calls,post,state,reopen}=await room(t,[
    response('First version',{prompt_tokens:80,completion_tokens:15}),
    {stop_reason:'end_turn',content:[{type:'text',text:'Check the date.'}],
      usage:{input_tokens:40,cache_read_input_tokens:10,cache_creation_input_tokens:5,output_tokens:8}},
    {stop_reason:'end_turn',content:[{type:'text',text:'Confirmed.'}]},
  ])
  const members=state().hive.agents.filter(a=>a.kind==='model').map(a=>a.id)
  const author=state().hive.agents.find(a=>a.model==='maple').id
  const {id}=await post('hive',{op:'create',mode:'review',members,goal:'Review the date',
    workflow:{lead:author,limit:3,criteria:'Compare to calendar'}})
  const group=()=>state('group/'+id).hive.groups[0]
  await t.waitFor(()=>assert.ok(group().tasks.every(x=>x.status==='done')))
  const taskId=group().tasks.find(x=>x.assignee!==author).id
  await post('hive',{op:'supplement',id,taskId,revision:1,text:'Check the time zone.'})
  await t.waitFor(()=>assert.ok(group().tasks.every(x=>x.status==='done')))
  await reopen()
  assert.equal(group().workflow.used,3)
  assert.deepEqual(group().workflow.usage.map(({revision,input,output})=>[revision,input,output]),[[1,80,15],[1,55,8]])
  assert.equal(group().workflow.usage[1].cached,10)
  assert.equal(group().workflow.usage[1].written,5)
  assert.match((await post('chat',{text:'/进度'})).reply,/后台已报 2 次 · 158 Token · 另有 1 次用量未知/)
  const decided=await post('hive',{op:'evaluate',id,revision:group().workflow.revision,status:'accepted',note:'Checked.'})
  assert.deepEqual(decided.workflow.usage,group().workflow.usage)
  assert.equal(state('progress').hive.groups[0].workflow.usage,undefined)
  assert.equal(calls.length,3)
})

test('missing or malformed usage never becomes a zero charge or blocks a usable answer',async t=>{
  const {post,state}=await room(t,[
    response('one',undefined), response('two',{prompt_tokens:-1,completion_tokens:3}),
    response('three',{prompt_tokens:8,completion_tokens:'5'}),response('four',{prompt_tokens:0,completion_tokens:0}),
  ])
  for (const word of ['one','two','three','four']) {
    assert.equal((await post('chat',{direct:true,text:word})).reply,word)
    assert.deepEqual(state().messages.at(-1).usage,word==='four'?{input:0,output:0}:undefined)
  }
})
