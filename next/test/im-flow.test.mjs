import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { setImmediate } from 'node:timers/promises'
import { compose } from '../app.mjs'
import { start } from '../start.mjs'

const inboundToken = 'synthetic-im-flow-gateway'
const users = {
  alice: { webToken: 'synthetic-im-flow-alice' },
  bob: { webToken: 'synthetic-im-flow-bob' },
}

async function setup(t, secondReply) {
  const sent = []
  const onebot = {
    url: 'http://127.0.0.1:3000',
    inboundToken,
    bindings: {
      101: { owner: 'alice', role: 'yu' },
      102: { owner: 'alice', role: 'yu' },
      103: { owner: 'bob', role: 'yu' },
    },
  }
  const house = await start({
    port: 0, config: { users, im: { onebot } },
    async fetchImpl(url, options) {
      assert.equal(url, onebot.url + '/send_private_msg')
      sent.push(JSON.parse(options.body))
      if (sent.length === 2 && secondReply) return secondReply()
      return Response.json({ status: 'ok', retcode: 0 })
    },
  })
  let stopping
  const close = () => stopping ??= house.close()
  t.after(close)

  async function request(path, body, headers = {}, status = 200) {
    const response = await fetch(house.url + path, {
      method: body ? 'POST' : 'GET',
      headers: { 'Content-Type': 'application/json', ...headers },
      body: JSON.stringify(body),
    })
    const data = await response.json()
    assert.equal(response.status, status, path + ' ' + JSON.stringify(data))
    return data
  }

  async function phone(owner) {
    const login = await fetch(house.url + '/api/login', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ token: users[owner].webToken }),
    })
    assert.equal(login.status, 200)
    assert.deepEqual(await login.json(), { ok: true })
    const cookie = login.headers.get('set-cookie').split(';')[0]
    return (path, body, status) => request(path, body, { cookie }, status)
  }

  const qq = (message_id, message, fields = {}) => request('/im/onebot', {
    post_type: 'message', message_type: 'private', self_id: 888, user_id: 101, message_id, message, ...fields,
  }, { Authorization: 'Bearer ' + inboundToken })
  return { request, sent, qq, close, alice: await phone('alice'), bob: await phone('bob') }
}

test('OneBot requires the gateway and ignores groups and unbound senders', async t => {
  const { request, sent, qq, alice, bob } = await setup(t)
  await request('/im/onebot', {}, {}, 401)
  await request('/api/state', undefined, {}, 401)
  assert.deepEqual(await qq(1, '/盘点', { message_type: 'group', group_id: 999 }), { accepted: false })
  assert.deepEqual(await qq(2, '以后晚上喝绿茶', { user_id: 404 }), { accepted: false })
  for (const phone of [alice, bob]) {
    const { jobs, messages, facts } = await phone('/api/state')
    assert.deepEqual(jobs, [])
    assert.deepEqual(messages, [])
    assert.deepEqual(facts.yu, [])
  }
  assert.deepEqual(sent, [])
  assert.deepEqual(await request('/stage'), { cue: null })
})

test('a QQ agreement reaches the same pet once and stays private', async t => {
  const { request, sent, qq, alice, bob } = await setup(t)
  const preference = '以后晚上喝绿茶，柠檬水留到早上'
  assert.deepEqual(await qq(-7, preference), { accepted: true })
  await qq('-7', preference)
  const question = { role: 'yu', source: 'pet', text: '今晚喝什么？' }
  const { reply } = await alice('/api/chat', question)
  assert.match(reply, /绿茶/)
  assert.doesNotMatch(reply, /柠檬水/)
  const { facts, messages } = await alice('/api/state')
  assert.deepEqual(messages.map(m => [m.channel, m.from]), [
    ['onebot', 'user'], ['onebot', 'assistant'], ['pet', 'user'], ['pet', 'assistant'],
  ])
  assert.deepEqual(sent, [{ user_id: 101, message: messages[1].text, auto_escape: true }])
  assert.match(sent[0].message, /绿茶/)
  const tea = facts.yu.find(f => f.key === '晚上饮品')
  assert.equal(tea.value, '绿茶')
  assert.deepEqual(tea.source, { channel: 'onebot', message: messages[0].id })
  assert.deepEqual(messages[3].evidence, [{ key: tea.key, version: tea.version }])
  assert.deepEqual(facts.xia, [])
  assert.doesNotMatch((await alice('/api/chat', { ...question, role: 'xia' })).reply, /绿茶|柠檬水/)
  assert.doesNotMatch((await bob('/api/chat', question)).reply, /绿茶|柠檬水/)
  const { channels, ...privateState } = await bob('/api/state')
  assert.deepEqual(channels, ['onebot'], 'Bob can see his own binding')
  assert.doesNotMatch(JSON.stringify(privateState), /绿茶|柠檬水|onebot/)
  assert.deepEqual(await request('/stage'), { cue: null })
})

