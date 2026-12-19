import test from 'node:test'
import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import { once } from 'node:events'
import childProcess from 'node:child_process'
import { syncBuiltinESMExports } from 'node:module'
import { createServer } from 'node:http'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { mkdtemp, readFile, writeFile } from 'node:fs/promises'
import { access } from '../access.mjs'
import { compose } from '../app.mjs'
import { createEngines } from '../adapters/engines.mjs'
import { generate } from '../adapters/models.mjs'
import { execute } from '../work/worker.mjs'

function environment(t, values) {
  for (const [name, value] of Object.entries(values)) {
    const old = process.env[name]
    const assign = v => { if (v === undefined) delete process.env[name]; else process.env[name] = v }
    assign(value)
    t.after(() => assign(old))
  }
}
const temporary = () => mkdtemp(join(tmpdir(), '小屋 engine '))
const connect = (provider, model, options = {}) => ({ op:'connect', provider, model, ...options })
const fake = 'test-synthetic-' + crypto.randomUUID()

test('detection never spawns a CLI, ignores wrappers, and only fixed commands take a prompt on stdin', async t => {
  using db = new DatabaseSync(':memory:')
  const data = await temporary()
  environment(t, { PATH:data })
  const { profiles } = access({})
  const me = profiles.get('me')
  const calls = []
  const real = childProcess.execFile
  const replacement = t.mock.method(childProcess, 'execFile', (file, args, options, callback) => {
    calls.push({ file, args, options })
    const codex = file === exe('codex')
    const streamed = codex ? args.includes('--json') : args.includes('stream-json')
    const program = `
      const text = require('node:fs').readFileSync(0,'utf8')
      const usage = {input_tokens:27,output_tokens:2}
      const send = event => console.log(JSON.stringify(event))
      if (!${streamed}) console.log('没有启用事件流')
      else if (${codex}) {
        send({type:'item.completed',item:{type:'agent_message',text}})
        send({type:'turn.completed',usage})
      } else {
        send({type:'assistant',message:{content:[{type:'text',text:'private'}]}})
        send({type:'result',subtype:'success',result:text,usage})
      }`
    return real(process.execPath, ['-e', program], options, callback)
  })
  syncBuiltinESMExports()
  t.after(() => { replacement.mock.restore(); syncBuiltinESMExports() })
  const exe = name => join(data, name + (process.platform === 'win32' ? '.exe' : ''))
  await writeFile(join(data, 'codex.cmd'), '')
  const { list, change } = createEngines(db, { profiles, data })
  assert.equal(list('me').cli.some(item => item.installed), false)
  await assert.rejects(change('me', connect('codex')), /PATH/)
  for (const name of ['codex','claude']) await writeFile(exe(name), '', { mode:0o700 })
  await change('me', { op:'refresh' })
  assert.ok(list('me').cli.every(item => item.installed))
  await assert.rejects(change('me', connect('codex', '', { command: 'other', cwd: data })), /预设/)
  await change('me', connect('codex'))
  await change('me', connect('claude-code', '', { makeDefault:true }))
  assert.equal(calls.length, 0)
  assert.equal(me.defaultModel, 'claude-code')
  const usage = []
  const measure = counts => usage.push(counts)
  for (const model of ['codex','claude-code']) {
    assert.equal(await generate(me.chatModels.get(model), {text:'直达'}, undefined, measure),'直达')
    assert.equal(await execute({kind:'model',model,input:{text:'后台'}}, me, undefined, undefined, measure),'后台')
  }
  assert.deepEqual(usage,Array(4).fill({input:27,output:2}))
  await change('me', { op:'test', name:'claude-code' })
  assert.deepEqual(calls.map(c => c.file), [exe('codex'),exe('codex'),exe('claude'),exe('claude'),exe('claude')])
  for (const {args} of calls.slice(0,2)) {
    assert.ok(args.includes('read-only'))
    assert.ok(args.includes('--ephemeral'))
    assert.ok(args.includes('--json'))
  }
  for (const {args} of calls.slice(2)) {
    assert.ok(args.includes('--no-session-persistence'))
    assert.ok(args.includes('--no-chrome'))
    assert.equal(args[args.indexOf('--permission-mode') + 1], 'dontAsk')
    assert.equal(args[args.indexOf('--tools') + 1], '')
    assert.equal(args.filter(a => a==='--output-format').length,1)
    assert.equal(args[args.indexOf('--output-format')+1],'stream-json')
  }
  assert.ok(calls.every(c => !c.options.shell && c.options.cwd.startsWith(data) && c.options.cwd !== data))
  assert.doesNotMatch(JSON.stringify(list('me')), /--sandbox|\.exe|claude-code-work|codex-work/)
  await change('me', { op:'disconnect', name:'claude-code' })
  assert.equal(me.defaultModel, '')
  assert.equal(Object.hasOwn(me.models, 'claude-code'), false)
  assert.equal(me.chatModels.has('claude-code'), false)
})

