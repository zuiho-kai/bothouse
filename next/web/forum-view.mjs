// A discussion belongs to the account. Only an explicitly confirmed conclusion
// is eligible for retrieval. The composer stays mounted during state refreshes.
const views = new WeakMap()
const icons = {
  plus: 'M12 5v14M5 12h14',
  search: 'M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 0 1 15 0ZM16 16l5 5',
  check: 'm5 12 4 4 10-10',
  chat: 'M21 13a5 5 0 0 1-5 5h-6l-6 3v-5a5 5 0 0 1-1-3V9a5 5 0 0 1 5-5h8a5 5 0 0 1 5 5ZM8 9h8M8 13h5',
  invite: 'M15 20v-2c0-5-12-5-12 0v2M13 7a4 4 0 1 1-8 0 4 4 0 1 1 8 0Zm6 2v6m-3-3h6',
  person: 'M20 21v-2c0-7-16-7-16 0v2M16 7a4 4 0 1 1-8 0 4 4 0 1 1 8 0Z',
  link: 'm9 15 6-6m-5 0 4-4a4 4 0 1 1 5 5l-4 4M9 10l-4 4a4 4 0 1 0 5 5l4-4',
  close: 'm6 6 12 12M6 18 18 6',
  back: 'M20 12H4m7-7-7 7 7 7',
  time: 'M3 11a9 9 0 1 1 2 7M3 5v6h6m3-4v5l3 2',
  flag: 'M5 21V4c5-4 9 4 15 0v10c-6 4-10-4-15 0',
  edit: 'm4 20 5-1L21 7l-4-4L5 15ZM14 6l4 4',
  spark: 'M10 3c1 6 2 8 8 9-6 1-7 3-8 9-1-6-2-8-8-9 6-1 7-3 8-9ZM19 2v6m-3-3h6',
}
function icon(name) {
  const ns = 'http://www.w3.org/2000/svg'
  const svg = document.createElementNS(ns, 'svg')
  svg.setAttribute('viewBox', '0 0 24 24')
  svg.setAttribute('aria-hidden', 'true')
  const path = document.createElementNS(ns, 'path')
  path.setAttribute('d', icons[name])
  svg.append(path)
  return svg
}

function el(tag, cls, ...children) {
  const node = document.createElement(tag)
  if (cls) node.className = 'kf-' + cls
  node.append(...children)
  return node
}

function button(label, click, cls = 'btn', symbol) {
  const node = el('button', cls)
  node.type = 'button'
  if (symbol) node.append(icon(symbol))
  node.append(label)
  node.onclick = click
  return node
}

function stamp(ms, compact = false) {
  const date = new Date(ms)
  const today = new Date()
  if (compact && date.toDateString() === today.toDateString())
    return date.toLocaleTimeString('zh-CN', { hour:'2-digit', minute:'2-digit' })
  return date.toLocaleString('zh-CN', {
    year:date.getFullYear() !== today.getFullYear() ? 'numeric' : undefined,
    month:'numeric', day:'numeric', ...(!compact && {hour:'2-digit', minute:'2-digit'}),
  })
}

const labels = { pending:'待确认', confirmed:'已确认', expired:'已过期', superseded:'已替代' }
function stateOf(post) {
  return post.conclusion?.status ?? 'pending'
}

function sourceLine(source) {
  const line = el('div','source',icon('link'),el('span','source-label','来源'))
  const url = URL.parse(source)
  if (url && ['https:', 'http:'].includes(url.protocol) && !url.username && !url.password) {
    const link = el('a', '', source)
    link.href = url.href
    link.target = '_blank'
    link.rel = 'noreferrer noopener'
    line.append(link)
  } else line.append(el('span','',source))
  return line
}

const forms = {
  post:['新建帖子', '发布帖子'],
  reply:['跟帖', '发表回复'],
  counterexample:['补充反例', '发表反例'],
  invite:['邀请角色讨论', '邀请回复 · 1 次调用'],
  confirm:['确认结论', '确认并启用'],
  correct:['修正结论', '保存修正'],
  expire:['将结论标为过期？', '确认过期'],
}

