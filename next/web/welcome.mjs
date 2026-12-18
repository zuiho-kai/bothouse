import { $, button, el } from './forms.mjs'
import { action, avatar, icon, row, stamp } from './ui.mjs'
import { channelNames } from './chat-view.mjs'
import { channelIcon } from './channels-view.mjs'
import { caption } from './town-view.mjs'

const cast = {
  claude:['橘','今天读到了什么好句子？'],
  gpt:['龙娘','有新想法了？一起把它画出来吧。'],
  deepseek:['鲸鱼娘','我浮上来啦，今天过得怎么样？'],
}

function portrait(person) {
  const img = el('img')
  img.alt = ''
  img.className = person.portrait ? 'standing '+person.framing : 'custom-face'
  img.src = person.portrait || person.avatar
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
  link.append(marks,el('span',bound.length ? '已绑定 '+bound.map(x=>channelNames[x]).join('、') : '接入即时通讯'),icon('chevron'))
  return link
}

function resume({state,person,navigate,select}) {
  const group = state.hive.groups.find(g=>!g.mirror && !g.session && g.tasks.some(t=>t.status==='waiting' || t.status==='failed'))
  const task = state.jobs.find(j=>j.status==='running' || j.status==='queued')
  const last = state.messages.findLast(m=>m.role===person.id)
  const post = state.forum[0]
  if (group) {
    const item = group.tasks.find(t=>t.status==='waiting') || group.tasks.find(t=>t.status==='failed')
    return row(group.title,item.status==='waiting'?'有分工等你决定':'分工失败，查看原因',icon('hive'),()=>navigate('group',group.id,item.id))
  }
  if (task) return row(task.title,task.kind==='reminder' ? stamp(task.readyAt) :
    task.status==='running' ? '正在执行' : '等待设备领取',icon('tasks'),()=>navigate('jobs',task.id))
  if (last) return row('继续和 '+person.name+' 聊',last.text.split('\n')[0],icon('chat'),()=>select(person.id))
  if (post) return row(post.title,post.conclusion?.status==='confirmed' ?
    post.conclusion.text : '查看论坛讨论',icon('forum'),()=>navigate('forum',post.id))
}

export function renderWelcome(ctx) {
  const {state,person,select,navigate,createTask,model} = ctx
  const now = new Date(), hour = now.getHours()
  const greeting = hour<5?'夜深了':hour<12?'早上好':hour<14?'中午好':hour<18?'下午好':'晚上好'
  const castMember = cast[person.builtin]
  const resident = state.town.residents.find(r=>r.id===person.id)
  const last = state.messages.findLast(m=>m.role===person.id)
  const bound = state.channelBindings.find(x=>x.platform===last?.channel && x.role===person.id)
  $('#today').replaceChildren(icon(hour>=6&&hour<18?'sun':'moon'),now.toLocaleDateString('zh-CN',{month:'long',day:'numeric',weekday:'long'}))
  $('#hello').replaceChildren(greeting+'，我是 ',el('span',person.name))
  $('#hostFace').src = person.avatar
  $('#hostLine').textContent = bound ? '接着聊 · 来自 '+channelNames[bound.platform] :
    resident && (resident.activity || resident.place!=='home') ? caption(resident)+' · 和我聊聊' :
      castMember?.[1] || person.hobby
  $('#meet').onclick = ()=>select(person.id)
  $('#meet').ariaLabel = '继续与'+person.name+'的对话'
  const art = $('#portrait')
  const drawing = person.portrait || person.avatar
  if (art.dataset.role!==person.id || art.querySelector('img')?.getAttribute('src')!==drawing) {
    const image = portrait(person)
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
      nearby.append(portrait(r))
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
  const display = !model.value ? '接入模型，开始自由对话' : model.value +
    (engine?.local ? ' · 本机运行' : engine?.provider==='device' ? ' · 已绑定设备' : ' · 可能消耗额度')
  details.replaceChildren(icon('layers'),el('span',display),icon('chevron'))
  const next = resume(ctx)
  $('#continuation').replaceChildren(privateChannels(ctx),...[next].filter(Boolean))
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
  const box = $('#chatSide')
  const title = el('div',undefined,'companion-photo')
  title.append(portrait(person))
  const intro = el('div',undefined,'companion-info')
  const label = cast[person.builtin]?.[0]
  intro.append(el('h2',person.name),el('p',label ? label+' · '+person.hobby : person.hobby))
  const count = state.facts[person.id]?.length || 0
  box.replaceChildren(title,intro,privateChannels(ctx),
    action('bookmark','角色记忆'+(count?' · '+count:''),()=>navigate('memory')),
    action('cup','共居空间',()=>navigate('space')),
    action('town','去小镇',()=>navigate('town')))
}
