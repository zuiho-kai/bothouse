import { $, el, button } from './forms.mjs'
import { action, avatar, copy, icon, time } from './ui.mjs'
import { openReceipt } from './work-view.mjs'

const channels = { onebot:'QQ', telegram:'Telegram', pet:'桌面助手', job:'任务回执', direct:'直达' }

function messageBody(message, context) {
  const body = el('div',undefined,'body')
  const text = el('p',message.text)
  const split = message.text.lastIndexOf('\n\n本地资料\n')
  if (message.from === 'assistant' && split > 0) {
    text.textContent = message.text.slice(0,split)
    body.append(text)
    for (const [i,ref] of message.text.slice(split).trim().split('\n').slice(1).entries()) {
      const link = message.documents?.find(d => d.index === i)
      const doc = link && context.state.documents.find(d => d.id===link.docId)
      const changed = doc && doc.updatedAt !== link.updatedAt
      const suffix = changed ? ' · 已更新，查看新版' : link && !doc ? ' · 已移除' : ''
      const source = doc ? action('file',ref+suffix,()=>context.navigate('library',doc.id + (changed ? '' : '/' + link.line)),'citation') : el('small',ref+suffix,'citation')
      body.append(source)
    }
    return body
  }
  if (message.from === 'assistant' && message.text.includes('\n搜索摘要\n')) {
    text.replaceChildren(...message.text.split(/(https?:\/\/[^\s]+)/).map((part,i) => {
      if (i%2===0) return part
      const link = el('a',part)
      link.href = part
      link.target = '_blank'
      link.rel = 'noopener noreferrer'
      return link
    }))
  }
  body.append(text)
  if (message.evidence?.length) {
    const label = message.evidence.map(f=>f.key + ' v' + f.version).join(' · ')
    body.append(action('bookmark',label,()=>context.navigate('memory'),'citation'))
  }
  if (message.task) body.append(action('tasks','查看任务 · v' + message.task.revision,()=>openReceipt(context,message.task),'citation'))
  return body
}

export function renderChat(ctx, force) {
  const { state, person, pending } = ctx
  const host = $('#messages')
  const atEnd = host.scrollHeight - host.clientHeight - host.scrollTop < 60
  const list = state.messages.filter(m => m.role === person.id)
  const waiting = pending.get(person.id)
  const nodes = []
  if (!list.length && !waiting) {
    const welcome = el('div',undefined,'intro')
    welcome.append(avatar(person),el('h2',person.name),el('p',person.description),action('bookmark','查看角色记忆',()=>ctx.navigate('memory')))
    nodes.push(welcome)
  }
  if (waiting && !list.some(m => m.id > waiting.after && m.from === 'user' && m.text === waiting.text.trim()))
    list.push({from:'user',text:waiting.text,at:waiting.at})
  let day
  for (const message of list) {
    const current = new Date(message.at).toDateString()
    if (current !== day) {
      day = current
      nodes.push(el('div',day === new Date().toDateString() ? '今天' : new Date(message.at).toLocaleDateString('zh-CN'),'day'))
    }
    const line = el('article',undefined,'bubble ' + message.from)
    const user = message.from==='user'
    const name = user ? '你' : person.name
    const meta = el('div',undefined,'meta')
    const by = el('strong',name)
    meta.append(by)
    if (channels[message.channel]) meta.append(el('span',channels[message.channel]))
    meta.append(el('time',time(message.at)))
    const duplicate = button('',()=>copy(message.text),'copy')
    duplicate.append(icon('copy'))
    duplicate.title = '复制消息'
    duplicate.setAttribute('aria-label','复制消息')
    meta.append(duplicate)
    if (!user) line.append(avatar(person))
    const group = el('div')
    group.append(meta,messageBody(message,ctx))
    line.append(group)
    nodes.push(line)
  }
  if (waiting) {
    const status = el('div',undefined,'typing')
    status.append(avatar(person),el('span',person.name + ' 正在回复…'))
    nodes.push(status)
  }
  host.replaceChildren(...nodes)
  if (force || atEnd) host.scrollTop = host.scrollHeight
}

export function greeting(ctx) {
  const date = new Date()
  $('#today').textContent = date.toLocaleDateString('zh-CN',{month:'long',day:'numeric',weekday:'long'})
  const h = date.getHours()
  const period = h<5 ? '夜深了' : h<12 ? '早上好' : h<14 ? '中午好' : h<18 ? '下午好' : '晚上好'
  $('#hello').textContent = period + '，我是' + ctx.person.name
  const running = ctx.state.jobs.filter(j=>j.status==='running').length
  const scheduled = ctx.state.jobs.filter(j=>j.kind==='reminder' && j.status==='queued').length
  const parts = []
  if (running) parts.push(running + ' 项任务正在执行')
  if (scheduled) parts.push(scheduled + ' 条提醒已安排')
  $('#orientation').textContent = parts.join('，') || '今天想从哪件事开始？'
}
