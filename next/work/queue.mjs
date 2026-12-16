function job(row) {
  if (!row) return null
  return { ...row, input: JSON.parse(row.input), source: JSON.parse(row.source), result: JSON.parse(row.result) }
}

export function createQueue(db, now = Date.now) {
  db.exec(`
    CREATE TABLE IF NOT EXISTS work_jobs (
      owner TEXT NOT NULL, id TEXT NOT NULL, role TEXT NOT NULL, title TEXT NOT NULL,
      device TEXT NOT NULL, kind TEXT NOT NULL, input TEXT NOT NULL, model TEXT NOT NULL,
      source TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 1, status TEXT NOT NULL DEFAULT 'queued',
      result TEXT, error TEXT, createdAt INTEGER NOT NULL, updatedAt INTEGER NOT NULL, readyAt INTEGER NOT NULL,
      PRIMARY KEY (owner, id)
    );
    CREATE INDEX IF NOT EXISTS work_claim ON work_jobs(owner, device, updatedAt) WHERE status = 'queued';
    CREATE TABLE IF NOT EXISTS work_events (
      seq INTEGER PRIMARY KEY, owner TEXT NOT NULL, jobId TEXT NOT NULL,
      revision INTEGER NOT NULL, status TEXT NOT NULL, at INTEGER NOT NULL
    );
    CREATE INDEX IF NOT EXISTS work_cursor ON work_events(owner, seq);
  `)

  // The event commits with the transition. A heartbeat only changes updatedAt.
  for (const [name, action] of [['created', 'INSERT'], ['transition', 'UPDATE OF status']]) {
    db.exec(`
      CREATE TRIGGER IF NOT EXISTS work_${name} AFTER ${action} ON work_jobs BEGIN
        INSERT INTO work_events(owner, jobId, revision, status, at)
        VALUES (NEW.owner, NEW.id, NEW.revision, NEW.status, NEW.updatedAt);
      END;
    `)
  }

  const find = db.prepare('SELECT * FROM work_jobs WHERE owner = ? AND id = ?')
  const get = (owner, id) => job(find.get(owner, id))
  const insert = db.prepare(`
    INSERT INTO work_jobs(owner, id, role, title, device, kind, input, model, source, createdAt, updatedAt, readyAt)
    VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(owner, id) DO NOTHING RETURNING *
  `)
  const list = db.prepare('SELECT * FROM work_jobs WHERE owner = ? ORDER BY updatedAt DESC, rowid DESC')
  const claim = db.prepare(`
    UPDATE work_jobs SET status = 'running', updatedAt = ?
    WHERE rowid = (
      SELECT rowid FROM work_jobs WHERE owner = ? AND device = ? AND status = 'queued' AND readyAt <= ?
      ORDER BY updatedAt, rowid LIMIT 1
    ) RETURNING *
  `)
  const active = "WHERE owner = ? AND id = ? AND revision = ? AND status = 'running' RETURNING *"
  const heartbeat = db.prepare(`UPDATE work_jobs SET updatedAt = ? ${active}`)
  const finish = db.prepare(`UPDATE work_jobs SET status = ?, result = ?, error = ?, updatedAt = ? ${active}`)
  const cancel = db.prepare(`
    UPDATE work_jobs SET status = 'cancelled', updatedAt = ?
    WHERE owner = ? AND id = ? AND status IN ('queued', 'running') RETURNING *
  `)
  const revise = db.prepare(`
    UPDATE work_jobs SET revision = revision + 1, status = 'queued', result = NULL, error = NULL,
      title = coalesce(?, title), input = coalesce(?, input), device = coalesce(?, device),
      model = coalesce(?, model), readyAt = coalesce(?, readyAt), updatedAt = ?
    WHERE owner = ? AND id = ? RETURNING *
  `)
  const stale = db.prepare(`
    UPDATE work_jobs SET status = 'interrupted', updatedAt = ?
    WHERE status = 'running' AND updatedAt <= ? RETURNING *
  `)
  const events = db.prepare(`
    SELECT seq, jobId, revision, status, at FROM work_events WHERE owner = ? AND seq > ? ORDER BY seq
  `)

  return {
    create(owner, { id, role, title, device, kind, input = null, model = '', source = '', readyAt = 0 }) {
      const at = now()
      const row = insert.get(owner, id, role, title, device, kind, JSON.stringify(input),
        model, JSON.stringify(source), at, at, readyAt)
      return row ? job(row) : get(owner, id)
    },
    get,
    list: owner => list.all(owner).map(job),
    claim: (owner, device) => job(claim.get(now(), owner, device, now())),
    heartbeat: (owner, id, revision) => job(heartbeat.get(now(), owner, id, revision)),
    finish(owner, id, revision, { result = null, error = null }) {
      return job(finish.get(error ? 'failed' : 'done', JSON.stringify(result), error, now(), owner, id, revision))
    },
    cancel: (owner, id) => job(cancel.get(now(), owner, id)),
    revise(owner, id, { title = null, input, device = null, model = null, readyAt = null } = {}) {
      return job(revise.get(title, JSON.stringify(input) ?? null, device, model, readyAt, now(), owner, id))
    },
    stale(maxAgeMs) {
      const at = now()
      return stale.all(at, at - maxAgeMs).map(job)
    },
    events: (owner, after = 0) => events.all(owner, after).map(row => ({ ...row })),
  }
}