function compose(view, op, post, seed = {}) {
  const { dialog, options } = view
  const [title, submitText] = forms[op]
  const close = button('关闭', () => dialog.close(), 'icon', 'close')
  const form = el('form','form')
  const fields = el('div','inputs')
  const error = el('p','error')
  error.setAttribute('role','alert')
  const submit = button(submitText, null, op === 'expire' ? 'danger' : 'primary')
  submit.type = 'submit'
  const cancel = button('取消', () => dialog.close())
  const footer = el('div','actions',cancel, submit)
  const heading = el('h2','', title)
  dialog.setAttribute('aria-label', title)
  form.append(el('div','line',heading,close),fields,error,footer)
  dialog.replaceChildren(form)

  function field(name, label, max, value, placeholder, rows = 0) {
    const input = el(rows ? 'textarea' : 'input')
    input.name = name
    input.maxLength = max
    input.required = name !== 'source'
    input.placeholder = placeholder
    input.setAttribute('aria-label',label)
    input.value = value || ''
    if (rows) input.rows = rows
    fields.append(el('label','field', label, input))
    return input
  }

  if (post) fields.append(el('p','subject', post.title))
  if (op === 'post') {
    field('title','帖子标题',120,seed.title,'例如，周末影展在哪里集合？')
    field('topic','主题词',64,seed.topic,'例如，海风影展')
    fields.append(el('p','hint','选一个容易在对话里提到的名称。同一主题的地点、时间等可以分帖确认。'))
  }
  if (op === 'invite') {
    if (!options.data.chatModels.length) {
      fields.append(el('p','body','还没有可用的回复模型。你可以先手动跟帖，或接入模型后再邀请角色。'))
      footer.replaceChildren(cancel, button('前往模型与设备', () => {
        dialog.close()
        options.navigate('engines')
      },'primary'))
      dialog.oncancel = null
      dialog.showModal()
      return
    }
    const select = el('select')
    select.name = 'role'
    for (const resident of options.data.residents)
      select.add(new Option(resident.name,resident.id,false,resident.id === options.selected))
    const model = el('select')
    model.name = 'model'
    model.required = true
    model.add(new Option('请选择本次使用的模型',''))
    for (const key of options.data.chatModels) model.add(new Option(key,key))
    submit.disabled = true
    model.onchange = () => { submit.disabled = !model.value }
    fields.append(el('label','field','选择角色',select),el('label','field','回复模型',model),
      el('p','hint','仅用于这次回复，不改变聊天模型。外部模型可能消耗服务商额度。'),
      el('p','notice','将发送角色设定、帖子主题与正文、来源、最近 4 条回复的节选和当前有效结论。不会额外读取私聊或个人约定。'))
  } else if (op === 'expire') {
    fields.append(el('p','body', post.conclusion.text),
      el('p','hint','过期后，聊天将停止自动使用这条结论。原帖、回复和历史版本都会保留。'))
  } else {
    const decision = op === 'confirm' || op === 'correct'
    const label = {post:'正文', reply:'回复内容', counterexample:'反例与适用条件'}[op] || '当前结论'
    const placeholder = {post:'写下要讨论的问题、已知情况和需要核实的细节。', reply:'写下你的看法或补充证据。',
      counterexample:'在哪些情况下，原来的结论不成立？'}[op] || '写下可以直接用于回答的结论，注明适用范围。'
    const body = field('text',label,decision ? 500 : 4000,seed.body,placeholder,decision ? 4 : 5)
    const counter = el('span','count')
    body.oninput = () => { counter.textContent = body.value.length + ' / ' + body.maxLength }
    body.oninput()
    body.parentNode.append(counter)
    field('source','来源（可选）',500,seed.source,'链接、资料名称与行号，或任务编号')
    if (decision) {
      const date = el('input')
      date.type = 'datetime-local'
      date.name = 'until'
      if (op === 'correct' && post.conclusion.expiresAt) {
        const expiry = new Date(post.conclusion.expiresAt)
        date.value = new Date(expiry.getTime() - expiry.getTimezoneOffset() * 60000).toISOString().slice(0,16)
      }
      date.setAttribute('aria-label','有效期至')
      fields.append(el('label','field','有效期至（留空表示长期有效）',date))
      const others = options.data.forum.filter(p => p.id !== post.id && fold(p.topic) === fold(post.topic) && stateOf(p) === 'confirmed')
      if (op === 'confirm' && others.length) {
        const replace = el('select')
        replace.name = 'replace'
        replace.required = true
        replace.add(new Option('请选择如何处理已有结论',''))
        replace.add(new Option('讨论不同问题，保留已有结论','keep'))
        for (const other of others)
          replace.add(new Option('替代《' + other.title + '》v' + other.revision + ' · ' + other.conclusion.text, other.id))
        const preview = el('p','notice')
        preview.setAttribute('aria-live','polite')
        replace.onchange = () => {
          const target = others.find(p => p.id === replace.value)
          preview.textContent = target ? '将停用《' + target.title + '》v' + target.revision + ' 的结论「' + target.conclusion.text + '」。'
            : '主题「' + post.topic + '」已有 ' + others.length + ' 条结论。地点和时间可以并列。若地点变更，请替代原地点，避免同时引用两个答案。'
          submit.disabled = !replace.value
        }
        replace.onchange()
        fields.append(el('label','field','已有结论',replace),preview)
      } else fields.append(el('p','hint',op === 'correct' ? '只修正本帖结论，其他帖子不受影响。' :
        '确认后，本账号的所有角色都能在相关聊天中使用。'))
    }
  }

  dialog.oncancel = e => { if (cancel.disabled) e.preventDefault() }
  form.onsubmit = async event => {
    event.preventDefault()
    if (submit.disabled) return
    const values = Object.fromEntries([...new FormData(form)].map(([k,v]) => [k,v.trim()]))
    const action = { op, ...(post && {id:post.id}) }
    if (op === 'invite') Object.assign(action, { role:values.role, model:values.model })
    if (op === 'confirm') {
      const target = options.data.forum.find(p => p.id === values.replace)
      action.replace = target ? { id:target.id, revision:target.revision } : null
    }
    if (['confirm','correct','expire'].includes(op)) action.revision = post.revision
    for (const input of form.querySelectorAll('input,textarea')) {
      const value = values[input.name]
      if ((input.required && !value) || (input.maxLength > 0 && value.length > input.maxLength)) {
        error.textContent = !value ? '请填写必填内容。' : '请精简到 ' + input.maxLength + ' 字以内。'
        input.focus()
        return
      }
      if (input.name === 'until') {
        action.expiresAt = value ? new Date(value).getTime() : null
        if (value && !(action.expiresAt > Date.now())) {
          error.textContent = '请选择未来的过期时间。'
          input.focus()
          return
        }
      } else action[input.name] = value
    }
    error.textContent = ''
    submit.textContent = op === 'invite' ? '正在邀请…' : '保存中…'
    for (const node of form.elements) node.disabled = true
    try {
      const saved = await view.options.act(action)
      if (saved?.id && saved.replies) {
        const list = view.options.data.forum
        view.posts = [saved,...list.filter(p => p.id !== saved.id)]
      }
      dialog.close()
      view.query.value = ''
      view.filter = 'all'
      view.open(saved?.id && saved.replies ? saved.id : post?.id, op)
    } catch (e) {
      error.textContent = e.message
      for (const node of form.elements) node.disabled = false
      submit.textContent = submitText
    }
  }
  dialog.showModal()
  form.querySelector('input,textarea,select')?.focus()
}

