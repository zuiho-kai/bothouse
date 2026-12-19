import { randomUUID } from 'node:crypto'
import { reportedUsage } from './receipt.mjs'

// A foreground turn belongs to the open request. Keep the prompt in memory and
// discard it on disconnect. Durable background work stays in the job queue.
export function deviceTurns() {
  const waiting = new Map()
  const stop = new AbortController()
  return {
    async generate({ owner, device, model }, { signal, ...input }, onUsage) {
      const id = randomUUID()
      const deadline = AbortSignal.timeout(120000)
      const active = AbortSignal.any([stop.signal, deadline, signal].filter(Boolean))
      active.throwIfAborted()
      const { promise, resolve, reject } = Promise.withResolvers()
      const cancel = () => reject(new Error(deadline.aborted ? '个人设备未及时回复，请检查连接。' : '本轮对话已结束。'))
      active.addEventListener('abort', cancel, { once: true })
      waiting.set(id, { owner, device, resolve, reject, onUsage, job: { id, model, kind: 'model', revision: 1, input } })
      try { return await promise }
      finally {
        waiting.delete(id)
        active.removeEventListener('abort', cancel)
      }
    },
    accept({ owner, device }, op, body) {
      const mine = entry => entry?.owner === owner && entry.device === device
      if (op === 'claim') {
        for (const entry of waiting.values()) {
          if (!mine(entry) || entry.claimed) continue
          entry.claimed = true
          return { job: entry.job, reportUsage: true }
        }
        return { job: null }
      }
      const entry = waiting.get(body.id)
      if (!mine(entry) || !entry.claimed || body.revision!==undefined && body.revision!==entry.job.revision)
        return { accepted: false }
      if (op === 'heartbeat') return { accepted: true }
      if (op !== 'finish') return { accepted: false }
      waiting.delete(body.id)
      entry.onUsage?.(reportedUsage(body.usage))
      if (typeof body.result === 'string' && body.result.trim()) entry.resolve(body.result)
      else entry.reject(new Error(body.error || '个人设备没有返回内容。'))
      return { accepted: true }
    },
    stop: () => stop.abort(),
  }
}
