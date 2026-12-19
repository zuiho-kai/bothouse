import { UserError } from '../input.mjs'

// A session binds one member to a private group on this host. History stays in
// the group stream. Ending a session only revokes its outstanding work.
export function createSessions(db, { queue, work, now }) {
  db.exec(`
    CREATE TABLE IF NOT EXISTS hive_sessions (
      owner TEXT NOT NULL, id TEXT NOT NULL, agentId TEXT NOT NULL,
      updatedAt INTEGER NOT NULL, endedAt INTEGER,
      PRIMARY KEY(owner,id), UNIQUE(owner,agentId)
    ) STRICT;
    CREATE TABLE IF NOT EXISTS hive_session_options (
      owner TEXT PRIMARY KEY, idleMinutes INTEGER NOT NULL DEFAULT 0,
      revision INTEGER NOT NULL DEFAULT 1
    ) STRICT;
  `)
  const fields = 'id,agentId,updatedAt,endedAt'
  const find = db.prepare('SELECT ' + fields + ' FROM hive_sessions WHERE owner=? AND id=?')
  const thread = db.prepare('SELECT id FROM hive_sessions WHERE owner=? AND agentId=?')
  const list = db.prepare('SELECT ' + fields + ' FROM hive_sessions WHERE owner=? ORDER BY updatedAt DESC')
  const bind = db.prepare('INSERT INTO hive_sessions(owner,id,agentId,updatedAt) VALUES (?,?,?,?)')
  const touch = db.prepare('UPDATE hive_sessions SET updatedAt=?,endedAt=NULL WHERE owner=? AND id=?')
  const close = db.prepare('UPDATE hive_sessions SET endedAt=? WHERE owner=? AND id=? AND endedAt IS NULL')
  const opened = db.prepare('SELECT owner,id FROM hive_sessions WHERE endedAt IS NULL')
  const options = db.prepare('SELECT idleMinutes,revision FROM hive_session_options WHERE owner=?')
  const update = db.prepare(`INSERT INTO hive_session_options(owner,idleMinutes) VALUES (?,?)
    ON CONFLICT(owner) DO UPDATE SET idleMinutes=excluded.idleMinutes,revision=revision+1`)
  const bump = db.prepare(`INSERT INTO hive_session_options(owner) VALUES (?)
    ON CONFLICT(owner) DO UPDATE SET revision=revision+1`)
  const enabled = db.prepare('SELECT 1 FROM hive_session_options WHERE idleMinutes>0 LIMIT 1')
  const due = db.prepare(`SELECT owner,id FROM hive_sessions JOIN hive_session_options USING(owner)
    WHERE endedAt IS NULL AND idleMinutes>0 AND updatedAt+idleMinutes*60000<=?`)
  let timer

  function describe(owner, session) {
    if (session.endedAt !== null) return { ...session, status:'ended' }
    const jobs = queue.activeGroup(owner,session.id)
    return { ...session, status:jobs.length ? 'running' : 'idle',
      queued:jobs.length>0 && jobs.every(j=>j.status==='queued') }
  }

  function end(owner,id) {
    if (!close.run(now(),owner,id).changes) return
    for (const job of queue.activeGroup(owner,id)) work.cancelGroupJob(owner,job.id)
    bump.run(owner)
  }

  function expire() {
    for (const {owner,id} of due.all(now())) {
      if (!queue.activeGroup(owner,id).length) end(owner,id)
    }
  }

  function refreshTimer() {
    clearInterval(timer)
    if (enabled.get()) {
      expire()
      timer = setInterval(expire,1000)
      timer.unref()
    }
  }

  // Recover before work.start() can claim a leftover request. Only a fresh
  // message may resume a private conversation after shutdown or interruption.
  function interrupt() {
    for (const {owner,id} of opened.all()) {
      if (queue.activeGroup(owner,id).length) end(owner,id)
    }
  }
  interrupt()

  return {
    start:refreshTimer,
    stop() { clearInterval(timer); interrupt() },
    options:owner=>options.get(owner) ?? { idleMinutes:0, revision:0 },
    timeout(owner,idleMinutes) {
      if (!Number.isInteger(idleMinutes) || idleMinutes<0 || idleMinutes>1440)
        throw new UserError('空闲时间应为 0 到 1440 分钟的整数，0 表示关闭')
      update.run(owner,idleMinutes)
      refreshTimer()
      return { idleMinutes }
    },
    list:owner=>list.all(owner).map(s=>describe(owner,s)),
    thread:(owner,agentId)=>thread.get(owner,agentId)?.id,
    get:(owner,id)=>find.get(owner,id),
    view:(owner,id)=>describe(owner,find.get(owner,id)),
    bind(owner,id,agentId) {
      bind.run(owner,id,agentId,now())
      bump.run(owner)
    },
    touch:(owner,id)=>touch.run(now(),owner,id),
    end,
    endAll(owner) {
      const active = list.all(owner).filter(s=>s.endedAt===null)
      for (const {id} of active) end(owner,id)
      return { ended:active.length }
    },
  }
}
