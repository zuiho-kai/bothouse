import assert from 'node:assert/strict'
import { test } from 'node:test'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdir, mkdtemp, readdir, realpath, symlink, writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { execute } from '../work/worker.mjs'
import { pairedArgs } from '../work/worker-workspace.mjs'
import { createQueue } from '../work/queue.mjs'
import { createWork } from '../work/service.mjs'
import { DatabaseSync } from 'node:sqlite'
import { access } from '../access.mjs'
import { createLinks } from '../hive/links.mjs'

const user = id => ({ webToken: 'test-profile-only-' + id })
const makeConfig = () => ({ users: { alice: user('alice'), bob: user('bob') } })
const request = token => ({ headers: { authorization: 'Bearer ' + token } })

test('short-lived codes bind one owner, survive reopening as a device and are revoked on unlink', () => {
  using db = new DatabaseSync(':memory:')
  let time = 1000
  const open = () => {
    const auth = access(makeConfig())
    return { auth, ...createLinks(db, { auth, now: () => time }) }
  }
  let links = open()
  const issue = () => links.change('alice', { op: 'issue', name: '书房' })
  const first = issue()
  time = first.expiresAt
  assert.throws(() => links.pair({ code: first.code }), /配对码/)
  const expired = issue()
  const { code } = issue()
  assert.throws(() => links.pair({ code: expired.code }), /配对码/)
  assert.throws(() => links.pair({ code, models: ['shell'] }), /模型/)
  const { device, token } = links.pair({ code, owner: 'bob', device: 'clock', models: ['codex'], actions: ['edit'] })
  assert.throws(() => links.pair({ code }), /配对码/)
  const binding = links.auth.worker(request(token))
  assert.deepEqual(binding, { owner: 'alice', device })
  assert.notEqual(device, 'clock')
  assert.deepEqual(links.list('bob'), [])
  assert.equal(links.list('alice')[0].online, false, 'issuing credentials is not a heartbeat')
  links.seen(binding, { owner: 'bob', device: 'pc', models: ['other'], actions: ['edit'], latencyMs: 7 })
  const [live] = links.list('alice')
  assert.deepEqual(live.models, ['codex'])
  assert.deepEqual(live.actions, [])
  assert.equal(live.online, true)
  assert.equal(live.latencyMs, 7)
  assert.equal(live.lastSeen, time)
  assert.equal(JSON.stringify(live).includes(token), false)
  assert.equal(JSON.stringify(live).includes(code), false)
  assert.ok(links.auth.profiles.get('alice').chatModels.has(device + '/codex'))
  assert.throws(() => links.change('bob', { op:'unlink', id:device }), /设备/)
  links = open()
  assert.deepEqual(links.auth.worker(request(token)), binding)
  assert.equal(links.list('alice')[0].online, false, 'restart must wait for a fresh heartbeat')
  links.seen(binding, {})
  assert.equal(links.list('alice')[0].online, true)
  time += 31000
  assert.equal(links.list('alice')[0].online, false)
  assert.equal(links.list('alice')[0].latencyMs, null)
  links.change('alice', { op:'unlink', id:device })
  assert.throws(() => links.auth.worker(request(token)), /绑定/)
  assert.equal(links.auth.profiles.get('alice').chatModels.has(device + '/codex'), false)
  assert.deepEqual(links.list('alice'), [])
  assert.throws(() => open().auth.worker(request(token)), /绑定/)
})

test('configured workers use existing credentials and can only update their own status', () => {
  using db = new DatabaseSync(':memory:')
  const config = makeConfig()
  for (const [owner, user] of Object.entries(config.users)) {
    user.devices = { desk: { token: 'configured-test-' + owner, models: ['draft'], actions: ['check'] } }
  }
  const auth = access(config)
  const links = createLinks(db, { auth })
  links.seen(auth.worker(request('configured-test-alice')), { owner: 'bob', device: 'desk', latencyMs: -1 })
  assert.equal(links.list('alice')[0].online, true)
  assert.equal(links.list('alice')[0].latencyMs, null)
  assert.equal(links.list('bob')[0].online, false)
  assert.deepEqual(links.list('alice')[0].models, ['draft'])
  assert.deepEqual(links.list('alice')[0].actions, ['check'])
  assert.equal(links.list('alice')[0].configured, true)
  assert.ok(!JSON.stringify(links.list('alice')).includes('configured-test-'))
})

