import assert from 'node:assert/strict'
import { test } from 'node:test'
import { DatabaseSync } from 'node:sqlite'
import { createHome } from '../home.mjs'
import { UserError } from '../input.mjs'

test('new households have three resident presets independent of the selected engine', () => {
  using db = new DatabaseSync(':memory:')
  const home = createHome(db)
  home.init('new')
  assert.deepEqual(home.roles('new').map(r => [r.id, r.name, r.builtin, r.avatar]), [
    ['claude', 'Claude', 'claude', '/art/claude-original-face.webp'],
    ['gpt', 'GPT', 'gpt', '/art/gpt-original-face.webp'],
    ['deepseek', 'DeepSeek', 'deepseek', '/art/deepseek-original-face.webp'],
  ])
  assert.equal(home.defaultRole('new'), 'claude')
  assert.deepEqual(home.album('new').participants, ['claude', 'gpt'])
  db.exec("UPDATE residents SET avatar='/art/deepseek.svg' WHERE id='deepseek'")
  const edited = home.edit('new', 'deepseek', { name: '改名', description: '探索地理', hobby: '画地图', avatar: '/art/guest.svg' })
  assert.equal(edited.name, 'DeepSeek')
  assert.equal(edited.description, '探索地理')
  assert.equal(home.roles('new')[2].avatar, '/art/deepseek-original-face.webp')
  assert.deepEqual(home.addPresets('new'), [])
  // A user may first try the new local house, then import existing IM bindings.
  home.init('new', { legacy: true })
  assert.equal(home.role('new', 'yu').name, '小雨')
  assert.equal(home.defaultRole('new'), 'claude')
  assert.equal(home.role('new', 'deepseek').description, '探索地理')
})

test('older households keep their own names, photos, conversations and default unless presets are explicitly added', () => {
  using db = new DatabaseSync(':memory:')
  const home = createHome(db)
  home.init('old', { legacy: true })
  home.edit('old', 'yu', { description: '小雨修改过的设定', hobby: '剪纸' })
  const guest = home.moveIn('old', { name: 'GPT', avatar: 'data:image/png;base64,QUJD', description: '自定义住户' })
  const original = home.roles('old')
  assert.deepEqual(original.map(r => [r.id, r.builtin]), [['xia', 'xia'], ['yu', 'yu'], [guest.id, '']])
  home.say('old', 'yu', 'user', '早上好')
  const reopened = createHome(db)
  reopened.init('old')
  assert.deepEqual(reopened.roles('old'), original)
  assert.equal(reopened.defaultRole('old'), 'xia')
  const version = reopened.version('old')
  assert.deepEqual(reopened.addPresets('old').map(r => r.id), ['claude', 'deepseek'])
  assert.notEqual(reopened.version('old'), version)
  assert.deepEqual(reopened.addPresets('old'), [])
  assert.deepEqual(reopened.roles('old').slice(0, 3), original)
  assert.equal(reopened.defaultRole('old'), 'xia')
  assert.deepEqual(reopened.album('old').participants, ['xia', 'yu'])
  assert.equal(reopened.messages('old', 'yu')[0].text, '早上好')
  assert.deepEqual(reopened.messages('old', 'claude'), [])
})

test('an imported resident shares one album event with exactly the selected residents', () => {
  using db = new DatabaseSync(':memory:')
  const home = createHome(db)
  home.init('alice')
  home.init('bob')
  const { id } = home.moveIn('alice', { name: '阿青', description: '喜欢画画。' })
  const before = home.events('alice').length
  const version = home.version('alice')
  const first = home.album('alice', [id, 'gpt'])
  assert.notEqual(home.version('alice'), version)
  assert.equal(home.events('alice').length, before + 1)
  assert.deepEqual(home.events('alice')[0], first)
  assert.deepEqual(first.participants, [id, 'gpt'])
  assert.equal(first.role, id)
  assert.equal(first.kind, 'album')
  assert.match(first.text, /阿青和GPT.*第一次/)
  assert.deepEqual(home.eventsFor('alice', id)[0], first)
  assert.deepEqual(home.eventsFor('alice', 'gpt')[0], first)
  assert.equal(home.eventsFor('alice', 'claude').some(event => event.id === first.id), false)
  assert.equal(home.eventsFor('bob', 'gpt').some(event => event.id === first.id), false)
  assert.deepEqual(home.eventsFor('bob', id), [])

  const again = home.album('alice', ['gpt', id])
  assert.match(again.text, /GPT和阿青.*再次/)
  const group = home.album('alice', ['claude', id, 'gpt'])
  assert.match(group.text, /Claude、阿青和GPT.*第一次/)
  assert.match(home.album('alice', [id, 'gpt', 'claude']).text, /再次/)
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
  for (const ids of [null, 'claude', [], ['claude'], ['claude', 'claude'], ['claude', ' claude '], ['gpt', {}],
    ['gpt', 'unknown'], ['claude', other.id], ['claude', 'gpt', ...more]]) {
    assert.throws(() => home.album('alice', ids), UserError)
  }
  assert.deepEqual(home.events('alice'), before)
  assert.equal(home.version('alice'), version)
  assert.equal(home.album('alice', ['claude', ...more]).participants.length, 6)
})

test('personal events use the requested time range and limit before the home feed cut-off', () => {
  using db = new DatabaseSync(':memory:')
  let now = 50
  const home = createHome(db, () => now)
  home.init('alice')
  assert.deepEqual(home.events('alice'), [], 'a new household should not have fabricated activities')
  assert.match(home.album('alice', ['claude', 'gpt']).text, /第一次/)
  for (now = 100; now <= 104; now++) home.record('alice', 'claude', 'tea', 'Claude泡茶')
  for (let i = 0; i < 30; i++) home.record('alice', 'gpt', 'routine', 'GPT读书')
  assert.equal(home.events('alice').length, 24)
  assert.ok(home.events('alice').every(event => event.role === 'gpt'))
  assert.deepEqual(home.eventsFor('alice', 'claude').map(e => e.at), [104, 103, 102])
  const selection = home.eventsFor('alice', 'claude', { since: 101, before: 104, limit: 10 })
  assert.deepEqual(selection.map(e => e.at), [103, 102, 101])
  assert.deepEqual(selection[0].participants, ['claude'])
  assert.deepEqual(home.eventsFor('alice', 'gpt', { since: 100, before: 105 }), [])
  assert.equal(home.eventsFor('alice', 'gpt', { limit: 1 }).length, 1)
  assert.match(home.album('alice', ['gpt', 'claude']).text, /再次/)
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
