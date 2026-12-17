import { icon } from './ui.mjs'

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
      const original = excerpt(full, query)
      original.hidden = true
      item.append(original)
      const expand = button('展开原文', () => {
        original.hidden = !original.hidden
        item.querySelector('.find-snippet').hidden = !original.hidden
        expand.textContent = original.hidden ? '展开原文' : '收起原文'
        expand.setAttribute('aria-expanded', String(!original.hidden))
      })
      expand.setAttribute('aria-expanded', 'false')
      actions.append(expand)
    }
  } else if (kind === 'memory' || kind === 'town') {
    actions.append(button(kind === 'memory' ? '查看角色记忆' : '前往小镇', () => view.options.navigate(kind)))
  } else if (kind !== 'web') {
    actions.append(button('查看原文', () => view.options.navigate(kind, id)))
  }
  const citation = url?.href || [source, title, detail, date].filter(Boolean).join(' · ')
  const body = [url ? title : citation, text, url?.href].filter(Boolean).join('\n')
  actions.append(button('带回聊天', () => view.options.openChat(view.options.selected, body)),
    button('转为论坛草稿', () => view.options.share({ title, body: text || title, source: citation })))
  item.append(actions)
  return item
}

function suggestions(view, state) {
  const { content, options } = view
  const { data, selected } = options
  const web = view.scope === 'web'
  const examples = web ? ['什么是光合作用？', '北京明天天气', 'vLLM 最新版本'] : [
    data.documents[0]?.topic, data.facts[selected][0]?.key, data.forum[0]?.topic,
    data.messages.some(m => m.role === selected && m.from !== 'notice') && view.name,
    data.jobs[0]?.title, data.roles.find(r => r.id === data.town.journal[0]?.resident)?.name,
  ]
  const terms = [...new Set(examples.filter(Boolean))].slice(0, 3)
  if (state.items) {
    content.append(el('h3', 'find-none', '没有找到“' + state.query + '”'))
    if (terms.length) content.append(el('p', 'find-note', web ? '换一个公开关键词再试试。'
      : '试试更短的关键词。要查其他角色的聊天或约定，先切换到那个角色。'))
  }
  if (!terms.length) {
    if (!state.items) content.append(el('h3', 'find-prompt', '还没有可搜索的内容'))
    content.append(el('p', 'find-note', '保存一份笔记、写下约定或发一篇帖子，以后就能在这里找到。'))
    const links = el('div', 'find-start')
    for (const [route, label, symbol] of [['library','去资料库','library'], ['memory','去角色记忆','bookmark'], ['forum','去知识论坛','forum']]) {
      const link = button(label, () => view.options.navigate(route))
      link.prepend(icon(symbol))
      links.append(link)
    }
    content.append(links)
    return
  }
  const list = el('div', 'find-examples')
  for (const term of terms) {
    list.append(button(term, () => { view.input.value = term; submit(view) }))
  }
  content.append(el('h3', 'find-prompt', web ? '点击示例，联网查询' : '试试小屋里的关键词'), list)
}

function paint(view) {
  const { content, scope } = view
  const state = view[scope]
  const web = scope === 'web'
  view.run.disabled = !!state.pending
  content.setAttribute('aria-busy', String(!!state.pending))
  content.replaceChildren()
  if (state.pending || state.error) {
    content.append(el('p', state.error ? 'find-error' : 'find-note', state.error || '正在查找…'))
    if (state.error) content.append(button('重试', () => submit(view), 'find-retry'))
    return
  }
  if (!state.items?.length) return suggestions(view, state)
  const counts = new Map()
  for (const hit of state.items) counts.set(hit.kind, (counts.get(hit.kind) || 0) + 1)
  if (state.total > state.items.length) content.append(el('p', 'find-note',
    '找到 ' + state.total + ' 条，显示前 ' + state.items.length + ' 条。可以再加几个字缩小范围。'))
  if (counts.size > 1) {
    const filters = el('div', 'find-filters')
    for (const [key, count] of [['', state.items.length], ...counts]) {
      const filter = button((labels[key] || '全部') + ' ' + count, () => { state.filter = key; paint(view) })
      filter.setAttribute('aria-pressed', String(state.filter === key))
      filters.append(filter)
    }
    content.append(filters)
  }
  const count = state.filter ? counts.get(state.filter) : state.items.length
  content.append(el('p', 'find-note', (web ? count + ' 个公开来源' : count + ' 条本地结果') +
    ' · 只填入草稿，不会自动发送或发布。'))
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
  const run = view.run = el('button', 'find-submit', '搜索')
  run.type = 'submit'
  const form = el('form', 'find-form', icon('search'), input, run)
  form.onsubmit = event => { event.preventDefault(); submit(view) }
  input.oninput = () => {
    const state = view[view.scope]
    state.value = input.value
    if (state.query && input.value.trim() !== state.query) {
      view[view.scope] = { value: input.value }
      paint(view)
    }
  }
  const toggle = view.toggle = el('input', '')
  toggle.type = 'checkbox'
  const error = el('p', 'find-error')
  error.setAttribute('role', 'alert')
  const settings = el('div', 'find-settings',
    el('label', '', toggle, '聊天时自动联网查证'),
    el('p', '', '开启后，部分天气、版本等问题会发给搜索服务。只发送当前问题，不附带聊天记录。'), error)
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
    input.placeholder = online ? '输入公开关键词' : '搜索小屋里的内容'
    input.value = view[scope].value || ''
    run.textContent = online ? '联网查询' : '搜索'
    settings.hidden = !online
    updateHint()
    paint(view)
  }
  function updateHint() {
    const { data, selected } = view.options
    view.name = data.roles.find(r => r.id === selected).name
    hint.textContent = view.scope === 'web'
      ? (data.knowledge.provider === 'SearXNG' ? '通过 SearXNG 查公开网页。' : '可查中英文维基百科、GitHub 最新发布和城市天气。') +
        '只提交这里的公开关键词，不附带本地搜索词和聊天记录。'
      : '仅查小屋内容，不调用外部搜索服务。可查资料、论坛、今日手记、最近 80 项任务，以及你与 ' +
        view.name + ' 的约定和最近 50 条消息。'
  }
  page.append(el('div', 'find-tabs', local, web), form, hint, content, settings)
  section.append(page)
  switchTo('local')
  view.switchTo = switchTo
  view.updateHint = updateHint
  return view
}

export function renderSearch(root, options) {
  let view = views.get(root)
  if (!view || view.options.data.owner !== options.data.owner || view.options.selected !== options.selected) {
    view = mount(options)
    views.set(root, view)
  } else {
    view.options = options
    view.updateHint()
    if (view.scope === 'local' && !view.local.pending && !view.local.error && !view.local.items?.length) paint(view)
  }
  if (!root.contains(view.section)) root.replaceChildren(view.section)
  if (!view.toggle.disabled) view.toggle.checked = options.data.knowledge.search === 'auto'
  if (options.query && options.query !== view.seed) {
    view.switchTo('local')
    view.input.value = options.query
    submit(view)
  }
  view.seed = options.query
}
