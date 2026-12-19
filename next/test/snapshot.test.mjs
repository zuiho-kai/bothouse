import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { createHome } from '../home.mjs'
import { start } from '../start.mjs'
import { createStatePoll } from '../web/state.mjs'

test('the desktop assistant never pulls the work queue, gallery, model configuration or knowledge library', async t => {
  const house = await start({ port:0, config:{life:false} })
  t.after(()=>house.close())
  const fetchState = (url,opts)=>fetch(house.url+url,opts)
  const pet = createStatePoll(fetchState,'pet')
  const send = (path,body)=>fetch(house.url+'/api/'+path, {
    method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({role:'claude',...body}),
  })
  await send('save-document',{name:'项目.md',text:'不在小窗返回的正文'})
  await send('remember',{key:'编号',value:'不在小窗返回的约定'})
  const initial = await pet('claude')
  assert.deepEqual(Object.keys(initial.data).sort(),['alerts','defaultModel','messages','owner','roles'])
  assert.deepEqual(Object.keys(initial.data.roles[0]).sort(), ['avatar','id','name'])
  const task = await (await send('jobs',{kind:'reminder',text:'开窗',readyAt:Date.now()+600_000})).json()
  assert.equal((await pet('claude')).status,304)
  const full = await (await fetchState('/api/state?role=claude')).json()
  assert.equal(full.jobs[0].id,task.id)
  await send('chat',{text:'你好'})
  assert.match((await pet('claude')).data.messages.at(-1).text,/Claude/)
})

test('polls revalidate only the current owner and react to work and memory without chat traffic', async t => {
  const a = 'synthetic-key-for-alice', b = 'synthetic-key-for-bob', pc = 'synthetic-key-for-worker'
  const house = await start({ port: 0, config: {
    users: { alice: { webToken: a, devices: { pc: { token: pc } } }, bob: { webToken: b } },
  } })
  t.after(() => house.close())
  async function poll(key, tag, expected) {
    const headers = { Authorization: 'Bearer ' + key }
    if (tag) headers['If-None-Match'] = tag
    const res = await fetch(house.url + '/api/state', { headers })
    assert.equal(res.status, expected)
    if (expected === 401) return
    assert.ok(res.headers.get('etag'))
    if (expected === 304) {
      assert.equal(await res.text(), '')
      assert.equal(res.headers.get('etag'), tag)
    } else {
      assert.equal((await res.json()).owner, key === a ? 'alice' : 'bob')
      assert.notEqual(res.headers.get('etag'), tag)
    }
    return res.headers.get('etag')
  }
  async function post(key, route, body) {
    const res = await fetch(house.url + route, { method: 'POST',
      headers: { Authorization: 'Bearer ' + key, 'Content-Type': 'application/json' },
      body: JSON.stringify({ role: 'gpt', ...body }),
    })
    assert.ok(res.ok)
    return res.json()
  }
  let tag = await poll(a, null, 200)
  await poll(a, tag, 304)
  await poll('absent', tag, 401)
  const other = await poll(b, tag, 200)
  for (const [op, args] of [
    ['roles', { name: '来客', description: '喜欢花' }],
    ['remember', { key: '颜色', value: '蓝' }],
    ['forget', { key: '颜色' }],
    ['tea', {}],
    ['chat', { text: '早上好' }],
    ['jobs', { device: 'pc', kind: 'inventory' }],
  ]) {
    await post(a, '/api/' + op, args)
    tag = await poll(a, tag, 200)
  }
  const { job } = await post(pc, '/worker/claim', {})
  tag = await poll(a, tag, 200)
  await post(pc, '/worker/heartbeat', { id: job.id, revision: 1 })
  await poll(a, tag, 304)
  await post(pc, '/worker/finish', { id: job.id, revision: 1, result: '文件清单' })
  await poll(a, tag, 200)
  await poll(b, other, 304)
})

