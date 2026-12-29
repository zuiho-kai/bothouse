import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createInterface } from 'node:readline'
import { backup, DatabaseSync } from 'node:sqlite'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { access } from '../access.mjs'
import { createHttp } from '../http.mjs'
import { createStreams, syncGroups } from '../hive/stream.mjs'

const channel = ['alice','message','news']
const room = ['alice','group','garden']
const make = db => createStreams(db,{now:()=>123})
const update = (id,key) => ({id,type:'update',key,text:id})

test('one writer, independent owners and keyed compaction across reconnects', () => {
  using src = new DatabaseSync(':memory:')
  using dest = new DatabaseSync(':memory:')
  const a = make(src), b = make(dest)
  a.append(...channel,update('first','tea'))
  a.append('bob','message','news',update('private','tea'))
  const first = a.frames(...channel)
  const {acks:[ack]} = b.receive('alice',first.frames)
  assert.deepEqual([...first.frames.map(f=>f.type),ack.type],['node','open','data','close','ack'])
  assert.throws(()=>b.append(...channel,update('other','tea')),/原写入者/)
  a.append(...channel,update('new','tea'))
  a.append(...channel,update('next','milk'))
  a.append(...channel,{id:'message',type:'message',text:'keep'})
  assert.equal(a.compact(...channel),1)
  const rest = make(src).frames(...channel,ack)
  assert.deepEqual(rest.frames.filter(f=>f.type==='data').map(f=>f.seq),[2,3,4])
  b.receive('alice',rest.frames)
  assert.deepEqual(b.read(...channel),a.read(...channel))
  assert.deepEqual(b.read(...channel).map(e=>e.id),['new','next','message'])
  const rev = b.cursor('alice')
  b.receive('alice',rest.frames)
  assert.equal(b.cursor('alice'),rev)
  assert.deepEqual(a.read('bob','message','news').map(e=>e.id),['private'])
  assert.deepEqual(b.list('bob','message'),[])
  assert.equal(b.cursor('bob'),0)
  assert.throws(()=>b.sync('alice',{op:'receive',kind:'group',id:'garden',frames:first.frames}))
  assert.deepEqual(b.list('alice','group'),[])
})

test('a real restored backup rejects a future cursor and a fork at the same sequence', async () => {
  const path = join(await mkdtemp(join(tmpdir(),'hive-backup-')),'before.sqlite')
  using original = new DatabaseSync(':memory:')
  const a = make(original)
  a.append(...channel,update('one','a'))
  const valid = a.frames(...channel).cursor
  await backup(original,path)
  a.append(...channel,update('two','b'))
  const later = a.frames(...channel,valid).cursor
  using restored = new DatabaseSync(path)
  const old = make(restored)
  assert.deepEqual(old.frames(...channel,valid).cursor,valid)
  assert.throws(()=>old.frames(...channel,later),/纪元/)
  old.append(...channel,update('replacement','b'))
  assert.throws(()=>old.frames(...channel,later),/纪元/)
  assert.throws(()=>old.frames(...channel,{...valid,epoch:'unrelated'}),/纪元/)
})

test('offline deliveries survive reverse causal replay, duplicate packets and a late ancestor', () => {
  using left = new DatabaseSync(':memory:')
  using right = new DatabaseSync(':memory:')
  using copy = new DatabaseSync(':memory:')
  const a = make(left), b = make(right), fresh = make(copy)
  const create = {id:'created',type:'create',node:'alpha'}
  const root = a.append(...room,create)
  assert.deepEqual(a.append(...room,create),root)
  const base = a.frames(...room)
  b.receive('alice',base.frames)
  const result = {type:'deliver',taskId:'map',key:'same-task'}
  a.append(...room,{...result,id:'west',node:'west',result:'bus'})
  b.append(...room,{...result,id:'east',node:'east',result:'bike'})
  a.receive('alice',b.frames(...room).frames.toReversed())
  b.receive('alice',a.frames(...room,base.cursor).frames)
  assert.deepEqual(a.read(...room),b.read(...room))
  assert.deepEqual(a.read(...room).map(e=>[e.clock,e.node]),[[1,'alpha'],[2,'east'],[2,'west']])
  assert.deepEqual(a.read(...room).slice(1).map(e=>e.result),['bike','bus'])
  const decision = a.append(...room,{id:'conclusion',type:'decide',node:'east'})
  assert.deepEqual(decision.parents,['east','west'])
  assert.equal(decision.clock,3)
  for (const event of a.read(...room).reverse()) {
    fresh.merge('alice','garden',[event])
    if (event.id !== root.id) assert.deepEqual(fresh.read(...room),[])
  }
  assert.deepEqual(fresh.read(...room),a.read(...room))
  const cursor = fresh.cursor('alice')
  fresh.merge('alice','garden',a.read(...room))
  assert.equal(fresh.cursor('alice'),cursor)
  assert.throws(()=>fresh.compact(...room),/群事件/)
  assert.deepEqual(fresh.read('bob','group','garden'),[])
})

