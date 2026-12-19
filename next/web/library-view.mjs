import { $, button, el, field, form, factForm, request } from './forms.mjs'
import { action, avatar, copy, download, heading, icon, row, stamp, toast } from './ui.mjs'
import { showRevision } from './work-view.mjs'

function size(bytes) {
  return bytes < 1024 ? bytes + ' B' : (bytes / 1024).toFixed(1) + ' KB'
}

export function documentForm(ctx, doc, fromFile = false) {
  const { state, navigate, refresh } = ctx
  const box = form(doc ? '编辑资料' : fromFile ? '导入文档' : '新建笔记',doc ? '保存修改' : '保存到知识库',async () => {
    const name = title.value.trim()
    const file = /\.(md|txt)$/i.test(name) ? name : name + '.md'
    const existing = state.documents.find(item=>item.name === file)
    if (!doc && existing && !replace.checked) {
      replace.parentElement.hidden = false
      replace.parentElement.lastChild.textContent = '更新同名资料「' + file + '」'
      throw new Error('同名资料已存在，请改名或确认更新。')
    }
    const saved = await request('save-document', { name:file, text:content.value, topic:topic.value })
    await refresh()
    navigate('library',saved.id)
    toast('已保存，提到「' + saved.topic + '」时会先查这份资料')
  })
  let upload
  if (!doc) {
    upload = field('本地文档（可选）','file')
    upload.accept = '.md,.txt,text/markdown,text/plain'
    upload.onchange = async () => {
      const file = upload.files[0]
      if (!file) return
      const error = $('#formError')
      error.textContent = ''
      try {
        if (!/\.(md|txt)$/i.test(file.name) || file.size > 131072) throw new Error('支持不超过 128 KB 的 .md 或 .txt 文件。')
        const text = new TextDecoder('utf-8',{fatal:true}).decode(await file.arrayBuffer())
        title.value = file.name
        topic.value = file.name.replace(/\.(md|txt)$/i,'')
        content.value = text
        replace.checked = false
        replace.parentElement.hidden = true
      } catch (e) {
        error.textContent = e.name === 'TypeError' ? '请用 UTF-8 编码保存这份文件。' : e.message
        upload.value = ''
      }
    }
  }
  const title = field('资料名称','text',doc?.name || '')
  title.placeholder = '如 夏季出行计划'
  title.required = true
  title.readOnly = !!doc
  title.maxLength = 255
  const topic = field('自动查证的主题','text',doc?.topic || '')
  topic.placeholder = '对话里提到这个词，会先读原文。默认用文件名'
  topic.maxLength = 255
  const content = field('正文','textarea',doc?.text || '')
  content.rows = 7
  content.placeholder = '输入内容，或从本机选择一份 Markdown / TXT 文档'
  content.required = true
  const replace = el('input')
  replace.type = 'checkbox'
  const label = el('label')
  label.append(replace,el('span','替换同名资料'))
  label.hidden = true
  title.oninput = () => { replace.checked = false; label.hidden = true }
  box.append(label,el('p','保存在当前账号的资料库，所有角色都能查阅。选用模型回答时，会将相关片段发送给该模型。'))
  if (fromFile) upload.click()
  else (doc ? content : title).focus()
}

function documentRow(doc, click) {
  const entry = row(doc.name,stamp(doc.updatedAt) + ' · ' + size(doc.bytes),icon('file'),click)
  entry.append(icon('chevron'))
  return entry
}

export function recentDocuments(host,ctx) {
  host.replaceChildren()
  for (const doc of ctx.state.documents.slice(0,3)) host.append(documentRow(doc,()=>ctx.navigate('library',doc.id)))
}

function saveFact(ctx,fact) {
  factForm(ctx.person.id,fact,null,async () => {
    await ctx.refresh()
    ctx.navigate('memory')
    toast('已保存在' + ctx.person.name + '的记忆中')
  })
}

