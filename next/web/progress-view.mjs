import { $, button, el } from './forms.mjs'
import { action, icon, stamp } from './ui.mjs'

const headings = ['等你处理','正在进行','最近回执']
const states = {
  waiting:['待决定',0], failed:['失败',0], interrupted:['设备失联',0],
  open:['待领取',1], queued:['排队中',1], running:['执行中',1], paused:['已暂停',1],
  depends:['等待前置任务',1], reminder:['等待提醒',1], unassigned:['待认领',1],
  done:['已回执',2], cancelled:['已取消',2],
  unverified:['已返回，待核实',2],
  pending:['待验收',0], rejected:['已退回',0], blocked:['已达上限',0], accepted:['已通过',2],
}

function assignments(state) {
  return state.hive.groups.filter(group=>!group.mirror && !group.session)
}

export function progressBadge(state,screen) {
  const active = [...state.jobs.map(j=>j.verdict ?? j),...assignments(state).flatMap(g=>g.workflow ?? g.tasks)]
    .filter(t=>states[t.status][1]!==2)
  const blocked = active.filter(t=>states[t.status][1]===0).length
  const control = $('#progressButton')
  const count = control.querySelector('b')
  count.hidden = !active.length
  count.classList.toggle('attention',blocked>0)
  count.textContent = blocked || active.length
  control.title = blocked ? blocked+' 项等你处理' : active.length ? active.length+' 项正在进行' : '任务进度和最近回执'
  control.ariaPressed = String(screen==='progress')
}

function groupStatus(group,task,byId) {
  if (!['running','open'].includes(task.status)) return task.status
  if (group.paused) return 'paused'
  if (!task.assignee) return 'unassigned'
  return task.dependsOn.some(id=>byId.get(id).status!=='done') ? 'depends' : task.status
}

export function renderProgress(host,state,navigate) {
  const zone = el('section',undefined,'progress-center')
  const header = el('header')
  const title = el('div')
  header.append(title,action('tasks','后台任务',()=>navigate('jobs')),action('hive','蜂巢',()=>navigate('hive')))
  zone.append(header)
  const buckets = headings.map(()=>[])
  function add(item,label,status,open) {
    const [text,index]=states[status]
    buckets[index].push({item,label,status,text,open})
  }
  for (const j of state.jobs) {
    const owner = state.roles.find(r=>r.id===j.role)
    const device = state.devices.find(d=>d.id===j.device)
    const detail = j.kind==='reminder' ? ['提醒'] : [j.model,device?.name || j.device]
    const label = [owner.name,...detail].filter(Boolean).join(' · ')
    let status = j.status
    if (j.status==='queued' && j.kind==='reminder') status = 'reminder'
    if (j.status==='done' && j.kind==='model' && !j.round) status = j.verdict?.status ?? 'unverified'
    add(j,label,status,()=>navigate('jobs',j.id))
  }
  const members = new Map(state.hive.agents.map(a=>[a.id,a]))
  for (const g of assignments(state)) {
    if (g.workflow) {
      const {status,used,limit} = g.workflow
      add(g,'已派发 '+used+' / '+limit+' 次',status,()=>navigate('group',g.id))
      continue
    }
    const byId = new Map(g.tasks.map(t=>[t.id,t]))
    for (const t of g.tasks) {
      const member = members.get(t.assignee)
      const device = state.hive.devices.find(d=>d.id===member?.device)
      const label = [g.title,member?.name,device?.name].filter(Boolean).join(' · ')
      add(t,label,groupStatus(g,t,byId),()=>navigate('group',g.id,t.id))
    }
  }
  title.append(el('h1','任务进度'),el('p',buckets[0].length+' 项待处理 · '+buckets[1].length+' 项进行中'))
  if (!buckets.some(bucket=>bucket.length)) {
    const empty = el('div',undefined,'empty-docs')
    empty.append(icon('pulse'),el('h2','还没有任务'),el('p','在对话里交给后台，或在蜂巢安排分工。执行进展和回执会出现在这里。'),
      action('chat','回到对话',()=>navigate('chat'),'primary'))
    zone.append(empty)
  }
  for (const [index,entries] of buckets.entries()) {
    if (!entries.length) continue
    entries.sort((a,b)=>b.item.updatedAt-a.item.updatedAt)
    const section = el('section')
    const head = el('h2',headings[index])
    head.append(el('span',entries.length))
    section.append(head)
    if (index===2) section.append(el('p','模型回复须核对内容。文件核对只验证两份副本一致。'))
    for (const {item,label,status,text,open} of entries) {
      const line = button('',open,'progress-entry')
      const copy = el('span',undefined,'progress-body')
      const revision = item.revision>1 ? ' · v'+item.revision : ''
      const time = stamp(status==='reminder'?item.readyAt:item.updatedAt)
      copy.append(el('strong',item.title))
      if (item.preview) copy.append(el('span',item.preview,'progress-preview'))
      copy.append(el('small',label+revision+' · '+time))
      const amount = status==='running' && item.progress>0 ? ' '+item.progress+'%' : ''
      const mark = el('span',text+amount,'progress-state')
      line.dataset.group = index
      line.append(icon(index===0?'alarm':index===1?'clock':'check'),copy,mark,icon('chevron'))
      section.append(line)
    }
    zone.append(section)
  }
  const position = host.scrollTop
  host.replaceChildren(zone)
  host.scrollTop = position
}
