import { button, el } from './forms.mjs'
import { action, avatar, icon, stamp } from './ui.mjs'

const places = {
  home: { name: '家', x: 46, y: 51, action: 'home', label: '回家', path: 'M3 11 12 3l9 8m-16-2v12h14V9m-9 12v-7h4v7' },
  cafe: { name: '咖啡馆', x: 27, y: 34, action: 'visit', label: '约朋友见面', path: 'M3 8h14v6a6 6 0 0 1-6 6H9a6 6 0 0 1-6-6Zm14 1h2a3 3 0 0 1 0 6h-2M7 3v2m5-2v2' },
  station: { name: '车站', x: 70, y: 31, action: 'travel', label: '出发旅行', path: 'M5 6q0-3 3-3h8q3 0 3 3v9q0 3-3 3H8q-3 0-3-3ZM5 11h14M12 3v8M8 14v.5m8-.5v.5M8 18l-3 3m11-3 3 3' },
  garden: { name: '花园', x: 25, y: 64, action: 'plant', label: '播种', path: 'M12 21v-7Q3 14 3 6q9 0 9 8Zm0 2q0-11 9-13 0 10-9 10M7 21h10' },
  fish: { name: '钓鱼台', x: 78, y: 68, action: 'fish', label: '开始钓鱼', path: 'M3 12Q10 2 18 12 10 22 3 12Zm15 0 4-5v10zM8 11v.5m3-5 3-3 1 5' },
}
const destinations = Object.keys(places)
const markers = { home: [46, 17], cafe: [11, 28], station: [86, 23], garden: [10, 64], fish: [91, 60] }
const sessions = new WeakMap()

function wishPlace(wish) {
  return destinations.find(key => places[key].action === wish.action)
}

function symbol(place) {
  const mark = icon('house')
  mark.firstElementChild.setAttribute('d', places[place].path)
  return mark
}

function caption(resident) {
  return resident.activity?.label || (resident.place === 'home' ? '在家' : '在' + places[resident.place].name)
}

function positioned(node, x, y) {
  node.style.setProperty('--town-x', x + '%')
  node.style.setProperty('--town-y', y + '%')
  return node
}

function scene({ data, selected, onPerson, onPlace }) {
  const map = el('div', undefined, 'town-map')
  const image = el('img', undefined, 'town-land')
  image.src = '/art/town.webp'
  image.alt = '小镇地图，家在中央，西边是咖啡馆和花园，东边是车站和钓鱼台'
  map.append(image)
  const active = data.town.residents.find(r => r.id === selected)
  const people = new Map(data.residents.map(person => [person.id, person]))
  for (const place of destinations) {
    const { name, x, y } = places[place]
    const group = data.town.residents.filter(r => r.place === place)
    if (onPlace) {
      const point = button('', () => onPlace(place), 'town-point')
      point.dataset.place = place
      point.append(symbol(place), el('span', name))
      point.setAttribute('aria-label', '查看' + name)
      if (place === 'garden' && active.plant) point.append(el('b', active.plant.ready ? '可收获' : '生长中'))
      const [px, py] = group.length ? markers[place] : [x, y]
      map.append(positioned(point, px, py))
    }
    if (!group.length) continue
    const first = group.findIndex(r => r.id === selected)
    const visible = first > 0 && group.length >= 3
      ? [...group.slice(first), ...group.slice(0, first)] : group
    const slots = visible.slice(0, 3)
    // Keep the selected figure in the middle of a three-person group.
    if (first !== -1 && slots.length === 3) {
      [slots[0], slots[1]] = [slots[1], slots[0]]
    }
    for (const [index, resident] of slots.entries()) {
      const person = people.get(resident.id)
      const actor = button('', () => onPerson(person.id), 'town-actor')
      actor.dataset.resident = person.id
      actor.dataset.place = place
      const figure = avatar(person)
      if (['claude','gpt','deepseek'].includes(person.builtin)) {
        figure.src = '/art/' + person.builtin + '-body.svg'
        figure.className = 'town-body'
      }
      actor.append(figure, el('span', person.name))
      actor.title = person.name + ' · ' + caption(resident)
      actor.setAttribute('aria-label', actor.title)
      actor.setAttribute('aria-pressed', String(person.id === selected))
      const offset = (index - (slots.length - 1) / 2) * (place === 'cafe' ? 6.5 : 8)
      // Keep even a three-person fishing group on the wooden part of the pier.
      const left = place === 'fish' && slots.length === 3 ? 74 : x
      map.append(positioned(actor, left + offset, y - Math.abs(offset) * .2))
    }
    if (visible.length > 3) {
      const more = button('+' + (visible.length - 3), () => onPerson(visible[3].id), 'town-more')
      more.title = visible.slice(3).map(r => r.name).join('、')
      map.append(positioned(more, x + 14, y + 2))
    }
    if (place === 'fish' && group.some(r => r.activity?.action === 'fish'))
      map.append(positioned(el('span', undefined, 'town-ripple'), 83, 77))
  }
  return map
}

