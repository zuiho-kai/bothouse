import { randomUUID } from 'node:crypto'
import { field, UserError } from '../input.mjs'
import { createSources, normalize } from './sources.mjs'

const fieldPattern = /(?:集合)?(?:地点|时间)|地址|日期|负责人|联系人|电话|编号|票价|费用|预算|人数|端口|域名|链接|入口|会议室|报名方式|代号/

// Only an explicit field at the start of a confirmed answer identifies it.
// Titles, drafts and replies never supply a field or a value.
function answerBody(topic, text) {
  const value = normalize(text)
  return value.startsWith(topic) ? value.slice(topic.length).replace(/^[的:,\s]+/, '') : value
}

function labelled(topic, text) {
  const body = answerBody(topic, text)
  const field = body.match(fieldPattern)
  if (field?.index !== 0) return
  const rest = body.slice(field[0].length)
  if (!fieldPattern.test(rest)) return { name: field[0], value: rest.replace(/^[\s:是在]+|[。.!？?\s]+$/g, '') }
}

// An explicit "label: value" or "label 是 value" also works outside the
// predefined fields. Use it for retrieval only, never to replace a post.
function searchLabel(topic, text) {
  const body = answerBody(topic, text)
  const pair = body.match(/^(\p{L}[\p{L} _-]{1,31}?)\s*[是:=]\s*(.+)$/su)
  if (pair && !fieldPattern.test(pair[2]) && !/[,;。!?\n]\s*\S/.test(pair[2])) return pair[1]
  // An ambiguous field stops inheritance. Only a missing label can look back.
  if (pair || fieldPattern.test(body)) return labelled(topic, text)?.name ?? ''
}

