import { useEffect, useState } from 'react'
import type { ChannelActions, ChannelMember, ChannelSnapshot, QuotaWindow } from '../channel-source.ts'
import type { T } from '../task-board.ts'
import { Avatar, memberLook } from '../Avatar.tsx'
import { LOW, quotaLeft, tightestWindow } from '../../shared/quota.ts'
import { QuotaBar } from '../../shared/QuotaBar.tsx'

type Quota = Awaited<ReturnType<NonNullable<ChannelActions['memberQuota']>>> | undefined

function modelName(m: ChannelMember | undefined): string | undefined {
  const raw = m?.model
  if (typeof raw === 'string') return raw
  if (raw != null && typeof raw === 'object') {
    const o = raw as { model?: unknown; name?: unknown }
    if (typeof o.model === 'string') return o.model
    if (typeof o.name === 'string') return o.name
  }
  // #3116: no model configured is not the internal CLI type name; show nothing.
  return undefined
}

export function StatusBar({ state, members, memberQuota, onLowQuotaChange, t }: {
  state: ChannelSnapshot
  members: readonly ChannelMember[]
  memberQuota: ChannelActions['memberQuota']
  onLowQuotaChange?: (lowIds: ReadonlySet<string>) => void
  t: T
}) {
  const agents = members.filter(m => m.kind !== 'human')
  const ids = agents.map(m => m.id).join('\n')
  const busy = new Set(Object.values(state.thinking).flat())
  const busyKey = [...busy].sort().join('\n')
  const [quotas, setQuotas] = useState<Readonly<Record<string, Quota>>>({})

  useEffect(() => {
    if (memberQuota === undefined || state.guest) return
    let live = true
    for (const id of ids.split('\n').filter(Boolean)) {
      memberQuota(id).then(
        q => { if (live) setQuotas(prev => ({ ...prev, [id]: q })) },
        () => { if (live) setQuotas(prev => ({ ...prev, [id]: null })) },
      )
    }
    return () => { live = false }
  }, [ids, busyKey, memberQuota, state.guest])

  useEffect(() => {
    if (onLowQuotaChange === undefined) return
    const low = new Set<string>()
    for (const m of agents) {
      const w = tightestWindow(quotas[m.id])
      if (w !== undefined && quotaLeft(w) < LOW) low.add(m.id)
    }
    onLowQuotaChange(low)
  }, [quotas, ids, onLowQuotaChange])

  if (state.guest) return null
  return <QuotaBar t={t} entries={agents.map(m => {
    const quota = quotas[m.id]
    const tightest = tightestWindow(quota)
    return { id: m.id, name: m.name, model: modelName(m), quota, tightest, needsLogin: m.login !== undefined,
      left: tightest ? quotaLeft(tightest) : undefined,
      avatar: <Avatar id={m.id} name={m.name} avatar={m.avatar} avatarVersion={m.avatarVersion} {...memberLook(m)} small /> }
  })} />
}