const fold = value => value.trim().normalize('NFKC').toLowerCase()
function findHits(post, query) {
  const floor = fold(query).match(/(?:^|\s)第?\s*(\d+)\s*楼(?=\s|$)/u)
  const words = fold(query).replace(floor?.[0] || '', ' ').trim().split(/\s+/)
  const contains = (...fields) => {
    const text = fold(fields.join(' '))
    return words.every(term => text.includes(term))
  }
  const floors = new Set()
  const revisions = new Set()
  if ((!floor || Number(floor[1]) === 1) && contains(post.title,post.topic,post.text,post.source,post.id)) floors.add(1)
  post.replies.forEach((r,i) => {
    if (floor && Number(floor[1]) !== i + 2) return
    if (contains(post.title,post.topic,r.text,r.source,r.author?.name,r.id)) floors.add(i + 2)
  })
  if (!floor) for (const c of post.history)
    if (contains(post.title,post.topic,c.text,c.source,'v' + c.revision)) revisions.add(c.revision)
  return { floors, revisions }
}

function pill(status) {
  const badge = el('span','pill',labels[status])
  badge.dataset.status = status
  return badge
}

function conclusionPanel(view, post, hits) {
  const { conclusion: current, history } = post
  const active = stateOf(post) === 'confirmed'
  const box = el('section', 'decision')
  box.dataset.active = String(active)
  if (active) {
    const meta = el('div','meta',icon('check'),el('strong','','当前结论'), 'v' + current.revision,
      el('span','until', current.expiresAt ? stamp(current.expiresAt) + ' 到期' : '长期有效'))
    box.append(meta,el('p','claim',current.text))
    if (current.source) box.append(sourceLine(current.source))
    else box.append(el('p','source',icon('link'),'未注明来源'))
    const { data, selected } = view.options
    const last = data.messages.findLast(m => m.role === selected && m.trace?.pieces.some(p =>
      p.postId === post.id && p.revision === current.revision))
    const piece = last?.trace.pieces.find(p => p.postId === post.id && p.revision === current.revision)
    const name = data.residents.find(r => r.id === selected).name
    const status = piece?.sent ? '已送入 ' + last.trace.engine :
      last?.trace.mode === 'reuse' ? '沿用上次回答，未重复调用模型' : '本地查证，未调用模型'
    box.append(el('p','usage',icon('spark'),last ? name + ' · ' + stamp(last.at) + ' · ' + status :
      '聊天提到「' + post.topic + '」时，可在回答下方展开「本轮使用的知识」。'))
    box.append(el('div','tools',
      button('修正结论', () => compose(view,'correct',post,{body:current.text,source:current.source}), 'link','edit'),
      button('标为过期', () => compose(view,'expire',post),'link','time')))
    if (hits?.revisions.has(current.revision)) box.classList.add('kf-hit')
  } else {
    const note = {pending:'核实后直接确认，或从下方回复中选一条。',
      expired:'聊天已停用这条结论。重新核实后可再次确认。', superseded:'另一帖替代了这条结论，聊天已停用旧版。'}
    const explanation = el('div','',el('strong','',current ? '结论' + labels[current.status] : '等待确认结论'),
      el('p','hint',note[stateOf(post)]))
    box.append(el('div','line',explanation,button('确认结论',() => compose(view,'confirm',post,
      {body:current?.text ?? post.text,source:current?.source ?? post.source}),'primary','check')))
  }
  const old = history.filter(c => !active || c.revision !== current.revision).toReversed()
  if (old.length) {
    const log = el('details','history',el('summary','', '历史结论 · ' + old.length + ' 版'))
    for (const revision of old) {
      const row = el('div','revision',el('div','meta',pill(revision.status),el('strong','','v' + revision.revision),
        el('time','',stamp(revision.createdAt))),el('p','body',revision.text))
      if (revision.source) row.append(sourceLine(revision.source))
      if (hits?.revisions.has(revision.revision)) {
        row.classList.add('kf-hit')
        log.open = true
      }
      log.append(row)
    }
    box.append(log)
  }
  return box
}

