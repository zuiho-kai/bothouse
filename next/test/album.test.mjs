import assert from 'node:assert/strict'
import { test } from 'node:test'
import { DatabaseSync } from 'node:sqlite'
import { createHome } from '../home.mjs'
import { UserError } from '../input.mjs'

test('an imported resident shares one album event with exactly the selected residents', () => {
  using db = new DatabaseSync(':memory:')
  const home = createHome(db)
  home.init('alice')
  home.init('bob')
  const { id } = home.moveIn('alice', { name: '阿青', description: '喜欢画画。' })
  const before = home.events('alice').length
  const version = home.version('alice')
  const first = home.album('alice', [id, 'yu'])
  assert.notEqual(home.version('alice'), version)
  assert.equal(home.events('alice').length, before + 1)
  assert.deepEqual(home.events('alice')[0], first)
  assert.deepEqual(first.participants, [id, 'yu'])
  assert.equal(first.role, id)
  assert.equal(first.kind, 'album')
  assert.match(first.text, /阿青和小雨.*第一次/)
  assert.deepEqual(home.eventsFor('alice', id)[0], first)
  assert.deepEqual(home.eventsFor('alice', 'yu')[0], first)
  assert.equal(home.eventsFor('alice', 'xia').some(event => event.id === first.id), false)
  assert.equal(home.eventsFor('bob', 'yu').some(event => event.id === first.id), false)
  assert.deepEqual(home.eventsFor('bob', id), [])

  const again = home.album('alice', ['yu', id])
  assert.match(again.text, /小雨和阿青.*再次/)
  const group = home.album('alice', ['xia', id, 'yu'])
  assert.match(group.text, /小夏、阿青和小雨.*第一次/)
  assert.match(home.album('alice', [id, 'yu', 'xia']).text, /再次/)
})

test('album rejects malformed, duplicate and foreign participants without writing any event', () => {
  using db = new DatabaseSync(':memory:')
  const home = createHome(db)
  home.init('alice')
  home.init('bob')
  const other = home.moveIn('bob', { name: '小柏', description: '喜欢骑车。' })
  const more = Array.from({ length: 5 }, (_, i) =>
    home.moveIn('alice', { name: '邻居' + i, description: '喜欢园艺。' }).id)
  const before = home.events('alice')
  const version = home.version('alice')
  for (const ids of [null, 'xia', [], ['xia'], ['xia', 'xia'], ['xia', ' xia '], ['yu', {}],
    ['yu', 'unknown'], ['xia', other.id], ['xia', 'yu', ...more]]) {
    assert.throws(() => home.album('alice', ids), UserError)
  }
  assert.deepEqual(home.events('alice'), before)
  assert.equal(home.version('alice'), version)
  assert.equal(home.album('alice', ['xia', ...more]).participants.length, 6)
})

test('personal events use the requested time range and limit before the home feed cut-off', () => {
  using db = new DatabaseSync(':memory:')
  let now = 50
  const home = createHome(db, () => now)
  home.init('alice')
  assert.deepEqual(home.events('alice'), [], 'a new household should not have fabricated activities')
  assert.match(home.album('alice', ['xia', 'yu']).text, /第一次/)
  for (now = 100; now <= 104; now++) home.record('alice', 'xia', 'tea', '小夏泡茶')
  for (let i = 0; i < 30; i++) home.record('alice', 'yu', 'routine', '小雨读书')
  assert.equal(home.events('alice').length, 24)
  assert.ok(home.events('alice').every(event => event.role === 'yu'))
  assert.deepEqual(home.eventsFor('alice', 'xia').map(e => e.at), [104, 103, 102])
  const selection = home.eventsFor('alice', 'xia', { since: 101, before: 104, limit: 10 })
  assert.deepEqual(selection.map(e => e.at), [103, 102, 101])
  assert.deepEqual(selection[0].participants, ['xia'])
  assert.deepEqual(home.eventsFor('alice', 'yu', { since: 100, before: 105 }), [])
  assert.equal(home.eventsFor('alice', 'yu', { limit: 1 }).length, 1)
  assert.match(home.album('alice', ['yu', 'xia']).text, /再次/)
})

test('a pre-participant database keeps old album and private event fields across reopen', () => {
  using db = new DatabaseSync(':memory:')
  db.exec(`
    CREATE TABLE house_events (
      id INTEGER PRIMARY KEY, owner TEXT NOT NULL, role TEXT NOT NULL,
      kind TEXT NOT NULL, text TEXT NOT NULL, at INTEGER NOT NULL
    );
    INSERT INTO house_events VALUES
      (1, 'alice', 'xia', 'album', '旧相册', 100),
      (2, 'alice', 'xia', 'tea', '旧茶杯', 101),
      (3, 'bob', 'yu', 'album', '另一家的相册', 102);
  `)
  const home = createHome(db)
  assert.deepEqual(home.eventsFor('alice', 'yu'), [
    { id: 1, role: 'xia', kind: 'album', text: '旧相册', at: 100, participants: ['xia', 'yu'] },
  ])
  assert.deepEqual(home.eventsFor('alice', 'xia').map(e => e.id), [2, 1])
  assert.deepEqual(home.eventsFor('bob', 'xia').map(e => e.id), [3])
  const snapshot = home.events('alice')
  const reopened = createHome(db)
  assert.deepEqual(reopened.events('alice'), snapshot)
  assert.deepEqual(reopened.eventsFor('alice', 'yu').map(e => e.id), [1])
})
