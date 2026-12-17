const views = new WeakMap()
const labels = { forum:'论坛', library:'资料', memory:'个人约定', town:'活动手记', jobs:'任务', chat:'聊天', web:'公开来源' }

function el(tag, cls, ...children) {
  const node = document.createElement(tag)
  node.className = cls
  node.append(...children)
  return node
}

function button(label, fn, cls = '') {
  const node = el('button', cls, label)
  node.type = 'button'
  node.onclick = fn
  return node
}

function excerpt(text, query) {
  const part = el('p', 'find-snippet')
  const i = text.toLowerCase().indexOf(query.toLowerCase())
  if (i < 0) part.textContent = text
  else part.append(text.slice(0, i), el('mark', '', text.slice(i, i + query.length)), text.slice(i + query.length))
  return part
}

function result(view, hit, query) {
  const { kind, id, title, text, detail, at, publishedAt } = hit
  const url = kind === 'web' && URL.parse(hit.url)
  const source = url ? url.hostname : labels[kind]
  const date = at ? new Date(at).toLocaleString('zh-CN', { month:'numeric', day:'numeric', hour:'2-digit', minute:'2-digit' })
    : publishedAt?.slice(0, 10)
  const meta = el('div', 'find-meta', el('span', 'find-type', source))
  if (detail) meta.append(el('span', '', detail))
  if (date) meta.append(el('time', '', date))
  const item = el('article', 'find-hit', meta, el('h3', '', title))
  if (text) item.append(excerpt(text, query))
  const actions = el('div', 'find-actions')
  if (url && ['http:', 'https:'].includes(url.protocol) && !url.username && !url.password) {
    const link = el('a', '', '打开来源 ↗')
    Object.assign(link, { href: url.href, target: '_blank', rel: 'noopener noreferrer' })
    actions.append(link)
  } else if (kind === 'chat') {
    const full = view.options.data.messages.find(row => row.id === id)?.text
    if (full && full !== text) {
      const original = el('p', 'find-snippet', full)
      original.hidden = true
      item.append(original)
      const expand = button('展开原文', () => {
        original.hidden = !original.hidden
        item.querySelector('.find-snippet').hidden = !original.hidden
        expand.textContent = original.hidden ? '展开原文' : '收起原文'
      })
      actions.append(expand)
    }
  } else if (kind !== 'web') {
    actions.append(button('查看原文', () => view.options.navigate(kind, id)))
  }
  const body = [title, detail, text, url?.href].filter(Boolean).join('\n')
  actions.append(button('带回聊天', () => view.options.openChat(view.options.selected, body)),
    button('转到论坛', () => view.options.share({
      title: title.slice(0, 120), body: text || title, source: (url?.href || [source, title, detail].filter(Boolean).join(' · ')).slice(0, 500),
    })))
  item.append(actions)
  return item
}

function paint(view) {
  const { options, content, scope } = view
  const state = view[scope]
  const web = scope === 'web'
  content.replaceChildren()
  if (state.pending || state.error) {
    content.append(el('p', state.error ? 'find-error' : 'find-note', state.error || '正在查找…'))
    return
  }
  if (!state.items?.length) {
    const { data, selected } = options
    const examples = web ? ['什么是光合作用？', '北京明天天气', 'vLLM 最新版本'] : [
      data.documents[0]?.topic, data.facts[selected]?.[0]?.key, data.forum[0]?.topic, '小夏', '相册', '你好',
    ]
    const list = el('div', 'find-examples')
    for (const term of [...new Set(examples.filter(Boolean))].slice(0, 3)) {
      list.append(button(term, () => { view.input.value = term; submit(view) }))
    }
    if (state.items) content.append(el('h3', 'find-none', '没有找到“' + state.query + '”'),
      el('p', 'find-note', web ? '换一个公开关键词再试试。' : '试试更短的关键词，或切换到其他角色查找。'))
    content.append(el('h3', 'find-prompt', web ? '试试这些公开查询' : '试试这些关键词'), list)
    return
  }
  const counts = new Map()
  for (const hit of state.items) counts.set(hit.kind, (counts.get(hit.kind) || 0) + 1)
  if (state.total > state.items.length) content.append(el('p', 'find-note',
    '找到 ' + state.total + ' 条，显示前 ' + state.items.length + ' 条。可以再加几个字缩小范围。'))
  const filters = el('div', 'find-filters')
  const entries = [['', state.items.length], ...counts]
  for (const [key, count] of entries) {
    if (key && web) continue
    const filter = button((labels[key] || '全部') + ' ' + count, () => { state.filter = key; paint(view) })
    filter.setAttribute('aria-pressed', String(state.filter === key))
    filters.append(filter)
  }
  content.append(filters)
  for (const hit of state.items) {
    if (!state.filter || hit.kind === state.filter) content.append(result(view, hit, state.query))
  }
}

