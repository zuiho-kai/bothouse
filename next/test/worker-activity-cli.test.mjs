import assert from 'node:assert/strict'
import childProcess from 'node:child_process'
import { mkdtemp, realpath, writeFile } from 'node:fs/promises'
import { syncBuiltinESMExports } from 'node:module'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { execute, runWorker } from '../work/worker.mjs'
import { pairedArgs } from '../work/worker-workspace.mjs'

// Only this synthetic child executes. Split lines across writes and omit the
// final newline, as a pipe does not preserve the producer's event boundaries.
async function fixture(t, name, lines) {
  const workspace = await realpath(await mkdtemp(join(tmpdir(),'小屋-activity-')))
  const calls = [], reports = [], usage = []
  const original = childProcess.execFile
  const replacement = t.mock.method(childProcess,'execFile',(command,args,options,callback) => {
    calls.push({ command,args,options })
    const data = lines.map(line => typeof line === 'string' ? line : JSON.stringify(line)).join('\r\n')
    const program = 'require("node:fs").readFileSync(0);const data=' + JSON.stringify(data) +
      ';process.stdout.write(data.slice(0,12));setTimeout(()=>process.stdout.write(data.slice(12)),10)'
    return original(process.execPath,['-e',program],options,callback)
  })
  syncBuiltinESMExports()
  t.after(() => { replacement.mock.restore(); syncBuiltinESMExports() })
  const model = { type:'cli',command:join(workspace,name + '.exe'),args:pairedArgs(name) }
  const config = { paired:true,editable:true,workspace,models:{[name]:model} }
  const run = (edit=true) => execute({ kind:'model',model:name,input:{text:'private',edit} },
    config, undefined, code => reports.push(code), counts=>usage.push(counts))
  return { calls,reports,model,run,usage }
}

test('Claude tool use and parallel results restore the outer CLI and return only final text', async t => {
  const use = (name,id) => ({type:'tool_use',id,name,input:{path:'private'}})
  const result = id => ({type:'user',message:{content:[{type:'tool_result',tool_use_id:id,content:'private'}]}})
  const { calls,reports,run,usage } = await fixture(t,'claude',[
    {type:'assistant',message:{content:[use('Read','a'),use('Edit','b'),use('private','c')]}},
    result('b'),result('a'),
    {type:'assistant',message:{content:[null,use('Write','d')]}},
    result('d'),{type:'result',is_error:false,result:'已写入',usage:{input_tokens:10,output_tokens:8,cache_read_input_tokens:20}},
  ])
  assert.equal(await run(),'已写入')
  assert.deepEqual(usage,[{input:30,output:8,cached:20}])
  assert.deepEqual(reports,['claude','read','edit','read','claude','write','claude'])
  assert.deepEqual(calls[0].args,[...pairedArgs('claude',true),'--output-format','stream-json','--verbose'])
  assert.equal(calls[0].options.shell,false)
})

test('Codex returns the final message, excluding unrecognized names, arguments, diagnostics and commentary', async t => {
  const { calls,reports,run,usage } = await fixture(t,'codex',[
    {type:'item.started',item:{id:'a',type:'file_change',changes:['private']}},
    {type:'item.completed',item:{id:'a',type:'file_change'}},
    {type:'item.completed',item:{id:'b',type:'agent_message',text:'回复'}},
    {type:'item.completed',item:{id:'c',type:'agent_message',phase:'commentary',text:'private'}},
    {type:'item.started',item:{id:'d',type:'private'}}, 'not JSON',
    {type:'turn.completed',usage:{input_tokens:10179,cached_input_tokens:5105,output_tokens:85,reasoning_output_tokens:21,extra:'private'}},
  ])
  assert.equal(await run(),'回复')
  assert.deepEqual(reports,['codex','patch','codex'])
  assert.deepEqual(usage,[{input:10179,cached:5105,output:85}])
  assert.deepEqual(calls[0].args,['exec','--json',...pairedArgs('codex',true).slice(1)])
})

test('a zero exit and complete Codex item without turn.completed do not deliver an interim answer', async t => {
  const { run,usage } = await fixture(t,'codex',[
    {type:'turn.started'},
    {type:'item.completed',item:{type:'agent_message',text:'还在核对，请稍等'}},
  ])
  await assert.rejects(run(false), { message:'模型未返回文本' })
  assert.deepEqual(usage,[])
})

test('a failed paired Codex turn is rejected even without an activity or usage subscription', async t => {
  const { model,calls } = await fixture(t,'codex',[
    {type:'item.completed',item:{type:'agent_message',phase:'final_answer',text:'tentative'}},
    {type:'turn.failed',error:{message:'private'}},
  ])
  await assert.rejects(execute({kind:'model',model:'codex',input:{text:'test'}},
    {models:{codex:model}}),{message:'模型未返回文本'})
  assert.ok(calls[0].args.includes('--json'))
})

