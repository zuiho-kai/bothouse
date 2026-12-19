import { constants } from 'node:fs'
import { lstat, mkdir, open, readdir, realpath } from 'node:fs/promises'
import { dirname, extname, join, resolve } from 'node:path'
import { backup, DatabaseSync } from 'node:sqlite'
import { parseArgs } from 'node:util'
import { compose } from '../app.mjs'
import { personaCard } from './persona.mjs'

const limit = 128 * 1024
const decoder = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true })

async function read(path) {
  if (!(await lstat(path)).isFile()) throw new Error('只接受普通文件')
  const file = await open(path, constants.O_RDONLY | constants.O_NOFOLLOW)
  try {
    const before = await file.stat({bigint:true})
    const bytes = await file.readFile()
    const after = await file.stat({bigint:true})
    if (before.mtimeNs !== after.mtimeNs || BigInt(bytes.length) !== before.size)
      throw new Error('读取时文件已变动，请重试')
    return bytes
  } finally { await file.close() }
}

function* split(bytes, name) {
  const ext = extname(name)
  for (let start=0, part=1; start<bytes.length; part++) {
    let end = Math.min(start + limit, bytes.length)
    if (end < bytes.length) {
      const newline = bytes.subarray(start, end).lastIndexOf(10)
      if (newline >= 0 && decoder.decode(bytes.subarray(start,start+newline)).trim()) end = start + newline + 1
      else while (end > start && (bytes[end] & 0xc0) === 0x80) end--
      if (end === start) throw new Error('UTF-8 编码不完整')
    }
    const target = bytes.length <= limit ? name : name.slice(0,-ext.length) + '.part-' + part + ext
    yield { target, bytes: bytes.subarray(start,end) }
    start = end
  }
}

async function main() {
  const { values: { notes, persona, name, out } } = parseArgs({options:{
    notes:{type:'string'}, persona:{type:'string'}, name:{type:'string'}, out:{type:'string'},
  }})
  if (!notes || (name !== undefined && !persona) || (persona !== undefined && !/\.md$/i.test(persona)))
    throw new Error('用法：node next/migrate/project.mjs --notes 笔记目录 [--persona 人设.md [--name 名字]] [--out 全新目录]')
  const root = resolve(notes)
  if (!(await lstat(root)).isDirectory()) throw new Error('请选择真实的笔记目录')
  using db = new DatabaseSync(':memory:')
  db.exec('PRAGMA temp_store=MEMORY')
  const app = await compose(db,{life:false})
  if (persona) {
    if (await realpath(dirname(resolve(persona))) === await realpath(root))
      throw new Error('请把向导人设放在笔记目录外，避免把向导附录当作笔记')
    const card = personaCard(decoder.decode(await read(persona)), name)
    await app.handle('me','roles',card)
  }

  const files = (await readdir(root)).filter(file=>/\.(md|txt)$/i.test(file)).sort()
  if (!files.length && !persona) throw new Error('目录中没有 .md 或 .txt 笔记')
  // The library normally updates by name. Reserve originals before naming any fragments.
  const reserved = new Set(files)
  let count = 0
  const errors = []
  for (const file of files) {
    try {
      if (file !== file.trim() || file.startsWith('.')) throw new Error('请在副本上更换文件名')
      const bytes = await read(join(root,file))
      if (!bytes.length) throw new Error('文件为空白')
      for (const {target,bytes:chunk} of split(bytes,file)) {
        if (target !== file && reserved.has(target)) throw new Error(JSON.stringify(target) + ' 分段重名')
        reserved.add(target)
        const text = decoder.decode(chunk)
        if (!text.trim()) throw new Error('笔记或分段为空白')
        const doc = await app.handle('me','save-document',{name:target,text})
        const saved = await app.handle('me','document',{id:doc.id})
        if (saved.name !== target || !Buffer.from(saved.text).equals(chunk)) throw new Error('原文回读不一致')
        count++
      }
    } catch (error) {
      const reason = error.code === 'ERR_ENCODING_INVALID_ENCODED_DATA' ? 'UTF-8 编码不完整' : error.message
      errors.push(JSON.stringify(file) + ' ' + reason)
    }
  }
  await app.stop()
  if (errors.length) throw new Error(errors.join('\n') + '\n本次未生成数据目录。')
  console.log('内存核对通过。' + files.length + ' 份笔记，共 ' + count + ' 篇资料。人设 ' + Number(!!persona) + ' 份。')
  if (out === undefined) return
  await mkdir(out,{mode:0o700})
  await backup(db,join(out,'house.sqlite'))
  console.log('独立空间已保存。启动时用 --data 指定刚生成的目录。')
}

try { await main() } catch (error) {
  console.error(error.code==='EEXIST' ? '目标目录已存在，请换用全新路径。' : error.message)
  process.exitCode = 1
}
