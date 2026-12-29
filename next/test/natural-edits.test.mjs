import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { buildMessages } from '../adapters/models.mjs'
import { compose } from '../app.mjs'
import { editFromText } from '../knowledge/preferences.mjs'

for (const edit of [
  '帮我把送货点改成海湾码头',
  '把送货点改成海湾码头，谢谢',
  '记住，送货点是海湾码头',
  '请帮我把我的送货点改成海湾码头吧, 谢谢！',
]) {
  test('a local correction replaces the old fact and its chat context: ' + edit, async t => {
    const db = new DatabaseSync(':memory:')
    const calls = []
    const me = { defaultModel: 'test', models: { test: {} } }
    const app = await compose(db, { life: false, users: { me } }, {
      generate(_, input) {
        calls.push(buildMessages(input))
        return input.facts?.[0]?.value ?? '普通回复'
      },
    })
    t.after(async () => { await app.stop(); db.close() })
    const chat = async text => (await app.handle('me', 'chat', { role: 'claude', text })).reply
    const question = '我的送货点在哪？'
    await chat('/记住 送货点=鹭岛渡口')
    assert.equal(await chat(question), '鹭岛渡口')
    assert.equal(await chat(edit), '记住了。送货点是海湾码头。')
    assert.equal(await chat('/查 送货点'), '送货点 · 海湾码头')
    assert.equal(calls.length, 1)
    assert.equal(await chat(question), '海湾码头')
    assert.equal(calls.length, 2)
    assert.match(calls[1][0].content, /海湾码头/)
    assert.doesNotMatch(JSON.stringify(calls[1]), /鹭岛渡口/)
  })
}

test('a comma after 记住 still allows an explicit new fact', () => {
  const intent = editFromText('请记住, 我的送货点是海湾码头。', assert.fail, assert.fail)
  assert.deepEqual(intent, { edits: [{ key: '送货点', value: '海湾码头' }] })
})

test('politeness cannot turn questions, quotes, rewrites or refusals into edits', () => {
  const prior = { key: '送货点', value: '鹭岛渡口' }
  const edit = text => editFromText(text, assert.fail, key => key === prior.key ? prior : undefined)
  for (const text of [
    '把送货点改成海湾码头可以吧', '帮我把送货点改成海湾码头可以吧，谢谢',
    '帮我把送货点改成海湾码头吗，谢谢', '记住，送货点是海湾码头对吧',
    '把送货点改成海湾码头行吧', '帮我把送货点改成海湾码头对不对',
    '“帮我把送货点改成海湾码头”', '帮我把“送货点”改成海湾码头，谢谢',
    '帮我把送货点改成英文，谢谢', '帮我把送货点改成更正式的说法',
    '帮我把送货点改成海湾码头前先问我', '不要帮我把送货点改成海湾码头',
    '记住，送货点不是海湾码头', '记住，送货点是海湾码头，不要保存',
    '帮我把送货点改成海湾码头先别保存', '记住，送货点是海湾码头暂不更新',
    '帮我把送货点备选改成海湾码头',
  ]) assert.equal(edit(text), undefined, text)
})
