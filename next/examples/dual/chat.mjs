const get = id => document.getElementById(id)
const log = get('thread'), status = get('status'), error = get('error')
const form = document.querySelector('form'), input = form.querySelector('textarea')
const submit = form.querySelector('[type=submit]')
if (location.hash === '#popup') {
  document.body.className = 'popup'
  document.title = '模拟 QQ · 本机演练'
}
get('popup').onclick = () => {
  const peer = window.open('./#popup', 'qq-' + location.port, 'popup,width=402,height=670')
  if (peer) peer.focus()
  else error.textContent = '浏览器阻止了弹窗。也可以直接在这里发消息。'
}
let client
get('client').onclick = event => {
  event.preventDefault()
  const href = event.currentTarget.href
  if (!client || client.closed) client = window.open(href, '_blank')
  else client.location.href = href
  if (client) client.focus()
  else error.textContent = '请允许弹窗，或在终端打开客户端地址。'
}

const events = new EventSource('events')
const clock = new Intl.DateTimeFormat('zh-CN',{hour:'2-digit',minute:'2-digit'})
events.onopen = () => { status.textContent = 'Claude · 本机演练' }
events.onerror = () => { status.textContent = '演练已断开' }
events.onmessage = event => {
  const { from, text, at } = JSON.parse(event.data)
  const mine = from === 'me'
  const follow = mine || log.scrollHeight - log.clientHeight - log.scrollTop < 50
  get('empty').hidden = true
  const row = document.createElement('article')
  row.className = from
  const who = document.createElement('small')
  who.textContent = (mine ? '我' : 'Claude') + ' · ' + clock.format(at)
  const message = document.createElement('p')
  message.textContent = text
  row.append(who,message)
  log.append(row)
  if (follow) log.scrollTop = log.scrollHeight
}

const quick = form.querySelectorAll('.quick button')
let sending = false
function update() {
  submit.disabled = sending || !input.value.trim()
  for (const item of quick) item.disabled = !!input.value.trim()
}
for (const item of quick) {
  item.onclick = () => {
    input.value = item.textContent
    input.focus()
    update()
  }
}
input.oninput = update
input.onkeydown = event => {
  if (event.key === 'Enter' && !event.shiftKey && !event.isComposing) {
    event.preventDefault()
    form.requestSubmit()
  }
}
form.onsubmit = async event => {
  event.preventDefault()
  if (submit.disabled) return
  const message = input.value
  sending = true
  error.textContent = ''
  update()
  try {
    const response = await fetch('send', {
      method:'POST', headers:{ 'Content-Type':'application/json' },
      body:JSON.stringify({message}),
    })
    if (!response.ok) throw new Error()
    if (input.value === message) input.value = ''
  } catch {
    error.textContent = '未确认发送，已保留输入。请检查演练是否仍在运行。'
  } finally {
    sending = false
    update()
    input.focus()
  }
}
