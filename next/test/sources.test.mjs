import assert from 'node:assert/strict'
import { lstat, mkdir, mkdtemp, unlink, utimes, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { createLibrary } from '../knowledge/library.mjs'
import { citations, createLookup } from '../knowledge/lookup.mjs'
import { createSources } from '../knowledge/sources.mjs'

async function removeSample(t, path) {
  assert.ok((await lstat(path)).isFile())
  t.diagnostic('Removing temporary test file ' + path)
  await unlink(path)
}

async function sample(t, directory, name, text) {
  const path = join(directory, name)
  await writeFile(path, text, { flag: 'wx' })
  t.after(() => removeSample(t, path))
  return path
}

test('Chinese terms can span a heading and a line, with stronger direct matches first', async t => {
  const directory = await mkdtemp(join(tmpdir(), 'bothouse-sources-'))
  const file = await sample(t, directory, '环境.md', [
    '# 星湖', '## 预览环境', '端口：9345', '星湖预览端口 = 9345', '# 远山预览环境', '端口：8123',
  ].join('\r\n'))
  const search = createSources(directory)
  const updatedAt = (await lstat(file)).mtimeMs
  assert.deepEqual(await search('请问星湖预览端口是多少？'), [
    { file: '环境.md', line: 4, updatedAt, text: '星湖预览端口 = 9345' },
    { file: '环境.md', line: 3, updatedAt, text: '端口：9345' },
  ])
  assert.deepEqual(await search('北海预览端口是多少？'), [])
  assert.deepEqual((await search('星湖现在的端口是多少？')).map(h => h.line), [4, 3])
  assert.deepEqual(await search('把 abc 转为大写'), [])
  assert.deepEqual(await search('请问是什么？'), [])
  assert.deepEqual(await search('md'), [])
  assert.deepEqual((await search('远山预览环境')).map(h => h.line), [6])
})

test('English words are case-insensitive and exact, and a search observes edits and deletion', async t => {
  const directory = await mkdtemp(join(tmpdir(), 'bothouse-sources-'))
  const search = createSources(directory)
  const file = join(directory, 'preview.TXT')
  const query = 'What is the StarLake preview port?'
  await writeFile(file, 'StarLake support team\nSTARLAKE port 8123', { flag: 'wx' })
  try {
    const hits = await search(query)
    assert.deepEqual(hits.map(h => h.text), ['STARLAKE port 8123'])
    await writeFile(file, 'StarLake support team\nSTARLAKE port 9345')
    await utimes(file, 1700000000, 1700000000)
    assert.deepEqual(await search(query), [
      { file: 'preview.TXT', line: 2, updatedAt: 1700000000000, text: 'STARLAKE port 9345' },
    ])
    assert.deepEqual(await search('where is the port for an unrelated service?'), [])
  } finally {
    await removeSample(t, file)
  }
  assert.deepEqual(await search(query), [])
})

test('each directory is independent and only small visible top-level source files qualify', async t => {
  const alice = await mkdtemp(join(tmpdir(), 'bothouse-sources-'))
  const bob = join(alice, 'bob')
  await mkdir(bob)
  await sample(t, bob, 'note.txt', '星湖端口 9345')
  await sample(t, alice, '.private.md', '星湖端口 8123')
  await sample(t, alice, 'note.json', '星湖端口 8123')
  await sample(t, alice, 'large.txt', '星湖端口 8123' + ' '.repeat(128 * 1024))
  assert.deepEqual(await createSources(alice)('星湖端口'), [])
  assert.deepEqual((await createSources(bob)('星湖端口')).map(h => h.text), ['星湖端口 9345'])
  assert.deepEqual(await createSources()('星湖端口'), [])
})

test('at most three distinct snippets keep the match in view without splitting emoji', async t => {
  const directory = await mkdtemp(join(tmpdir(), 'bothouse-sources-'))
  const lines = [1, 1, 2, 3, 4].map(n => '文'.repeat(800) + '柠檬茶' + n + '🍋'.repeat(500))
  await sample(t, directory, '茶单.md', lines.join('\n'))
  const hits = await createSources(directory)('柠檬茶')
  assert.deepEqual(hits.map(h => h.line), [1, 3, 4])
  assert.ok(hits.every(h => h.text.includes('柠檬茶') && h.text.isWellFormed()))
  assert.ok(hits.reduce((sum, h) => sum + h.text.length, 0) <= 1600)
})

test('same-name folder and imported files with different claims keep both citations', async t => {
  using db = new DatabaseSync(':memory:')
  const directory = await mkdtemp(join(tmpdir(), 'bothouse-sources-'))
  const name = '星湖.md'
  await sample(t, directory, name, '星湖端口 9345\n端口变更记录\n端口备注')
  const library = createLibrary(db, () => 1000)
  const doc = library.put('alice', { name, text: '星湖端口 8123\n端口约定' })
  const lookup = createLookup({ knowledge: { directory } }, undefined, { library, owner: 'alice' })
  for (const query of ['星湖端口是多少？', '/资料 星湖端口']) {
    const { items, raw } = await lookup(query)
    assert.equal(raw, query.startsWith('/'))
    assert.deepEqual(items.slice(0, 2).map(h => h.text), ['星湖端口 9345', '星湖端口 8123'])
    assert.deepEqual(items.map(h => [h.id, h.line]), [[undefined, 1], [doc.id, 1], [undefined, 2]])
    assert.match(citations(items), /^\[1\] 星湖\.md 第 1 行 .*\n\[2\] 个人资料 · 星湖\.md 第 1 行/)
  }
})
