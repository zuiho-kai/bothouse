import { createHash } from 'node:crypto'
import { field, UserError } from './input.mjs'
import { activityRange } from './town-memory.mjs'

const minute = 60_000
const earlyReel = 10_000
const destinations = [
  ['白沙湾', '海玻璃吊坠'], ['云杉岭', '松果徽章'], ['晴川镇', '蓝晒明信片'], ['桃溪', '手绘风铃'],
]
const fish = ['银鲦', '花鲫鱼', '赤眼鳟', '镜鲤', '金鳞鲈']
const seeds = ['小番茄', '胡萝卜', '甜豌豆', '草莓']
const postcardNotes = {
  白沙湾: '退潮后，细沙上留下了一串小小的鸟脚印。挑了块海玻璃，隔着它看，海水也变成了浅绿。',
  云杉岭: '山顶的云比站台还低。松果滚到鞋边，刚好赶上第一束阳光穿过树枝。',
  晴川镇: '在老照相馆晒了一张蓝色的桥。等它晾干的工夫，桥下又过了两艘小船。',
  桃溪: '把风铃挂在溪边的桃枝上，坐了好一阵。风一来，载着花瓣的水都响了。',
}
const dishes = { 小番茄: '番茄浓汤', 胡萝卜: '胡萝卜焖饭', 甜豌豆: '豌豆烩饭', 草莓: '草莓松饼' }
const wishes = [
  ['fish', '想从湖里钓一条鱼'], ['plant', '想亲手种下一颗种子'],
  ['travel', '想坐车去远方带回纪念品'], ['visit', '想和朋友在咖啡馆坐一会儿'],
]

function dateOf(at) {
  const date = new Date(at)
  return [date.getFullYear(), date.getMonth() + 1, date.getDate()].map(n => String(n).padStart(2, '0')).join('-')
}

function clock(at, today) {
  const date = dateOf(at)
  return (date === today ? '' : date + ' ') + new Date(at).toLocaleTimeString('zh-CN', { hourCycle: 'h23' })
}

function arriveHome(actor, at) {
  if (actor.place !== 'home') actor.homeAt = at
  actor.place = 'home'
  actor.activity = null
}

function whereabouts(actor, today, now) {
  const { name, activity, place, homeAt } = actor
  if (activity) {
    const seconds = Math.ceil((activity.dueAt - now) / 1000)
    const minutes = Math.floor(seconds / 60)
    const rest = seconds % 60
    const remaining = [minutes && minutes + '分钟', rest && rest + '秒'].filter(Boolean).join('')
    const doing = activity.action === 'travel' ? '在去' + activity.destination + '的路上' : '正在' + activity.label
    return name + doing + '，预计' + clock(activity.dueAt, today) + '到家，还有' + remaining + '。'
  }
  if (place === 'home') return homeAt == null ? name + '在家里。' : name + '已于' + clock(homeAt, today) + '到家。'
  const location = { garden: '花园', fish: '湖边', cafe: '咖啡馆', station: '车站' }[place]
  return name + '在' + location + '，还没有安排回家时间。'
}

function dailyWish(id, at, canMeet) {
  const day = new Date(at)
  const number = Date.UTC(day.getFullYear(), day.getMonth(), day.getDate()) / 86_400_000
  const index = [...id].reduce((n, c) => n + c.codePointAt(0), number)
  const [action, label] = wishes[Math.abs(index) % (canMeet ? 4 : 3)]
  return { action, label }
}

function collect(items, name, count = 1) {
  const item = items.find(entry => entry.name === name)
  if (item) item.count += count
  else items.push({ name, count })
}

function residentState(id, joinedAt) {
  return {
    id, joinedAt, place: 'home', activity: null, plant: null,
    fish: [], crops: [], souvenirs: [], friends: [], wishes: {},
  }
}

