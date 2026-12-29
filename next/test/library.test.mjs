import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { lstat, unlink } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { createLibrary } from '../knowledge/library.mjs'
import { createLookup } from '../knowledge/lookup.mjs'

test('reopening SQLite retains exact text while the list only includes metadata', async t => {
  const path = join(tmpdir(), 'bothouse-library-' + randomUUID() + '.sqlite')
  t.after(async () => {
    assert.ok((await lstat(path)).isFile())
    t.diagnostic('Removing temporary test database ' + path)
    await unlink(path)
  })
  const name = '出行.计划.MD', text = '\r\n# 集合地点\r\n\r\n 北门见 🚌  \r\n'
  let doc
  {
    using db = new DatabaseSync(path)
    const library = createLibrary(db, () => 1234)
    doc = library.put('alice', { name, text, topic: '  ' })
    assert.deepEqual(doc, { id: doc.id, name, topic: '出行.计划', updatedAt: 1234, bytes: Buffer.byteLength(text) })
  }
  using db = new DatabaseSync(path)
  const library = createLibrary(db)
  assert.deepEqual(library.list('alice'), [doc])
  assert.deepEqual(library.get('alice', doc.id), { ...doc, text })
  assert.deepEqual(await library.search('alice', '北门'), [
    { source: 'library', id: doc.id, file: name, line: 4, text: '北门见 🚌', updatedAt: 1234 },
  ])
})

test('same names stay independent when another owner views, updates or removes a document', async () => {
  using db = new DatabaseSync(':memory:')
  let time = 1000
  const library = createLibrary(db, () => time)
  const name = '行程.txt'
  const a = library.put('alice', { name, text: '集合地点：东门' })
  const b = library.put('bob', { name, text: '集合地点：南门' })
  assert.notEqual(a.id, b.id)
  assert.throws(() => library.get('bob', a.id), { status: 404 })
  assert.equal(library.remove('bob', a.id), false)
  time = 2000
  const edit = library.put('alice', { name, text: '集合地点：西门', topic: '  春游  ' })
  assert.equal(edit.id, a.id)
  assert.equal(edit.updatedAt, time)
  assert.equal(edit.topic, '春游')
  assert.deepEqual(library.list('alice'), [edit])
  assert.deepEqual(await library.search('alice', '东门'), [])
  assert.deepEqual((await library.search('alice', '集合地点')).map(h => h.text), ['集合地点：西门'])
  assert.equal(library.remove('alice', a.id), true)
  assert.deepEqual(library.list('alice'), [])
  assert.deepEqual(await library.search('alice', '西门'), [])
  assert.deepEqual(library.list('bob'), [b])
  assert.equal(library.get('bob', b.id).text, '集合地点：南门')
})

test('only top-level text files up to 128 KiB are accepted; a failed edit leaves the old one intact', () => {
  using db = new DatabaseSync(':memory:')
  const library = createLibrary(db)
  const name = '计划.txt', text = '茶'.repeat(43690) + 'ab'
  const doc = library.put('alice', { name, text })
  assert.equal(doc.bytes, 128 * 1024)
  assert.throws(() => library.put('alice', { name, text: text + 'c' }), { status: 413 })
  for (const badName of ['../note.md', 'C:\\note.txt', 'sub/notes.txt', '.hidden.md', 'note.md.exe']) {
    assert.throws(() => library.put('alice', { name: badName, text: 'data' }), { status: 400 })
  }
  for (const body of ['  ', 'binary\0data', '\ud800', 1]) {
    assert.throws(() => library.put('alice', { name, text: body }), { status: 400 })
  }
  assert.throws(() => library.put('alice', { name, text, topic: 'one\ntwo' }), { status: 400 })
  assert.deepEqual(library.list('alice'), [doc])
})

test('the same lookup sees new imports, fresh edits and deletions without forwarding private queries', async t => {
  using db = new DatabaseSync(':memory:')
  const library = createLibrary(db)
  const web = t.mock.fn(async () => [])
  const lookup = createLookup({ search: { baseUrl: 'https://example.test', auto: true } }, web,
    { library, owner: 'alice' })
  assert.equal(lookup('星湖端口是多少？'), undefined)
  const name = '配置.md', topic = '星湖'
  const doc = library.put('alice', { name, topic, text: '端口：8123' })
  const first = await lookup('星湖端口是多少？')
  assert.equal(first.items[0].text, '端口：8123')
  assert.equal(first.raw, false)
  library.put('alice', { name, topic, text: '端口：9345' })
  const follow = await lookup('那现在呢？', undefined, first.focus)
  assert.deepEqual(follow.items.map(h => h.text), ['端口：9345'])
  assert.deepEqual((await lookup('星湖最新版本是什么？')).items, [])
  assert.deepEqual((await lookup('/资料 未知版本')).items, [])
  library.remove('alice', doc.id)
  assert.deepEqual((await lookup('那现在呢？', undefined, first.focus)).items, [])
  assert.equal(lookup('星湖端口是多少？'), undefined)
  library.put('alice', { name, topic: 'ＡＢＣ', text: '发布计划' })
  assert.deepEqual((await lookup('abc最新版本是什么？')).items, [])
  assert.equal(web.mock.callCount(), 0)
})

test('a one-character Chinese topic can answer a direct question', async () => {
  using db = new DatabaseSync(':memory:')
  const library = createLibrary(db)
  library.put('alice', { name: '茶.md', text: '绿茶、红茶。' })
  const lookup = createLookup({}, undefined, { library, owner: 'alice' })
  assert.equal((await lookup('茶有什么？')).items[0]?.text, '绿茶、红茶。')
})
