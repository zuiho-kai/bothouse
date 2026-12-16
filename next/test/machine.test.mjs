import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { appendFile, lstat, mkdir, mkdtemp, readFile, unlink, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { start } from '../start.mjs'

test('a restarted hub and worker do not repeat a completed action or one awaiting a receipt',
  { timeout: 20000 }, async t => {
    const data = await mkdtemp(join(tmpdir(), 'bothouse-machine-'))
    const local = join(data, 'local')
    const machine = join(data, 'machine')
    const file = join(data, 'worker.json')
    const runs = join(machine, 'runs.txt')
    await mkdir(local)
    await mkdir(machine)
    await writeFile(join(local, 'local.txt'), 'local')
    await writeFile(runs, '')

    // The second command records its side effect, then waits until the hub is offline.
    const command = script => ({ command: process.execPath, args: ['-e', 'const fs=require("node:fs");' + script] })
    const actions = {
      stamp: command('fs.appendFileSync("runs.txt", "A"); console.log("stamp accepted")'),
      pause: command(`
        fs.appendFileSync('runs.txt', 'B')
        setInterval(() => { if (fs.readFileSync('runs.txt','utf8').includes('!')) process.exit(0) }, 25)
        setTimeout(() => process.exit(1), 10000)
      `),
    }
    const token = randomUUID()
    await writeFile(file, JSON.stringify({ token, workspace: machine, actions }), { mode: 0o600 })
    const devices = { desk: { token, actions: ['stamp', 'pause', 'removed'] } }
    const config = { users: { me: { workspace: local, devices } } }
    let now = Date.now()
    const open = () => start({ data, config, port: 0, now: () => now })
    let hub = await open()
    let child, closed
    function connect() {
      child = spawn(process.execPath, [join(import.meta.dirname, '../work/worker.mjs'), '--url', hub.url, '--config', file], {
        cwd: data, windowsHide: true, stdio: 'ignore',
        env: { HOME: data, USERPROFILE: data, TEMP: data, TMP: data, TMPDIR: data, SystemRoot: process.env.SystemRoot },
      })
      closed = once(child, 'close')
    }
    async function clean(path) {
      assert.ok((await lstat(path)).isFile())
      t.diagnostic(`Removing temporary test file ${path}`)
      await unlink(path)
    }
    t.after(async () => {
      child?.kill()
      await closed
      await hub?.close()
      await clean(file)
      await clean(runs)
      await clean(join(local, 'local.txt'))
      await clean(join(data, 'house.sqlite'))
    })

    async function submit(requestId, action, device = 'desk', expected = 200) {
      const response = await fetch(hub.url + '/api/jobs', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ requestId, role: 'yu', kind: action ? 'action' : 'inventory', device, action }),
      })
      assert.equal(response.status, expected)
      return response.json()
    }
    const state = async () => (await fetch(hub.url + '/api/state')).json()
    await submit('local-list', null, 'local')
    await submit('not-allowed', 'other', 'desk', 400)
    await submit('not-installed', 'removed')
    await submit('stamp-once', 'stamp')
    await submit('in-flight', 'pause')
    connect()
    await t.waitFor(async () => assert.equal(await readFile(runs, 'utf8'), 'AB'), { timeout: 6000 })
    await hub.close()
    hub = null
    await appendFile(runs, '!')
    await closed

    now += 31000
    hub = await open()
    assert.equal((await submit('stamp-once', 'stamp')).status, 'done')
    const remote = await submit('machine-list')
    connect()
    // A fresh inventory proves the new worker has drained the queue.
    await t.waitFor(async () => {
      assert.equal((await state()).jobs.find(j => j.id === remote.id).status, 'done')
    }, { timeout: 6000 })
    const { jobs, messages } = await state()
    assert.equal(jobs.length, 5)
    const here = jobs.find(j => j.device === 'local').result
    const there = jobs.find(j => j.id === remote.id).result
    assert.match(here, /local\.txt/)
    assert.doesNotMatch(here, /runs\.txt/)
    assert.match(there, /runs\.txt/)
    assert.doesNotMatch(there, /local\.txt/)
    assert.match(jobs.find(j => j.input.action === 'removed').error, /未配置/)
    assert.equal(jobs.find(j => j.input.action === 'pause').status, 'interrupted')
    assert.equal(await readFile(runs, 'utf8'), 'AB!')
    assert.equal(messages.filter(m => m.from === 'notice').length, 5)
    assert.equal(messages.filter(m => m.text.includes('stamp accepted')).length, 1)
    assert.equal(messages.filter(m => m.text.includes('失联')).length, 1)
  })
