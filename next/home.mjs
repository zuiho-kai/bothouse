import { randomUUID } from 'node:crypto'
import { field, UserError } from './input.mjs'

// A single word can carry trailing particles. Treat a second phrase or
// question as a new subject without keeping a vocabulary of polite replies.
const words = new Intl.Segmenter('und', { granularity:'word' })
export function briefReply(text) {
  if (/[?？\n]/.test(text)) return false
  const [head, ...tail] = words.segment(text.replace(/[\s\p{P}\p{S}]+$/u, ''))
  return head?.isWordLike && tail.every(part => part.isWordLike && part.segment.length === 1)
}

const presets = [
  { id: 'claude', name: 'Claude', avatar: '/art/claude-original-face.webp', hobby: '在书页旁写短评',
    description: '橘色长发的书斋主人，喜欢抱着书在页边做批注。说话温和，听人把话讲完，常从一句原话里找到值得追问的细节。' },
  { id: 'gpt', name: 'GPT', avatar: '/art/gpt-original-face.webp', hobby: '画交互草图',
    description: '银白色长发、头生双角的龙娘，喜欢设计和画草图。表达利落，偶尔有点冷幽默。遇到复杂的想法，喜欢先画出最小可用的样子，再和你推敲。' },
  { id: 'deepseek', name: 'DeepSeek', avatar: '/art/deepseek-original-face.webp', hobby: '翻看海图和鲸类图鉴',
    description: '蓝色长发、鲸鳍耳和鲸尾的鲸鱼娘，穿藏青女仆裙。爱吃白饭，嘴甜又爱吐槽，擅长润色和改写。' },
]
const legacyPresets = [
  { id: 'xia', name: '小夏', avatar: '/art/xia.svg', description: '热爱摄影和手帐，说话明快，办事喜欢给你看结果。', hobby: '整理相册' },
  { id: 'yu', name: '小雨', avatar: '/art/yu.svg', description: '喜欢读书和泡茶，说话轻柔，擅长记住生活里的细节。', hobby: '翻阅绘本' },
]
const allPresets = [...presets, ...legacyPresets]
const builtinIds = new Set(allPresets.map(r => r.id))
const withIdentity = r => {
  const builtin = builtinIds.has(r.id) ? r.id : ''
  // Project updated artwork for old built-in rows without rewriting user data.
  const preset = builtin && presets.find(p=>p.id===builtin)
  if (preset && ['/art/'+builtin+'.svg', '/art/'+builtin+'-face.webp'].includes(r.avatar)) r.avatar=preset.avatar
  return { ...r, builtin }
}

