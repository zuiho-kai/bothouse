export const $ = selector => document.querySelector(selector)
export function el(tag, text, cls) {
  const node = document.createElement(tag)
  if (text !== undefined) node.textContent = text
  if (cls) node.className = cls
  return node
}
export function button(text, click, cls) {
  const b = el('button', text, cls)
  b.type = 'button'
  b.addEventListener('click', click)
  return b
}
export function options(select, pairs) {
  select.replaceChildren(...pairs.map(([key, label]) => new Option(label, key)))
}
export async function request(path, body) {
  const res = await fetch('/api/' + path, body === undefined ? {} : {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body),
  })
  const data = await res.json()
  if (!res.ok) throw Object.assign(new Error(data.error), { status: res.status })
  return data
}

const sheet = $('#sheet')
const fields = $('#fields')
$('#dismiss').onclick = () => sheet.close()

export function form(title, confirm, submit, locked = false) {
  $('#sheetTitle').textContent = title
  $('#formError').textContent = ''
  $('#confirm').textContent = confirm
  $('#confirm').disabled = false
  $('#dismiss').hidden = locked
  sheet.oncancel = e => { if (locked) e.preventDefault() }
  fields.replaceChildren()
  const onSubmit = async e => {
    e.preventDefault()
    $('#confirm').disabled = true
    try {
      await submit?.()
      if ($('#form').onsubmit === onSubmit) sheet.close()
    } catch (error) {
      if ($('#form').onsubmit === onSubmit) $('#formError').textContent = error.message
    } finally {
      if ($('#form').onsubmit === onSubmit) $('#confirm').disabled = false
    }
  }
  $('#form').onsubmit = onSubmit
  sheet.scrollTop = 0
  if (!sheet.open) sheet.showModal()
  return fields
}

export function field(label, type = 'text', value = '') {
  const wrap = el('label', label)
  const input = el(['textarea', 'select'].includes(type) ? type : 'input')
  if (input.tagName === 'INPUT') input.type = type
  input.value = value
  if (type === 'textarea') input.rows = 3
  wrap.append(input)
  fields.append(wrap)
  return input
}

export function login() {
  form('登录个人空间', '登录', async () => {
    await request('login', { token: token.value })
    location.reload()
  }, true)
  const token = field('个人访问码', 'password')
  token.required = true
  token.focus()
}

export function factForm(role, fact, job, done) {
  form(job ? '把核实过的结果记下来' : fact ? '修改约定' : '记一条新约定', '保存', async () => {
    await request(job ? 'save-result' : 'remember', { role, key: key.value, value: value.value, id: job?.id, revision: job?.revision })
    await done()
  })
  const key = field('主题', 'text', fact?.key || job?.title || '')
  key.maxLength = 64
  key.readOnly = !!fact
  key.placeholder = '如 晚上饮品'
  const value = field('内容', 'textarea', fact?.value || job?.result || '')
  value.maxLength = 2000
  value.placeholder = '如 绿茶'
  if (job) fields.append(el('p','只保留你确认的结论。原委托和版本将作为出处。'))
  ;(fact ? value : key).focus()
}

export function invite(state, selected, done, initial = {}) {
  const list = form('新建共同记录', '保存记录', async () => {
    const participants = [...list.querySelectorAll('input:checked')].map(i => i.value)
    await request('album', { role: selected, participants, note: note.value.trim() })
    await done()
  })
  const note = field('发生了什么？','textarea')
  note.placeholder = '写下这次共同经历，或一起做出的决定'
  note.required = true
  note.maxLength = 800
  note.value = initial.note || ''
  if (initial.note) note.rows = 6
  if (initial.shortened) list.append(el('small','这轮讨论超过 800 字，已标出节选。请核对后再保存，完整回复仍在原讨论中。','warning'))
  list.append(el('p','选择 2 至 6 位角色。只有参与者能从对话中回忆这条记录。'))
  const invited = initial.participants ?? [selected, state.roles.find(r => r.id !== selected)?.id]
  for (const r of state.roles) {
    const label = el('label', undefined, 'pair')
    const box = el('input')
    box.type = 'checkbox'
    box.value = r.id
    box.checked = invited.includes(r.id)
    label.append(box, r.name)
    list.append(label)
  }
}