test('temporary Claude keys never enter SQLite, snapshots, worker results or process environment', async t => {
  const data = await temporary()
  const file = join(data, 'fixture.sqlite')
  environment(t, { PATH:data })
  const requests = []
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    requests.push({ url, ...options })
    return Response.json({ content: [{type:'thinking',thinking:'private'}, {type:'text',text:'你好 ' + fake}] })
  })
  {
    using db = new DatabaseSync(file)
    const { profiles } = access({})
    const { list, change } = createEngines(db, { profiles, data })
    const me = profiles.get('me')
    await change('me', connect('anthropic','claude-example',{ name:'文稿', auth:'session',key:fake,makeDefault:true }))
    assert.equal(requests.length, 0)
    const active = me.models['文稿']
    assert.equal(me.chatModels.get('文稿'),active)
    assert.equal(await generate(active, { persona:'说明',text:'你好' }), '你好 [已隐藏]')
    assert.equal(await execute({kind:'model',model:'文稿',input:{text:'摘要'}}, me), '你好 [已隐藏]')
    assert.equal(requests[0].url, 'https://api.anthropic.com/v1/messages')
    assert.equal(requests[0].headers['x-api-key'],fake)
    assert.equal(requests[0].headers['anthropic-version'],'2023-06-01')
    assert.equal(requests[0].redirect,'error')
    assert.deepEqual(JSON.parse(requests[0].body),{
      model:'claude-example',system:'说明',messages:[{ role:'user',content:'你好' }],max_tokens:2048,
    })
    assert.equal(JSON.stringify([list('me'),me]).includes(fake),false)
    assert.equal(active.apiKeyEnv, undefined)
  }
  assert.equal((await readFile(file)).includes(Buffer.from(fake)),false)
  using reopened = new DatabaseSync(file)
  const { profiles } = access({})
  const { list, change } = createEngines(reopened, { profiles, data })
  const saved = list('me').models[0]
  assert.equal(saved.model,'claude-example')
  assert.equal(saved.active,false)
  assert.match(saved.issue,/临时密钥/)
  assert.equal(profiles.get('me').defaultModel,'')
  await change('me', connect('anthropic','claude-example',{name:'文稿',key:fake}))
  assert.equal(profiles.get('me').defaultModel,'文稿')
})

