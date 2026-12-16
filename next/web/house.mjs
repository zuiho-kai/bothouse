import { $, el, button, options, request, form, login, roleForm, factForm, assignment, revise, stage, invite } from './forms.mjs'
import { createStatePoll } from './state.mjs'

const pollState = createStatePoll()
const status = { queued: '等待中', running: '进行中', done: '已完成', interrupted: '设备失联', failed: '未完成', cancelled: '已取消' }
const channels = { telegram:'Telegram', onebot:'QQ', web:'小屋', pet:'桌宠', job:'委托回执', direct:'直达模型' }
const drafts = new Map(), pending = new Map(), unread = new Set()
let selected = 'xia', page = 'life', state, timer, version = 0, locked = false
const resident = id => state.roles.find(r => r.id === id)
const date = at => new Date(at).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
const fullTime = at => new Date(at).toLocaleString('zh-CN')
const ongoing = job => ['queued','running'].includes(job.status)

function avatar(id) {
  const img = el('img')
  img.src = resident(id).avatar
  img.alt = ''
  return img
}
function toast(text) {
  $('#toast').textContent = text
  $('#toast').hidden = false
  clearTimeout(timer)
  timer = setTimeout(() => { $('#toast').hidden = true }, 3900)
}
function select(id) {
  drafts.set(selected, $('#text').value)
  selected = id
  $('#text').value = drafts.get(id) || ''
  unread.delete(id)
  render(true)
  if (matchMedia('(max-width:820px)').matches) $('.talk').scrollIntoView({ block:'nearest' })
}
function roles() {
  for (const cup of document.querySelectorAll('[data-cup]')) {
    const tea = state.events.find(e => e.role === cup.dataset.cup && ['routine','tea'].includes(e.kind))
    cup.hidden = !tea
    if (!tea) continue
    cup.title = fullTime(tea.at) + ' · ' + tea.text
    cup.onclick = () => form('窗边留给你的茶','知道了').append(el('p',tea.text),el('small',fullTime(tea.at)))
  }
  const visitor = $('#visitor')
  visitor.hidden = ['xia','yu'].includes(selected)
  if (!visitor.hidden) {
    visitor.replaceChildren(avatar(selected), el('span', resident(selected).name + ' · 一起翻相册'))
    visitor.onclick = () => invite(state, selected, async () => { await refresh(); showPage('life',true) })
  }
  $('#roles').replaceChildren(...state.roles.map(r => {
    const b = button('', () => select(r.id), unread.has(r.id) ? 'unread' : '')
    b.setAttribute('aria-pressed', String(r.id === selected))
    b.title = '和' + r.name + '聊天'
    b.append(avatar(r.id), el('span', r.name))
    return b
  }))
}
function conversation(force) {
  const thread = $('#messages')
  const atBottom = thread.scrollHeight - thread.clientHeight - thread.scrollTop < 60
  const role = resident(selected)
  const messages = state.messages.filter(m => m.role === selected)
  thread.replaceChildren()
  if (!messages.length) {
    const greeting = el('div', undefined, 'welcome')
    const desc = el('p', role.description.slice(0, 65))
    greeting.append(avatar(selected), el('h2','你好，我是' + role.name), desc)
    greeting.append(el('p', selected === 'xia'
      ? '我和小雨正在翻相册。把想做的事交给我吧，你随时可以回来聊两句。'
      : selected === 'yu' ? '想喝点什么？告诉我你的偏好，下次泡茶时我就记得了。'
        : '今天是我搬来的第一天。我们从一件小事开始吧。', 'welcome-text'))
    thread.append(greeting)
  }
  for (const msg of messages) {
    const row = el('div', undefined, 'bubble ' + msg.from)
    const body = el('div')
    const user = msg.from === 'user'
    if (!user) row.append(avatar(selected))
    const meta = el('div', (user ? '你' : role.name) + ' · ' + (channels[msg.channel] || '小屋') + '　' + date(msg.at), 'meta')
    meta.title = fullTime(msg.at)
    const content = el('p', msg.text)
    if (!user && msg.text.includes('\n搜索摘要\n')) {
      const nodes = msg.text.split(/(https?:\/\/[^\s]+)/).map((part, n) => {
        if (n % 2 === 0) return part
        const a = el('a',part)
        a.href = part
        a.target = '_blank'
        a.rel = 'noreferrer noopener'
        return a
      })
      content.replaceChildren(...nodes)
    }
    body.append(meta, content)
    if (msg.evidence.length) body.append(el('div','依据　' + msg.evidence.map(f => f.key + ' v' + f.version).join('、'), 'evidence'))
    row.append(body)
    thread.append(row)
  }
  if (pending.has(selected)) thread.append(el('small', role.name + ' 正在回复…', 'note'))
  if (force || atBottom) thread.scrollTop = thread.scrollHeight
  $('.submit').disabled = pending.has(selected)
}
function logEntry(label, detail, at, id) {
  const line = el('article', undefined, 'log')
  if (id) line.append(avatar(id))
  const group = el('div')
  const bar = el('div',undefined,'line')
  const time = el('time', date(at))
  time.title = fullTime(at)
  bar.append(el('strong',label),time)
  group.append(bar)
  if (detail) group.append(el('p',detail))
  line.append(group)
  $('#notices').append(line)
  return group
}
function empty(title, desc) {
  const n = el('div',undefined,'empty')
  n.append(el('strong',title),el('p',desc))
  $('#notices').append(n)
}
function facts() {
  const rows = state.facts[selected]
  if (!rows.length) empty('和' + resident(selected).name + '有个约定', '试试“记住偏好”，或加一条约定。不同住户的私聊和记忆分开。')
  for (const fact of rows) {
    const section = logEntry(fact.key, fact.value, fact.updatedAt, selected)
    const source = fact.source
    const details = el('small', 'v' + fact.version + ' · ' + (source?.title || channels[source?.channel] || '本人确认') + (source?.message ? ' · 消息 ' + source.message : ''))
    const actions = el('div',undefined,'actions')
    actions.append(button('修改',()=>factForm(selected,fact,null,refresh)), button('忘记',()=>{
      form('忘记这条约定？', '确认忘记', async () => {
        await request('forget',{ role:selected, key:fact.key })
        await refresh()
      }).append(el('p',fact.key + '将从长期记忆和后续模型上下文移除。历史聊天和已经发生的小屋日常会保留。'))
    },'danger'))
    section.append(details,actions)
  }
}
function jobs() {
  if (!state.jobs.length) empty('可以边聊边做', '交给后台一件事，完成或遇到问题时，负责的角色会主动告诉你。')
  for (const job of state.jobs) {
    const detail = job.error || job.result || (job.readyAt ? '提醒时间　' + fullTime(job.readyAt) : '')
    const section = logEntry(job.title,detail.length > 150 ? detail.slice(0,150) + '…' : detail,job.updatedAt,job.role)
    const source = state.devices.find(d => d.id === job.device)?.name || '小屋'
    section.append(el('small',[status[job.status],resident(job.role).name,job.model || source,'v' + job.revision,job.id.slice(0,8)].join(' · ')))
    if (job.group) section.append(el('p','分工 · ' + job.group.slice(0,8)))
    if (job.references) section.append(el('p','汇总依据　' + job.references.map(r => r.model + ' ' + r.id.slice(0,8) + ' v' + r.revision).join('、')))
    const actions = el('div',undefined,'actions')
    if (ongoing(job)) actions.append(button('取消',()=>change(job,'cancel'),'danger'))
    const compiled = job.group && state.jobs.some(j => j.id === job.group)
    if (['model','reminder'].includes(job.kind) && !job.references) {
      if (!compiled) actions.append(button(ongoing(job)?'改口':'重新安排',()=>revise(job, refresh)))
    } else if (!ongoing(job)) actions.append(button('再做一次',()=>{
      form('重新执行？','执行',()=>change(job,'revise')).append(el('p','会在已授权设备上重新执行。这将产生一次新的操作。'))
    }))
    if (detail.length>150) actions.append(button('全文',()=>{
      form('交付结果','关闭').append(el('pre',detail))
    }))
    if (job.status === 'done') actions.append(button('确认为记忆',()=>{
      factForm(job.role, null, job, async () => { select(job.role); showPage('facts'); await refresh() })
    }))
    section.append(actions)
  }
}
async function change(job,op) {
  await request('change',{ id:job.id, revision:job.revision, op })
  await refresh()
}
function showPage(name, scroll = false) {
  page = name
  for (const b of document.querySelectorAll('[data-page]')) b.setAttribute('aria-pressed',String(page === b.dataset.page))
  $('#addEntry').textContent = { life:'一起翻相册', jobs:'新委托', facts:'加一条' }[page]
  $('#notices').replaceChildren()
  if (page==='life') {
    for (const e of state.events) logEntry(({tea:'窗边的茶',routine:'给你留了一杯',album:'小屋相册',arrival:'新住户'})[e.kind],e.text,e.at,e.role)
  } else if (page==='jobs') jobs()
  else facts()
  if (scroll) $('.notebook').scrollIntoView({ block:'nearest' })
}
function render(force = false) {
  roles()
  conversation(force)
  $('#active').textContent = state.jobs.filter(ongoing).length || ''
  showPage(page)
}
async function refresh() {
  const current = ++version
  const { status, data: next } = await pollState()
  if (current !== version || status === 304) return
  if (!next) throw Object.assign(new Error('未能读取小屋状态'), { status })
  if (state && state.owner !== next.owner) return location.reload()
  const first = !state
  if (first) {
    $('#menuTip').hidden = !next.knowledge?.topics.includes('小屋茶单')
    const names = next.chatModels ?? next.devices[0].models
    options($('#model'),[['','本地体验'], ...names.map(m => [m,m])])
    for (const name of names) {
      const raw = new Option(name + ' · 直达', name)
      raw.dataset.direct = 'true'
      $('#model').add(raw)
    }
    $('#model').value = next.defaultModel
  } else {
    const last = state.messages.at(-1)?.id || 0
    for (const m of next.messages) {
      if (m.id<=last || m.from==='user') continue
      if (m.role!==selected) unread.add(m.role)
      if (m.from==='notice') toast(next.roles.find(r=>r.id===m.role).name + ' · ' + m.text.split('\n')[0].slice(0,70))
    }
  }
  state = next
  $('#main').hidden = false
  render(first)
}
async function send(text) {
  const role = selected
  if (!text.trim() || pending.has(role)) return
  pending.set(role, text)
  $('#text').value = ''
  conversation(true)
  try {
    const model = $('#model')
    await request('chat',{ role,text,model:model.value,direct:!!model.selectedOptions[0]?.dataset.direct })
  } catch(error) {
    if (role === selected && !$('#text').value) $('#text').value = text
    throw error
  } finally {
    pending.delete(role)
    if (role===selected) conversation(true)
    await refresh()
  }
}
function assign() {
  assignment(state, selected, async () => { await refresh(); showPage('jobs',true) })
}
$('#composer').onsubmit = e => { e.preventDefault(); send($('#text').value) }
$('#text').onkeydown = e => {
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
    e.preventDefault()
    $('#composer').requestSubmit()
  }
}
for(const b of document.querySelectorAll('[data-text]')) b.onclick = () => send(b.dataset.text)
for(const b of document.querySelectorAll('[data-resident]')) b.onclick = () => select(b.dataset.resident)
for(const b of document.querySelectorAll('[data-page]')) b.onclick = () => showPage(b.dataset.page)
$('#assign').onclick = assign
$('#brew').onclick = async () => {
  const event = await request('tea',{role:selected})
  toast(event.text)
  await refresh()
  showPage('life')
}
$('#addRole').onclick = () => roleForm(async r => { await refresh(); select(r.id) })
$('#addEntry').onclick = async () => {
  if (page==='jobs') return assign()
  if (page==='facts') return factForm(selected, null, null, refresh)
  if (state.roles.length > 2) return invite(state, selected, refresh)
  await request('album',{role:selected})
  await refresh()
}
$('#openPet').onclick = () => window.open('/pet?role='+selected,'bothouse-pet','popup,width=372,height=566')
$('#openStage').onclick = () => { if (state) stage(state.stageId) }
$('#model').onchange = () => {
  const raw = $('#model').selectedOptions[0].dataset.direct
  $('#text').placeholder = raw ? '只发本条原文，不附加人设、历史或记忆' : '说点什么，或输入 /帮助'
  $('#tips').hidden = !!raw
  if ($('#model').value) toast('将使用已配置模型，可能消耗你的模型额度。')
}
$('#settingsButton').onclick = () => {
  if(!state) return
  const box = form('连接与设置','完成')
  box.append(el('p','当前用户 · ' + state.owner),el('p','本地体验支持约定、提醒、目录盘点和小屋互动。自由对话需在服务配置中接入模型。'))
  box.append(el('pre', '当前住户　' + resident(selected).name + '\nIM 绑定 ID　' + selected))
  const k = state.knowledge
  if (k) box.append(el('p','资料查询　' + (k.local ? '/资料 关键词' : '关闭') +
    (k.topics.length ? '\n自动查本地　' + k.topics.join('、') : '') +
    '\n联网搜索　' + ({ off: '关闭', manual: '仅 /搜索', auto: '时效问题会将本条问题发到搜索服务' })[k.search]))
  for(const d of state.devices) box.append(el('pre',d.name + '  /  '+d.id+'\n模型　'+(d.models.join('、')||'未配置')+'\n动作　'+(d.actions.join('、')||'仅盘点')))
  box.append(el('p','已登录本机 Codex CLI 时，停止预览后可运行下方命令。使用 CLI 会消耗你的额度。'),
    el('pre','node next/start.mjs --codex --open'),
    el('p','指定 --config house.json 可绑定个人模型、QQ、Telegram 和其他设备。使用说明见 next/README.md。'))
  if(state.requiresLogin) box.append(button('退出当前账号',async()=>{await request('logout',{});location.reload()}))
}
window.addEventListener('unhandledrejection', e=>toast(e.reason.message))
async function poll() {
  if (locked) return
  try { await refresh() }
  catch(e) {
    if (e.status===401) {
      locked=true
      $('#main').hidden = true
      login()
    } else toast('暂时连不上小屋，正在重试。')
  }
  if (!locked) setTimeout(poll, document.hidden ? 6000 : 1800)
}
poll()
