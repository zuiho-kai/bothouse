import { $, el, button } from './forms.mjs'
import { action, avatar, copy, icon, time } from './ui.mjs'
import { openReceipt } from './work-view.mjs'
import { receiptGroups, renderReceiptBundle } from './receipt-bundle.mjs'
import { tokens } from './usage.mjs'

export const channelNames = { web:'客户端', onebot:'QQ', telegram:'Telegram', discord:'Discord', feishu:'飞书', pet:'桌面助手', job:'任务回执', hive:'蜂巢', direct:'直达' }

// Keep the historical wording intact, but surface corrections before a reader
// acts on the old reply. The desk carries only a short preview of each post.
export function forumUpdate(message,posts) {
  for (const piece of message?.trace?.pieces ?? []) {
    if (!piece.postId) continue
    const post = posts.find(p=>p.id===piece.postId)
    const claim = post?.conclusion
    if (!claim || claim.status==='confirmed' && post.revision===piece.revision) continue
    const excerpt = [...claim.text].slice(0,90).join('')
    const note = claim.status==='confirmed' ? '结论已更新至 v'+post.revision+' · '+excerpt+(claim.text===excerpt?'':'…') :
      claim.status==='expired' ? '结论已过期，请重新核实' : '结论已被替代，查看论坛'
    return {id:post.id,note}
  }
}

function sources(message,ctx) {
  const {trace} = message
  const details = el('details',undefined,'proof')
  details.ontoggle = () => {
    if (details.open && details.closest('article') === $('#messages article:last-of-type')) {
      details.scrollIntoView({block:'nearest'})
    }
  }
  const sent = trace.pieces.filter(p=>p.sent).length
  const online = trace.label==='搜索摘要'
  const summary = trace.mode==='town' ? '来自小镇手记' :
    trace.mode==='miss' ? (online?'联网查证':trace.label)+' · 未找到依据' :
    trace.mode==='reuse' ? '本轮使用的知识 · 沿用上次回答' :
    online ? '联网查证 · '+(sent?'送入模型 '+sent+' 条':'未调用模型') :
    trace.mode==='model' ? '本轮使用的知识 · 送入模型 '+sent+' 条' : '本轮使用的知识 · 本地查证'
  details.append(el('summary',summary))
  if (trace.engine) details.append(el('small','实际引擎 · '+trace.engine))
  for (const piece of trace.pieces) {
    const box=el('div',undefined,'proof-item')
    const {source,file,revision,postId,version,fact,url,line,updatedAt}=piece
    let text=piece.text, label=piece.title || file, go
    if (source==='fact') {
      const current=ctx.state.facts[ctx.person.id]?.find(f=>f.key===fact)
      label='私人约定 · '+fact+' v'+version
      text=current?.version===version ? current.value : '这版约定已更新或移除。'
      go=()=>ctx.navigate('memory')
    } else if (source==='forum') {
      const post=ctx.state.forum.find(p=>p.id===postId)
      const current=post?.conclusion?.status==='confirmed' && post.revision===revision
      label=file+' · v'+revision+(current?' · 已确认':' · 旧版或已失效')
      go=()=>ctx.navigate('forum',postId)
    } else if (source==='town') {
      label='我的小镇'
      go=()=>ctx.navigate('town')
    } else if (file) {
      label=file+' · 第 '+line+' 行'
      const doc=ctx.state.documents.find(d=>d.id===piece.id)
      if (doc) go=()=>ctx.navigate('library',piece.id+(doc.updatedAt===updatedAt?'/'+line:''))
    }
    if (go) box.append(action('upRight',label,go,'citation'))
    else if (url) {
      const a=el('a',label,'citation')
      a.href=url
      a.target='_blank'
      a.rel='noreferrer noopener'
      box.append(a)
    } else box.append(el('strong',label))
    if (text) box.append(el('p',text))
    const status=piece.sent?'本轮已送入':piece.reused?'已在上下文中，未重复送入':
      trace.mode==='reuse'?'版本相同，本轮没有调用模型':url?'联网结果，未送入模型':'仅本地展示'
    box.append(el('small',[status,piece.cited?'回答标记了 ['+(piece.index+1)+']':'',piece.publishedAt].filter(Boolean).join(' · ')))
    details.append(box)
  }
  return details
}