test('isolated CLI pairs, measures latency, inventories its own folder, reopens and exits after unlink',
  { timeout: 30000 }, async t => {
    const root = await mkdtemp(join(tmpdir(), 'house pairing '))
    const workspace = join(root, '授权目录')
    await mkdir(workspace)
    await writeFile(join(workspace, '计划.txt'), 'body must not be sent')
    await writeFile(join(root, 'outside.txt'), 'not authorized')
    const db = new DatabaseSync(':memory:')
    const auth = access(makeConfig())
    const links = createLinks(db, { auth })
    const work = createWork({ profiles:auth.profiles, queue:createQueue(db), deliver() {} })
    const messages = []
    const server = createServer(async (req,res) => {
      try {
        let json = ''
        req.setEncoding('utf8')
        for await (const part of req) json += part
        const body = JSON.parse(json)
        if (req.url === '/hive/pair') {
          assert.deepEqual(Object.keys(body).sort(), ['code','models'])
          assert.deepEqual(body.models, [])
          return res.end(JSON.stringify(links.pair(body)))
        }
        const binding = auth.worker(req)
        links.seen(binding, body)
        messages.push(body)
        res.end(JSON.stringify(work.accept(binding, req.url.slice(8), body)))
      } catch (error) { res.writeHead(error.status ?? 500).end() }
    })
    server.listen(0, '127.0.0.1')
    await once(server,'listening')
    const url = 'http://127.0.0.1:' + server.address().port
    const launch = (file,...args) => {
      const child = spawn(process.execPath, [join(import.meta.dirname, '..', file),...args], {
        windowsHide:true, cwd:root,
        env:{ HOME:root, USERPROFILE:root, TEMP:root, TMP:root, TMPDIR:root, PATH:root, SystemRoot:process.env.SystemRoot },
      })
      child.stderr.setEncoding('utf8')
      child.stdout.setEncoding('utf8')
      let log = ''
      for (const stream of [child.stdout,child.stderr]) stream.on('data', s => { log += s })
      return { child, closed:once(child,'close'), log:()=>log }
    }
    let proc
    t.after(async () => {
      if (proc?.child.exitCode === null) proc.child.kill()
      await proc?.closed
      server.closeAllConnections()
      server.close()
      db.close()
    })
    const issue = links.change('alice',{ op:'issue', name:'出差电脑' })
    proc = launch('hive/pair.mjs','--url',url,'--workspace',workspace)
    proc.child.stdin.end(issue.code + '\n')
    await t.waitFor(() => {
      const d = links.list('alice')[0]
      assert.ok(d?.online && Number.isInteger(d.latencyMs), proc.log())
    }, { timeout:8000 })
    const [entry] = links.list('alice')
    assert.deepEqual(links.list('bob'), [])
    const task = work.submit('alice','yu',{ kind:'inventory',device:entry.id,workspace:root },{platform:'web'})
    await t.waitFor(() => assert.equal(work.get('alice',task.id).status, 'done', proc.log()), { timeout:6000 })
    const result = work.get('alice',task.id).result
    assert.match(result,/计划\.txt/)
    assert.doesNotMatch(result,/outside|body must not|workers|json/)
    assert.equal(proc.log().includes(issue.code),false)
    assert.equal(JSON.stringify(messages).includes(workspace),false)
    proc.child.kill()
    await proc.closed
    const dir = join(root,'.bothouse-next','workers')
    const [config] = await readdir(dir)
    messages.length = 0
    proc = launch('work/worker.mjs','--config',join(dir,config))
    await t.waitFor(() => assert.ok(messages.length,proc.log()), {timeout:7000})
    links.change('alice',{ op:'unlink', id:entry.id })
    const [code] = await proc.closed
    assert.equal(code,1)
    assert.match(proc.log(),/HTTP 401/)
    assert.deepEqual(links.list('alice'),[])
  })

