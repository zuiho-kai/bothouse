import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { randomUUID } from 'node:crypto'
import { mkdir, mkdtemp, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import test from 'node:test'
import { start } from '../start.mjs'
import { deviceTurns } from '../work/turns.mjs'

test('each person can use their own identically named device model, even while it is busy', { timeout: 20000 }, async t => {
  const root = await mkdtemp(join(tmpdir(), 'bothouse-personal-'))
  const token = () => randomUUID()
  const profile = () => ({ webToken: token(), defaultModel:'desk/draft',
    devices: { desk: { token: token(), models:['draft'] } } })
  const users = { alice:profile(), bob:profile() }
  const house = await start({ port:0, config: { users } })
  const workers = []
  const release = join(root, 'alice', 'resume')
  t.after(async () => {
    await writeFile(release, 'ok')
    for (const { process, closed } of workers) {
      process.kill()
      await closed
    }
    await house.close()
  })
  const script = [
    'const fs=require("node:fs"), path=require("node:path")',
    'const content=fs.readFileSync(0,"utf8")',
    'if(content==="长任务"){',
    ' const timer=setInterval(()=>{ if(fs.existsSync("resume")){ clearInterval(timer);console.log("后台结果") }},25)',
    ' setTimeout(()=>process.exit(1),12000).unref()',
    '}else console.log(path.basename(process.cwd())+" 收到 "+content)',
  ].join('\n')
  for (const [owner, profile] of Object.entries(users)) {
    const workspace = join(root, owner)
    await mkdir(workspace)
    const file = join(workspace, 'worker.json')
    const draft = { type:'cli', command:process.execPath, args:['-e',script] }
    await writeFile(file, JSON.stringify({ workspace, token:profile.devices.desk.token, models:{ draft } }), { mode: 0o600 })
    const child = spawn(process.execPath, [join(import.meta.dirname,'../work/worker.mjs'), '--url', house.url, '--config', file], {
      windowsHide:true, cwd:workspace, stdio:'ignore',
      env: { HOME:workspace, USERPROFILE:workspace, SystemRoot:process.env.SystemRoot, TEMP:root, TMP:root },
    })
    workers.push({ process:child, closed:once(child,'close') })
  }
  async function api(owner, action, input) {
    const res = await fetch(house.url + '/api/' + action, {
      method: input ? 'POST' : 'GET',
      headers: { Authorization:'Bearer ' + users[owner].webToken, 'Content-Type':'application/json' },
      body: input ? JSON.stringify({ role:'gpt', ...input }) : undefined, signal:AbortSignal.timeout(8000),
    })
    assert.ok(res.ok, String(res.status))
    return res.json()
  }
  await api('alice','chat',{text:'/记住 星湖端口=8123'})
  await api('alice','chat',{text:'/后台 desk/draft 长任务'})
  await t.waitFor(async () => assert.equal((await api('alice','state')).jobs[0].status, 'running'), { timeout:5000 })
  const [a, b] = await Promise.all(['alice','bob'].map(owner => api(owner,'chat',{text:'星湖端口呢？'})))
  assert.match(a.reply,/alice 收到[\s\S]*8123/)
  assert.match(b.reply,/bob 收到/)
  assert.doesNotMatch(b.reply,/8123|alice/)
  const d = await api('alice', 'chat', { text:'只要这句', direct:true })
  assert.equal(d.reply,'alice 收到 只要这句')
  const state = await api('alice','state')
  assert.deepEqual(state.chatModels, ['desk/draft'])
  assert.deepEqual(state.jobs.map(j => j.status), ['running'])
  assert.deepEqual((await api('bob','state')).jobs, [])
  await writeFile(release, 'ok')
  await t.waitFor(async () => assert.equal((await api('alice','state')).jobs[0].result,'后台结果'), {timeout:5000})
})

test('a cancelled or disconnected foreground request cannot post a late reply or initiate a retry', async () => {
  const turns = deviceTurns()
  const a = { owner:'alice', device:'pc', model:'m' }
  const b = { ...a, owner:'bob' }
  const cancel = new AbortController()
  const reply = turns.generate(a, { text:'hello', signal:cancel.signal })
  assert.equal(turns.accept(b,'claim',{}).job, null)
  const { job } = turns.accept(a,'claim',{})
  assert.equal(turns.accept(a,'claim',{}).job, null)
  assert.equal(turns.accept(b,'finish',{ id:job.id, result:'other' }).accepted, false)
  cancel.abort()
  await assert.rejects(reply, /已结束/)
  assert.equal(turns.accept(a,'finish',{ id:job.id, result:'late' }).accepted, false)
  assert.equal(turns.accept(a,'claim',{}).job, null)
  turns.stop()
})
