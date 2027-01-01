import { lstat, readFile, writeFile } from 'node:fs/promises'
import { parseArgs } from 'node:util'
import { wizardPersona } from '../web/wizard-persona.mjs'

export function personaCard(markdown, name) {
  const card = wizardPersona(markdown, name)
  if (!card.name) throw new Error('人设没有角色名标题。请用 --name 指定名字。')
  return card
}

async function main() {
  const { positionals, values } = parseArgs({
    allowPositionals: true, options: { name: { type: 'string' }, out: { type: 'string' } },
  })
  const [source] = positionals
  if (positionals.length !== 1 || !/\.md$/i.test(source) || !(await lstat(source)).isFile())
    throw new Error('用法：node next/migrate/persona.mjs 人设.md [--name 名字] [--out 角色卡.json]')
  const markdown = new TextDecoder('utf-8', { fatal: true }).decode(await readFile(source))
  const json = JSON.stringify(personaCard(markdown, values.name), null, 2)
  if (values.out === undefined) {
    console.log(json)
    console.error('仅预览。已略去首个向导标记及后文。核对名字、设定和隐私后，用 --out 指定新 JSON 文件。')
    return
  }
  if (!/\.json$/i.test(values.out)) throw new Error('请用 --out 指定新的 .json 文件。')
  await writeFile(values.out, json + '\n', { flag: 'wx', mode: 0o600 })
  console.log('已生成角色卡。到 Next 的「共居空间 → 添加角色 → 从角色卡导入」核对并保存。')
}

if (import.meta.main) {
  try { await main() } catch (error) {
    console.error(error.code === 'EEXIST' ? '文件已存在。请换个文件名，原文件没有改动。' : error.message)
    process.exitCode = 1
  }
}