test('only a final Codex message before the terminal event can become a receipt', async t => {
  const message = (phase,text) => ({type:'item.completed',item:{type:'agent_message',phase,text}})
  const { run,usage } = await fixture(t,'codex',[
    message('commentary','正在计算'),
    message('final_answer','41,369'),
    message('analysis','private'),
    {type:'turn.completed'},
    message('final_answer','late message'),
  ])
  assert.equal(await run(false),'41,369')
  assert.deepEqual(usage,[])
})

test('an unsuccessful Claude result cannot deliver its diagnostic text', async t => {
  const { run,usage } = await fixture(t,'claude',[
    {type:'result',subtype:'error_max_turns',result:'private',usage:{input_tokens:17,output_tokens:5}},
  ])
  await assert.rejects(run(false), { message:'模型未返回文本' })
  assert.deepEqual(usage,[{input:17,output:5}])
})

test('a configured Codex direct turn uses the final event and keeps usage out of the reply', async t=>{
  const { generate } = await import('../adapters/models.mjs')
  const { model,calls } = await fixture(t,'codex',[
    {type:'item.completed',item:{type:'agent_message',text:'BX-07'}},
    {type:'turn.completed',usage:{input_tokens:509,output_tokens:4}},
  ])
  const tokens=[]
  const text=await generate({...model,activityFormat:'codex'},{text:'order code'},undefined,u=>tokens.push(u))
  assert.equal(text,'BX-07')
  assert.deepEqual(tokens,[{input:509,output:4}])
  assert.deepEqual(calls[0].args,['exec','--json',...pairedArgs('codex').slice(1)])
})

test('failed or malformed structured output never falls back to raw logs; custom CLI flags stay intact', async t => {
  const { calls,model,reports,run } = await fixture(t,'claude',[
    {type:'result',is_error:true,result:'private'},'private',
  ])
  await assert.rejects(run(false),{ message:'模型未返回文本' })
  model.args = ['-p','--output-format','text','--tools','','--no-session-persistence','--custom']
  assert.match(await run(false),/private/)
  assert.deepEqual(calls[1].args,model.args)
  assert.deepEqual(reports,['claude','claude'])
})

test('an arbitrary local model alias keeps its original command line and reports a generic CLI', async t => {
  const { model,calls,reports } = await fixture(t,'codex',['plain'])
  const job = {kind:'model',model:'custom',input:{text:'prompt'}}
  assert.equal(await execute(job,{models:{custom:model}},undefined,code => reports.push(code)),'plain')
  assert.deepEqual(calls[0].args,pairedArgs('codex'))
  assert.deepEqual(reports,['cli'])
})

test('API activity begins after validation, and a custom executable never receives stream flags', async t => {
  const calls = []
  t.mock.method(globalThis,'fetch',async () => {
    calls.push('fetch')
    return Response.json({content:[{type:'text',text:'ok'}]})
  })
  const model = { type:'anthropic',baseUrl:'https://example.invalid',model:'fake' }
  const run = config => execute({kind:'model',model:'codex',input:{text:'hi'}},
    {models:{codex:config}},undefined,code => calls.push(code))
  await assert.rejects(run(model),/密钥/)
  assert.deepEqual(calls,[])
  assert.equal(await run({...model,sessionKey:()=> 'test-only'}),'ok')
  assert.deepEqual(calls,['fetch','anthropic'])
  assert.equal(await run({type:'cli',command:process.execPath,args:['-e','console.log("plain")']}),'plain')
  assert.equal(calls.at(-1),'cli')
})

test('a worker that negotiates activity reports a real start before finishing a preset action', async t => {
  const workspace = await mkdtemp(join(tmpdir(),'worker-activity-'))
  const file = join(workspace,'worker.json')
  const actions = { check:{command:process.execPath,args:['-e','console.log("done")']} }
  await writeFile(file,JSON.stringify({workspace,actions,token:'test-only'}),{ flag:'wx' })
  const job = {id:'job',revision:3,kind:'action',input:{action:'check'}}
  const calls = []
  t.mock.method(globalThis,'fetch',async (url,{body}) => {
    const route = url.pathname
    if (route === '/worker/claim') return calls.length ? new Response(null,{status:401})
      : Response.json({job,reportActivity:true})
    calls.push([route,JSON.parse(body)])
    return Response.json({accepted:true})
  })
  await assert.rejects(runWorker(file,'http://127.0.0.1:1'),/HTTP 401/)
  assert.deepEqual(calls,[
    ['/worker/heartbeat',{id:'job',revision:3,activity:'node'}],
    ['/worker/finish',{id:'job',revision:3,result:'done'}],
  ])
})
