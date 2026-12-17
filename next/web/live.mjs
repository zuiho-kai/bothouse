const query = new URLSearchParams(location.search)
const stageId = query.get('stage')
const feed = stageId === null ? '/stage' : '/stage?' + new URLSearchParams({ stage: stageId })
const stage = document.querySelector('#stage')
const avatar = document.querySelector('#avatar')
const initial = document.querySelector('#initial')
const speaker = document.querySelector('#speaker')
const names = { claude: 'Claude', gpt: 'GPT', deepseek: 'DeepSeek', xia: '小夏', yu: '小雨' }
const subtitle = document.querySelector('#subtitle')
const synth = query.get('voice') === '1' && window.speechSynthesis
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
    avatar.src = `./art/${cue.role}.svg`
    speaker.textContent = names[cue.role]
  }
  subtitle.textContent = cue.text
  stage.hidden = false
  fit()
  if (cue.expiresAt) expiry = setTimeout(clear, cue.expiresAt - Date.now())
  if (synth) speak()
}

function fit() {
  stage.classList.remove('compact')
  if (stage.getBoundingClientRect().top < 4) stage.classList.add('compact')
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
  if (!hasSpeaker || cue.id == null ||
      typeof cue.text !== 'string' || !cue.text.trim() ||
      !Number.isFinite(cue.expiresAt) || cue.expiresAt <= Date.now()) {
    return clear()
  }
  show(cue)
}

if (query.get('preview') === '1') {
  document.querySelector('#mode').textContent = 'PREVIEW'
  show({ id: 'preview', role: 'claude', text: '今天我们聊聊，如何让不同设备上的助手一起工作。' })
} else {
  poll()
  setInterval(poll, 1800)
}