function detail(view, post, hits) {
  const { residents } = view.options.data
  const active = stateOf(post) === 'confirmed'
  const head = el('div','topic',el('span','','# ' + post.topic))
  const recipient = el('select')
  recipient.setAttribute('aria-label','提问对象')
  for (const r of residents) recipient.add(new Option(r.name,r.id,false,r.id === view.options.selected))
  const question = post.title.includes(post.topic) && /[?？]$/.test(post.title)
  const field = post.conclusion?.field
  const prompt = question ? post.title : ['/论坛', post.topic, field].filter(Boolean).join(' ')
  const broad = !question && !field && view.posts.some(p =>
    p.id !== post.id && fold(p.topic) === fold(post.topic) && stateOf(p) === 'confirmed')
  const ask = button(broad ? '按主题查' : '带到聊天',
    () => view.options.openChat(recipient.value,prompt),'btn','chat')
  ask.title = broad ? '带到聊天查询同主题的有效结论，可能包含其他帖子' : '将问题填入聊天框，由你决定是否发送'
  const children = [el('div','line',head,el('div','ask',recipient,ask)),el('h2','title',post.title),conclusionPanel(view,post,hits)]
  const invite = button('邀请角色',() => compose(view,'invite',post),'btn','invite')
  invite.disabled = !residents.length
  const controls = el('div','tools', invite,
    button('补充反例',() => compose(view,'counterexample',post),'btn','flag'),
    button('跟帖',() => compose(view,'reply',post),'primary','plus'))
  children.push(el('div','discussion',el('div','',el('strong','','讨论 · ' + (post.replies.length + 1) + ' 楼'),
    el('p','hint','讨论与反例不会自动用于聊天')),controls))
  const floors = [post,...post.replies]
  for (const [i,item] of floors.entries()) {
    const author = item.author
    const resident = author && residents.find(r => r.id === author.id)
    const face = resident?.avatar ? el('img','avatar') : el('span','avatar',author?.name.slice(0,1) ?? icon('person'))
    if (resident?.avatar) {
      face.alt = ''
      face.src = resident.avatar
    }
    const kind = item.kind === 'counterexample'
    const who = el('div','meta',face,el('strong','',author?.name || '我'))
    if (!i || kind) who.append(el('span',kind ? 'counter' : 'author',kind ? '反例' : '原帖'))
    who.append(el('time','',stamp(item.createdAt)),el('span','number',(i+1) + ' 楼'))
    const floor = el('article','floor',who,el('p','body',item.text))
    if (hits?.floors.has(i+1)) floor.classList.add('kf-hit')
    if (item.source) floor.append(sourceLine(item.source))
    if (i || active) {
      const use = button(active ? '据此修正' : '确认为结论',
        () => compose(view,active?'correct':'confirm',post,{body:item.text,source:item.source || '本帖第 ' + (i+1) + ' 楼'}),
        'link','check')
      use.setAttribute('aria-label','第 ' + (i+1) + ' 楼' + use.textContent)
      floor.append(use)
    }
    children.push(floor)
  }
  return children
}

