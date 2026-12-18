import { icon } from './ui.mjs'

const views = new WeakMap()

function el(tag, text, cls) {
  const node = document.createElement(tag)
  if (text) node.textContent = text
  if (cls) node.className = cls
  return node
}

function button(text, fn, cls = '') {
  const item = el('button', text, cls)
  item.type = 'button'
  item.onclick = fn
  return item
}

function monitor() {
  const mark = el('span', '', 'bl-monitor')
  mark.append(icon('laptop'))
  return mark
}

function build(root, data) {
  const page = el('section', '', 'bh-links')
  const wrap = el('div', '', 'bl-wrap')
  const heading = el('header')
  const title = el('div')
  title.append(el('h2','我的电脑'),el('p','让自己的电脑接手任务，结果会回到原来的对话。'))
  const count = el('span', '', 'bl-count')
  heading.append(title,count)
  const grid = el('div','','bl-grid')
  const list = el('div','','bl-devices')
  const box = el('section','','bl-pair')
  const status = el('p','','bl-status')
  status.setAttribute('role','status')
  grid.append(list,box)
  wrap.append(heading,status,grid)
  page.append(wrap)
  root.replaceChildren(page)

  let invitation, confirm, timer, act, rows = []
  const host = URL.parse(data.publicOrigin || location.origin)
  const remote = host?.protocol === 'https:' && !['localhost','127.0.0.1','[::1]'].includes(host.hostname)
  const command = 'node next/hive/pair.mjs' + (remote ? ' --url ' + host.origin : '')

  async function perform(payload) {
    status.textContent = ''
    try { return await act(payload) }
    catch (error) {
      status.textContent = error.message
      status.scrollIntoView({ block:'nearest' })
    }
  }
  function copy(label, value) {
    return button(label, async event => {
      const copyButton = event.currentTarget
      try {
        await navigator.clipboard.writeText(value)
        copyButton.textContent = '已复制'
        setTimeout(() => { copyButton.textContent = label }, 1800)
      } catch { status.textContent = '无法写入剪贴板，请选中文字手动复制。' }
    }, 'bl-secondary')
  }
  function form() {
    clearInterval(timer)
    invitation = null
    const field = el('label','电脑名称')
    const name = el('input')
    name.required = true
    name.placeholder = '例如，书房电脑'
    name.maxLength = 32
    name.autocomplete = 'off'
    field.append(name)
    const start = el('button','生成配对码','bl-primary')
    const panel = el('form')
    panel.append(field,start)
    panel.onsubmit = async event => {
      event.preventDefault()
      const label = name.value.trim()
      if (!label) return name.focus()
      start.disabled = true
      const result = await perform({ op:'issue', name:label })
      start.disabled = false
      if (result?.code) showCode({ ...result,name:label })
    }
    box.replaceChildren(el('h3','连接新电脑'),el('p','在目标电脑上准备好 BotHouse 和 Node.js 24.5 或更高版本。'),panel)
    guide()
  }
  function guide() {
    const section = el('div','','bl-guide')
    const line = el('div','','bl-line')
    line.append(el('strong','在目标电脑的项目根目录运行'),copy('复制命令',command))
    section.append(line,el('code',command))
    if (!remote) {
      section.append(el('p','连接另一台电脑需要小屋的 HTTPS 地址。当前的 localhost 只适用于本机。','bl-warn'),
        el('p','本机测试时，按提示输入 ' + location.origin + '。'))
    }
    section.append(el('p','按提示选择允许盘点的文件夹，决定是否启用 Claude 或 Codex，再输入配对码。'),
      el('p','默认只能盘点顶层文件名和调用所选 CLI。如需编辑，请在命令后加 --allow-edits 并选择 Claude 或 Codex。任务限于授权目录及其子目录。'),
      el('p','调用模型会用到目标电脑的账号与额度。请保持运行窗口开启。'))
    box.append(section)
  }
  function showCode(item) {
    invitation = item
    const remaining = el('small')
    const line = el('div','','bl-line')
    line.append(el('code',item.code,'bl-code'),copy('复制配对码',item.code))
    const cancel = button('撤销配对码',async () => {
      const result = await perform({ op:'cancel' })
      if (result?.ok) form()
    },'bl-subtle')
    box.replaceChildren(el('h3','连接 ' + item.name),line,remaining,el('p','仅在自己的电脑上输入，不要发到群聊。'),cancel)
    guide()
    const tick = () => {
      if (!page.isConnected) return clearInterval(timer)
      const seconds = Math.ceil((item.expiresAt - Date.now()) / 1000)
      if (seconds <= 0) {
        form()
        status.textContent = '配对码已过期，请重新生成。'
      } else remaining.textContent = '一次有效 · 剩余 ' + Math.floor(seconds / 60) + ' 分 ' + seconds % 60 + ' 秒'
    }
    timer = setInterval(tick,1000)
    tick()
  }

  function card(device) {
    const tile = el('article', '', device.online ? 'bl-online' : '')
    const label = el('div','','bl-id')
    label.append(el('h3',device.name), el('small',device.id))
    const heading = el('div','','bl-line')
    heading.append(monitor(),label,el('span',device.online ? '在线' : '离线','bl-badge'))
    const metrics = el('div','','bl-metrics')
    const seen = device.lastSeen == null ? '等待连接' : new Date(device.lastSeen).toLocaleString('zh-CN',{month:'numeric',day:'numeric',hour:'2-digit',minute:'2-digit',second:'2-digit'})
    const delay = device.online && device.latencyMs != null ? device.latencyMs + ' ms' : '未测'
    metrics.append(el('span','最近心跳 · ' + seen),el('span','往返延迟 · ' + delay))
    const tags = el('div','','bl-tags')
    for (const name of ['目录盘点', ...device.actions, ...device.models, ...(device.editable ? ['可编辑'] : [])]) tags.append(el('span',name))
    tile.append(heading,metrics,tags)
    if (device.configured) {
      tile.append(el('small','来自服务配置，请在配置中管理这台电脑。'))
    } else if (confirm === device.id) {
      const actions = el('div','','bl-confirm')
      actions.append(button('保留连接',() => { confirm = null; draw() },'bl-secondary'),
        button('确认解绑', async event => {
          event.currentTarget.disabled = true
          const result = await perform({ op:'unlink', id:device.id })
          if (result?.ok) rows = rows.filter(d => d.id !== device.id)
          confirm = null
          draw()
        },'bl-danger'))
      tile.append(el('p','解绑后这台电脑不能再领取任务。正在执行的操作可能已经生效，未完成的任务需要核对。','bl-warn'),actions)
    } else tile.append(button('解除绑定',() => { confirm = device.id; draw() },'bl-subtle'))
    return tile
  }
  function draw() {
    count.textContent = rows.filter(d => d.online).length + ' / ' + rows.length + ' 在线'
    list.replaceChildren(...rows.map(card))
    if (!rows.length) {
      const empty = el('div','','bl-empty')
      empty.append(monitor(),el('h3','还没有连接电脑'),el('p','生成一次性配对码，连接后可在「后台任务」中选择执行设备。'))
      list.append(empty)
    }
    list.append(el('p','收到设备请求后显示在线，连续 15 秒无心跳转为离线，重连后自动恢复。','bl-hint'))
  }
  form()
  return {
    page, owner:data.owner,
    update(context) {
      act = context.act
      rows = context.data.links ?? []
      if (invitation && rows.some(device => device.name === invitation.name)) {
        status.textContent = invitation.name + ' 已配对。'
        form()
      }
      draw()
    },
  }
}

export function renderLinks(root, context) {
  let view = views.get(root)
  if (!view || view.owner !== context.data.owner || !root.contains(view.page)) {
    view = build(root, context.data)
    views.set(root,view)
  }
  view.update(context)
}
