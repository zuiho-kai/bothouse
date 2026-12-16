const query = new URLSearchParams(location.search)
const stageId = query.get('stage')
const feed = stageId === null ? '/stage' : '/stage?' + new URLSearchParams({ stage: stageId })
const stage = document.querySelector('#stage')
const avatar = document.querySelector('#avatar')
const speaker = document.querySelector('#speaker')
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
  speech.voice = (cue.role === 'yu' && voices[1]) || voices[0]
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
  subtitle.textContent = ''
  if (synth) synth.cancel()
}

function show(cue) {
  if (current?.id === cue.id) return
  clear()
  current = cue
  stage.dataset.role = cue.role
  avatar.src = `./art/${cue.role}.svg`
  speaker.textContent = cue.role === 'xia' ? '小夏' : '小雨'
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
  if (!cue || cue.id == null || !['xia', 'yu'].includes(cue.role) ||
      typeof cue.text !== 'string' || !cue.text.trim() ||
      !Number.isFinite(cue.expiresAt) || cue.expiresAt <= Date.now()) {
    return clear()
  }
  show(cue)
}

if (query.get('preview') === '1') {
  show({ id: 'preview', role: 'xia', text: '小雨，你看！那晚的月亮，刚好落在我们手心里。' })
} else {
  poll()
  setInterval(poll, 1800)
}
