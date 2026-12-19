import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import { compose } from '../app.mjs'
import { mkdtemp, mkdir, writeFile, readFile } from 'node:fs/promises'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import test from 'node:test'
import { legacyHandoff } from '../migrate/discord-handoff.mjs'
import { createIM } from '../adapters/im.mjs'

test('handoff records only confirmed input IDs, drains writes, and skips them in a new receiver', async t => {
  const data = await mkdtemp(join(tmpdir(), 'Next 旧桥 '))
  const dir = join(data, 'turn-journal')
  await mkdir(dir)
  const ledger = join(dir, 'test.json.answered')
  await writeFile(ledger, '69\n', { mode: 0o600 })
  const inputs = [], replies = [], events = []
  async function run(ids, lastAccepted) {
    const end = Promise.withResolvers()
    const handoff = await legacyHandoff({data,project:'test',channelId:'100',
      async *messageIds() { yield* ids; end.resolve() },
    })
    const im = createIM({discord:{token:'fixture',bindings:{200:{owner:'alice',role:'claude'}},handoff}}, {
      log: v=>events.push(v), openSocket:assert.fail,
      receive: ({text}) => { inputs.push(text); return text },
      async fetchImpl(url, options) {
        if (url.endsWith('/100')) return Response.json({id:'100',type:1,recipients:[{id:'200'}]})
        if (options.method==='POST') {
          const {content} = JSON.parse(options.body)
          if (content==='72') return new Response(null,{status:403})
          replies.push(content)
          return Response.json({id:'90',channel_id:'100'})
        }
        const id = url.split('/').at(-1)
        return Response.json({id,type:0,channel_id:'100',author:{id:id==='73'?'201':'200'},content:id})
      },
    })
    im.start()
    await end.promise
    await t.waitFor(() => assert.ok(inputs.includes(lastAccepted)))
    await im.stop()
    return handoff.close()
  }
  assert.deepEqual(await run(['69','70','71','72','73'], '72'), ['72','73'])
  assert.deepEqual(inputs, ['70','71','72'])
  assert.deepEqual(replies, ['70','71'])
  assert.equal(events.length,1)
  assert.equal(await readFile(ledger,'utf8'),'69\n70\n71\n')
  assert.deepEqual(await run(['70','71','74'], '74'), [])
  assert.deepEqual(replies, ['70','71','74'])
  assert.equal(await readFile(ledger,'utf8'),'69\n70\n71\n74\n')
  await assert.rejects(legacyHandoff({data,project:'missing',channelId:'100',messageIds:assert.fail}), {code:'ENOENT'})
})

for (const backlog of [false, true]) {
  test('stopping a handoff keeps the unstarted job unresolved during ' + (backlog ? 'a prior turn' : 'a lookup'), async () => {
    const data = await mkdtemp(join(tmpdir(), 'Next 停收 '))
    const dir = join(data, 'turn-journal')
    await mkdir(dir)
    const ledger = join(dir, 'test.json.answered')
    await writeFile(ledger, '69\n', {mode:0o600})
    const started = Promise.withResolvers(), release = Promise.withResolvers(), loaded = Promise.withResolvers()
    const handoff = await legacyHandoff({data,project:'test',channelId:'100',
      async *messageIds() {
        if (backlog) yield '70'
        yield '71'
        loaded.resolve()
      },
    })
    using db = new DatabaseSync(':memory:')
    const replies = []
    const app = await compose(db,{life:false,users:{a:{models:{draft:{}},defaultModel:'draft'}},
      im:{discord:{token:'fixture',bindings:{200:{owner:'a',role:'claude'}},handoff}}}, {
      async fetchImpl(url, options) {
        if (url.endsWith('/100')) return Response.json({id:'100',type:1,recipients:[{id:'200'}]})
        if (options.method==='POST') {
          replies.push(JSON.parse(options.body).content)
          return Response.json({id:'90',channel_id:'100'})
        }
        const id = url.split('/').at(-1)
        if (!backlog) { started.resolve(); await release.promise }
        return Response.json({id,type:0,channel_id:'100',author:{id:'200'},
          content:id==='70' ? '解释风车的用途。' : '/后台 draft 统计风车数量'})
      },
      async generate() { started.resolve(); await release.promise; return '风车用来发电。' },
      execute:assert.fail,
    })
    app.start()
    await started.promise
    if (backlog) await loaded.promise
    assert.deepEqual(app.state('a').jobs, [])
    const closing = app.stop()
    release.resolve()
    await closing
    assert.deepEqual(await handoff.close(), ['71'])
    assert.deepEqual(replies, backlog ? ['风车用来发电。\n\n对话回复 · 本轮未派工。'] : [])
    assert.deepEqual(app.state('a').jobs, [])
    assert.equal(await readFile(ledger,'utf8'), backlog ? '69\n70\n' : '69\n')
  })
}
