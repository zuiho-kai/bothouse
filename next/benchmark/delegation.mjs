// An isolated local OneBot conversation per prompt. The grader only confirms
// the fixed affirmative fixtures. Do not manufacture a positive result from prose.
import assert from 'node:assert/strict'
import { homedir } from 'node:os'
import { join, resolve } from 'node:path'
import { setTimeout as wait } from 'node:timers/promises'
import { parseArgs } from 'node:util'
import { cachedQwen } from '../local-ai.mjs'
import { startDualEntry } from '../examples/dual-entry.mjs'
import cases from './delegation-cases.json' with { type:'json' }

async function run(me, [suite,expected,text]) {
  const inbox=[]
  const room=await startDualEntry({tour:true,users:{me},deliver:event=>inbox.push(event)})
  try {
    const start=performance.now()
    const state=async()=>(await fetch(room.url+'/api/state?view=desk&role=claude')).json()
    await room.send(text)
    const before=await state()
    assert.equal(before.jobs.length+before.hive.groups.length,0,'确认前已经派发')
    assert.equal(inbox[0].user_id,101)
    const trace=before.messages.findLast(m=>m.from==='assistant')?.trace
    const offered=trace?.mode==='proposal'
    if (offered) await room.send((expected?'/确认 ':'/放弃 ')+trace.code)
    const submitted=await state()
    assert.equal(submitted.hive.groups.length,0)
    const dispatch=Number(offered && expected)
    assert.equal(submitted.jobs.length,dispatch)
    const row={suite,expected,offered,dispatch,receipt:false}
    console.log(suite,text,offered ? (expected?'确认':'放弃') : '无提议')
    if (!dispatch) return row
    const [job]=submitted.jobs
    assert.equal(job.input.text,text)
    assert.equal(job.model,me.defaultModel)
    assert.ok(inbox[1].message.includes(job.id.slice(0,8)))
    // Slow runs can deliver a progress update first. Require the terminal job,
    // its corresponding receipt, and the same full message in the original IM.
    const until=Date.now()+130_000
    while (Date.now()<until) {
      await wait(200)
      const current=await state()
      assert.equal(current.jobs.length,1)
      const [final]=current.jobs
      assert.equal(final.id,job.id)
      if (!['done','failed'].includes(final.status)) continue
      const content=final.result || final.error
      assert.ok(content)
      const notice=current.messages.find(m=>m.from==='notice' && m.task?.id===job.id &&
        m.task.revision===job.revision && m.text.endsWith(content))
      assert.ok(notice,'未找到本版任务的最终通知')
      const delivered=inbox.filter(m=>m.message===notice.text)
      if (!delivered.length) continue
      assert.equal(delivered.length,1)
      assert.ok(inbox.every(m=>m.user_id===101))
      row.receipt=final.status==='done'
      console.log(final.status,Math.round(performance.now()-start)+' ms',content)
      return row
    }
    assert.fail('未在时限内收到最终回执')
  } finally { await room.close() }
}

const {values}=parseArgs({options:{cache:{type:'string'},quick:{type:'boolean'}}})
const cache=resolve(values.cache || join(homedir(),'.bothouse-next','local-ai','cache'))
const local=await cachedQwen(cache)
const request=globalThis.fetch
let calls=0
try {
  globalThis.fetch=(url,options)=>{
    const target=new URL(url)
    assert.equal(target.hostname,'127.0.0.1')
    if (target.pathname==='/v1/chat/completions') calls++
    return request(url,options)
  }
  const me={defaultModel:local.name,models:{[local.name]:{...local.config,supportsTools:true}}}
  const rows=[]
  for (const sample of values.quick ? [cases[8],cases.at(-1)] : cases) {
    const before=calls
    const row=await run(me,sample)
    assert.equal(calls-before,1+row.dispatch,'前台和后台的模型调用次数不符')
    rows.push(row)
  }
  console.table(Object.entries(Object.groupBy(rows,r=>r.suite)).map(([suite,items])=>({
    suite,inputs:items.length,requested:items.filter(r=>r.expected).length,
    missed:items.filter(r=>r.expected && !r.offered).length,
    unwanted:items.filter(r=>!r.expected && r.offered).length,
    dispatched:items.filter(r=>r.dispatch).length,returned:items.filter(r=>r.receipt).length,
  })))
  console.log('模型请求共 '+calls+' 次。returned 仅表示原私聊收到完整回执。请按原要求另查内容。')
} finally { globalThis.fetch=request; await local.close() }