function emptyView(view, searching) {
  const art = el('div','art',icon(searching ? 'search' : 'chat'))
  const label = searching ? '没有找到匹配的帖子' : '这里还没有帖子'
  const hint = searching ? '换个关键词，或清空筛选查看所有帖子。' : '发帖讨论一个问题，邀请角色补充。确认结论后，所有角色都能在相关聊天中查到它。'
  const panel = el('div','empty',art,el('h2','',label),el('p','hint',hint))
  if (searching) panel.append(button('清空筛选',() => { view.filter='all'; view.query.value=''; paint(view) }))
  else panel.append(button('发布第一帖',() => compose(view,'post'),'primary','plus'))
  return panel
}

function paint(view) {
  const { posts, query, panel, list, section, filters } = view
  const q = query.value.trim()
  const count = posts.filter(p => stateOf(p) === 'confirmed').length
  view.count.textContent = posts.length + ' 个帖子 · ' + count + ' 条有效结论'
  section.classList.toggle('kf-empty-forum',!posts.length)
  for (const btn of filters.children) btn.setAttribute('aria-pressed',String(btn.value === view.filter))
  const matches = []
  for (const post of posts) {
    if (view.filter !== 'all' && stateOf(post) !== view.filter) continue
    const hits = q ? findHits(post, q) : null
    if (!hits || hits.floors.size || hits.revisions.size) matches.push({post,hits})
  }
  const choice = matches.find(m => m.post.id === view.id) || matches[0]
  section.classList.toggle('kf-none',!choice)
  section.classList.toggle('kf-reading',!!choice && view.reading)
  if (!choice) {
    list.replaceChildren()
    panel.replaceChildren(emptyView(view,!!posts.length))
    return
  }
  view.id = choice.post.id
  const rows = matches.map(({ post, hits }) => {
    const side = button('',() => view.open(post.id),'row')
    side.setAttribute('aria-pressed',String(post.id === view.id))
    const revision = hits && post.history.findLast(h=>hits.revisions.has(h.revision))
    const floor = hits?.floors.values().next().value
    const state = revision?.status ?? stateOf(post)
    const badge = floor && !revision ? el('span','discussion-hit','讨论 · ' + floor + ' 楼') : pill(state)
    const time = el('time','',stamp(post.updatedAt,true))
    time.title = stamp(post.updatedAt)
    const line = el('span','meta',badge,el('span','tag',post.topic),time)
    side.append(line,el('strong','',post.title))
    const summary = revision ? 'v' + revision.revision + ' · ' + revision.text :
      floor ? (floor === 1 ? post.text : post.replies[floor-2].text) :
      state === 'confirmed' ? post.conclusion.text : post.text
    const footer = el('span','meta',el('span','excerpt',summary))
    if (post.replies.length) footer.append(el('span','replies',icon('chat'),String(post.replies.length)))
    side.append(footer)
    return side
  })
  list.replaceChildren(...rows)
  panel.replaceChildren(...detail(view,choice.post,choice.hits))
}