function messageBody(message, context) {
  const body = el('div',undefined,'body')
  const text = el('p',message.text)
  const {mode,questionId,code} = message.trace || {}
  const decision = message.from==='assistant' && ['proposal','resolved','expired'].includes(mode)
  if (mode==='no-model' || mode==='unassigned') {
    const actions = el('div',undefined,'resume-chat')
    const question = context.state.messages.find(m=>m.id===questionId && m.role===message.role && m.from==='user')
    if (mode==='no-model' || !context.state.chatModels.length)
      actions.append(action('layers','模型与设备',()=>context.navigate('engines')))
    else if (question) {
      actions.append(action('laptop','选择执行设备',()=>context.createTask('model',undefined,question.text)))
      if (context.state.chatModels.length>1) actions.append(action('hive','用原话分工',()=>context.splitWork(question.text)))
      if (message.channel!=='web') actions.append(el('small','从这里新建的工作只回到客户端。'))
    }
    if (question) actions.append(action('edit','放回输入框',()=>context.openChat(message.role,question.text)))
    body.append(text,actions)
    return body
  }
  const split = message.text.lastIndexOf('\n\n本地资料\n')
  if (!decision && message.from === 'assistant' && split > 0) {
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
    if (message.trace) body.append(sources(message,context))
    return body
  }
  if (!decision && message.from === 'assistant' && message.text.includes('\n搜索摘要\n')) {
    text.replaceChildren(...message.text.split(/(https?:\/\/[^\s]+)/).map((part,i) => {
      if (i%2===0) return part
      const link = el('a',part)
      link.href = part
      link.target = '_blank'
      link.rel = 'noopener noreferrer'
      return link
    }))
  }
  if (message.trace?.label==='论坛已确认结论') text.textContent=message.text.split('\n\n论坛已确认结论\n')[0]
  const update = forumUpdate(message,context.state.forum)
  if (update) body.append(action('forum',update.note,()=>context.navigate('forum',update.id),'claim-update'))
  body.append(text)
  if (message.trace?.label==='论坛已确认结论') {
    for (const p of message.trace.pieces.filter(p=>p.postId)) {
      const quotation = !update && (p.sent || message.trace.mode==='reuse') && !text.textContent.includes(p.text)
      const label = p.file+' · v'+p.revision+(quotation?' · 确认原文「'+p.text+'」':'')
      body.append(action('forum',label,()=>context.navigate('forum',p.postId),'citation'))
    }
  }
  if (decision && mode==='proposal' && code) {
    // A newer web proposal replaces the old one. IM peers sharing this role
    // can still have separate pending proposals on the same platform.
    const closed = context.state.messages.find(m=>m.id>message.id && m.role===message.role &&
      m.channel===message.channel && m.from==='assistant' && (
        m.channel==='web' && m.trace?.mode==='proposal' ||
        m.trace?.code===code && (m.trace.mode==='resolved' || m.trace.mode==='expired')
      ))
    if (closed) {
      const labels = {proposal:'已被新提议替换',resolved:'提议已处理',expired:'提议已过期'}
      body.append(el('small',labels[closed.trace.mode]))
    }
    else if (message.channel!=='web') body.append(el('small','请回原私聊确认或放弃。'))
    else {
      const actions = el('div',undefined,'resume-chat controls')
      const label = message.trace.action==='reminder' ? '确认设置提醒' : message.trace.action==='revise' ? '确认修改' : '确认派出'
      const accept = action('check',label,()=>context.send('/确认 '+code,true,true),'primary')
      const cancel = action('close','放弃',()=>context.send('/放弃 '+code,true,true))
      accept.disabled = cancel.disabled = context.pending.has(message.role)
      actions.append(accept,cancel)
      body.append(actions)
    }
  }
  if (message.trace && !decision) body.append(sources(message,context))
  if (message.chatOnly) {
    const prompt = context.state.messages.find(m=>m.id===message.chatOnly && m.role===message.role && m.from==='user')
    const note = el('div',undefined,'resume-chat')
    note.append(el('small','对话回复 · 本轮未派工'))
    if (message.channel==='web' && prompt) {
      note.append(action('laptop','改为后台任务',()=>context.createTask('model',undefined,prompt.text)))
      if (context.state.chatModels.length>1) note.append(action('hive','用原话分工',()=>context.splitWork(prompt.text)))
    }
    body.append(note)
  }
  if (message.group) body.append(action('hive','打开协作群',()=>context.navigate('group',message.group),'citation'))
  if (message.evidence?.length) {
    const label = message.evidence.map(f=>f.key + ' v' + f.version).join(' · ')
    body.append(action('bookmark',label,()=>context.navigate('memory'),'citation'))
  }
  if (message.task) body.append(action('tasks','查看任务 · v' + message.task.revision,()=>openReceipt(context,message.task),'citation'))
  return body
}

