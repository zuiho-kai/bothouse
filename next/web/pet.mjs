import { createStatePoll } from './state.mjs'

// The first snapshot is history, including messages that arrived while closed.
export function newDeliveries(previous, messages) {
  if (!previous) return []
  const seen = new Set(previous.map(message => message.id))
  return messages.filter(message => message.from !== 'user' && !seen.has(message.id))
}

export function deliveriesFor(previous, next, role, switching) {
  // Scoped snapshots include short alerts for the entire account. Older servers send all messages.
  const alerts = newDeliveries(previous?.alerts ?? previous?.messages, next.alerts ?? next.messages)
  const unread = new Set(alerts.map(message => message.role))
  unread.delete(role)
  const speech = switching ? [] : newDeliveries(previous?.messages, next.messages)
    .filter(message => message.role === role).map(message => message.text)
  return { unread, speech }
}

export function createReader(synth, Utterance, update) {
  let current
  function stop() {
    if (!current) return
    current = null
    synth.cancel()
    update(false)
  }

  function speak(text) {
    stop()
    const line = new Utterance(text)
    line.lang = 'zh-CN'
    line.onend = line.onerror = event => {
      if (current !== line) return
      current = null
      update(false, event.type === 'error')
    }
    current = line
    update(true)
    synth.speak(line)
  }

  return { stop, speak }
}