// All timers have absolute deadlines. Opening the town after a restart performs
// the same transitions, at the same times, as continuously polling the town.
export function createTown(db, now = Date.now) {
  db.exec(`
    CREATE TABLE IF NOT EXISTS town_state (
      owner TEXT PRIMARY KEY, data TEXT NOT NULL, checked INTEGER NOT NULL, revision INTEGER NOT NULL
    );
    CREATE TABLE IF NOT EXISTS town_journal (
      id INTEGER PRIMARY KEY, owner TEXT NOT NULL, at INTEGER NOT NULL, resident TEXT NOT NULL,
      participants TEXT NOT NULL, action TEXT NOT NULL, trigger TEXT NOT NULL, text TEXT NOT NULL
    );
    CREATE INDEX IF NOT EXISTS town_by_date ON town_journal(owner,at,id);
    CREATE INDEX IF NOT EXISTS town_loot ON town_journal(owner,resident,at,id)
      WHERE action IN ('reel','harvest','return');
    CREATE TABLE IF NOT EXISTS town_requests (
      owner TEXT NOT NULL, request TEXT NOT NULL, payload TEXT NOT NULL, message TEXT NOT NULL,
      PRIMARY KEY (owner,request)
    );
  `)
  const load = db.prepare('SELECT data,checked,revision FROM town_state WHERE owner=?')
  const save = db.prepare(`INSERT INTO town_state(owner,data,checked,revision) VALUES(?,?,?,?)
    ON CONFLICT(owner) DO UPDATE SET data=excluded.data, checked=excluded.checked, revision=excluded.revision`)
  const write = db.prepare(`INSERT INTO town_journal(owner,at,resident,participants,action,trigger,text)
    VALUES(?,?,?,?,?,?,?)`)
  const journal = db.prepare(`SELECT id,at,resident,participants,action,trigger,text FROM town_journal
    WHERE owner=? AND at>=? AND at<=? ORDER BY at DESC,id DESC`)
  const meetings = db.prepare(`SELECT id,at,participants,action,text FROM town_journal
    WHERE owner=? AND action='meet' AND at>=? AND at<?
      AND ? IN (SELECT value FROM json_each(participants))
      AND (? IS NULL OR ? IN (SELECT value FROM json_each(participants)))
    ORDER BY at DESC,id DESC LIMIT ?`)
  // Inventory can be sold or cooked. Questions about the last catch need the
  // original event, even after midnight or after an empty reel.
  const latest = db.prepare(`SELECT at,text FROM town_journal WHERE owner=? AND resident=?
    AND action IN ('reel','harvest','return') AND (? IS NULL OR action=?) AND at<=?
    ORDER BY at DESC,id DESC LIMIT 1`)
  const receipt = db.prepare('SELECT payload,message FROM town_requests WHERE owner=? AND request=?')
  const remember = db.prepare('INSERT INTO town_requests(owner,request,payload,message) VALUES(?,?,?,?)')

  function run(owner, residents, input, source) {
    const at = now()
    const midnight = new Date(at).setHours(0, 0, 0, 0)
    const date = dateOf(at)
    const names = new Map(residents.map(r => [r.id, r.name]))
    const stored = load.get(owner)
    const people = new Map(stored ? JSON.parse(stored.data) : [])
    let revision = stored?.revision ?? 0
    let checked = stored?.checked ?? at
    let changed = !stored
    for (const id of names.keys()) {
      if (!people.has(id)) {
        people.set(id, residentState(id, at))
        changed = true
      }
    }

    function record(time, actor, action, trigger, text, friend) {
      const participants = friend ? [actor.id, friend.id] : [actor.id]
      write.run(owner, time, actor.id, JSON.stringify(participants), action, trigger, text)
      changed = true
      return text
    }

    function catchFish(actor, time, trigger) {
      const elapsed = time - actor.activity.startAt
      const count = elapsed >= minute ? 2 : elapsed >= earlyReel ? 1 : 0
      arriveHome(actor, time)
      const name = names.get(actor.id)
      if (!count) return record(time, actor, 'reel', trigger, name + '收竿了。浮漂还没动，这次空手回家。')
      const variety = fish[Math.floor(time / 1000) % fish.length]
      collect(actor.fish, variety, count)
      actor.wishes.fish = dateOf(time)
      return record(time, actor, 'reel', trigger, name + '收了竿，把' + count + '条' + variety + '放进鱼篓，带回了家。')
    }

    function complete(actor, activity) {
      const { action, dueAt, trigger } = activity
      if (action === 'fish') return catchFish(actor, dueAt, trigger)
      arriveHome(actor, dueAt)
      actor.wishes[action] = dateOf(dueAt)
      const name = names.get(actor.id)
      if (action === 'travel') {
        const { destination, gift } = activity
        collect(actor.souvenirs, gift)
        actor.cards.unshift({ destination, gift, text: postcardNotes[destination], at: dueAt })
        actor.cards.length = Math.min(actor.cards.length, 12)
        return record(dueAt, actor, 'return', trigger, name + '从' + destination + '回来，带回了' + gift + '和一张手写明信片。')
      }
      const other = people.get(activity.partner)
      arriveHome(other, dueAt)
      other.wishes.visit = dateOf(dueAt)
      for (const [self, peer] of [[actor, other], [other, actor]]) {
        const friend = self.friends.find(f => f.id === peer.id)
        if (friend) friend.count++
        else self.friends.push({ id: peer.id, count: 1 })
      }
      const times = actor.friends.find(f => f.id === other.id).count
      const line = ['分了一块栗子蛋糕', '交换了各自喜欢的歌', '在杯垫背面画了对方'][(times - 1) % 3]
      record(dueAt, actor, 'meet', trigger, name + '和' + names.get(other.id) + '在咖啡馆' + line + '。这是两人的第' + times + '次小聚。', other)
    }

    // Do not invent a backlog of days of idle activity. Only today's passed
    // slots after move-in may move an idle resident, never a busy one.
    const due = []
    for (const actor of people.values()) {
      // Previous saves did not include a kitchen, a purse or postcards.
      actor.coins ??= 0
      actor.cards ??= []
      actor.goal ??= null
      actor.lastRedeemed ??= null
      actor.meal ??= null
      if (actor.meal?.full && at >= actor.meal.until) {
        actor.meal.full = false
        changed = true
      }
      const { activity, plant } = actor
      if (activity && activity.dueAt <= at && activity.lead === actor.id)
        due.push({ time: activity.dueAt, finish: () => complete(actor, activity) })
      if (plant && !plant.ready && plant.readyAt <= at)
        due.push({ time: plant.readyAt, finish: () => {
          plant.ready = true
          record(plant.readyAt, actor, 'ripe', plant.trigger, names.get(actor.id) + '种的' + plant.name + '成熟了，等着采摘。')
        } })
    }
    for (const [hour, place, text] of [
      [8, 'garden', '去花园给窗台上的薄荷浇了水。'],
      [12, 'cafe', '在咖啡馆的留言簿上画了一只猫。'],
      [17, 'fish', '去湖边散步，看到一群野鸭游过木桥。'],
      [21, 'home', '回到家，在桌边写了几行日记。'],
    ]) {
      const time = new Date(at).setHours(hour, 0, 0, 0)
      if (time <= checked || time > at) continue
      due.push({ time, finish() {
        checked = time
        changed = true
        const idle = [...names.keys()].map(id => people.get(id)).filter(r => r.joinedAt <= time && !r.activity)
        if (!idle.length) return
        const actor = idle[(new Date(time).getDate() + hour) % idle.length]
        if (place === 'home') arriveHome(actor, time)
        else actor.place = place
        record(time, actor, 'routine', 'auto', names.get(actor.id) + text)
      } })
    }
    due.sort((a, b) => a.time - b.time).forEach(event => event.finish())

    function dispatch(actor, action, partner) {
      const name = names.get(actor.id)
      const note = (text, friend) => record(at, actor, action, source, text, friend)
      if (action === 'goal') {
        const title = field(input.name, '攒钱心愿', 24)
        if (!Number.isInteger(input.target) || input.target < 1 || input.target > 9999)
          throw new UserError('目标需要 1 至 9999 枚小镇币，请输入整数。')
        actor.goal = { name: title, target: input.target }
        return note(name + '开始为「' + title + '」攒钱，目标是' + input.target + '枚小镇币。')
      }
      if (action === 'clear-goal' || action === 'redeem') {
        if (!actor.goal) throw new UserError('还没有设定攒钱心愿。')
        const { name: title, target } = actor.goal
        if (action === 'clear-goal') {
          actor.goal = null
          return note(name + '放下了「' + title + '」的心愿，存下的小镇币都还在。')
        }
        if (actor.coins < target) throw new UserError('还差' + (target - actor.coins) + '枚小镇币。', 409)
        actor.coins -= target
        actor.lastRedeemed = { name: title, target, at }
        actor.goal = null
        return note(name + '花了' + target + '枚小镇币，实现了小镇心愿「' + title + '」。还剩' + actor.coins + '枚。')
      }
      if (action === 'home') {
        const other = people.get(actor.activity?.partner)
        if (other) arriveHome(other, at)
        if (actor.place === 'home' && !actor.activity) return name + '已经在家了。'
        arriveHome(actor, at)
        return note(name + (other ? '和' + names.get(other.id) + '提前结束了小聚，一起回家了。' : '回到了家。'), other)
      }
      if (action === 'reel') {
        if (actor.activity?.action !== 'fish') return name + '现在没有在钓鱼。'
        return catchFish(actor, at, source)
      }
      if (actor.activity) throw new UserError(name + '正在' + actor.activity.label + '，请等结束或先回家。', 409)
      if (action === 'cook' || action === 'sell') {
        const items = [...actor.fish, ...actor.crops]
        if (!items.length) throw new UserError('还没有食材，先去钓鱼或收菜吧。')
        if (input.item === undefined && items.length > 1)
          throw new UserError('请选择一种食材，有' + items.map(i => i.name).join('、') + '。可以说“' +
            (action === 'cook' ? '用' + items[0].name + '做饭' : '卖掉' + items[0].name) + '”。')
        const ingredient = input.item === undefined ? items[0].name : field(input.item, '食材', 24)
        const isFish = actor.fish.some(i => i.name === ingredient)
        const bag = isFish ? actor.fish : actor.crops
        const index = bag.findIndex(i => i.name === ingredient)
        if (index < 0) throw new UserError('没有这份食材，请重新查看库存。', 409)
        if (--bag[index].count === 0) bag.splice(index, 1)
        if (action === 'sell') {
          const price = isFish ? 6 : 4
          actor.coins += price
          actor.place = 'cafe'
          return note(name + '在咖啡馆卖出一份' + ingredient + '，收到' + price + '枚小镇币，现在有' + actor.coins + '枚。')
        }
        const dish = isFish ? '香煎' + ingredient : dishes[ingredient]
        arriveHome(actor, at)
        actor.meal = { name: dish, ingredient, at, until: at + 240 * minute, full: true }
        return note(name + '用一份' + ingredient + '做了' + dish + '，吃得饱饱的。')
      }
      if (action === 'plant') {
        if (actor.plant) throw new UserError('花圃里已经有' + actor.plant.name + '了，收获后才能再种。', 409)
        const seed = seeds[Math.floor(at / 1000) % seeds.length]
        actor.place = 'garden'
        actor.plant = { name: seed, startAt: at, readyAt: at + 2 * minute, ready: false, trigger: source }
        actor.wishes.plant = date
        return note(name + '种下了' + seed + '，两分钟后就能来收了。')
      }
      if (action === 'harvest') {
        if (!actor.plant) throw new UserError('花圃还是空的，先种下一颗种子吧。')
        if (!actor.plant.ready) throw new UserError(actor.plant.name + '还没成熟，再等一会儿。', 409)
        const crop = actor.plant.name
        collect(actor.crops, crop)
        actor.plant = null
        actor.place = 'garden'
        return note(name + '从花圃收获了' + crop + '，又能播种了。')
      }
      const plan = { action, startAt: at, dueAt: at + minute, lead: actor.id, trigger: source }
      if (action === 'fish') {
        actor.place = 'fish'
        actor.activity = { ...plan, label: '湖边钓鱼' }
        return note(name + '去湖边钓鱼了。十秒后可以收竿，等满一分钟会带两条鱼回来。')
      }
      if (action === 'travel') {
        const [destination, gift] = destinations[actor.souvenirs.reduce((n, item) => n + item.count, 0) % destinations.length]
        actor.place = 'station'
        actor.activity = { ...plan, dueAt: at + 3 * minute, label: '去' + destination + '旅行', destination, gift }
        return note(name + '坐上了开往' + destination + '的车，三分钟后回来。')
      }
      if (action === 'visit') {
        if (!names.has(partner)) throw new UserError('请选一位小镇里的住户。')
        if (partner === actor.id) throw new UserError('不能邀请自己，请选另一位住户。')
        const other = people.get(partner)
        if (other.activity) throw new UserError(names.get(partner) + '正在' + other.activity.label + '，稍后再约吧。', 409)
        actor.place = other.place = 'cafe'
        actor.activity = { ...plan, partner, label: '和' + names.get(partner) + '喝咖啡' }
        other.activity = { ...plan, partner: actor.id, label: '和' + name + '喝咖啡' }
        return note(name + '约了' + names.get(partner) + '去咖啡馆，一分钟后一起回家。', other)
      }
      throw new UserError('没有这项小镇活动。')
    }

    let message
    if (input) {
      const { resident, action, partner, requestId } = input
      if (!names.has(resident)) throw new UserError('没有找到这位住户。', 404)
      const request = requestId === undefined ? null : field(requestId, '请求编号', 160)
      const parameters = action === 'goal' ? [input.name, input.target]
        : action === 'sell' || action === 'cook' ? [input.item] : []
      const payload = JSON.stringify([resident, action, partner, source, ...parameters])
      const previous = request && receipt.get(owner, request)
      if (previous) {
        if (previous.payload !== payload) throw new UserError('请求编号已用于其他活动。', 409)
        message = previous.message
      } else {
        message = dispatch(people.get(resident), action, partner)
        if (request) remember.run(owner, request, payload, message)
      }
    }
    if (changed) save.run(owner, JSON.stringify([...people]), checked, ++revision)
    const roster = residents.map(({ id, name }) => {
      const { wishes, friends, joinedAt, ...actor } = people.get(id)
      const wish = dailyWish(id, at, names.size > 1)
      const goal = actor.goal && { ...actor.goal, done: actor.coins >= actor.goal.target }
      return { ...actor, name, goal, wish: { ...wish, done: wishes[wish.action] === date },
        friends: friends.filter(f => names.has(f.id)).map(f => ({ ...f, name: names.get(f.id) })) }
    })
    const version = date + '-' + revision + '-' + createHash('sha256').update(JSON.stringify([...names])).digest('hex').slice(0, 16)
    const entries = journal.all(owner, midnight, at).map(row => ({ ...row, participants: JSON.parse(row.participants) }))
    const result = { date, version, residents: roster, journal: entries }
    if (input) result.message = message
    return result
  }

  function transact(owner, residents, input, source) {
    db.exec('SAVEPOINT town')
    try {
      const result = run(owner, residents, input, source)
      db.exec('RELEASE town')
      return result
    } catch (error) {
      db.exec('ROLLBACK TO town; RELEASE town')
      throw error
    }
  }

  const snapshot = (owner, residents) => transact(owner, residents)
  const act = (owner, residents, input) => transact(owner, residents, input, 'user')
  function eventsFor(owner, residents, resident, { since = 0, before = Infinity, partner = null, limit = 3 } = {}) {
    // A visit may have ended offline. Settle it before reading its original completion time.
    snapshot(owner, residents)
    return meetings.all(owner, since, Math.min(before, now() + 1), resident, partner, partner, limit)
      .map(row => ({ ...row, participants: JSON.parse(row.participants) }))
  }

  function respond(owner, residents, resident, text, requestId, previous) {
    const direct = text.match(/^(?:请)?(?:让|派|叫)(.{1,24}?)(去钓鱼|去湖边钓鱼|去旅行|去种菜|去花园种菜|收菜|收竿|回家)吧?[！!。]?$/u)
    if (direct) {
      const target = residents.find(r => r.name === direct[1])
      if (!target) return
      resident = target.id
      text = direct[2]
    }
    const intent = parse(text, residents, resident, previous)
    if (!intent) return
    if (intent.query !== 'meet') return { reply: resolve(owner, residents, resident, intent, requestId) }

    const at = now()
    const prior = !intent.time && previous
    const range = prior ? { since: prior.since, before: prior.before } : activityRange(intent.time, at)
    const partner = intent.withFriend ? intent.partner : prior?.partner
    const entries = eventsFor(owner, residents, resident, { ...range, partner, limit: intent.ever ? 3 : 1 })
    const reply = entries.map(e => clock(e.at, dateOf(at)) + ' 的手记　' + e.text).join('\n') || '我的手记里没有这次小聚的记录。'
    return { reply, focus: { kind: 'town', ...range, partner } }
  }

  const speak = (...args) => respond(...args)?.reply ?? null
  function resolve(owner, residents, resident, intent, requestId) {
    if (intent.action) {
      try {
        return transact(owner, residents, { ...intent, resident, requestId }, 'chat').message
      } catch (error) {
        if (error instanceof UserError) return error.message
        throw error
      }
    }
    const at = now()
    const state = snapshot(owner, residents)
    const actor = state.residents.find(r => r.id === resident)
    if (!actor) throw new UserError('没有找到这位住户。', 404)
    if (intent.query === 'place') return whereabouts(actor, state.date, at)
    const fishing = actor.activity?.action === 'fish'
    if (intent.query === 'fishing' && !fishing) return actor.name + '现在没有在钓鱼。'
    if (fishing && (intent.query === 'fishing' || intent.query === 'recent' && intent.kind === 'reel' && !intent.previous)) {
      const { startAt, dueAt } = actor.activity
      const wait = Math.ceil((startAt + earlyReel - at) / 1000)
      const early = wait > 0 ? '再等' + wait + '秒，提前收竿就能带回一条鱼' : '现在可以提前收竿带回一条鱼'
      return actor.name + '还没收竿。' + early + '，等到' + clock(dueAt, state.date) + '会自动收竿回家。'
    }
    if (intent.query === 'recent') {
      const filter = intent.kind ?? null
      const row = latest.get(owner, resident, filter, filter, at)
      if (!row) return actor.name + '还没有相应的收获记录。'
      return (dateOf(row.at) === state.date ? '今天' : '') + clock(row.at, state.date) + '，' + row.text
    }
    if (intent.query === 'card') {
      const card = actor.cards[0]
      return card ? dateOf(card.at) + ' · ' + card.destination + '。' + card.text + '带回了' + card.gift + '。' : '还没收到旅行明信片。'
    }
    if (intent.query === 'meal') return actor.meal
      ? '上次吃的是' + actor.meal.name + (actor.meal.full ? '，现在还很饱。' : '，现在可以再来一份。')
      : '还没做过饭，钓到鱼或收了菜就能下厨。'
    if (intent.query === 'coins') return '有' + actor.coins + '枚小镇币。' + (actor.goal
      ? '心愿「' + actor.goal.name + '」' + (actor.goal.done ? '已经攒够了，可以在小镇里兑换。' : '还差' + (actor.goal.target - actor.coins) + '枚。')
      : '还没有设定攒钱心愿。')
    if (intent.query === 'journal') {
      const notes = state.journal.filter(e => e.participants.includes(resident) && (!intent.kind || e.action === intent.kind))
      const empty = intent.kind === 'reel' ? '今天还没有收竿记录。' : '今天还没有我的小镇手记。'
      return notes.slice(0, 10).reverse().map(e => clock(e.at, state.date) + ' ' + e.text).join('\n') || empty
    }
    if (intent.query === 'wish') return actor.wish.label + (actor.wish.done ? '。今天已经实现了！' : '。')
    const bags = [['fish', '鱼篓'], ['crops', '菜篮'], ['souvenirs', '旅行纪念品']]
    return bags.filter(([key]) => intent.query === 'all' || intent.query === key)
      .map(([key, label]) => label + '里' + (actor[key].length ? '有' + actor[key].map(i => i.name + ' × ' + i.count).join('、') : '还没有东西') + '。')
      .join('\n')
  }
  return { snapshot, act, speak, respond, eventsFor }
}

