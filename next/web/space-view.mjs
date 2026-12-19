import { $, el, button, field, form, invite, modelCost, options, request } from './forms.mjs'
import { action, avatar, copy, heading, icon, row, stamp, toast } from './ui.mjs'
import { ongoing, taskRow } from './work-view.mjs'
import { discussion, gatherForm } from './gather-view.mjs'
import { channelNames } from './chat-view.mjs'
import { caption } from './town-view.mjs'

let light = 'auto'
export function lightStudio(scene) {
  const hour = new Date().getHours()
  const day = light==='auto' ? hour>=6 && hour<18 : light==='day'
  const image = scene.querySelector(':scope > img')
  const source = day ? '/art/day.webp' : '/art/studio.webp'
  if (image.getAttribute('src')===source) return
  scene.classList.toggle('night',!day)
  image.src = source
  image.alt = (day ? '白天' : '夜晚') + '的书房连着客厅和窗边的休息区'
}

function activeJobs(state) {
  return state.jobs.filter(j => ongoing(j) && j.kind!=='reminder')
    .sort((a,b)=>Number(b.status==='running')-Number(a.status==='running'))
}
function headline(job) {
  return job.status === 'running' ? '执行中' : '等待领取'
}
export function showCompanions(host,{state,select,navigate}) {
  const busy = activeJobs(state)
  const compact = state.jobs.length || state.documents.length
  const roster = el('div',undefined,compact?'companion-list compact':'companion-list')
  const codes = new Set([...busy.map(j=>j.role), ...state.alerts.toReversed().map(a=>a.role),
    ...state.events.flatMap(e=>e.participants), ...state.roles.map(r=>r.id)])
  for (const id of [...codes].slice(0,compact?4:3)) {
    const r = state.roles.find(person => person.id===id)
    const job = busy.find(t=>t.role===id)
    const label = job ? headline(job) + ' · ' + job.title : compact ? r.hobby : r.description
    const item = row(r.name,label,avatar(r),()=>select(r.id))
    item.append(icon('chat'))
    roster.append(item)
  }
  host.replaceChildren(heading('家里的伙伴',action('house','共居空间',()=>navigate('space'),'ghost')),roster)
}

