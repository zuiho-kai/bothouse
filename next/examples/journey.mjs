import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { join } from 'node:path'
import { execute } from '../work/worker.mjs'
import { dualEntry } from './dual-entry.mjs'

export async function journey() {
  const token = randomUUID()
  const sent = []
  const desk = { token, models: ['茶单筛选'] }
  const room = await dualEntry(msg => sent.push(msg), { me: { devices: { desk } } })
  const cli = { type: 'cli', command: process.execPath, args: [join(import.meta.dirname, 'journey-tea.mjs')] }
  const config = { workspace: import.meta.dirname, models: { 茶单筛选: cli } }
  const role = 'claude'

  async function request(path, body) {
    const headers = { 'Content-Type': 'application/json' }
    if (path.startsWith('/worker/')) headers.Authorization = 'Bearer ' + token
    const response = await fetch(room.url + path, body && { method: 'POST', headers, body: JSON.stringify(body) })
    const data = await response.json()
    assert.equal(response.status, 200, path + ' ' + (data.error || response.status))
    return data
  }
  const chat = async text => (await request('/api/chat', { role, text })).reply
  const state = () => request('/api/state?role=' + role)
  const finish = async receipt => (await request('/worker/finish', receipt)).accepted
  async function run() {
    const { job } = await request('/worker/claim', {})
    assert.ok(job, '本机执行端未领到任务')
    const result = await execute(job, config, AbortSignal.timeout(10_000))
    return { id: job.id, revision: job.revision, result }
  }

  let report
  try {
    const brief = '/后台 desk/茶单筛选 牛奶'
    await room.send(brief, 7)
    const { jobs: queued } = await state()
    assert.deepEqual(queued.map(j => [j.role, j.device, j.status, j.input.text]), [[role, 'desk', 'queued', '牛奶']])
    const { id } = queued[0]
    const number = id.slice(0, 8)
    assert.equal(sent.length, 1)
    assert.ok(sent[0].message.includes('已排队。编号 ' + number))

    // Hold the real result until the client changes the request. No timer race.
    const first = await run()
    assert.deepEqual(first, { id, revision: 1, result: '共 1 项：牛奶' })
    assert.match(await chat('/改口 ' + number + ' 茶'), /第 2 版/)
    assert.equal(await finish(first), false)
    const second = await run()
    assert.deepEqual(second, { id, revision: 2, result: '共 2 项：绿茶、乌龙茶' })
    assert.equal(await finish(second), true)
    assert.equal(await finish(second), false)
    await room.send(brief, 7) // Retry the same incoming OneBot event.

    const { jobs, messages } = await state()
    assert.deepEqual(jobs.map(j => [j.id, j.revision, j.status, j.input.text, j.result]), [[id, 2, 'done', '茶', second.result]])
    const notices = messages.filter(m => m.from === 'notice')
    assert.deepEqual(notices.map(m => m.task), [{ id, revision: 2 }])
    const receipt = notices[0].text
    assert.deepEqual(receipt.split('\n').slice(1), [second.result])
    assert.ok(!receipt.includes('牛奶'))
    assert.equal(await chat('/结果 ' + number), receipt)

    const key = '茶饮清单'
    await request('/api/save-result', { role, id, revision: 2, key, value: jobs[0].result })
    assert.equal(await chat('/查 ' + key), key + ' · ' + second.result)
    const { facts } = await state()
    assert.deepEqual(facts[role].map(f => [f.key, f.value, f.source.jobId, f.source.revision]),
      [[key, second.result, id, 2]])
    report = { number, receipt, result: second.result }
  } finally {
    await room.close()
  }
  // Closing drains pending callbacks, including any accidental duplicate.
  assert.deepEqual(sent.map(m => m.user_id), [101, 101])
  assert.equal(sent[1].message, report.receipt)
  return report
}

if (import.meta.main) {
  const { number, receipt, result } = await journey()
  console.log(`模拟 QQ #${number} → 本机 CLI 查「牛奶」→ 客户端改口 → 本机 CLI 重查「茶」`)
  console.log('旧版和重复提交均被拒收。原私聊收到一次接单、一次结果。\n' + receipt)
  console.log('客户端核对并保存第 2 版，再查茶饮清单 · ' + result)
}