function mount() {
  const main = document.querySelector('main')
  const nav = document.querySelector('nav')
  const buttons = new Map()
  const switcher = document.querySelector('#switcher')
  const name = document.querySelector('#name')
  const model = document.querySelector('#model')
  const unread = document.querySelector('#unread')
  const portrait = document.querySelector('#portrait')
  const activity = document.querySelector('#activity')
  const voice = document.querySelector('#voice')
  const stop = document.querySelector('#stop')
  const log = document.querySelector('#history')
  const latest = document.querySelector('#latest')
  const feedback = document.querySelector('#feedback')
  const draft = document.querySelector('#draft')
  const send = document.querySelector('#send')
  const tools = document.querySelector('#tools')
  const hint = document.querySelector('#hint')
  const drafts = new Map()
  const sending = new Set()
  const errors = new Map()
  let requested = new URLSearchParams(location.search).get('role') || 'xia'
  let pollState = createStatePoll(fetch, 'pet')
  let state
  let role
  let displayed = []
  let pinned = true
  let logHeight = log.clientHeight
  let connection = '正在连接…'
  let voiceError = ''
  let timer
  let serial = 0
  let switching = true

  const reader = createReader(window.speechSynthesis, window.SpeechSynthesisUtterance, (speaking, failed) => {
    stop.hidden = !speaking
    if (failed) {
      voice.ariaPressed = 'false'
      voiceError = '浏览器无法朗读，请检查系统语音设置。'
    }
    updateStatus()
  })
  if (!window.speechSynthesis || !window.SpeechSynthesisUtterance) {
    voice.disabled = true
    voice.title = '当前浏览器不支持语音朗读'
    voice.querySelector('span').textContent = '朗读不可用'
  }
  voice.onclick = () => {
    reader.stop()
    voice.ariaPressed = String(voice.ariaPressed !== 'true')
    voiceError = ''
    updateStatus()
  }
  stop.onclick = reader.stop
  window.addEventListener('pagehide', reader.stop)
  document.addEventListener('keydown', event => {
    if (event.key !== 'Escape') return
    reader.stop()
    if (!nav.hidden) {
      showMenu(false)
      switcher.focus()
    }
  })

  function showMenu(open) {
    nav.hidden = !open
    switcher.ariaExpanded = String(open)
    if (open) {
      for (const button of buttons.values()) updateBadge(button)
      buttons.get(role.id).focus()
    }
  }
  switcher.onclick = () => showMenu(nav.hidden)
  function dismissMenu(event) {
    if (!nav.hidden && !nav.contains(event.target) && !switcher.contains(event.target)) showMenu(false)
  }
  document.addEventListener('pointerdown', dismissMenu)
  document.addEventListener('focusin', dismissMenu)

  function updateStatus() {
    main.toggleAttribute('data-offline', Boolean(connection && !switching))
    const status = connection || (!stop.hidden ? '正在朗读' : sending.has(role?.id) ? '正在等待回复…' : '')
    activity.parentElement.hidden = !status
    if (activity.textContent !== status) activity.textContent = status
    const problem = errors.get(role?.id) || voiceError
    if (feedback.textContent !== problem) feedback.textContent = problem
    feedback.hidden = !problem
    draft.disabled = !role
    draft.readOnly = sending.has(role?.id)
    send.disabled = Boolean(connection) || draft.readOnly || !draft.value.trim()
    tools.hidden = !role || !!draft.value
    hint.hidden = !role || !draft.value
  }

  function resizeDraft() {
    draft.style.height = 'auto'
    draft.style.height = draft.scrollHeight + 'px'
  }

  function showRole(next) {
    reader.stop()
    switching = true
    role = next
    connection = '正在加载对话…'
    for (const button of buttons.values()) {
      const selected = button.dataset.role === role.id
      button.ariaPressed = String(selected)
      updateBadge(button)
    }
    switcher.disabled = false
    portrait.src = role.avatar
    portrait.hidden = false
    name.textContent = role.name
    document.title = role.name + ' · 共栖桌面助手'
    draft.value = drafts.get(role.id) || ''
    draft.placeholder = role.name.length > 8 ? '输入消息…' : '给' + role.name + '发消息…'
    resizeDraft()
    updateStatus()
    log.replaceChildren()
    displayed = []
    pinned = true
    latest.hidden = true
  }

  function updateBadge(button) {
    const id = button.dataset.role
    const badge = button.querySelector('small')
    if (button.classList.contains('unread')) badge.textContent = '新消息'
    else if (sending.has(id)) badge.textContent = '等待回复'
    else badge.textContent = drafts.get(id) ? '草稿' : ''
  }

  function scrollToEnd() {
    pinned = true
    log.scrollTop = log.scrollHeight
    latest.hidden = true
  }

  function atEnd() {
    return log.scrollHeight - log.scrollTop - log.clientHeight < 24
  }
  latest.onclick = scrollToEnd
  log.onscroll = () => {
    // A resize can deliver a scroll event before its ResizeObserver callback.
    if (log.clientHeight !== logHeight) return
    pinned = atEnd()
    if (pinned) latest.hidden = true
  }
  new ResizeObserver(() => {
    logHeight = log.clientHeight
    if (pinned && displayed.length) scrollToEnd()
  }).observe(log)

  function renderHistory() {
    const messages = state.messages.filter(message => message.role === role.id)
    if (!messages.length) {
      if (!log.querySelector('.empty')) {
        const empty = document.createElement('div')
        empty.className = 'empty'
        const intro = document.createElement('strong')
        intro.textContent = '和' + role.name + '开始对话'
        const description = document.createElement('p')
        description.textContent = state.defaultModel
          ? '可以直接提问，也可以用下方的指令\n设置提醒、查看任务进度。'
          : '可以设提醒、查进度或记下约定。\n自由对话需要先配置模型。'
        const avatar = document.createElement('img')
        avatar.src = role.avatar
        avatar.alt = ''
        empty.append(avatar, intro, description)
        log.replaceChildren(empty)
      }
      displayed = []
      latest.hidden = true
      return
    }

    const follow = !displayed.length || atEnd() || messages.at(-1).from === 'user'
    if (!displayed.length || displayed.some((id, i) => messages[i]?.id !== id)) {
      log.replaceChildren()
      displayed = []
    }
    if (displayed.length === messages.length) return
    for (const message of messages.slice(displayed.length)) {
      const item = document.createElement('article')
      item.className = message.from
      const text = document.createElement('p')
      text.textContent = message.text
      const date = new Date(message.at)
      const time = document.createElement('time')
      time.dateTime = date.toISOString()
      time.textContent = date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
      time.title = date.toLocaleString('zh-CN')
      if (message.from === 'user') {
        item.append(text, time)
      } else {
        const byline = document.createElement('div')
        byline.className = 'byline'
        const label = document.createElement('strong')
        if (message.from === 'notice') {
          label.textContent = message.channel === 'job' ? '任务通知' : '通知'
        } else {
          const avatar = document.createElement('img')
          avatar.src = role.avatar
          avatar.alt = ''
          byline.append(avatar)
          label.textContent = role.name
        }
        byline.append(label, time)
        if (!voice.disabled) {
          const play = document.querySelector('#readMessage').content.firstElementChild.cloneNode(true)
          play.onclick = () => {
            voiceError = ''
            reader.speak(message.text)
          }
          byline.append(play)
        }
        item.append(byline, text)
      }
      log.append(item)
      displayed.push(message.id)
    }
    if (follow) scrollToEnd()
    else latest.hidden = false
  }

  function applyState(next) {
    const selected = next.roles.find(entry => entry.id === (role?.id ?? requested)) || next.roles[0]
    const incoming = deliveriesFor(state, next, selected.id, switching)
    state = next
    model.textContent = state.defaultModel ? '默认模型 · ' + state.defaultModel : '默认本地工具'
    model.title = model.textContent
    for (const member of state.roles) {
      let button = buttons.get(member.id)
      if (!button) {
        button = document.querySelector('#roleOption').content.firstElementChild.cloneNode(true)
        button.dataset.role = member.id
        button.ariaPressed = 'false'
        nav.append(button)
        buttons.set(member.id, button)
        button.onclick = () => {
          showMenu(false)
          switcher.focus()
          if (member.id === role.id) return
          window.history.replaceState(null, '', '?role=' + encodeURIComponent(member.id))
          showRole(state.roles.find(item => item.id===member.id))
          // The new conversation needs a body even if the server still uses one account-wide ETag.
          pollState = createStatePoll(fetch, 'pet')
          refresh()
        }
      }
      button.querySelector('img').src = member.avatar
      button.querySelector('span').textContent = member.name
      button.title = member.name
      if (member.id === selected.id) button.classList.remove('unread')
      else if (incoming.unread.has(member.id)) button.classList.add('unread')
      updateBadge(button)
    }
    if (!role || role.name !== selected.name || role.avatar !== selected.avatar) {
      if (role) drafts.set(role.id, draft.value)
      showRole(selected)
    }
    unread.hidden = !nav.querySelector('.unread')
    unread.textContent = unread.hidden ? '' : '其他助手有新消息'
    switching = false
    connection = ''
    renderHistory()
    if (voice.ariaPressed === 'true' && incoming.speech.length) {
      reader.speak(incoming.speech.join('\n'))
    }
  }

  async function refresh() {
    const request = ++serial
    clearTimeout(timer)
    let response
    try {
      response = await pollState(role?.id ?? requested)
    } catch {
      response = { status: 0 }
    }
    if (request !== serial) return
    const { status, data } = response
    if (status === 404 && !role && requested !== 'xia') {
      requested = 'xia'
      window.history.replaceState(null, '', location.pathname)
      return refresh()
    }
    // A changed account may no longer have the selected custom role.
    if (state && (status === 401 || status === 404 || (data && state.owner !== data.owner))) {
      return location.reload()
    }
    timer = setTimeout(refresh, 2000)
    if (status === 304 && state) {
      if (!connection) return
      connection = ''
    } else if (data) {
      applyState(data)
    } else {
      connection = status === 401 ? '请先在主窗口登录' : '连接中断，正在重试…'
    }
    updateStatus()
  }

  for (const button of tools.querySelectorAll('button')) {
    button.onclick = () => {
      draft.value = button.dataset.command
      draft.dispatchEvent(new Event('input'))
      draft.focus()
      if (draft.value.startsWith('/提醒 ')) draft.setSelectionRange(4, draft.value.length)
    }
  }
  draft.oninput = () => {
    reader.stop()
    drafts.set(role.id, draft.value)
    errors.delete(role.id)
    resizeDraft()
    updateStatus()
  }
  draft.onkeydown = event => {
    if (event.key !== 'Enter' || event.shiftKey || event.isComposing) return
    event.preventDefault()
    if (!send.disabled) send.form.requestSubmit()
  }
  send.form.onsubmit = async event => {
    event.preventDefault()
    if (send.disabled) return
    const id = role.id
    const text = draft.value.trim()
    reader.stop()
    sending.add(id)
    errors.delete(id)
    updateStatus()
    try {
      const response = await fetch('/api/chat', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ role: id, text, source: 'pet' })
      })
      if (!response.ok) throw new Error('Chat request failed')
      drafts.delete(id)
      if (role.id === id) {
        draft.value = ''
        resizeDraft()
        draft.focus()
      }
      await refresh()
    } catch {
      errors.set(id, '消息发送失败，草稿已保留。请稍后再试。')
    } finally {
      sending.delete(id)
      updateStatus()
    }
  }

  refresh()
}

if (typeof document !== 'undefined') mount()
