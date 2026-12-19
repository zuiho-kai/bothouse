const query = new URLSearchParams(location.search)
const stageId = query.get('stage')
const feed = stageId === null ? '/stage' : '/stage?' + new URLSearchParams({ stage: stageId })
const stage = document.querySelector('#stage')
const avatar = document.querySelector('#avatar')
const initial = document.querySelector('#initial')
const speaker = document.querySelector('#speaker')
const names = { claude: 'Claude', gpt: 'GPT', deepseek: 'DeepSeek', xia: '小夏', yu: '小雨' }
const subtitle = document.querySelector('#subtitle')
const preview = query.get('preview') === '1'
const synth = query.get('voice') === '1' && window.speechSynthesis
document.documentElement.dataset.theme = query.get('theme') === 'light' ? 'light' : 'dark'
let current
let expiry
let waitingFor

function speak() {
  const voices = synth.getVoices().filter(v => v.localService && /^zh(?:-|$)/i.test(v.lang))
  if (!voices.length) {
    waitingFor = 'voice'
    return
  }
  waitingFor = null
  const cue = current
  const speech = new SpeechSynthesisUtterance(cue.text)
  const voice = { gpt: 1, deepseek: 2, yu: 1 }[cue.role] ?? 0
  speech.voice = voices[voice] || voices[0]
  speech.lang = speech.voice.lang
  speech.onerror = event => {
    if (event.error === 'not-allowed' && cue === current) waitingFor = 'interaction'
  }
  synth.speak(speech)
}

if (synth) {
  synth.addEventListener('voiceschanged', () => {
    if (waitingFor === 'voice') speak()
  })
  document.addEventListener('click', () => {
    if (waitingFor === 'interaction') speak()
  })
}

function clear() {
  if (!current) return
  clearTimeout(expiry)
  current = null
  waitingFor = null
  stage.hidden = true
  avatar.removeAttribute('src')
  delete stage.dataset.role
  initial.textContent = ''
  speaker.textContent = ''
  subtitle.textContent = ''
  if (synth) synth.cancel()
}

function show(cue) {
  if (current?.id === cue.id) return
  clear()
  current = cue
  stage.dataset.role = cue.role
  if (cue.role === 'custom') {
    avatar.removeAttribute('src')
    initial.textContent = [...cue.name][0]
    speaker.textContent = cue.name
  } else {
    avatar.src = '/art/' + cue.role + (['xia','yu'].includes(cue.role) ? '.svg' : '-original-face.webp')
    speaker.textContent = names[cue.role]
  }
  subtitle.textContent = cue.text
  stage.hidden = false
  fit()
  if (cue.expiresAt) expiry = setTimeout(clear, cue.expiresAt - Date.now())
  if (synth) speak()
}

function fit() {
  if (stage.hidden) return
  stage.classList.remove('compact')
  stage.style.removeProperty('font-size')
  if (stage.getBoundingClientRect().top >= 4) return
  stage.classList.add('compact')
  const size = parseFloat(getComputedStyle(stage).fontSize)
  for (let px = Math.floor(size); px >= 10 && stage.getBoundingClientRect().top < 3; px--) {
    stage.style.fontSize = px + 'px'
  }
}

window.addEventListener('resize', fit)

async function poll() {
  let payload
  try {
    const response = await fetch(feed, {
      credentials: 'omit',
      cache: 'no-store',
      redirect: 'error',
      signal: AbortSignal.timeout(1600)
    })
    if (!response.ok) return clear()
    payload = await response.json()
  } catch {
    // Losing the public feed must also remove the last caption from the broadcast.
    return clear()
  }
  const cue = payload?.cue
  const hasSpeaker = cue?.role === 'custom'
    ? typeof cue.name === 'string' && cue.name.trim()
    : Object.hasOwn(names, cue?.role)
  if (!hasSpeaker || typeof cue.id !== 'string' || !cue.id ||
      typeof cue.text !== 'string' || !cue.text.trim() || cue.text.length > 120 ||
      !Number.isFinite(cue.expiresAt) || cue.expiresAt <= Date.now()) {
    return clear()
  }
  show(cue)
}

if (preview) {
  const samples = {
    claude: '我在书页边留了个问号。你觉得，故事应该从哪一天讲起？',
    gpt: '我把草图画好了。先试一下最常用的那一步吧。',
    deepseek: '看，水面上有一串气泡。等一会儿，鲸尾可能就会露出来。',
  }
  document.body.classList.add('preview')
  document.querySelector('aside').hidden = false
  document.querySelector('.preview-label small').textContent = '仅演示，切换不会改变发布角色'
  document.querySelector('#mode').textContent = '示例字幕'
  const buttons = document.querySelectorAll('nav button[data-role]')
  const theme = document.querySelector('#theme')
  theme.textContent = document.documentElement.dataset.theme === 'dark' ? '浅色' : '深色'
  theme.onclick = () => {
    const dark = document.documentElement.dataset.theme === 'light'
    document.documentElement.dataset.theme = dark ? 'dark' : 'light'
    theme.textContent = dark ? '浅色' : '深色'
  }
  function sample(role) {
    for (const button of buttons) button.ariaPressed = String(button.dataset.role === role)
    const figure = document.querySelector('#figure')
    figure.hidden = role === 'custom'
    if (!figure.hidden) figure.src = '/art/' + role + (Object.hasOwn(samples, role) ? '-original-hero.webp' : '.svg')
    const name = new URLSearchParams(location.hash.slice(1)).get('name') || '访客'
    show({ id:role, role, name, text:samples[role] || '这是字幕预览。只有手动发布的台词才会出现在直播中。' })
  }
  for (const button of buttons) button.onclick = () => sample(button.dataset.role)
  const selected = query.get('role')
  sample(selected === 'custom' || Object.hasOwn(names, selected) ? selected : 'claude')
} else {
  // Only this public feed may populate the browser source. Never overlap reads.
  let timer
  async function refresh() {
    await poll()
    timer = setTimeout(refresh, 1000)
  }
  refresh()
  window.addEventListener('pagehide', () => clearTimeout(timer))
}
window.addEventListener('pagehide', clear)
window.addEventListener('pageshow', event => {
  if (event.persisted) location.reload()
})