function mount(root) {
  const section = el('div','forum')
  const query = el('input')
  query.type = 'search'
  query.placeholder = '搜主题、楼层、来源'
  query.setAttribute('aria-label','搜索论坛')
  const searchBar = el('label','search',icon('search'),query)
  const count = el('p','hint')
  const list = el('div','list')
  const panel = el('section','panel')
  const filters = el('div','filters')
  const dialog = el('dialog','dialog')
  const view = { root, section, query, count, panel, list, filters, dialog, filter:'all' }
  view.open = (id, op) => {
    view.id = id
    view.reading = true
    paint(view)
    panel.scrollTop = 0
    if (['reply','counterexample','invite'].includes(op))
      panel.lastElementChild?.scrollIntoView({block:'nearest'})
    else if (query.value.trim()) panel.querySelector('.kf-hit')?.scrollIntoView({block:'nearest'})
    else root.scrollTop = 0
  }

  const write = button('发帖', () => compose(view,'post',null,{title:query.value.trim().slice(0,120)}),'primary','plus')
  const back = button('帖子列表',() => {
    view.reading = false
    section.classList.remove('kf-reading')
    list.querySelector('[aria-pressed="true"]')?.scrollIntoView({block:'nearest'})
  },'back','back')
  const header = el('div','heading',back,el('div','headline',el('h1','','知识论坛'),count),write)
  const rule = el('p','rule',icon('spark'),'已确认的有效结论可供所有角色查证。')
  query.oninput = () => { view.reading = false; paint(view) }
  for (const [value,label] of [['all','全部'],['confirmed','已确认'],['pending','待确认'],['expired','已过期'],['superseded','已替代']]) {
    const option = button(label,() => {
      view.reading = false
      view.filter = value
      paint(view)
    },'tab')
    option.value = value
    filters.append(option)
  }
  const rail = el('div','rail',searchBar,filters,list)
  const grid = el('div','grid',rail,panel)
  section.append(header,rule,grid,dialog)
  root.replaceChildren(section)
  return view
}

export function renderForum(root, options) {
  let view = views.get(root)
  const returning = view && !root.contains(view.section)
  if (!view) {
    view = mount(root)
    views.set(root,view)
  } else if (returning) root.replaceChildren(view.section)
  const { data, draft, postId } = options
  view.options = options
  const posts = data.forum
  const previous = view.posts
  view.posts = posts
  if (postId) {
    view.query.value = ''
    view.filter = 'all'
    view.open(postId)
  } else if (returning || !previous || previous.length !== posts.length ||
    posts.some((p,i) => p.id !== previous[i].id || p.updatedAt !== previous[i].updatedAt ||
      p.revision !== previous[i].revision || stateOf(p) !== stateOf(previous[i]) ||
      p.replies.length !== previous[i].replies.length)) {
    paint(view)
  }
  if (draft) compose(view,'post',null,draft)
}
