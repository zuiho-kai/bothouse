import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { createLibrary } from '../knowledge/library.mjs'
import { createLookup } from '../knowledge/lookup.mjs'
import { createSources } from '../knowledge/sources.mjs'

test('natural time questions keep the topic and ask for the time of the named action', async () => {
  using db = new DatabaseSync(':memory:')
  const library = createLibrary(db, () => 1000)
  const { id } = library.put('me', { name: '日程.md', topic: '海风影展', text: [
    '集合时间是周六 18:00。', '放映地点在南厅，集合时间是 18:30。', '放映时间是周六 19:00。',
  ].join('\n') })
  library.put('me', { name: '山谷影展.md', text: '放映时间是周五 21:00。' })
  const lookup = createLookup({ search: { publicAuto: true } }, assert.fail, { owner: 'me', library, publicSearch: assert.fail })
  for (const question of ['海风影展几点放映？', '海风影展什么时候放映？', '请问海风影展几点钟开始放映呢？',
    '海风影展何时放映？', '海风影展什么时间放映？', '/资料 海风影展几点放映']) {
    assert.deepEqual((await lookup(question)).items, [
      { source: 'library', id, file: '日程.md', line: 3, text: '放映时间是周六 19:00。', updatedAt: 1000 },
    ], question)
  }
  for (const question of ['海风影展今天几点放映？', '今天海风影展什么时候放映？', '海风影展什么时候入场？'])
    assert.deepEqual((await lookup(question)).items, [], question)
})

test('a different action can use the same local phrasing without losing a date qualifier', async () => {
  const search = createSources()
  const documents = [{ file: '安排.md', text: '# 江畔音乐会\n放映时间是九点。\n今天入场时间是七点。', updatedAt: 1000 }]
  assert.deepEqual((await search('江畔音乐会今天几点入场？', documents)).map(hit => hit.line), [3])
  assert.deepEqual(await search('江畔音乐会明天几点入场？', documents), [])
  assert.deepEqual(await search('另一个音乐会今天几点入场？', documents), [])
})
