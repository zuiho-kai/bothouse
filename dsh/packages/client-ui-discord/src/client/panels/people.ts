/**
 * #2404: the people list as the old page drew it (dsh/collab/page.html renderMembers, #2186 审稿 10):
 * people of this channel, then the friends the owner invited. On a friend's page "我" (the owner's
 * default name) reads 主人 and the friend's own row says （我）.
 */
import type { ChannelMember } from '../channel-source.ts'
import type { T } from '../task-board.ts'

const OWNER = 'owner' // the owner's member id (page.html renderMembers m.id === 'owner')
const OWNER_DEFAULT = '我' // the owner's default name (plugin.mjs:165 ownerName), which on a friend's page reads 主人

/** The name a person shows under on this page. */
export function personName(m: ChannelMember, me: string | undefined, t: T): string {
  if (me !== undefined && m.id === me && m.id !== OWNER) return t('guestMe', { name: m.name })
  if (m.id === OWNER && me !== undefined && me !== OWNER && m.name === OWNER_DEFAULT) return t('guestOwner')
  return m.name
}

/** People of this channel then invited friends (not repeated), each under its shown name. */
export function peopleOf(humans: readonly ChannelMember[], guests: readonly ChannelMember[] | undefined, me: string | undefined, t: T): ChannelMember[] {
  const seen = new Set(humans.map(m => m.id))
  return [...humans, ...(guests ?? []).filter(g => !seen.has(g.id)).map(g => ({ ...g, kind: 'human' as const }))]
    .map(m => ({ ...m, name: personName(m, me, t) }))
}
