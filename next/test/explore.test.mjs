import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { createHome } from '../home.mjs'
import { createExplore } from '../knowledge/explore.mjs'
import { createMemory } from '../knowledge/memory.mjs'
import { createLibrary } from '../knowledge/library.mjs'

test('local search uses the signed-in owner, keeps chats and agreements role-specific and omits private fields', async () => {
  using db = new DatabaseSync(':memory:')
  const home = createHome(db), library = createLibrary(db), memory = createMemory(db)
  for (const owner of ['a', 'b']) {
    home.init(owner)
    const prefix = owner === 'a' ? '春天' : '私人内容'
    library.put(owner, { name: prefix + '.md', text: '开头'.repeat(300) + '山茶花展' })
    for (const role of ['claude', 'gpt']) {
      const text = (role === 'claude' ? prefix : '私人内容') + '山茶'
      memory.put(owner, role, { key: '花期', value: text, source: { note: '私人内容' } })
      home.say(owner, role, 'user', text)
    }
  }
  home.say('a', 'claude', 'notice', '山茶重复回执')
  const forum = { search(owner, query) {
    assert.equal(owner, 'a')
    assert.equal(query, '山茶')
    return [{ id: 'post', title: '花期', text: '花期规划', topic: '赏花', replies: [],
      history: [{ text: '山茶花开', revision: 1, status: 'expired', createdAt: 101 }] }]
  } }
  const town = { snapshot(owner, residents) {
    assert.equal(owner, 'a')
    assert.equal(residents[0].id, 'claude')
    return { journal: [{ id: 2, resident: 'claude', text: '去看山茶花', at: 200 }] }
  } }
  const work = { list(owner, limit) {
    assert.deepEqual([owner, limit], ['a', 80])
    return [{ id: 'job', title: '山茶花行程', status: 'done', result: '整理完成', updatedAt: 10,
      input: { text: '私人内容' }, source: { chatId: '私人内容' } }]
  } }
  const explore = createExplore({ home, library, memory, town, work, forum, searchWeb: assert.fail })
  const result = await explore('a', { role: 'claude', query: '  山茶  ', scope: 'local', owner: 'b' })
  assert.equal(result.query, '山茶')
  assert.deepEqual(result.items.map(hit => hit.kind).sort(), ['chat','forum','jobs','library','memory','town'])
  assert.equal(result.items[0].id, 'job')
  assert.match(result.items.find(hit => hit.kind === 'forum').detail, /已过期/)
  const doc = result.items.find(hit => hit.kind === 'library')
  assert.ok(doc.text.length < 350)
  assert.match(doc.text, /山茶花展/)
  assert.doesNotMatch(JSON.stringify(result), /私人内容|重复回执|chatId|input|source/)
})

test('only an explicit web request reaches the provider and gets no private search context', async () => {
  using db = new DatabaseSync(':memory:')
  const home = createHome(db)
  home.init('a')
  const signal = new AbortController().signal
  const calls = []
  const explore = createExplore({ home, searchWeb: async (...args) => {
    calls.push(args)
    return [{ title: '示例', text: '摘要', publishedAt: null, url: 'https://example.org/', debug: 'private' }]
  } })
  const data = { query: '光合作用', role: 'gpt', scope: 'web', previous: '私人内容' }
  await assert.rejects(explore('a', { ...data, role: 'unknown' }), /住户/)
  await assert.rejects(explore('a', { ...data, query: ' ' }), /搜索词/)
  await assert.rejects(explore('a', { ...data, scope: 'other' }), /联网/)
  const { items } = await explore('a', data, signal)
  assert.deepEqual(calls, [['a', '光合作用', signal]])
  assert.deepEqual(items, [{ kind: 'web', id: 'https://example.org/', title: '示例', text: '摘要', publishedAt: null, url: 'https://example.org/' }])
})