export function showSpace(page, ctx) {
  const { state, person, navigate, select, refresh } = ctx
  const last = page.querySelector('.residents')
  const position = last?.scrollTop || 0
  const prior = last?.querySelector('[aria-pressed="true"]')?.dataset.role
  const busy = activeJobs(state)
  const notes = () => invite(state,person.id,async () => { await refresh(); toast('已加入共同记录') })
  const occupants = el('div',undefined,'residents')
  const town = new Map(state.town.residents.map(r=>[r.id,r]))
  const outings = el('div',undefined,'room-outings')
  for (const r of state.roles) {
    const resident = town.get(r.id)
    const location = caption(resident)
    const task = busy.find(job=>job.role===r.id)
    const latest = state.events.find(e=>e.participants.includes(r.id))
    let detail = location
    if (task) detail += ' · ' + headline(task) + ' · ' + task.title
    else if (resident.place==='home') detail += latest ? ' · 上次 · ' + latest.text : ' · 日常 · ' + r.hobby
    const item = row(r.name,detail,avatar(r),()=>select(r.id,'space'))
    item.dataset.role = r.id
    item.setAttribute('aria-pressed',String(person.id===r.id))
    item.append(icon('chevron'))
    occupants.append(item)
    if (resident.place!=='home') {
      const entry = el('div',undefined,'room-outing')
      const chat = row(r.name,location,avatar(r),()=>select(r.id))
      chat.setAttribute('aria-label','和' + r.name + '对话')
      chat.title = r.name + ' · ' + location
      chat.append(icon('chat'))
      const visit = action('town','前往小镇',()=>select(r.id,'town'))
      visit.setAttribute('aria-label','前往小镇查看' + r.name)
      entry.append(chat,visit)
      outings.append(entry)
    }
  }
  const desk = () => {
    if (!state.jobs.length) return ctx.createTask()
    navigate('jobs', (busy[0] || state.jobs[0]).id)
  }
  const scene = el('div',undefined,'studio')
  const mode = el('select',undefined,'room-light')
  mode.setAttribute('aria-label','房间光线')
  options(mode,[['auto','随时间'],['day','日景'],['night','夜景']])
  mode.value = light
  mode.onchange = () => { light = mode.value; lightStudio(scene) }
  scene.append(el('img'),mode)
  lightStudio(scene)
  // Keep the three illustrated residents in their places, including in older households.
  const figures = ['claude','gpt','deepseek']
  const seats = figures.map(id=>state.roles.find(r=>r.id===id)).filter(Boolean)
  const guests = state.roles.filter(r=>!figures.includes(r.id) && town.get(r.id).place==='home')
  const visible = guests.slice(seats.length-4)
  if (guests.includes(person) && !visible.includes(person)) visible[0] = person
  for (const [i,r] of [...seats,...visible].entries()) {
    if (town.get(r.id).place!=='home') continue
    const spot = button('',()=>select(r.id),'seat room-seat place-'+i)
    spot.setAttribute('aria-label','和' + r.name + '对话')
    spot.title = r.name
    const figure = el('img')
    figure.alt = ''
    figure.draggable = false
    if (figures.includes(r.id)) figure.src = '/art/'+r.id+'-walk.webp'
    else {
      spot.classList.add('guest')
      figure.src = r.avatar
    }
    spot.append(figure,el('span',r.name))
    if (busy.some(j=>j.role===r.id)) spot.classList.add('busy')
    scene.append(spot)
  }
  const leaveDrink = async () => {
    const event = await request('tea',{role:person.id})
    await refresh()
    toast(event.text)
  }
  const cup = state.events.find(e=>e.kind==='tea' || e.kind==='routine')
  const drink = action('cup',cup ? '饮品' : '留一杯',cup ? ()=>{
    form('留在桌上的饮品','关闭').append(el('p',cup.text),el('small',stamp(cup.at)))
  } : leaveDrink,'room-action cup')
  drink.title = cup ? '查看桌上的饮品' : '给'+person.name+'留一杯饮品'
  drink.setAttribute('aria-label',drink.title)
  const place = busy[0] ? headline(busy[0]) : state.jobs.length ? '任务记录' : '安排任务'
  const laptop = action('laptop',place,desk,'room-action desk')
  laptop.title = place
  laptop.setAttribute('aria-label',place)
  scene.append(drink,laptop)
  const aside = el('aside',undefined,'people-list')
  const portrait = el('div',undefined,'profile')
  const buttons = el('div',undefined,'controls')
  buttons.append(action('chat','对话',()=>select(person.id),'primary'),
    action('edit','编辑',()=>ctx.editRole(person)),
    action('cup','留一杯饮品',leaveDrink))
  portrait.append(heading(person.name),el('p',person.description),buttons)
  aside.append(heading('角色',action('plus','添加角色',()=>ctx.editRole(),'ghost')),occupants,portrait)
  if (!state.roles.some(r=>r.id==='claude')) aside.append(action('plus','添加三位预设伙伴',async()=>{
    const added = await request('presets',{})
    await refresh()
    toast(added.length?'已加入 '+added.map(r=>r.name).join('、'):'已跳过同名住户')
  }))
  if (busy.length) aside.append(taskRow(busy[0],desk))
  const design = el('div',undefined,'space-layout')
  const room = el('div',undefined,'room-stage')
  room.append(scene)
  if (outings.childElementCount) room.append(el('h3','外出中'),outings)
  design.append(room,aside)
  const log = el('div',undefined,'activity')
  const actions = el('div',undefined,'controls')
  actions.append(action('plus','新建共同记录',notes))
  if (state.chatModels.length) actions.append(action('chat','一起聊',()=>gatherForm(ctx),'primary'))
  log.append(heading('活动记录',actions))
  const rounds = Map.groupBy(state.jobs.filter(j=>j.round),j=>j.round)
  const entries = [
    ...state.events.map(e=>({at:e.at,event:e})),
    ...state.jobs.filter(j=>!j.round).map(job=>({at:job.updatedAt,job})),
    ...[...rounds.values()].map(jobs=>({at:jobs[0].updatedAt,round:jobs})),
  ].sort((a,b)=>b.at-a.at).slice(0,24)
  if (!entries.length) log.append(el('p','选择几位角色留下一段共同记录。以后问起这段经历，只有参与记录的角色能查到。','subtle'))
  for (const {event,job,round} of entries) {
    if (round) { log.append(discussion(ctx,round)); continue }
    if (job) { log.append(taskRow(job,()=>navigate('jobs',job.id))); continue }
    const people = event.participants.map(id=>state.roles.find(r=>r.id===id))
    const names = people.map(p=>p.name).join('、')
    const entry = row(event.text,names + ' · ' + stamp(event.at),avatar(people[0]),()=>{
      const box = form('活动记录','关闭')
      box.append(el('small',stamp(event.at) + ' · ' + names),el('pre',event.text))
      for (const p of people) box.append(action('chat','和' + p.name + '对话',()=>{
        $('#sheet').close()
        select(p.id)
      }))
    })
    log.append(entry)
  }
  page.replaceChildren(design,log)
  occupants.scrollTop = position
  if (person.id!==prior) {
    const current = occupants.querySelector('[aria-pressed="true"]')
    const top = current.getBoundingClientRect().top - occupants.getBoundingClientRect().top
    if (top<0 || top+current.offsetHeight>occupants.clientHeight)
      occupants.scrollTop += top - (occupants.clientHeight-current.offsetHeight)/2
  }
}