test('concurrent QQ retries create one inventory and deliver its receipt only to the originating chat', async t => {
  const { request, sent, qq, alice, bob } = await setup(t)
  await alice('/api/stage', { role: 'xia', text: '欢迎来到小屋' })
  const stage = '/stage?stage=' + (await alice('/api/state')).stageId
  const { cue } = await request(stage)
  assert.equal(cue.text, '欢迎来到小屋')
  const submit = () => qq(73, '/盘点', { user_id: 102 })
  await Promise.all([submit(), submit()])
  await t.waitFor(() => assert.equal(sent.length, 2), { timeout: 5000 })
  await submit()
  const state = await alice('/api/state')
  assert.doesNotMatch(JSON.stringify(state), /synthetic-im-flow|chatId/)
  const { jobs, messages } = state
  assert.equal(jobs.length, 1)
  const [job] = jobs
  assert.equal(job.kind, 'inventory')
  assert.equal(job.status, 'done')
  assert.equal(job.role, 'yu')
  assert.match(job.result, /茶单\.md/)
  assert.deepEqual(sent.map(m => m.user_id), [102, 102])
  assert.ok(sent[0].message.includes(job.id.slice(0, 8)))
  assert.ok(sent[1].message.includes(job.result))
  assert.deepEqual(messages.map(m => [m.from, m.text]), [
    ['user', '/盘点'], ['assistant', sent[0].message], ['notice', sent[1].message],
  ])
  const other = await bob('/api/state')
  assert.deepEqual(other.jobs, [])
  assert.deepEqual(other.messages, [])
  assert.deepEqual(await request(stage), { cue })
  assert.deepEqual(await request('/stage'), { cue: null })
})

test('a rejected QQ delivery leaves the finished result and warning in the original account', async t => {
  const { sent, qq, alice, bob } = await setup(t, () => Response.json({ status: 'failed', retcode: 100 }))
  await qq(74, '/盘点')
  await t.waitFor(async () => {
    const { jobs, messages } = await alice('/api/state')
    assert.equal(jobs[0].status, 'done')
    assert.ok(messages.some(m => m.from === 'notice' && m.text.includes(jobs[0].result)))
    const warning = messages.find(m => m.from === 'notice' && m.text.includes('私聊投递未确认'))
    assert.match(warning.text,/任务回执/)
    assert.deepEqual(warning.task, { id:jobs[0].id, revision:1 })
  }, { timeout: 5000 })
  assert.deepEqual(sent.map(m => m.user_id), [101, 101])
  assert.deepEqual((await bob('/api/state')).messages, [])
})

// Accept the original private request, then reject outbound notifications.
async function rejectedNotifications(db, now) {
  const onebot = { url:'http://127.0.0.1:3000', inboundToken, bindings:{101:{owner:'alice',role:'claude'}} }
  const alice = { ...users.alice, legacyIntake:true, devices:{desk:{token:'fixture-im-worker',models:['Ana','Bo']}} }
  const sent = []
  const app = await compose(db,{life:false,users:{...users,alice},im:{onebot}},{
    now, async fetchImpl(url,{body}) {
      assert.equal(url,onebot.url+'/send_private_msg')
      sent.push(JSON.parse(body).user_id)
      return Response.json(sent.length===1 ? {status:'ok',retcode:0} : {status:'failed',retcode:100})
    },
  })
  app.start()
  return {
    app,sent,
    submit:message=>app.onebot({post_type:'message',message_type:'private',user_id:101,self_id:888,message_id:7,message}),
    worker:(op,body={})=>app.accept({owner:'alice',device:'desk'},op,body),
  }
}

