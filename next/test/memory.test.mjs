import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { createMemory, delta } from '../knowledge/memory.mjs'

function setup(t) {
  const db = new DatabaseSync(':memory:')
  t.after(() => db.close())
  return { db, memory: createMemory(db) }
}

const drink = { key: 'drink', value: '绿茶', source: 'message-1', terms: ['喝', '饮品'] }

test('recall uses literal terms in continuous Chinese and ignores unrelated messages', t => {
  const { memory } = setup(t)
  const fact = memory.put('amy', 'mai', drink)
  assert.deepEqual(fact, { ...drink, version: 1, updatedAt: fact.updatedAt })
  assert.ok(Number.isFinite(Date.parse(fact.updatedAt)))
  assert.deepEqual(memory.recall('amy', 'mai', '晚上给我带点喝的吧'), [fact])
  assert.deepEqual(memory.recall('amy', 'mai', '我上次选的饮品是绿茶吗？'), [fact])
  assert.deepEqual(memory.recall('amy', 'mai', '明天会下雨吗？'), [])
  assert.deepEqual(memory.recall('amy', 'mai', ''), [])
})

test('forced keys take priority, are unique, and share the recall limit with text matches', t => {
  const { memory } = setup(t)
  const facts = ['a', 'b', 'c', 'd'].map(key =>
    memory.put('amy', 'mai', { key, value: '热', source: 'prefs', terms: ['饮品'] }))
  const [a, b, c, d] = facts
  assert.deepEqual(memory.recall('amy', 'mai', '饮品'), [d, c, b])
  const keys = ['missing', 'a', 'a', 'c']
  assert.deepEqual(memory.recall('amy', 'mai', '', { keys }), [a, c])
  assert.deepEqual(memory.recall('amy', 'mai', '饮品', { keys }), [a, c, d])
  assert.deepEqual(memory.recall('amy', 'mai', '饮品', { keys, limit: 1 }), [a])
  assert.deepEqual(memory.recall('amy', 'mai', '饮品', { keys, limit: 0 }), [])
})

test('correction replaces old value, aliases and source for every reader', t => {
  const { memory, db } = setup(t)
  const first = memory.put('amy', 'mai', drink)
  const reader = createMemory(db)
  const revised = memory.put('amy', 'mai', {
    key: 'drink', value: '豆浆', source: 'message-2', terms: ['早餐'],
  })
  assert.ok(revised.version > first.version)
  assert.deepEqual(reader.list('amy', 'mai'), [revised])
  assert.equal(revised.source, 'message-2')
  assert.deepEqual(reader.recall('amy', 'mai', '买点绿茶饮品'), [])
  assert.deepEqual(reader.recall('amy', 'mai', '明早早餐'), [revised])
  assert.deepEqual(reader.recall('amy', 'mai', '', { keys: ['drink'] }), [revised])
})

test('users and roles keep independent facts even through correction and deletion', t => {
  const { memory, db } = setup(t)
  memory.put('amy', 'mai', drink)
  const otherUser = memory.put('bea', 'mai', { ...drink, value: '汽水' })
  const otherRole = memory.put('amy', 'lin', { ...drink, value: '咖啡' })
  memory.put('amy', 'mai', { ...drink, value: '红茶' })
  assert.equal(memory.forget('amy', 'mai', 'drink'), true)
  assert.equal(memory.forget('amy', 'mai', 'drink'), false)
  const reader = createMemory(db)
  assert.deepEqual(reader.list('amy', 'mai'), [])
  assert.deepEqual(reader.recall('amy', 'mai', '喝', { keys: ['drink'] }), [])
  assert.deepEqual(reader.recall('bea', 'mai', '喝'), [otherUser])
  assert.deepEqual(reader.recall('amy', 'lin', '', { keys: ['drink'] }), [otherRole])
})

test('delta sends a corrected or deliberately recreated fact once and leaves seen unchanged', t => {
  const { memory } = setup(t)
  const initial = memory.put('amy', 'mai', drink)
  assert.deepEqual(delta([initial]), [initial])
  const seen = Object.freeze({ drink: initial.version })
  assert.deepEqual(delta([initial], seen), [])
  memory.forget('amy', 'mai', 'drink')
  const fresh = memory.put('amy', 'mai', { ...drink, value: '乌龙茶' })
  assert.deepEqual(delta([fresh, fresh], seen), [fresh])
  const revised = memory.put('amy', 'mai', { ...drink, value: '白茶' })
  assert.deepEqual(delta([fresh, revised, initial], seen), [revised])
  assert.deepEqual(delta([fresh], { drink: revised.version }), [])
  const place = memory.put('amy', 'mai', { key: 'place', value: '窗边' })
  assert.deepEqual(delta([initial, place], seen), [place])
  assert.deepEqual(seen, { drink: initial.version })
})

test('English terms ignore case and word fragments, blank terms never match', t => {
  const { memory } = setup(t)
  const fact = memory.put('amy', 'mai', {
    key: 'language', value: 'Go', source: 'message-3', terms: ['SQL', '  '],
  })
  assert.deepEqual(memory.recall('amy', 'mai', '用sql做这个'), [fact])
  assert.deepEqual(memory.recall('amy', 'mai', 'go home'), [fact])
  assert.deepEqual(memory.recall('amy', 'mai', 'good morning'), [])
})

test('malformed terms cannot overwrite a fact or its structured source', t => {
  const { memory } = setup(t)
  const source = { room: 'tea', message: 'm1' }
  const fact = memory.put('amy', 'mai', { key: 'drink', value: '抹茶', source })
  assert.deepEqual(fact.source, source)
  assert.deepEqual(fact.terms, [])
  for (const terms of ['茶', ['茶', null]]) {
    assert.throws(() => memory.put('amy', 'mai', { ...drink, terms }), /terms/)
  }
  assert.deepEqual(memory.list('amy', 'mai'), [fact])
})