function memoryList(page,ctx) {
  const {state,person,refresh} = ctx
  const facts = state.facts[person.id]
  const controls = el('div',undefined,'controls')
  const intro = el('p','只用于你和' + person.name + '的对话。修改和忘记会更新后续上下文，历史消息会保留。','subtle')
  controls.append(avatar(person),el('strong',person.name),action('plus','新建记忆',()=>saveFact(ctx)))
  page.append(controls,intro)
  if (!facts.length) page.append(el('p','还没有约定。可以在这里写下自己常用的称呼、偏好或项目决定。','quiet'))
  for (const fact of facts) {
    const entry = el('article',undefined,'record')
    const actions = el('div',undefined,'controls')
    const source = fact.source
    actions.append(action('edit','编辑',()=>saveFact(ctx,fact),'ghost'),button('忘记',()=>{
      form('忘记「' + fact.key + '」？','确认忘记',async () => {
        await request('forget',{ role:person.id,key:fact.key })
        await refresh()
      }).append(el('p','以后不再使用这条记忆，原有对话和活动记录会保留。'))
    },'danger'))
    entry.append(heading(fact.key,actions),el('pre',fact.value),
      el('small',stamp(fact.updatedAt) + ' · v' + fact.version + (source?.jobId ? ' · 任务 ' + source.jobId.slice(0,8) + ' v' + source.revision : source?.message ? ' · 消息 ' + source.message : ' · 手动保存')))
    if (source?.jobId) entry.append(action('tasks','查看原始回执',()=>showRevision(source.jobId, source.revision),'ghost'))
    page.append(entry)
  }
}