async function submit(view) {
  const { scope, input } = view
  const query = input.value.trim()
  if (!query) return input.focus()
  const state = view[scope] = { value: query, query, pending: true, filter: '' }
  paint(view)
  try {
    const response = await view.options.search({ scope, query })
    state.items = response.items
    state.total = response.total
  } catch (error) {
    state.error = error.message
  }
  state.pending = false
  if (view[view.scope] === state) paint(view)
}

function mount(options) {
  const section = el('section', 'house-search')
  const page = el('div', 'find-page')
  const content = el('div', 'find-results')
  content.setAttribute('aria-live', 'polite')
  const input = el('input', '')
  input.type = 'search'
  input.maxLength = 256
  input.autocomplete = 'off'
  input.setAttribute('aria-label', '搜索关键词')
  const view = { section, input, content, options, scope: 'local', local: {}, web: {} }
  const local = button('本地搜索', () => switchTo('local'))
  const web = button('联网搜索', () => switchTo('web'))
  const hint = el('p', 'find-note')
  const run = el('button', 'find-submit', '搜索')
  run.type = 'submit'
  const form = el('form', 'find-form', el('span', 'find-icon'), input, run)
  form.onsubmit = event => { event.preventDefault(); submit(view) }
  input.oninput = () => { view[view.scope].value = input.value }
  const toggle = view.toggle = el('input', '')
  toggle.type = 'checkbox'
  const error = el('p', 'find-error')
  error.setAttribute('role', 'alert')
  const settings = el('div', 'find-settings',
    el('label', '', toggle, '聊天中自动查询时效问题'),
    el('p', '', '开启后，部分天气、版本等问题会把当前问题发送给搜索服务，不附带聊天历史。'), error)
  toggle.onchange = async () => {
    const enabled = toggle.checked
    toggle.disabled = true
    error.textContent = ''
    try { await view.options.auto(enabled) } catch (e) {
      toggle.checked = !enabled
      error.textContent = e.message
    } finally { toggle.disabled = false }
  }
  function switchTo(scope) {
    const online = scope === 'web'
    view.scope = scope
    local.setAttribute('aria-pressed', String(!online))
    web.setAttribute('aria-pressed', String(online))
    input.placeholder = online ? '输入可以公开的关键词' : '查找帖子、笔记、约定或聊天内容'
    input.value = view[scope].value || ''
    run.textContent = '搜索'
    const { data, selected } = view.options
    const person = data.roles.find(r => r.id === selected)
    const provider = data.knowledge.provider
    hint.textContent = online
      ? (provider === 'SearXNG' ? '使用 SearXNG 查询公开网页。' : '可查中英文维基百科、GitHub 最新发布和城市天气。') +
        '只发送这里的关键词，请勿输入私人信息。'
      : '搜索论坛、资料、今日手记、最近 80 项任务，以及与' + person.name + '的约定和最近 50 条消息。'
    settings.hidden = !online
    paint(view)
  }
  page.append(el('div', 'find-tabs', local, web), form, hint, settings, content)
  section.append(page)
  switchTo('local')
  view.switchTo = switchTo
  return view
}

export function renderSearch(root, options) {
  let view = views.get(root)
  if (!view || view.options.data.owner !== options.data.owner || view.options.selected !== options.selected) {
    view = mount(options)
    views.set(root, view)
  }
  view.options = options
  if (!root.contains(view.section)) root.replaceChildren(view.section)
  if (!view.toggle.disabled) view.toggle.checked = options.data.knowledge.search === 'auto'
  if (options.query && options.query !== view.seed) {
    view.switchTo('local')
    view.input.value = options.query
    submit(view)
  }
  view.seed = options.query
}
