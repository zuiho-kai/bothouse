// The worker reports an enum, never a tool's arguments, paths, output or custom labels.
const tools = {
  claimed:['已接单','claimed'], inventory:['目录盘点','inventory'],
  action:['预设动作','action'], node:['Node.js','action'], git:['Git','action'],
  cli:['模型 CLI','cli'], chat:['Chat Completions','api'], anthropic:['Claude Messages','api'],
  codex:['Codex','cli','codex'], claude:['Claude Code','cli','claude'],
  read:['Read','read','claude'], edit:['Edit','edit','claude'], write:['Write','edit','claude'],
  patch:['Codex 文件修改','edit','codex'], command:['Codex 命令','cli','codex'], search:['Codex 搜索','read','codex'],
}

export function createActivity(now) {
  const owners = new Map()
  const pending = new Map()
  const version = new Map()
  const bump = owner => version.set(owner, (version.get(owner) ?? 0) + 1)

  function claim(job, recoverPickup) {
    const { owner, id, revision, device, model, kind } = job
    if (owners.get(owner)?.get(id)?.revision === revision) return
    const { agent, group, task } = job.source?.hive ?? {}
    if (!owners.has(owner)) owners.set(owner, new Map())
    const entry = {
      id, revision, device, model, kind, agent, group, task,
      tool: tools.claimed[0], mode: 'claimed', startedAt: now(),
    }
    owners.get(owner).set(id,entry)
    if (!group && !job.source.round) pending.set(entry,{owner,at:recoverPickup?.(job) ?? entry.startedAt})
    bump(owner)
  }
  // Changing tools resets the displayed tool clock, never the pickup time.
  function* longRunning() {
    const at = now()
    for (const [entry,claim] of pending) {
      if (at - claim.at < 60_000) continue
      pending.delete(entry)
      yield {owner:claim.owner,...entry}
    }
  }
  function report(job, code) {
    const entry = owners.get(job.owner)?.get(job.id)
    if (entry?.revision !== job.revision || typeof code !== 'string' || !Object.hasOwn(tools,code)) return
    const [tool, mode, engine] = tools[code]
    if (entry.tool === tool || mode === 'claimed') return
    if (job.kind === 'model') {
      if (mode === 'inventory' || mode === 'action' || (mode === 'edit' && job.input?.edit !== true)) return
      if (engine && engine !== (job.model === 'claude-code' ? 'claude' : job.model)) return
    } else if (mode !== job.kind) return
    // Use the hub clock for both local and remote observations. The worker cannot
    // set timestamps or promote a read-only grant to an edit grant.
    if (entry.mode === 'claimed') entry.startedAt = now()
    entry.tool = tool
    entry.mode = mode
    bump(job.owner)
  }
  function end({ owner, id, revision }) {
    const jobs = owners.get(owner)
    if (jobs?.get(id)?.revision !== revision) return
    pending.delete(jobs.get(id))
    jobs.delete(id)
    if (!jobs.size) owners.delete(owner)
    bump(owner)
  }
  function list(owner) {
    const at = now()
    return Array.from(owners.get(owner)?.values() ?? [], item =>
      ({ ...item, elapsedMs: Math.max(0, at - item.startedAt) }))
  }
  function clear() {
    for (const owner of owners.keys()) bump(owner)
    owners.clear()
    pending.clear()
  }
  return { claim, report, end, list, clear, longRunning, cursor: owner => version.get(owner) ?? 0 }
}