test('a rejected progress update links the running revision and never claims a result exists', async t => {
  using db = new DatabaseSync(':memory:')
  t.mock.timers.enable({apis:['setInterval']})
  let time = 100_000
  const {app,submit,worker,sent} = await rejectedNotifications(db,()=>time)
  try {
    await submit('/后台 desk/Ana 核对时刻表')
    const {job} = worker('claim')
    await app.handle('alice','chat',{role:'gpt',text:'你好'})
    for (let i=0; i<3; i++) {
      time += 20_000
      worker('heartbeat',job)
      t.mock.timers.tick(1000)
    }
    await setImmediate()
    const {jobs,messages} = app.state('alice','claude')
    assert.equal(jobs[0].status,'running')
    const [progress,warning] = messages.filter(m=>m.from==='notice')
    assert.match(progress.text,/仍在等待回复/)
    assert.match(warning.text,/私聊投递未确认.*进度通知/)
    assert.doesNotMatch(warning.text,/结果|已完成|交付/)
    assert.deepEqual(warning.task,{id:job.id,revision:1})
    assert.deepEqual(sent,[101,101])
    assert.ok(!app.state('alice','gpt').messages.some(m=>m.from==='notice'))
    assert.deepEqual(app.state('bob').alerts,[])
  } finally { await app.stop() }
})

test('a rejected review notification opens its group without counting the warning as a second result', async () => {
  using db = new DatabaseSync(':memory:')
  const {app,submit,worker,sent} = await rejectedNotifications(db)
  try {
    await submit('开个出行群，让 Ana 写初稿，让 Bo 复核')
    for (const result of ['初稿','复核意见']) {
      const {job} = worker('claim')
      assert.ok(worker('finish',{...job,result}).accepted)
    }
    await setImmediate()
    const {messages,hive} = app.state('alice')
    const [receipt,warning] = messages.filter(m=>m.from==='notice')
    assert.equal(receipt.delivered,true)
    assert.match(warning.text,/私聊投递未确认.*协作通知/)
    assert.equal(warning.group,hive.groups[0].id)
    assert.equal(warning.delivered,undefined)
    assert.deepEqual(sent,[101,101])
    assert.deepEqual(app.state('bob').messages,[])
  } finally { await app.stop() }
})

for (const role of ['yu', 'xia']) {
  test('a legacy QQ reminder resumes with the same account now bound to ' + role, async () => {
    using db = new DatabaseSync(':memory:')
    const sent = []
    async function session(now, boundRole, message) {
      const onebot = {
        url: 'http://127.0.0.1:3000', inboundToken,
        bindings: { 101: { owner: 'alice', role: boundRole } },
      }
      const app = await compose(db, { users, life: false, im: { onebot } }, {
        now: () => now,
        async fetchImpl(url, { body }) {
          sent.push(JSON.parse(body))
          return Response.json({ status: 'ok', retcode: 0 })
        },
      })
      app.start()
      try {
        if (message) await app.onebot({ post_type: 'message', message_type: 'private',
          self_id: 888, user_id: 101, message_id: 51, message })
      } finally { await app.stop() }
      return app.state('alice')
    }
    await session(100_000, 'yu', '/提醒 1分钟 取快递')
    assert.equal(sent.length, 1)
    db.exec("UPDATE work_jobs SET source=json_remove(source,'$.role')")
    const state = await session(160_001, role)
    const notices = state.messages.filter(m => m.from === 'notice')
    assert.equal(notices[0].role, 'yu')
    assert.match(notices[0].text, /取快递/)
    if (role === 'yu') {
      assert.deepEqual(sent.slice(1), [{ user_id: 101, message: notices[0].text, auto_escape: true }])
    } else {
      assert.equal(sent.length, 1)
      assert.match(notices[1].text, /私聊投递未确认/)
    }
  })
}

test('shutdown keeps the house open until an in-flight QQ receipt settles', async t => {
  const gateway = Promise.withResolvers()
  const { sent, qq, close } = await setup(t, () => gateway.promise)
  await qq(75, '/盘点')
  await t.waitFor(() => assert.equal(sent.length, 2), { timeout: 5000 })
  const first = await Promise.race([close().then(() => 'closed'), setImmediate('pending')])
  gateway.reject(new Error('simulated disconnect'))
  await close()
  assert.equal(first, 'pending')
})
