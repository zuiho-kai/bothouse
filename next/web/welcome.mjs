import { $,button,el } from './forms.mjs'
import { action,avatar,heading,icon,row,stamp } from './ui.mjs'
import { renderVista } from './town-view.mjs'

function quick(iconName, title, subtitle, onOpen, tone) {
  const line = row(title,subtitle,icon(iconName),onOpen)
  line.classList.add('continue-row',tone)
  line.append(icon('upRight'))
  return line
}

function nextSteps({state,person,select,navigate,createTask,openChat,model}) {
  const list = $('#continuation')
  const groups = state.hive.groups
  const items = []
  const waiting = groups.find(g=>g.tasks.some(t=>['waiting','failed'].includes(t.status)))
  const g = waiting || groups[0]
  if (g) {
    const done = g.tasks.filter(t=>t.status==='done').length
    const blocker = g.tasks.find(t=>t.blocker || t.error)
    const status = g.paused ? '已暂停' : blocker ? blocker.blocker || blocker.error :
      g.tasks.length ? '已交付 ' + done + ' / ' + g.tasks.length + ' 项' : '最近的讨论'
    items.push(quick('hive',g.title,status,()=>navigate('group',g.id),waiting?'amber':'mint'))
  } else items.push(quick('hive','让不同设备上的助手一起做事',
    '建一个蜂巢群，分工、独立出方案或交叉审阅',()=>navigate('hive'),'mint'))
  const active = state.jobs.find(j=>j.status==='running' || j.status==='queued')
  if (active) items.push(quick(active.kind==='reminder'?'alarm':'queue',active.title,
    active.kind==='reminder'?stamp(active.readyAt):active.status==='running'?'正在执行':'等待设备领取',
    ()=>navigate('jobs',active.id),'lavender'))
  const post = state.forum[0]
  if (post) items.push(quick('forum',post.title,post.conclusion?.status==='confirmed'
    ? '已确认 · '+post.conclusion.text : '知识论坛 · '+post.replies.length+' 条回复',()=>navigate('forum',post.id),'amber'))
  else items.push(quick('forum','把讨论变成大家能用的知识',
    '在知识论坛确认结论，下次聊天自动查证',()=>navigate('forum'),'amber'))
  if (!active) {
    const last = state.messages.filter(m=>m.role===person.id).at(-1)
    if (last) items.push(quick('chat','继续和 '+person.name+' 聊',last.text,()=>select(person.id),'lavender'))
    else if (!model.value) items.push(quick('layers','连接聊天模型',
      '选择本机 CLI，或接入自己的 API',()=>navigate('engines'),'lavender'))
    else items.push(quick('alarm','安排下一次提醒',
      '定好时间，离开页面也会保留',()=>createTask('reminder'),'lavender'))
  }
  list.replaceChildren(heading(g || post || active || state.messages.length?'接着上次':'从这里开始'),...items)
}

const places = {home:'家里',garden:'花园',fish:'栈桥',station:'车站',cafe:'咖啡馆'}
function companions({state,person,select,navigate}) {
  const host = $('#companions')
  const links = heading('家里的伙伴', action('plus','添加',()=>$('#addRole').click(),'ghost'))
  const members = [person,...state.roles.filter(r=>r!==person)].slice(0,4)
  const nodes = members.map(member=>{
    const resident = state.town.residents.find(r=>r.id===member.id)
    const current = state.jobs.find(j=>j.role===member.id && j.status==='running')
    const note = current ? '在忙 · '+current.title :
      resident.activity?.label || ('在'+places[resident.place]+' · '+member.hobby)
    const line = row(member.name,note,avatar(member),()=>select(member.id))
    line.classList.add('roommate')
    line.append(icon('chat'))
    return line
  })
  if (state.roles.length>4) nodes.push(button('查看所有 '+state.roles.length+' 位伙伴',()=>navigate('space'),'ghost'))
  host.replaceChildren(links,...nodes)
}

export function renderWelcome(ctx) {
  const {state,person,select,navigate,createTask,model,openChat} = ctx
  const date = new Date(), hour=date.getHours()
  const greeting = hour<5?'夜深了':hour<12?'早上好':hour<14?'中午好':hour<18?'下午好':'晚上好'
  $('#today').textContent = date.toLocaleDateString('zh-CN',{month:'long',day:'numeric',weekday:'long'})
  $('#hello').textContent = greeting + '，我是 ' + person.name
  $('#hostFace').src = person.avatar
  $('#meet').onclick = ()=>select(person.id)
  const actions = [
    action('alarm','设置提醒',()=>createTask('reminder')),
    action('search','搜索',()=>navigate('search')),
    state.chatModels.length>1 ? action('share','多模型分工',()=>createTask('group')) :
      action('layers','接入模型',()=>navigate('engines')),
  ]
  $('#shortcuts').replaceChildren(...actions)
  let details = $('#active-engine')
  if (!details) {
    details = button('',()=>navigate('engines'))
    details.id = 'active-engine'
    $('#deskEntry').append(details)
  }
  const engine = state.engines?.models.find(m=>m.name===model.value)
  const display = !model.value ? '本地工具 · 未选聊天模型' : model.value +
    (engine?.local ? ' · 本机运行' : engine?.provider==='device' ? ' · 已绑定设备' : ' · 使用服务商额度')
  details.replaceChildren(icon('layers'),el('span','实际引擎　'+display),icon('chevron'))
  nextSteps(ctx)
  renderVista($('#vista'),{data:state,selected:person.id,openChat,openTown:id=>select(id,'town')})
  companions(ctx)
}