export function renderChat(ctx, force) {
  const { state, person, pending, failed } = ctx
  const host = $('#messages')
  const expanded = new Set([...host.querySelectorAll('details[open]')].map(d=>d.closest('article')?.dataset.id))
  const atEnd = host.scrollHeight - host.clientHeight - host.scrollTop < 60
  const list = state.messages.filter(m => m.role === person.id)
  const waiting = pending.get(person.id)
  const nodes = []
  const retained = failed.get(person.id) || []
  if (!list.length && !waiting && !retained.length) {
    const welcome = el('div',undefined,'intro')
    welcome.append(avatar(person),el('h2',person.name),el('p',person.description),action('bookmark','查看角色记忆',()=>ctx.navigate('memory')))
    nodes.push(welcome)
  }
  if (waiting && !list.some(m => m.id > waiting.after && m.from === 'user' && m.text === waiting.text.trim()))
    list.push({from:'user',text:waiting.text,at:waiting.at})
  function bubble(message) {
    const line = el('article',undefined,'bubble ' + message.from)
    line.dataset.id = message.id
    const user = message.from==='user'
    const name = user ? '你' : person.name
    const meta = el('div',undefined,'meta')
    const by = el('strong',name)
    meta.append(by)
    if (message.engine) {
      const engine=el('span',message.engine,'reply-engine')
      engine.title=message.engine
      meta.append(engine)
    }
    const channel = state.demoChatUrl && message.channel==='onebot' ? '模拟 QQ' : channelNames[message.channel]
    if (channel) meta.append(el('span',channel))
    meta.append(el('time',time(message.at)))
    const duplicate = button('',()=>copy(message.text),'copy')
    duplicate.append(icon('copy'))
    duplicate.title = '复制消息'
    duplicate.setAttribute('aria-label','复制消息')
    meta.append(duplicate)
    const save = action('forum','发到论坛',()=>ctx.share({
      title:name+'的消息', body:message.text, source:name+' · 私聊消息 #'+message.id,
    }),'send-post')
    if (message.id) meta.append(save)
    if (!user) line.append(avatar(person))
    const group = el('div')
    group.append(meta,messageBody(message,ctx))
    if (message.usage) group.append(el('small','前台 · '+tokens(message.usage),'token-count'))
    if (expanded.has(String(message.id))) group.querySelector('details')?.setAttribute('open','')
    line.append(group)
    return line
  }
  let day
  for (const rows of receiptGroups(list)) {
    const date = new Date(rows[0].at)
    if (date.toDateString() !== day) {
      day = date.toDateString()
      nodes.push(el('div',day === new Date().toDateString() ? '今天' : date.toLocaleDateString('zh-CN'),'day'))
    }
    nodes.push(renderReceiptBundle(rows,state.hive.groups,host,bubble))
  }
  for (const [index,text] of retained.entries()) {
    const item = el('article',undefined,'failed-message')
    item.append(el('strong','未确认送达'),el('p',text),
      action('copy','复制原文',()=>copy(text)),
      action('close','移除',()=>{
        retained.splice(index,1)
        renderChat(ctx,false)
      }))
    nodes.push(item)
  }
  if (waiting) {
    const status = el('div',undefined,'typing')
    status.append(avatar(person),el('span',person.name + ' 正在回复…'))
    nodes.push(status)
  }
  host.replaceChildren(...nodes)
  if (force || atEnd) host.scrollTop = host.scrollHeight
}
