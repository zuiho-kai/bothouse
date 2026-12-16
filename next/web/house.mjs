import { $, button, el, request, options, login, assignment, stage, factForm } from './forms.mjs'
import { roleForm } from './resident-form.mjs'
import { action, avatar, icon, toast } from './ui.mjs'
import { createStatePoll } from './state.mjs'
import { greeting, renderChat } from './chat-view.mjs'
import { ongoing, recentTasks, showTasks } from './work-view.mjs'
import { documentForm, recentDocuments, showLibrary } from './library-view.mjs'
import { connectionPanel, lightStudio, showSpace, showCompanions } from './space-view.mjs'

const pollState = createStatePoll()
const pages = { home:'工作台', jobs:'任务', library:'知识库', memory:'角色记忆', space:'共居空间', chat:'对话' }
const drafts = new Map(), pending = new Map(), unread = new Set()
const editor = $('#text'), model = $('#model'), actor = $('#actor')
let selected = 'xia', screen = 'home', state, serial = 0, locked = false
const person = () => state.roles.find(r=>r.id===selected)
function context() {
  return {state, person:person(), select, navigate, createTask, refresh, pending, send, editRole, model,
    id:location.hash.split('/')[1]}
}
function navigate(name,id) {
  const hash = '#' + name + (id ? '/' + id : '')
  if (location.hash !== hash) history.pushState(null,'',hash)
  openRoute()
}
function openRoute() {
  if (!state) return
  const [name,id] = location.hash.slice(1).split('/')
  if (name === 'chat' && id && id !== selected && state.roles.some(r=>r.id===id))
    return select(id, 'chat', false)
  screen = Object.hasOwn(pages,name) ? name : 'home'
  $('#page').replaceChildren()
  if (screen === 'chat') unread.delete(selected)
  $('#main').classList.remove('show-menu')
  $('#surface').scrollTop = 0
  render(true)
}
window.onhashchange = openRoute
async function select(id,view='chat',changeLocation=true) {
  if (!state || !state.roles.some(r=>r.id===id)) return
  if (selected !== id) {
    drafts.set(selected,editor.value)
    selected = id
    editor.value = drafts.get(id) || ''
    await refresh(true)
    if (selected !== id) return
  } else if (view==='memory') await refresh(true)
  if (changeLocation) navigate(view,view==='chat' ? id : undefined)
  else openRoute()
  if (view==='chat' && matchMedia('(min-width:800px)').matches) editor.focus()
}
function renderRoles() {
  const list = $('#roles'), filter = $('#roleSearch').value.trim().toLowerCase()
  const rows = []
  for (const member of state.roles) {
    if (!member.name.toLowerCase().includes(filter)) continue
    const item = button('',()=>select(member.id))
    const current = screen==='chat' && selected===member.id
    item.setAttribute('aria-pressed',String(current))
    item.classList.toggle('unread',unread.has(member.id))
    item.title = member.name
    item.append(avatar(member),el('span',member.name))
    if (pending.has(member.id) || state.jobs.some(j=>j.role===member.id && j.status==='running'))
      item.append(el('small','执行中'))
    rows.push(item)
  }
  list.replaceChildren(...rows)
  if (!rows.length) list.append(el('small','没有匹配的角色'))
  for (const link of $('#navigation').children) {
    if (link.hash==='#'+(screen==='memory'?'library':screen)) link.setAttribute('aria-current','page')
    else link.removeAttribute('aria-current')
  }
}
function availableModels() {
  options(model,[['','本地工具'],...state.chatModels.map(m=>[m,m])])
  for (const name of state.chatModels) {
    const entry = new Option(name + ' · 直达', name)
    entry.dataset.direct = 'true'
    model.add(entry)
  }
  model.value = state.defaultModel
}
function inputState() {
  const direct = model.selectedOptions[0]?.dataset.direct
  editor.placeholder = direct ? '直达模式，只把这条原文发给模型' : model.value
    ? '发消息给' + person().name + '，或输入 / 查看操作'
    : '试试“半小时后提醒我回电话”，或选择模型开始聊天'
  $('.submit').disabled = !editor.value.trim() || pending.has(selected)
  $('#suggest').hidden = editor.value !== '/' || direct
  $('#suggest').replaceChildren()
  if (!$('#suggest').hidden) {
    for (const [cmd,label] of [['/进度','查看进度'],['/资料 ','查询原文'],['/记住 ','保存约定'],['/查 ','查找约定'],['/小屋','查看共同记录'],['/帮助','所有操作']]) {
      $('#suggest').append(button(cmd+'  '+label,()=>{editor.value=cmd; inputState();editor.focus()}))
    }
  }
}
function render(force=false,previous) {
  const ctx = context(), who = ctx.person
  const zone = screen==='home' || screen==='chat'
  $('#home').hidden = screen!=='home'
  $('#chat').hidden = screen!=='chat'
  $('#page').hidden = zone
  $('#composer').hidden = !zone
  const title = screen==='chat'?who.name:pages[screen]
  document.title = title + ' · BotHouse'
  $('#screenTitle').textContent = title
  $('#subtitle').textContent = screen==='chat' ? (model.value || '本地工具') : ''
  const count = state.jobs.filter(ongoing).length
  $('#active').textContent = count || ''
  renderRoles()
  if (zone) {
    const slot = screen==='home' ? $('#deskEntry') : $('#chatEntry')
    if ($('#composer').parentElement !== slot) slot.append($('#composer'))
    if (!previous || state.roles.some((r,i)=>r.name!==previous.roles[i]?.name))
      options(actor,state.roles.map(r=>[r.id,r.name]))
    actor.value = who.id
    $('#currentAvatar').src = who.avatar
    inputState()
    if (screen==='chat') renderChat(ctx,force)
    else {
      greeting(ctx)
      const controls = [
        action('alarm','设置提醒',()=>createTask('reminder')),
        action('upload','导入资料',()=>documentForm(ctx,null,true)),
        action('bookmark','记住一件事',()=>factForm(who.id,null,null,async()=>select(who.id,'memory'))),
      ]
      if (state.chatModels.length > 1) controls.push(action('share','多模型分工',()=>createTask('group')))
      else if (state.defaultModel) controls.push(action('queue','新建任务',()=>createTask()))
      else controls.push(action('settings',state.chatModels.length ? '选择模型' : '接入模型',()=>connectionPanel(ctx)))
      $('#shortcuts').replaceChildren(...controls)
      showCompanions($('#companions'),ctx)
      $('#recentJobs').parentElement.hidden = !state.jobs.length
      $('#recentDocs').parentElement.hidden = !state.documents.length
      $('.overview').hidden = !state.jobs.length && !state.documents.length
      if (state.jobs.length) recentTasks($('#recentJobs'),ctx)
      if (state.documents.length) recentDocuments($('#recentDocs'),ctx)
    }
  } else if (screen==='jobs') showTasks($('#page'),ctx)
  else if (screen==='space') showSpace($('#page'),ctx)
  else {
    const key = screen==='memory' ? 'facts' : 'documents'
    if (force || !previous || JSON.stringify(state[key]) !== JSON.stringify(previous[key]))
      showLibrary($('#page'),ctx,screen==='memory')
  }
}

