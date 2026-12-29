import { button, el, field, form, options } from './forms.mjs'
import { action, avatar, icon, stamp, time } from './ui.mjs'

const places = {
  home: { name: '家', action: 'home', label: '回家', path: 'M3 11 12 3l9 8m-16-2v12h14V9m-9 12v-7h4v7' },
  cafe: { name: '咖啡馆', action: 'visit', label: '约朋友见面', path: 'M3 8h14v6a6 6 0 0 1-6 6H9a6 6 0 0 1-6-6Zm14 1h2a3 3 0 0 1 0 6h-2M7 3v2m5-2v2' },
  station: { name: '车站', action: 'travel', label: '出发旅行', path: 'M5 6q0-3 3-3h8q3 0 3 3v9q0 3-3 3H8q-3 0-3-3ZM5 11h14M12 3v8M8 14v.5m8-.5v.5M8 18l-3 3m11-3 3 3' },
  garden: { name: '花园', action: 'plant', label: '播种', path: 'M12 21v-7Q3 14 3 6q9 0 9 8Zm0 2q0-11 9-13 0 10-9 10M7 21h10' },
  fish: { name: '钓鱼台', action: 'fish', label: '开始钓鱼', path: 'M3 12Q10 2 18 12 10 22 3 12Zm15 0 4-5v10zM8 11v.5m3-5 3-3 1 5' },
}
const destinations = Object.keys(places)
// Coordinates are percentages of the town artwork. Pins stay on the buildings
// while residents stand on the pavement, terrace or pier below them.
const positions = {
  home: { pin: [46, 30], feet: [[46, 51], [53, 51], [39, 48]] },
  cafe: { pin: [28, 16], feet: [[27, 34], [33, 35], [22, 34]] },
  station: { pin: [70, 13], feet: [[70, 31], [76, 34], [64, 30]] },
  garden: { pin: [24, 46], feet: [[25, 64], [31, 64], [37, 61]] },
  fish: { pin: [73, 50], feet: [[72, 68], [78, 68], [66, 68]] },
}
const illustrated = new Set(['claude', 'gpt', 'deepseek'])
const sessions = new WeakMap()
let lighting = localStorage.getItem('bh-town-light') || 'auto'

function lightMap(map) {
  const hour = new Date().getHours()
  const night = lighting === 'auto' ? hour < 6 || hour >= 18 : lighting === 'night'
  const control = map.querySelector('.town-light')
  control.querySelector('select').value = lighting
  if (map.dataset.light === (night ? 'night' : 'day')) return
  map.dataset.light = night ? 'night' : 'day'
  map.querySelector('.town-land').src = night ? '/art/town-night.webp' : '/art/town.webp'
  control.firstElementChild.replaceWith(icon(night ? 'moon' : 'sun'))
}

// The server may have nothing to report at sunrise or sunset.
setInterval(() => {
  if (lighting === 'auto') document.querySelectorAll('.town-map').forEach(lightMap)
}, 60_000)

function wishPlace(wish) {
  return destinations.find(key => places[key].action === wish.action)
}

function symbol(place) {
  const mark = icon('house')
  mark.firstElementChild.setAttribute('d', places[place].path)
  return mark
}

export function caption(resident) {
  return resident.activity?.label || (resident.place === 'home' ? '在家' : '在' + places[resident.place].name)
}

// Offsets from the centre of the landscape. Its visible area changes with the viewport.
function positioned(node, x, y) {
  node.style.setProperty('--town-x', (x - 50) / 100)
  node.style.setProperty('--town-y', (y - 50) / 100)
  return node
}

