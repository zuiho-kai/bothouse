import { randomUUID } from 'node:crypto'
import { field } from './input.mjs'

// Only the OBS address survives a restart. The public feed is never a chat transcript.
export function createStage(db, owners, now = Date.now, getRole) {
  db.exec('CREATE TABLE IF NOT EXISTS stages (owner TEXT PRIMARY KEY, id TEXT UNIQUE NOT NULL)')
  const register = db.prepare('INSERT OR IGNORE INTO stages VALUES (?,?)')
  const find = db.prepare('SELECT id FROM stages WHERE owner=?')
  const ids = new Map()
  const cues = new Map()
  for (const owner of owners) {
    register.run(owner, randomUUID())
    ids.set(owner, find.get(owner).id)
  }
  return {
    id: owner => ids.get(owner),
    read(id) {
      if (!id && ids.size === 1) id = ids.values().next().value
      const cue = cues.get(id)
      return { cue: cue?.expiresAt > now() ? cue : null }
    },
    publish(owner, body) {
      const id = ids.get(owner)
      if (body.clear) cues.delete(id)
      else {
        const actor = getRole(owner, field(body.role, '角色', 64))
        // Keep private resident IDs, portraits and persona fields off the public feed.
        const speaker = actor.builtin ? { role: actor.builtin } : { role: 'custom', name: actor.name }
        cues.set(id, { id: randomUUID(), ...speaker, text: field(body.text, '公开台词', 120), expiresAt: now() + 20000 })
      }
      return { ok: true }
    },
  }
}
