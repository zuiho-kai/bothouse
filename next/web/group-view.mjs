import { workflowStatus, reviewPanel } from './workflow-view.mjs'

// The caller owns routing and polling. Keep the editor and both scroll panes mounted.
const mounted = new WeakMap()
const states = { open: '待认领', running: '进行中', waiting: '待决定', done: '已回执', failed: '未完成' }
const modes = { chat: '群聊', review: '交叉复核', proposals: '多方提案', split: '分工协作' }
const paths = {
  back: 'M20 12H4m7-7-7 7 7 7', add: 'M12 5v14M5 12h14', down: 'm6 9 6 6 6-6',
  close: 'm6 6 12 12M6 18 18 6', send: 'M12 20V4m-7 7 7-7 7 7',
  pause: 'M8 5v14m8-14v14', resume: 'M6 4v16l13-8z',
  board: 'M4 4h16v16H4zM9 8v7m6-7v3', right: 'm9 6 6 6-6 6',
  users: 'M13 20v-2a5 5 0 0 0-5-5H7a5 5 0 0 0-5 5v2M11 7a3.5 3.5 0 1 1-7 0 3.5 3.5 0 1 1 7 0Zm4-3a3.5 3.5 0 0 1 0 7m2 3a5 5 0 0 1 5 5v1',
  copy: 'M9 9h11v12H9zM5 16H3V3h12v2', reply: 'M10 5 3 11l7 6v-4c6 0 9 1 11 6-1-9-4-11-11-11z',
  share: 'M14 4h6v6M20 4 10 14M9 5H4v15h15v-5', lock: 'M5 10h14v11H5zM8 10V7a4 4 0 0 1 8 0v3',
  device: 'M3 4h18v13H3zM8 21h8m-4-4v4', edit: 'm15 5 4 4M4 20l5-1L21 7l-4-4L5 15Z',
  work: 'M2 5h8l2 3h10v12H2z', task: 'M3 6h3m4 0h11M3 12h3m4 0h11M3 18h3m4 0h11',
  download: 'M12 3v12m-5-5 5 5 5-5M4 15v5h16v-5', stop: 'M5 5h14v14H5z',
  expand: 'M8 4H4v4m12-4h4v4M4 16v4h4m12-4v4h-4', pulse: 'M3 12h4l3-8 4 16 3-8h4',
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
function avatar(name, id, src) {
  const initial = el('span', 'g-avatar', Array.from(name)[0]?.toUpperCase() || '?')
  initial.dataset.tone = String(Array.from(id).reduce((n, c) => n + c.codePointAt(0), 0) % 5)
  initial.setAttribute('aria-hidden', 'true')
  if (src) {
    const image = el('img')
    image.alt = ''
    image.onload = () => initial.replaceChildren(image)
    image.src = src
  }
  return initial
}
function download(task, result) {
  const link = el('a')
  link.href = URL.createObjectURL(new Blob([result.text], { type: 'text/plain;charset=utf-8' }))
  link.download = task.title.replace(/[<>:"/\\|?*]/g, '_') + '-v' + result.revision + '.txt'
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}
function createView(root, groupId) {
  let context, group, agents, devices, members, messages, session, inspecting
  let recipient = 'all', quote, busy = false, timer, signature, pinned = true
  const name = id => id === 'user' ? '你' : agents.get(id)?.name || id
  const device = id => group.mirror ? '' : devices.get(agents.get(id)?.device)?.name || agents.get(id)?.device || ''
  const face = id => avatar(name(id), id, agents.get(id)?.avatar)
  const eligible = a => group.workflow ? a.kind === 'model' : group.mode === 'chat' || a.kind !== 'inventory'
  const active = new Map()
  const taskById = id => group.tasks.find(t => t.id === id)
  const toolName = run => run.mode === 'edit' ? '正在编辑 · ' + run.tool : run.tool
  const page = el('div', 'bh-group')
  const heading = el('h1')
  const meta = el('div', 'g-caption')
  const portrait = el('div', 'g-portrait')
  const roster = button('群成员', () => showMembers(), 'g-roster')
  const pause = button('暂停', () => {
    if (!session) return change({ op: group.paused ? 'resume' : 'pause' })
    if (session.status === 'ended') return input.focus()
    form('结束会话？', '确认结束', [el('p', '', '会停止当前工作并保留聊天记录。下次发送消息即可继续。')],
      () => ({ op: 'end-session' }))
  }, 'g-quiet')
  const header = el('header', 'g-header', button('返回蜂巢', () => context.back(), 'g-icon', 'back'),
    portrait, el('div', 'g-title', heading, meta), roster, pause)
  const count = el('span', 'g-count')
  const segments = el('div', 'g-track')
  segments.setAttribute('role', 'img')
  const tasks = el('div', 'g-tasks')
  function setFolded(hidden) {
    tasks.hidden = hidden
    fold.setAttribute('aria-expanded', String(!hidden))
    if (pinned) log.scrollTop = log.scrollHeight
  }
  const fold = button('任务看板', () => setFolded(!tasks.hidden), 'g-fold', 'down')
  fold.setAttribute('aria-expanded', 'true')
  fold.append(count)
  let pending = []
  const attention = button('待处理', () => pending.length === 1 ? openTask(pending[0]) : showPending(), 'g-choose')
  const add = button('加一件事', () => taskForm('task'), 'g-quiet', 'add')
  const review = button('目标验收', showWorkflow, 'g-review')
  const board = el('section', 'g-board', el('div', 'g-boardbar', fold, segments, attention, add), review, tasks)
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
  const resize = new ResizeObserver(() => {
    if (!page.isConnected) {
      dialog.close()
      return resize.disconnect()
    }
    if (pinned) scrollEnd()
  })
  const targets = el('div', 'g-targets')
  const quoted = el('div', 'g-quoted')
  const input = el('textarea')
  input.rows = 1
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
  const remaining = el('small', 'g-remaining')
  input.oninput = () => {
    submit.disabled = busy || !input.value.trim()
    remaining.hidden = input.value.length < input.maxLength - 300
    if (!remaining.hidden) remaining.textContent = input.value.length + ' / ' + input.maxLength
  }
  privacy.onchange = updateComposer
  const working = el('div', 'g-working')
  working.setAttribute('role', 'status')
  const box = el('div', 'g-box', quoted, input, el('div', 'g-foot', hint, remaining, privateLabel, submit))
  const mirror = el('p', 'g-readonly', icon('lock'), '镜像群仅供查看，请回到原设备发送消息和管理任务。')
  const composer = el('div', 'g-compose', working, targets, box, mirror)
  const chat = el('section', 'g-chat', log, recent)
  const dialog = el('dialog', 'g-dialog')
  const groupHash = '#group/' + groupId
  let taskHash
  dialog.onclose = () => {
    // A new destination may already be in the address bar before hashchange.
    if (dialog.open || !page.isConnected) return
    if (location.hash === taskHash) history.replaceState(history.state, '', groupHash)
    taskHash = undefined
  }
  const notice = el('div', 'g-toast')
  notice.setAttribute('role', 'status')
  page.append(header, el('div', 'g-body', el('main', 'g-stream', board, chat, composer), people), dialog, notice)
  root.replaceChildren(page)

  function notify(text) {
    clearTimeout(timer)
    if (dialog.open) dialog.append(notice)
    else page.append(notice)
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
    if (recipient !== id) {
      if (quote?.private) quote = null
      privacy.checked = false
    }
    recipient = id
    updateComposer()
    input.focus({ preventScroll: true })
    targets.querySelector('[aria-pressed=true]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }
  function updateComposer() {
    if (session) recipient = session.agentId
    else if (!group.members.includes(recipient)) recipient = 'all'
    if (session || quote?.private) privacy.checked = true
    for (const b of targets.children) b.setAttribute('aria-pressed', String(b.value === recipient))
    const all = recipient === 'all'
    const direct = !all && privacy.checked
    input.placeholder = all ? '在群里留言…' : (direct ? '私信 ' : '对 ') + name(recipient) + (direct ? '…' : ' 说…')
    box.classList.toggle('g-direct', direct)
    const resume = group.paused && !all
    const label = resume ? '发送并继续' : '发送'
    submit.replaceChildren(icon('send'), label)
    submit.setAttribute('aria-label', label)
    const tip = session ? (session.status === 'ended' ? '发消息继续私聊' : '仅你和 ' + name(recipient) + ' 可见')
      : group.paused ? (all ? '已暂停，仅记录消息' : '将恢复群任务并唤起 ' + name(recipient))
        : all ? '群内留言，不唤起模型' : direct ? '仅对方可见' : '全群可见，只唤起 ' + name(recipient)
    hint.replaceChildren(icon(direct ? 'lock' : all ? 'users' : 'reply'), el('span', '', tip))
    hint.title = tip
    privateLabel.hidden = all || !!session
    privacy.disabled = !!quote?.private
    quoted.hidden = !quote
    if (quote) quoted.replaceChildren(el('span', '', '引用 ' + name(quote.from) + ' · ' + quote.text),
      button('取消引用', () => { quote = null; updateComposer() }, 'g-icon', 'close'))
    input.oninput()
  }
  async function send() {
    const text = input.value
    if (!text.trim() || busy || group.mirror) return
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
    inspecting = null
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
    show('群成员', memberList(), ...syncControls())
  }
  function showWorkflow() {
    const { revision, limit } = group.workflow
    const member = id => [name(id),device(id)].filter(Boolean).join(' · ') || '未指派'
    function extend() {
      const cap = el('input')
      cap.type = 'number'
      cap.required = true
      cap.min = String(limit+1)
      cap.max = '1000'
      cap.value = cap.min
      form('提高执行上限', '确认提高', [
        el('p', '', '当前上限 '+limit+' 次。确认后，等待中的任务可能立即开始。'),
        el('label', '', '新的执行上限', cap),
        el('small', '', '计入每次派发，含点名传话、失败和重试。最多 1000 次。'),
      ], () => ({ op:'extend', revision, limit:cap.valueAsNumber }))
    }
    async function evaluate(status, note) {
      if (await change({ op:'evaluate', revision, status, note })) dialog.close()
    }
    show('目标验收', reviewPanel(group,{ el, button, member, extend, evaluate, openTask }))
  }
  function syncRestriction() {
    if (!context.data.requiresLogin) return '同步前，请在两间小屋设置个人访问码并登录同一账号。'
    if (group.members.length < 2) return '单人聊天不能同步。'
    if (group.messages.some(m => m.private)) return '群内含有私聊、待决定事项或私密决定，不能同步。'
    return ''
  }
  function syncControls() {
    if (session || group.mirror || group.workflow) return []
    const reason = syncRestriction()
    return [reason ? el('small', 'g-policy', reason) :
      button('同步到另一间小屋', syncForm, 'g-quiet', 'device')]
  }
  function syncForm() {
    const address = el('input')
    address.type = 'url'
    address.placeholder = 'http://127.0.0.1:4877'
    const code = el('input')
    code.type = 'password'
    code.autocomplete = 'off'
    code.maxLength = 256
    const send = button('确认同步', async () => {
      const error = dialog.querySelector('.g-error')
      const warn = message => { error.textContent = message }
      const url = address.value.trim()
      const token = code.value
      code.value = ''
      const reason = syncRestriction()
      if (reason) return warn(reason)
      if (!/^http:\/\/(?:127\.0\.0\.1|localhost):\d{1,5}\/?$/i.test(url) || !URL.parse(url)?.port)
        return warn('仅支持本机地址，例如 http://127.0.0.1:4877。')
      if (!token.trim()) return warn('请输入对端个人访问码。')
      send.disabled = address.disabled = code.disabled = true
      error.textContent = ''
      try {
        const { sent } = await context.sync({ kind: 'group', op: 'exchange', ids: [groupId], url, token })
        if (send.isConnected && dialog.open) show('群同步完成',
          el('p', 'g-policy', '「' + group.title + '」已同步 ' + sent + ' 条记录。对端可在蜂巢中查看只读镜像。'))
      } catch (err) {
        error.textContent = err.message
        send.disabled = address.disabled = code.disabled = false
      }
    }, 'g-primary')
    const scope = el('div', 'g-receipt', el('strong', '', '「' + group.title + '」'),
      el('p', '', group.members.length + ' 位成员 · ' + group.tasks.length + ' 项任务 · ' + group.messages.length + ' 条动态'))
    show('同步到另一间小屋', el('div', 'g-form', scope,
      el('p', '', '只同步此群的公开记录和交付内容。接收端须登录你的同一账号，镜像只读。含私聊、卡点或私密决定的群无法同步。'),
      el('label', '', '目标小屋地址', address),
      el('small', '', '只支持本机地址，或已转发到本机端口的本人小屋。'),
      el('label', '', '对端个人访问码', code), el('small', '', '访问码仅供本次同步使用，不会保存。'),
      el('div', 'g-buttons', send)))
    dialog.addEventListener('close', () => { code.value = '' }, { once: true })
    address.focus()
  }
  function memberList() {
    const list = el('div', 'g-list')
    for (const agent of members) {
      if (group.mirror) {
        list.append(el('div', 'g-person', face(agent.id), el('strong', '', agent.name)))
        continue
      }
      const b = button('点名 ' + agent.name, () => {
        dialog.close()
        target(agent.id)
      }, 'g-person')
      b.append(face(agent.id), el('span', 'g-grow', el('strong', '', agent.name),
        el('small', '', [device(agent.id), agent.model].filter(Boolean).join(' · '))))
      const status = { online: '在线', idle: '空闲', busy: '忙碌', offline: '离线', running: '执行中', waiting: '待决定' }[agent.status]
      for (const run of active.get(agent.id) || []) {
        const task = taskById(run.task)
        const item = el('small', 'g-tool', [toolName(run), task?.title].filter(Boolean).join(' · '))
        item.title = item.textContent
        b.querySelector('.g-grow').append(item)
      }
      if (status) b.append(el('small', 'g-status g-' + agent.status, status))
      b.title = [agent.name, device(agent.id), agent.model].filter(Boolean).join(' · ')
      list.append(b)
    }
    if (group.mirror || session || group.workflow || members.length >= 16) return list
    const others = [...agents.values()].filter(a => !group.members.includes(a.id) && eligible(a))
    if (others.length && !group.workflow) list.append(button('添加成员', () => {
      const select = el('select')
      for (const a of others) select.add(new Option(a.name + ' · ' + device(a.id), a.id))
      form('添加成员', '加入群聊', [el('label', '', '选择成员', select)], () => ({ op: 'join', members: [select.value] }))
    }, 'g-quiet', 'add'))
    return list
  }
  function brief(task, op) {
    return { op, taskId: task.id, revision: task.revision }
  }
  function candidates(task) {
    const review = group.workflow?.review
    const independent = task && review?.roles.includes(task.id)
    return members.filter(a => agents.has(a.id) && eligible(a) && (!independent || review.available.includes(a.id)))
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
    const options = candidates(task)
    for (const a of options) who.add(new Option(a.name + ' · ' + device(a.id), a.id))
    if (task?.assignee) {
      if (op === 'assign') {
        for (const option of who.options) option.disabled = option.value === task.assignee
        who.value = options.find(a => a.id !== task.assignee)?.id || ''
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
    return !group.mirror && !group.paused && !task.assignee && task.status === 'open' && candidates(task).length > 0 &&
      task.dependsOn.every(id => group.tasks.some(t => t.id === id && t.status === 'done'))
  }
  function share(title, body, source) {
    dialog.close()
    context.share({ title, body, source: ['蜂巢', group.title, source].filter(Boolean).join(' · ') })
  }
  function taskActivity(task) {
    const runs = active.get(task.assignee) || []
    return runs.filter(run => run.task === task.id).map(toolName).join('、')
  }
  function renderActivity() {
    active.clear()
    const items = []
    if (group.paused || group.mirror || session?.status === 'ended') {
      working.hidden = true
      working.replaceChildren()
      return
    }
    for (const agent of members) {
      const runs = agent.activities ?? (agent.activity ? [agent.activity] : [])
      const current = runs.filter(run => {
        if (run.group !== group.id) return false
        if (!run.task) return true
        const task = taskById(run.task)
        return task?.status === 'running' && task.assignee === agent.id
      })
      active.set(agent.id, current)
      for (const run of current) {
        const task = taskById(run.task)
        const tool = toolName(run)
        const label = [session || tool.startsWith(agent.name) ? '' : agent.name, tool, task?.title].filter(Boolean).join(' · ')
        const item = task ? button(label, () => details(task), 'g-run') : el('span', 'g-run')
        item.replaceChildren(icon('pulse'), el('span', '', label))
        item.title = label
        items.push(item)
      }
    }
    const left = working.scrollLeft
    working.hidden = !items.length
    working.replaceChildren(...items)
    working.scrollLeft = left
  }
  function eventText(m, task) {
    if (!task) return m.text
    if (m.type === 'deliver') return '完成了「' + task.title + '」的交付 · v' + m.revision
    if (m.type === 'claim') return '认领了「' + task.title + '」'
    if (m.type === 'assign') {
      for (const id of group.members) {
        if (m.text.startsWith('转派给 ' + id + ' · ')) return m.text.replace(id, () => name(id))
      }
    }
    return m.text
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
    if (task.assignee && candidates(task).some(a => a.id !== task.assignee))
      actions.append(button('转派', () => taskForm('assign', task), 'g-quiet'))
    const view = el('div', 'g-detail', el('div', 'g-taskmeta', badge(task), 'v' + task.revision,
      el('span', '', name(task.assignee) || '未指派'), el('time', '', stamp(task.updatedAt))), el('p', '', task.detail))
    if (group.workflow?.review?.roles.includes(task.id))
      view.append(el('small', 'g-policy', '初稿作者与各位复核者必须是不同成员。只能转派给尚未承担这些职责的成员。'))
    if (task.blocker) view.append(el('div', 'g-alert', '卡点 · ' + task.blocker))
    if (task.error) view.append(el('div', 'g-error', '未完成 · ' + task.error))
    const tool = taskActivity(task)
    if (tool) view.append(el('p', 'g-tool', icon('pulse'), '当前工具 · ' + tool))
    if (task.update) view.append(el('p', '', '进度 · ' + task.update))
    if (task.decision) view.append(el('p', '', '决定 · ' + task.decision))
    for (const id of task.dependsOn) {
      const source = group.tasks.find(t => t.id === id)
      if (source) view.append(button('前置 · ' + source.title + ' · ' + states[source.status], () => details(source), 'g-quiet'))
    }
    if (!group.mirror) view.append(actions)
    for (const result of task.results.toReversed()) {
      const source = [name(result.from), device(result.from), 'v' + result.revision, stamp(result.at)].filter(Boolean).join(' · ')
      const tools = el('div', 'g-buttons', button('复制原文', () => copy(result.text), 'g-quiet', 'copy'),
        button('下载文字回执', () => download(task, result), 'g-quiet', 'download'))
      if (!group.mirror) tools.append(button('转为论坛草稿', () => share(task.title, result.text, source), 'g-quiet', 'share'))
      view.append(el('div', 'g-receipt',
        el('h3', '', (result.revision === task.revision ? '交付回执' : '历史回执') + ' · v' + result.revision),
        el('small', '', '来源 · ' + source),
        el('p', '', result.text), tools))
    }
    const events = group.messages.filter(m => m.taskId === task.id)
    if (events.length) view.append(el('h3', '', '进度记录'))
    for (const m of events.toReversed()) if (m.type !== 'deliver') view.append(el('div', 'g-event', el('small', '', stamp(m.at) + ' · ' + name(m.from)),
      el('p', '', eventText(m, task))))
    show(task.title, view)
    inspecting = task.id
    taskHash = groupHash + '/' + encodeURIComponent(task.id)
    if (location.hash !== taskHash) history.replaceState(history.state, '', taskHash)
  }
  function badge(task) {
    if (task.status === 'done') return el('span', 'g-badge g-done', states.done,
      ...(group.workflow?.verdict ? [] : [el('span', '', '待核实')]))
    const status = task.status === 'open' && task.assignee ? (group.paused ? '已暂停' : '待开始') : states[task.status]
    return el('span', 'g-badge g-' + task.status, task.status === 'running' && task.progress ? task.progress + '%' : status)
  }
  function reveal(task) {
    if (tasks.hidden) setFolded(false)
    const row = tasks.children[group.tasks.indexOf(task)]
    tasks.scrollTop += row.getBoundingClientRect().top - tasks.getBoundingClientRect().top
  }
  function openTask(task) {
    reveal(task)
    details(task)
  }
  function showPending() {
    if (!pending.length) return dialog.close()
    const list = el('div', 'g-detail g-pending')
    for (const task of pending) {
      const item = button(states[task.status] + ' · ' + task.title, () => openTask(task), 'g-person')
      item.replaceChildren(badge(task), task.title)
      list.append(item)
    }
    show('待处理', list)
  }
  function arrive(taskId) {
    dialog.close()
    if (session) return
    const task = taskById(taskId)
    if (task) return openTask(task)
    if (taskId) notify('找不到这项任务，已打开群看板。')
    const first = pending.find(item => item.status === 'waiting') || pending[0]
    if (first && !tasks.hidden) reveal(first)
  }
  function renderBoard() {
    review.hidden = !group.workflow
    if (group.workflow) {
      const { used, limit, blocked } = group.workflow
      const state = workflowStatus(group)
      review.classList.toggle('g-capped',blocked)
      review.replaceChildren(el('strong','','目标验收'),el('span','g-usage',used+' / '+limit+' 次'),
        el('span','',state),icon('right'))
      review.setAttribute('aria-label','目标验收 · '+state+' · 已派发 '+used+' / '+limit+' 次')
    }
    const done = group.tasks.filter(t => t.status === 'done').length
    count.textContent = done + ' / ' + group.tasks.length
    segments.setAttribute('aria-label', '已回执 ' + done + ' 项，共 ' + group.tasks.length + ' 项')
    pending = group.mirror ? [] : group.tasks.filter(t => t.status === 'waiting' || t.status === 'failed')
    attention.hidden = !pending.length
    attention.textContent = '待处理 ' + pending.length
    attention.setAttribute('aria-label', attention.textContent)
    segments.replaceChildren()
    const rows = []
    for (const task of group.tasks) {
      segments.append(el('span', 'g-' + task.status))
      const row = el('div', 'g-task')
      const open = button(task.title, () => details(task), 'g-task-open')
      open.replaceChildren(el('span', 'g-dot g-' + task.status, ...(task.status === 'done' ? [icon('task')] : [])),
        el('span', 'g-grow', el('strong', '', task.title)), badge(task))
      const tool = taskActivity(task)
      let sub = tool || task.blocker || task.error || task.update || task.detail
      if (task.status === 'done') {
        // A late replica may append an older revision after the current receipt.
        const receipt = task.results.findLast(r => r.revision === task.revision)
        sub = receipt.text.slice(0, 160)
        open.querySelector('.g-grow').append(el('small', 'g-result', sub))
        open.setAttribute('aria-description', (group.workflow?.verdict?'已回执。':'已回执，待核实。') + sub)
      } else if (sub) open.querySelector('.g-grow').append(el('small', tool ? 'g-tool' : '', sub))
      open.title = [task.title, sub, name(task.assignee)].filter(Boolean).join(' · ')
      const owner = el('span', 'g-owner')
      if (task.assignee) owner.append(face(task.assignee), el('span', '', name(task.assignee)))
      else owner.append('未指派')
      open.append(owner, el('time', '', stamp(task.updatedAt)))
      row.append(open)
      const claim = claimable(task)
      if (task.status === 'waiting' && !group.mirror) row.append(button('决定', () => details(task), 'g-choose'))
      else if (claim) row.append(button('认领', () => taskForm('claim', task), 'g-quiet'))
      else row.append(button('查看任务 · ' + task.title, () => details(task), 'g-icon', 'right'))
      rows.push(row)
    }
    if (!rows.length) rows.push(el('p', 'g-empty', group.mirror ? '暂无同步任务。' : '还没有任务，先聊聊，或加一件事。'))
    const top = tasks.scrollTop
    tasks.replaceChildren(...rows)
    tasks.scrollTop = top
  }
  const bubbles = new Map()
  function readMessage(m) {
    const author = [name(m.from), device(m.from), stamp(m.at), m.private && '私聊'].filter(Boolean).join(' · ')
    show('消息原文', el('div', 'g-reader',
      el('small', '', author), el('p', '', m.text),
      el('div', 'g-buttons', button('复制原文', () => copy(m.text), 'g-quiet', 'copy'),
        button('返回对话', () => dialog.close(), 'g-primary'))))
  }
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
      const text = eventText(m, task)
      const brief = [name(m.from), text].filter(Boolean).join(' · ')
      line.append(el('time', '', stamp(m.at)), task
        ? button(brief, () => details(group.tasks.find(t => t.id === m.taskId)), 'g-activity') : el('span', '', brief))
      return line
    }
    const from = el('div', 'g-author', el('strong', '', name(m.from)))
    if (!session && device(m.from)) from.append(el('small', '', device(m.from)))
    if (!session && m.to !== 'all') from.append(el('span', '', '→ ' + name(m.to)))
    if (!session && m.private) from.append(el('span', 'g-private-mark', icon('lock'), '私聊'))
    from.append(el('time', '', stamp(m.at)))
    const box = el('div', 'g-bubble')
    if (m.replyTo) box.append(quoteText(messages.get(m.replyTo)))
    const body = el('p', '', m.text)
    box.append(body)
    if (m.text.length > 240 || m.text.split('\n').length > 6) {
      body.className = 'g-short'
      const label = '看原文 · ' + Array.from(m.text).length + ' 字'
      const more = button(label, () => {
        const short = body.classList.toggle('g-short')
        more.textContent = short ? label : '收起原文'
        more.setAttribute('aria-label', more.textContent)
        more.setAttribute('aria-expanded', String(!short))
        if (!short || box.getBoundingClientRect().top < log.getBoundingClientRect().top)
          line.scrollIntoView({ block: 'start' })
      }, 'g-more')
      more.setAttribute('aria-expanded', 'false')
      box.append(el('div', 'g-reading', more, button('单独阅读', () => readMessage(m), 'g-more', 'expand')))
    }
    const tools = el('div', 'g-tools')
    if (!group.mirror) tools.append(button('引用回复', () => {
      target(mine ? m.to : m.from)
      quote = m
      privacy.checked = m.private
      updateComposer()
    }, 'g-icon', 'reply'))
    tools.append(button('复制原文', () => copy(m.text), 'g-icon', 'copy'))
    if (!group.mirror && !session && !m.private)
      tools.append(button('转为论坛草稿', () => share(group.title + ' · ' + name(m.from), m.text), 'g-icon', 'share'))
    if (!mine) line.append(face(m.from))
    line.append(el('div', 'g-content', from, el('div', 'g-textrow', box, tools)))
    return line
  }
  function renderMessages() {
    const atEnd = pinned
    const last = log.lastElementChild
    for (const [id, node] of bubbles) if (!messages.has(id)) {
      node.remove()
      bubbles.delete(id)
    }
    if (!group.messages.length) {
      const empty = session
        ? el('div', 'g-empty-chat', face(session.agentId), el('strong', '', name(session.agentId)),
          el('p', '', session.status === 'ended' ? '会话已结束，发消息即可继续。' : '你们的消息只在这间私聊中可见。'))
        : el('div', 'g-empty-chat', icon('users'), el('strong', '', group.mirror ? '暂无消息' : '一起开始吧'),
          el('p', '', group.mirror ? '等待原设备同步。' : '发给大家只在群里留言，点选一位成员才会唤起它。'))
      log.replaceChildren(empty)
      return
    }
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
    context = ctx
    const hive = ctx.data.hive
    const thread = fresh.session || hive.sessions?.find(item => item.id === fresh.id)
    const next = JSON.stringify([fresh.updatedAt, fresh.paused, fresh.mirror, thread, fresh.members, fresh.tasks, fresh.workflow,
      fresh.messages.length, fresh.messages.at(-1)?.id, hive.agents, hive.devices],
      (key, value) => key === 'elapsedMs' || key === 'lastSeen' ? undefined : value)
    resize.observe(log)
    if (next === signature) return
    if (!group && fresh.members.length === 1 && !fresh.mirror) {
      recipient = fresh.members[0]
      privacy.checked = true
    }
    signature = next
    const refreshReview = group?.workflow && group.workflow.revision!==fresh.workflow?.revision
    group = fresh
    session = thread
    agents = new Map(hive.agents.map(a => [a.id, a]))
    devices = new Map(hive.devices.map(d => [d.id, d]))
    members = group.members.map(id => agents.get(id) || { id, name: id })
    messages = new Map(group.messages.map(m => [m.id, m]))
    heading.textContent = session ? name(session.agentId) : group.title
    heading.title = heading.textContent
    portrait.hidden = !session
    if (session) portrait.replaceChildren(face(session.agentId))
    const count = new Set(members.map(a => a.device).filter(Boolean)).size
    const ended = session?.status === 'ended'
    const state = ended ? '已结束' : session?.queued ? '待接单' : session?.status === 'running' ? '工作中' : '空闲'
    meta.textContent = session ? ['私聊', state, device(session.agentId)].filter(Boolean).join(' · ')
      : group.mirror ? '只读镜像 · ' + members.length + ' 位成员和你'
        : modes[group.mode] + ' · ' + members.length + ' 位成员和你 · ' + count + ' 台设备'
    page.classList.toggle('g-session', !!session)
    roster.hidden = people.hidden = board.hidden = !!session
    targets.hidden = !!session || !!group.mirror
    pause.hidden = add.hidden = box.hidden = !!group.mirror
    mirror.hidden = !group.mirror
    const channel = session ? '私聊消息' : '群聊消息'
    log.setAttribute('aria-label', channel)
    input.setAttribute('aria-label', channel)
    roster.replaceChildren(...members.slice(0, 4).map(a => face(a.id)), icon('users'))
    const action = session ? (ended ? '继续聊' : '结束会话') : (group.paused ? '恢复' : '暂停')
    pause.replaceChildren(icon(session ? (ended ? 'reply' : 'stop') : (group.paused ? 'resume' : 'pause')), action)
    pause.setAttribute('aria-label', action)
    page.classList.toggle('g-paused', group.paused)
    renderActivity()
    const info = el('section', 'g-info', el('h3', '', group.goal ? '协作目标' : '工作目录'))
    info.hidden = !group.goal && !group.workspace
    if (group.goal) info.append(el('p', '', group.goal))
    if (group.workspace) info.append(el('div', 'g-workspace', icon('work'), group.workspace))
    people.replaceChildren(el('h2', '', '群成员', el('small', '', members.length)), memberList(), info, ...syncControls())
    const left = targets.scrollLeft
    targets.replaceChildren(...[{ id: 'all', name: '大家' }, ...members].map(a => {
      const b = button(a.name, () => target(a.id), 'g-target')
      b.replaceChildren(a.id === 'all' ? icon('users') : face(a.id), el('span', '', a.name))
      b.title = [a.name, device(a.id)].filter(Boolean).join(' · ')
      b.value = a.id
      return b
    }))
    targets.scrollLeft = left
    renderBoard()
    if (refreshReview && dialog.open && dialog.querySelector('.g-workflow') && !dialog.querySelector('textarea')) {
      const top = dialog.scrollTop
      const expanded = dialog.querySelector('.g-tokens')?.open
      showWorkflow()
      if (expanded) dialog.querySelector('.g-tokens')?.setAttribute('open','')
      dialog.scrollTop = top
    }
    if (!context.arriving && dialog.open && (inspecting || dialog.querySelector('.g-list, .g-pending'))) {
      const current = group.tasks.find(t => t.id === inspecting)
      const top = dialog.scrollTop
      const label = dialog.contains(document.activeElement) && document.activeElement.getAttribute('aria-label')
      if (current) details(current)
      else if (dialog.querySelector('.g-pending')) showPending()
      else if (!inspecting) showMembers()
      if (label) [...dialog.querySelectorAll('button')].find(b => b.getAttribute('aria-label') === label)?.focus({ preventScroll: true })
      dialog.scrollTop = top
    }
    renderMessages()
    updateComposer()
  }
  return { update, arrive, page, groupId }
}

export function renderGroup(root, context) {
  const group = context.data.hive.groups.find(item => item.id === context.groupId)
  let view = mounted.get(root)
  if (!group) {
    root.replaceChildren(button('返回蜂巢', context.back, 'g-quiet', 'back'))
    mounted.delete(root)
    return
  }
  if (view?.groupId !== group.id || view.owner !== context.data.owner) {
    view = createView(root, group.id)
    view.owner = context.data.owner
    mounted.set(root, view)
  } else if (view.page.parentNode !== root) root.replaceChildren(view.page)
  view.update(context, group)
  if (context.arriving) view.arrive(context.taskId)
}
