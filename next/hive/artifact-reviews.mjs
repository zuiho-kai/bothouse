import { UserError } from '../input.mjs'

// A file grant belongs to the original review plan on this host. It must not
// follow a mirrored group, an appended task, a name reused after pairing, or
// text in a model's reply.
export function createArtifactReviews(db, work, groups, roster) {
  db.exec(`CREATE TABLE IF NOT EXISTS hive_artifact_reviews (
    owner TEXT NOT NULL, group_id TEXT NOT NULL, task_ids TEXT NOT NULL, checks INTEGER NOT NULL,
    PRIMARY KEY (owner, group_id)
  ) STRICT`)
  const save = db.prepare('INSERT INTO hive_artifact_reviews VALUES (?,?,?,?)')
  const find = db.prepare('SELECT task_ids, checks FROM hive_artifact_reviews WHERE owner=? AND group_id=?')
  const list = db.prepare('SELECT group_id, checks FROM hive_artifact_reviews WHERE owner=?')

  function get(owner, group) {
    const row = find.get(owner, group)
    return row && { tasks: JSON.parse(row.task_ids), check: !!row.checks }
  }

  function ready(owner, device) {
    if (work.artifactReady(owner, device, true)) return 'check'
    return work.artifactReady(owner, device) ? 'hash' : ''
  }

  function participant(owner, agent, check) {
    if (agent?.kind !== 'model' || !work.artifactReady(owner, agent.device, check))
      throw new UserError(check ? '每台配对电脑都要在线并授权产物核对和固定检查。'
        : '请选择已在线并授权产物核对的配对电脑。', 403)
    return agent.device
  }

  return {
    ready, get,
    authorize(owner, input, web, agents) {
      if ([input.artifact, input.check].some(value => value !== undefined && typeof value !== 'boolean'))
        throw new UserError('请明确选择是否核对产物和运行固定检查。')
      if (input.check === true && input.artifact !== true) throw new UserError('请先勾选产物核对。')
      if (input.artifact !== true) return
      if (!web || input.mode !== 'review') throw new UserError('只能在网页新建复核群时授权产物核对。', 403)
      const devices = input.members.map(id => participant(owner, agents.get(id), input.check === true))
      if (new Set(devices).size !== devices.length) throw new UserError('初稿和各位复核人须来自不同的配对电脑。')
    },
    save(owner, group, parts, check) {
      save.run(owner, group, JSON.stringify(parts.map(p => p.taskId)), Number(check === true))
    },
    flags(owner) {
      return new Map(list.all(owner).map(row => [row.group_id, { artifact: true, check: !!row.checks }]))
    },
    // Changes retain the original scope. Only a Web user can pick a new
    // executor, and reassignment must preserve independent devices.
    guard(owner, input, web) {
      const { op } = input
      const wake = !web && op === 'message' && input.to && !['all','user'].includes(input.to)
      if (!wake && !['assign', 'edit', 'supplement', 'decide', 'deliver', 'resume'].includes(op)) return
      const grant = get(owner, input.id.trim())
      if (!grant) return
      if (!web && (op === 'resume' || wake && groups.get(owner, input.id).paused))
        throw new UserError('请在网页恢复已授权的产物核对。', 403)
      if (op === 'message' || op === 'resume') return
      const key = input.taskId ?? input.requestId
      if (typeof key !== 'string' || !grant.tasks.includes(key.trim())) return
      if (op === 'deliver')
        throw new UserError('产物核对须由配对执行端返回本轮回执。', 403)
      if (!web) throw new UserError('请在网页确认本次产物核对的变更。', 403)
      if (op !== 'assign') return
      const group = groups.get(owner, input.id)
      const agents = roster(owner)
      const device = participant(owner, agents.get(input.assignee), grant.check)
      if (group.tasks.some(t => t.id !== key.trim() && grant.tasks.includes(t.id) &&
          agents.get(t.assignee)?.device === device))
        throw new UserError('转派后初稿和各位复核人仍须来自不同电脑。')
    },
    request(owner, grant, group, task) {
      if (!grant?.tasks.includes(task.id)) return
      if (task.id === 'draft') return { role: 'draft', check: grant.check }
      const draft = group.tasks.find(t => t.id === 'draft')
      const expected = work.artifact(owner, group.id, 'draft', draft.revision)
      if (!expected) throw new UserError('本轮初稿缺少有效的文件回执，请重新核对初稿。', 409)
      return { role: 'review', check: grant.check, expected }
    },
  }
}