function connection(online) {
  const label = $('#connection')
  label.classList.toggle('offline',!online)
  label.textContent = online ? '服务已连接' : '正在重连'
}
async function refresh(force=false) {
  const id = ++serial
  const {status,data} = await pollState(selected)
  if (id!==serial) return
  if (status===404 && selected!=='xia') { selected='xia'; return refresh(true) }
  if (status===401) {
    locked=true
    $('#main').hidden=true
    $('#startup').hidden=true
    login()
    return
  }
  if (status!==304 && !data) throw new Error('未能连接服务')
  connection(true)
  if (status===304) {
    if (screen==='space') lightStudio($('.studio'))
    return
  }
  const before = state
  if (before && before.owner!==data.owner) return location.reload()
  state=data
  if (!before) {
    availableModels()
    $('#userInitial').textContent = state.owner==='me' ? '我' : state.owner.slice(0,1).toUpperCase()
    $('#identity').append(el('strong',state.owner==='me'?'个人空间':state.owner),el('small','连接与设置'))
    $('#main').hidden = false
    $('#startup').hidden = true
    return openRoute()
  }
  const last = before.alerts.at(-1)?.id || 0
  if (screen!=='space') {
    const completed = state.jobs.find(j=>j.round && j.status==='done' &&
      !before.jobs.some(prev=>prev.id===j.id && prev.status==='done'))
    if (completed && !state.jobs.some(j=>j.round===completed.round && ongoing(j)))
      toast('共居空间有新回复，点「共居空间」查看。')
  }
  for (const item of state.alerts) {
    if (item.id <= last) continue
    if (item.role!==selected || screen!=='chat') unread.add(item.role)
    if (item.from==='notice' && (screen!=='chat' || item.role!==selected)) {
      const name = state.roles.find(r=>r.id===item.role).name
      toast(name + ' · ' + item.text.split('\n')[0].slice(0,56))
    }
  }
  render(force,before)
}
async function send(text,local=false) {
  const role = selected
  if (!text.trim() || pending.has(role)) return
  const target = local ? '' : model.value
  const direct = !local && !!model.selectedOptions[0]?.dataset.direct
  if (!local) editor.value=''
  pending.set(role,{text,at:Date.now(),after:state.messages.at(-1)?.id || 0})
  navigate('chat',role)
  try {
    await request('chat',{role,text,model:target,direct})
  } catch(error) {
    if (role===selected && !editor.value) editor.value=text
    else if (!drafts.get(role)) drafts.set(role,text)
    toast('发送失败，已保留草稿。' + error.message)
  } finally {
    pending.delete(role)
    if (role===selected && screen==='chat') render(true)
    await refresh()
  }
}
async function createTask(kind,actionName) {
  const target = model.value
  const role = selected
  const local = state.devices.find(d=>d.id==='local')
  const [device,key] = target && !local.models.includes(target) ? target.split('/') : ['local',target]
  const draft = ['chat','home'].includes(screen) ? editor.value : ''
  const text = draft.trim()
  let reminder = {}
  if ((!kind || kind==='reminder') && text.includes('提醒')) {
    try { reminder = await request('reminder-preview',{text}) }
    catch(error) { reminder.notice=error.message }
    if (selected !== role || editor.value !== draft) return
    if (reminder.readyAt || reminder.notice) kind = 'reminder'
  }
  if (!kind && ['盘点工作目录','/盘点'].includes(text)) kind = 'inventory'
  if (!kind && local.actions.includes(text)) {
    kind = 'action'
    actionName = text
  }
  kind ||= target && !text.includes('提醒') ? 'model' : ''
  assignment(state,role,async () => {
    if (text && editor.value===draft) editor.value=''
    await refresh()
    navigate('jobs')
  },{kind,action:actionName,text,device:kind==='model'?device:'local',model:key,...reminder})
}