test('a device edits only with a local grant, and a task cannot leave its real workspace', async () => {
  const root = await realpath(await mkdtemp(join(tmpdir(), 'worker scopes ')))
  const base = join(root,'授权')
  const sub = join(base,'代码')
  const other = join(root,'另一份')
  await mkdir(sub, { recursive:true })
  await mkdir(other)
  await symlink(other,join(base,'link-out'),process.platform === 'win32' ? 'junction' : 'dir')
  await writeFile(join(sub,'readme.txt'),'只读取名称')
  const fake = "require('node:fs').readFileSync(0); console.log(JSON.stringify({path:process.cwd(),args:process.argv.slice(2)}))"
  const config = { workspace:base, models:{codex:{type:'cli',command:process.execPath, args:['-e',fake],cwd:sub}} }
  const task = input => execute({kind:'model',model:'codex',input:{text:'只核对参数',...input}},config)
  assert.equal(JSON.parse(await task({})).path,await realpath(sub))
  assert.equal(JSON.parse(await task({workspace:'.'})).path,await realpath(base))
  assert.equal(JSON.parse(await task({workspace:'代码'})).path,await realpath(sub))
  assert.equal(JSON.parse(await task({workspace:sub})).path,await realpath(sub))
  for (const workspace of [other,'../另一份','link-out','代码/readme.txt','missing']) {
    await assert.rejects(task({workspace}), /授权目录/)
  }
  const files = await execute({kind:'inventory',input:{workspace:'代码'}}, config)
  assert.match(files,/readme.txt/)
  await assert.rejects(task({edit:true}), /--allow-edits/)
  config.workspace = await realpath(base)
  config.paired = true
  await assert.rejects(task({edit:true,editable:true}), /--allow-edits/)
  config.editable = true
  await assert.rejects(task({workspace:'link-out',edit:true}), /授权目录/)
  // Stand-in Node reads a script called "exec", so argv is observable without calling Codex.
  await writeFile(join(sub,'exec'),fake)
  const call = JSON.parse(await task({edit:true,workspace:sub, args:['ignored']}))
  assert.equal(call.path, await realpath(sub))
  assert.equal(call.args[call.args.indexOf('--sandbox')+1], 'workspace-write')
  assert.ok(!call.args.includes('ignored'))
  assert.equal(pairedArgs('codex').includes('read-only'),true)
  assert.equal(pairedArgs('claude').includes('acceptEdits'),false)
  const args=pairedArgs('claude',true)
  assert.equal(args[args.indexOf('--tools')+1],'Read,Edit,Write')
  assert.ok(args.includes('acceptEdits'))
})

test('edit permission comes from the pairing, never from heartbeat metadata', () => {
  using db = new DatabaseSync(':memory:')
  let auth = access(makeConfig())
  const links = createLinks(db,{auth})
  const {code} = links.change('alice',{op:'issue',name:'编辑台'})
  assert.throws(()=>links.pair({code,editable:true}), /选择本机模型/)
  const grant=links.pair({code,editable:true,models:['codex']})
  links.seen(auth.worker(request(grant.token)),{editable:false})
  assert.equal(links.list('alice')[0].editable,true)
  const readOnly=links.change('alice',{op:'issue',name:'普通电脑'})
  const other=links.pair({code:readOnly.code,models:['codex']})
  links.seen(auth.worker(request(other.token)),{editable:true})
  assert.equal(links.list('alice')[1].editable,false)
  auth=access(makeConfig())
  const resumed=createLinks(db,{auth})
  assert.equal(resumed.list('alice').find(d=>d.id===grant.device).editable,true)
  assert.equal(resumed.list('alice').find(d=>d.id===other.device).editable,false)
})