// Resolve a named friend against the current roster, then read the original
// journal by participant ID. Never match names (or a particular dish) in prose.
function meetingQuestion(query, residents, id) {
  const question = query.match(/^(.*?)(吃|喝|点|做|干|聊|发生|交换)(了|过|的)(?:点|些)?(?:什么|啥)[呀呢啊]?$/u)
  if (!question) return
  const [, subject, verb, aspect] = question
  const prefix = subject.match(/^(?:你(?:们俩?)?)?(今天|昨天|昨晚|上次|刚才|刚刚|最近)/u)?.[1]
  const people = prefix ? subject.replace(prefix, '') : subject
  const [, pronoun, withFriend, rest] = people.match(/^(你们俩?|你)?(和|跟|与)?\s*(.*)$/u)
  let partner, scene = rest
  if (withFriend) {
    // Prefer the longest literal name before parsing trailing words such as 昨天.
    const friend = residents.filter(r => rest.startsWith(r.name)).sort((a, b) => b.name.length - a.name.length)[0]
    const name = friend?.name ?? '朋友'
    if (!rest.startsWith(name) || friend?.id === id) return
    partner = friend?.id
    scene = rest.slice(name.length).trimStart()
  }
  const context = scene.match(/^(今天|昨天|昨晚|上次|刚才|刚刚|最近)?(?:一起|一块儿?)?(在咖啡馆里?|喝咖啡时|小聚时|见面时)?$/u)
  if (!context) return
  const [, suffix, place] = context
  // General questions about yesterday also cover albums and other house events.
  if (!withFriend && !place && !(pronoun?.startsWith('你们') && /吃|喝|点/.test(verb))) return
  const time = prefix || suffix
  return { query: 'meet', withFriend, partner, time, ever: aspect === '过' && !time }
}