function focus(topic, text) {
  return labelled(topic, text)?.name.replace(/^集合/, '')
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
    CREATE INDEX IF NOT EXISTS forum_previous ON forum_conclusions(owner, topic_key)
      WHERE superseded_at IS NOT NULL;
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
  const confirmed = db.prepare('SELECT c.post_id AS id, p.topic, c.topic_key AS key, c.text, c.revision, c.created_at AS updatedAt' + active)
  const expired = db.prepare(`SELECT p.topic AS id, p.topic, c.topic_key AS key, c.text, c.expires_at AS updatedAt
    FROM forum_conclusions c JOIN forum_posts p ON p.id = c.post_id
    WHERE c.owner = ? AND c.superseded_at IS NULL AND c.expires_at <= ?`)
  const history = db.prepare(`SELECT text FROM forum_conclusions
    WHERE owner=? AND topic_key=? AND superseded_at IS NOT NULL ORDER BY rowid DESC`)
  const byTopic = db.prepare(`SELECT c.text FROM forum_conclusions c JOIN forum_posts p ON c.post_id=p.id
    WHERE c.owner=? AND p.topic_key=? AND instr(forum_normalize(c.text),?)`)
  // Retired and unconfirmed text is private too. Scan only this owner's
  // strings and stop at the first match, without assembling complete threads.
  const privateRows = db.prepare(`
    SELECT title || char(10) || topic || char(10) || text || char(10) || source AS body
      FROM forum_posts WHERE owner = ?
    UNION ALL SELECT text || char(10) || source FROM forum_conclusions WHERE owner = ?
    UNION ALL SELECT r.text || char(10) || r.source FROM forum_replies r
      JOIN forum_posts p ON p.id = r.post_id WHERE p.owner = ?`)
  const topicMatch = db.prepare(`
    SELECT topic FROM forum_posts WHERE owner = ? AND instr(?, topic_key) ORDER BY length(topic_key) DESC LIMIT 1
  `)
  const publish = db.prepare('INSERT INTO forum_posts VALUES (?, ?, ?, ?, ?, ?, ?, ?)')
  const reply = db.prepare('INSERT INTO forum_replies VALUES (?, ?, ?, ?, ?, ?, ?)')
  const conclude = db.prepare('INSERT INTO forum_conclusions VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL)')
  const expire = db.prepare('UPDATE forum_conclusions SET expires_at = ? WHERE owner = ? AND post_id = ? AND revision = ?')
  const answers = db.prepare('SELECT c.post_id AS id, c.revision, c.text, c.topic_key AS key' + active + ' AND p.topic_key = ?')
  const lookup = createSources()

  // A correction may say only “改到北门了”. A previous revision in the same
  // answer chain supplies a search label, never text for the model.
  function document(owner, row, query) {
    const text = row.text.replace(/\s+/g, ' ')
    let alias = ''
    const topic = normalize(row.topic)
    const question = normalize(query).replace(topic, '').trim()
    const requested = question.match(fieldPattern)?.[0]
    const short = requested?.replace(/^集合/, '')
    const current = searchLabel(topic, text)
    if (question && (current === undefined || requested !== short && current === short)) {
      for (const previous of history.iterate(owner, row.key)) {
        const name = searchLabel(topic, previous.text)
        if (name === undefined || name === short && name !== requested) continue
        if (requested ? name.endsWith(requested) : question.includes(name)) alias = name
        break
      }
    }
    return { id: row.id, file: row.topic + '.txt', topic: alias, text, updatedAt: row.updatedAt }
  }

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
    // Let the chat handoff target an explicit field without quoting an old answer.
    if (conclusion) conclusion.field = labelled(normalize(row.topic), conclusion.text)?.name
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
    containsPrivate(owner, matches) {
      for (const { body } of privateRows.iterate(owner, owner, owner)) if (matches(body)) return true
      return false
    },
    // “白沙湾集合在哪” and “白沙湾碰头地点在哪” can name the same
    // meeting. An explicit field in this topic's history is required before
    // treating a different label as a synonym. Never return the old value.
    meetingTopic(owner, question, context) {
      if (!/哪|何处|什么|[吗呢?]$/.test(question)) return
      const place = question.match(/^(?:请问\s*)?(.{0,64}?)的?(集合地?点|集合地址|碰头地点|集合)((?:是|在|改到)?(?:哪[里儿]?|何处|什么(?:地方)?)?了?|(?:还是|还在|是不是).{1,48})[吗呢]?\??$/)
      if (!place || (place[2] === '集合' && !place[3])) return
      const subject = place[1].trim()
      const topic = subject ? this.matchTopic(owner, subject + '集合') : context
      if (!topic) return
      const name = normalize(topic)
      if (subject && name !== subject && name !== subject + '集合') return
      for (const row of byTopic.iterate(owner, name, '集合地点')) {
        if (labelled(name, row.text)?.name === '集合地点') return topic
      }
    },
    // A named or immediately preceding topic scopes any proposed value.
    claimField(owner, topic, question) {
      const check = question.match(/^([^,。!?]{1,120}?)(?:[吗呢]\??|\?)$/)
      if (!check) return
      const name = normalize(topic)
      const subject = check[1].startsWith(name) ? check[1]
        : check[1].replace(/^(?:那(?:么)?)?(?:今天|明天|后天)?(?:我们|咱们)?/, '')
      const named = subject.startsWith(name)
      const rest = named ? subject.slice(name.length).trim().replace(/^的/, '') : subject
      if (/^(?:我们|咱们)?(?:[还不]?是|是不是|还|确定|约)?在.{1,48}(?:集合|碰头|见面|见)$/.test(rest)) return '集合地点'
      const value = rest.replace(/^(?:还?是)?在/, '').trim()
      if (!value || fieldPattern.test(value) || /^(?:还?是|是不是|还在)/.test(value)) return
      return this.fieldForValue(owner, name, value)
    },
    // A short Chinese place name may omit the rest of the address. It must
    // identify a single field, and a partial number must never match a port.
    fieldForValue(owner, topic, value) {
      const names = new Set()
      for (const row of byTopic.iterate(owner, topic, value)) {
        const answer = labelled(topic, row.text)
        if (answer && (answer.value === value || answer.name.endsWith('地点') &&
          /^\p{Script=Han}{2,}$/u.test(value) && answer.value.startsWith(value))) names.add(answer.name)
      }
      if (names.size === 1) return names.values().next().value
    },
    isCurrent(owner, { postId, revision }) {
      return current.get(owner, now(), postId)?.revision === revision
    },
    // Check the same field, not just the topic. Expired text never becomes evidence.
    async expiredTopic(owner, query, topic) {
      const docs = expired.all(owner, now()).filter(row => !topic || normalize(row.topic) === normalize(topic))
      const [hit] = await lookup(query, docs.map(row => document(owner, row, query)))
      return hit?.id
    },
    async evidence(owner, query, topic, matchedFiles) {
      // The search corpus contains no titles, drafts, replies or retired versions.
      const docs = confirmed.all(owner, now()).filter(row => !topic || normalize(row.topic) === normalize(topic))
      const hits = await lookup(query, docs.map(row => document(owner, row, query)), matchedFiles)
      return hits.map(({ id, line, text, updatedAt }) => {
        const { topic, revision } = docs.find(doc => doc.id === id)
        return { source: 'forum', postId: id, revision, file: '论坛 · ' + topic, line, text, updatedAt }
      })
    },
  }
}
