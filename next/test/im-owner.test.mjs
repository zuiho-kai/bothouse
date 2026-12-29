import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { setImmediate } from 'node:timers/promises'
import { compose } from '../app.mjs'

// One event per transport, same sender and message numbers across restarts.
// Keep the actual inbox and scheduler. All four network boundaries are local doubles.
async function receive(t, db, owner, { role='claude', bot=800, serial=41, key='fixture' }={}) {
  const user = { owner, role }
  const bindings = { 101:user }
  const im = {
    onebot:{url:'http://127.0.0.1:3000',inboundToken:'fixture-private-inbox',bindings},
    telegram:{token:bot+':'+key,bindings},
    discord:{token:'fixture-discord',bindings},
    feishu:{appId:'cli_'+bot,appSecret:'fixture-feishu',verificationToken:'verify',bindings:{ou_alice:user}},
  }
  const users = { alice:{webToken:'fixture-alice-inbox'}, bob:{webToken:'fixture-bob-inbox'} }
  const text = '/提醒 30分钟 '+(serial===41?'旧的私人约定':'新的安排')
  const channel = String(1000+bot)
  let ws, polled=false
  const sent = []
  t.mock.method(globalThis,'WebSocket',function() {
    return ws={ readyState:1,send(){},close(){} }
  })
  const app = await compose(db,{life:false,users,im},{
    async fetchImpl(url,{signal}) {
      if (url.endsWith('/gateway/bot')) return Response.json({url:'wss://gateway.discord.gg'})
      if (url.endsWith('/channels/'+channel))
        return Response.json({id:channel,type:1,recipients:[{id:'101'}]})
      if (url.endsWith('/getUpdates')) {
        if (polled) return new Promise((_,reject)=>signal.addEventListener('abort',()=>reject(signal.reason)))
        polled=true
        return Response.json({ok:true,result:[{update_id:1,message:{
          chat:{id:101,type:'private'},from:{id:101},message_id:serial,text,
        }}]})
      }
      if (url.endsWith('/token')) return Response.json({code:0,access_token:'fixture',expires_in:7200})
      if (url.endsWith('/messages')) { sent.push('discord'); return Response.json({id:'888',channel_id:channel}) }
      if (url.endsWith('/send_private_msg')) { sent.push('onebot'); return Response.json({status:'ok',retcode:0}) }
      if (url.endsWith('/sendMessage')) { sent.push('telegram'); return Response.json({ok:true}) }
      if (url.includes('feishu.cn/open-apis')) {
        sent.push('feishu')
        return Response.json({code:0,data:{message_id:'om_reply'}})
      }
      assert.fail('unexpected adapter request')
    },
  })
  app.start()
  try {
    await t.waitFor(()=>assert.ok(ws?.onmessage && polled))
    const frame = (t,d) => ws.onmessage({data:JSON.stringify({op:0,t,d})})
    frame('READY',{session_id:'fake',user:{id:String(bot)}})
    frame('MESSAGE_CREATE',{id:String(serial),author:{id:'101'},type:0,channel_id:channel,content:text})
    app.feishu(Buffer.from(JSON.stringify({
      schema:'2.0',header:{event_type:'im.message.receive_v1',app_id:im.feishu.appId,token:'verify'},
      event:{sender:{sender_type:'user',sender_id:{open_id:'ou_alice'}},
        message:{chat_type:'p2p',message_type:'text',message_id:'om_'+serial,content:JSON.stringify({text})}},
    })))
    await app.onebot({post_type:'message',message_type:'private',self_id:bot,user_id:101,message_id:serial,message:text})
    await setImmediate()
  } finally {
    await app.stop()
    t.mock.restoreAll()
  }
  return {sent:sent.sort(),state:app.state(owner)}
}

const all = ['discord','feishu','onebot','telegram']
test('a replay after changing role or owner never copies an old message or creates a second job', async t => {
  using db = new DatabaseSync(':memory:')
  const initial = await receive(t,db,'alice')
  assert.deepEqual(initial.sent,all)
  assert.equal(initial.state.jobs.length,4)
  const role = await receive(t,db,'alice',{role:'gpt',key:'rotated'})
  assert.deepEqual(role.sent,[])
  assert.equal(role.state.jobs.length,4)
  const replay = await receive(t,db,'bob')
  assert.deepEqual(replay.sent,[])
  assert.deepEqual(replay.state.messages,[])
  assert.deepEqual(replay.state.jobs,[])
  const next = await receive(t,db,'bob',{serial:42})
  assert.deepEqual(next.sent,all)
  assert.equal(next.state.jobs.length,4)
  assert.doesNotMatch(JSON.stringify(next.state),/旧的私人约定/)
})

test('two different bots can receive the same numeric message in the same house', async t => {
  using db = new DatabaseSync(':memory:')
  await receive(t,db,'alice')
  const again = await receive(t,db,'alice',{bot:900})
  assert.deepEqual(again.sent,all)
  assert.equal(again.state.jobs.length,8)
  assert.doesNotMatch(JSON.stringify(db.prepare('SELECT ref FROM conversations').all()),/fixture/)
})

test('upgrading retains replay protection for old records without a bot namespace', async t => {
  using db = new DatabaseSync(':memory:')
  await receive(t,db,'alice')
  db.exec("UPDATE conversations SET ref=substr(ref,1,instr(ref,':bot:')-1) WHERE ref LIKE '%:bot:%'")
  const replay = await receive(t,db,'bob')
  assert.deepEqual(replay.sent,[])
  assert.deepEqual(replay.state.messages,[])
  assert.deepEqual(replay.state.jobs,[])
})

test('a OneBot retry without self_id cannot reassign a message previously received with self_id', async () => {
  using db = new DatabaseSync(':memory:')
  const event = {post_type:'message',message_type:'private',user_id:101,message_id:41,message:'私人委托'}
  for (const owner of ['alice','bob']) {
    const onebot = {url:'http://127.0.0.1:3000',inboundToken:'fixture-onebot-inbox',bindings:{101:{owner,role:'claude'}}}
    const app = await compose(db,{users:{[owner]:{}},im:{onebot}},{
      fetchImpl:async()=>Response.json({status:'ok',retcode:0}),
    })
    await app.onebot(owner==='alice'?{...event,self_id:800}:event)
    await app.stop()
    assert.equal(app.state(owner).messages.length,owner==='alice' ? 2 : 0)
  }
})
