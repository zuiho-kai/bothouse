function decode(row) {
  return { ...row, source: JSON.parse(row.source), terms: JSON.parse(row.terms) }
}

const normalize = text => text.trim().normalize('NFKC').toLowerCase()

function searchWords(key, value, terms) {
  return JSON.stringify([key, value, ...terms].map(normalize).filter(Boolean))
}

function matches(query, term) {
  const word = normalize(term)
  if (!word || !query.includes(word)) return false
  // Chinese terms can be adjacent. Keep short English words like "Go" out of "good".
  return !/^\w+$/.test(word) || new RegExp(`\\b${word}\\b`).test(query)
}

// Expand only the question about a key. Aliases, values and delivered evidence
// keep their literal spelling, and a derived place must match the whole key.
function keyQuery(query) {
  const compact = query.replace(/(?<=[\p{L}\p{N}])(?: *的 *| +)(?=\p{Script=Han})/gu, '')
  const forms = compact === query ? query : query + '\n' + compact
  const where = compact.match(/在(?:哪里|哪儿|何处|什么地方|哪)(\p{Script=Han}{2,12}?)(?:呢|呀|啊|来着)?[?。]?$/u)
  const place = where && where[1] + '地点'
  return {
    candidates: place ? forms + '\n' + place : forms,
    mentions: key => matches(forms, key) || (place !== null && normalize(key) === place),
  }
}

export function mentionsKey(query, key) {
  return keyQuery(normalize(query)).mentions(key)
}

export function mentionsValue(text, value) {
  return matches(normalize(text), value)
}

// Keep the latest copy of an identical fact exchange in the prompt. Equal
// values alone do not identify a fact, and ordinary repetition is conversation.
export function compactFactHistory(history) {
  const recent = [], seen = new Set()
  for (let i = history.length - 2; i >= 0; i -= 2) {
    const prompt = history[i], reply = history[i + 1]
    const facts = reply.evidence.filter(e => e.key)
    if (facts.length) {
      const pair = JSON.stringify([prompt.content, reply.content, facts])
      if (seen.has(pair)) continue
      seen.add(pair)
    }
    recent.unshift(prompt, reply)
  }
  return recent
}

// A retrieved record is reusable only when its value made it into the visible reply.
export function pendingFacts(facts, history) {
  if (!facts.length) return []
  const seen = Object.create(null)
  for (const turn of history) {
    if (turn.role !== 'assistant') continue
    const text = normalize(turn.content)
    for (const fact of facts) {
      if (turn.evidence.some(e => e.key === fact.key && e.version === fact.version) && matches(text, fact.value))
        seen[fact.key] = fact.version
    }
  }
  return delta(facts, seen)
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
      words TEXT,
      UNIQUE (owner, role, key)
    ) STRICT
  `)
  // Backfill pre-existing facts without replacing their versions or original spelling.
  if (!db.prepare("SELECT 1 FROM pragma_table_info('memory_facts') WHERE name = 'words'").get()) {
    db.function('memory_words', { directOnly: true }, (key, value, terms) =>
      searchWords(key, value, JSON.parse(terms)))
    db.exec(`
      ALTER TABLE memory_facts ADD COLUMN words TEXT;
      UPDATE memory_facts SET words = memory_words(key, value, terms)
    `)
  }
  const fields = 'key, value, source, terms, version, updated_at AS updatedAt'
  const save = db.prepare(`
    INSERT OR REPLACE INTO memory_facts (owner, role, key, value, source, terms, updated_at, words)
    VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING ${fields}
  `)
  const scoped = 'FROM memory_facts WHERE owner = ? AND role = ?'
  const recent = db.prepare(`SELECT ${fields} ${scoped} ORDER BY version DESC`)
  // Only the first word (the key) uses the expanded query. A legacy writer
  // can still leave words NULL.
  const candidates = db.prepare(`
    SELECT ${fields} ${scoped} AND (words IS NULL OR EXISTS (
      SELECT 1 FROM json_each(words) AS word WHERE instr(CASE word.key WHEN 0 THEN ? ELSE ? END, word.value)
    )) ORDER BY version DESC
  `)
  const byKey = db.prepare(`SELECT ${fields} ${scoped} AND key = ?`)
  const remove = db.prepare(`DELETE ${scoped} AND key = ?`)

  function get(owner, role, key) {
    const row = byKey.get(owner, role, key)
    return row && decode(row)
  }

  return {
    get,

    put(owner, role, { key, value, source = null, terms = [] }) {
      if (!Array.isArray(terms) || !terms.every(term => typeof term === 'string')) {
        throw new TypeError('terms must be an array of strings')
      }
      return decode(save.get(
        owner, role, key, value, JSON.stringify(source), JSON.stringify(terms), new Date(now()).toISOString(),
        searchWords(key, value, terms),
      ))
    },

    list(owner, role) {
      return recent.all(owner, role).map(decode)
    },

    forget(owner, role, key) {
      return remove.run(owner, role, key).changes > 0
    },

    recall(owner, role, text, { keys = [], limit = 3, ignoreAlias } = {}) {
      const hits = new Map()
      for (const key of keys) {
        if (hits.size >= limit) break
        const fact = get(owner, role, key)
        if (fact) hits.set(fact.key, fact)
      }
      const query = normalize(text)
      if (query && hits.size < limit) {
        const question = keyQuery(query)
        for (const row of candidates.iterate(owner, role, question.candidates, query)) {
          if (hits.has(row.key)) continue
          const fact = decode(row)
          if (question.mentions(fact.key) || matches(query, fact.value) ||
              fact.terms.some(term => term !== ignoreAlias && matches(query, term))) {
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