test('a local append does not decode the whole group again and notices an intervening writer', t => {
  using db = new DatabaseSync(':memory:')
  const a = make(db), b = make(db)
  for (let i=0; i<60; i++) a.append(...room,{id:'step'+i,type:'message'})
  const parse = t.mock.method(JSON,'parse')
  const latest = a.append(...room,{id:'latest',type:'message'})
  assert.ok(parse.mock.callCount() <= 1, 'previous message bodies were decoded again')
  assert.deepEqual(latest.parents,['step59'])
  b.append(...room,{id:'between',type:'message'})
  const after = a.append(...room,{id:'after',type:'message'})
  assert.deepEqual(after.parents,['between'])
  assert.equal(after.clock,63)
})

test('a truncated page rolls back both partial inserts and the receiver cursor', () => {
  using src = new DatabaseSync(':memory:')
  using dest = new DatabaseSync(':memory:')
  const a = make(src), b = make(dest)
  a.append(...room,{id:'one',type:'message'})
  a.append(...room,{id:'two',type:'message'})
  const packet = a.frames(...room).frames
  const broken = structuredClone(packet)
  broken.at(-1).tip = 'wrong'
  assert.throws(()=>b.receive('alice',broken))
  assert.deepEqual(b.list('alice','group'),[])
  assert.equal(b.cursor('alice'),0)
  b.receive('alice',packet)
  assert.deepEqual(b.read(...room),a.read(...room))
})

test('authenticated HTTP peers resume after multiple pages without exchanging private streams', async t => {
  const local = new DatabaseSync(':memory:'), remote = new DatabaseSync(':memory:')
  const a = make(local), b = make(remote)
  const token = 'simulated-user-alice'
  const auth = access({users:{alice:{webToken:token},bob:{webToken:'simulated-user-bob'}}})
  const server = createHttp({auth,handle(owner,action,body) {
    assert.equal(action,'sync')
    return b.sync(owner,body)
  }})
  server.listen(0,'127.0.0.1')
  await once(server,'listening')
  t.after(async()=>{
    await new Promise(resolve=>server.close(resolve))
    local.close()
    remote.close()
  })
  const url = 'http://127.0.0.1:'+server.address().port
  a.append(...channel,update('local-private','a'))
  b.append('bob','group','garden',update('bob-private','b'))
  for (let i=1; i<=3; i++) a.append(...room,{id:'msg'+i,type:'message',text:'词'.repeat(55000)})
  b.append(...room,{id:'remote',type:'message',text:'separate'})
  await syncGroups(a,'alice',{url,token})
  assert.deepEqual(a.read(...room),b.read(...room))
  assert.equal(b.read(...room).length,4)
  assert.deepEqual(b.list('alice','message'),[])
  assert.equal(b.read('bob','group','garden').length,1)
  assert.deepEqual(await syncGroups(a,'alice',{url,token}),{sent:1,received:0})
  assert.deepEqual(await syncGroups(a,'alice',{url,token}),{sent:0,received:0})
  await assert.rejects(syncGroups(a,'alice',{url,token:'unbound-synthetic'}),/401/)
})

test('an independent Python peer receives, writes and resumes the same JSON frames in both directions', async t => {
  using db = new DatabaseSync(':memory:')
  const js = make(db)
  const path = fileURLToPath(new URL('../hive/stream.py',import.meta.url))
  const program = `
import json, runpy, sys
Stream = runpy.run_path(sys.argv[1])['Stream']
room = Stream('group','garden',node='python')
news = Stream('message','news',node='python')
news.append(dict(id='before',type='update',key='tea'))
for line in sys.stdin:
    payload = json.loads(line)
    ack = room.receive(payload['frames'])
    if 'ack' not in payload:
        room.append(dict(id='py-a', type='deliver',taskId='visit',result='山茶🍵'))
        news.append(dict(id='after',type='update',key='tea'))
        news.compact()
    else:
        room.append(dict(id='py-b', type='message',text='收到'))
    print(json.dumps(dict(ack=ack, data=room.frames(payload.get('ack')), events=room.read(), news=news.frames())),flush=True)
`
  const win = process.platform === 'win32'
  const child = spawn(win?'py':'python3',[...(win?['-3']:[]),'-I','-B','-X','utf8','-c',program,path],
    {windowsHide:true,stdio:['pipe','pipe','inherit']})
  const done = once(child,'close')
  t.after(()=>child.kill())
  const lines = createInterface({input:child.stdout})[Symbol.asyncIterator]()
  async function ask(packet) {
    child.stdin.write(JSON.stringify(packet)+'\n')
    const {value} = await lines.next()
    return JSON.parse(value)
  }
  js.append(...room,{id:'js-a',type:'task',text:'喝茶吗？'})
  const first = js.frames(...room)
  const firstReply = await ask(first)
  assert.equal(firstReply.ack.type,'ack')
  const {acks:[ack]} = js.receive('alice',firstReply.data)
  js.receive('alice',firstReply.news)
  assert.deepEqual(js.read(...channel).map(e=>e.id),['after'])
  assert.deepEqual(js.read(...room),firstReply.events)
  js.append(...room,{id:'js-b',type:'message',text:'谢谢'})
  const last = await ask({...js.frames(...room,firstReply.ack),ack})
  child.stdin.end()
  assert.equal((await done)[0],0)
  assert.equal(last.data[1].after,2)
  js.receive('alice',last.data)
  assert.deepEqual(js.read(...room),last.events)
  assert.deepEqual(last.events.map(e=>e.clock),[1,2,3,4])
  assert.equal(last.events[1].result,'山茶🍵')
})
