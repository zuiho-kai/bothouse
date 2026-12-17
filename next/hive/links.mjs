import { randomBytes } from 'node:crypto'
import { workerDigest } from '../access.mjs'
import { field, UserError } from '../input.mjs'

const alphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZ23456789'
const lifetime = 5 * 60_000
const silence = 15_000

// The invitation is ephemeral. Only a successfully paired worker survives a restart.
// No workspace, local command, account, or invitation enters the device list.
export function createLinks(db, { auth, now = Date.now }) {
  const invitations = new Map()
  const live = new Map()
  const key = (owner, id) => JSON.stringify([owner, id])
  db.exec(`
    CREATE TABLE IF NOT EXISTS hive_links (
      owner TEXT NOT NULL, device TEXT NOT NULL, name TEXT NOT NULL,
      digest TEXT UNIQUE NOT NULL, models TEXT NOT NULL, editable INTEGER NOT NULL DEFAULT 0,
      PRIMARY KEY (owner, device)
    ) STRICT
  `)
  if (!db.prepare("SELECT 1 FROM pragma_table_info('hive_links') WHERE name='editable'").get())
    db.exec('ALTER TABLE hive_links ADD COLUMN editable INTEGER NOT NULL DEFAULT 0')
  const add = db.prepare('INSERT INTO hive_links VALUES (?,?,?,?,?,?)')
  const remove = db.prepare('DELETE FROM hive_links WHERE owner=? AND device=? RETURNING digest')
  for (const row of db.prepare('SELECT * FROM hive_links').all()) {
    const { owner, device, digest, name, models } = row
    if (auth.profiles.has(owner)) auth.linkWorker(owner, device, digest, { name, models: JSON.parse(models), editable: !!row.editable })
  }

  function list(owner) {
    const time = now()
    return Object.entries(auth.profiles.get(owner).devices).map(([id, device]) => {
      const sample = live.get(key(owner, id))
      const online = !!sample && time - sample.at < silence
      return {
        id, name: device.name || id, configured: !!device.token, editable: !device.token && !!device.editable,
        models: device.models ?? [], actions: device.actions ?? [],
        online, lastSeen: sample?.at ?? null, latencyMs: online ? sample.latencyMs : null,
      }
    })
  }

  function change(owner, { op, name, id }) {
    if (op === 'issue') {
      const label = field(name, '电脑名称', 32)
      if (list(owner).some(item => item.name === label)) throw new UserError('已有同名电脑，请换个名称')
      const code = Array.from(randomBytes(10), byte => alphabet[byte & 31]).join('')
      const expiresAt = now() + lifetime
      invitations.set(owner, { code, expiresAt, name: label })
      return { code: code.slice(0, 5) + '-' + code.slice(5), expiresAt }
    }
    if (op === 'cancel') {
      invitations.delete(owner)
      return { ok: true }
    }
    if (op !== 'unlink') throw new UserError('未知的设备操作')
    const entry = list(owner).find(item => item.id === id)
    if (!entry) throw new UserError('没有找到这台设备', 404)
    if (entry.configured) throw new UserError('请从服务配置移除这台设备并重新启动')
    const row = remove.get(owner, id)
    auth.unlinkWorker(owner, id, row.digest)
    live.delete(key(owner, id))
    return { ok: true }
  }

  function pair({ code, models = [], editable = false }) {
    const input = field(code, '配对码', 24).replace(/[-\s]/g, '').toUpperCase()
    const entry = [...invitations].find(([, item]) => item.code === input && item.expiresAt > now())
    if (!entry) throw new UserError('配对码无效或已过期，请在电脑页重新生成', 400)
    if (!Array.isArray(models) || new Set(models).size !== models.length ||
        models.some(m => !['claude','codex'].includes(m))) throw new UserError('请选择受支持的本机模型')
    if (typeof editable !== 'boolean' || (editable && !models.length)) throw new UserError('编辑须先选择本机模型')
    const [owner, { name }] = entry
    const token = randomBytes(32).toString('base64url')
    const digest = workerDigest(token)
    // Never reuse a device ID. Queued work from an old pairing stays with that pairing.
    const device = 'pc-' + randomBytes(6).toString('hex')
    add.run(owner, device, name, digest, JSON.stringify(models), Number(editable))
    try {
      auth.linkWorker(owner, device, digest, { name, models, editable })
    } catch (error) {
      remove.get(owner, device)
      throw error
    }
    invitations.delete(owner)
    return { device, token, name }
  }

  function seen({ owner, device }, { latencyMs } = {}) {
    // The authenticated binding is authoritative, including for legacy workers.
    if (!Object.hasOwn(auth.profiles.get(owner).devices, device)) throw new UserError('设备尚未绑定', 401)
    const measured = Number.isSafeInteger(latencyMs) && latencyMs >= 0 && latencyMs <= 60_000
    live.set(key(owner, device), { at: now(), latencyMs: measured ? latencyMs : null })
  }

  return { list, change, pair, seen }
}
