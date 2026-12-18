import assert from 'node:assert/strict'
import { createCipheriv, createHash, randomBytes } from 'node:crypto'
import { setImmediate } from 'node:timers/promises'
import { test } from 'node:test'
import { createFeishu } from '../adapters/feishu.mjs'

const settings = {
  appId: 'cli_fixture', appSecret:'fixture-secret', verificationToken:'fixture-check',
  bindings: { ou_alice:{owner:'alice',role:'yu'}, ou_bob:{owner:'bob',role:'xia'} },
}
const raw = event => Buffer.from(JSON.stringify(event))
function message(id, open = 'ou_alice', text = '你好') {
  return {schema:'2.0', header:{event_type:'im.message.receive_v1',event_id:'event-' + id,
    app_id:settings.appId, token:settings.verificationToken},
  event:{sender:{sender_type:'user',sender_id:{open_id:open}},
    message:{chat_type:'p2p',message_type:'text',message_id:id,content:JSON.stringify({text})}}}
}
const challenge = {type:'url_verification',challenge:'check-this',token:settings.verificationToken}
function encrypted(data,key) {
  const iv = randomBytes(16)
  const cipher = createCipheriv('aes-256-cbc',createHash('sha256').update(key).digest(),iv)
  const encrypt = Buffer.concat([iv,cipher.update(raw(data)),cipher.final()]).toString('base64')
  const body = Buffer.from(JSON.stringify({encrypt},null,2))
  const timestamp = String(Math.floor(Date.now()/1000)), nonce = 'example-nonce'
  const signature = createHash('sha256').update(timestamp + nonce + key).update(body).digest('hex')
  return {body,headers:{'x-lark-request-timestamp':timestamp,'x-lark-request-nonce':nonce,'x-lark-signature':signature}}
}

test('URL checks and events use the expected token, app, encryption and raw signature', async () => {
  const plain = createFeishu(settings,{ receive:assert.fail,fetchImpl:assert.fail })
  assert.deepEqual(plain.event(raw(challenge)),{challenge:challenge.challenge})
  assert.throws(()=>plain.event(raw({...challenge,token:'wrong'})),{status:401})
  const wrong = message('other')
  wrong.header.app_id = 'different'
  assert.throws(()=>plain.event(raw(wrong)),{status:401})
  assert.throws(()=>plain.event(Buffer.from('{')), {status:400})
  assert.throws(()=>plain.event(raw({...wrong,schema:'1.0'})))
  const key = 'fixture-encryption'
  const arrived = []
  const client = createFeishu({...settings,encryptKey:key},{receive:x=>{arrived.push(x)},fetchImpl:assert.fail})
  const check = encrypted(challenge,key)
  assert.deepEqual(client.event(check.body),{challenge:challenge.challenge})
  const {body,headers} = encrypted(message('protected'),key)
  assert.throws(()=>client.event(body),{status:401})
  assert.throws(()=>client.event(raw(message('plain')),headers),{status:401})
  assert.throws(()=>client.event(Buffer.concat([body,Buffer.from(' ')]),headers),{status:401})
  assert.deepEqual(client.event(body,headers),{code:0})
  await setImmediate()
  assert.equal(arrived.length,1)
  assert.equal(arrived[0].text,'你好')
  await Promise.all([client.stop(),plain.stop()])
})

test('only bound human p2p texts enter chat; duplicate message IDs and replayed webhooks stay silent', async () => {
  const rows = []
  const bot = createFeishu(settings,{receive:x=>{rows.push(x)},fetchImpl:assert.fail})
  const group = message('group'), file = message('file'), robot = message('robot'), invalid = message('bad')
  group.event.message.chat_type = 'group'
  file.event.message.message_type = 'image'
  robot.event.sender.sender_type = 'bot'
  invalid.event.message.content = 'invalid'
  const retry = message('first')
  retry.header.event_id = 'another-delivery'
  for(const payload of [group,file,robot,invalid,message('unbound','ou_guest'),message('empty','ou_alice',' '),message('first'),retry])
    assert.deepEqual(bot.event(raw(payload)),{code:0})
  await setImmediate()
  assert.equal(rows.length,1)
  const {source,owner,role,id} = rows[0]
  assert.deepEqual(source,{platform:'feishu',chatId:'ou_alice',owner:'alice',role:'yu',appId:settings.appId})
  assert.equal(owner,'alice')
  assert.equal(role,'yu')
  assert.equal(id,'feishu:cli_fixture:ou_alice:first')
  for(const patch of [{owner:'bob'},{role:'xia'},{chatId:'ou_bob'},{appId:'foreign'},{platform:'other'}])
    await assert.rejects(bot.send({...source,...patch},'do not send'),/绑定/)
  await bot.stop()
  assert.throws(()=>bot.event(raw(message('stopped'))),{status:503})
})