test('a focused snapshot keeps one history and its facts plus the latest 50 house alerts', async () => {
  using db = new DatabaseSync(':memory:')
  const home = createHome(db)
  home.init('me')
  const replies = []
  for (let i = 0; i < 52; i++) {
    replies.push({ id: home.say('me', 'claude', 'assistant', '今日记录' + i), role: 'claude' })
    home.say('me', 'gpt', 'user', 'GPT的问题')
    replies.push({ id: home.say('me', 'gpt', 'assistant', 'GPT的回答'), role: 'gpt' })
  }
  const notice = home.say('me', 'gpt', 'notice', '🌱'.repeat(101))
  home.say('other', 'gpt', 'notice', '别人的提醒')
  const app = await compose(db)
  for (const role of ['claude', 'gpt'])
    await app.handle('me', 'remember', { role, key: '颜色', value: role === 'claude' ? '绿' : '蓝' })

  const full = structuredClone(app.state('me'))
  const focused = structuredClone(app.state('me', 'claude'))
  assert.equal(full.messages.length, 100)
  assert.equal(focused.messages.length, 50)
  assert.deepEqual(focused.messages, full.messages.filter(m => m.role === 'claude'))
  assert.equal(focused.messages[0].text, '今日记录2')
  assert.deepEqual(focused.facts, { claude: full.facts.claude })
  assert.equal(full.facts.gpt[0].value, '蓝')
  assert.deepEqual(focused.roles, full.roles)
  assert.equal(focused.alerts.length, 50)
  assert.deepEqual(focused.alerts.at(-1), { id: notice, role: 'gpt', from: 'notice', text: '🌱'.repeat(100) })
  assert.deepEqual(focused.alerts.slice(0, -1), replies.slice(-49).map(item => ({ ...item, from: 'assistant', text: '' })))
  assert.doesNotMatch(JSON.stringify(focused), /GPT的回答|GPT的问题|别人的提醒/)
})

test('roles have distinct validators and uploaded avatars stay private across account changes', async t => {
  const alice = { Authorization: 'Bearer synthetic-key-for-alice' }
  const bob = { Authorization: 'Bearer synthetic-key-for-bob' }
  const house = await start({ port: 0, config: { life: false, users: {
    alice: { webToken: 'synthetic-key-for-alice' }, bob: { webToken: 'synthetic-key-for-bob' },
  } } })
  t.after(() => house.close())
  const avatar = 'data:image/png;base64,' + Buffer.from('synthetic avatar').toString('base64')
  const created = await fetch(house.url + '/api/roles', { method: 'POST',
    headers: { ...alice, 'Content-Type': 'application/json' },
    body: JSON.stringify({ name: '新住户', description: '泡茶', avatar }),
  })
  const { id } = await created.json()
  const get = (path, headers) => fetch(house.url + path, { headers })
  const first = await get('/api/state?role=claude', alice)
  const cached = { ...alice, 'If-None-Match': first.headers.get('etag') }
  assert.equal((await get('/api/state?role=claude', cached)).status, 304)
  assert.equal((await get('/api/state?role=gpt', cached)).status, 200)
  assert.equal((await get('/api/state?role=claude', { ...cached, ...bob })).status, 200)
  assert.equal((await get('/api/state?role=' + id, bob)).status, 404)
  const full = await get('/api/state', cached)
  assert.equal(full.status, 200)
  assert.equal((await full.json()).roles.at(-1).avatar, avatar)
  const url = (await first.json()).roles.at(-1).avatar
  assert.equal(url, '/api/avatar/' + id)
  assert.equal((await get(url)).status, 401)
  assert.equal((await get(url, bob)).status, 404)
  const image = await get(url, alice)
  assert.equal(image.headers.get('content-type'), 'image/png')
  assert.match(image.headers.get('cache-control'), /private.*max-age=[1-9]/)
  assert.match(image.headers.get('vary'), /Cookie/i)
  assert.match(image.headers.get('vary'), /Authorization/i)
  assert.equal(await image.text(), 'synthetic avatar')
})

test('polling a different role clears the validator even when an older request arrives late', async () => {
  const late = Promise.withResolvers()
  const sent = []
  const poll = createStatePoll(async (url, { headers }) => {
    sent.push([url, headers['If-None-Match']])
    if (sent.length === 2) await late.promise
    return Response.json({}, { headers: { ETag: '"' + url + '"' } })
  })
  await poll('claude')
  const pending = poll('gpt')
  await poll('claude')
  late.resolve()
  await pending
  await poll('claude')
  await poll()
  assert.deepEqual(sent, [
    ['/api/state?role=claude', undefined], ['/api/state?role=gpt', undefined],
    ['/api/state?role=claude', undefined], ['/api/state?role=claude', '"/api/state?role=claude"'],
    ['/api/state', undefined],
  ])
})