function localDate(at) {
  const d = new Date(at)
  return new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 19)
}

// Only the launcher's verified CPU models have a known zero account cost.
// Other connections can share their names on a different device.
export function modelCost(state, names) {
  if (!names.length) return ''
  const other = names.map(name => state.engines?.models.find(m => m.name === name)).filter(m => !m?.local)
  if (!other.length) return '使用本机 CPU，不消耗账号额度。'
  const part = names.length > other.length ? '其中 ' + other.length + ' 次派发' : ''
  const device = m => m?.provider === 'device'
  const cli = m => m?.provider === 'cli' || m?.auth === 'cli'
  const notice = other.every(device) ? '由已连接的电脑执行，可能消耗该电脑上的账号额度。'
    : other.every(cli) ? '使用命令行工具，可能消耗已登录账号的额度。'
    : '可能消耗账号额度或产生费用，具体以服务商为准。'
  return part + notice + (other.some(m => device(m) || cli(m)) ? '一次派发可能触发多次模型请求。' : '')
}

export function textOnlyNotice(engines, names) {
  const textOnly = (engines?.models ?? []).filter(m => names.includes(m.name) &&
    (m.local || m.provider === 'chat' || engines.providers?.some(p => p.id === m.provider)))
  return textOnly.length ? textOnly.map(m => m.name).join('、') + ' 仅返回文本，无法操作本机文件或运行测试。' : ''
}