test('only an exact private Feishu progress command can pass a slow reply', async t => {
  const gate = Promise.withResolvers()
  const received = [], sent = []
  const bot = createFeishu(settings,{
    async receive({text}) {
      received.push(text)
      if (text==='慢回复') await gate.promise
      return '答'+text.trim()
    },
    async fetchImpl(url,{body}) {
      if (url.startsWith('https://accounts.feishu.cn/'))
        return Response.json({code:0,access_token:'synthetic',expires_in:7200})
      sent.push(JSON.parse(JSON.parse(body).content).text)
      return Response.json({code:0,data:{message_id:'new'}})
    },
  })
  t.after(async()=>{gate.resolve();await bot.stop()})
  const send = (id,text,open='ou_alice') => bot.event(raw(message(id,open,text)))
  send('1','慢回复')
  send('2','/进度','ou_guest')
  send('3',' /进度 ')
  send('3',' /进度 ')
  send('4','/进度 别的要求')
  send('5','/取消 12345678')
  assert.deepEqual(received,[])
  await t.waitFor(()=>assert.equal(sent.length,1))
  assert.deepEqual(received,['慢回复',' /进度 '])
  gate.resolve()
  await t.waitFor(()=>assert.equal(sent.length,4),{timeout:4000})
  assert.deepEqual(sent,['答/进度','答慢回复','答/进度 别的要求','答/取消 12345678'])
})

test('ack precedes a blocked reply, processing is ordered by sender, and credentials are cached', async t => {
  const gate = Promise.withResolvers()
  const api = [], received = []
  const bot = createFeishu(settings,{
    async receive({text}) {
      received.push(text)
      if(text === 'A1') await gate.promise
      return '答' + text
    },
    async fetchImpl(url,options){
      api.push({url,...options})
      if(url.startsWith('https://accounts.feishu.cn/'))
        return Response.json({code:0,access_token:'synthetic',expires_in:7200})
      return Response.json({code:0,data:{message_id:'new'}})
    },
  })
  t.after(async()=>{gate.resolve();await bot.stop()})
  for(const [id,open] of [['A1','ou_alice'],['A2','ou_alice'],['B1','ou_bob']])
    assert.deepEqual(bot.event(raw(message(id,open,id))),{code:0})
  assert.deepEqual(received,[])
  await t.waitFor(()=>assert.equal(api.length,2))
  assert.deepEqual(received,['A1','B1'])
  gate.resolve()
  await t.waitFor(()=>assert.equal(api.length,4))
  assert.equal(api[0].url,'https://accounts.feishu.cn/oauth/v3/token')
  const form = new URLSearchParams(api[0].body)
  assert.equal(form.get('client_id'),settings.appId)
  assert.equal(form.get('client_secret'),settings.appSecret)
  assert.equal(form.get('grant_type'),'client_credentials')
  const uuid = new Set()
  const deliveries = api.slice(1).map(row=>{
    assert.equal(row.url,'https://open.feishu.cn/open-apis/im/v1/messages?receive_id_type=open_id')
    assert.equal(row.headers.Authorization,'Bearer synthetic')
    assert.equal(row.redirect,'error')
    const payload = JSON.parse(row.body)
    assert.equal(payload.msg_type,'text')
    uuid.add(payload.uuid)
    return [payload.receive_id,JSON.parse(payload.content).text]
  })
  assert.equal(uuid.size,3)
  assert.deepEqual(deliveries,[['ou_bob','答B1'],['ou_alice','答A1'],['ou_alice','答A2']])
})


