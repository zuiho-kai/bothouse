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
  $('#form').onsubmit = async e => {
    e.preventDefault()
    $('#confirm').disabled = true
    try {
      await submit?.()
      sheet.close()
    } catch (error) {
      $('#formError').textContent = error.message
    } finally {
      $('#confirm').disabled = false
    }
  }
  if (!sheet.open) sheet.showModal()
  return fields
}

function field(label, type = 'text', value = '') {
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
  form('进入小屋', '进入', async () => {
    await request('login', { token: token.value })
    location.reload()
  }, true)
  const token = field('个人访问码', 'password')
  token.required = true
  token.focus()
}

export function roleForm(done) {
  form('邀请新住户', '搬进小屋', async () => {
    const resident = await request('roles', { name: name.value, description: info.value, avatar, hobby: hobby.value })
    await done(resident)
  })
  let avatar
  const file = field('从角色卡导入（可选）', 'file')
  file.accept = 'application/json,.json'
  const name = field('名字')
  name.required = true
  name.maxLength = 24
  const info = field('角色设定', 'textarea')
  info.placeholder = '她的性格、语气和喜欢的事…'
  info.required = true
  const hobby = field('平时喜欢做什么')
  hobby.placeholder = '在窗边休息'
  const picture = field('头像（可选）', 'file')
  picture.accept = 'image/png,image/jpeg,image/webp'
  file.onchange = async () => {
    if (!file.files.length) return
    try {
      const data = JSON.parse(await file.files[0].text())
      const card = data.data || data
      name.value = card.name || ''
      info.value = card.description || card.persona || ''
      hobby.value = card.hobby || ''
      avatar = card.avatar?.startsWith('data:image/') ? card.avatar : undefined
      $('#formError').textContent = ''
    } catch { $('#formError').textContent = '无法读取角色卡，请选择 JSON 文件。' }
  }
  picture.onchange = async () => {
    if (!picture.files.length) return
    try {
      const bitmap = await createImageBitmap(picture.files[0])
      const canvas = el('canvas')
      canvas.width = canvas.height = 256
      const side = Math.min(bitmap.width, bitmap.height)
      canvas.getContext('2d').drawImage(bitmap, (bitmap.width-side)/2, (bitmap.height-side)/2, side, side, 0, 0, 256, 256)
      bitmap.close()
      avatar = canvas.toDataURL('image/webp', .9)
      $('#formError').textContent = ''
    } catch { $('#formError').textContent = '图片无法读取' }
  }
  fields.append(el('p','住户拥有独立记忆。角色卡只导入设定、名字、日常和头像，不携带任何工具权限。'))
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

export function invite(state, selected, done) {
  const list = form('一起翻相册', '翻开相册', async () => {
    const participants = [...list.querySelectorAll('input:checked')].map(i => i.value)
    await request('album', { role: selected, participants })
    await done()
  })
  list.append(el('p','选 2 至 6 位住户，只有在场的人能回忆这次经历。'))
  for (const r of state.roles) {
    const label = el('label', undefined, 'pair')
    const box = el('input')
    box.type = 'checkbox'
    box.value = r.id
    box.checked = r.id === selected || r.id === (selected === 'xia' ? 'yu' : 'xia')
    label.append(box, r.name)
    list.append(label)
  }
}

function localDate(at) {
  const d = new Date(at)
  return new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 19)
}

