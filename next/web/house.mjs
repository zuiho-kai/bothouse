import { $, button, el, request, options, login, assignment, stage } from './forms.mjs'
import { roleForm } from './resident-form.mjs'
import { avatar, toast } from './ui.mjs'
import { createStatePoll } from './state.mjs'
import { renderChat } from './chat-view.mjs'
import { ongoing, showTasks } from './work-view.mjs'
import { documentForm, showLibrary } from './library-view.mjs'
import { connectionPanel, lightStudio, restoreModel, showSpace } from './space-view.mjs'
import { renderWelcome, renderChatSide } from './welcome.mjs'
import { renderChannels } from './channels-view.mjs'
import { setupAppearance } from './appearance.mjs'
import { createPortraits } from './portraits.mjs'
import { renderTown } from './town-view.mjs'
import { renderSearch } from './search-view.mjs'
import { renderForum } from './forum-view.mjs'
import { renderHive, splitOriginal } from './hive-view.mjs'
import { renderGroup } from './group-view.mjs'
import { renderProgress, progressBadge } from './progress-view.mjs'
import { renderSettings } from './settings.mjs'

const pollState = createStatePoll()
const pages = {home:'我的小屋',channels:'消息入口',progress:'进度',jobs:'后台任务',library:'资料与记忆',memory:'角色记忆',space:'共居空间',chat:'对话',
  hive:'蜂巢',group:'协作群',town:'小镇',forum:'知识论坛',search:'搜索',engines:'模型与设备',links:'模型与设备',external:'模型与设备'}