function wikiTarget(source, href) {
  const target = href.trim().replace(/\s+(?:"[^"]*"|'[^']*'|\([^()]*\))$/, '')
  const raw = target.startsWith('<') && target.endsWith('>') ? target.slice(1,-1) : target
  let path
  try { path = decodeURIComponent(raw.split('#')[0]) } catch { return }
  if (!/\.md$/i.test(path) || path.startsWith('/') || /[:\\／?]/.test(path)) return
  const parts = source.split('／').slice(0,-1)
  for (const part of path.split('/')) {
    if (part === '.' || !part) continue
    if (part === '..') {
      if (parts.length === 1) return
      parts.pop()
    } else parts.push(part)
  }
  return parts.join('／')
}

function wikiLinks(body, doc, { state, navigate }) {
  if (!doc.name.startsWith('wiki／') || !/\.md$/i.test(doc.name)) return
  // Resolve against this account's metadata only. Never render Markdown as HTML.
  const docs = new Map(state.documents.map(item=>[item.name,item]))
  const seen = new Set([doc.id])
  const links = el('div',undefined,'controls')
  links.setAttribute('role','navigation')
  links.setAttribute('aria-label','文内链接')
  links.append(el('small','文内链接'))
  for (const [,label,href] of doc.text.matchAll(/(?<!!)\[([^\[\]\r\n]+)\]\(((?:[^()\r\n]|\([^()\r\n]*\))+)\)/g)) {
    const name = wikiTarget(doc.name,href)
    if (!name) continue
    const target = docs.get(name)
    if (!target || seen.has(target.id)) continue
    seen.add(target.id)
    const link = button(label,()=>navigate('library',target.id))
    link.title = target.name
    links.append(link)
  }
  if (seen.size > 1) body.append(links)
}

function showDoc(host, doc, ctx) {
  const body = el('div',undefined,'detail')
  const controls = el('div',undefined,'controls')
  const { refresh, navigate, send } = ctx
  const remove = () => form('移除这份资料？','确认移除',async () => {
    await request('remove-document',{id:doc.id})
    await refresh()
    navigate('library')
  }).append(el('p','将从个人资料库移除「' + doc.name + '」。你的原文件和历史聊天会保留。'))
  controls.append(action('search','查原文',()=>send('/资料 ' + doc.topic, true),'primary'),
    action('forum','发到论坛',()=>ctx.share({title:doc.topic,body:doc.text,source:doc.name+' · '+stamp(doc.updatedAt)})),
    action('edit','编辑',()=>documentForm(ctx,doc)),action('download','导出',()=>download(doc.name,doc.text)),button('移除',remove,'danger'))
  body.append(el('h2',doc.name),el('small','自动查证 · ' + doc.topic + '   /   ' + stamp(doc.updatedAt)),controls)
  wikiLinks(body,doc,ctx)
  const lines = el('div',undefined,'lines')
  for (const [i,line] of doc.text.split(/\r?\n/).entries()) {
    const p = el('div',line || ' ')
    p.dataset.line = i+1
    lines.append(p)
  }
  body.append(heading('原文',action('copy','复制',()=>copy(doc.text),'ghost')),lines)
  host.replaceChildren(body)
}

export function showLibrary(page,ctx,memories) {
  const { state, navigate, id } = ctx
  const buttons = el('div',undefined,'controls')
  buttons.append(action('edit','新建笔记',()=>documentForm(ctx)),action('upload','导入资料',()=>documentForm(ctx,null,true),'primary'))
  const header = heading('知识库', buttons)
  const tabs = el('div',undefined,'filters')
  for (const [label,route] of [['个人资料','library'],['角色记忆','memory']]) {
    const b = button(label,()=>navigate(route))
    b.setAttribute('aria-pressed', String((route === 'memory') === memories))
    tabs.append(b)
  }
  page.replaceChildren(header,tabs)
  if (memories) return memoryList(page,ctx)
  const docs = state.documents
  if (!docs.length) {
    const empty = el('div',undefined,'empty-docs')
    empty.append(icon('library'), el('h2','让回答能追溯到原文'),el('p','导入会议记录、项目说明或旅行计划。以后问到指定主题，先读最新内容，再标明文件和行号。'),action('plus','写下第一份资料',()=>documentForm(ctx),'primary'))
    empty.append(action('search','搜索小屋与网络',()=>navigate('search')))
    page.append(empty)
    return
  }
  const layout = el('div',undefined,'split')
  const list = el('div',undefined,'list')
  const pane = el('div')
  const search = el('input')
  search.type = 'search'
  search.placeholder = '搜索文件名、主题或正文'
  search.setAttribute('aria-label','搜索个人资料')
  const entries = el('div')
  let ticket = 0
  async function activate(chosen,line,scroll = false) {
    const turn = ++ticket
    const doc = await request('document',{id:chosen})
    if (turn !== ticket || !page.contains(layout)) return
    history.replaceState(null,'','#library/' + chosen)
    for (const button of entries.children) button.setAttribute('aria-pressed',String(button.dataset.id === chosen))
    showDoc(pane,doc,ctx)
    const target = line && pane.querySelector('[data-line="' + line + '"]')
    if (target) {
      target.className = 'hit'
      target.scrollIntoView({block:'center'})
    } else if (scroll && matchMedia('(max-width:760px)').matches) pane.scrollIntoView({block:'start'})
  }
  async function fill() {
    const query = search.value.trim()
    const hits = query ? await request('find',{query}) : []
    if (search.value.trim() !== query) return
    const filtered = docs.filter(doc=>[doc.name,doc.topic].some(v=>v.toLowerCase().includes(query.toLowerCase())) || hits.some(h=>h.id===doc.id))
    entries.replaceChildren()
    for (const doc of filtered) {
      const hit = hits.find(h=>h.id===doc.id)
      const entry = documentRow(doc,()=>activate(doc.id,hit?.line,true))
      entry.dataset.id = doc.id
      if (hit) entry.querySelector('small').textContent = '第 ' + hit.line + ' 行 · ' + hit.text
      entries.append(entry)
    }
    if (!filtered.length) {
      ticket++
      entries.append(el('p','没有匹配的资料','quiet'))
      pane.replaceChildren()
      return
    }
    const wanted = filtered.find(d=>d.id===id) || filtered[0]
    const cited = id === wanted.id && !query ? Number(location.hash.split('/')[2]) : null
    await activate(wanted.id,cited || hits.find(h=>h.id===wanted.id)?.line)
  }
  search.maxLength = 256
  search.oninput = fill
  list.append(search,entries)
  layout.append(list,pane)
  page.append(layout)
  fill()
}