// Direct and ordinary modes share the same model value. Their positions can
// change while the settings dialog is open, including after a disconnection.
export function restoreModel(model, previous) {
  const match = [...model.options].find(item =>
    item.value === previous.value && item.dataset.direct === previous.dataset.direct)
  model.selectedIndex = match?.index ?? 0
  if (!match) toast(previous.value + ' 已不可用，已切换到本地工具。')
}

export function connectionPanel(ctx) {
  const {state,person,model} = ctx
  const box = form('连接与设置','完成',()=>{
    if (!choice) return
    const before = model.selectedIndex
    restoreModel(model, choice.selectedOptions[0])
    if (before !== model.selectedIndex) model.onchange()
  })
  let choice
  if (state.chatModels.length) {
    choice = field('当前页面的聊天模型','select')
    choice.replaceChildren(...[...model.options].map(entry=>entry.cloneNode(true)))
    choice.selectedIndex = model.selectedIndex
    box.append(el('p','本地工具可设置提醒和查资料。直达只发送本条原文，不带人设或记忆。刷新页面会恢复默认选择。'))
    const price = el('p')
    price.setAttribute('role','status')
    box.append(price)
    choice.onchange = () => {
      price.textContent = choice.value ? modelCost(state,[choice.value]) : '本地工具不调用聊天模型。'
    }
    choice.onchange()
  } else box.append(el('p','目前只能使用本地工具。要自由聊天或邀请多位角色一起聊，请先接入模型。'))
  if (!state.localAI) box.append(el('h3','接入本机 AI'),el('p','Windows x64 可在停止当前服务后双击 next/Start-Duo.cmd（双模型，首次约 784 MB）或 Start-Local-AI.cmd（单模型，首次约 519 MB）。两者共用一个独立的个人资料库。'))
  box.append(el('h3','个人空间 · ' + state.owner))
  const line = (name,info) => {
    const p = el('div',undefined,'setting')
    p.append(el('strong',name),el('span',info))
    box.append(p)
  }
  line('当前角色',person.name)
  const channels = state.channelBindings.filter(b=>b.role===person.id).map(b=>channelNames[b.platform])
  line('私聊渠道',channels.join('、') || '未绑定')
  box.append(action('upRight','管理私聊渠道',()=>{
    $('#sheet').close()
    ctx.navigate('channels')
  }))
  line('角色绑定 ID',person.id)
  line('默认模型',state.defaultModel || '本地工具，不调用模型')
  line('网络查证',({off:'未开启',manual:'仅用 /搜索 手动查询',auto:'时效问题会自动发送至搜索服务'})[state.knowledge.search])
  for (const device of state.devices) {
    box.append(el('h3',device.name + (device.id==='local' ? ' · 本机' : ' · 已配置')))
    line('模型',device.models.join('、') || '未配置')
    line('可用操作',['查看目录',...device.actions].join('、'))
  }
  box.append(el('p','这里列的是配置。设备实际领取任务后，任务页才会显示执行中。'))
  const launch = 'node next/start.mjs --config house.json'
  box.append(el('h3','更多模型、私聊和设备'),el('p','在 next/README.md 查看配置示例。使用自己的配置文件重新启动服务。'),el('pre',launch),action('copy','复制启动命令',()=>copy(launch)))
  if (state.requiresLogin) box.append(button('退出账号',async()=>{await request('logout',{});location.reload()},'danger'))
}