const drafts = new Map(), pending = new Map(), failed = new Map(), unread = new Set()
const editor = $('#text'), model = $('#model'), actor = $('#actor')
const questions = new Map()
let selected, switching, screen = 'home', state, serial = 0, locked = false, draft, arriving, loadedView
const portraits = createPortraits(()=>{
  if (!state) return
  state.roles = state.residents = portraits.apply(state.roles)
  render()
})
function requestedView() {
  const [name,id] = location.hash.slice(1).split('/')
  if (name==='group' && /^[\w.-]{1,256}$/.test(id || '')) return 'group/'+id
  return ['forum','hive','links','progress'].includes(name) ? name : 'desk'
}
const person = () => state.roles.find(r=>r.id===selected)
function context() {
  const [,id,task] = location.hash.split('/')
  let taskId
  if (task && location.hash.startsWith('#group/')) {
    try { taskId = decodeURIComponent(task) } catch { if(arriving) toast('任务链接不完整，已打开协作群。') }
  }
  return {state, person:person(), select, navigate, createTask, splitWork, refresh, pending, failed, send, editRole, model, share, openChat,
    id, taskId}
}
async function mutate(action, payload) {
  const result = await request(action,payload)
  await refresh(true)
  // Only an explicit default change in this tab may replace its selection.
  if (action==='engine' && (payload.op==='default' || payload.makeDefault)) {
    model.value = result.defaultModel
    model.onchange()
  }
  return result
}
function share({title='',body='',source=''}) {
  draft = {title:title.slice(0,120),body:body.length>4000?body.slice(0,3992)+'\n（节选）':body,source:source.slice(0,500)}
  navigate('forum')
}
async function openChat(id,text) {
  if (!await select(id) || id!==selected || screen!=='chat') return
  if (text) {
    if (editor.value.trim() && text!==editor.value.trim()) questions.set(id,text)
    else {
      questions.delete(id)
      editor.value=text
    }
    inputState()
    editor.focus()
  }
}
$('#cancelQuestion').onclick=()=>{
  questions.delete(selected)
  inputState()
}
$('#addQuestion').onclick=()=>{
  editor.value=[editor.value,questions.get(selected)].filter(Boolean).join('\n')
  questions.delete(selected)
  inputState()
  editor.focus()
}
$('#sendQuestion').onclick=()=>{
  const text=questions.get(selected)
  questions.delete(selected)
  send(text,false,true)
}
async function openAgent(id,text) {
  const agent = state.hive.agents.find(a=>a.id===id)
  const group = agent.kind==='inventory'
    ? state.hive.groups.find(g=>g.members.length===1 && g.members[0]===id && g.mode==='chat' && !g.session)
      || await updateGroup({op:'create',members:[id],title:agent.name+' · '+state.hive.devices.find(d=>d.id===agent.device).name})
    : await updateGroup({op:'session',agentId:id})
  if (text) await updateGroup({op:'message',id:group.id,to:id,private:true,text})
  navigate('group',group.id)
}
function updateGroup(payload) {
  return mutate('hive',{role:selected,requestId:crypto.randomUUID(),...payload})
}
function navigate(name,id,taskId) {
  const hash = '#' + name + (id ? '/' + id : '') + (taskId ? '/' + encodeURIComponent(taskId) : '')
  if (location.hash !== hash) {
    if (location.hash==='#progress') history.replaceState({progressY:$('#page').scrollTop},'')
    history.pushState(null,'',hash)
  }
  return openRoute()
}
function openRoute() {
  if (!state) return
  if (switching) {
    serial++
    switching = undefined
    inputState()
  }
  if (loadedView!==requestedView()) {
    const target = location.hash
    const page = $('#page')
    page.hidden=false
    $('#chat').hidden=$('#home').hidden=true
    const loading = el('p','正在打开…','route-state')
    loading.setAttribute('role','status')
    page.replaceChildren(loading)
    return refresh(true).catch(error=>{
      if (target!==location.hash || !loading.isConnected) return
      connection(false)
      loading.textContent='暂时无法打开，正在重连。'
      loading.title=error.message
      loading.append(button('重试',openRoute))
    })
  }
  const [name,id] = location.hash.slice(1).split('/')
  if (name === 'chat' && id && id !== selected && state.roles.some(r=>r.id===id))
    return select(id, 'chat', false)
  screen = Object.hasOwn(pages,name) ? name : 'home'
  if (screen==='progress') $('#toast').hidden=true
  arriving=true
  $('#main').dataset.page=screen
  $('#page').replaceChildren()
  $('#page').scrollTop = 0
  if (screen === 'chat') unread.delete(selected)
  $('#main').classList.remove('show-menu')
  $('#surface').scrollTop = 0
  render(true)
  if (screen==='progress' && history.state?.progressY) $('#page').scrollTop=history.state.progressY
  arriving=false
}
window.onhashchange = openRoute
async function select(id,view='chat',changeLocation=true) {
  if (!state || !state.roles.some(r=>r.id===id)) return false
  if (selected !== id) {
    const choice = switching = {id}
    actor.value = selected
    inputState()
    try {
      if (!await refresh(true,choice)) return false
    } catch (error) {
      if (choice!==switching) return false
      toast('切换角色失败，仍在和 '+person().name+' 对话。'+error.message)
      if (!changeLocation) {
        history.replaceState(null,'','#chat/'+selected)
        openRoute()
      }
      return false
    } finally {
      if (switching===choice) {
        switching = undefined
        inputState()
      }
    }
  } else if (view==='memory') await refresh(true)
  if (changeLocation) await navigate(view,view==='chat' ? id : undefined)
  else await openRoute()
  if (selected!==id || screen!==view || switching) return false
  if (view==='chat' && matchMedia('(min-width:800px)').matches) editor.focus()
  return true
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
  const active = ({memory:'library',group:'hive',links:'engines',external:'engines'})[screen] || screen
  for (const link of document.querySelectorAll('#navigation a,#dock a,.setting-link,#globalSearch')) {
    if (link.hash==='#'+active) link.setAttribute('aria-current','page')
    else link.removeAttribute('aria-current')
  }
}
function availableModels() {
  const previous = model.selectedOptions[0]
  options(model,[['','本地工具'],...state.chatModels.map(m=>[m,m])])
  for (const name of state.chatModels) {
    const entry = new Option(name + ' · 直达', name)
    entry.dataset.direct = 'true'
    model.add(entry)
  }
  if (previous) restoreModel(model,previous)
  else model.value = state.defaultModel
}
function inputState() {
  const direct = model.selectedOptions[0]?.dataset.direct
  model.title = model.selectedOptions[0]?.text || '本地工具'
  editor.placeholder = direct ? '直达模式，只把这条原文发给模型' : model.value
    ? '和 ' + person().name + ' 聊聊，或交代一件事…'
    : '试试“半小时后提醒我回电话”，或选择模型自由聊天'
  editor.disabled = $('#assign').disabled = !!switching
  $('#composer').ariaBusy = String(!!switching)
  const busy = !!switching || pending.has(selected)
  $('.submit').disabled = busy || !editor.value.trim()
  const question = screen==='chat' && questions.get(selected)
  $('#handoff').hidden=!question
  if (question) {
    $('#handoff p').textContent=question
    $('#sendQuestion').disabled=busy
    $('#addQuestion').disabled=!!switching || editor.value.length+question.length+1>editor.maxLength
  }
  $('#suggest').hidden = !!switching || editor.value !== '/' || direct
  $('#suggest').replaceChildren()
  if (!$('#suggest').hidden) {
    for (const [cmd,label] of [['/进度','查看进度'],['/论坛 ','已确认的结论'],['/搜索 ','搜索公开资料'],['/资料 ','查询原文'],['/记住 ','保存约定'],['/查 ','查找约定'],['/小镇','查看角色位置'],['/帮助','所有操作']]) {
      $('#suggest').append(button(cmd+'  '+label,()=>{editor.value=cmd; inputState();editor.focus()}))
    }
  }
}
async function splitWork(text) {
  const role = selected
  await navigate('hive')
  if (screen==='hive' && role===selected) splitOriginal($('#page'),text)
}
function renderHivePage() {
  renderHive($('#page'),{data:state,navigate,act:updateGroup,openGroup:(id,task)=>navigate('group',id,task),
    openAgent,connect:()=>navigate('links')})
}
function render(force=false,previous) {
  const ctx = context(), who = ctx.person
  const zone = screen==='home' || screen==='chat'
  $('#home').hidden = screen!=='home'
  $('#chat').hidden = screen!=='chat'
  $('#page').hidden = zone
  $('#page').classList.toggle('content',['jobs','library','memory','space'].includes(screen))
  $('#composer').hidden = !zone
  const title = screen==='chat'?who.name:pages[screen]
  document.title = title + ' · BotHouse'
  $('#screenTitle').textContent = title
  $('#subtitle').textContent = screen==='chat' ? (model.value || '本地工具') : ''
  const count = state.jobs.filter(ongoing).length
  $('#active').textContent = count || ''
  $('#boundCount').textContent = state.channels.length || ''
  $('#busy').textContent = state.hive.agents.filter(a=>a.status==='busy').length || ''
  progressBadge(state,screen)
  renderRoles()
  if (zone) {
    const slot = screen==='home' ? $('#deskEntry') : $('#chatEntry')
    if ($('#composer').parentElement !== slot) slot.prepend($('#composer'))
    if (!previous || state.roles.some((r,i)=>r.name!==previous.roles[i]?.name))
      options(actor,state.roles.map(r=>[r.id,r.name]))
    actor.value = who.id
    $('#currentAvatar').src = who.avatar
    inputState()
    if (screen==='chat') {
      renderChat(ctx,force)
      renderChatSide(ctx)
    }
    else renderWelcome(ctx)
  } else if (screen==='jobs') showTasks($('#page'),ctx)
  else if (screen==='space') showSpace($('#page'),ctx)
  else if (screen==='library' || screen==='memory') {
    const key = screen==='memory' ? 'facts' : 'documents'
    if (force || !previous || JSON.stringify(state[key]) !== JSON.stringify(previous[key]))
      showLibrary($('#page'),ctx,screen==='memory')
  } else {
    const root = $('#page')
    const common = {data:state,selected,openChat,navigate,share}
    if (screen==='progress') renderProgress(root,state,navigate)
    if (screen==='channels') renderChannels(root,common)
    if (screen==='town') renderTown(root,{...common,act:payload=>mutate('town',{...payload,requestId:crypto.randomUUID()})})
    if (screen==='forum') {
      renderForum(root,{...common,postId:arriving && ctx.id,draft,act:payload=>mutate('forum',payload)})
      draft=undefined
    }
    if (screen==='search') {
      renderSearch(root,{...common,search:payload=>request('explore',{role:selected,...payload}),
        auto:enabled=>mutate('search-auto',{enabled})})
      if (arriving) root.querySelector('input[type=search]')?.focus()
    }
    if (screen==='hive') renderHivePage()
    if (screen==='group') renderGroup(root,{...common,groupId:ctx.id,taskId:ctx.taskId,arriving,act:updateGroup,back:()=>navigate('hive'),
      sync:payload=>mutate('sync',payload)})
    if (['engines','links','external'].includes(screen)) renderSettings(root,screen,{...common,mutate,arriving,
      account:()=>connectionPanel(ctx)})
  }
}