$('#composer').onsubmit = e => { e.preventDefault();send(editor.value) }
editor.oninput = inputState
editor.onkeydown = e => {
  if (e.key==='Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault();$('#composer').requestSubmit() }
  if (e.key==='Escape') $('#suggest').hidden=true
}
actor.onchange = () => select(actor.value,screen)
model.onchange = () => {
  inputState()
  if (screen==='chat') $('#subtitle').textContent=model.value || '本地工具'
  if (model.value) toast(state.localAI ? model.value + ' 在本机运行，不使用账号额度。' : '将使用所选模型，可能消耗账号额度。')
}
$('#assign').onclick=()=>createTask()
$('#attach').onclick=()=>documentForm(context(),null,true)
function editRole(resident) {
  const inSpace = screen==='space'
  roleForm(async r=>{
    await refresh()
    await select(r.id,inSpace?'space':'chat')
    toast(r.name + (resident ? '的设定已更新' : '已加入共居空间'))
  },resident,inSpace)
}
$('#addRole').onclick=()=>editRole()
$('#findRole').onclick=()=>{
  const input=$('#roleSearch')
  input.hidden=!input.hidden
  input.value=''
  renderRoles()
  if (!input.hidden) input.focus()
}
$('#roleSearch').oninput=renderRoles
$('#openPet').onclick=()=>window.open('/pet?role='+encodeURIComponent(selected),'bothouse-pet','popup,width=384,height=594')
$('#openStage').onclick=()=>stage(state.stageId,state.roles,selected)
$('#settingsButton').onclick=()=>connectionPanel(context())
$('#openMenu').onclick=()=>$('#main').classList.add('show-menu')
$('#scrim').onclick=()=>$('#main').classList.remove('show-menu')
$('#sidebar').onclick=e=>{ if (e.target.closest('a')) $('#main').classList.remove('show-menu') }
document.addEventListener('keydown',e=>{
  if (e.key==='Escape') $('#main').classList.remove('show-menu')
})
window.addEventListener('unhandledrejection',e=>toast(e.reason.message))
async function poll() {
  if (locked) return
  try { await refresh() }
  catch {
    connection(false)
    if (!state) $('#startup').textContent='暂时连不上 BotHouse，正在重试…'
  }
  if (!locked) setTimeout(poll,document.hidden?6000:1700)
}
poll()
