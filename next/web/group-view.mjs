// The caller owns routing and polling. Keep the editor and both scroll panes mounted.
const mounted = new WeakMap()
const states = { open: '待认领', running: '进行中', waiting: '待决定', done: '已完成', failed: '未完成' }
const modes = { chat: '群聊', review: '交叉复核', proposals: '多方提案', split: '分工协作' }
const paths = {
  back: 'M20 12H4m7-7-7 7 7 7', add: 'M12 5v14M5 12h14', down: 'm6 9 6 6 6-6',
  close: 'm6 6 12 12M6 18 18 6', send: 'M12 20V4m-7 7 7-7 7 7',
  pause: 'M8 5v14m8-14v14', resume: 'M6 4v16l13-8z', check: 'm5 12 4 4L19 6',
  board: 'M4 4h16v16H4zM9 8v7m6-7v3', right: 'm9 6 6 6-6 6',
  users: 'M13 20v-2a5 5 0 0 0-5-5H7a5 5 0 0 0-5 5v2M11 7a3.5 3.5 0 1 1-7 0 3.5 3.5 0 1 1 7 0Zm4-3a3.5 3.5 0 0 1 0 7m2 3a5 5 0 0 1 5 5v1',
  copy: 'M9 9h11v12H9zM5 16H3V3h12v2', reply: 'M10 5 3 11l7 6v-4c6 0 9 1 11 6-1-9-4-11-11-11z',
  share: 'M14 4h6v6M20 4 10 14M9 5H4v15h15v-5', lock: 'M5 10h14v11H5zM8 10V7a4 4 0 0 1 8 0v3',
  device: 'M3 4h18v13H3zM8 21h8m-4-4v4', edit: 'm15 5 4 4M4 20l5-1L21 7l-4-4L5 15Z',
  work: 'M2 5h8l2 3h10v12H2z', task: 'M3 6h3m4 0h11M3 12h3m4 0h11M3 18h3m4 0h11',
}
function el(tag, cls, ...children) {
  const node = document.createElement(tag)
  if (cls) node.className = cls
  node.append(...children)
  return node
}
function icon(key) {
  const ns = 'http://www.w3.org/2000/svg'
  const svg = document.createElementNS(ns, 'svg')
  const path = document.createElementNS(ns, 'path')
  svg.setAttribute('viewBox', '0 0 24 24')
  svg.setAttribute('aria-hidden', 'true')
  path.setAttribute('d', paths[key])
  svg.append(path)
  return svg
}
function button(text, click, cls = '', symbol) {
  const b = el('button', cls)
  b.type = 'button'
  if (symbol) b.append(icon(symbol))
  if (cls.includes('g-icon') || cls === 'g-person' || cls === 'g-roster') b.title = text
  else b.append(text)
  b.setAttribute('aria-label', text)
  b.onclick = click
  return b
}
function stamp(value) {
  if (!value) return ''
  const date = new Date(value)
  const day = date.toDateString() === new Date().toDateString() ? '' : (date.getMonth() + 1) + '/' + date.getDate() + ' '
  return day + date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
}
function avatar(name, id) {
  const initial = el('span', 'g-avatar', Array.from(name)[0]?.toUpperCase() || '?')
  initial.dataset.tone = String(Array.from(id).reduce((n, c) => n + c.codePointAt(0), 0) % 5)
  initial.setAttribute('aria-hidden', 'true')
  return initial
}
function createView(root, groupId) {
  let context, group, agents, devices, members, messages
  let recipient = 'all', quote, busy = false, timer, signature, pinned = true
  const name = id => id === 'user' ? '你' : agents.get(id)?.name || id
  const device = id => devices.get(agents.get(id)?.device)?.name || agents.get(id)?.device || ''
  const face = id => avatar(name(id), id)
  const page = el('div', 'bh-group')
  const heading = el('h1')
  const meta = el('div', 'g-caption')
  const roster = button('群成员', () => showMembers(), 'g-roster')
  const pause = button('暂停', () => change({ op: group.paused ? 'resume' : 'pause' }), 'g-quiet')
  const header = el('header', 'g-header', button('返回蜂巢', () => context.back(), 'g-icon', 'back'),
    el('div', 'g-title', heading, meta), roster, pause)
  const count = el('span', 'g-count')
  const segments = el('div', 'g-track')
  const tasks = el('div', 'g-tasks')
  const fold = button('任务看板', () => {
    tasks.hidden = !tasks.hidden
    fold.setAttribute('aria-expanded', String(!tasks.hidden))
    if (pinned) log.scrollTop = log.scrollHeight
  }, 'g-fold', 'down')
  fold.setAttribute('aria-expanded', 'true')
  fold.append(count)
  const board = el('section', 'g-board', el('div', 'g-boardbar', fold, segments,
    button('加一件事', () => taskForm('task'), 'g-quiet', 'add')), tasks)
  const people = el('aside', 'g-people')
  const log = el('div', 'g-log')
  log.setAttribute('role', 'log')
  log.setAttribute('aria-label', '群聊消息')
  log.tabIndex = 0
  const recent = button('查看新消息', () => scrollEnd(), 'g-new', 'down')
  recent.hidden = true
  log.onscroll = () => {
    pinned = log.scrollHeight - log.clientHeight - log.scrollTop < 32
    if (pinned) recent.hidden = true
  }
  function scrollEnd() {
    pinned = true
    log.scrollTop = log.scrollHeight
    recent.hidden = true
  }
  const targets = el('div', 'g-targets')
  const quoted = el('div', 'g-quoted')
  const input = el('textarea')
  input.rows = 2
  input.maxLength = 4000
  input.setAttribute('aria-label', '群聊消息')
  input.onkeydown = event => {
    if (event.key === 'Enter' && !event.shiftKey && !event.isComposing) {
      event.preventDefault()
      send()
    }
  }
  const hint = el('span', 'g-hint')
  const privacy = el('input')
  privacy.type = 'checkbox'
  const privateLabel = el('label', 'g-private', privacy, '单独传话')
  const submit = button('发送', send, 'g-send', 'send')
  input.oninput = () => { submit.disabled = busy || !input.value.trim() }
  const composer = el('div', 'g-compose', targets, el('div', 'g-box', quoted, input,
    el('div', 'g-foot', hint, privateLabel, submit)))
  const chat = el('section', 'g-chat', log, recent)
  const dialog = el('dialog', 'g-dialog')
  const notice = el('div', 'g-toast')
  notice.setAttribute('role', 'status')
  page.append(header, el('div', 'g-body', el('main', 'g-stream', board, chat, composer), people), dialog, notice)
  root.replaceChildren(page)

  function notify(text) {
    clearTimeout(timer)
    notice.textContent = text
    timer = setTimeout(() => { notice.textContent = '' }, 3000)
  }
  async function copy(text) {
    try {
      await navigator.clipboard.writeText(text)
      notify('已复制原文')
    } catch { notify('无法访问剪贴板，请选中原文复制。') }
  }
  async function change(payload) {
    if (busy) return false
    busy = true
    pause.disabled = submit.disabled = true
    const error = dialog.querySelector('.g-error')
    if (error) error.textContent = ''
    try {
      const updated = await context.act({ id: groupId, requestId: crypto.randomUUID(), ...payload })
      if (updated && updated.updatedAt >= group.updatedAt) update(context, updated)
      return true
    } catch (err) {
      if (dialog.open && error) error.textContent = err.message
      else notify(err.message)
      return false
    } finally {
      busy = pause.disabled = false
      input.oninput()
    }
  }
  function target(id) {
    if (quote?.private && recipient !== id) quote = null
    recipient = id
    privacy.checked = false
    updateComposer()
    input.focus({ preventScroll: true })
    targets.querySelector('[aria-pressed=true]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }
  function updateComposer() {
    if (!group.members.includes(recipient)) recipient = 'all'
    for (const b of targets.children) b.setAttribute('aria-pressed', String(b.value === recipient))
    const all = recipient === 'all'
    input.placeholder = all ? '对大家说…' : '对 ' + name(recipient) + ' 说…'
    hint.textContent = group.paused ? '已暂停，仅记录消息' : all ? '群内留言，不唤起模型' : '只唤起 ' + name(recipient)
    privateLabel.hidden = all
    privacy.disabled = !!quote?.private
    quoted.hidden = !quote
    if (quote) quoted.replaceChildren(el('span', '', '引用 ' + name(quote.from) + ' · ' + quote.text),
      button('取消引用', () => { quote = null; updateComposer() }, 'g-icon', 'close'))
    input.oninput()
  }
  async function send() {
    const text = input.value
    if (!text.trim() || busy) return
    const payload = { op: 'message', text, to: recipient, private: recipient !== 'all' && privacy.checked }
    if (quote) payload.replyTo = quote.id
    if (!await change(payload)) return
    if (input.value === text) input.value = ''
    if (quote?.id === payload.replyTo) quote = null
    updateComposer()
    scrollEnd()
    input.focus({ preventScroll: true })
  }
  function show(title, ...content) {
    const top = el('div', 'g-modal-title', el('h2', '', title), button('关闭', () => dialog.close(), 'g-icon', 'close'))
    const error = el('p', 'g-error')
    error.setAttribute('role', 'alert')
    dialog.replaceChildren(top, ...content, error)
    dialog.setAttribute('aria-label', title)
    if (!dialog.open) dialog.showModal()
    dialog.scrollTop = 0
  }
  function form(title, label, controls, payload) {
    const save = el('button', 'g-primary', label)
    save.type = 'submit'
    const form = el('form', 'g-form', ...controls, el('div', 'g-buttons', save))
    form.onsubmit = async event => {
      event.preventDefault()
      save.disabled = true
      if (await change(payload())) dialog.close()
      save.disabled = false
    }
    show(title, form)
    form.querySelector('input,textarea,select')?.focus()
  }
  function showMembers() {
    show('群成员', memberList())
  }
  function memberList() {
    const list = el('div', 'g-list')
    for (const agent of members) {
      const b = button('点名 ' + agent.name, () => {
        dialog.close()
        target(agent.id)
      }, 'g-person')
      b.append(face(agent.id), el('span', 'g-grow', el('strong', '', agent.name),
        el('small', '', [device(agent.id), agent.model].filter(Boolean).join(' · '))))
      const status = { online: '在线', idle: '空闲', busy: '忙碌', offline: '离线', running: '执行中' }[agent.status]
      if (status) b.append(el('small', 'g-status g-' + agent.status, status))
      b.title = [agent.name, device(agent.id), agent.model].filter(Boolean).join(' · ')
      list.append(b)
    }
    const others = [...agents.values()].filter(a => !group.members.includes(a.id))
    if (others.length) list.append(button('添加成员', () => {
      const select = el('select')
      for (const a of others) select.add(new Option(a.name + ' · ' + device(a.id), a.id))
      form('添加成员', '加入群聊', [el('label', '', '选择成员', select)], () => ({ op: 'join', members: [select.value] }))
    }, 'g-quiet', 'add'))
    return list
  }
  function brief(task, op) {
    return { op, taskId: task.id, revision: task.revision }
  }
  function taskForm(op, task) {
    const adding = op === 'task', editing = op === 'edit'
    const fields = []
    const title = el('input')
    title.value = task?.title || ''
    title.required = true
    title.maxLength = 120
    title.placeholder = '例如，核对周末开放时间'
    const detail = el('textarea')
    detail.rows = 4
    detail.maxLength = 4000
    detail.value = task?.detail || ''
    if (adding || editing) fields.push(el('label', '', '任务名称', title), el('label', '', '具体要求', detail))
    const who = el('select')
    if (adding) who.add(new Option('先不指派，等待认领', ''))
    for (const a of members) who.add(new Option(a.name + ' · ' + device(a.id), a.id))
    if (task?.assignee) {
      if (op === 'assign') {
        for (const option of who.options) option.disabled = option.value === task.assignee
        who.value = members.find(a => a.id !== task.assignee)?.id || ''
      } else who.value = task.assignee
      who.disabled = op === 'claim'
    }
    if (!adding && !editing) who.required = true
    if (!editing) fields.push(el('label', '', '执行成员', who))
    const prerequisite = el('select')
    if (adding && group.tasks.length) {
      prerequisite.add(new Option('无需等待', ''))
      for (const t of group.tasks) prerequisite.add(new Option(t.title, t.id))
      fields.push(el('label', '', '前置任务', prerequisite))
    }
    const label = { task: '加一件事', edit: '修改要求', claim: '认领任务', assign: '转派任务' }[op]
    form(label, { task: '创建任务', edit: '保存要求', claim: '确认认领', assign: '确认转派' }[op], fields, () => {
      const payload = task ? brief(task, op) : { op }
      if (adding || editing) Object.assign(payload, { title: title.value, detail: detail.value })
      if (prerequisite.value) payload.dependsOn = [prerequisite.value]
      if (who.value && !editing) payload.assignee = who.value
      return payload
    })
  }
  function claimable(task) {
    return !group.paused && task.status === 'open' && members.length &&
      task.dependsOn.every(id => group.tasks.some(t => t.id === id && t.status === 'done'))
  }
  function share(title, body) {
    dialog.close()
    context.share({ title, body, source: '蜂巢 · ' + group.title })
  }
  function details(task) {
    const actions = el('div', 'g-buttons')
    function comment(op, label) {
      const text = el('textarea')
      text.rows = 4
      text.maxLength = 4000
      text.required = true
      form(label, '提交', [el('label', '', task.blocker || task.title, text)], () => ({ ...brief(task, op), text: text.value }))
    }
    if (task.status === 'waiting') actions.append(button('给出决定', () => comment('decide', '给出决定'), 'g-primary'))
    if (claimable(task)) actions.append(button('认领', () => taskForm('claim', task), 'g-primary'))
    actions.append(button('补一句', () => comment('supplement', '补充要求'), 'g-quiet', 'reply'),
      button('修改要求', () => taskForm('edit', task), 'g-quiet', 'edit'))
    if (members.some(a => a.id !== task.assignee)) actions.append(button('转派', () => taskForm('assign', task), 'g-quiet'))
    const view = el('div', 'g-detail', el('div', 'g-taskmeta', badge(task), 'v' + task.revision,
      name(task.assignee) || '未指派', stamp(task.updatedAt)), el('p', '', task.detail))
    if (task.blocker) view.append(el('div', 'g-alert', '卡点 · ' + task.blocker))
    if (task.error) view.append(el('div', 'g-error', '未完成 · ' + task.error))
    if (task.update) view.append(el('p', '', '进度 · ' + task.update))
    if (task.decision) view.append(el('p', '', '决定 · ' + task.decision))
    for (const id of task.dependsOn) {
      const source = group.tasks.find(t => t.id === id)
      if (source) view.append(button('前置 · ' + source.title + ' · ' + states[source.status], () => details(source), 'g-quiet'))
    }
    view.append(actions)
    for (const result of task.results.toReversed()) {
      const copyReceipt = button('复制原文', () => copy(result.text), 'g-quiet', 'copy')
      view.append(el('div', 'g-receipt',
        el('h3', '', (result.revision === task.revision ? '交付回执' : '历史回执') + ' · v' + result.revision),
        el('small', '', name(result.from) + ' · ' + stamp(result.at)),
        el('p', '', result.text), el('div', 'g-buttons', copyReceipt,
          button('转为论坛草稿', () => share(task.title, result.text), 'g-quiet', 'share'))))
    }
    const events = group.messages.filter(m => m.taskId === task.id)
    if (events.length) view.append(el('h3', '', '进度记录'))
    for (const m of events.toReversed()) if (m.type !== 'deliver') view.append(el('div', 'g-event', el('small', '', stamp(m.at) + ' · ' + name(m.from)),
      el('p', '', m.text)))
    show(task.title, view)
  }
  function badge(task) {
    const status = task.status === 'open' && task.assignee ? '待开始' : states[task.status]
    return el('span', 'g-badge g-' + task.status, task.status === 'running' ? task.progress + '%' : status)
  }
  function renderBoard() {
    const done = group.tasks.filter(t => t.status === 'done').length
    count.textContent = done + ' / ' + group.tasks.length
    segments.replaceChildren()
    const rows = []
    for (const task of group.tasks) {
      segments.append(el('span', 'g-' + task.status))
      const row = el('div', 'g-task')
      const open = button(task.title, () => details(task), 'g-task-open')
      open.replaceChildren(el('span', 'g-dot g-' + task.status, ...(task.status === 'done' ? [icon('check')] : [])),
        el('span', 'g-grow', el('strong', '', task.title)), badge(task))
      const sub = task.blocker || task.error || task.update || task.detail
      if (sub) open.querySelector('.g-grow').append(el('small', '', sub))
      const owner = el('span', 'g-owner')
      if (task.assignee) owner.append(face(task.assignee), el('span', '', name(task.assignee)))
      else owner.append('未指派')
      open.append(owner, el('time', '', stamp(task.updatedAt)))
      row.append(open)
      const claim = claimable(task)
      if (task.status === 'waiting') row.append(button('决定', () => details(task), 'g-choose'))
      else if (claim) row.append(button('认领', () => taskForm('claim', task), 'g-quiet'))
      else row.append(button('查看任务 · ' + task.title, () => details(task), 'g-icon', 'right'))
      rows.push(row)
    }
    if (!rows.length) rows.push(el('p', 'g-empty', '还没有任务，先聊聊，或加一件事。'))
    const top = tasks.scrollTop
    tasks.replaceChildren(...rows)
    tasks.scrollTop = top
  }
  const bubbles = new Map()
  function quoteText(m) {
    if (!m) return el('span', 'g-caption', '原消息不在当前记录里')
    return button(name(m.from) + ' · ' + m.text.slice(0, 100), () => {
      const bubble = bubbles.get(m.id)
      bubble?.scrollIntoView({ block: 'center' })
      bubble?.focus({ preventScroll: true })
    }, 'g-quote')
  }
  function bubble(m) {
    const mine = m.from === 'user'
    const line = el('article', 'g-message' + (mine ? ' g-mine' : ''))
    line.tabIndex = -1
    if (m.type !== 'message') {
      line.className = 'g-update' + (['block', 'fail'].includes(m.type) ? ' g-issue' : '')
      const task = group.tasks.find(t => t.id === m.taskId)
      const text = m.type === 'deliver' && task ? '完成了「' + task.title + '」' : m.text
      const brief = [name(m.from), text].filter(Boolean).join(' · ')
      line.append(el('time', '', stamp(m.at)), task
        ? button(brief, () => details(group.tasks.find(t => t.id === m.taskId)), 'g-activity') : el('span', '', brief))
      return line
    }
    const from = el('div', 'g-author', el('strong', '', name(m.from)))
    if (device(m.from)) from.append(el('small', '', device(m.from)))
    if (m.to !== 'all') from.append(el('span', '', '→ ' + name(m.to)))
    if (m.private) from.append(icon('lock'), '私聊')
    from.append(el('time', '', stamp(m.at)))
    const box = el('div', 'g-bubble')
    if (m.replyTo) box.append(quoteText(messages.get(m.replyTo)))
    const body = el('p', '', m.text)
    box.append(body)
    if (m.text.length > 360 || m.text.split('\n').length > 7) {
      body.className = 'g-short'
      const label = '看原文 · ' + Array.from(m.text).length + ' 字'
      const more = button(label, () => {
        const short = body.classList.toggle('g-short')
        more.textContent = short ? label : '收起原文'
        more.setAttribute('aria-expanded', String(!short))
      }, 'g-more')
      more.setAttribute('aria-expanded', 'false')
      box.append(more)
    }
    const tools = el('div', 'g-tools',
      button('引用回复', () => {
        target(mine ? m.to : m.from)
        quote = m
        privacy.checked = m.private
        updateComposer()
      }, 'g-icon', 'reply'),
      button('复制原文', () => copy(m.text), 'g-icon', 'copy'))
    if (!m.private) tools.append(button('转为论坛草稿', () => share(group.title + ' · ' + name(m.from), m.text), 'g-icon', 'share'))
    if (!mine) line.append(face(m.from))
    line.append(el('div', 'g-content', from, el('div', 'g-textrow', box, tools)))
    return line
  }
  function renderMessages() {
    const atEnd = pinned
    const last = log.lastElementChild
    const empty = el('div', 'g-empty-chat', icon('users'), el('strong', '', '一起开始吧'),
      el('p', '', '发给大家只在群里留言，点选一位成员才会唤起它。'))
    for (const [id, node] of bubbles) if (!messages.has(id)) {
      node.remove()
      bubbles.delete(id)
    }
    if (!group.messages.length) return log.replaceChildren(empty)
    log.querySelector('.g-empty-chat')?.remove()
    for (const m of group.messages) if (!bubbles.has(m.id)) {
      const node = bubble(m)
      bubbles.set(m.id, node)
      log.append(node)
    }
    if (atEnd) scrollEnd()
    else if (log.lastElementChild !== last) recent.hidden = false
  }
  function update(ctx, fresh) {
    if (!group && fresh.members.length===1) {
      recipient=fresh.members[0]
      privacy.checked=true
    }
    context = ctx
    const hive = ctx.data.hive
    const next = JSON.stringify([fresh.updatedAt, fresh.paused, fresh.members, fresh.tasks,
      fresh.messages.length, fresh.messages.at(-1)?.id, hive.agents, hive.devices])
    if (next === signature) return
    signature = next
    group = fresh
    agents = new Map(hive.agents.map(a => [a.id, a]))
    devices = new Map(hive.devices.map(d => [d.id, d]))
    members = group.members.map(id => agents.get(id) || { id, name: id })
    messages = new Map(group.messages.map(m => [m.id, m]))
    heading.textContent = group.title
    const count = new Set(members.map(a => a.device).filter(Boolean)).size
    meta.textContent = modes[group.mode] + ' · ' + members.length + ' 位成员和你 · ' + count + ' 台设备'
    roster.replaceChildren(...members.slice(0, 4).map(a => face(a.id)), icon('users'))
    const action = group.paused ? '恢复' : '暂停'
    pause.replaceChildren(icon(group.paused ? 'resume' : 'pause'), action)
    pause.setAttribute('aria-label', action)
    page.classList.toggle('g-paused', group.paused)
    const info = el('section', 'g-info', el('h3', '', modes[group.mode]))
    if (group.goal) info.append(el('p', '', group.goal))
    if (group.workspace) info.append(el('div', 'g-workspace', icon('work'), group.workspace))
    people.replaceChildren(el('h2', '', '群成员', el('small', '', members.length)), memberList(), info)
    const left = targets.scrollLeft
    targets.replaceChildren(...[{ id: 'all', name: '大家' }, ...members].map(a => {
      const b = button(a.name, () => target(a.id), 'g-target')
      b.prepend(a.id === 'all' ? icon('users') : face(a.id))
      b.value = a.id
      return b
    }))
    targets.scrollLeft = left
    renderBoard()
    renderMessages()
    updateComposer()
  }
  return { update, page, groupId }
}

export function renderGroup(root, context) {
  const group = context.data.hive.groups.find(item => item.id === context.groupId)
  let view = mounted.get(root)
  if (!group) {
    root.replaceChildren(button('返回蜂巢', context.back, 'g-quiet', 'back'))
    mounted.delete(root)
    return
  }
  if (view?.groupId !== group.id) {
    view = createView(root, group.id)
    mounted.set(root, view)
  } else if (view.page.parentNode !== root) root.replaceChildren(view.page)
  view.update(context, group)
}