export function assignment(state, role, done, initial = {}) {
  const ids = new Map()
  const tasks = new Map()
  const checked = () => [...checks.querySelectorAll('input:checked')].map(i => i.value)
  const assigned = () => [...tasks].filter(([, input]) => input.value.trim())
  function submit(args) {
    const key = JSON.stringify(args)
    if (!ids.has(key)) ids.set(key, crypto.randomUUID())
    return request('jobs', { ...args, requestId: ids.get(key) })
  }
  form('新建后台任务', '开始', async () => {
    const kind = kindField.value
    const selected = kind === 'model' ? checked() : ['']
    if (!selected.length) throw new Error('请选择执行模型')
    const readyAt = new Date(when.value).getTime()
    if (kind === 'reminder' && !(readyAt > Date.now())) throw new Error('请选未来的时间')
    if (kind === 'group') {
      const members = assigned().map(([model, input]) => ({ model, focus: input.value }))
      if (members.length < 2 || members.length > 4) throw new Error('请为 2 到 4 个模型填写分工')
      await submit({ role, kind, members, lead: lead.value, text: text.value })
    } else {
      await Promise.all(selected.map(model =>
        submit({ role, kind, device: device.value, model, text: text.value, readyAt, action: action.value })))
    }
    await done()
  })
  const device = field('执行设备', 'select')
  options(device, state.devices.map(d => [d.id, d.name]))
  const kindField = field('想做什么', 'select')
  const action = field('设备允许的动作', 'select')
  const checks = el('div')
  const capability = el('p')
  capability.setAttribute('role', 'status')
  fields.append(checks, capability)
  const text = field('内容', 'textarea', initial.text || '')
  const duties = el('div', undefined, 'duties')
  fields.append(duties)
  const lead = field('最后由谁汇总', 'select')
  const when = field('提醒时间', 'datetime-local', initial.readyAt ? localDate(initial.readyAt) : '')
  when.step = 1
  const info = el('p')
  const price = el('p')
  price.setAttribute('role', 'status')
  fields.append(info, price)

  function chooseKind() {
    const k = kindField.value
    const reminder = k === 'reminder'
    device.parentElement.hidden = k === 'group'
    text.parentElement.hidden = !['model','reminder','group'].includes(k)
    duties.hidden = lead.parentElement.hidden = k !== 'group'
    when.parentElement.hidden = !reminder
    when.required = reminder
    checks.hidden = k !== 'model'
    action.parentElement.hidden = k !== 'action'
    text.required = ['model','reminder','group'].includes(k)
    text.maxLength = k === 'group' ? 600 : reminder ? 400 : 4000
    text.placeholder = k === 'group' ? '共同目标，如评估这个改动的可行性' : reminder ? '要提醒你的事' : '写下任务、已有信息和期望的交付结果'
    info.textContent = {
      inventory: '统计已授权目录顶层的普通文件和文件夹，不读取文件内容。',
      reminder: '按这台设备显示的时间提醒。服务重启后会补上已到期的提醒。',
      action: '只运行设备事先开放的固定动作。',
      model: '所选模型会分别收到这段内容，不会附加聊天记录。',
      group: '为 2 至 4 个模型填写分工，留空表示不参与。最后由指定模型汇总结果和分歧。',
    }[k]
    preview()
  }
  function preview() {
    const k = kindField.value
    const members = k==='group' ? assigned().map(([name])=>name) : []
    const calls = k === 'group' ? [...members, lead.value].filter(Boolean)
      : k === 'model' ? checked().map(name => device.value === 'local' ? name : device.value + '/' + name) : []
    capability.textContent = textOnlyNotice(state.engines,calls)
    capability.hidden = !capability.textContent
    price.textContent = modelCost(state, calls)
    price.hidden = !calls.length
    $('#confirm').disabled = !k || k==='group' && (!lead.value || members.length<2 || members.length>4)
    $('#confirm').textContent = k === 'reminder' ? '设置提醒' : ['model','group'].includes(k) ? '开始 · ' + calls.length + ' 次派发' : '开始执行'
  }
  duties.oninput = preview
  lead.onchange = preview
  checks.onchange = preview
  function changeDevice() {
    const d = state.devices.find(entry => entry.id === device.value)
    const kinds = [['','请选择任务类型'],['inventory','盘点工作目录']]
    if (d.id === 'local') kinds.push(['reminder','定时提醒'])
    if (d.actions.length) kinds.push(['action','运行已配置的动作'])
    if (d.models.length) kinds.push(['model','交给模型处理'])
    if (state.chatModels.length >= 2) kinds.push(['group','多模型分工与汇总'])
    options(kindField, kinds)
    if (kinds.some(([id]) => id === initial.kind)) kindField.value = initial.kind
    options(action, d.actions.map(a => [a,a]))
    if (d.actions.includes(initial.action)) action.value = initial.action
    options(lead, [['','请选择汇总者'],...state.chatModels.map(m => [m,m])])
    tasks.clear()
    duties.replaceChildren(...state.chatModels.map(m => {
      const label = el('label', m + ' 的分工')
      const input = el('input')
      input.maxLength = 250
      input.placeholder = '填写职责，留空跳过'
      tasks.set(m, input)
      label.append(input)
      return label
    }))
    checks.replaceChildren(...d.models.map((m, i) => {
      const label = el('label', undefined, 'pair')
      const input = el('input')
      input.type = 'checkbox'
      input.value = m
      input.checked = d.models.includes(initial.model) ? m === initial.model : i === 0
      label.append(input, m)
      return label
    }))
    chooseKind()
  }
  device.onchange = changeDevice
  kindField.required = true
  kindField.onchange = chooseKind
  if (initial.device) device.value = initial.device
  changeDevice()
  if (initial.notice) fields.append(el('small',initial.notice,'warning'))
}

export function revise(job, done) {
  form('调整任务', '重新安排', async () => {
    const patch = { text: text.value }
    if (when) {
      patch.readyAt = new Date(when.value).getTime()
      if (!(patch.readyAt > Date.now())) throw new Error('请选未来的时间')
    }
    await request('change', { id: job.id, revision: job.revision, op: 'revise', patch })
    await done()
  })
  const text = job.group ? field('本次分工', 'textarea', job.title) : field('新内容', 'textarea', job.input.text)
  if (job.group) {
    text.maxLength = 250
    fields.append(el('p','只调整这份分工，保留共同目标和其他人的要求。'))
  }
  const when = job.kind === 'reminder' ? field('提醒时间','datetime-local',localDate(job.readyAt)) : null
  if (when) when.step = 1
  fields.append(el('p','会创建新的版本。之前的执行结果不会覆盖新要求。已发生的操作无法撤销。'))
}

