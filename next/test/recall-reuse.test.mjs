import assert from 'node:assert/strict'
import test from 'node:test'
import { start } from '../start.mjs'

async function setup(t) {
  const calls = []
  const house = await start({
    port: 0,
    config: { life: false, users: { me: { defaultModel: 'test', models: { test: {} } } } },
    generate(_, input) {
      calls.push(input)
      return input.sources?.[0]?.text ?? input.facts?.[0]?.value ?? input.history.at(-1)?.content ?? '收到'
    },
  })
  t.after(() => house.close())
  async function api(path, data) {
    const res = await fetch(house.url + '/api/' + path, data && {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data),
    })
    const body = await res.json()
    assert.equal(res.status, 200, body.error)
    return body
  }
  const ask = async (text, role = 'gpt') => (await api('chat', { role, text })).reply
  return { ask, api, calls }
}

test('identical fact exchanges occupy one pair in the model context and remain visible in chat', async t => {
  const { ask, api, calls } = await setup(t)
  await ask('/记住 送货点=鹭岛渡口')
  const q = '我的送货点在哪？'
  for (let i = 0; i < 6; i++) assert.equal(await ask(q), '鹭岛渡口')
  const { messages } = await api('state?view=desk&role=gpt')
  assert.equal(messages.filter(m => m.text === q).length, 6)
  assert.deepEqual(calls.at(-1).facts, [])
  assert.deepEqual(calls.at(-1).history.map(m => m.content), [q, '鹭岛渡口'])
  await ask('把送货点改成海湾码头')
  assert.equal(await ask(q), '海湾码头')
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /鹭岛渡口/)
})

test('distinct keys with the same value and repeated ordinary turns survive context compaction', async t => {
  const { ask, calls } = await setup(t)
  await ask('/记住 新住处=云海旅馆')
  await ask('/记住 旧住处=云海旅馆')
  for (const q of ['我新住处在哪里？', '我旧住处在哪里？', '嗯', '嗯', '继续']) await ask(q)
  assert.deepEqual(calls.at(-1).history.filter(m => m.role === 'user').map(m => m.content),
    ['我新住处在哪里？', '我旧住处在哪里？', '嗯', '嗯'])
})

test('questions about the last sourced reply recheck it instead of retrieving older chat history', async t => {
  const { ask, api, calls } = await setup(t)
  await ask('/记住 送货点=鹭岛渡口')
  await ask('我的送货点在哪？')
  const topic = '海风影展'
  await api('save-document', { topic, name: '影展.md', text: '集合时间是19:00。' })
  const { id } = await api('forum', { op: 'post', topic, title: '集合', text: '地点待定' })
  await api('forum', { op: 'confirm', id, text: '集合地点是东门售票处。' })
  const before = calls.length
  await ask('海风影展的集合地点是什么？')
  for (const q of ['上次回答里写的是什么？', '刚才你说的地址是什么？', '上一条说的具体地点呢？']) {
    const reply = await ask(q)
    assert.match(reply, /东门售票处/, q)
    assert.doesNotMatch(reply, /鹭岛渡口/)
    assert.equal(calls.length, before)
  }
  await api('forum', { op: 'correct', id, text: '改在北门大厅碰头。' })
  assert.match(await ask('你刚才说的是哪个门？'), /北门大厅/)
  assert.equal(calls.length, before)
  assert.match(await ask('帮我写一句带上刚才集合地点的提醒'), /北门大厅/)
  assert.equal(calls.length, before+1)
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /东门售票处|鹭岛渡口/)
  assert.match(await ask('刚才的集合时间呢？'), /19:00/)
  assert.doesNotMatch(await ask('上次回答里写的是什么？', 'claude'), /北门大厅|19:00/)
  await ask('翻译“你刚才说的是哪个门？”')
  assert.equal(calls.at(-1).sources, undefined)
  assert.deepEqual(calls.at(-1).history, [])
  await ask('海风影展在哪里集合？')
  await api('forum', { op: 'expire', id })
  const atExpiry = calls.length
  assert.match(await ask('上次回答里写的是什么？'), /过期/)
  assert.equal(calls.length, atExpiry)
})