export function renderVista(root, { data, selected, openTown, openChat }) {
  const active = data.town.residents.find(r => r.id === selected) || data.town.residents[0]
  const view = el('section', undefined, 'town-vista')
  view.setAttribute('aria-label', '小镇一览')
  const map = scene({ data, selected: active.id, onPerson: openTown })
  const expand = button('', () => openTown(active.id), 'town-expand')
  expand.setAttribute('aria-label', '进入小镇')
  map.prepend(expand)
  const link = action('upRight', '进入小镇', () => openTown(active.id), 'town-link')
  const chat = action('chat', active.name + ' · ' + caption(active), () => openChat(active.id), 'town-vista-chat')
  view.append(map, link, chat)
  root.replaceChildren(view)
}

function roster({ data, selected, select }) {
  const list = el('div', undefined, 'town-roster')
  list.setAttribute('role', 'group')
  list.setAttribute('aria-label', '切换小镇角色')
  for (const person of data.residents) {
    const entry = button('', () => select(person.id), 'town-person')
    entry.append(avatar(person), el('span', person.name))
    entry.setAttribute('aria-pressed', String(person.id === selected))
    entry.title = person.name
    list.append(entry)
  }
  return list
}

function countdown(end) {
  const clock = el('time')
  function tick() {
    const left = Math.max(0, Math.ceil((end - Date.now()) / 1000))
    clock.textContent = left ? Math.floor(left / 60) + ':' + String(left % 60).padStart(2, '0') : '等待更新'
    if (left) setTimeout(() => { if (clock.isConnected) tick() }, 1000)
  }
  tick()
  return clock
}

function collection(resident) {
  const box = el('div', undefined, 'town-collection')
  for (const [key, title] of [['fish', '鱼获'], ['crops', '收成'], ['souvenirs', '旅行纪念品'], ['friends', '见过的朋友']]) {
    const group = el('section')
    group.append(el('h3', title))
    for (const item of resident[key]) {
      const row = el('div')
      row.append(el('span', item.name), el('strong', key === 'friends' ? item.count + ' 次' : '× ' + item.count))
      group.append(row)
    }
    if (!resident[key].length) group.append(el('small', '暂无记录'))
    box.append(group)
  }
  return box
}

function journal({ data, resident, openChat, share }) {
  const feed = el('section', undefined, 'town-journal')
  feed.append(el('h3', '小镇手记'))
  const entries = data.town.journal.filter(item => item.participants.includes(resident.id))
  if (!entries.length) feed.append(el('p', '和' + resident.name + '去小镇走走，回来就有第一条手记。'))
  for (const entry of entries) {
    const row = el('article')
    const text = el('div')
    const origin = { user: '小镇', chat: '聊天', auto: '自动记录' }[entry.trigger]
    text.append(el('small', stamp(entry.at) + ' · ' + origin), el('p', entry.text))
    const talk = action('chat', '聊一聊', () => openChat(resident.id, '今天的小镇手记'))
    const post = action('upRight', '论坛草稿', () => share({
      title: resident.name + '的小镇手记',
      body: entry.text,
      source: '小镇手记 · ' + resident.name + ' · ' + new Date(entry.at).toLocaleDateString('zh-CN'),
    }))
    post.title = '在知识论坛打开草稿'
    row.append(text, talk, post)
    feed.append(row)
  }
  return feed
}