const source = { platform:'feishu', appId:settings.appId, chatId:'ou_alice', owner:'alice', role:'yu' }
const token = () => Response.json({code:0,access_token:'synthetic',expires_in:7200})
const accepted = () => Response.json({code:0,data:{message_id:'om_sent'}})

test('credentials and Open IDs must be explicit, encrypted events must be timely and verified', async () => {
  for (const patch of [
    {appId:''}, {appSecret:' '}, {verificationToken:42}, {encryptKey:''}, {bindings:{}},
    {bindings:{oc_chat:{owner:'alice',role:'yu'}}}, {bindings:{ou_alice:{owner:'alice'}}},
  ]) assert.throws(()=>createFeishu({...settings,...patch},{receive:assert.fail}),/im.feishu/)
  const key = 'fixture-only'
  const bot = createFeishu({...settings,encryptKey:key},{receive:assert.fail,fetchImpl:assert.fail})
  const wrong = message('wrong')
  wrong.header.token = 'someone-else'
  const bad = encrypted(wrong,key)
  assert.throws(()=>bot.event(bad.body,bad.headers),{status:401})
  const {body,headers} = encrypted(message('stale'),key)
  const old = String(Math.floor(Date.now()/1000) - 600)
  headers['x-lark-request-timestamp'] = old
  headers['x-lark-signature'] = createHash('sha256').update(old + headers['x-lark-request-nonce'] + key).update(body).digest('hex')
  assert.throws(()=>bot.event(body,headers),{status:401})
  await bot.stop()
})

test('split long outbound receipts at complete characters and never run a truncated command', async t => {
  const sent = [], turns = []
  const bot = createFeishu(settings,{
    receive:turn=>turns.push(turn),
    async fetchImpl(url,options) {
      if (url.startsWith('https://accounts.')) return token()
      const payload = JSON.parse(options.body)
      sent.push(JSON.parse(payload.content).text)
      return accepted()
    },
  })
  t.after(()=>bot.stop())
  const text = 'a'.repeat(11999) + '😀完成'
  await bot.send(source,text)
  assert.deepEqual(sent,['a'.repeat(11999),'😀完成'])
  bot.event(raw(message('long','ou_alice','/盘点' + ' '.repeat(4000))))
  await t.waitFor(()=>assert.equal(sent.length,3))
  assert.match(sent[2],/4000/)
  assert.deepEqual(turns,[])
})

test('failed token, HTTP, business and empty confirmations do not report success or disclose payloads', async () => {
  for (const failure of [
    () => Response.json({code:0,data:{message_id:'x'}},{status:500}),
    () => Response.json({code:230001,msg:settings.appSecret}),
    () => Response.json({code:0}),
    () => { throw new Error(settings.appSecret) },
  ]) {
    for (const failureAt of [1,2]) {
      let calls = 0
      const bot = createFeishu(settings,{
        receive:assert.fail,
        async fetchImpl() { return ++calls === failureAt ? failure() : token() },
      })
      await assert.rejects(bot.send(source,'private'),err=>{
        assert.doesNotMatch(err.message,/fixture-secret|private|synthetic/)
        return true
      })
      assert.equal(calls,failureAt)
      await bot.stop()
    }
  }
})

test('shutdown aborts active generation and transport, discards queued turns and closes admission', async t => {
  const calls = [], logs = []
  const wait = signal => new Promise((resolve,reject) => {
    signal.addEventListener('abort',()=>reject(signal.reason),{once:true})
  })
  const bot = createFeishu(settings,{
    log:entry=>logs.push(entry),
    receive({text,signal}) { calls.push(text); return wait(signal) },
    fetchImpl(url,{signal}) { calls.push('token'); return wait(signal) },
  })
  bot.event(raw(message('1','ou_alice','first')))
  bot.event(raw(message('2','ou_alice','second')))
  const delivery = assert.rejects(bot.send(source,'work'),/请求失败/)
  await t.waitFor(()=>assert.equal(calls.length,2))
  await Promise.all([bot.stop(),bot.stop(),delivery])
  assert.deepEqual(calls,['first','token'])
  assert.deepEqual(logs,[])
  assert.throws(()=>bot.event(raw(challenge)),{status:503})
  await assert.rejects(bot.send(source,'later'),{name:'AbortError'})
})