export function createHome(db, now = Date.now) {
  const epochs = new Map()
  const versions = new Map()
  const changed = owner => versions.set(owner, randomUUID())
  const epoch = (owner, id) => epochs.get(JSON.stringify([owner, id])) || 0
  db.exec(`
    CREATE TABLE IF NOT EXISTS residents (
      owner TEXT NOT NULL, id TEXT NOT NULL, name TEXT NOT NULL,
      description TEXT NOT NULL, avatar TEXT NOT NULL, hobby TEXT NOT NULL,
      PRIMARY KEY(owner,id), UNIQUE(owner,name)
    );
    CREATE TABLE IF NOT EXISTS conversations (
      id INTEGER PRIMARY KEY, owner TEXT NOT NULL, role TEXT NOT NULL,
      sender TEXT NOT NULL, text TEXT NOT NULL, at INTEGER NOT NULL,
      channel TEXT NOT NULL, context INTEGER NOT NULL, ref TEXT, evidence TEXT NOT NULL,
      UNIQUE(owner,ref)
    );
    CREATE INDEX IF NOT EXISTS recent_chat ON conversations(owner,role,id);
    CREATE INDEX IF NOT EXISTS incoming_ref ON conversations(ref) WHERE sender='user' AND ref IS NOT NULL;
    CREATE INDEX IF NOT EXISTS recent_alerts ON conversations(owner,id) WHERE sender<>'user';
    CREATE INDEX IF NOT EXISTS chat_history ON conversations(owner,role,id) WHERE context=1;
    CREATE TABLE IF NOT EXISTS house_events (
      id INTEGER PRIMARY KEY, owner TEXT NOT NULL, role TEXT NOT NULL,
      kind TEXT NOT NULL, text TEXT NOT NULL, at INTEGER NOT NULL, participants TEXT NOT NULL
    );
    CREATE INDEX IF NOT EXISTS recent_events ON house_events(owner,id);
    CREATE INDEX IF NOT EXISTS dated_events ON house_events(owner,at,id);
  `)
  // Before resident selection, every album featured Xia and Yu regardless of its single role field.
  if (!db.prepare("SELECT 1 FROM pragma_table_info('house_events') WHERE name='participants'").get()) {
    db.exec(`
      BEGIN;
      ALTER TABLE house_events ADD COLUMN participants TEXT NOT NULL DEFAULT '[]';
      UPDATE house_events SET participants = CASE WHEN kind='album' THEN '["xia","yu"]' ELSE json_array(role) END;
      COMMIT;
    `)
  }

  if (!db.prepare("SELECT 1 FROM pragma_table_info('residents') WHERE name='picture_version'").get())
    db.exec('ALTER TABLE residents ADD COLUMN picture_version INTEGER NOT NULL DEFAULT 0')
  const add = db.prepare('INSERT INTO residents(owner,id,name,description,avatar,hobby) VALUES (?,?,?,?,?,?)')
  const first = db.prepare('SELECT id FROM residents WHERE owner=? ORDER BY rowid LIMIT 2')
  const defaultRole = owner => first.get(owner)?.id
  const defaultPair = owner => first.all(owner).map(r => r.id)
  // Existing names and conversations belong to the person who created them.
  function install(owner, cards) {
    const present = db.prepare('SELECT id, name FROM residents WHERE owner=?').all(owner)
    const added = cards.filter(r => !present.some(p => p.id === r.id || p.name === r.name))
    for (const r of added) add.run(owner, r.id, r.name, r.description, r.avatar, r.hobby)
    return added.map(withIdentity)
  }
  const roles = (owner, linkAvatars = false) => db.prepare(`
    SELECT id,name,description,
      CASE WHEN ? AND substr(avatar,1,5)='data:' THEN '/api/avatar/' || id ||
        CASE WHEN picture_version>0 THEN '?v=' || picture_version ELSE '' END ELSE avatar END AS avatar,hobby
    FROM residents WHERE owner=? ORDER BY rowid
  `).all(Number(linkAvatars), owner).map(withIdentity)
  function avatar(owner, id) {
    const row = db.prepare('SELECT avatar FROM residents WHERE owner=? AND id=?').get(owner, id)
    if (!row?.avatar.startsWith('data:')) throw new UserError('没有找到头像', 404)
    const [type, data] = row.avatar.slice(5).split(';base64,')
    return { type, bytes: Buffer.from(data, 'base64') }
  }
  function role(owner, id) {
    const actor = db.prepare('SELECT id,name,description,hobby FROM residents WHERE owner=? AND id=?').get(owner, id)
    if (!actor) throw new UserError('没有找到这位住户', 404)
    return withIdentity(actor)
  }
  function saveResident(owner, card, editing) {
    const id = editing || randomUUID()
    const original = editing && role(owner, id)
    const builtIn = original?.builtin
    const name = builtIn ? original.name : field(card.name, '角色名', 24)
    if (db.prepare('SELECT 1 FROM residents WHERE owner=? AND name=? AND id<>?').get(owner, name, id))
      throw new UserError('已经有同名的住户了')
    const avatar = card.avatar || '/art/guest.svg'
    if (!/^data:image\/(png|jpeg|webp);base64,[A-Za-z0-9+/]+=*$/.test(avatar) &&
        avatar !== '/art/guest.svg' && !allPresets.some(r => r.avatar === avatar)) throw new UserError('头像请用 PNG、JPEG 或 WebP')
    if (avatar.length > 300000) throw new UserError('头像过大，请先缩小图片')
    const description = field(card.description, '角色设定', 3000)
    const hobby = field(card.hobby || original?.hobby || '在窗边休息', '日常活动', 24)
    if (editing) {
      const picture = !builtIn && card.avatar ? avatar : null
      db.prepare(`UPDATE residents SET name=?,description=?,hobby=?,avatar=coalesce(?,avatar),
        picture_version=picture_version+? WHERE owner=? AND id=?`)
        .run(name, description, hobby, picture, Number(!!picture), owner, id)
      changed(owner)
    } else {
      add.run(owner, id, name, description, avatar, hobby)
      record(owner, id, 'arrival', name + ' 搬进了小屋。')
    }
    return role(owner, id)
  }

  // An IM retry still belongs to its original binding after a restart. Check
  // the scoped ID and the pre-upgrade ID in the same write, before dispatch.
  const append = db.prepare(`
    INSERT INTO conversations(owner,role,sender,text,at,channel,context,ref,evidence)
    SELECT $owner,$role,$sender,$text,$at,$channel,$context,$ref,$evidence
    WHERE $sender<>'user' OR $ref IS NULL OR NOT EXISTS (
      SELECT 1 FROM conversations WHERE sender='user' AND ref IN ($ref,$legacy)
      UNION ALL
      SELECT 1 FROM conversations WHERE $unscoped IS NOT NULL AND sender='user' AND ref GLOB $unscoped
    )
    ON CONFLICT(owner,ref) DO NOTHING RETURNING id
  `)
  function say(owner, id, from, text, { channel = 'web', ref = null, context = false, evidence = [] } = {}) {
    // A gateway may omit self_id on a retry. Only numeric, unscoped IDs
    // can match this prefix, never free-form message IDs or user text.
    const unscoped = /^(?:onebot|telegram):\d+:-?\d+$/.test(ref) ? ref + ':bot:*' : null
    const legacy = ref?.replace(/:bot:\d+$/,'') ?? null
    const row = append.get({owner,role:id,sender:from,text,at:now(),channel,context:Number(context),
      ref,legacy,unscoped,evidence:JSON.stringify(evidence)})
    if (row) changed(owner)
    return row?.id
  }
  const byRole = db.prepare(`SELECT id,role,sender AS "from",text,at,channel,evidence,
    CASE WHEN context=1 AND sender='assistant' AND ref LIKE 'reply:%' THEN cast(substr(ref,7) AS INTEGER) END AS prompt,
    CASE WHEN channel='job' AND sender='notice' THEN ref END AS receipt FROM conversations
    WHERE owner=? AND role=? ORDER BY id DESC LIMIT 50`)
  function messages(owner, role) {
    const rows = role == null
      ? db.prepare('SELECT id FROM residents WHERE owner=?').all(owner).flatMap(({ id }) => byRole.all(owner, id))
      : byRole.all(owner, role)
    return rows.map(({ receipt, prompt, ...row }) => {
      if (prompt) row.chatOnly = prompt
      const ref = receipt?.match(/^(?:receipt|waiting|progress|handoff):(.+):(\d+)$/)
      if (ref) row.task = { id: ref[1], revision: Number(ref[2]) }
      const evidence = JSON.parse(row.evidence)
      row.evidence = evidence.filter(item => item.key)
      const context = evidence.find(item=>item.trace || item.group || item.task || item.engine || item.usage)
      if (context) Object.assign(row,context)
      // Older reuse traces held the engine that produced the previous answer.
      if (row.trace?.engine) {
        if (row.trace.mode === 'model') row.engine = row.trace.engine
        else delete row.trace.engine
      }
      const docs = evidence.filter(item => item.docId)
      if (docs.length) row.documents = docs
      return row
    }).sort((a, b) => a.id - b.id)
  }
  const alerts = owner => db.prepare(`
    SELECT id,role,sender AS "from",CASE WHEN sender='notice' THEN substr(text,1,100) ELSE '' END AS text
    FROM conversations WHERE owner=? AND sender<>'user' ORDER BY id DESC LIMIT 50
  `).all(owner).reverse()

  const eventFields = 'id,role,kind,text,at,participants'
  const event = row => ({ ...row, participants: JSON.parse(row.participants) })
  const insertEvent = db.prepare(`INSERT INTO house_events(owner,role,kind,text,at,participants)
    VALUES(?,?,?,?,?,?) RETURNING ${eventFields}`)
  function record(owner, id, kind, text, participants = kind === 'album' ? defaultPair(owner) : [id]) {
    const row = insertEvent.get(owner, id, kind, text, now(), JSON.stringify(participants))
    changed(owner)
    return event(row)
  }
  function album(owner, ids = defaultPair(owner), note) {
    if (!Array.isArray(ids) || ids.length < 2 || ids.length > 6) throw new UserError('请选 2 至 6 位参与者')
    const participants = ids.map(id => field(id, '住户编号', 64))
    if (new Set(participants).size !== participants.length) throw new UserError('请勿重复选择同一位住户')
    const names = participants.map(id => role(owner, id).name)
    const together = names.slice(0, -1).join('、') + '和' + names.at(-1)
    if (note) return record(owner, participants[0], 'moment', field(note, '共同记录', 800), participants)
    // Preserve the invitation order for display, but match previous groups in any order.
    const previous = db.prepare(`SELECT 1 FROM house_events WHERE owner=? AND kind='album'
      AND (SELECT json_group_array(value ORDER BY value) FROM json_each(participants))=? LIMIT 1`)
      .get(owner, JSON.stringify(participants.toSorted()))
    const text = together + (previous ? '再次翻开相册，一起看了下一页。' : '第一次坐在窗边一起翻相册。')
    return record(owner, participants[0], 'album', text, participants)
  }
  const events = owner => db.prepare(
    `SELECT ${eventFields} FROM house_events WHERE owner=? ORDER BY id DESC LIMIT 24`
  ).all(owner).map(event)
  function eventsFor(owner, id, { since = 0, before = Infinity, limit = 3, shared = false } = {}) {
    return db.prepare(`SELECT ${eventFields} FROM house_events WHERE owner=? AND at>=? AND at<?
      AND ? IN (SELECT value FROM json_each(participants))
      AND (?=0 OR json_array_length(participants)>1)
      ORDER BY at DESC,id DESC LIMIT ?`).all(owner, since, before, id, Number(shared), limit).map(event)
  }

  return {
    roles, role, avatar, defaultRole,
    addPresets(owner) {
      const added = install(owner, presets)
      if (added.length) changed(owner)
      return added
    },
    moveIn: (owner, card) => saveResident(owner,card),
    edit: (owner,id,card) => saveResident(owner,card,id),
    say, messages, alerts, record, album, events, eventsFor, epoch, changed, version: owner => versions.get(owner),
    residents: owner => db.prepare('SELECT id,name FROM residents WHERE owner=?').all(owner),
    lastFocus(owner, role, before) {
      // Only a completed, unsourced chat turn may separate a follow-up from
      // its evidence. Read the original lookup, never the previous answer.
      const [last, prompt, prior] = db.prepare(`SELECT id, ref, context,
        CASE WHEN sender='user' THEN text END AS text,
        json_extract(evidence,'$[#-1].focus') AS focus,
        json_extract(evidence,'$[#-1].trace.mode') AS mode,
        json_type(evidence,'$[#-2].trace.pieces[0].file') AS sourced
        FROM conversations WHERE owner=? AND role=? AND id<? AND sender<>'notice'
        ORDER BY id DESC LIMIT 3`).all(owner, role, before)
      if (last?.focus) return JSON.parse(last.focus)
      if (!prior?.focus || !prior.sourced || !prompt.text || last.ref !== 'reply:' + prompt.id) return
      const chat = last.context && !last.mode || last.mode === 'no-model'
      if (chat && briefReply(prompt.text)) return JSON.parse(prior.focus)
    },
    lastKeys(owner, id, { immediate = false, ref } = {}) {
      let row
      if (ref) {
        // The client shows all replies, but an IM sees only its own. Strip
        // just the message ID, keeping the sender and optional bot scope.
        const peer = key => key.replace(/:[^:]+(:bot:\d+)?$/, '$1')
        const current = peer(ref)
        row = db.prepare(`SELECT u.ref,a.evidence FROM conversations a
          JOIN conversations u ON u.id=cast(substr(a.ref,7) AS INTEGER)
          WHERE a.owner=? AND a.role=? AND a.channel=? AND a.sender='assistant'
            AND u.owner=a.owner AND u.role=a.role AND u.ref IS NOT NULL AND a.ref='reply:' || u.id
          ORDER BY a.id DESC`).iterate(owner, id, ref.split(':', 1)[0]).find(u => peer(u.ref) === current)
      } else {
        row = db.prepare(`SELECT evidence FROM conversations
          WHERE owner=? AND role=? AND sender='assistant' AND (? OR json_extract(evidence,'$[0].key') IS NOT NULL)
          ORDER BY id DESC LIMIT 1`).get(owner, id, Number(immediate))
      }
      return row ? JSON.parse(row.evidence).map(item => item.key).filter(Boolean) : []
    },
    actedSince(owner, id, start) {
      return !!db.prepare("SELECT 1 FROM house_events WHERE owner=? AND role=? AND kind IN ('routine','tea') AND at>=? LIMIT 1").get(owner, id, start)
    },
    init(owner, { legacy = false } = {}) {
      changed(owner)
      if (legacy) install(owner, legacyPresets)
      else if (!defaultRole(owner)) install(owner, presets)
    },
    history(owner, id) {
      const pairs = db.prepare(`SELECT u.text AS prompt,a.text AS reply,a.evidence
        FROM conversations a JOIN conversations u ON u.id=cast(substr(a.ref,7) AS INTEGER)
        WHERE a.owner=? AND a.role=? AND a.context=1 AND u.owner=a.owner AND u.role=a.role
          AND a.ref='reply:' || u.id ORDER BY a.id DESC LIMIT 4`)
      const history = []
      let budget = 8192
      for (const { prompt, reply, evidence } of pairs.all(owner, id)) {
        budget -= Buffer.byteLength(prompt) + Buffer.byteLength(reply)
        if (budget < 0) break
        history.unshift({ role: 'user', content: prompt },
          { role: 'assistant', content: reply, evidence: JSON.parse(evidence).filter(item => item.key) })
      }
      return history
    },
    clearContext(owner, id) {
      changed(owner)
      epochs.set(JSON.stringify([owner, id]), epoch(owner, id) + 1)
      // A corrected or forgotten fact must not re-enter through an older assistant reply.
      db.prepare('UPDATE conversations SET context=0 WHERE owner=? AND role=? AND context=1').run(owner, id)
    },
  }
}