function itinerary({ data, resident, ui, choose, perform }) {
  const box = el('div', undefined, 'town-itinerary')
  const { activity, plant, wish } = resident
  const wishRow = button('', () => choose(wishPlace(wish)), 'town-wish')
  wishRow.append(icon(wish.done ? 'check' : 'star'), el('span', '今日心愿 · ' + wish.label),
    wish.done ? el('small', '已实现') : icon('chevron'))
  box.append(wishRow)

  for (const [place, label, due] of [
    [resident.place, activity?.label, activity?.dueAt],
    ['garden', plant && plant.name + (plant.ready ? '可收获' : '生长中'), plant?.readyAt],
  ]) {
    if (!label) continue
    const row = button('', () => choose(place), 'town-progress')
    row.append(symbol(place), el('span', label))
    if (place === 'garden' && plant.ready) row.append(el('strong', activity ? '已成熟' : '去收获'))
    else row.append(countdown(due))
    box.append(row)
  }
  const picker = el('div', undefined, 'town-options')
  for (const key of ['fish', 'garden', 'station', 'cafe', 'home']) {
    const option = button('', () => choose(key))
    option.setAttribute('aria-pressed', String(ui.place === key))
    option.append(symbol(key), el('span', places[key].name))
    picker.append(option)
  }
  box.append(picker)
  const point = places[ui.place]
  let { action: verb, label } = point
  let note = {
    fish: '10 秒后可提前收竿，等满 1 分钟会自动收获两条鱼。',
    garden: '播种后约 2 分钟成熟，记得回来收获。等待时可以去其他地方。',
    station: '旅行需要 3 分钟，回来时会带上一件纪念品。',
    cafe: '约一位有空的朋友喝咖啡，1 分钟后会记下这次相聚。',
    home: '回家休息，已种下的植物会继续生长。',
  }[ui.place]
  let disabled = false
  if (ui.place === 'home') {
    if (activity) {
      label = '结束活动并回家'
      note = activity.action === 'visit' ? '提前回家会结束两人的会面，不计入相聚次数。' : '提前回家会中止活动，这次不会有收获。'
    } else if (resident.place === 'home') {
      label = '在家休息'
      disabled = true
    }
  } else if (ui.place === 'fish' && activity?.action === 'fish') {
    verb = 'reel'
    label = '提前收竿'
    note = '未满 10 秒会空竿。10 秒后可收一条鱼，满 1 分钟自动收两条。'
  } else if (activity) {
    disabled = true
    note = '等这次活动结束就能再出发，也可以先回家。'
  } else if (ui.place === 'garden' && plant) {
    label = '收获' + plant.name
    verb = 'harvest'
    disabled = !plant.ready
    note = plant.ready ? plant.name + '已经成熟，可以收进收藏了。' : plant.name + '还在生长，成熟后再来收获。'
  } else if (ui.place === 'cafe') {
    const select = el('select')
    select.setAttribute('aria-label', '邀请哪位朋友')
    for (const friend of data.town.residents) {
      if (friend.id === resident.id) continue
      const option = new Option(friend.name + (friend.activity ? ' · 忙碌中' : ''), friend.id)
      option.disabled = !!friend.activity
      select.add(option)
      if (!option.disabled && ui.partner === friend.id) option.selected = true
    }
    ui.partner = select.value
    disabled = !ui.partner
    if (disabled) note = '暂时没有空闲的朋友，稍后再来看看。'
    select.onchange = () => { ui.partner = select.value }
    box.append(select)
  }
  const go = button(label, () => perform(verb), 'town-go')
  go.disabled = disabled || ui.busy
  if (ui.busy) go.textContent = '正在更新…'
  box.append(el('p', note), go)
  return box
}

function preferredPlace(resident) {
  if (resident.activity) return resident.place
  if (resident.plant?.ready) return 'garden'
  return wishPlace(resident.wish)
}

