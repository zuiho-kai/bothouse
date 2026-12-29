function job(row) {
  if (!row) return null
  const { delivered, input, source, result, verdict, usage, ...fields } = row
  if (source !== undefined) fields.source = JSON.parse(source)
  if (verdict) fields.verdict = JSON.parse(verdict)
  if (usage) fields.usage = JSON.parse(usage)
  return { ...fields, input: JSON.parse(input), result: JSON.parse(result) }
}

export function createQueue(db, now = Date.now) {
  // Both live and archived versions expose only the task itself, never its IM delivery address.
  const fields = 'id, role, title, device, kind, input, model, revision, status, result, error, createdAt, updatedAt, readyAt'
  db.exec(`
    CREATE TABLE IF NOT EXISTS work_jobs (
      owner TEXT NOT NULL, id TEXT NOT NULL, role TEXT NOT NULL, title TEXT NOT NULL,
      device TEXT NOT NULL, kind TEXT NOT NULL, input TEXT NOT NULL, model TEXT NOT NULL,
      source TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 1, status TEXT NOT NULL DEFAULT 'queued',
      result TEXT, error TEXT, createdAt INTEGER NOT NULL, updatedAt INTEGER NOT NULL, readyAt INTEGER NOT NULL,
      delivered INTEGER NOT NULL DEFAULT 0,
      PRIMARY KEY (owner, id)
    );
    CREATE INDEX IF NOT EXISTS work_claim ON work_jobs(owner, device, updatedAt) WHERE status = 'queued';
    CREATE INDEX IF NOT EXISTS work_recent ON work_jobs(owner, updatedAt);
    CREATE INDEX IF NOT EXISTS work_running ON work_jobs(updatedAt) WHERE status = 'running';
    CREATE INDEX IF NOT EXISTS work_clock ON work_jobs(readyAt, owner) WHERE device = 'clock' AND status = 'queued';
    CREATE TABLE IF NOT EXISTS work_events (
      seq INTEGER PRIMARY KEY, owner TEXT NOT NULL, jobId TEXT NOT NULL,
      revision INTEGER NOT NULL, status TEXT NOT NULL, at INTEGER NOT NULL
    );
    CREATE INDEX IF NOT EXISTS work_cursor ON work_events(owner, seq);
    CREATE TABLE IF NOT EXISTS work_artifacts (
      owner TEXT NOT NULL, groupId TEXT NOT NULL, taskId TEXT NOT NULL, revision INTEGER NOT NULL,
      proof TEXT NOT NULL, PRIMARY KEY(owner,groupId,taskId,revision)
    ) STRICT;
    CREATE TABLE IF NOT EXISTS work_verdicts (
      owner TEXT NOT NULL, id TEXT NOT NULL, revision INTEGER NOT NULL, verdict TEXT NOT NULL,
      PRIMARY KEY(owner,id,revision)
    ) STRICT;
    CREATE TABLE IF NOT EXISTS work_usage (
      owner TEXT NOT NULL, id TEXT NOT NULL, revision INTEGER NOT NULL, usage TEXT NOT NULL,
      PRIMARY KEY(owner,id,revision)
    ) STRICT;
    CREATE TABLE IF NOT EXISTS work_revisions AS SELECT owner, ${fields} FROM work_jobs WHERE 0;
    CREATE UNIQUE INDEX IF NOT EXISTS work_revision ON work_revisions(owner, id, revision);
    CREATE TRIGGER IF NOT EXISTS work_archive BEFORE UPDATE OF revision ON work_jobs
    WHEN NEW.revision <> OLD.revision BEGIN
      INSERT INTO work_revisions(owner, ${fields})
        SELECT owner, ${fields} FROM work_jobs WHERE rowid = OLD.rowid;
    END;
  `)

  // Older databases reconcile once against the inbox's unique receipt references.
  if (!db.prepare("SELECT 1 FROM pragma_table_info('work_jobs') WHERE name = 'delivered'").get()) {
    db.exec('ALTER TABLE work_jobs ADD COLUMN delivered INTEGER NOT NULL DEFAULT 0')
  }
  const pending = "status IN ('done', 'failed', 'interrupted') AND delivered < revision"
  db.exec(`CREATE INDEX IF NOT EXISTS work_pending ON work_jobs(owner, updatedAt) WHERE ${pending}`)

  // The event commits with the transition. A heartbeat only changes updatedAt.
  for (const [name, action] of [['created', 'INSERT'], ['transition', 'UPDATE OF status']]) {
    db.exec(`
      CREATE TRIGGER IF NOT EXISTS work_${name} AFTER ${action} ON work_jobs BEGIN
        INSERT INTO work_events(owner, jobId, revision, status, at)
        VALUES (NEW.owner, NEW.id, NEW.revision, NEW.status, NEW.updatedAt);
      END;
    `)
  }

  // Keep reported usage and decisions attached to the exact archived revision.
  const decisions = 'LEFT JOIN work_verdicts USING(owner,id,revision) LEFT JOIN work_usage USING(owner,id,revision)'
  const recordUsage = db.prepare('INSERT INTO work_usage VALUES (?,?,?,?)')
  const review = db.prepare('INSERT INTO work_verdicts VALUES (?,?,?,?)')
  const find = db.prepare(`SELECT * FROM work_jobs ${decisions} WHERE owner = ? AND id = ?`)
  const get = (owner, id) => job(find.get(owner, id))
  const history = `
    SELECT ${fields}, verdict, usage FROM work_jobs ${decisions} WHERE owner = $owner AND id = $id
    UNION ALL
    SELECT ${fields}, verdict, usage FROM work_revisions ${decisions} WHERE owner = $owner AND id = $id
  `
  const version = db.prepare(`SELECT * FROM (${history}) WHERE revision = $revision`)
  const versions = db.prepare(`${history} ORDER BY revision DESC`)
  const insertSQL = `
    INSERT INTO work_jobs(owner, id, role, title, device, kind, input, model, source, createdAt, updatedAt, readyAt)
    VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(owner, id) DO NOTHING`
  const insert = db.prepare(insertSQL + ' RETURNING *')
  const enqueue = db.prepare(insertSQL)
  const list = db.prepare(`SELECT * FROM work_jobs ${decisions} WHERE owner = ? ORDER BY updatedAt DESC, work_jobs.rowid DESC LIMIT ?`)
  // Group attempts share the scheduler, but never count toward personal task limits.
  const personal = "json_extract(source,'$.hive') IS NULL"
  const personalList = db.prepare(`SELECT * FROM work_jobs ${decisions} WHERE owner = ? AND ${personal}
    ORDER BY updatedAt DESC, work_jobs.rowid DESC LIMIT ?`)
  // A split brief is one request. Until the lead receives it, keep one
  // placeholder for the whole goal without exposing an interim draft.
  const resultTargets = db.prepare(`SELECT id, kind, role, source, status, owner, device, model,
      coalesce(json_extract(source,'$.group.goal'),title) AS title FROM work_jobs AS task
    WHERE owner = ? AND role = ? AND ${personal}
      AND kind <> 'reminder' AND json_extract(source,'$.round') IS NULL
      AND (json_extract(source,'$.group') IS NULL OR (
        id = json_extract(source,'$.group.ids[0]') AND NOT EXISTS (
          SELECT 1 FROM work_jobs AS lead WHERE lead.owner = task.owner
            AND lead.id = json_extract(task.source,'$.group.summaryId'))))
    ORDER BY updatedAt DESC, rowid DESC`)
  const targets = db.prepare(`
    SELECT id, kind, title FROM work_jobs WHERE owner = $owner AND role = $role
      AND ${personal}
      AND status IN ('queued', 'running') AND ($kind IS NULL OR kind = $kind)
      AND ($label = '' OR json_extract(input,'$.text') = $label OR title = $label)
    ORDER BY updatedAt DESC, rowid DESC LIMIT 6
  `)
  const prefixIds = db.prepare(`SELECT id FROM work_jobs WHERE owner = ? AND id >= ? AND ${personal} ORDER BY id LIMIT 2`)
  const due = db.prepare(`
    SELECT DISTINCT owner FROM work_jobs INDEXED BY work_clock
    WHERE device = 'clock' AND status = 'queued' AND readyAt <= ?
  `)
  const receipt = db.prepare(`
    SELECT * FROM work_jobs WHERE owner = ? AND ${pending} ORDER BY updatedAt, rowid LIMIT 1
  `)
  const delivered = db.prepare('UPDATE work_jobs SET delivered = revision WHERE owner = ? AND id = ? AND revision = ?')
  const waiting = db.prepare(`SELECT * FROM work_jobs WHERE status = 'queued'
    AND device NOT IN ('clock', 'local') AND updatedAt <= ?`)
  const claim = db.prepare(`
    UPDATE work_jobs SET status = 'running', updatedAt = ?
    WHERE rowid = (
      SELECT rowid FROM work_jobs WHERE owner = ? AND device = ? AND status = 'queued' AND readyAt <= ?
      ORDER BY updatedAt, rowid LIMIT 1
    ) RETURNING *
  `)
  // A native worker acknowledges one particular revision, not the head of its device queue.
  const claimVersion = db.prepare(`UPDATE work_jobs SET status = 'running', updatedAt = ?
    WHERE owner = ? AND id = ? AND revision = ? AND status = 'queued' AND readyAt <= ?`)
  const active = "WHERE owner = ? AND id = ? AND revision = ? AND status = 'running' RETURNING *"
  const heartbeat = db.prepare(`UPDATE work_jobs SET updatedAt = ? ${active}`)
  const finish = db.prepare(`UPDATE work_jobs SET status = ?, result = ?, error = ?, updatedAt = ? ${active}`)
  const saveProof = db.prepare('INSERT OR REPLACE INTO work_artifacts VALUES (?,?,?,?,?)')
  const proof = db.prepare('SELECT proof FROM work_artifacts WHERE owner=? AND groupId=? AND taskId=? AND revision=?')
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
  const cursor = db.prepare('SELECT max(seq) AS seq FROM work_events WHERE owner = ?')
  const pickup = db.prepare('SELECT at FROM work_events WHERE owner=? AND jobId=? AND revision=? ' +
    "AND status='running' ORDER BY seq DESC LIMIT 1")
  const activeGroup = db.prepare(`SELECT * FROM work_jobs
    WHERE owner=? AND status IN ('queued','running') AND json_extract(source,'$.hive.group')=?`)
  // Count submitted attempts, including cancelled and failed ones. Reopening
  // the service must not reset a budget or count a queued job twice.
  const attempts = db.prepare("SELECT count(*) AS n FROM work_jobs WHERE owner=? AND json_extract(source,'$.hive.group')=?")
  const measured = db.prepare(`SELECT json_extract(source,'$.hive.agent') AS agent,
      json_extract(source,'$.hive.revision') AS revision, usage
    FROM work_jobs JOIN work_usage USING(owner,id,revision)
    WHERE owner=? AND json_extract(source,'$.hive.group')=? ORDER BY work_jobs.rowid`)

  return {
    create(owner, { id, role, title, device, kind, input = null, model = '', source = '', readyAt = 0, binding }) {
      if (binding) source = { ...source, binding }
      const at = now()
      const row = insert.get(owner, id, role, title, device, kind, JSON.stringify(input),
        model, JSON.stringify(source), at, at, readyAt)
      return row ? job(row) : get(owner, id)
    },
    get,
    evaluate(owner,id,revision,status,note) {
      const verdict = {status,note,at:now()}
      review.run(owner,id,revision,JSON.stringify(verdict))
      return {id,revision,verdict}
    },
    activeGroup: (owner, id) => activeGroup.all(owner, id).map(job),
    attempts: (owner, id) => attempts.get(owner,id).n,
    recordUsage: ({owner,id,revision},usage) => recordUsage.run(owner,id,revision,JSON.stringify(usage)),
    groupUsage: (owner,id) => measured.all(owner,id).map(({usage,...row})=>({...row,...JSON.parse(usage)})),
    getRevision: (owner, id, revision) => job(version.get({ owner, id, revision })),
    listRevisions: (owner, id) => versions.all({ owner, id }).map(job),
    createBatch(owner, requests) {
      db.exec('BEGIN')
      try {
        const jobs = requests.map(request => this.create(owner, request))
        db.exec('COMMIT')
        return jobs
      } catch (error) {
        db.exec('ROLLBACK')
        throw error
      }
    },
    list: (owner, limit = -1) => list.all(owner, limit).map(job),
    personalList: (owner, limit = -1) => personalList.all(owner, limit).map(job),
    *resultTargets(owner, role) {
      for (const row of resultTargets.iterate(owner, role)) yield { ...row, source:JSON.parse(row.source) }
    },
    activeTargets: (owner, role, kind, label = '') => targets.all({ owner, role, kind, label }),
    findByPrefix(owner, prefix) {
      // Literal prefix matches are contiguous in the (owner, id) index.
      const [first, second] = prefixIds.all(owner, prefix)
      if (!first?.id.startsWith(prefix) || second?.id.startsWith(prefix)) return null
      return get(owner, first.id)
    },
    dueOwners: () => due.all(now()).map(row => row.owner),
    unclaimed: age => waiting.all(now() - age).map(job),
    nextReceipt: owner => job(receipt.get(owner)),
    markDelivered: ({ owner, id, revision }) => delivered.run(owner, id, revision),
    claim: (owner, device) => job(claim.get(now(), owner, device, now())),
    // Native runs only need the claim decision. Keep both transitions and
    // their events without serializing and reading the job back twice.
    enqueueNative(owner, id, kind, title, model, source = '') {
      const at = now()
      return enqueue.run(owner, id, '', title, 'native', kind, 'null', model, JSON.stringify(source), at, at, 0).changes === 1
    },
    claimVersion(owner, id, revision) {
      const at = now()
      return claimVersion.run(at, owner, id, revision, at).changes === 1
    },
    claimedAt: ({owner,id,revision}) => pickup.get(owner,id,revision)?.at,
    heartbeat: (owner, id, revision) => job(heartbeat.get(now(), owner, id, revision)),
    artifact(owner, groupId, taskId, revision) {
      const record = proof.get(owner,groupId,taskId,revision)
      return record ? JSON.parse(record.proof) : null
    },
    finish(owner, id, revision, { result = null, error = null, artifact, usage, stopped }) {
      const status = stopped === 'interrupted' || stopped === 'cancelled' ? stopped : error ? 'failed' : 'done'
      const save = () => job(finish.get(status, JSON.stringify(result), error, now(), owner, id, revision))
      if (!usage && (!artifact || error)) return save()
      // A stale or cancelled attempt can never publish evidence for another
      // revision. Commit the successful receipt before releasing dependants.
      db.exec('BEGIN')
      try {
        const saved = save()
        if (saved && usage) recordUsage.run(owner,id,revision,JSON.stringify(usage))
        if (saved && artifact && !error) {
          const h = saved.source.hive
          saveProof.run(owner,h.group,h.task,h.revision,JSON.stringify(artifact))
        }
        db.exec('COMMIT')
        return saved
      } catch (error) {
        db.exec('ROLLBACK')
        throw error
      }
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
    cursor: owner => cursor.get(owner).seq ?? 0,
  }
}