export function stage(stageId, roles, selected) {
  form('直播字幕', '发布 20 秒')
  const status = el('section')
  status.setAttribute('role','status')
  const headline = el('strong','正在读取本账号的公开字幕…')
  const caption = el('p')
  status.append(headline, caption)
  const withdraw = button('', () => refresh({ clear:true }), 'danger')
  withdraw.hidden = true
  fields.append(status, withdraw)

  const role = field('下一条字幕的公开角色', 'select')
  options(role, roles.map(r => [r.id, r.name]))
  role.value = selected
  const text = field('只写可以公开的内容','textarea')
  text.placeholder = '输入下一句台词…'
  text.maxLength = 120
  text.required = true
  const disclosure = el('p')
  const link = el('a','预览示例字幕 ↗')
  const feed = '/stage?stage=' + encodeURIComponent(stageId)
  const url = location.origin + '/live?stage=' + encodeURIComponent(stageId)
  link.target = '_blank'
  link.rel = 'noopener noreferrer'
  const source = el('section')
  source.append(el('p','OBS 浏览器源 · 持有地址的人可查看本账号发布的字幕。'), el('pre',url),
    button('复制浏览器源地址', async e => {
      await navigator.clipboard.writeText(url)
      e.target.textContent = '地址已复制'
    }))
  const preview = el('p')
  preview.append(link, '　预览中切换角色不会改变发布角色。')
  fields.append(disclosure, preview, source)
  function updatePreview() {
    const speaker = roles[role.selectedIndex]
    disclosure.textContent = '公开完整角色名「' + speaker.name + '」和台词。' +
      (speaker.builtin ? '用原版头像' : '以名字首字作头像') + '，不公开自选图片。'
    // Keep an unpublished name in the local fragment. A preview needs no feed address or private ID.
    const name = speaker.builtin ? '' : '#' + new URLSearchParams({ name:speaker.name })
    link.href = '/live?preview=1&role=' + (speaker.builtin || 'custom') + name
  }
  role.onchange = updatePreview
  updatePreview()

  const publish = $('#confirm')
  publish.disabled = true
  $('#form').onsubmit = event => {
    event.preventDefault()
    refresh({ role:role.value, text:text.value })
  }
  let current, timer, serial = 0
  const active = () => sheet.open && status.isConnected
  async function read() {
    const response = await fetch(feed, { cache:'no-store', credentials:'omit', redirect:'error', signal:AbortSignal.timeout(2500) })
    if (!response.ok) throw new Error('暂时无法读取本账号的字幕。')
    return (await response.json()).cue
  }
  function display(cue) {
    if (current === cue || (current && current.id === cue?.id)) return
    current = cue
    const name = cue && (cue.name || roles.find(r => r.builtin === cue.role).name)
    headline.textContent = cue ? '本账号正在公开 · ' + name : '本账号暂无公开字幕'
    caption.textContent = cue?.text || ''
    withdraw.hidden = !cue
    withdraw.textContent = cue ? '撤下 ' + name + ' 的台词' : ''
    publish.textContent = cue ? '替换并发布 20 秒' : '发布 20 秒'
  }
  async function refresh(change) {
    clearTimeout(timer)
    const turn = ++serial
    if (change) {
      publish.disabled = withdraw.disabled = text.disabled = role.disabled = true
      $('#formError').textContent = ''
    }
    try {
      let cue = await read()
      if (!active() || turn !== serial) return
      // All characters share one feed. Recheck the displayed line before replacing or removing it.
      if (change && cue?.id !== current?.id) {
        $('#formError').textContent = '公开字幕已变化，请核对后重试。'
      } else if (change) {
        await request('stage', change)
        if (!change.clear) text.value = ''
        if (!active()) return
        cue = await read()
      }
      if (active()) display(cue)
    } catch (error) {
      if (turn !== serial || !active()) return
      current = undefined
      headline.textContent = '字幕状态未知，正在重新连接…'
      caption.textContent = ''
      withdraw.hidden = true
      if (change) $('#formError').textContent = error.message
    } finally {
      if (turn === serial && active()) {
        publish.disabled = current === undefined
        withdraw.disabled = text.disabled = role.disabled = false
        timer = setTimeout(refresh, 1000)
      }
    }
  }
  sheet.addEventListener('close', () => clearTimeout(timer), { once:true })
  refresh()
}
