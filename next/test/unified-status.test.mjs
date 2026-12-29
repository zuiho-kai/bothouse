import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'

async function house(t) {
  const db = new DatabaseSync(':memory:')
  const sent = [], calls = []
  const me = { webToken:'fixture-status-alice', models:{Ana:{}}, defaultModel:'Ana',
    devices:{desk:{token:'fixture-status-worker',models:['Bo']}} }
  const onebot = { url:'http://127.0.0.1:3000', inboundToken:'fixture-status-onebot',
    bindings:{101:{owner:'me',role:'claude'}} }
  const app = await compose(db, {life:false, users:{me,bob:{webToken:'fixture-status-bob'}}, im:{onebot}}, {
    generate(_,input) { calls.push(input); return '直达回复' },
    async fetchImpl(url,{body}) {
      assert.equal(url,onebot.url+'/send_private_msg')
      sent.push(JSON.parse(body))
      return Response.json({status:'ok',retcode:0})
    },
  })
  app.start()
  t.after(async()=>{ await app.stop(); db.close() })
  const role = 'claude'
  const bo = app.state('me').hive.agents.find(a=>a.name==='Bo').id
  const act = (op,data) => app.handle('me','hive',{role,op,id:'report',...data})
  const chat = async (opts,owner='me') => (await app.handle(owner,'chat',{role,text:'/进度',...opts})).reply
  const worker = (op,body={}) => app.accept({owner:'me',device:'desk'},op,body)
  const create = () => act('create',{title:'周报',members:[bo]})
  return {app,act,chat,worker,create,bo,calls,sent}
}

test('web, pet and private IM see the same current assignments and personal jobs without private text or extra calls', async t => {
  const {app,act,chat,worker,create,bo,calls,sent} = await house(t)
  await create()
  async function claim(taskId,title) {
    await act('task',{taskId,title,assignee:bo,detail:'协作详情不进摘要'})
    return worker('claim').job
  }
  const running = await claim('chart','制作图表')
  const failed = await claim('file','导出文件')
  worker('finish',{...failed,error:'私人错误详情'})
  const blocked = await claim('format','选择格式')
  worker('finish',{...blocked,result:'需要决定：私密格式'})
  await act('message',{to:bo,private:true,text:'群里的一条私信'})
  const session = await act('session',{agentId:bo})
  await act('message',{id:session.id,text:'私人会话内容'})
  await chat({text:'/提醒 10分钟 取包裹', role:'gpt'})
  const [personal] = app.state('me').jobs
  const status = await chat()
  assert.match(status,/待决定.*周报.*选择格式.*Bo.*\n.*失败.*导出文件.*\n.*执行中.*制作图表/)
  assert.match(status,/取包裹/)
  assert.ok(status.includes(personal.id.slice(0,8)))
  assert.equal(status.match(/制作图表/g).length,1)
  assert.doesNotMatch(status,/私人|私密|私信|单独会话|协作详情|目前没有委托/)
  assert.equal(await chat({source:'pet',role:'gpt'}),status)
  await app.onebot({post_type:'message',message_type:'private',self_id:999,user_id:101,message_id:42,message:'/进度'})
  assert.deepEqual(sent,[{user_id:101,message:status,auto_escape:true}])
  assert.equal(await chat({},'bob'),'目前没有委托。')
  await act('decide',{taskId:'format',text:'私密决定'})
  worker('finish',{...running,result:'私密交付'})
  const next = await chat()
  assert.doesNotMatch(next,/待决定|私密|制作图表/)
  assert.match(next,/待开始.*选择格式/)
  assert.deepEqual(calls,[])
})

test('the short report stays bounded, gives decisions priority and never calls a queued job running', async t => {
  const {act,chat,worker,create,bo} = await house(t)
  await create()
  await act('task',{assignee:bo,title:'确认预算'})
  worker('finish',{...worker('claim').job,result:'需要决定：细节'})
  for (let i=0; i<10; i++) await act('task',{title:'清单'+i+'\n'+'🏡'.repeat(200)})
  const status = await chat()
  assert.match(status,/待决定.*确认预算/)
  assert.match(status,/待认领.*清单/)
  assert.match(status,/还有 \d+ 项/)
  assert.doesNotMatch(status,/目前没有委托|执行中|细节|�/)
  assert.ok(status.length<600)
  assert.ok(status.split('\n').length<=8)
})

test('an empty group preserves the original personal response and explicit direct mode bypasses commands', async t => {
  const {create,chat,calls} = await house(t)
  await create()
  assert.equal(await chat(),'目前没有委托。')
  await chat({text:'/提醒 10分钟 取包裹'})
  assert.match(await chat(),/^[a-f\d]{8} · 等待中 · 提醒 · 取包裹$/)
  assert.equal(await chat({direct:true}),'直达回复')
  assert.equal(calls.length,1)
  assert.equal(calls[0].text,'/进度')
})

test('overflow reports live counts even when pending decisions take all the detail lines', async t => {
  const {act,chat,worker,create,bo} = await house(t)
  await create()
  for (let n=0; n<6; n++) {
    await act('task',{assignee:bo,title:'确认时间'+n})
    worker('finish',{...worker('claim').job,result:'需要决定：细节'})
  }
  await act('task',{assignee:bo,title:'发票'})
  worker('finish',{...worker('claim').job,error:'详情'})
  await act('task',{assignee:bo,title:'行程'})
  worker('claim')
  assert.match(await chat(),/还有 2 项.*失败 1.*执行中 1/)
  await act('pause')
  const paused = await chat()
  assert.match(paused,/还有 2 项.*失败 1.*已暂停 1/)
  assert.doesNotMatch(paused,/执行中/)
})
