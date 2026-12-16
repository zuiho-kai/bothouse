import { randomUUID } from 'node:crypto'
import { field, UserError } from '../input.mjs'
import { createSources, normalize } from './sources.mjs'

export function createLibrary(db, now = Date.now) {
  db.exec(`
    CREATE TABLE IF NOT EXISTS library_documents (
      id TEXT PRIMARY KEY,
      owner TEXT NOT NULL,
      name TEXT NOT NULL,
      topic TEXT NOT NULL,
      topic_key TEXT NOT NULL,
      text TEXT NOT NULL,
      updated_at INTEGER NOT NULL,
      UNIQUE (owner, name)
    ) STRICT
  `)
  const fields = 'id, name, topic, updated_at AS updatedAt, octet_length(text) AS bytes'
  const save = db.prepare(`
    INSERT INTO library_documents (id, owner, name, topic, topic_key, text, updated_at)
    VALUES (?, ?, ?, ?, ?, ?, ?)
    ON CONFLICT(owner, name) DO UPDATE SET
      topic = excluded.topic, topic_key = excluded.topic_key, text = excluded.text,
      updated_at = max(updated_at + 1, excluded.updated_at)
    RETURNING ${fields}
  `)
  const scoped = 'FROM library_documents WHERE owner = ?'
  const list = db.prepare(`SELECT ${fields} ${scoped} ORDER BY updated_at DESC, name`)
  const one = db.prepare(`SELECT ${fields}, text ${scoped} AND id = ?`)
  const version = db.prepare(`SELECT updated_at ${scoped} AND id = ?`)
  const remove = db.prepare(`DELETE ${scoped} AND id = ?`)
  const topic = db.prepare(`
    SELECT topic ${scoped} AND instr(?, topic_key) ORDER BY length(topic_key) DESC LIMIT 1
  `)
  const contents = db.prepare(`SELECT id, name AS file, topic, text, updated_at AS updatedAt ${scoped}`)
  const search = createSources()

  // Only a lookup reads the bodies. The list and topic checks use metadata alone.
  function* documents(owner) {
    yield* contents.iterate(owner)
  }

  return {
    put(owner, input) {
      const name = field(input.name, '文件名', 255)
      if (name.startsWith('.') || /[\\/:\p{Cc}]/u.test(name) || !/\.(md|txt)$/i.test(name))
        throw new UserError('请选择顶层的 .md 或 .txt 文件')
      const { text, topic = '' } = input
      if (typeof text !== 'string' || !text.trim() || text.includes('\0') || !text.isWellFormed())
        throw new UserError('请提供非空的 UTF-8 文本')
      if (Buffer.byteLength(text) > 128 * 1024) throw new UserError('单篇资料不能超过 128 KiB', 413)
      if (typeof topic !== 'string' || /[\p{Cc}]/u.test(topic) || topic.length > 255)
        throw new UserError('主题请用 255 字以内的单行文字')
      const subject = topic.trim() || name.slice(0, name.lastIndexOf('.')).trim()
      return { ...save.get(randomUUID(), owner, name, subject, normalize(subject), text, now()) }
    },
    list(owner) {
      return list.all(owner).map(row => ({ ...row }))
    },
    isCurrent(owner, { id, updatedAt }) {
      return version.get(owner, id)?.updated_at === updatedAt
    },
    get(owner, id) {
      const row = one.get(owner, field(id, '资料编号', 64))
      if (!row) throw new UserError('找不到这篇资料', 404)
      return { ...row }
    },
    remove(owner, id) {
      return remove.run(owner, field(id, '资料编号', 64)).changes > 0
    },
    matchTopic(owner, normalizedQuery) {
      return topic.get(owner, normalizedQuery)?.topic
    },
    documents,
    search(owner, query) {
      return search(query, documents(owner))
    },
  }
}
