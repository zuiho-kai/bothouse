import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'

test('a short confirmed answer needs no model, while writing from it uses just that version', async t => {
  const db = new DatabaseSync(':memory:')
  const calls = []
  const app = await compose(db, { life:false, users:{ me:{ defaultModel:'writer', models:{ writer:{} } } } }, {
    generate(_, request) { calls.push(request); return '1' },
    fetchImpl:assert.fail,
  })
  t.after(async () => { await app.stop(); db.close() })
  const role = 'claude', topic = '夏夜音乐节'
  const ask = async text => {
    await app.handle('me','chat',{role,text})
    return app.state('me',role).messages.at(-1)
  }
  const forum = body => app.handle('me','forum',body)
  const {id} = await forum({op:'post',topic,title:'入场地点',text:'等主办方确认'})
  await forum({op:'confirm',id,text:'集合地点是老码头。'})
  await forum({op:'correct',id,text:'集合地点是码头书店。'})
  for (const text of ['夏夜音乐节的集合地点还是老码头吗？','在哪？','那还是老码头吗？','只查本地，夏夜音乐节在哪集合？']) {
    const reply = await ask(text)
    assert.equal(reply.text.split('\n')[0], '集合地点是码头书店。 [1]',text)
    assert.equal(reply.trace.mode,'local')
    assert.deepEqual(reply.trace.pieces.map(p=>[p.source,p.postId,p.revision,p.sent]),[['forum',id,2,false]])
    assert.equal(reply.engine,undefined)
    assert.equal(calls.length,0)
  }
  for (const text of ['帮我写一句带上刚才集合地点的提醒','夏夜音乐节的集合地点是什么？请用一句话回答。']) {
    const reply = await ask(text)
    assert.equal(reply.trace.mode,'model')
    assert.equal(calls.at(-1).text,text)
    assert.deepEqual(calls.at(-1).sources.map(p=>p.text),['集合地点是码头书店。'])
    assert.doesNotMatch(JSON.stringify(calls.at(-1)), /老码头/)
  }
  await forum({op:'expire',id})
  assert.match((await ask('夏夜音乐节在哪集合？')).text,/过期/)
  assert.equal(calls.length,2)
})
