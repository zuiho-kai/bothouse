import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { lstat, mkdtemp, readFile, unlink, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { start } from '../start.mjs'

test('two configured CLIs hand their results to the lead, and only a confirmed summary becomes a fact',
  { timeout: 20000 }, async t => {
    const cwd = await mkdtemp(join(tmpdir(), 'bothouse-handoff-'))
    const cli = join(cwd, 'fixture.mjs')
    const log = join(cwd, 'inputs.jsonl')
    const gate = join(cwd, 'release')
    await writeFile(log, '')
    await writeFile(gate, '')
    await writeFile(cli, `
      import { appendFileSync, readFileSync } from 'node:fs'
      import { setTimeout as delay } from 'node:timers/promises'
      const [name, answer] = process.argv.slice(2)
      const input = readFileSync(0, 'utf8')
      appendFileSync('inputs.jsonl', JSON.stringify({ name, input }) + '\\n')
      if (name === 'map' || name === 'hours') {
        while (!readFileSync('release', 'utf8')) await delay(25)
      }
      console.log(answer)
    `)
    const calls = async () => (await readFile(log, 'utf8')).split('\n').filter(Boolean).map(line => JSON.parse(line))
    const model = (name, answer) => ({ type: 'cli', command: process.execPath, args: [cli, name, answer], cwd, timeoutMs: 10000 })
    const models = {
      map: model('map', '北门离车站最近'), hours: model('hours', '闭馆前半小时停止入场'),
      lead: model('lead', '下午三点在北门集合'), chat: model('chat', 'unexpected model call'),
    }
    const config = { life: false, users: { me: { workspace: cwd, defaultModel: 'chat', models } } }
    const house = await start({ config, port: 0 })
    async function clean(path) {
      assert.ok((await lstat(path)).isFile())
      t.diagnostic(`Removing temporary CLI fixture ${path}`)
      await unlink(path)
    }
    t.after(async () => {
      await house.close()
      await clean(cli)
      await clean(log)
      await clean(gate)
    })

    async function api(path, body) {
      const response = await fetch(house.url + '/api/' + path, body && {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ role: 'gpt', ...body }),
      })
      const data = await response.json()
      assert.equal(response.status, 200, data.error)
      return data
    }
    await api('jobs', {
      kind: 'group', requestId: randomUUID(), text: '周六参观展览', lead: 'lead',
      members: [{ model: 'map', focus: '选择入口' }, { model: 'hours', focus: '核对开放时间' }],
    })
    await t.waitFor(async () => assert.equal((await calls()).length, 2), { timeout: 6000 })
    const progress = await api('chat', { text: '/进度' })
    assert.match(progress.reply, /选择入口/)
    assert.match(progress.reply, /核对开放时间/)
    assert.deepEqual((await calls()).map(call => call.name).sort(), ['hours', 'map'])
    await writeFile(gate, 'go')
    await t.waitFor(async () => {
      assert.equal((await api('state')).jobs.find(j => j.model === 'lead')?.status, 'done')
    }, { timeout: 6000 })

    const before = await api('state')
    const lead = before.jobs.find(j => j.model === 'lead')
    assert.equal(lead.result, '下午三点在北门集合')
    assert.deepEqual(lead.references.map(r => r.model), ['map', 'hours'])
    assert.deepEqual(before.facts.gpt, [])
    assert.doesNotMatch(before.messages.map(m => m.text).join('\n'), /北门离车站最近|闭馆前半小时停止入场/)
    assert.equal(before.messages.filter(m => m.text.includes(lead.result)).length, 1)
    await api('save-result', { id: lead.id, revision: lead.revision, key: '集合安排', value: lead.result })
    assert.match((await api('chat', { text: '/查 集合安排' })).reply, /下午三点在北门集合/)
    const { facts } = await api('state')
    assert.equal(facts.gpt.length, 1)
    assert.deepEqual(facts.claude, [])
    assert.equal(facts.gpt[0].value, lead.result)
    assert.equal(facts.gpt[0].source.jobId, lead.id)
    assert.equal(facts.gpt[0].source.revision, lead.revision)

    const trace = await calls()
    assert.equal(trace.length, 3)
    assert.equal(trace[2].name, 'lead')
    const inputs = Object.fromEntries(trace.map(call => [call.name, call.input]))
    assert.match(inputs.map, /周六参观展览[\s\S]*选择入口/)
    assert.match(inputs.hours, /周六参观展览[\s\S]*核对开放时间/)
    assert.doesNotMatch(inputs.map, /核对开放时间|北门离车站最近|闭馆前半小时停止入场/)
    assert.doesNotMatch(inputs.hours, /选择入口|北门离车站最近|闭馆前半小时停止入场/)
    assert.match(inputs.lead, /北门离车站最近/)
    assert.match(inputs.lead, /闭馆前半小时停止入场/)
  })
