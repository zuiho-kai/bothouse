function decode(row) {
  return { ...row, source: JSON.parse(row.source), terms: JSON.parse(row.terms) }
}

function matches(query, term) {
  const word = term.trim().normalize('NFKC').toLowerCase()
  if (!word || !query.includes(word)) return false
  // Chinese terms can be adjacent. Keep short English words like "Go" out of "good".
  return !/^\w+$/.test(word) || new RegExp(`\\b${word}\\b`).test(query)
}

export function createMemory(db, now = Date.now) {
  // Replace the whole fact atomically. AUTOINCREMENT keeps versions distinct even
  // when the latest fact is forgotten and its key is later used again.
  db.exec(`
    CREATE TABLE IF NOT EXISTS memory_facts (
      version INTEGER PRIMARY KEY AUTOINCREMENT,
      owner TEXT NOT NULL,
      role TEXT NOT NULL,
      key TEXT NOT NULL,
      value TEXT NOT NULL,
      source TEXT NOT NULL,
      terms TEXT NOT NULL,
      updated_at TEXT NOT NULL,
      UNIQUE (owner, role, key)
    ) STRICT
  `)
  const fields = 'key, value, source, terms, version, updated_at AS updatedAt'
  const save = db.prepare(`
    INSERT OR REPLACE INTO memory_facts (owner, role, key, value, source, terms, updated_at)
    VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING ${fields}
  `)
  const scoped = 'FROM memory_facts WHERE owner = ? AND role = ?'
  const recent = db.prepare(`SELECT ${fields} ${scoped} ORDER BY version DESC`)
  const byKey = db.prepare(`SELECT ${fields} ${scoped} AND key = ?`)
  const remove = db.prepare(`DELETE ${scoped} AND key = ?`)

  return {
    put(owner, role, { key, value, source = null, terms = [] }) {
      if (!Array.isArray(terms) || !terms.every(term => typeof term === 'string')) {
        throw new TypeError('terms must be an array of strings')
      }
      return decode(save.get(
        owner, role, key, value, JSON.stringify(source), JSON.stringify(terms), new Date(now()).toISOString(),
      ))
    },

    list(owner, role) {
      return recent.all(owner, role).map(decode)
    },

    forget(owner, role, key) {
      return remove.run(owner, role, key).changes > 0
    },

    recall(owner, role, text, { keys = [], limit = 3 } = {}) {
      const hits = new Map()
      for (const key of keys) {
        if (hits.size >= limit) break
        const row = byKey.get(owner, role, key)
        if (row) hits.set(row.key, decode(row))
      }
      const query = text.trim().normalize('NFKC').toLowerCase()
      if (query && hits.size < limit) {
        for (const row of recent.iterate(owner, role)) {
          if (hits.has(row.key)) continue
          const fact = decode(row)
          if ([fact.key, fact.value, ...fact.terms].some(term => matches(query, term))) {
            hits.set(fact.key, fact)
            if (hits.size >= limit) break
          }
        }
      }
      return [...hits.values()]
    },
  }
}

// The caller records versions only after delivery succeeds.
export function delta(facts, seen = {}) {
  const pending = new Map()
  for (const fact of facts) {
    const { key, version } = fact
    if (Object.hasOwn(seen, key) && seen[key] >= version) continue
    if (!pending.has(key) || pending.get(key).version < version) pending.set(key, fact)
  }
  return [...pending.values()]
}
