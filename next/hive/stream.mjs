import { randomUUID } from 'node:crypto'
import { isDeepStrictEqual } from 'node:util'
import { field, UserError } from '../input.mjs'
import { project } from './reducer.mjs'

// seq belongs to one replica's outgoing stream. It is never used to arbitrate a group.
// A forwarded group event keeps its original Lamport clock, author and parent IDs.
const name = value => field(value, '流标识', 256)
const conflict = () => { throw new UserError('流纪元或续读位置不一致，请核对备份后再同步', 409) }
const invalid = () => { throw new UserError('流帧不完整或数据格式错误') }
const position = seq => Number.isSafeInteger(seq) && seq >= 0
const pageBytes = 300_000 // Leave room for the envelope inside the HTTP request limit.

export function createStreams(db, { now = Date.now, authenticated, isSession } = {}) {
  db.exec(`
    CREATE TABLE IF NOT EXISTS hive_nodes (
      owner TEXT PRIMARY KEY, node TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 0
    );
    CREATE TABLE IF NOT EXISTS hive_logs (
      owner TEXT, kind TEXT, stream TEXT, writer TEXT NOT NULL, epoch TEXT NOT NULL, seq INTEGER DEFAULT 0, compacted INTEGER DEFAULT 0,
      PRIMARY KEY (owner,kind,stream)
    );
    CREATE TABLE IF NOT EXISTS hive_records (
      owner TEXT, kind TEXT, stream TEXT, seq INTEGER, tip TEXT NOT NULL,
      id TEXT, clock INTEGER, node TEXT, slot TEXT, body TEXT,
      PRIMARY KEY (owner,kind,stream,seq), UNIQUE (owner,kind,stream,id)
    );
    CREATE UNIQUE INDEX IF NOT EXISTS hive_order ON hive_records(owner,kind,stream,clock,node)
      WHERE kind='group';
    CREATE TABLE IF NOT EXISTS hive_offsets (
      owner TEXT, kind TEXT, stream TEXT, peer TEXT, epoch TEXT, seq INTEGER, tip TEXT,
      PRIMARY KEY (owner,kind,stream,peer)
    );
    CREATE TABLE IF NOT EXISTS hive_mirrors (
      owner TEXT, id TEXT, source TEXT NOT NULL, PRIMARY KEY (owner,id)
    ) STRICT;
  `)
  const query = sql => db.prepare(sql)
  const scope = 'owner=? AND kind=? AND stream=?'
  const member = query('SELECT node,revision FROM hive_nodes WHERE owner=?')
  const register = query('INSERT OR IGNORE INTO hive_nodes(owner,node) VALUES(?,?)')
  const changed = query('UPDATE hive_nodes SET revision=revision+1 WHERE owner=?')
  const log = query('SELECT writer,epoch,seq,compacted FROM hive_logs WHERE ' + scope)
  const open = query('INSERT INTO hive_logs(owner,kind,stream,writer,epoch) VALUES(?,?,?,?,?)')
  const advance = query('UPDATE hive_logs SET seq=? WHERE ' + scope)
  const byId = query('SELECT body FROM hive_records WHERE ' + scope + ' AND id=?')
  const atSeq = query('SELECT tip FROM hive_records WHERE ' + scope + ' AND seq=?')
  const insert = query('INSERT INTO hive_records VALUES(?,?,?,?,?,?,?,?,?,?)')
  const offset = query('SELECT epoch,seq,tip FROM hive_offsets WHERE ' + scope + ' AND peer=?')
  const checkpoint = query('INSERT OR REPLACE INTO hive_offsets VALUES(?,?,?,?,?,?,?)')
  const mirror = query('SELECT source FROM hive_mirrors WHERE owner=? AND id=?')
  const bind = query('INSERT OR IGNORE INTO hive_mirrors VALUES (?,?,?)')
  const isMirror = (owner,id) => !!mirror.get(owner,id)
  const visible = 'SELECT body FROM hive_records WHERE ' + scope + ' AND body IS NOT NULL'
  const local = query(visible + ' ORDER BY seq')
  const group = query(visible + ' ORDER BY clock,node')
  const outgoing = query('SELECT seq,tip,body FROM hive_records WHERE ' + scope +
    ' AND seq>? AND body IS NOT NULL ORDER BY seq')
  const names = query('SELECT stream FROM hive_logs WHERE owner=? AND kind=? ORDER BY stream')
  const list = (owner,kind) => names.all(owner,kind).map(row => row.stream)
  function node(owner) {
    const found = member.get(owner)
    if (found) return found.node
    register.run(owner, randomUUID())
    return member.get(owner).node
  }

  // The data and receiver's checkpoint must survive or roll back together.
  function commit(write) {
    db.exec('SAVEPOINT hive_write')
    try {
      const value = write()
      db.exec('RELEASE hive_write')
      return value
    } catch (error) {
      db.exec('ROLLBACK TO hive_write; RELEASE hive_write')
      throw error
    }
  }

  function read(owner,kind,id) {
    const args = [owner,kind,id]
    if (kind !== 'group') return local.all(...args).map(row => JSON.parse(row.body))
    const seen = new Set()
    const records = []
    for (const row of group.iterate(...args)) {
      const event = JSON.parse(row.body)
      // Out-of-order descendants stay durable but invisible until all ancestors arrive.
      if (!event.parents.every(parent => seen.has(parent))) continue
      seen.add(event.id)
      records.push(event)
    }
    return records
  }

  function save(args, event, seq, tip = randomUUID()) {
    const body = JSON.stringify(event)
    if (Buffer.byteLength(body) > pageBytes) throw new UserError('单条流记录过长', 413)
    insert.run(...args, seq, tip, event.id, event.clock ?? null, event.node, event.key ?? null, body)
    advance.run(seq, ...args)
    changed.run(args[0])
    return JSON.parse(body)
  }

  // A local append joins every visible branch, so its own ID is the only
  // remaining parent. After a merge or another writer, rebuild from the log.
  const heads = new Map()
  function frontier(args,stream) {
    if (!stream) return { clock:0,parents:[] }
    const last = heads.get(stream.epoch)
    if (last && last.tip === atSeq.get(...args,stream.seq)?.tip)
      return { clock:last.clock,parents:[last.id] }
    const parents = new Set()
    const prior = read(...args)
    for (const item of prior) {
      for (const parent of item.parents) parents.delete(parent)
      parents.add(item.id)
    }
    return { clock:prior.at(-1)?.clock ?? 0,parents:[...parents] }
  }

  function add(args, event, imported = false) {
    const [owner,kind] = args
    const existing = byId.get(...args,event.id)
    if (existing) {
      const stored = JSON.parse(existing.body)
      if (!stored || (imported && !isDeepStrictEqual(stored,event))) conflict()
      return stored
    }
    const writer = node(owner)
    const stream = log.get(...args)
    const epoch = stream?.epoch ?? randomUUID()
    if (!stream) open.run(...args, writer, epoch)
    else if (stream.writer !== writer) throw new UserError('只允许原写入者追加到这条流', 409)
    if (kind === 'group') {
      if (!imported) {
        const head = frontier(args,stream)
        event.clock = head.clock + 1
        event.parents = head.parents
      }
      if (!position(event.clock) || !event.clock || !Array.isArray(event.parents) ||
          !event.parents.every(p => typeof p === 'string' && p !== event.id)) invalid()
    }
    const tip = randomUUID()
    const stored = save(args,event,(stream?.seq ?? 0)+1,tip)
    if (kind === 'group' && !imported) heads.set(epoch,{tip,id:event.id,clock:event.clock})
    return stored
  }

  function append(owner,kind,id,event) {
    const args = [owner,name(kind),name(id)]
    return commit(() => add(args, {
      ...event, id: name(event.id ?? randomUUID()), type: name(event.type),
      node: kind === 'group' && event.node ? name(event.node) : node(owner),
      at: event.at ?? now(),
    }))
  }

  function merge(owner,id,events) {
    const args = [owner,'group',name(id)]
    return commit(() => events.map(event => {
      name(event?.id)
      name(event.type)
      name(event.node)
      return add(args,event,true)
    }))
  }

  // Only the payload is compacted. Retain the tiny position proof so a disconnected
  // reader can still prove the exact prefix it saw, even if that value was replaced.
  function compact(owner,kind,id,through) {
    if (kind === 'group') throw new UserError('群事件保留所有因果记录，不能压实')
    const args = [owner,kind,id]
    return commit(() => {
      const throughSeq = through ?? log.get(...args)?.seq ?? 0
      const result = query(`UPDATE hive_records SET body=NULL,slot=NULL WHERE ${scope}
        AND seq<=? AND slot IS NOT NULL AND seq NOT IN
          (SELECT max(seq) FROM hive_records WHERE ${scope} AND seq<=? AND slot IS NOT NULL GROUP BY slot)`)
        .run(...args,throughSeq,...args,throughSeq)
      if (result.changes) {
        query('UPDATE hive_logs SET compacted=? WHERE ' + scope).run(throughSeq,...args)
        changed.run(owner)
      }
      return result.changes
    })
  }

  function frames(owner,kind,id,cursor,through) {
    const args = [owner,name(kind),name(id)]
    const stream = log.get(...args)
    if (!stream) throw new UserError('没有这条流',404)
    const { epoch, writer } = stream
    const limit = through ?? stream.seq
    const after = cursor?.seq ?? 0
    if (cursor && (cursor.epoch !== epoch || !position(after) || after > limit ||
        (after && atSeq.get(...args,after)?.tip !== cursor.tip))) conflict()
    const data = []
    let bytes = 0
    for (const {seq,tip,body} of outgoing.iterate(...args,after)) {
      if (seq > limit) break
      bytes += Buffer.byteLength(body)+100
      if (data.length && bytes > pageBytes) break
      data.push({ type:'data',seq,tip,event:JSON.parse(body) })
    }
    const seq = data.at(-1)?.seq ?? after
    const tip = data.at(-1)?.tip ?? cursor?.tip ?? ''
    const more = seq < limit
    return {
      frames: [
        { type:'node',node:writer },
        { type:'open',kind,id,epoch,after,compacted:stream.compacted,tip:cursor?.tip ?? '' },
        ...data, { type:'close',seq,tip,count:data.length },
      ],
      cursor: { epoch,seq,tip }, more,
    }
  }

  function receive(owner, packet, expectedKind, expectedId) {
    if (!Array.isArray(packet)) invalid()
    const peer = packet.find(f => f?.type === 'node')
    const start = packet.find(f => f?.type === 'open')
    const end = packet.find(f => f?.type === 'close')
    const rows = packet.filter(f => f?.type === 'data').sort((a,b) => a.seq-b.seq)
    if (!peer || !start || !end || packet.length !== rows.length+3 || rows.length !== end.count) invalid()
    const writer = name(peer.node)
    const {kind,id,epoch,after} = start
    const args = [owner,name(kind),name(id)]
    if (expectedKind && (expectedKind !== kind || expectedId !== id)) invalid()
    name(epoch)
    if (!position(after) || !position(end.seq) || end.seq < after) invalid()
    const cursor = { epoch,seq:end.seq,tip:end.tip }
    return commit(() => {
      const prior = offset.get(...args,writer)
      if (prior && (prior.epoch !== epoch || end.seq < prior.seq ||
          (end.seq === prior.seq && end.tip !== prior.tip))) conflict()
      if (after && (!prior || after > prior.seq || (after === prior.seq && start.tip !== prior.tip))) conflict()
      if (kind !== 'group') {
        node(owner)
        const stream = log.get(...args)
        if (!stream) open.run(...args,writer,epoch)
        else if (stream.writer !== writer || stream.epoch !== epoch) conflict()
      }
      let last = after
      for (const {seq,tip,event} of rows) {
        if (!position(seq) || seq <= last || (kind === 'group' && seq !== last+1)) invalid()
        last = seq
        name(tip)
        name(event?.id)
        name(event.type)
        name(event.node)
        if (kind === 'group') add(args,event,true)
        else {
          if (event.node !== writer) conflict()
          if (seq > (prior?.seq ?? 0)) save(args,event,seq,tip)
          else if (atSeq.get(...args,seq)?.tip !== tip) conflict()
        }
      }
      if (end.seq !== last || end.tip !== (rows.at(-1)?.tip ?? start.tip)) invalid()
      if (kind !== 'group' && start.compacted) compact(...args, Math.min(last,start.compacted))
      checkpoint.run(...args,writer,epoch,end.seq,end.tip)
      return { acks:[{type:'ack',kind,id,...cursor}],cursor }
    })
  }

  function checkPublic(event) {
    if (event.private || event.type === 'block' || event.type === 'decide')
      throw new UserError('群内有私信、待决定事项或私密决定，不能同步整个群。', 403)
    if (event.type === 'create' && (!Array.isArray(event.members) || event.members.length < 2))
      throw new UserError('单人会话不能同步，请选择有多位成员的群。', 403)
  }

  // Share a snapshot of one explicitly selected group. Do not upload even the
  // first page when a later page contains a private message. Paths stay local.
  async function exchange(owner, { url, token, ids }) {
    if (!Array.isArray(ids) || ids.length !== 1) throw new UserError('请明确选择一个要同步的群。')
    const id = name(ids[0])
    if (isSession(owner,id) || isMirror(owner,id)) throw new UserError('不能同步单人会话或转发镜像。', 403)
    const args = [owner,'group',id]
    const stream = log.get(...args)
    if (!stream) throw new UserError('找不到这个群',404)
    for (const record of local.iterate(...args)) checkPublic(JSON.parse(record.body))
    const target = URL.parse(url)
    if (!target || target.protocol !== 'http:' || !['127.0.0.1','localhost'].includes(target.hostname) ||
        !target.port || target.username || target.password || target.pathname !== '/' || target.search || target.hash)
      throw new UserError('只支持本机地址，请填写 http://127.0.0.1:端口。')
    target.hostname = '127.0.0.1'
    const call = peerRequest({ url: target, token: field(token,'对端个人访问码',256) })
    const source = node(owner)
    const remote = body => call({ ...body, owner, source, id })
    const peer = await remote({ op:'position' })
    if (peer.owner !== owner || !peer.node || peer.node === source) conflict()
    const snapshot = ({cursor}) => {
      const page = frames(...args,cursor,stream.seq)
      for (const frame of page.frames) {
        if (frame.event?.workspace) frame.event.workspace = ''
      }
      return page
    }
    const sent = await copy(id, snapshot, remote, peer.cursor)
    return { sent, received:0 }
  }

  function mirrorSync(owner, body) {
    if (!authenticated(owner)) throw new UserError('同步前请在两端设置个人访问码并登录。',403)
    if (body.op === 'exchange') return exchange(owner,body)
    if (!['position','receive'].includes(body.op)) throw new UserError('请在原节点明确选择一个群发起同步。',403)
    if (owner !== body.owner) throw new UserError('两端必须登录同一账号。',403)
    const id = name(body.id), source = name(body.source)
    const args = [owner,'group',id]
    const bound = mirror.get(owner,id)?.source
    if (source === node(owner) || isSession(owner,id) || (bound ? source !== bound : log.get(...args)))
      throw new UserError('不能同步到本节点、已有群或其他节点的镜像。',409)
    if (body.op === 'position') return { owner, node:node(owner), cursor:offset.get(...args,source) }
    const packet = body.frames
    if (!Array.isArray(packet) || packet[0]?.node !== source) invalid()
    for (const row of packet) {
      if (row?.type !== 'data') continue
      if (!row.event || row.event.workspace) invalid()
      checkPublic(row.event)
    }
    return commit(() => {
      const ack = receive(owner,packet,'group',id)
      const events = read(...args)
      if (events[0]?.type !== 'create' || events.length !== ack.cursor.seq) invalid()
      // A malformed dependency must not leave a broken projection in the account.
      try { project(id,events) } catch { invalid() }
      bind.run(owner,id,source)
      return ack
    })
  }

  // Only the standalone protocol adapter exposes unrestricted list/frames.
  // The product uses the authenticated, one-way mirror endpoint above.
  function sync(owner,body) {
    const {op,kind,id,frames:packet,cursor,node:peer} = body
    if (kind !== 'group') throw new UserError('仅支持同步群记录')
    if (authenticated) return mirrorSync(owner,body)
    if (op === 'list') {
      const ids = list(owner,kind)
      const cursors = peer ? Object.fromEntries(ids.map(id => [id,offset.get(owner,kind,id,peer)])) : {}
      return { ids,node:node(owner),cursors }
    }
    if (op === 'frames') return frames(owner,kind,id,cursor)
    if (op === 'receive') return receive(owner,packet,kind,name(id))
    throw new UserError('未知流操作')
  }

  return {
    node, list, read, append, merge, compact, frames, receive, sync, isMirror,
    cursor: owner => member.get(owner)?.revision ?? 0,
  }
}