export function renderTown(root, context) {
  const { data, selected } = context
  let ui = sessions.get(root)
  if (!ui || ui.owner !== data.owner || ui.selection !== selected || !root.querySelector('.town-page')) {
    ui = { owner: data.owner, selection: selected, id: selected, tab: '行动', busy: false }
    sessions.set(root, ui)
  }
  const version = ui.context?.data.town.version
  ui.context = context
  // A chat or task refresh must not close the partner picker or reset journal scrolling.
  if (version && version === data.town.version) return
  ui.message = ''
  paintTown(root, ui)
}

function paintTown(root, ui) {
  const context = ui.context
  const { data } = context
  const town = data.town
  const resident = town.residents.find(r => r.id === ui.id) || town.residents[0]
  const person = data.residents.find(r => r.id === resident.id)
  ui.place ||= preferredPlace(resident)
  const redraw = () => paintTown(root, ui)
  const select = id => {
    ui.id = id
    ui.tab = '行动'
    ui.place = null
    ui.message = ''
    redraw()
  }
  const choose = place => {
    ui.tab = '行动'
    ui.place = place
    ui.message = ''
    redraw()
    const target = root.querySelector('.town-itinerary')
    if (target.getBoundingClientRect().bottom > window.innerHeight) target.scrollIntoView({ block: 'nearest' })
  }
  async function perform(verb) {
    ui.busy = true
    ui.message = ''
    redraw()
    try {
      const result = await ui.context.act({
        resident: resident.id, action: verb, requestId: crypto.randomUUID(),
        ...(verb === 'visit' && { partner: ui.partner }),
      })
      ui.message = result.message
      ui.failed = false
    } catch (error) {
      ui.message = error.message
      ui.failed = true
    } finally {
      ui.busy = false
      if (ui.id !== resident.id) ui.message = ''
      if (sessions.get(root) === ui && root.querySelector('.town-page')) redraw()
    }
  }

  const layout = el('section', undefined, 'town-page')
  const people = roster({ data, selected: resident.id, select })
  const map = scene({ data, selected: resident.id, onPerson: select, onPlace: choose })
  const point = map.querySelector('[data-place="' + ui.place + '"]')
  point.setAttribute('aria-pressed', 'true')
  const panel = el('section', undefined, 'town-panel')
  const profile = el('div', undefined, 'town-profile')
  const title = el('div')
  title.append(el('h2', person.name), el('small', caption(resident)))
  profile.append(avatar(person), title, action('chat', '聊天', () => context.openChat(person.id)))
  const tabs = el('div', undefined, 'town-tabs')
  for (const label of ['行动', '收藏']) {
    const tab = button(label, () => {
      ui.tab = label
      redraw()
    })
    tab.setAttribute('aria-pressed', String(ui.tab === label))
    tabs.append(tab)
  }
  panel.append(profile, tabs)
  if (ui.tab === '行动') panel.append(itinerary({ data, resident, ui, choose, perform }))
  else panel.append(collection(resident))
  if (ui.message) {
    const feedback = el('p', ui.message, 'town-feedback')
    feedback.setAttribute('role', ui.failed ? 'alert' : 'status')
    panel.append(feedback)
  }
  layout.append(people, map, panel, journal({ ...context, resident }))
  const scrollTop = root.scrollTop
  const previous = new Map([...root.querySelectorAll('.town-actor')].map(node => [node.dataset.resident, node]))
  root.replaceChildren(layout)
  root.scrollTop = scrollTop
  const current = people.querySelector('[aria-pressed=true]')
  people.scrollLeft = current.offsetLeft - (people.clientWidth - current.offsetWidth) / 2
  if (!matchMedia('(prefers-reduced-motion: reduce)').matches) {
    for (const actor of map.querySelectorAll('.town-actor')) {
      const prior = previous.get(actor.dataset.resident)
      if (!prior || prior.dataset.place === actor.dataset.place) continue
      actor.animate([
        { left: prior.style.getPropertyValue('--town-x'), top: prior.style.getPropertyValue('--town-y') },
        { left: actor.style.getPropertyValue('--town-x'), top: actor.style.getPropertyValue('--town-y') },
      ], { duration: 620, easing: 'ease-out' })
    }
  }
}
