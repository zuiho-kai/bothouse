export function createStatePoll(request = fetch) {
  let etag
  return async () => {
    const headers = etag ? { 'If-None-Match': etag } : {}
    const response = await request('/api/state', { cache: 'no-store', headers })
    if (!response.ok) return { status: response.status }
    const data = await response.json()
    etag = response.headers.get('ETag')
    return { status: response.status, data }
  }
}

// The first snapshot is history, including messages that arrived while closed.
export function newDeliveries(previous, messages) {
  if (!previous) return []
  const seen = new Set(previous.map(message => message.id))
  return messages.filter(message => message.from !== 'user' && !seen.has(message.id))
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
  const buttons = new Map([...nav.children].map(button => [button.dataset.role, button]))
  const portrait = document.querySelector('#portrait')
  const activity = document.querySelector('#activity')
  const voice = document.querySelector('#voice')
  const stop = document.querySelector('#stop')
  const log = document.querySelector('#history')
  const latest = document.querySelector('#latest')
  const feedback = document.querySelector('#feedback')
  const draft = document.querySelector('#draft')
  const send = document.querySelector('#send')
  const drafts = new Map()
  const sending = new Set()
  const errors = new Map()
  const requested = new URLSearchParams(location.search).get('role')
  const pollState = createStatePoll()
  let state
  let role
  let displayed = []
  let pinned = true
  let logHeight = log.clientHeight
  let connection = '正在连接…'
  let voiceError = ''
  let timer
  let loading = false

  const reader = createReader(window.speechSynthesis, window.SpeechSynthesisUtterance, (speaking, failed) => {
    main.toggleAttribute('data-speaking', speaking)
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
    if (event.key === 'Escape') reader.stop()
  })

  function updateStatus() {
    main.toggleAttribute('data-offline', Boolean(connection))
    let status = connection
    if (!status) {
      const action = !stop.hidden ? '在朗读' : sending.has(role.id) ? '正在回复…' : '在这里'
      status = role.name + action
    }
    if (activity.textContent !== status) activity.textContent = status
    const problem = errors.get(role?.id) || voiceError
    if (feedback.textContent !== problem) feedback.textContent = problem
    feedback.hidden = !problem
    draft.disabled = !role
    draft.readOnly = sending.has(role?.id)
    send.disabled = Boolean(connection) || draft.readOnly || !draft.value.trim()
  }

  function resizeDraft() {
    draft.style.height = 'auto'
    draft.style.height = draft.scrollHeight + 'px'
  }

  function showRole(next) {
    reader.stop()
    role = next
    for (const button of buttons.values()) {
      const selected = button.dataset.role === role.id
      button.ariaPressed = String(selected)
      if (!selected) continue
      button.classList.remove('unread')
      button.removeAttribute('aria-label')
      button.scrollIntoView({ block: 'nearest', inline: 'nearest' })
      portrait.src = button.querySelector('img').src
      portrait.hidden = false
    }
    main.dataset.role = role.id
    document.title = role.name + ' · 共栖桌宠'
    draft.value = drafts.get(role.id) || ''
    draft.placeholder = role.name.length > 8 ? '说点什么…' : '和' + role.name + '说点什么…'
    resizeDraft()
    updateStatus()
    log.replaceChildren()
    displayed = []
    renderHistory()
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
        intro.textContent = '你好，我是' + role.name
        empty.append(intro, role.description)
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
      if (message.from === 'notice') {
        const label = document.createElement('strong')
        label.textContent = '主动消息'
        text.append(label)
      }
      text.append(message.text)
      const date = new Date(message.at)
      const time = document.createElement('time')
      time.dateTime = date.toISOString()
      time.textContent = date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
      time.title = date.toLocaleString('zh-CN')
      item.append(text, time)
      log.append(item)
      displayed.push(message.id)
    }
    if (follow) scrollToEnd()
    else latest.hidden = false
  }

  function applyState(next) {
    const incoming = newDeliveries(state?.messages, next.messages)
    state = next
    for (const member of state.roles) {
      let button = buttons.get(member.id)
      if (!button) {
        button = document.createElement('button')
        button.type = 'button'
        button.dataset.role = member.id
        button.ariaPressed = 'false'
        const image = document.createElement('img')
        image.alt = ''
        image.src = member.avatar
        button.append(image, document.createElement('span'))
        nav.append(button)
        buttons.set(member.id, button)
      }
      if (!button.onclick) {
        button.disabled = false
        button.title = member.name
        button.querySelector('span').textContent = member.name
        button.onclick = () => {
          if (member.id === role.id) return
          window.history.replaceState(null, '', '?role=' + member.id)
          showRole(member)
        }
      }
      if (member.id !== role?.id && incoming.some(message => message.role === member.id)) {
        button.classList.add('unread')
        button.setAttribute('aria-label', member.name + '，有新消息')
      }
    }

    if (!role) showRole(state.roles.find(entry => entry.id === requested) || state.roles[0])
    else renderHistory()
    const arrivals = incoming.filter(message => message.role === role.id)
    if (voice.ariaPressed === 'true' && arrivals.length) {
      reader.speak(arrivals.map(message => message.text).join('\n'))
    }
  }

  async function refresh() {
    if (loading) return
    loading = true
    clearTimeout(timer)
    let data
    try {
      const response = await pollState()
      if (response.status === 304 && state) {
        if (!connection) return
        connection = ''
      } else if (response.data) {
        data = response.data
        connection = ''
      } else {
        if (state && response.status === 401) return location.reload()
        connection = response.status === 401 ? '请先在主窗口登录' : '连接失败，正在重试…'
      }
    } catch {
      connection = '连接中断，正在重试…'
    } finally {
      loading = false
      timer = setTimeout(refresh, 2000)
    }
    // A main-window account switch also resets this window's drafts and audio.
    if (state && data && state.owner !== data.owner) return location.reload()
    if (data) applyState(data)
    updateStatus()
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