function connection(online) {
  const label = $('#connection')
  label.classList.toggle('offline',!online)
  label.textContent = online ? '小屋已连接' : '正在重连'
}
async function refresh(force=false,choice) {
  if (switching && choice!==switching) return
  const id = ++serial
  const view = choice ? 'desk' : requestedView()
  const {status,data} = await pollState(choice ? choice.id : selected,view)
  if (!state && data) await portraits.start(data.owner)
  if (id!==serial || (!choice && view!==requestedView())) return
  if (status===404 && selected && !choice) { selected=undefined; return refresh(true) }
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
    if (screen==='hive') renderHivePage()
    return
  }
  const before = state
  const switchView=loadedView!==view
  loadedView=view
  if (before && before.owner!==data.owner) return location.reload()
  // Commit a role and its conversation together. The old draft stays visible until then.
  if (choice) {
    drafts.set(selected,editor.value)
    selected = choice.id
    editor.value = drafts.get(selected) || ''
  }
  data.roles = data.residents = portraits.apply(data.roles)
  if (view==='hive') data.hive.events = data.hive.groups.flatMap(g=>g.messages.map(m=>({...m,groupId:g.id})))
  state=data
  selected ||= state.roles[0].id
  if (!before || before.defaultModel!==state.defaultModel || JSON.stringify(before.chatModels)!==JSON.stringify(state.chatModels))
    availableModels()
  if (!before) {
    $('#userInitial').textContent = state.owner==='me' ? '我' : state.owner.slice(0,1).toUpperCase()
    const sample = state.tour || !!state.demoChatUrl
    $('#identity').append(el('strong',sample?'示例空间':state.owner==='me'?'个人空间':state.owner),el('small','账号与设置'))
    if (sample) $('#toolbar').classList.add('tour')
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
  const receipts = []
  for (const item of state.alerts) {
    if (item.id <= last) continue
    if (item.role!==selected || screen!=='chat') unread.add(item.role)
    if (item.from==='notice' && (screen!=='chat' || item.role!==selected)) receipts.push(item.role)
  }
  if (receipts.length) {
    const names = state.roles.filter(r=>receipts.includes(r.id)).map(r=>r.name)
    const who = names.length>2 ? names[0]+' 等 '+names.length+' 位角色' : names.join('、')
    toast(who+' 有 '+receipts.length+' 条新进展',screen==='progress' ? null : ()=>navigate('progress'))
  }
  if (choice) return true
  if (switchView) return openRoute()
  render(force,before)
}
async function send(text,local=false,keepDraft=false) {
  const role = selected
  if (switching || !text.trim() || pending.has(role)) return
  const target = local ? '' : model.value
  const direct = !local && !!model.selectedOptions[0]?.dataset.direct
  if (!local && !keepDraft) editor.value=''
  pending.set(role,{text,at:Date.now(),after:state.messages.at(-1)?.id || 0})
  navigate('chat',role)
  try {
    await request('chat',{role,text,model:target,direct})
  } catch(error) {
    if (role===selected && !editor.value) editor.value=text
    else if (role!==selected && !drafts.get(role)) drafts.set(role,text)
    else failed.set(role,[...(failed.get(role) || []),text])
    toast('未确认送达，原文已保留在本次会话。' + error.message)
  } finally {
    pending.delete(role)
    if (role===selected && screen==='chat') render(true)
    await refresh()
  }
}
async function createTask(kind,actionName,original) {
  if (switching) return
  const target = model.value || (original ? state.chatModels[0] : '')
  const role = selected
  const local = state.devices.find(d=>d.id==='local')
  const device = !target || local.models.includes(target) ? 'local' : target.split('/',1)[0]
  const key = device==='local' ? target : target.slice(device.length+1)
  const draft = ['chat','home'].includes(screen) ? editor.value : ''
  const text = original || draft.trim()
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
    if (!original && text && editor.value===draft) editor.value=''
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
  if (screen==='home') renderWelcome(context())
  if (screen==='chat') $('#subtitle').textContent=model.value || '本地工具'
  if (!model.value) toast('已切换到本地工具，不调用聊天模型。')
  else toast(state.engines?.models.some(m=>m.name===model.value && m.local) ? model.value + ' 在本机运行，不使用账号额度。' : '将使用所选模型，可能消耗账号额度。')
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
$('#openPet').onclick=()=>{
  const popup=window.open('','bothouse-pet-'+location.origin,'popup,width=384,height=594')
  if (!popup) return toast('请允许此站点弹出桌面助手窗口。')
  if (popup.location.href==='about:blank') popup.location.replace('/pet?role='+encodeURIComponent(selected))
  else popup.postMessage({type:'bothouse:pet-role',role:selected,owner:state.owner},location.origin)
  popup.focus()
}
$('#openStage').onclick=()=>stage(state.stageId,state.roles,selected)
const narrow = matchMedia('(max-width:760px)')
function placeTools() {
  $(narrow.matches?'#mobileTools':'#toolbar').append($('#openPet'),$('#openStage'))
}
narrow.onchange=placeTools
placeTools()
$('#settingsButton').onclick=()=>connectionPanel(context())
$('#topSearch').onclick=()=>navigate('search')
$('#progressButton').onclick=()=>navigate('progress')
setupAppearance(portraits,()=>({owner:state.owner,selected,roles:state.roles}))
$('#openMenu').onclick=()=>$('#main').classList.add('show-menu')
$('#scrim').onclick=()=>$('#main').classList.remove('show-menu')
$('#sidebar').onclick=e=>{ if (e.target.closest('a,#mobileTools button')) $('#main').classList.remove('show-menu') }
document.addEventListener('keydown',e=>{
  if (e.key==='Escape') $('#main').classList.remove('show-menu')
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase()==='k' && !document.querySelector('dialog[open]')) {
    e.preventDefault()
    navigate('search')
  }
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