test('official environment keys are pinned to providers and the selected default survives restart', async t => {
  using db = new DatabaseSync(':memory:')
  environment(t, { PATH:'', OPENAI_API_KEY:fake, DEEPSEEK_API_KEY:fake+'2', BOTHOUSE_COMPATIBLE_BASE_URL:undefined })
  const seen = []
  t.mock.method(globalThis, 'fetch', async (url, {headers,body}) => {
    seen.push([url,headers.Authorization,JSON.parse(body)])
    return Response.json({ choices:[{message:{content:'OK'}}] })
  })
  const { change } = createEngines(db,access({}))
  await assert.rejects(change('me',connect('openai','a',{baseUrl:'https://example.invalid/v1'})), /不能修改/)
  await assert.rejects(change('me',connect('deepseek','a',{apiKeyEnv:'OTHER_KEY'})), /预设/)
  await assert.rejects(change('me',connect('compatible','a',{baseUrl:'https://example.invalid/v1'})), /匹配/)
  await change('me', connect('openai','gpt-example'))
  await change('me', connect('deepseek','ds-example'))
  await change('me', { op:'default', name:'ds-example' })
  const { profiles } = access({})
  const reopened = createEngines(db,{profiles})
  assert.equal(reopened.list('me').defaultModel,'ds-example')
  assert.equal(seen.length,0)
  for (const name of ['ds-example','gpt-example'])
    await reopened.change('me', {op:'test',name})
  assert.deepEqual(seen.map(c=>c.slice(0,2)),[
    ['https://api.deepseek.com/v1/chat/completions','Bearer '+fake+'2'],
    ['https://api.openai.com/v1/chat/completions','Bearer '+fake],
  ])
  assert.equal(seen[0][2].messages.length,1)
  assert.ok(reopened.list('me').models.every(row=>row.tested))
  await reopened.change('me', { op:'disconnect', name:'ds-example' })
  assert.deepEqual(createEngines(db,access({})).list('me').models.map(m=>m.name),['gpt-example'])
})

test('compatible endpoints support a real local HTTP exchange and keep provider errors private', async t => {
  using db = new DatabaseSync(':memory:')
  environment(t,{PATH:''})
  const requests = []
  const server = createServer(async (req,res) => {
    let body = ''
    for await (const chunk of req) body += chunk
    requests.push([req.url,req.headers.authorization,JSON.parse(body).model])
    if (requests.length === 2) return res.writeHead(401).end(fake)
    res.end(JSON.stringify({ choices:[{message:{content:'本机回答'}}] }))
  }).listen(0,'127.0.0.1')
  await once(server,'listening')
  t.after(() => { server.close(); server.closeAllConnections() })
  const baseUrl = 'http://127.0.0.1:' + server.address().port + '/v1'
  const { profiles } = access({})
  const { list,change } = createEngines(db,{profiles})
  for (const address of ['http://remote.invalid/v1','https://u:p@example.invalid','https://example.invalid/v1?key=private']) {
    await assert.rejects(change('me',connect('compatible','q',{baseUrl:address,auth:'none'})))
  }
  await change('me',connect('compatible','q',{baseUrl:baseUrl+'/chat/completions',auth:'none'}))
  assert.equal(await generate(profiles.get('me').models.q,{text:'示例'}),'本机回答')
  assert.deepEqual(requests[0],['/v1/chat/completions',undefined,'q'])
  await assert.rejects(change('me',{op:'test',name:'q'}),e=>e.message.includes('401')&&!e.message.includes(fake))
  assert.equal(list('me').models[0].tested,false)
})

test('restoring a compatible endpoint never redirects a server key after the trusted URL changes', async t => {
  using db = new DatabaseSync(':memory:')
  const baseUrl = 'https://models.example.org/v1'
  environment(t, { PATH:'', BOTHOUSE_COMPATIBLE_BASE_URL:baseUrl, BOTHOUSE_COMPATIBLE_API_KEY:fake })
  const { change } = createEngines(db, access({}))
  await change('me', connect('compatible','example',{baseUrl,makeDefault:true}))
  process.env.BOTHOUSE_COMPATIBLE_BASE_URL = 'https://other.example.org/v1'
  const { profiles } = access({})
  const state = createEngines(db,{profiles}).list('me')
  assert.equal(state.models[0].active,false)
  assert.equal(state.defaultModel,'')
  assert.equal(profiles.get('me').models.example,undefined)
  assert.match(state.models[0].issue,/BOTHOUSE_COMPATIBLE_BASE_URL/)
})

