import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { mkdtemp, readFile, readdir, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import { compose } from '../app.mjs'
import { personaCard } from '../migrate/persona.mjs'
import { readCard } from '../web/card.mjs'

test('the browser reads the same wizard fields as the CLI, leaving an absent name for the form', async () => {
  const file = markdown => new File([markdown], '个人目录名不作为角色名.MD')
  for (const marker of ['diary', 'reply-language', 'team', 'hooks', 'tools']) {
    const body = '喜欢记录会议。\r\n只写结论。\r\n<!-- conest:' + marker + ' -->\r\n旧设置和补充内容'
    const source = '\uFEFF# 角色：小晴\r\n\r\n' + body
    assert.deepEqual(await readCard(file(source)), personaCard(source))
    assert.deepEqual(await readCard(file(body)), { name: '', description: '喜欢记录会议。\n只写结论。' })
    assert.throws(() => personaCard(body), /--name/)
  }
  const unknown = '旧配置\n<!-- conest:unknown -->\n旧规则\n<!-- conest:team -->'
  await assert.rejects(readCard(file(unknown)), /人设分界/)
  await assert.rejects(readCard(file('# 角色：晓树\n项目规则')), /人设分界/)
  await assert.rejects(readCard(file(new Uint8Array([0xff]))), /UTF-8/)
})

test('wizard Markdown previews locally, imports once and survives reopening for only its new owner', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'Next 人设 '))
  const cli = fileURLToPath(new URL('../migrate/persona.mjs', import.meta.url))
  const run = (...args) => spawnSync(process.execPath, [cli, ...args], { cwd: dir, encoding: 'utf8' })
  const description = '整理会议记录。\n' + '先核对出处。'.repeat(800) + '\n只写已确认的决定。'
  const source = ['\uFEFF# 角色：晓树', '', description, '', '<!-- conest:diary -->', '读旧日记',
    '<!-- conest:reply-language -->', '旧版语言规则', '<!-- conest:hooks -->', '旧版工具',
    '<!-- conest:team -->', '旧版负责人及进行中的任务'].join('\n').replaceAll('\n', '\r\n')
  const path = join(dir, 'AGENTS.md')
  await writeFile(path, source)
  const preview = run('AGENTS.md')
  assert.equal(preview.status, 0, preview.stderr)
  assert.deepEqual(JSON.parse(preview.stdout), { name: '晓树', description })
  assert.deepEqual(await readdir(dir), ['AGENTS.md'])
  assert.match(run('config.toml').stderr, /人设\.md/)

  const save = () => run('AGENTS.md', '--out', '晓树.json')
  const result = save()
  assert.equal(result.status, 0, result.stderr)
  assert.match(save().stderr, /文件已存在/)
  assert.equal(await readFile(path, 'utf8'), source)
  const json = await readFile(join(dir, '晓树.json'), 'utf8')
  assert.equal(json, preview.stdout)
  const card = await readCard(new File([json], '晓树.json'))

  using db = new DatabaseSync(':memory:')
  const inputs = []
  const users = {
    a: { webToken: 'synthetic-owner-one', models: { demo: {} }, defaultModel: 'demo' },
    b: { webToken: 'synthetic-owner-two' },
  }
  const open = () => compose(db, { life: false, users }, {
    generate(_, input) { inputs.push(input); return '会议决定如下。' }, execute: assert.fail, fetchImpl: assert.fail,
  })
  let app = await open()
  const before = app.state('a')
  const role = await app.handle('a', 'roles', card)
  await assert.rejects(app.handle('a', 'roles', { ...card, description: '不应覆盖' }), /同名/)
  await app.stop()
  app = await open()
  try {
    const state = app.state('a')
    assert.equal(state.roles.find(r => r.id === role.id).description, description)
    assert.equal(state.roles.length, before.roles.length + 1)
    assert.ok(!app.state('b').roles.some(r => r.name === '晓树'))
    assert.deepEqual(state.devices, before.devices)
    assert.deepEqual(state.jobs, [])
    assert.equal(inputs.length, 0)
    await app.handle('a', 'chat', { role: role.id, text: '讨论内容应该怎么记？' })
    assert.equal(inputs.length, 1)
    assert.ok(inputs[0].persona.includes(description))
  } finally { await app.stop() }
})

test('require a known boundary, a name and a complete description that fits Next', () => {
  const note = '记录结论。\n<!-- conest:reply-language -->\n旧版附录'
  assert.throws(() => personaCard(note), /--name/)
  assert.deepEqual(personaCard(note, '会议助手'), { name: '会议助手', description: '记录结论。' })
  assert.equal(personaCard('# Character: Maple\n' + note).name, 'Maple')
  assert.throws(() => personaCard('# 角色：晓树\n整份项目说明'), /人设分界/)
  assert.throws(() => personaCard('# 角色：晓树\n<!-- conest:unknown -->\n' + note), /人设分界/)
  assert.throws(() => personaCard('# 角色：晓树\n<!-- conest:diary -->\n附录'), /角色设定/)
  assert.throws(() => personaCard('长'.repeat(8192) + note, '晓树'), /8192/)
})
