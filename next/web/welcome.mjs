import { $, button, el } from './forms.mjs'
import { action, avatar, icon, row, stamp, time } from './ui.mjs'
import { channelNames, forumUpdate } from './chat-view.mjs'
import { channelIcon, openDemoChat } from './channels-view.mjs'
import { caption } from './town-view.mjs'
import { expression } from './portraits.mjs'

const cast = {
  claude:['橘','今天读到了什么好句子？'],
  gpt:['龙娘','有什么想法想画下来？'],
  deepseek:['鲸鱼娘','我浮上来啦，今天好吗？'],
}

function portrait(person,pose) {
  const img = el('img')
  img.alt = ''
  img.className = person.portrait ? 'standing '+person.framing : 'custom-face'
  img.src = pose && person.expressive ? expression(person.id,pose) : person.portrait || person.avatar
  return img
}

function privateChannels({ state, person, navigate }) {
  const bound = state.channelBindings.filter(x => x.role === person.id).map(x => x.platform)
  const link = button('',()=>navigate('channels'),'linked')
  const marks = el('span',undefined,'routes')
  for (const platform of (bound.length ? bound : ['onebot','telegram','discord','feishu'])) {
    const mark = channelIcon(platform)
    mark.setAttribute('aria-label',channelNames[platform])
    marks.append(mark)
  }
  const label = state.demoChatUrl && bound.includes('onebot') ? '模拟 QQ · 本机演练' :
    bound.length ? '已绑定 '+bound.map(x=>channelNames[x]).join('、') : '接入即时通讯'
  link.append(marks,el('span',label),icon('chevron'))
  return link
}

function homeChannels(ctx) {
  const {state,person,navigate} = ctx
  if (!state.demoChatUrl) return privateChannels(ctx)
  const row=el('div',undefined,'demo-entries')
  const chat=button('',()=>openDemoChat(state.demoChatUrl),'linked')
  const contact=state.roles.find(r=>r.id==='claude')
  const label=person.id===contact.id ? '打开模拟 QQ · '+contact.name : '模拟 QQ 只连 '+contact.name
  chat.append(channelIcon('onebot'),el('span',label),icon('upRight'))
  row.append(chat,action('channels','消息入口',()=>navigate('channels'),'linked'))
  return row
}

function resume({state,person,navigate,select},resident,last) {
  const group = state.hive.groups.find(g=>!g.mirror && !g.session && g.tasks.some(t=>t.status==='waiting' || t.status==='failed'))
  const task = state.jobs.find(j=>j.status==='running' || j.status==='queued')
  const post = state.forum[0]
  if (group) {
    const item = group.tasks.find(t=>t.status==='waiting') || group.tasks.find(t=>t.status==='failed')
    return row(group.title,item.status==='waiting'?'有分工等你决定':'分工失败，查看原因',icon('hive'),()=>navigate('group',group.id,item.id))
  }
  if (task) return row(task.title,task.kind==='reminder' ? stamp(task.readyAt) :
    task.status==='running' ? '正在执行' : '等待设备领取',icon('tasks'),()=>navigate('jobs',task.id))
  if (last?.trace?.mode==='town' && resident) {
    const trip = resident.activity
    const event = state.town.journal.find(e=>e.participants.includes(person.id) && e.at>=last.at &&
      ['return','reel','home','meet'].includes(e.action))
    const detail = trip ? '预计 '+time(trip.dueAt)+' 到家' :
      event ? time(event.at)+' · '+event.text : '查看小镇手记'
    return row(person.name+' · '+caption(resident),detail,icon('town'),()=>select(person.id,'town'))
  }
  const update = forumUpdate(last,state.forum)
  if (update) return row('上次回答的依据有变',update.note,icon('forum'),()=>navigate('forum',update.id))
  if (last) return row('继续和 '+person.name+' 聊',stamp(last.at)+' · '+last.text.split('\n')[0],icon('chat'),()=>select(person.id))
  if (post) return row(post.title,post.conclusion?.status==='confirmed' ?
    post.conclusion.text : '查看论坛讨论',icon('forum'),()=>navigate('forum',post.id))
}

// Only the latest conversation event can put a receipt next to a resident.
// The note links to existing data and never starts a model or writes to chat.
function activity({state,person,navigate,pending,select},resident,last) {
  if (pending.has(person.id)) return {pose:'think',note:'正在回复你',open:()=>select(person.id)}
  const task = state.jobs.find(j=>j.role===person.id && j.status==='running')
  if (task) return {pose:'think',note:'正在处理 · '+task.title,open:()=>navigate('jobs',task.id)}
  const result = last?.task && state.jobs.find(j=>j.id===last.task.id && j.revision===last.task.revision)
  if (result?.status==='done') return {pose:'happy',note:'有回执了 · '+result.title,open:()=>navigate('jobs',result.id)}
  if (last?.delivered) return {pose:'happy',note:'收到了协作回复，来核对一下？',open:()=>navigate('group',last.group)}
  return {note:resident && caption(resident),open:()=>navigate('town')}
}

function modelChoice({model,state,navigate}) {
  const choice = model.parentElement
  let connect = $('#connect-model')
  if (!connect) {
    connect = action('layers','接入模型',()=>navigate('engines'))
    connect.id = 'connect-model'
    connect.title = '当前仅使用本地工具，前往模型与设备'
    choice.after(connect)
  }
  choice.hidden = !state.chatModels.length
  connect.hidden = !choice.hidden
}

