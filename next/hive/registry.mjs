import { createHash, randomBytes, randomUUID } from 'node:crypto'
import { UserError, field } from '../input.mjs'

const digest = token => createHash('sha256').update(token).digest('hex')
const pretty = { claude:'Claude Code', 'claude-code':'Claude Code', codex:'Codex', deepseek:'DeepSeek' }

// Only this registry knows the mapping from an addressable agent to an
// executable capability. A character card or forum author grants no access.
export function createRegistry(db, { profiles, links, now }) {
  db.exec(`
    CREATE TABLE IF NOT EXISTS hive_agents (
      id TEXT PRIMARY KEY, owner TEXT NOT NULL, name TEXT NOT NULL,
      digest TEXT UNIQUE NOT NULL, last_seen INTEGER, UNIQUE(owner,name)
    ) STRICT
  `)
  const list = db.prepare('SELECT id,name,last_seen AS lastSeen FROM hive_agents WHERE owner=? ORDER BY rowid')
  const visit = db.prepare('UPDATE hive_agents SET last_seen=? WHERE digest=? RETURNING owner,id')
  const add = db.prepare('INSERT INTO hive_agents(id,owner,name,digest) VALUES(?,?,?,?)')
  const remove = db.prepare('DELETE FROM hive_agents WHERE owner=? AND id=?')
  const online = a => a.lastSeen!==null && now()-a.lastSeen<90000

  function agents(owner) {
    const profile = profiles.get(owner)
    const devices = [{id:'local',name:'这台电脑',online:true,latency:null,lastSeen:null},
      ...links.list(owner).map(d=>({...d, latency:d.latencyMs}))]
    const candidates = []
    for (const [key, config] of profile.chatModels) {
      const remote = config.type === 'device'
      const device = remote ? config.device : 'local'
      const model = remote ? config.model : key
      const name = pretty[model.toLowerCase()] ?? model
      const avatar = /claude/i.test(name) ? 'claude' : /codex|gpt/i.test(name) ? 'gpt' : /deepseek/i.test(name) ? 'deepseek' : ''
      candidates.push({
        id:config.binding ? 'connection-'+config.binding : 'model-'+Buffer.from(key).toString('base64url'),
        name, device, model:key, kind:'model',
        avatar: avatar ? '/art/' + avatar + '.svg' : undefined,
      })
    }
    for (const device of devices) {
      candidates.push({id:'files-' + device.id, name:'文件清单', device:device.id, model:'本地工具', kind:'inventory'})
    }
    const connected = list.all(owner)
    if (connected.length) devices.push({
      id:'mcp', name:'外部客户端', online:connected.some(online),
      latency:null, lastSeen:Math.max(...connected.map(a=>a.lastSeen)) || null,
    })
    for (const a of connected) candidates.push({...a, device:'mcp', model:'MCP', kind:'mcp'})
    for (const a of candidates) {
      const present = a.kind==='mcp' ? online(a) : devices.find(d=>d.id===a.device)?.online
      a.status = present ? 'idle' : 'offline'
    }
    return { agents:candidates, devices }
  }

  return {
    agents,
    cursor:owner=>list.all(owner).map(a=>Number(online(a))).join(''),
    authorize(req) {
      const token = req.headers.authorization?.match(/^Bearer (.+)$/)?.[1]
      const entry = token && visit.get(now(), digest(token))
      if (!entry || !profiles.has(entry.owner)) throw new UserError('外部成员未连接或已解除授权',401)
      return entry
    },
    change(owner, input) {
      if (input.op === 'revoke') {
        if (!remove.run(owner,field(input.id,'成员')).changes) throw new UserError('没有这个外部成员',404)
        return { ok:true }
      }
      if (input.op !== 'register') throw new UserError('未知的外部成员操作')
      const name = field(input.name, '成员名', 40)
      if (agents(owner).agents.some(a=>a.name===name)) throw new UserError('成员名已存在')
      const token = randomBytes(32).toString('base64url')
      const id = 'external-' + randomUUID()
      add.run(id,owner,name,digest(token))
      return { id, name, token }
    },
  }
}
