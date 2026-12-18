import { lstat, readFile, writeFile } from 'node:fs/promises'
import { parseArgs } from 'node:util'
import { field } from '../input.mjs'

// The old wizard appends its own instructions after the persona. Everything
// from the first marker onward stays with the old installation.
export function personaCard(markdown, name) {
  const [before, section] = markdown.replace(/\r\n?/g, '\n').split('<!-- conest:', 2)
  if (!/^(diary|reply-language|team|hooks|tools) -->(\n|$)/.test(section))
    throw new Error('无法确认旧版向导的人设分界。请在 Next 手动填写角色。')
  const text = before.trim()
  const heading = /^# (?:角色：|Character:)[ \t]*([^\n]+)(?:\n|$)/.exec(text)
  if (!heading && !name) throw new Error('人设没有角色名标题。请用 --name 指定名字。')
  return {
    name: field((name ?? heading[1]).trim(), '角色名', 24),
    description: field(text.slice(heading?.[0].length ?? 0).trim(), '角色设定', 3000),
  }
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
