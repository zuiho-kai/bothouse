/**
 * #2422: the page's bottom status bar (用户 12-06「把剩余额度啥的搞到底部小横栏」), after Claude Code's
 * statusline and Conductor's footer: connection, the channel's folder, then one cell per AI member with
 * its quota left (the window with least left), and the lead's model on the right. A cell opens that
 * member's quota detail above the bar. Quota is the bridge's cached snapshot (memberQuota, no provider
 * call); it is read when the member list changes and again when someone stops working, since the
 * bridge updates its snapshot after a reply.
 */
import { useEffect, useState } from 'react'
import type { ChannelActions, ChannelMember, ChannelSnapshot, QuotaWindow } from '../channel-source.ts'
import type { T } from '../task-board.ts'
import { Avatar, memberLook } from '../Avatar.tsx'
import { LOW, MID, MemberQuota, QUOTA_CLIS, quotaLeft } from './MemberQuota.tsx'
import css from './panels.module.css'

type Quota = { readonly windows?: readonly QuotaWindow[] } | null | undefined

/** The window with the least left: what runs out first. */
function tightest(q: Quota): QuotaWindow | undefined {
  const ws = q?.windows ?? []
  return ws.length === 0 ? undefined : ws.reduce((a, b) => (quotaLeft(b) < quotaLeft(a) ? b : a))
}

function level(left: number): 'low' | 'mid' | 'ok' { return left < LOW ? 'low' : left < MID ? 'mid' : 'ok' }

function modelName(m: ChannelMember | undefined): string | undefined {
  const raw = m?.model
  if (typeof raw === 'string') return raw
  if (raw != null && typeof raw === 'object') {
    const o = raw as { model?: unknown; name?: unknown }
    if (typeof o.model === 'string') return o.model
    if (typeof o.name === 'string') return o.name
  }
  return undefined
}

function lastPart(path: string): string {
  const parts = path.split(/[\\/]/).filter(Boolean)
  return parts[parts.length - 1] ?? path
}

export function StatusBar({ state, members, memberQuota, t }: {
  state: ChannelSnapshot
  members: readonly ChannelMember[]
  memberQuota: ChannelActions['memberQuota']
  t: T
}) {
  const agents = members.filter(m => m.kind !== 'human')
  const ids = agents.map(m => m.id).join('\n')
  const busy = new Set(Object.values(state.thinking).flat())
  const busyKey = [...busy].sort().join('\n')
  const [quotas, setQuotas] = useState<Readonly<Record<string, Quota>>>({})
  const [open, setOpen] = useState<string | undefined>(undefined)

  useEffect(() => {
    if (memberQuota === undefined || state.guest) return
    let live = true
    for (const id of ids.split('\n').filter(Boolean)) {
      memberQuota(id).then(q => { if (live) setQuotas(prev => ({ ...prev, [id]: q })) }, () => { if (live) setQuotas(prev => ({ ...prev, [id]: null })) })
    }
    return () => { live = false }
  }, [ids, busyKey, memberQuota, state.guest])

  useEffect(() => {
    if (open === undefined) return
    const key = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(undefined) }
    document.addEventListener('keydown', key)
    return () => { document.removeEventListener('keydown', key) }
  }, [open])

  const phase = state.phase
  const conn = phase === 'ready' ? 'ok' : phase === 'reconnecting' || phase === 'loading' || phase === 'idle' ? 'mid' : 'low'
  const connText = phase === 'ready' ? t('statusConnected') : phase === 'reconnecting' ? t('statusReconnecting') : phase === 'loading' || phase === 'idle' ? t('statusConnecting') : t('statusDisconnected')
  const room = state.rooms.find(r => r.id === state.roomId)
  const folder = room?.workspace_path
  // Same pick as the left rail's lead card (ChannelsPage leadId): the channel's own lead first.
  const leadId = room?.lead_id != null ? room.lead_id : state.effectiveLeadId ?? state.leadId
  const lead = members.find(m => m.id === leadId)
  const leadModel = modelName(lead)
  const openMember = agents.find(m => m.id === open)

  return (
    <footer className={css.statusBar} aria-label={t('statusBar')}>
      <span className={css.statusSeg} title={connText}><span className={css.statusDot} data-level={conn} aria-hidden /><span className={css.statusHideNarrow}>{connText}</span></span>
      {folder !== undefined && folder !== '' && <span className={`${css.statusSeg} ${css.statusMono} ${css.statusHideNarrow}`} title={folder}>{lastPart(folder)}</span>}
      {!state.guest && agents.map(m => {
        const q = quotas[m.id]
        const w = tightest(q)
        const left = w === undefined ? undefined : quotaLeft(w)
        const note = left !== undefined ? `${left}%`
          : m.login !== undefined ? t('statusNeedsLogin')
          : !m.online ? t('statusOffline')
          : busy.has(m.id) ? t('statusWorking')
          : q === undefined && m.cli !== undefined && QUOTA_CLIS.has(m.cli) ? '…'
          : t('statusIdle')
        return (
          <button key={m.id} type="button" className={css.statusSeg} data-open={open === m.id || undefined}
            title={left !== undefined ? `${t('quotaMeter', { name: m.name })} ${left}%` : m.name}
            aria-label={t('quotaOf', { name: m.name })}
            onClick={() => { setOpen(open === m.id ? undefined : m.id) }}>
            <Avatar id={m.id} name={m.name} avatar={m.avatar} avatarVersion={m.avatarVersion} {...memberLook(m)} small />
            <span className={css.statusName}>{m.name}</span>
            {left !== undefined && <span className={css.statusMini} data-level={level(left)}><i style={{ width: `${left}%` }} /></span>}
            <span className={css.statusPct} data-level={left === undefined ? undefined : level(left)}>{note}</span>
          </button>
        )
      })}
      <span className={css.statusSpacer} />
      {leadModel !== undefined && <span className={`${css.statusSeg} ${css.statusMono} ${css.statusModel}`} title={lead?.name}>{leadModel}</span>}
      {openMember !== undefined && memberQuota !== undefined && (
        <>
          <button type="button" className={css.statusPopBackdrop} aria-label={t('close')} onClick={() => { setOpen(undefined) }} />
          <section className={css.statusPop} role="dialog" aria-label={t('quotaOf', { name: openMember.name })}>
            <h4 className={css.statusPopTitle}><Avatar id={openMember.id} name={openMember.name} avatar={openMember.avatar} avatarVersion={openMember.avatarVersion} {...memberLook(openMember)} small />{t('quotaOf', { name: openMember.name })}</h4>
            <MemberQuota member={openMember} memberQuota={memberQuota} always t={t} />
          </section>
        </>
      )}
    </footer>
  )
}
