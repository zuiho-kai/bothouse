import { randomBytes, randomUUID } from 'node:crypto'
import { field, UserError } from './input.mjs'
import { assignment } from './hive/workflow.mjs'
import { applyLocalWork } from './work/commands.mjs'
import { receiptText } from './work/receipt.mjs'
import { reminderTime } from './work/reminders.mjs'

export function delegationTools(engine, names) {
  const model = { type:'string', enum:names }
  const single = names.length===1
  return [{
    name:'propose_work',
    description:'仅当用户本轮明确要求后台执行、稍后回报或多位模型协作时提议。直接问答、引用、举例、翻译指令、讨论、取消或否定不派工。缺少明确的成员或职责时直接询问。提议需本人确认，不表示已执行。',
    parameters:{type:'object',additionalProperties:false,required:['mode','lead'],properties:single ? {
      mode:{type:'string',enum:['single']},lead:model,
    } : {
      mode:{type:'string',enum:['single','review','split','proposals'],description:'单人后台、先写后审、分别分工、各自提案。普通后台任务用 single。'},
      lead:{type:['string','null'],enum:[...names,null],description:'单人执行者（未指定时用 '+engine+'）、初稿作者或汇总者。split 或 proposals 由用户核对原答、无需模型汇总时填 null。点名的模型不存在时不要另选。'},
      assignments:{type:'array',description:'single 省略。review 只列复核者。split 列每名分项执行者和具体职责，纯汇总者不列。proposals 列独立提案者。',
        items:{type:'object',additionalProperties:false,required:['model'],properties:{model,duty:{type:'string'}}}},
      criteria:{type:'string',description:'多人协作必填。根据用户要求写可核验的交付标准。'},
      limit:{type:'integer',minimum:1,description:'仅在用户指定执行次数上限时填入，含复核和汇总。'},
    }},
  },{
    name:'get_progress',description:'查询本人实际任务进度，不能创建、取消或修改任务。',
    parameters:{type:'object',properties:{},additionalProperties:false},
  }]
}

function prepare(args, agents, original) {
  const {mode,lead,assignments=[],criteria,limit}=args
  // Keep names, quantities and constraints verbatim. The model selects a route,
  // never a substitute for the user's brief.
  const goal=field(original,'原要求')
  const available=new Map(agents.filter(a=>a.kind==='model').map(a=>[a.model,a]))
  if (!['single','review','split','proposals'].includes(mode) || !Array.isArray(assignments) ||
      Object.keys(args).some(k=>!['mode','lead','assignments','criteria','limit'].includes(k)))
    throw new UserError('请重新说明工作方式、目标和执行人。')
  const manual=lead===null && (mode==='split' || mode==='proposals')
  const participants=assignments.map(a=>a?.model)
  const selected=manual ? participants : [lead,...participants]
  if (selected.some(name=>!available.has(name))) throw new UserError('请指定已连接的模型或设备上的模型全名。')
  const lines=['原要求 · '+goal]
  if (mode==='single') {
    if (assignments.length || limit!==undefined && (!Number.isInteger(limit) || limit<1))
      throw new UserError('单人任务需要一位执行者和一次派发额度。')
    lines.push('执行 · '+lead)
    return { lines, count:1, selected, request:{kind:'model',model:lead,text:goal} }
  }
  if (mode==='review' && participants.includes(lead))
    throw new UserError('模型建议让「'+lead+'」既写初稿又复核。请把这两项工作交给不同成员。')
  if (participants.length < (mode==='review'?1:2) || new Set(participants).size!==participants.length ||
      new Set(selected).size>16)
    throw new UserError('请分别指定不同的执行人。审阅需另选复核者，分工或提案至少需要两位贡献者。')
  const ids=new Map(selected.map(name=>[name,available.get(name).id]))
  const count=selected.length
  const workflow={lead:manual ? 'user' : ids.get(lead),criteria,limit:limit??count}
  if (mode==='split' || mode==='proposals') workflow.duties={}
  for (const item of assignments) {
    const duty = mode==='review' ? '独立复核' : mode==='proposals' ? '独立提案' : field(item.duty,'具体分工',1000)
    if (workflow.duties) workflow.duties[ids.get(item.model)]=duty
    lines.push(item.model+' · '+duty)
  }
  if (mode==='review') lines.splice(1,0,lead+' · 完成初稿')
  else lines.push(manual ? '由你核对各份原答，无需模型汇总。' : lead+' · 汇总交付')
  const request=assignment({op:'create',goal,mode,members:[...ids.values()],workflow},
    new Map(agents.map(a=>[a.id,a])))
  lines.push('验收 · '+request.workflow.criteria)
  return { lines, count, selected, request }
}

function route({owner,role,source:{platform,chatId,channelId,appId,botId}}) {
  return JSON.stringify([owner,role,platform,chatId,channelId,appId,botId])
}

