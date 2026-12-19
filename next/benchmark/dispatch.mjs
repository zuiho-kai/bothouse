// Both paths launch this same read-only CLI. Only the local OneBot gateway is simulated.
import assert from 'node:assert/strict'
import { execFile } from 'node:child_process'
import { subscribe } from 'node:diagnostics_channel'
import { readFileSync } from 'node:fs'

if (process.argv[2]==='--count') {
  const match=readFileSync(0,'utf8').trim()
  assert.equal(match,'应派工')
  const rows=JSON.parse(readFileSync(new URL('./delegation-cases.json',import.meta.url),'utf8'))
  const ids=rows.flatMap(([,yes],i)=>yes?[i+1]:[])
  console.log(match+' '+ids.length+' / '+rows.length+'，序号 '+ids.join(','))
} else {
  const {dualEntry}=await import('../examples/dual-entry.mjs')
  const expected='应派工 19 / 32，序号 1,2,3,4,5,6,7,9,10,11,12,13,14,15,16,17,18,19,20'
  const cli={type:'cli',command:process.execPath,args:[import.meta.filename,'--count']}
  const me={workspace:import.meta.dirname,models:{样本:cli}}
  const direct=()=>new Promise((resolve,reject)=>{
    const child=execFile(cli.command,cli.args,{cwd:me.workspace,windowsHide:true},
      (err,out)=>err?reject(err):resolve(out.trim()))
    child.stdin.end('应派工')
  })
  let gate, launches=0
  subscribe('child_process',()=>launches++)
  const sent=[], results=[], start=performance.now()
  const room=await dualEntry(event=>{
    sent.push(event)
    if(event.message.endsWith(expected)) gate.resolve(performance.now())
  },{me})
  console.log('本机演练启动时间（毫秒）',performance.now()-start)
  try {
    for(const order of ['DN','ND','ND','DN','ND','DN','DN','ND']){
      const row={order}
      for(const path of order){
        const prior=launches, before=sent.length
        gate=Promise.withResolvers()
        const t=performance.now()
        if(path==='D'){
          const value=await direct()
          row.D=performance.now()-t
          assert.equal(value,expected)
        } else {
          await room.send('/后台 样本 应派工')
          const timer=setTimeout(()=>gate.reject(new Error('未收到原私聊回执')),10_000)
          try {row.N=(await gate.promise)-t} finally {clearTimeout(timer)}
          assert.equal(sent.length-before,2)
          assert.match(sent[before].message,/已排队/)
          assert.equal(sent.at(-1).message.split('\n').at(-1),expected)
        }
        assert.equal(launches-prior,1)
      }
      results.push({...row,difference:row.N-row.D})
    }
  } finally {await room.close()}
  assert.equal(sent.length,16)
  assert.ok(sent.every(event=>event.user_id===101))
  assert.equal(launches,16)
  console.table(results)
  for(const key of ['D','N','difference']){
    const values=results.map(r=>r[key]).sort((a,b)=>a-b)
    console.log(key+' 中位数（毫秒）',((values[3]+values[4])/2).toFixed(1))
  }
  console.log('直跑 D 和模拟私聊 N 各执行 8 次本机命令，结果全部匹配。未调用模型。')
}