export function renderWelcome(ctx) {
  const {state,person,select,navigate,createTask,model} = ctx
  modelChoice(ctx)
  const now = new Date(), hour = now.getHours()
  const greeting = hour<5?'夜深了':hour<12?'早上好':hour<14?'中午好':hour<18?'下午好':'晚上好'
  const castMember = cast[person.builtin]
  const resident = state.town.residents.find(r=>r.id===person.id)
  const last = state.messages.findLast(m=>m.role===person.id)
  const {pose,note,open} = activity(ctx,resident,last)
  const bound = state.channelBindings.find(x=>x.platform===last?.channel && x.role===person.id)
  $('#today').replaceChildren(icon(hour>=6&&hour<18?'sun':'moon'),now.toLocaleDateString('zh-CN',{month:'long',day:'numeric',weekday:'long'}))
  $('#hello').replaceChildren(greeting+'，我是 ',el('span',person.name))
  $('#hostFace').src = person.avatar
  const source = state.demoChatUrl && bound?.platform==='onebot' ? '模拟 QQ' : channelNames[bound?.platform]
  $('#hostLine').textContent = pose ? note : source ? '接着聊 · 来自 '+source : castMember?.[1] || person.hobby
  $('#meet').onclick = pose ? open : ()=>select(person.id)
  $('#meet').ariaLabel = pose ? note : '继续与'+person.name+'的对话'
  const place = $('#home .visit')
  const where = resident?.activity?.action==='travel' ? '正前往'+resident.activity.destination : resident && caption(resident)
  place.replaceChildren(icon('town'),el('span',where?person.name+' · '+where:'去小镇'),icon('upRight'))
  place.title='去小镇'
  place.ariaLabel='去小镇'
  const art = $('#portrait')
  const drawing = pose && person.expressive ? expression(person.id,pose) : person.portrait || person.avatar
  if (art.dataset.role!==person.id || art.querySelector('img')?.getAttribute('src')!==drawing) {
    const image = portrait(person,pose)
    const talk = button('',()=>select(person.id),'talk-to-resident')
    talk.ariaLabel = '和'+person.name+'聊聊'
    talk.append(image)
    art.replaceChildren(talk)
    delete art.dataset.group
    art.dataset.role=person.id
  }
  const neighbors = state.roles.filter(r=>r.id!==person.id && r.framing==='full' &&
    state.town.residents.find(local=>local.id===r.id)?.place==='home').slice(0,2)
  const others = person.framing==='full' && resident?.place==='home' ? neighbors : []
  const group = others.map(r=>r.id+r.portrait).join(' ')
  if (art.dataset.group!==group) {
    for (const node of art.querySelectorAll('.neighbor')) node.remove()
    for (const r of others) {
      const nearby = button('',()=>select(r.id,'home'),'neighbor')
      nearby.title = nearby.ariaLabel = '选择'+r.name
      const bystander = portrait(r)
      bystander.src='/art/'+r.id+'-walk.webp'
      nearby.append(bystander)
      art.append(nearby)
    }
    art.dataset.group=group
  }
  $('#shortcuts').replaceChildren(
    action('alarm','设置提醒',()=>createTask('reminder')),
    action('search','搜索',()=>navigate('search')),
    state.chatModels.length>1 ? action('share','多模型分工',()=>createTask('group')) :
      action('hive','蜂巢协作',()=>navigate('hive')),
  )
  let details = $('#active-engine')
  if (!details) {
    details = button('',()=>navigate('engines'))
    details.id = 'active-engine'
    $('#deskEntry').append(details)
  }
  const engine = state.engines?.models.find(m=>m.name===model.value)
  const display = !model.value ? '本地工具 · 不调用聊天模型' : engine?.local ?
    '角色 '+person.name+' · 由本机 '+model.value+' 回复' :
    engine?.provider==='device' ? '连接的设备回复，可能消耗额度' : '调用此模型可能消耗额度'
  details.title = model.value || '模型与设备'
  details.replaceChildren(icon('layers'),el('span',display),icon('chevron'))
  const next = resume(ctx,resident,last)
  $('#continuation').replaceChildren(homeChannels(ctx),...[next].filter(Boolean))
  const roster = $('#companions')
  const members = state.roles.slice(0,4)
  if (!members.includes(person)) members[members.length-1]=person
  const buttons = members.map(r => {
    const entry = button('',()=>select(r.id,'home'),'resident')
    entry.ariaLabel = '切换到 '+r.name
    entry.ariaPressed = String(r.id===person.id)
    entry.append(avatar(r),el('span',r.name))
    entry.title = r.name
    return entry
  })
  const more = button('',()=>navigate('space'),'members')
  more.title = more.ariaLabel = '管理角色与共居空间'
  more.append(icon('grid'))
  roster.replaceChildren(...buttons,more)
}

export function renderChatSide(ctx) {
  const {person,state,navigate} = ctx
  modelChoice(ctx)
  const box = $('#chatSide')
  const title = el('div',undefined,'companion-photo')
  const last = state.messages.findLast(m=>m.role===person.id)
  const {pose} = activity(ctx,null,last)
  title.append(portrait(person,pose))
  const intro = el('div',undefined,'companion-info')
  const label = cast[person.builtin]?.[0]
  intro.append(el('h2',person.name),el('p',label ? label+' · '+person.hobby : person.hobby))
  const count = state.facts[person.id]?.length || 0
  box.replaceChildren(title,intro,privateChannels(ctx),
    action('bookmark','角色记忆'+(count?' · '+count:''),()=>navigate('memory')),
    action('cup','共居空间',()=>navigate('space')),
    action('town','去小镇',()=>navigate('town')))
}