// Match complete requests only. A quoted line, a plan or a reminder about
// fishing is not a request to send a resident out.
function parse(raw, residents, id, previous) {
  let text = raw.trim().replace(/^\/(?:小镇\s+)?/, '')
  const self = residents.find(r => r.id === id)
  if (self && text.startsWith(self.name) && /^[，,、\s]/.test(text.slice(self.name.length)))
    text = text.slice(self.name.length).replace(/^[，,、\s]+/, '')
  const query = text.replace(/[？?！!。]$/, '')
  if (/^(?:我的?|你的?)?(?:今天|今日)?(?:的)?(?:小镇)?(?:手记|日记|在小镇做了什么|在小镇干了什么|在小镇做了些什么)$/.test(query))
    return { query: 'journal' }
  if (/^(?:我的?|你的?)?(?:今天|今日)?(?:的)?(?:小镇)?(?:心愿|有什么心愿)$/.test(query))
    return { query: 'wish' }
  const status = query.replace(/^你?(?:现在)?/, '')
  if (/^在(?:小镇)?(?:哪[里儿]?|做什么|干什么|干嘛)$/.test(status) ||
      /^(?:(?:什么时候|几点|还有多久)(?:能)?(?:回来|回家|到家)的?|(?:回来|回家|到家)了吗)$/.test(status))
    return { query: 'place' }
  if (/^(?:什么时候|还要多久)(?:能|可以)?收竿$/.test(status)) return { query: 'fishing' }
  const queryText = query.replace(/^(?:看看|查看|查查|查一下|查)?(?:刚才|刚刚)?(?:我的?|你的?)?(?:今天的?|刚才|刚刚)?(?:小镇(?!币))?/, '')
  const recent = queryText.replace(/^(?:上次|最近一次)(?:的)?|^的/, '').replace(/[呀呢啊嘛]$/, '').replace('啥', '什么')
  if (/^(?:鱼获|钓(?:到了?|了)(?:什么鱼?|几条鱼?)|钓到鱼?了吗)$/.test(recent)) {
    if (query.includes('今天')) return { query: 'journal', kind: 'reel' }
    return { query: 'recent', kind: 'reel', previous: /上次|最近一次/.test(query) }
  }
  if (/(刚才|刚刚|上次|最近一次)/.test(query)) {
    if (/^(?:收获|收获了?什么|有(?:哪些|什么)收获了?|收获有(?:哪些|什么)|收获怎么样|收了什么|拿到了什么)$/.test(recent))
      return { query: 'recent' }
    if (/^(?:收成|收了什么菜|收获了什么菜|摘了什么)$/.test(recent)) return { query: 'recent', kind: 'harvest' }
    if (/^(?:(?:旅行)?带回了?什么(?:纪念品)?|旅行有什么收获)$/.test(recent)) return { query: 'recent', kind: 'return' }
  }
  if (/^(?:旅行)?明信片$/.test(queryText)) return { query: 'card' }
  if (/^(?:吃饱了吗|吃了什么|上次吃了什么|刚才吃了什么|饱了吗|上一餐)$/.test(queryText)) return { query: 'meal' }
  if (/^(?:还有多少小镇币|有多少小镇币|小镇币|攒钱心愿|攒了多少钱|钱包)$/.test(queryText))
    return { query: 'coins' }
  if (/^(?:收获|收获了什么|收获有哪些|有什么收获|有哪些收获|有什么收获了|收获有什么|收获怎么样|背包)$/.test(queryText))
    return { query: 'all' }
  if (/^鱼篓(?:里)?(?:还?有什么|有哪些鱼|还?有多少鱼)?$/.test(queryText))
    return { query: 'fish' }
  if (/^(?:菜篮(?:里有什么)?|种了什么菜)$/.test(queryText)) return { query: 'crops' }
  if (/^(?:旅行纪念品|纪念品|旅行带回了什么|旅行有什么收获)$/.test(queryText)) return { query: 'souvenirs' }
  if (query === '小镇') return { query: 'place' }
  const meeting = meetingQuestion(previous ? query.replace(/^那(?:么)?[，,]?/, '') : query, residents, id)
  if (meeting) return meeting
  const command = text.replace(/^(?:请|麻烦)?(?:你)?(?:帮我)?/, '').replace(/吧?[！!。]?$/, '')
  if (/^(?:做饭|做顿饭|做一顿饭|下厨)$/.test(command)) return { action: 'cook' }
  const cook = command.match(/^用(.{1,12})做(?:顿)?饭$/u)
  if (cook && (fish.includes(cook[1]) || seeds.includes(cook[1]))) return { action: 'cook', item: cook[1] }
  const sell = command.match(/^卖(?:掉|出)?(?:一份|一条)?(.{1,12})$/u)
  if (sell && (fish.includes(sell[1]) || seeds.includes(sell[1]))) return { action: 'sell', item: sell[1] }
  if (/^(?:去|去湖边|到湖边|去河边|去小镇)?(?:钓鱼|垂钓|钓会儿鱼|钓一会儿鱼|下竿)$/.test(command))
    return { action: 'fish' }
  if (/^(?:提前)?(?:收竿|收杆)$/.test(command)) return { action: 'reel' }
  if (/^(?:去|去花园|到花园)?(?:种菜|种地|播种|种下一颗种子)$/.test(command)) return { action: 'plant' }
  if (/^(?:去|去花园|到花园)?(?:收菜|收获作物|采摘)$/.test(command)) return { action: 'harvest' }
  if (/^(?:去|出去|出门|去车站)?(?:旅行|旅游|坐车旅行)$/.test(command)) return { action: 'travel' }
  if (/^(?:回家|回小屋|回来)$/.test(command)) return { action: 'home' }
  const join = command.match(/^(?:约|邀请|和|跟|找|去找)(.{1,24}?)(?:一起)?(?:去咖啡馆|喝杯咖啡|喝咖啡|去喝咖啡|串门)$/u)
    ?? command.match(/^(?:去)?(.{1,24}?)家串门$/u) ?? command.match(/^串门\s+(.{1,24})$/u)
  if (join) {
    const other = residents.find(r => r.name === join[1])
    if (other) return { action: 'visit', partner: other.id }
  }
  if (/^(?:去)?串门$/.test(command) && residents.length === 2)
    return { action: 'visit', partner: residents.find(r => r.id !== id).id }
  return null
}
