import { randomUUID } from 'node:crypto'
import { field, UserError } from '../input.mjs'
import { createSources, normalize } from './sources.mjs'

// Legacy callers do not name a replacement. Only infer one unambiguous, explicit
// field at the start of the conclusion. Titles and drafts are not evidence.
function focus(topic, text) {
  const value = normalize(text)
  const body = value.startsWith(topic) ? value.slice(topic.length).replace(/^[的:,\s]+/, '') : value
  const fields = body.match(/(?:集合)?(?:地点|时间)|地址|日期|负责人|联系人|电话|编号|票价|费用|预算|人数|端口|域名|链接|入口|会议室|报名方式|代号/g)
  if (fields?.length === 1 && body.startsWith(fields[0])) return fields[0].replace(/^集合/, '')
}

export function createForum(db, now = Date.now) {
  db.exec(`
    CREATE TABLE IF NOT EXISTS forum_posts (
      id TEXT PRIMARY KEY, owner TEXT NOT NULL, title TEXT NOT NULL,
      topic TEXT NOT NULL, topic_key TEXT NOT NULL, text TEXT NOT NULL,
      source TEXT NOT NULL, created_at INTEGER NOT NULL
    ) STRICT;
    CREATE INDEX IF NOT EXISTS forum_topics ON forum_posts(owner, topic_key);
    CREATE TABLE IF NOT EXISTS forum_replies (
      id TEXT PRIMARY KEY, post_id TEXT NOT NULL REFERENCES forum_posts(id),
      kind TEXT NOT NULL, author TEXT, text TEXT NOT NULL,
      source TEXT NOT NULL, created_at INTEGER NOT NULL
    ) STRICT;
    CREATE INDEX IF NOT EXISTS forum_thread ON forum_replies(post_id);
    CREATE TABLE IF NOT EXISTS forum_conclusions (
      post_id TEXT NOT NULL REFERENCES forum_posts(id), revision INTEGER NOT NULL,
      owner TEXT NOT NULL, topic_key TEXT NOT NULL, text TEXT NOT NULL, source TEXT NOT NULL,
      created_at INTEGER NOT NULL, expires_at INTEGER, superseded_at INTEGER,
      PRIMARY KEY(post_id, revision)
    ) STRICT;
    CREATE UNIQUE INDEX IF NOT EXISTS forum_current ON forum_conclusions(owner, topic_key)
      WHERE superseded_at IS NULL;
    -- Retirement and publication are one statement. A failed insert keeps the previous answer.
    CREATE TRIGGER IF NOT EXISTS forum_replace BEFORE INSERT ON forum_conclusions BEGIN
      UPDATE forum_conclusions SET superseded_at = NEW.created_at
        WHERE owner = NEW.owner AND topic_key = NEW.topic_key AND superseded_at IS NULL;
    END;
    -- A reopened, expired post can now replace a different answer.
    CREATE TRIGGER IF NOT EXISTS forum_reopen BEFORE INSERT ON forum_conclusions
    WHEN NEW.revision > 1 BEGIN
      UPDATE forum_conclusions SET superseded_at = NEW.created_at
        WHERE post_id = NEW.post_id AND superseded_at IS NULL AND topic_key <> NEW.topic_key;
    END;
  `)
  const status = `CASE WHEN expires_at <= coalesce(superseded_at, ?) THEN 'expired'
    WHEN superseded_at IS NOT NULL THEN 'superseded' ELSE 'confirmed' END`
  // Assemble only the selected threads, with a single SQLite snapshot for all floors and versions.
  const thread = `
    SELECT id, title, topic, text, source, created_at AS createdAt,
      (SELECT json_group_array(json_object(
        'id', id, 'kind', kind, 'author', json(author), 'text', text, 'source', source, 'createdAt', created_at
      ) ORDER BY rowid) FROM forum_replies WHERE post_id = p.id) AS replies,
      (SELECT json_group_array(json_object(
        'revision', revision, 'text', text, 'source', source, 'createdAt', created_at, 'expiresAt', expires_at,
        'status', ${status}
      ) ORDER BY revision) FROM forum_conclusions WHERE post_id = p.id) AS history
    FROM forum_posts p WHERE owner = ?`
  const one = db.prepare(thread + ' AND id = ?')
  const posts = db.prepare(thread + ' ORDER BY rowid DESC')
  const briefs = db.prepare(`
    SELECT id, title, topic, revision, replyCount, status, text,
      max(createdAt, coalesce(replyAt, 0), coalesce(CASE WHEN status = 'expired' THEN expires_at ELSE confirmedAt END, 0)) AS updatedAt
    FROM (
      SELECT p.id, p.title, p.topic, p.rowid AS seq, p.created_at AS createdAt,
        (SELECT count(*) FROM forum_replies WHERE post_id = p.id) AS replyCount,
        (SELECT created_at FROM forum_replies WHERE post_id = p.id ORDER BY rowid DESC LIMIT 1) AS replyAt,
        coalesce(c.revision, 0) AS revision, c.created_at AS confirmedAt, c.expires_at,
        CASE WHEN c.revision IS NOT NULL THEN ${status} END AS status, substr(c.text, 1, 100) AS text
      FROM forum_posts p LEFT JOIN forum_conclusions c ON c.rowid = (
        SELECT rowid FROM forum_conclusions WHERE post_id = p.id ORDER BY revision DESC LIMIT 1
      ) WHERE p.owner = ?
    ) ORDER BY updatedAt DESC, seq DESC`)
  db.function('forum_normalize', { deterministic: true, directOnly: true }, normalize)
  const search = db.prepare(thread + ` AND (
    instr(forum_normalize(title || char(10) || topic || char(10) || text || char(10) || source), ?)
    OR EXISTS (SELECT 1 FROM forum_replies WHERE post_id = p.id AND instr(forum_normalize(text || char(10) || source), ?))
    OR EXISTS (SELECT 1 FROM forum_conclusions WHERE post_id = p.id AND instr(forum_normalize(text || char(10) || source), ?))
  ) ORDER BY rowid DESC`)
  const active = ` FROM forum_conclusions c JOIN forum_posts p ON p.id = c.post_id
    WHERE c.owner = ? AND c.superseded_at IS NULL AND (c.expires_at IS NULL OR c.expires_at > ?)`
  const current = db.prepare('SELECT revision' + active + ' AND post_id = ?')
  const confirmed = db.prepare('SELECT c.post_id AS id, p.topic, c.text, c.revision, c.created_at AS updatedAt' + active)
  const expired = db.prepare(`SELECT p.topic AS id, p.topic || '.txt' AS file, c.text, c.expires_at AS updatedAt
    FROM forum_conclusions c JOIN forum_posts p ON p.id = c.post_id
    WHERE c.owner = ? AND c.superseded_at IS NULL AND c.expires_at <= ?`)
  const topicMatch = db.prepare(`
    SELECT topic FROM forum_posts WHERE owner = ? AND instr(?, topic_key) ORDER BY length(topic_key) DESC LIMIT 1
  `)
  const publish = db.prepare('INSERT INTO forum_posts VALUES (?, ?, ?, ?, ?, ?, ?, ?)')
  const reply = db.prepare('INSERT INTO forum_replies VALUES (?, ?, ?, ?, ?, ?, ?)')
  const conclude = db.prepare('INSERT INTO forum_conclusions VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL)')
  const expire = db.prepare('UPDATE forum_conclusions SET expires_at = ? WHERE owner = ? AND post_id = ? AND revision = ?')
  const answers = db.prepare('SELECT c.post_id AS id, c.revision, c.text, c.topic_key AS key' + active + ' AND p.topic_key = ?')
  const lookup = createSources()

  // The post key groups a topic. The conclusion key groups versions of one answer,
  // including existing databases where the first answer used the plain topic key.
  function answerKey(owner, topic, id, revision, text, replace, time) {
    const rows = answers.all(owner, time, topic)
    const own = rows.find(row => row.id === id)
    if (own) return own.key
    if (replace != null) {
      const target = rows.find(row => row.id === replace.id && row.revision === replace.revision)
      if (!target) throw new UserError('要替代的结论已改变，请重新打开确认窗口。', 409)
      return target.key
    }
    if (replace === undefined && rows.length) {
      const name = focus(topic, text)
      const fields = rows.map(row => focus(topic, row.text))
      if (!name || fields.includes(undefined) || fields.filter(f => f === name).length > 1)
        throw new UserError('该主题已有结论，请选择并列保留或指定要替代的结论。', 409)
      const match = rows[fields.indexOf(name)]
      if (match) return match.key
    }
    return topic + '\n' + id + ':' + revision
  }

  function decode(row) {
    const replies = JSON.parse(row.replies)
    const history = JSON.parse(row.history)
    const conclusion = history.at(-1) ?? null
    const updatedAt = Math.max(row.createdAt, replies.at(-1)?.createdAt ?? 0,
      conclusion?.status === 'expired' ? conclusion.expiresAt : conclusion?.createdAt ?? 0)
    return { ...row, updatedAt, replies, history, conclusion, revision: conclusion?.revision ?? 0 }
  }

  function get(owner, id) {
    const post = one.get(now(), owner, field(id, '帖子编号', 64))
    if (!post) throw new UserError('找不到这个帖子', 404)
    return decode(post)
  }

  function recent(rows) {
    return rows.map(decode).sort((a, b) => b.updatedAt - a.updatedAt)
  }

  // Only the model adapter can supply an invited resident. The request body
  // cannot choose an author or grant a resident the right to confirm a claim.
  function change(owner, input, author = null) {
    const { op, source = '' } = input
    if (author && op !== 'reply') throw new UserError('受邀角色只能回帖', 403)
    if (typeof source !== 'string' || source.length > 500) throw new UserError('来源请填写 500 字以内的说明')
    const time = now()
    if (op === 'post') {
      const id = randomUUID()
      const title = field(input.title, '标题', 120)
      const topic = field(input.topic, '主题', 64)
      if (/[\p{Cc}]/u.test(title + topic)) throw new UserError('标题和主题请使用单行文字')
      publish.run(id, owner, title, topic, normalize(topic), field(input.text, '正文'), source.trim(), time)
      return get(owner, id)
    }

    const { id, topic, revision, conclusion } = get(owner, input.id)
    if (op === 'reply' || op === 'counterexample') {
      const identity = author && JSON.stringify({ id: author.id, name: author.name })
      reply.run(randomUUID(), id, op, identity, field(input.text, '回帖'), source.trim(), time)
    } else {
      if (!['confirm', 'correct', 'expire'].includes(op)) throw new UserError('未知的论坛操作')
      const valid = conclusion?.status === 'confirmed'
      const stale = input.revision !== undefined && input.revision !== revision
      if (stale || (op === 'confirm' ? valid : !valid))
        throw new UserError('结论状态已改变，请刷新后核对', 409)
      if (op === 'expire') {
        expire.run(time, owner, id, revision)
      } else {
        const { expiresAt = null } = input
        if (expiresAt !== null && (!Number.isSafeInteger(expiresAt) || expiresAt <= time))
          throw new UserError('有效期请选未来的时间')
        const text = field(input.text, '结论', 500)
        const key = answerKey(owner, normalize(topic), id, revision + 1, text, input.replace, time)
        conclude.run(id, revision + 1, owner, key, text, source.trim(), time, expiresAt)
      }
    }
    return get(owner, id)
  }

  return {
    get, change,
    briefs(owner) {
      return briefs.all(now(), owner).map(({ status, text, ...row }) => ({
        ...row, conclusion: status && { status, text },
      }))
    },
    list(owner) {
      return recent(posts.all(now(), owner))
    },
    search(owner, query) {
      const term = normalize(field(query, '关键词', 256))
      return recent(search.all(now(), owner, term, term, term))
    },
    matchTopic(owner, normalizedQuery) {
      return topicMatch.get(owner, normalizedQuery)?.topic
    },
    isCurrent(owner, { postId, revision }) {
      return current.get(owner, now(), postId)?.revision === revision
    },
    // Check the same field, not just the topic. Expired text never becomes evidence.
    async expiredTopic(owner, query) {
      const [hit] = await lookup(query, expired.all(owner, now()).map(row => ({
        ...row, text: row.text.replace(/\s+/g, ' '),
      })))
      return hit?.id
    },
    async evidence(owner, query) {
      // The search corpus contains no titles, drafts, replies or retired versions.
      const docs = confirmed.all(owner, now()).map(row => ({
        ...row, file: row.topic + '.txt', text: row.text.replace(/\s+/g, ' '),
      }))
      const hits = await lookup(query, docs)
      return hits.map(({ id, line, text, updatedAt }) => {
        const { topic, revision } = docs.find(doc => doc.id === id)
        return { source: 'forum', postId: id, revision, file: '论坛 · ' + topic, line, text, updatedAt }
      })
    },
  }
}