function peerRequest({ url, token, fetchImpl = fetch, signal }) {
  const endpoint = new URL('/api/sync',url)
  return async body => {
    let response
    try {
      response = await fetchImpl(endpoint, {
        method:'POST', redirect:'error', signal:signal ?? AbortSignal.timeout(8000),
        headers:{ 'Content-Type':'application/json', Authorization:'Bearer '+token },
        body:JSON.stringify({kind:'group',...body}),
      })
      if (response.ok) return await response.json()
      await response.body?.cancel()
    } catch {
      if (signal?.aborted) throw signal.reason
      throw new UserError('无法连接对端小屋，请检查地址和服务状态。恢复连接后可再次同步。',502)
    }
    if (response.status === 403) throw new UserError('请确认两端为同一账号，且均已设置个人访问码。',403)
    if (response.status === 409) throw new UserError('目标群或续读位置不匹配，请核对同步节点和备份。',409)
    throw new UserError('群同步失败（HTTP ' + response.status + '）',response.status)
  }
}

async function copy(id,from,to,cursor) {
  let records = 0
  for (;;) {
    const page = await from({op:'frames',id,cursor})
    if (page.frames.length === 3 && cursor) return records
    const {acks} = await to({op:'receive',id,frames:page.frames})
    const ack = acks?.[0]
    if (ack?.type !== 'ack' || ack.kind !== 'group' || ack.id !== id || ack.epoch !== page.cursor.epoch ||
        ack.seq !== page.cursor.seq || ack.tip !== page.cursor.tip) conflict()
    records += page.frames.length - 3
    cursor = page.cursor
    if (!page.more) return records
  }
}

// Each peer supplies its durable receive position. Only advance on its matching ack.
// Pull after pushing so the remote cursor also accounts for the echoed event IDs.
export async function syncGroups(streams, owner, { url,token,fetchImpl = fetch,ids,signal }) {
  const remote = peerRequest({url,token,fetchImpl,signal})
  const local = body => streams.sync(owner,{kind:'group',...body})
  const peer = await remote({op:'list',node:streams.node(owner)})
  const here = local({op:'list',node:peer.node})
  let sent = 0, received = 0
  const selected = new Set(ids ?? [...here.ids,...peer.ids])
  for (const id of selected) {
    if (here.ids.includes(id)) sent += await copy(id,local,remote,peer.cursors[id])
    if (peer.ids.includes(id)) received += await copy(id,remote,local,here.cursors[id])
  }
  return { sent,received }
}