test('shared and proxied users cannot discover host CLIs, read host keys or direct requests to their own URLs', async t => {
  using db = new DatabaseSync(':memory:')
  const users = { alice:{webToken:'alice-123456789012'}, bob:{webToken:'bob-12345678901234'} }
  for (const context of [{...access({users})},{...access({users:{alice:{}}}),publicOrigin:'https://example.invalid'}]) {
    const { list, change } = createEngines(db,context)
    assert.deepEqual(list('alice').cli,[])
    assert.equal(list('alice').providers.some(v=>v.env||v.id==='compatible'),false)
    for (const body of [connect('codex'),connect('claude-code'),connect('openai','gpt'),
      connect('compatible','local',{auth:'none',baseUrl:'http://127.0.0.1:9999/v1'})])
      await assert.rejects(change('alice',body),{status:403})
    await change('alice',connect('openai','gpt',{auth:'session',key:fake}))
    if (context.profiles.size>1) {
      assert.deepEqual(list('bob').models,[])
      await assert.rejects(change('bob',{op:'default',name:'gpt'}))
    }
    await change('alice',{op:'disconnect',name:'gpt'})
  }
})

test('trusted startup and remote models retain their configuration across changes', async t => {
  using db = new DatabaseSync(':memory:')
  environment(t,{PATH:''})
  const me={models:{local:{type:'chat',model:'alias',baseUrl:'http://127.0.0.1:9000/v1',apiKeyEnv:'PERSONAL'}},
    defaultModel:'local',devices:{desk:{token:'test-only-1234567890123',models:['a']}}}
  const { profiles } = access({users:{me}})
  const { change, list } = createEngines(db,{profiles})
  await assert.rejects(change('me',connect('openai','alias',{name:'local',key:fake})),/占用/)
  await change('me',{op:'disconnect',name:'local'})
  assert.equal(profiles.get('me').chatModels.has('local'),false)
  assert.equal(me.models.local.model,'alias')
  await change('me',{op:'enable',name:'local'})
  await change('me',{op:'default',name:'desk/a'})
  assert.equal(profiles.get('me').defaultModel,'desk/a')
  assert.equal(list('me').models.find(row => row.name === 'desk/a').deviceName,'desk')
  assert.doesNotMatch(JSON.stringify(list('me')), /PERSONAL|9000|test-only/)
})

test('paired models follow the current computer and account through restart, unlink and re-pair', async () => {
  using db = new DatabaseSync(':memory:')
  const users = { alice:{webToken:crypto.randomUUID()}, bob:{webToken:crypto.randomUUID()} }
  const open = () => compose(db, { life:false, users }, { createEngines })
  let app = await open()
  async function pair(owner) {
    const { code } = await app.handle(owner,'link',{ op:'issue',name:'书房' })
    return app.pair({ code,models:['codex'] }).device
  }
  function check(owner, device, preferred = '') {
    const { engines, chatModels, defaultModel } = app.state(owner,'claude','desk')
    assert.deepEqual(chatModels, device ? [device + '/codex'] : [])
    assert.deepEqual(engines.models.map(row => row.name),chatModels)
    assert.ok(engines.models.every(row => row.active && row.provider === 'device' && row.deviceName === '书房'))
    assert.equal(engines.defaultModel,preferred)
    assert.equal(defaultModel,preferred)
  }
  try {
    const a = await pair('alice')
    check('alice',a)
    check('bob')
    const b = await pair('bob')
    await app.handle('alice','engine',{ op:'default',name:a + '/codex' })
    check('alice',a,a + '/codex')
    check('bob',b)
    await app.handle('bob','engine',{ op:'default',name:b + '/codex' })
    await app.stop()
    app = await open()
    check('alice',a,a + '/codex')
    await app.handle('alice','link',{ op:'unlink',id:a })
    check('alice')
    await assert.rejects(app.handle('alice','engine',{ op:'enable',name:a + '/codex' }),/连接名称/)
    const replacement = await pair('alice')
    assert.notEqual(replacement,a)
    check('alice',replacement)
    check('bob',b,b + '/codex')
  } finally { await app.stop() }
})
