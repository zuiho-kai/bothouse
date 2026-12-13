/**
 * #2461: Topbar Avatar Home — the single home in the chat page for "who is busy in this channel"
 * and "who is the primary role (★)". Both this bar and the right member drawer read from `headTeam`,
 * eliminating separate busy calculations.
 *
 * Badges:
 * - ★ top-right: primary role of this channel
 * - amber dot bottom-right: busy in this channel or its workspaces
 * - amber ring: quota below 20%
 * - ! badge: CLI needs login or member reported an error
 * - silent (no green dot): normal idle & online
 */
import type { ChannelMember, ChannelTask } from './channel-source.ts'
import { isLiveTask, type T } from './task-board.ts'
import { Avatar, memberLook } from './Avatar.tsx'
import css from './ChannelsPage.module.css'

export type MateState = 'busy' | 'idle' | 'error' | 'login' | 'offline'
export interface Mate {
  readonly member: ChannelMember
  readonly state: MateState
  readonly isLead: boolean
  readonly task?: ChannelTask
  readonly replying: boolean
}

export const HEAD_TEAM_MAX = 5

export function headTeam(
  members: readonly ChannelMember[],
  leadId: string | null | undefined,
  tasks: readonly ChannelTask[],
  thinking: Readonly<Record<string, readonly string[]>>,
  rooms: ReadonlySet<number>,
): Mate[] {
  const agents = members.filter(m => m.kind !== 'human')
  const mapped = agents.map((member): Mate => {
    const replying = [...rooms].some(id => (thinking[String(id)] ?? []).includes(member.id))
    const task = tasks
      .filter(t => t.owner === member.id && rooms.has(t.room_id) && isLiveTask(t))
      .sort((a, b) => b.updated_at - a.updated_at)[0]
    const state: MateState = member.error
      ? 'error'
      : member.login
        ? 'login'
        : !member.online
          ? 'offline'
          : replying || task !== undefined
            ? 'busy'
            : 'idle'
    return { member, state, isLead: member.id === leadId, task, replying }
  })
  // Put the primary role first so ★ anchors the left of the avatar pill, keeping relative order for the rest.
  return mapped.sort((a, b) => (a.isLead === b.isLead ? 0 : a.isLead ? -1 : 1))
}

const STATE_KEY = {
  busy: 'mateBusy',
  idle: 'mateIdle',
  error: 'mateError',
  login: 'needsLogin',
  offline: 'mateOffline',
} as const

export function mateLabel(mate: Mate, t: T): string {
  const leadPrefix = mate.isLead ? t('leadPinned') : ''
  const doing = mate.task !== undefined ? t('mateTask', { id: String(mate.task.id), title: mate.task.title }) : mate.replying ? t('mateReplying') : ''
  const state = mate.member.login ? `${t('needsLogin')}：${mate.member.login}` : t(STATE_KEY[mate.state])
  return [mate.member.name, leadPrefix, state, doing].filter(Boolean).join(' · ')
}

export function HeadTeam({ mates, selectedId, lowQuotaIds, t, onOpen, onMore }: {
  mates: readonly Mate[]
  selectedId?: string
  lowQuotaIds?: ReadonlySet<string>
  t: T
  /** User 12-11: an avatar opens that member's card below it. */
  onOpen: (memberId: string, anchor: HTMLElement) => void
  /** 「+N」 shows the whole member list. */
  onMore: () => void
}) {
  if (mates.length === 0) return null
  const shown = mates.slice(0, HEAD_TEAM_MAX)
  const rest = mates.length - shown.length
  return (
    <div className={css.headTeam} role="group" aria-label={t('headTeam')}>
      {shown.map(mate => {
        const label = mateLabel(mate, t)
        const low = lowQuotaIds?.has(mate.member.id) === true
        const selected = selectedId === mate.member.id
        return (
          <button
            key={mate.member.id}
            type="button"
            className={`${css.mate} ${selected ? css.mateSelected : ''} ${low ? css.mateLowQuota : ''}`}
            data-state={mate.state}
            data-lead={mate.isLead || undefined}
            data-low-quota={low || undefined}
            title={label}
            aria-label={label}
            aria-haspopup="dialog"
            aria-expanded={selected}
            onClick={(event) => { onOpen(mate.member.id, event.currentTarget) }}
          >
            <Avatar id={mate.member.id} name={mate.member.name} avatar={mate.member.avatar} avatarVersion={mate.member.avatarVersion} {...memberLook(mate.member)} small />
            {mate.isLead && <span className={css.mateLeadStar} aria-hidden>★</span>}
            {(mate.state === 'busy' || mate.state === 'error' || mate.state === 'login') && (
              <span className={css.mateDot} aria-hidden>{mate.state === 'error' || mate.state === 'login' ? '!' : ''}</span>
            )}
          </button>
        )
      })}
      {rest > 0 && (
        <button
          type="button"
          className={css.mateMore}
          title={mates.slice(HEAD_TEAM_MAX).map(m => mateLabel(m, t)).join('\n')}
          aria-label={t('headTeamMore', { count: String(rest) })}
          onClick={onMore}
        >
          +{rest}
        </button>
      )}
    </div>
  )
}
