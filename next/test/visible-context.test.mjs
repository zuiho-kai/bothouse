import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'

async function setup(t) {
  const db = new DatabaseSync(':memory:')
  const actor = { owner: 'me', role: 'claude' }
  const onebot = {
    url: 'http://127.0.0.1:3000', inboundToken: 'fixture-visible-inbox',
    bindings: { 101: actor, 102: actor },
  }
  let serial = 0, sent
  const app = await compose(db, { im: { onebot } }, {
    async fetchImpl(url, options) {
      assert.equal(url, onebot.url + '/send_private_msg')
      sent = JSON.parse(options.body)
      return Response.json({ status: 'ok', retcode: 0 })
    },
  })
  t.after(async () => { await app.stop(); db.close() })
  return {
    web: async text => (await app.handle('me', 'chat', { role: 'claude', text })).reply,
    async qq(message, user_id = 101, self_id) {
      sent = undefined
      await app.onebot({ post_type: 'message', message_type: 'private', user_id, self_id, message_id: ++serial, message })
      assert.equal(sent.user_id, user_id)
      return sent.message
    },
  }
}

test('a short correction in QQ follows its own conversation, while the client sees both', async t => {
  const { qq, web } = await setup(t)
  await qq('以后晚上喝绿茶')
  await web('以后早上喝咖啡')
  assert.match(await qq('改成红茶吧'), /晚上饮品选红茶/)
  assert.match(await web('改成花茶吧'), /晚上饮品选花茶/)
  assert.match(await web('早上喝什么？'), /咖啡/)
  assert.match(await qq('今晚喝什么？'), /花茶/)
})

test('a private correction cannot borrow context from another sender, bot or the client', async t => {
  const { qq, web } = await setup(t)
  await web('以后早上喝咖啡')
  assert.match(await qq('改成红茶吧'), /哪一杯/)
  await qq('以后晚上喝绿茶', 101, 800)
  assert.match(await qq('改成红茶吧', 102, 800), /哪一杯/)
  await qq('晚上喝什么？', 101, 800)
  assert.match(await qq('改成红茶吧', 101, 900), /哪一杯/)
  assert.match(await web('晚上喝什么？'), /绿茶/)
  assert.match(await qq('早上喝什么？'), /咖啡/)
  assert.match(await qq('改成红茶吧', 101, 800), /晚上饮品选红茶/)
})

test('an unrelated visible answer ends the context for an implicit edit', async t => {
  const { qq, web } = await setup(t)
  await qq('以后晚上喝绿茶')
  await qq('你好')
  await web('以后早上喝咖啡')
  assert.match(await qq('改成红茶吧'), /哪一杯/)
  assert.match(await web('晚上喝什么？'), /绿茶/)
  assert.match(await web('早上喝什么？'), /咖啡/)
})
