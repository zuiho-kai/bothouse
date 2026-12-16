import { randomUUID } from 'node:crypto'
import { field, UserError } from './input.mjs'

const residents = [
  { id: 'xia', name: '小夏', avatar: '/art/xia.svg', description: '热爱摄影和手帐，说话明快，办事喜欢给你看结果。', hobby: '整理相册' },
  { id: 'yu', name: '小雨', avatar: '/art/yu.svg', description: '喜欢读书和泡茶，说话轻柔，擅长记住生活里的细节。', hobby: '翻阅绘本' },
]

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
    CREATE INDEX IF NOT EXISTS chat_history ON conversations(owner,role,id) WHERE context=1;
    CREATE TABLE IF NOT EXISTS house_events (
      id INTEGER PRIMARY KEY, owner TEXT NOT NULL, role TEXT NOT NULL,
      kind TEXT NOT NULL, text TEXT NOT NULL, at INTEGER NOT NULL
    );
    CREATE INDEX IF NOT EXISTS recent_events ON house_events(owner,id);
  `)

  const add = db.prepare('INSERT INTO residents VALUES (?,?,?,?,?,?)')
  const roles = owner => db.prepare(
    'SELECT id,name,description,avatar,hobby FROM residents WHERE owner=? ORDER BY rowid'
  ).all(owner)
  function role(owner, id) {
    const actor = db.prepare('SELECT id,name,description,hobby FROM residents WHERE owner=? AND id=?').get(owner, id)
    if (!actor) throw new UserError('没有找到这位住户', 404)
    return actor
  }
  function moveIn(owner, card) {
    const name = field(card.name, '角色名', 24)
    if (db.prepare('SELECT 1 FROM residents WHERE owner=? AND name=?').get(owner, name))
      throw new UserError('已经有同名的住户了')
    const id = randomUUID()
    const avatar = card.avatar || '/art/yu.svg'
    if (!/^data:image\/(png|jpeg|webp);base64,[A-Za-z0-9+/]+=*$/.test(avatar) &&
        !['/art/yu.svg', '/art/xia.svg'].includes(avatar)) throw new UserError('头像请用 PNG、JPEG 或 WebP')
    if (avatar.length > 300000) throw new UserError('头像过大，请先缩小图片')
    add.run(owner, id, name, field(card.description, '角色设定', 3000), avatar, field(card.hobby || '在窗边休息', '日常活动', 24))
    record(owner, id, 'arrival', name + ' 搬进了小屋。')
    return role(owner, id)
  }

  function say(owner, id, from, text, { channel = 'web', ref = null, context = false, evidence = [] } = {}) {
    const row = db.prepare(`
      INSERT INTO conversations(owner,role,sender,text,at,channel,context,ref,evidence)
      VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT(owner,ref) DO NOTHING RETURNING id
    `).get(owner, id, from, text, now(), channel, Number(context), ref, JSON.stringify(evidence))
    if (row) changed(owner)
    return row?.id
  }
  const byRole = db.prepare(`SELECT id,role,sender AS "from",text,at,channel,evidence FROM conversations
    WHERE owner=? AND role=? ORDER BY id DESC LIMIT 50`)
  function messages(owner) {
    return db.prepare('SELECT id FROM residents WHERE owner=?').all(owner)
      .flatMap(({ id }) => byRole.all(owner, id))
      .map(row => ({ ...row, evidence: JSON.parse(row.evidence) })).sort((a, b) => a.id - b.id)
  }

  function record(owner, id, kind, text) {
    changed(owner)
    return db.prepare(`INSERT INTO house_events(owner,role,kind,text,at)
      VALUES(?,?,?,?,?) RETURNING id,role,kind,text,at`).get(owner, id, kind, text, now())
  }
  const events = owner => db.prepare(
    'SELECT id,role,kind,text,at FROM house_events WHERE owner=? ORDER BY id DESC LIMIT 24'
  ).all(owner)

  return {
    roles, role, moveIn, say, messages, record, events, epoch, version: owner => versions.get(owner),
    residents: owner => db.prepare('SELECT id,name FROM residents WHERE owner=?').all(owner),
    actedSince(owner, id, start) {
      return !!db.prepare("SELECT 1 FROM house_events WHERE owner=? AND role=? AND kind IN ('routine','tea') AND at>=? LIMIT 1").get(owner, id, start)
    },
    init(owner) {
      changed(owner)
      if (roles(owner).length) return
      for (const r of residents) add.run(owner, r.id, r.name, r.description, r.avatar, r.hobby)
      record(owner, 'xia', 'album', '小夏和小雨在窗边一起翻开了第一本相册。')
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
          { role: 'assistant', content: reply, evidence: JSON.parse(evidence) })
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