// Only the last proposal in the original conversation is actionable. A restart
// deliberately forgets it. No binding, credentials or private route enter the tool schema.
export function createDelegation({work,hive,now}) {
  const pending=new Map()
  function stage(turn,request,lines,bindings=new Map()) {
    const code=randomBytes(4).toString('hex')
    const reply=[...lines,'10 分钟内在这里回复 /确认 '+code+' 或 /放弃 '+code+'。'].join('\n')
    pending.set(route(turn),{code,expires:now()+600_000,bindings,request})
    return {reply,trace:{mode:'proposal',code,action:request.kind,pieces:[]}}
  }
  function preview(turn,request) {
    if (request.kind==='reminder')
      return stage(turn,request,['尚未设置提醒。请核对时间和内容。',reminderTime(request.readyAt)+' · '+request.text])
    const job=work.get(turn.owner,request.id)
    const lines=['原任务未修改。编号 '+job.id.slice(0,8)+' · 第 '+job.revision+' 版 · '+(job.model || '提醒'),
      '原内容 · '+job.input.text]
    if (job.kind==='reminder') {
      const {readyAt=job.readyAt,text=job.input.text}=request.patch
      lines.push('改为 · '+reminderTime(readyAt)+' · '+text)
      return stage(turn,request,lines)
    }
    const name=job.device==='local'?job.model:job.device+'/'+job.model
    lines.push('改为 · '+request.patch.text,'确认后由 '+name+' 重做一次，原版回执将失效。')
    return stage(turn,request,lines,new Map([[name,turn.models.get(name)]]))
  }
  function offer(turn,goal,args,engine) {
    const {owner,models}=turn
    const key=route(turn)
    pending.delete(key)
    const {lines,count,selected,request}=prepare(args,hive.registry.agents(owner).agents,goal)
    const bindings=new Map(selected.map(name=>[name,models.get(name)]))
    if (engine) bindings.set(engine,models.get(engine))
    const textOnly=[...new Set(selected)].filter(name=>['chat','anthropic'].includes(bindings.get(name)?.type))
    if (textOnly.length) lines.push(textOnly.join('、')+' 仅返回文本，无法操作本机文件或运行测试。')
    if (selected.some(name=>['cli','device'].includes(bindings.get(name)?.type)))
      lines.push('使用命令行工具或其他电脑时，一次派发可能触发多次模型请求。')
    const limit=request.workflow?.limit ?? 1
    const intake=engine ? '前台已请求 1 次。' : '前台未请求模型。'
    return stage(turn,request,['待你确认，本轮未派工。',...lines,
      intake+'确认后预计派发 '+count+' 次，上限 '+limit+' 次。'],bindings)
  }
  function command(turn) {
    const {text}=turn
    if (/^\/分工(?:\s|$)/u.test(text)) {
      const [goal,criteria,...rows]=text.slice('/分工'.length).trim().split(/\r?\n/u)
      const duties=rows.map(row=>row.trim().match(/^(\S+)\s+(.+)$/u))
      if (!goal || !criteria?.trim() || duties.length<2 || duties.some(row=>!row)) {
        const names=[...turn.models.keys()]
        return {reply:['请在一条消息里写目标、验收标准，再每行写一位模型和职责。确认后每人派一次，由你核对。',
          names.length<2 ? '当前还需连接至少两位不同的模型才能分工。' : '可用名称 · '+receiptText(names.join('、'),800),
          '把下面的模型甲和模型乙换成可用名称。尚未派工。','',
          '/分工 上午售出 16 张票，下午 22 张，每张 8 元。','写出算式和单位。','模型甲 只算总票数','模型乙 只算总票款'].join('\n')}
      }
      const assignments=duties.map(([,model,duty])=>({model,duty}))
      return offer(turn,goal,{mode:'split',lead:null,criteria,assignments})
    }
    const choice=text.match(/^\/(确认|放弃)(?:\s+([a-f0-9]{8}))?$/u)
    if (!choice) return
    const {owner,role,source,models}=turn
    const [,action,number]=choice
    const key=route(turn)
    const item=pending.get(key)
    if (!number && action==='确认') return {reply:'请在原对话中带上提议里的 8 位编号。本轮未派工。'}
    const code=number ?? item?.code
    const trace={mode:'expired',code,pieces:[]}
    if (!item || item.code!==code)
      return {trace,reply:'没有匹配的待确认提议。请核对原对话和最新编号。本轮未派工。'}
    pending.delete(key)
    if (item.expires<=now() || [...item.bindings].some(([name,model])=>models.get(name)!==model))
      return {trace,reply:'提议已过期或模型连接已变更。请重新提出要求。本轮未派工。'}
    trace.mode='resolved'
    if (action==='放弃') return {trace,reply:'已放弃这份提议，本轮未派工。'}
    const request=item.request
    if (request.kind==='reminder' || request.kind==='revise') {
      const job=request.kind==='revise' ? work.get(owner,request.id) : undefined
      if (job && (job.revision!==request.revision || !['queued','running'].includes(job.status)))
        return {trace,reply:'任务状态或版本已变化，未改动。请查看 /进度。'}
      const due=request.readyAt ?? request.patch?.readyAt ?? job?.readyAt
      if ((!job || job.kind==='reminder') && due<=now())
        return {trace,reply:'提醒时间已过，未改动。请指定新的时间。'}
      return {trace,...applyLocalWork(work,turn,request)}
    }
    if (request.kind==='model') {
      const {id,revision}=work.submit(owner,role,request,source,randomUUID())
      return {trace,task:{id,revision},reply:request.model+' 已排队。编号 '+id.slice(0,8)+'。有结果会在这里告诉你。'}
    }
    const group=hive.change(owner,request,'user',role,source,true)
    return {trace,group:group.id,reply:'已创建「'+group.title+'」，已派发 '+group.workflow.used+
      ' 次，上限 '+group.workflow.limit+' 次。输入 /进度 查看进展，回执收齐后请在蜂巢验收。'}
  }
  return {suggest:(turn,args)=>offer(turn,turn.text,args,turn.engine),preview,command}
}