export function assignment(state, role, done) {
  const ids = new Map()
  const tasks = new Map()
  function submit(args) {
    const key = JSON.stringify(args)
    if (!ids.has(key)) ids.set(key, crypto.randomUUID())
    return request('jobs', { ...args, requestId: ids.get(key) })
  }
  form('委托一件事', '开始', async () => {
    const kind = kindField.value
    const selected = kind === 'model' ? [...checks.querySelectorAll('input:checked')].map(i => i.value) : ['']
    if (!selected.length) throw new Error('请选择执行模型')
    const readyAt = new Date(when.value).getTime()
    if (kind === 'reminder' && !(readyAt > Date.now())) throw new Error('请选未来的时间')
    if (kind === 'group') {
      const members = [...tasks].filter(([, input]) => input.value.trim())
        .map(([model, input]) => ({ model, focus: input.value }))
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
  fields.append(checks)
  const text = field('内容', 'textarea', '记得起来活动一下')
  const duties = el('div', undefined, 'duties')
  fields.append(duties)
  const lead = field('最后由谁汇总', 'select')
  const when = field('提醒时间', 'datetime-local', localDate(Date.now()+60000))
  when.step = 1
  const info = el('p')
  fields.append(info)

  function chooseKind() {
    const k = kindField.value
    const reminder = k === 'reminder'
    device.parentElement.hidden = k === 'group'
    text.parentElement.hidden = !['model','reminder','group'].includes(k)
    duties.hidden = lead.parentElement.hidden = k !== 'group'
    when.parentElement.hidden = !reminder
    checks.hidden = k !== 'model'
    action.parentElement.hidden = k !== 'action'
    if ((k === 'model' || k === 'group') && text.value === '记得起来活动一下') text.value = ''
    text.placeholder = k === 'group' ? '共同目标，如评估这个改动的可行性' : ''
    info.textContent = {
      inventory: '统计已授权目录顶层的普通文件和文件夹，不读取文件内容。',
      reminder: '小屋服务运行时会按时通知你。重启后会补上到期提醒。',
      action: '只运行设备事先开放的固定动作。',
      model: '多选会分别处理相同委托。每个模型只拿到这段内容，各自返回结果。',
      group: '为 2 至 4 个模型填写分工，留空表示不参与。每人只拿到共同目标和自己的部分。全部完成后，由指定模型再调用一次汇总结果和分歧。',
    }[k]
    cost()
  }
  function cost() {
    const count = [...tasks.values()].filter(i => i.value.trim()).length
    $('#confirm').textContent = kindField.value === 'group' ? '开始 · ' + (count+1) + ' 次调用' : '开始'
  }
  duties.oninput = cost
  function changeDevice() {
    const d = state.devices.find(entry => entry.id === device.value)
    const kinds = [['inventory','盘点工作目录']]
    if (d.id === 'local') kinds.push(['reminder','定时提醒'])
    if (d.actions.length) kinds.push(['action','运行已配置的动作'])
    if (d.models.length) kinds.push(['model','交给模型处理'])
    if (state.chatModels.length >= 2) kinds.push(['group','多模型分工与汇总'])
    options(kindField, kinds)
    options(action, d.actions.map(a => [a,a]))
    options(lead, state.chatModels.map(m => [m,m]))
    tasks.clear()
    duties.replaceChildren(...state.chatModels.map((m, i) => {
      const label = el('label', m + ' 的分工')
      const input = el('input')
      input.maxLength = 250
      input.value = ['提出可执行方案和取舍','独立核对约束，查找反例与验证办法'][i] || ''
      input.placeholder = '留空跳过'
      tasks.set(m, input)
      label.append(input)
      return label
    }))
    checks.replaceChildren(...d.models.map((m, i) => {
      const label = el('label', undefined, 'pair')
      const input = el('input')
      input.type = 'checkbox'
      input.value = m
      input.checked = i === 0
      label.append(input, m)
      return label
    }))
    chooseKind()
  }
  device.onchange = changeDevice
  kindField.onchange = chooseKind
  changeDevice()
}

export function revise(job, done) {
  form('更新委托', '重新安排', async () => {
    const patch = { text: text.value }
    if (when) {
      patch.readyAt = new Date(when.value).getTime()
      if (!(patch.readyAt > Date.now())) throw new Error('请选未来的时间')
    }
    await request('change', { id: job.id, revision: job.revision, op: 'revise', patch })
    await done()
  })
  const text = field('新内容', 'textarea', job.input.text)
  const when = job.kind === 'reminder' ? field('提醒时间','datetime-local',localDate(job.readyAt)) : null
  if (when) when.step = 1
  fields.append(el('p','会创建新的版本。之前的执行结果不会覆盖新要求。已发生的操作无法撤销。'))
}

export function stage(stageId) {
  form('公开直播台', '公开 20 秒', async () => {
    await request('stage', { role: role.value, text: text.value })
  })
  const link = el('a','预览 OBS 字幕页 ↗')
  const url = location.origin + '/live?stage=' + encodeURIComponent(stageId)
  link.href = url + '&preview=1'
  link.target = '_blank'
  link.rel = 'noopener'
  fields.append(link, el('p','在 OBS 浏览器源填入你的舞台地址。只有手动发布的台词会出现在画面中，默认透明。'), el('pre',url))
  const role = field('公开角色', 'select')
  options(role, [['xia','小夏'], ['yu','小雨']])
  const text = field('只写可以公开的内容','textarea')
  text.maxLength = 120
  text.required = true
  fields.append(button('撤下当前台词', async () => {
    await request('stage', { clear: true })
    sheet.close()
  }))
}
