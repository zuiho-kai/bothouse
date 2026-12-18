function el(tag, text, cls) {
  const node = document.createElement(tag)
  if (text != null) node.textContent = text
  if (cls) node.className = cls
  return node
}
function button(text, click, cls = '') {
  const node = el('button', text, cls)
  node.type = 'button'
  node.onclick = click
  return node
}
function field(parent, label, type = 'text') {
  const wrap = el('label', label)
  const input = el(type === 'select' ? 'select' : 'input')
  if (type !== 'select') {
    input.type = type
    input.autocomplete = 'off'
    input.spellcheck = false
  }
  wrap.append(input)
  parent.append(wrap)
  return input
}
function section(title, detail, detailClass) {
  const panel = el('section', null, 'eng-panel')
  panel.append(el('h2', title), el('p', detail, detailClass))
  return panel
}
function row(title, subtitle, badge) {
  const line = el('div', null, 'eng-row')
  const text = el('div', null, 'eng-text')
  text.append(el('strong', title))
  if (badge) text.append(el('span', badge, 'eng-badge'))
  text.append(el('small', subtitle))
  const actions = el('div', null, 'eng-actions')
  line.append(text, actions)
  return { line, actions }
}

export function renderEngines(root, { data, act }) {
  const state = data.engines
  if (!state) {
    root.replaceChildren(el('p', '正在读取可用模型…'))
    return
  }
  const { models, cli, providers, defaultModel, personal } = state
  const label = item => item.provider === 'device' ? item.deviceName + ' / ' + item.model : item.name
  const page = el('div', null, 'eng-scroll')
  const content = el('div', null, 'eng-layout')
  const head = el('header')
  const title = el('h1', '模型连接')
  const count = models.filter(m => m.active).length
  head.append(title, el('p', '可选模型 ' + count + ' 个'))
  const status = el('p', null, 'eng-status')
  status.setAttribute('role', 'status')
  const current = el('section', null, 'eng-active')
  const selected = models.find(item => item.name === defaultModel)
  current.append(el('small', '默认对话'), el('strong', selected ? label(selected) : '本地工具'))
  if (defaultModel) current.append(button('改用本地工具', () => submit({ op: 'default', name: '' })))
  else current.append(el('span', '普通聊天不会调用模型'))
  const left = el('div', null, 'eng-stack')
  const hint = personal ? '还没有模型。可启用本机命令行工具，或添加 API 模型。' : '还没有模型。可在「我的电脑」配对设备，或添加 API 模型。'
  const detail = models.some(item => item.provider !== 'device')
    ? '测试时只发送一条简短请求，不含聊天记录，可能产生费用。'
    : '可在「我的电脑」查看设备状态或解除绑定。'
  const connections = models.length ? section('我的模型', detail) : section('我的模型', hint, 'eng-empty')
  const setup = section('添加 API 模型', '用于对话和后台分工，费用由服务商结算。')
  const toolHelp = el('p', '开启智能接单后，聊天时会向模型发送工具定义和可选模型名称。模型可以提议任务，须由你本人确认后才执行。「直达」跳过智能接单。', 'eng-tools-help')
  toolHelp.id = 'eng-tools-help'
  left.append(connections)
  content.append(head, current, toolHelp, status, left, setup)
  page.append(content)
  root.replaceChildren(page)

  let pending = false
  async function submit(payload) {
    if (pending) return
    pending = true
    page.setAttribute('aria-busy', 'true')
    status.textContent = payload.op === 'test' ? '正在测试连接…' : '正在更新…'
    status.classList.remove('eng-error')
    try {
      await act(payload)
      const notice = root.querySelector('.eng-status')
      if (notice) notice.textContent = {
        test: '测试通过，模型已返回文本。', connect: '已添加，您可以测试连接或开始聊天。',
        tools: payload.name + (payload.supportsTools ? ' 已开启智能接单。' : ' 已关闭智能接单。'),
        disconnect: '已断开。', default: '已更新默认对话。', refresh: '已重新检测本机命令。', enable: '已重新启用。',
      }[payload.op]
    } catch (error) {
      status.textContent = error.message
      status.classList.add('eng-error')
      status.scrollIntoView({ block: 'nearest' })
    } finally {
      page.removeAttribute('aria-busy')
      pending = false
    }
  }

  for (const item of models) {
    const { name, provider, active, preset, model, issue, tested } = item
    const device = provider === 'device'
    const command = provider === 'cli' || item.auth === 'cli'
    const price = item.local ? '本机推理' : command ? '使用 CLI 账号额度' : '按服务配置计费'
    const desc = [model || (command ? 'CLI 当前默认模型' : ''), item.auth === 'session' ? '临时密钥' : '', price]
      .filter(Boolean).join(' · ')
    const badge = !active ? issue ? '待连接' : '已断开' : tested ? '测试通过' : name === defaultModel ? '默认' : ''
    const { line, actions } = row(label(item), device ? name + ' · 使用设备上的账号与额度' : issue || desc, badge)
    if (active) {
      if (typeof item.supportsTools === 'boolean') {
        const toggle = button('智能接单', () => submit({ op: 'tools', name, supportsTools: !item.supportsTools }), 'eng-tools')
        toggle.setAttribute('role', 'switch')
        toggle.setAttribute('aria-label', name + ' 的智能接单')
        toggle.setAttribute('aria-checked', String(item.supportsTools))
        toggle.setAttribute('aria-describedby', toolHelp.id)
        actions.append(toggle)
      }
      if (name !== defaultModel) actions.append(button('设为默认', () => submit({ op: 'default', name })))
      if (!device) actions.append(button('测试连接', () => submit({ op: 'test', name })))
    } else if (preset) actions.append(button('重新启用', () => submit({ op: 'enable', name })))
    else if (command) actions.append(button('重试', () => submit({ op: 'connect', provider })))
    else actions.append(button('补充设置', () => edit(item)))
    if ((!preset || active) && !device)
      actions.append(button(active ? '断开' : '移除', () => submit({ op: 'disconnect', name }), 'eng-remove'))
    connections.append(line)
  }

  if (personal) {
    const tools = section('本机命令行', '仅检查 PATH，不启动程序或读取账号。请在终端中登录。')
    tools.append(button('重新检测', () => submit({ op: 'refresh' }), 'eng-rescan'))
    for (const tool of cli) {
      const existing = models.find(m => m.name === tool.id)
      const detail = tool.installed ? '调用将使用已登录账号的额度' : '未找到本机可执行文件'
      const { line, actions } = row(tool.title, detail, tool.installed ? '已安装' : '')
      if (tool.installed && !existing)
        actions.append(button('启用', () => submit({ op: 'connect', provider: tool.id })))
      else if (existing) actions.append(el('small', existing.active ? '已添加' : '在上方恢复'))
      tools.append(line)
    }
    left.append(tools)
  } else left.append(section('共享服务', '请用自己的临时密钥连接官方服务。本机命令行需要在个人电脑的工作端启用。'))

  const form = el('form')
  const vendor = field(form, '服务商', 'select')
  for (const p of providers) vendor.add(new Option(p.title, p.id))
  const url = field(form, '基础地址', 'url')
  url.placeholder = 'http://127.0.0.1:8000/v1'
  const model = field(form, '模型 ID')
  model.required = true
  model.maxLength = 150
  const name = field(form, '连接名称（可选）')
  name.placeholder = '默认使用模型 ID'
  name.maxLength = 64
  const auth = field(form, '密钥来源', 'select')
  const key = field(form, '临时密钥', 'password')
  key.autocomplete = 'new-password'
  key.maxLength = 4096
  const note = el('p', null, 'eng-note')
  form.append(note)
  const tools = field(form, '开启智能接单', 'checkbox')
  tools.parentElement.className = 'eng-check'
  tools.setAttribute('aria-describedby', toolHelp.id)
  form.append(el('p', '仅在模型支持工具调用时开启。模型提议的任务需你确认。', 'eng-note'))
  const check = field(form, '连接后设为默认对话', 'checkbox')
  check.parentElement.className = 'eng-check'
  const add = el('button', '添加模型', 'eng-submit')
  add.type = 'submit'
  form.append(add)
  setup.append(form)

  function syncAuth() {
    const selected = providers.find(p => p.id === vendor.value)
    key.value = ''
    key.required = auth.value === 'session'
    key.parentElement.hidden = !key.required
    note.textContent = key.required ? '密钥只保留在当前服务的内存中。重启后需要重新输入。'
      : auth.value === 'none' ? '仅用于无需认证的服务。请确认地址可信。'
        : selected.url ? '启动小屋前设置 ' + selected.env + '。浏览器无法读取变量值。'
          : '请在启动前设置 BOTHOUSE_COMPATIBLE_API_KEY 和与上方一致的 BOTHOUSE_COMPATIBLE_BASE_URL。'
  }
  function syncVendor() {
    const selected = providers.find(p => p.id === vendor.value)
    const custom = selected.id === 'compatible'
    tools.checked = false
    url.parentElement.hidden = !custom
    url.required = custom
    url.value = ''
    model.value = ''
    model.placeholder = selected.example
    auth.replaceChildren()
    if (personal) auth.add(new Option('服务器环境变量', 'env'))
    auth.add(new Option('仅本次运行使用临时密钥', 'session'))
    if (custom) auth.add(new Option('无需密钥', 'none'))
    syncAuth()
  }
  function edit(item) {
    vendor.value = item.provider
    syncVendor()
    name.value = item.name
    model.value = item.model
    tools.checked = item.supportsTools === true
    if (item.provider === 'compatible') url.value = item.baseUrl
    auth.value = item.auth
    syncAuth()
    setup.scrollIntoView({ block: 'start' })
    if (key.required) key.focus()
  }
  vendor.onchange = syncVendor
  auth.onchange = syncAuth
  syncVendor()
  form.onsubmit = event => {
    event.preventDefault()
    const payload = { op: 'connect', provider: vendor.value, name: name.value.trim(), model: model.value.trim(),
      auth: auth.value, makeDefault: check.checked, supportsTools: tools.checked }
    if (url.required) payload.baseUrl = url.value.trim()
    if (key.required) payload.key = key.value.trim()
    key.value = ''
    return submit(payload)
  }
}
