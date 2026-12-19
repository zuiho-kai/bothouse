import { createStatePoll } from './state.mjs'
import { createPortraits } from './portraits.mjs'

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
    // Private conversations must stay on the device. Never fall back to a cloud voice.
    if (synth.getVoices) {
      line.voice = synth.getVoices().find(v => v.localService && /^zh(?:-|$)/i.test(v.lang)) ?? null
      if (!line.voice) return update(false, true)
    }
    line.lang = line.voice?.lang || 'zh-CN'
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

const characters = {
  claude: { greeting:'今天读到了什么好句子？' },
  gpt: { greeting:'有个点子？一起把它画出来吧。' },
  deepseek: { greeting:'今天有什么新发现？' },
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
  const scene = document.querySelector('#scene')
  const figure = document.querySelector('#figure')
  const greeting = document.querySelector('#greeting')
  const invitation = document.querySelector('#invitation')
  const conversation = document.querySelector('.conversation')
  const mode = document.querySelector('#mode')
  const resume = document.querySelector('#resume')
  const theme = document.querySelector('#theme')
  const pin = document.querySelector('#pin')
  const away = document.querySelector('aside')
  const drafts = new Map()
  const sending = new Set()
  const errors = new Map()
  let requested = new URLSearchParams(location.search).get('role')
  const pollState = createStatePoll(fetch, 'pet')
  let state
  let role
  let displayed = []
  let pinned = true
  let logHeight = log.clientHeight
  let connection = '正在连接…'
  let voiceError = ''
  let pinError = ''
  let timer
  let serial = 0
  let switching = true
  let companion = false
  let floating
  const portraits = createPortraits(()=>{
    if (!state || !role) return
    state.roles = portraits.apply(state.roles)
    role = state.roles.find(r=>r.id===role.id)
    for (const member of state.roles) buttons.get(member.id).querySelector('img').src = member.avatar
    showArtwork()
    for (const image of log.querySelectorAll('img')) image.src=role.avatar
  })

  function applyAppearance() {
    const dark = localStorage.getItem('bh-theme') === 'dark'
    const style = localStorage.getItem('bh-skin')
    const skin = ['signal','plain'].includes(style) ? style : 'coast'
    const root = document.documentElement
    root.dataset.theme = dark ? 'dark' : 'light'
    root.dataset.skin = skin
    if (floating) {
      const pip = floating.document.documentElement
      pip.dataset.theme = root.dataset.theme
      pip.dataset.skin = skin
    }
    theme.ariaLabel = theme.title = dark ? '浅色模式' : '深色模式'
  }
  applyAppearance()
  window.addEventListener('storage', event => {
    if (event.key === 'bh-theme' || event.key === 'bh-skin' || !event.key) applyAppearance()
  })
  theme.onclick = () => {
    const value = document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark'
    localStorage.setItem('bh-theme', value)
    applyAppearance()
  }

  // Move the existing conversation into PiP so it keeps its drafts and a single poll.
  pin.hidden = !window.documentPictureInPicture
  pin.onclick = async () => {
    if (floating) return floating.close()
    pinError = ''
    updateStatus()
    try {
      floating = await window.documentPictureInPicture.requestWindow({ width: 340, height: 512 })
    } catch {
      pinError = '浏览器未能置顶，请继续使用当前窗口。'
      updateStatus()
      return
    }
    const view = floating.document
    view.documentElement.lang = 'zh-CN'
    applyAppearance()
    view.title = document.title
    const style = view.createElement('link')
    style.rel = 'stylesheet'
    style.href = new URL('/pet.css', location.href).href
    view.head.append(style)
    away.hidden = false
    pin.ariaLabel = pin.title = '返回原窗口'
    view.body.append(main)
    bindMenu(view)
    floating.addEventListener('pagehide', () => {
      floating = null
      document.body.append(main)
      pin.ariaLabel = pin.title = '打开置顶悬浮窗'
      away.hidden = true
      resizeDraft()
    }, { once:true })
  }
  away.querySelector('button').onclick = () => floating?.close()

  function showScene() {
    scene.hidden = !role || (!companion && (displayed.length > 0 || switching))
    conversation.hidden = !scene.hidden
    send.form.hidden = companion
    resume.hidden = !companion
    mode.disabled = !role
    mode.ariaPressed = String(companion)
    mode.title = companion ? '返回对话' : '切换到陪伴模式'
    mode.querySelector('span').textContent = companion ? '对话' : '陪伴'
    main.toggleAttribute('data-companion', companion)
    if (scene.hidden) return
    greeting.textContent = companion ? '安静陪伴' : role.name
    invitation.textContent = companion ? '聊天记录和草稿已隐藏' : characters[role.id]?.greeting || '今天想聊点什么？'
  }

  mode.onclick = () => {
    reader.stop()
    companion = !companion
    showScene()
    updateStatus()
    if (!companion) {
      resume.textContent = '打开对话'
      resizeDraft()
      if (pinned) scrollToEnd()
      draft.focus()
    }
  }
  resume.onclick = () => mode.click()

  const reader = createReader(window.speechSynthesis, window.SpeechSynthesisUtterance, (speaking, failed) => {
    stop.hidden = !speaking
    if (failed) {
      voice.ariaPressed = 'false'
      voiceError = '请检查设备是否支持本地中文朗读。'
    }
    updateStatus()
  })
  if (!window.speechSynthesis || !window.SpeechSynthesisUtterance) {
    voice.disabled = true
    voice.title = '当前浏览器不支持语音朗读'
    voice.ariaLabel = '朗读不可用'
  }
  voice.onclick = () => {
    reader.stop()
    voice.ariaPressed = String(voice.ariaPressed !== 'true')
    voiceError = ''
    updateStatus()
  }
  stop.onclick = reader.stop
  window.addEventListener('pagehide', reader.stop)
  function escape(event) {
    if (event.key !== 'Escape') return
    reader.stop()
    if (!nav.hidden) {
      showMenu(false)
      switcher.focus()
    }
  }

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
  function bindMenu(view) {
    view.addEventListener('pointerdown', dismissMenu)
    view.addEventListener('focusin', dismissMenu)
    view.addEventListener('keydown', escape)
  }
  bindMenu(document)

  function updateStatus() {
    main.toggleAttribute('data-offline', Boolean(connection && !switching))
    const status = connection || (!stop.hidden ? '正在朗读' : sending.has(role?.id) ? '正在等待回复…' : '')
    activity.parentElement.hidden = !status
    if (activity.textContent !== status) activity.textContent = status
    const problem = pinError || (companion ? '' : errors.get(role?.id) || voiceError)
    if (feedback.textContent !== problem) feedback.textContent = problem
    feedback.hidden = !problem
    if (!voice.disabled) voice.title = voice.ariaPressed === 'true' ? '关闭自动朗读' : '自动朗读新消息'
    draft.disabled = !role || role.id !== requested
    draft.readOnly = sending.has(role?.id)
    send.disabled = Boolean(connection) || draft.readOnly || !draft.value.trim()
    tools.hidden = draft.disabled || !!draft.value
    hint.hidden = draft.disabled || !draft.value
  }

  function resizeDraft() {
    draft.style.height = 'auto'
    draft.style.height = draft.scrollHeight + 'px'
  }

  function showArtwork() {
    figure.src = role.portrait || role.avatar
    figure.alt = role.name
    figure.className = role.framing || 'custom'
    portrait.src = role.avatar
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
    showArtwork()
    portrait.hidden = false
    name.textContent = role.name
    document.title = role.name + ' · 共栖桌面助手'
    if (floating) floating.document.title = document.title
    resume.textContent = '打开对话'
    draft.value = drafts.get(role.id) || ''
    draft.placeholder = role.name.length > 8 ? '输入消息…' : '给' + role.name + '发消息…'
    resizeDraft()
    updateStatus()
    log.replaceChildren()
    displayed = []
    showScene()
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
      log.replaceChildren()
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
          if (message.task) label.textContent = '任务回执 · v' + message.task.revision
          else if (message.group) label.textContent = '蜂巢通知'
          else label.textContent = message.channel === 'job' ? '任务通知' : '通知'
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
        if (message.from === 'notice' && (message.task || message.group)) {
          const link = document.createElement('a')
          const { task, group } = message
          link.textContent = task ? '查看当前任务' : '查看协作群'
          const route = task ? 'jobs/' + encodeURIComponent(task.id) : 'group/' + encodeURIComponent(group)
          // A receipt may arrive while the conversation lives in the floating about:blank document.
          link.href = new URL('/#' + route, location.href).href
          link.target = '_blank'
          link.rel = 'noopener noreferrer'
          item.append(link)
        }
      }
      log.append(item)
      displayed.push(message.id)
    }
    if (follow) scrollToEnd()
    else latest.hidden = false
  }

  function selectRole(id) {
    showMenu(false)
    if (id === requested) return
    requested = id
    window.history.replaceState(null, '', '?role=' + encodeURIComponent(id))
    const next = state?.roles.find(member => member.id === id)
    if (next) showRole(next)
    else {
      // The main window can add a resident before the pet has seen the new roster.
      reader.stop()
      switching = true
      connection = '正在切换助手…'
      updateStatus()
    }
    refresh()
  }
  function resetSession(id) {
    // Hide the old conversation while the new page loads, including when it lives in PiP.
    main.hidden = true
    reader.stop()
    floating?.close()
    location.replace('?role=' + encodeURIComponent(id))
  }
  window.addEventListener('message', ({ origin, data, isTrusted }) => {
    if (!isTrusted || origin !== location.origin || data?.type !== 'bothouse:pet-role') return
    // Only the server can establish which account is logged in.
    if (state && data.owner !== state.owner) return resetSession(data.role)
    selectRole(data.role)
  })

  function applyState(next) {
    const selected = next.roles.find(entry => entry.id === requested) || next.roles[0]
    requested = selected.id
    const incoming = deliveriesFor(state, next, selected.id, switching)
    state = next
    model.textContent = state.defaultModel ? '引擎 · ' + state.defaultModel : '本地工具'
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
          selectRole(member.id)
          switcher.focus()
        }
      }
      button.querySelector('img').src = member.avatar
      button.querySelector('span').textContent = member.name
      button.title = member.name
      if (member.id === selected.id) button.classList.remove('unread')
      else if (incoming.unread.has(member.id)) button.classList.add('unread')
      updateBadge(button)
    }
    if (!role || role.id !== selected.id || role.name !== selected.name || role.avatar !== selected.avatar) {
      if (role) drafts.set(role.id, draft.value)
      showRole(selected)
    }
    unread.hidden = !nav.querySelector('.unread')
    unread.textContent = unread.hidden ? '' : '其他助手有新消息'
    switching = false
    connection = ''
    renderHistory()
    showScene()
    if (companion && incoming.speech.length) resume.textContent = '查看新消息'
    if (!companion && voice.ariaPressed === 'true' && incoming.speech.length) {
      reader.speak(incoming.speech.join('\n'))
    }
  }

  async function refresh() {
    const request = ++serial
    clearTimeout(timer)
    let response
    try {
      response = await pollState(requested)
    } catch {
      response = { status: 0 }
    }
    if (request !== serial) return
    const { status, data } = response
    if (status === 404 && !role && requested) {
      requested = null
      window.history.replaceState(null, '', location.pathname)
      return refresh()
    }
    // A changed account may no longer have the selected custom role.
    if (state && (status === 401 || status === 404 || (data && state.owner !== data.owner))) {
      return resetSession(requested)
    }
    timer = setTimeout(refresh, 2000)
    if (status === 304 && state) {
      if (!connection) return
      connection = ''
    } else if (data) {
      if (!state) await portraits.start(data.owner)
      if (request!==serial) return
      data.roles=portraits.apply(data.roles)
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
    pinError = ''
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
      if (!response.ok) {
        const detail = await response.json().catch(() => ({}))
        errors.set(id, detail.error ? detail.error + '，草稿已保留。' : '消息发送失败，草稿已保留。')
        return
      }
      drafts.delete(id)
      if (role.id === id) {
        draft.value = ''
        resizeDraft()
        if (!companion) draft.focus()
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