function scene({ data, selected, onPerson, onPlace, destination }) {
  const map = el('div', undefined, 'town-map')
  const image = el('img', undefined, 'town-land')
  image.alt = '小镇地图，家在中央，西边是咖啡馆和花园，东边是车站和钓鱼台'
  const light = el('label', undefined, 'town-light')
  const mode = el('select')
  mode.setAttribute('aria-label', '小镇光景')
  options(mode, [['auto', '随时间'], ['day', '白天'], ['night', '夜景']])
  mode.onchange = () => {
    lighting = mode.value
    localStorage.setItem('bh-town-light', lighting)
    document.querySelectorAll('.town-map').forEach(lightMap)
  }
  light.append(icon('sun'), mode, icon('down'))
  map.append(image, light)
  lightMap(map)
  const active = data.town.residents.find(r => r.id === selected)
  const people = new Map(data.residents.map(person => [person.id, person]))
  for (const place of destinations) {
    const { name } = places[place]
    const { pin, feet } = positions[place]
    const group = data.town.residents.filter(r => r.place === place)
    if (onPlace) {
      const point = button('', () => onPlace(place), 'town-point')
      point.dataset.place = place
      const here = place === active.place
      const going = place === destination && !here
      if (here) point.setAttribute('aria-current', 'location')
      point.setAttribute('aria-pressed', String(place === destination))
      point.append(symbol(place), el('span', (here ? '在' : going ? '去' : '') + name))
      point.setAttribute('aria-label', '查看' + name)
      if (here || going) point.setAttribute('aria-description', here ? active.name + '在' + name : '已选目的地')
      if (place === 'garden' && active.plant) point.append(el('b', active.plant.ready ? '可收获' : '生长中'))
      map.append(positioned(point, ...pin))
    }
    if (!group.length) continue
    const first = group.findIndex(r => r.id === selected)
    const visible = first > 0 && group.length > 3
      ? [...group.slice(first), ...group.slice(0, first)] : group
    const slots = visible.slice(0, 3)
    for (const [index, resident] of slots.entries()) {
      const person = people.get(resident.id)
      const actor = button('', () => onPerson(person.id), 'town-actor')
      actor.dataset.resident = person.id
      actor.dataset.place = place
      const figure = avatar(person)
      if (illustrated.has(person.builtin)) {
        const portrait = person.framing === 'personal' || person.framing === 'bust'
        figure.src = portrait ? person.portrait : '/art/' + person.builtin + '-walk.webp'
        figure.className = portrait ? 'town-body town-picture' : 'town-body'
      }
      actor.append(figure, el('span', person.name))
      actor.title = person.name + ' · ' + caption(resident)
      actor.setAttribute('aria-label', actor.title)
      actor.setAttribute('aria-pressed', String(person.id === selected))
      map.append(positioned(actor, ...feet[index]))
    }
    if (visible.length > 3) {
      const more = button('+' + (visible.length - 3), () => onPerson(visible[3].id), 'town-more')
      more.title = visible.slice(3).map(r => r.name).join('、')
      const [x, y] = feet[0]
      map.append(positioned(more, x, y + 7))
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
  const status = !active.activity && active.plant?.ready ? active.plant.name + '可收获' : caption(active)
  const chat = action('chat', active.name + ' · ' + status, () => openChat(active.id), 'town-vista-chat')
  view.append(map, link, chat)
  root.replaceChildren(view)
}

function roster({ data, selected, select }) {
  const list = el('div', undefined, 'town-roster')
  list.setAttribute('role', 'group')
  list.setAttribute('aria-label', '切换小镇角色')
  const residents = new Map(data.town.residents.map(r => [r.id, r]))
  for (const person of data.residents) {
    const entry = button('', () => select(person.id), 'town-person')
    const resident = residents.get(person.id)
    const label = el('span', person.name)
    label.append(el('small', caption(resident)))
    entry.append(avatar(person), label)
    entry.setAttribute('aria-label', person.name)
    entry.setAttribute('aria-pressed', String(person.id === selected))
    entry.title = person.name + ' · ' + caption(resident)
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

function kitchen({ resident, choose, perform, busy }) {
  const box = el('div', undefined, 'town-kitchen')
  const { meal, fish, crops, activity } = resident
  if (meal) {
    const last = el('section', undefined, 'town-meal')
    last.append(el('strong', '上一餐 · ' + meal.name),
      el('p', stamp(meal.at) + ' · ' + (meal.full ? '饱腹到 ' + time(meal.until) : '又可以吃点东西了')))
    box.append(last)
  }
  if (!fish.length && !crops.length) {
    box.append(el('p', '厨房里还没有食材。去钓几条鱼，或从花园带点新鲜蔬果回来。'))
    const links = el('div', undefined, 'town-links')
    links.append(button('去钓鱼', () => choose('fish')), button('去花园', () => choose('garden')))
    box.append(links)
    return box
  }
  box.append(el('p', activity ? '等这次活动结束，就能回家做饭或去咖啡馆出售食材。'
    : '每次用一份食材。回家做饭能饱腹 4 小时，去咖啡馆出售能攒小镇币。'))
  for (const [items, price] of [[fish, 6], [crops, 4]]) {
    for (const { name, count } of items) {
      const row = el('div', undefined, 'town-food')
      const cook = button('烹饪', () => perform('cook', { item: name }))
      const sell = button('出售 +' + price, () => perform('sell', { item: name }))
      cook.setAttribute('aria-label', '烹饪' + name)
      sell.setAttribute('aria-label', '出售' + name + '，获得 ' + price + ' 小镇币')
      cook.disabled = sell.disabled = busy || !!activity
      row.append(el('strong', name + ' × ' + count), cook, sell)
      box.append(row)
    }
  }
  return box
}

function savings({ resident, perform, busy, show }) {
  const { coins, goal, lastRedeemed } = resident
  const box = el('div', undefined, 'town-savings')
  if (goal) {
    const progress = el('progress')
    progress.max = goal.target
    progress.value = coins
    progress.setAttribute('aria-label', '心愿储蓄')
    box.append(el('strong', goal.name), progress,
      el('p', coins + ' / ' + goal.target + ' 小镇币 · ' + (goal.done ? '可以兑换了' : '还差 ' + (goal.target - coins) + ' 枚')))
    const redeem = button('花 ' + goal.target + ' 小镇币兑换', () => perform('redeem'), 'town-go')
    redeem.disabled = busy
    const clear = button('放弃心愿', () => {
      form('放弃心愿', '放弃心愿', () => perform('clear-goal', {}, true))
        .append(el('p', '不再为「' + goal.name + '」攒钱，已有小镇币会保留。'))
    })
    clear.disabled = busy
    box.append(goal.done ? redeem : button('去厨房出售食材', () => show('厨房'), 'town-go'), clear)
  } else {
    const add = button('许个心愿', () => {
      form('给' + resident.name + '许个心愿', '记下心愿', () =>
        perform('goal', { name: name.value.trim(), target: target.valueAsNumber }, true))
      const name = field('想攒钱换什么？')
      name.placeholder = '比如一支新画笔'
      name.required = true
      name.maxLength = 24
      const target = field('需要多少小镇币？', 'number', '10')
      target.required = true
      target.min = 1
      target.max = 9999
      name.focus()
    }, 'town-go')
    add.disabled = busy
    box.append(el('p', '在厨房出售鱼和蔬果，攒够小镇币后就能兑换心愿，写进手记。'), add)
  }
  if (lastRedeemed) box.append(el('small', stamp(lastRedeemed.at) + ' · 换到了' + lastRedeemed.name))
  return box
}

function collection({ resident, share }) {
  const box = el('div', undefined, 'town-collection')
  if (resident.cards.length) {
    const album = el('section', undefined, 'town-cards')
    album.append(el('h3', '旅行明信片'))
    for (const card of resident.cards) {
      const note = el('details')
      note.open = card === resident.cards[0]
      const title = '来自' + card.destination + '的明信片'
      const post = action('upRight', '论坛草稿', () => share({
        title, body: card.text, source: resident.name + ' · ' + title + ' · ' + new Date(card.at).toLocaleDateString('zh-CN'),
      }))
      note.append(el('summary', title), el('p', card.text), el('small', stamp(card.at) + ' · ' + card.gift), post)
      album.append(note)
    }
    box.append(album)
  }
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
  const heading = el('h3', '小镇手记')
  heading.prepend(icon('library'))
  heading.append(el('small', data.town.date.slice(5).replace('-', ' / ')))
  feed.append(heading)
  const entries = data.town.journal.filter(item => item.participants.includes(resident.id))
  if (!entries.length) feed.append(el('p', '和' + resident.name + '去小镇走走，回来就有第一条手记。'))
  for (const entry of entries) {
    const row = el('article')
    const text = el('div')
    const line = el('div', undefined, 'town-share')
    const origin = { user: '小镇', chat: '聊天', auto: '自动记录' }[entry.trigger]
    text.append(el('small', stamp(entry.at) + ' · ' + origin), el('p', entry.text))
    const talk = action('chat', '聊一聊', () => openChat(resident.id, '今天的小镇手记'))
    const post = action('upRight', '论坛草稿', () => share({
      title: resident.name + '的小镇手记',
      body: entry.text,
      source: '小镇手记 · ' + resident.name + ' · ' + new Date(entry.at).toLocaleDateString('zh-CN'),
    }))
    post.title = '在知识论坛打开草稿'
    line.append(talk, post)
    row.append(text, line)
    feed.append(row)
  }
  return feed
}

function itinerary({ data, resident, ui, choose, perform }) {
  const box = el('div', undefined, 'town-itinerary')
  const { activity, plant, wish } = resident
  const wishRow = button('', () => choose(wishPlace(wish)), 'town-wish')
  const wishText = el('span', wish.label)
  wishText.prepend(el('strong', '今日心愿'))
  wishRow.append(icon(wish.done ? 'check' : 'star'), wishText,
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
    else {
      const remaining = countdown(due)
      const duration = due - (place === 'garden' ? plant.startAt : activity.startAt)
      const bar = el('i')
      bar.style.setProperty('--duration', duration + 'ms')
      bar.style.setProperty('--offset', (due - Date.now() - duration) + 'ms')
      row.append(remaining, bar)
    }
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
    station: '旅行需要 3 分钟，回来后可以在收藏里看明信片和纪念品。',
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
    note = plant.ready ? plant.name + '已经成熟，收获后可以去厨房烹饪或出售。' : plant.name + '还在生长，成熟后再来收获。'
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
  const go = action('chevron', label, () => perform(verb), 'town-go')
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
  const pictures = data.residents.map(person => person.portrait || person.avatar)
  ui.context = context
  // A chat or task refresh must not close the partner picker or reset journal scrolling.
  if (version && version === data.town.version && pictures.every((src, i) => src === ui.pictures[i])) return
  ui.pictures = pictures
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
    ui.overview = false
    ui.place = null
    ui.message = ''
    redraw()
    root.querySelector('.town-panel').scrollTop = 0
  }
  const choose = place => {
    ui.tab = '行动'
    ui.overview = false
    ui.place = place
    ui.message = ''
    redraw()
    root.querySelector('.town-itinerary').scrollIntoView({ block: 'nearest' })
  }
  function show(tab) {
    ui.tab = tab
    ui.message = ''
    redraw()
  }
  async function perform(verb, payload = {}, dialog = false) {
    ui.busy = true
    ui.message = ''
    redraw()
    try {
      const result = await ui.context.act({
        resident: resident.id, action: verb, ...payload,
        ...(verb === 'visit' && { partner: ui.partner }),
      })
      ui.message = result.message
      ui.failed = false
    } catch (error) {
      if (dialog) throw error
      ui.message = error.message
      ui.failed = true
    } finally {
      ui.busy = false
      if (ui.id !== resident.id) ui.message = ''
      if (sessions.get(root) === ui && root.querySelector('.town-page')) {
        redraw()
        root.querySelector('.town-feedback')?.scrollIntoView({ block: 'nearest' })
      }
    }
  }

  const layout = el('section', undefined, 'town-page')
  const people = roster({ data, selected: resident.id, select })
  const map = scene({ data, selected: resident.id, onPerson: select, onPlace: choose, destination: ui.place })
  const overview = button('', () => {
    ui.overview = !ui.overview
    redraw()
    root.querySelector('.town-overview').focus({preventScroll: true})
  }, 'town-overview')
  overview.title = ui.overview ? '收起地图' : '展开地图'
  overview.setAttribute('aria-label', overview.title)
  overview.setAttribute('aria-expanded', String(!!ui.overview))
  const corners = icon('window')
  corners.firstElementChild.setAttribute('d', ui.overview
    ? 'M3 9h6V3M15 3v6h6M3 15h6v6M15 21v-6h6'
    : 'M3 9V3h6M15 3h6v6M3 15v6h6M15 21h6v-6')
  overview.append(corners)
  map.append(people, overview)
  layout.classList.toggle('overview-on', !!ui.overview)
  if (ui.overview) layout.onkeydown = event => {
    if (event.key === 'Escape') overview.click()
  }
  const panel = el('section', undefined, 'town-panel')
  const profile = el('div', undefined, 'town-profile')
  if (person.portrait) {
    const portrait = el('img', undefined, 'town-portrait')
    portrait.src = person.portrait
    portrait.classList.add(person.framing)
    portrait.alt = ''
    portrait.loading = 'lazy'
    profile.append(portrait)
  }
  const title = el('div')
  title.append(el('h2', person.name), el('small', caption(resident)))
  const coins = button(resident.coins + ' 币', () => show('心愿'), 'town-coins')
  coins.prepend(icon('star'))
  coins.title = resident.coins + ' 小镇币 · 查看心愿'
  profile.append(avatar(person), title, coins, action('chat', '聊天', () => context.openChat(person.id)))
  const tabs = el('div', undefined, 'town-tabs')
  for (const label of ['行动', '厨房', '心愿', '收藏']) {
    const tab = button(label, () => show(label))
    tab.setAttribute('aria-pressed', String(ui.tab === label))
    tabs.append(tab)
  }
  panel.append(profile, tabs)
  if (ui.tab === '行动') panel.append(itinerary({ data, resident, ui, choose, perform }))
  if (ui.tab === '厨房') panel.append(kitchen({ resident, choose, perform, busy: ui.busy }))
  if (ui.tab === '心愿') panel.append(savings({ resident, show, perform, busy: ui.busy }))
  if (ui.tab === '收藏') panel.append(collection({ resident, share: context.share }))
  const feed = journal({ ...context, resident })
  const latest = feed.querySelector('article')
  if (ui.message && !ui.failed && latest?.querySelector('p').textContent === ui.message) {
    latest.setAttribute('role', 'status')
    latest.classList.add('town-feedback')
  } else if (ui.message) {
    const feedback = el('p', ui.message, 'town-feedback')
    feedback.setAttribute('role', ui.failed ? 'alert' : 'status')
    panel.append(feedback)
  }
  panel.append(feed)
  layout.append(map, panel)
  const scrollTop = root.scrollTop
  const panelScroll = root.querySelector('.town-panel')?.scrollTop || 0
  const previous = new Map([...root.querySelectorAll('.town-actor')].map(node =>
    [node.dataset.resident, { place: node.dataset.place, x: node.offsetLeft, y: node.offsetTop }]))
  root.replaceChildren(layout)
  root.scrollTop = scrollTop
  panel.scrollTop = panelScroll
  const current = people.querySelector('[aria-pressed=true]')
  people.scrollLeft = current.offsetLeft - (people.clientWidth - current.offsetWidth) / 2
  if (!matchMedia('(prefers-reduced-motion: reduce)').matches) {
    for (const actor of map.querySelectorAll('.town-actor')) {
      const prior = previous.get(actor.dataset.resident)
      if (!prior || prior.place === actor.dataset.place) continue
      actor.animate([
        { translate: (prior.x - actor.offsetLeft) + 'px ' + (prior.y - actor.offsetTop) + 'px' },
        { translate: '0 0' },
      ], { duration: 620, easing: 'ease-out' })
    }
  }
}
