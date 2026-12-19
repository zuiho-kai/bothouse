import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { mkdir, mkdtemp, readdir, readFile, symlink, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import { compose } from '../app.mjs'

const cli = fileURLToPath(new URL('../migrate/project.mjs', import.meta.url))
async function sample() {
  const root = await mkdtemp(join(tmpdir(), 'Next 迁入 '))
  const notes = join(root, '笔记')
  await mkdir(notes)
  const put = (name, data) => writeFile(join(notes, name), data)
  const run = (...args) => spawnSync(process.execPath, [cli, '--notes', notes, ...args], { cwd: root, encoding: 'utf8' })
  return { root, put, run, out: join(root, '独立空间') }
}

test('project migration previews in memory, then reopens exactly one new space with intact UTF-8 parts', async () => {
  const { root, put, run, out } = await sample()
  const original = '\uFEFF' + '星'.repeat(43689) + '🐳尾行\r\n'
  await put('星图.md', original)
  await put('行程.TXT', '海边见。')
  await put('settings.json', 'ignored')
  await mkdir(join(root, '笔记', 'old'))
  await put('old/不会复制.md', 'ignored')
  await writeFile(join(root, '角色.md'), '核对点单。\n<!-- conest:tools -->\n旧版附录')
  const persona = ['--persona', '角色.md', '--name', '晓树']
  const preview = run(...persona)
  assert.equal(preview.status, 0, preview.stderr)
  assert.match(preview.stdout, /内存/)
  assert.match(preview.stdout, /2 份笔记.*3 篇/)
  assert.deepEqual((await readdir(root)).sort(), ['笔记', '角色.md'])
  const saved = run(...persona, '--out', out)
  assert.equal(saved.status, 0, saved.stderr)
  assert.doesNotMatch(saved.stdout, /尾行|海边见|旧版附录/)
  const path = join(out, 'house.sqlite')
  const before = await readFile(path)
  assert.match(run('--out', out).stderr, /已存在/)
  assert.deepEqual(await readFile(path), before)
  using db = new DatabaseSync(path)
  const app = await compose(db, { life:false }, { fetchImpl:assert.fail, execute:assert.fail, generate:assert.fail })
  const { roles, documents, jobs } = app.state('me')
  assert.equal(roles.find(r=>r.name==='晓树').description, '核对点单。')
  assert.deepEqual(jobs, [])
  assert.equal(documents.length, 3)
  const parts = documents.filter(d=>d.name.startsWith('星图')).sort((a,b)=>a.name.localeCompare(b.name))
  const restored = await Promise.all(parts.map(d=>app.handle('me','document',{id:d.id})))
  assert.equal(restored.map(d=>d.text).join(''), original)
  await app.stop()
})

test('all bad sources are reported before creating a directory or overwriting a generated name', async () => {
  const { root, put, run, out } = await sample()
  await put('空.md', '\r\n ')
  await put('截断.txt', Buffer.from([0xe6,0xb5]))
  await put('大.md', '你'.repeat(50000))
  await put('大.part-1.md', '保留原件')
  const failed = run('--out', out)
  assert.equal(failed.status, 1)
  assert.match(failed.stderr, /空.md.*空白/)
  assert.match(failed.stderr, /截断.txt.*UTF-8/)
  assert.match(failed.stderr, /大.part-1.md.*重名/)
  assert.deepEqual(await readdir(root), ['笔记'])
})

test('only explicit wizard files can supply a persona and its appendix never becomes a note', async () => {
  const { root, put, run, out } = await sample()
  await writeFile(join(root, '规则.md'), '# 角色：晓树\n不明分界。')
  assert.match(run('--persona','规则.md','--out',out).stderr, /分界/)
  await put('角色.md', '# 角色：晓树\n核对点单。\n<!-- conest:team -->\n旧团队')
  assert.notEqual(run('--persona','笔记/角色.md','--out',out).status, 0)
  assert.notEqual(run('--persona','config.toml','--out',out).status, 0)
  await assert.rejects(readFile(join(out,'house.sqlite')), {code:'ENOENT'})
})

test('the offline importer only accepts ordinary notes in the selected folder', async () => {
  const { root, run, out } = await sample()
  await writeFile(join(root, 'outside.txt'), '外部')
  const path = join(root, '笔记', '引用.md')
  if (process.platform === 'win32') await mkdir(path)
  else await symlink(join(root, 'outside.txt'), path)
  const result = run('--out',out)
  assert.equal(result.status, 1)
  assert.match(result.stderr, /普通文件/)
  assert.doesNotMatch(result.stderr, /外部/)
})

test('one preflight lists bad persona and notes, then exact exclusions leave good notes usable after restart', async () => {
  const { root, put, run, out } = await sample()
  await writeFile(join(root,'人设.md'), '# 角色：晓树')
  await put('空.md', '')
  const broken = Buffer.from([0xe6, 0xb5])
  await put('截断.txt', broken)
  await put('非空.md', '保留。')
  const failed = run('--persona','人设.md','--out',out)
  assert.equal(failed.status, 1)
  assert.match(failed.stderr, /人设.*分界/)
  assert.match(failed.stderr, /空.md.*空白/)
  assert.match(failed.stderr, /截断.txt.*UTF-8/)
  const exclude = ['--exclude-note','空.md','--exclude-note','截断.txt']
  const partial = run(...exclude.slice(0,2),'--out',out)
  assert.equal(partial.status, 1)
  assert.match(partial.stderr, /截断.txt.*UTF-8/)
  for (const typo of ['*.md','无此文件.md','../人设.md','截断.TXT']) {
    const rejected = run(...exclude,'--exclude-note',typo,'--out',out)
    assert.equal(rejected.status, 1)
    assert.match(rejected.stderr,/未找到/)
  }
  assert.deepEqual((await readdir(root)).sort(), ['人设.md','笔记'])
  const preview = run(...exclude)
  assert.equal(preview.status, 0, preview.stderr)
  assert.match(preview.stdout, /1 份笔记，共 1 篇资料。人设 0 份。.*保留 2 份/)
  const saved = run(...exclude,'--out',out)
  assert.equal(saved.status, 0, saved.stderr)
  assert.ok(saved.stdout.startsWith(preview.stdout))
  assert.deepEqual(await readFile(join(root,'笔记','截断.txt')),broken)
  using db = new DatabaseSync(join(out,'house.sqlite'))
  const app = await compose(db, { life:false })
  const docs = app.state('me').documents
  assert.deepEqual(docs.map(d=>d.name), ['非空.md'])
  assert.equal((await app.handle('me','document',docs[0])).text, '保留。')
  await app.stop()
})

test('wiki import keeps relative paths, same-name pages and split text after restart', async () => {
  const { root, put, run, out } = await sample()
  const wiki = join(root,'页面')
  const original = '👋'.repeat(32768) + '结尾\r\n'
  const index = '[甲](甲/指南.md)\n[乙](乙/指南.md)'
  for (const dir of ['甲','乙','.隐藏']) await mkdir(join(wiki,dir),{recursive:true})
  await writeFile(join(wiki,'索引.md'),index)
  await writeFile(join(wiki,'甲','指南.md'),'见[另一篇](../乙/指南.md)')
  await writeFile(join(wiki,'乙','指南.md'),original)
  await writeFile(join(wiki,'.隐藏','忽略.md'),'')
  await writeFile(join(wiki,'其他.txt'),'')
  const preview = spawnSync(process.execPath,[cli,'--wiki',wiki],{encoding:'utf8'})
  assert.equal(preview.status,0,preview.stderr)
  assert.match(preview.stdout,/3 篇 wiki.*4 篇资料/)
  await put('指南.md','笔记')
  const result = run('--wiki',wiki,'--out',out)
  assert.equal(result.status,0,result.stderr)
  using db = new DatabaseSync(join(out,'house.sqlite'))
  const app = await compose(db,{life:false})
  const pages = new Map()
  for (const doc of app.state('me').documents)
    pages.set(doc.name,(await app.handle('me','document',doc)).text)
  assert.equal(pages.size,5)
  assert.equal(pages.get('指南.md'),'笔记')
  assert.equal(pages.get('wiki／索引.md'),index)
  assert.equal(pages.get('wiki／甲／指南.md'),'见[另一篇](../乙/指南.md)')
  assert.equal(pages.get('wiki／乙／指南.part-1.md')+pages.get('wiki／乙／指南.part-2.md'),original)
  await app.stop()
})

test('wiki refuses ambiguous paths, conflicts, nested personas and links before saving', async () => {
  const { root, put, run, out } = await sample()
  const wiki = join(root,'页面')
  await mkdir(join(wiki,'甲'),{recursive:true})
  const migrate = (...args) => run('--wiki',wiki,...args,'--out',out)
  const persona = join(wiki,'甲','人设.md')
  await writeFile(persona,'# 角色：晓树\n核对点单。\n<!-- conest:team -->\n旧团队')
  assert.match(migrate('--persona',persona).stderr,/人设/)
  await put('wiki／甲／人设.md','笔记重名')
  assert.match(migrate().stderr,/重名|全角/)
  await writeFile(join(wiki,'甲／人设.md'),'路径重名')
  assert.match(migrate('--exclude-note','wiki／甲／人设.md').stderr,/全角/)
  if (process.platform !== 'win32') {
    const links = join(root,'链接')
    await mkdir(links)
    await symlink(join(root,'笔记'),join(links,'目录'))
    assert.match(run('--wiki',links,'--out',out).stderr,/符号链接/)
  }
  await assert.rejects(readFile(join(out,'house.sqlite')),{code:'ENOENT'})
})
