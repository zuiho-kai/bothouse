/**
 * #2404: what the 新手引导 and the install list show, from the guide slice and the members. Pure functions,
 * ported from the old page (dsh/collab/page.html cliCard, cliCards, moreCards, starters, aiPromptText, renderFoot).
 */
import type { ChannelMember, ChannelMessage } from '../channel-source.ts'
import type { CliCheck, CliStatus } from './cli-source.ts'

/** The four listed first (DSH CLI since 12-04); the rest under 更多命令行. Gemini CLI is not shown any more (user 12-06: Google stopped serving personal accounts; the adapter stays). */
export const GUIDE_CLIS = ['claude', 'codex', 'antigravity', 'dsh'] as const

/** = dsh/collab/roster.mjs CLI_NAMES; the check's `all[].label` wins when it has one. */
export const CLI_LABEL: Readonly<Record<string, string>> = {
  claude: 'Claude Code', codex: 'Codex CLI', gemini: 'Gemini CLI', antigravity: 'Antigravity CLI', dsh: 'DSH CLI', deepseek: 'DeepSeek',
}

/** Each CLI's own icon, as served from dsh/collab/avatars (the old page's BRAND + avatarFamily for a cli). */
const BRAND_OF: Readonly<Record<string, string>> = {
  claude: 'brand-claude', codex: 'brand-openai', dsh: 'brand-deepseek', deepseek: 'brand-deepseek', gemini: 'brand-gemini', antigravity: 'brand-antigravity', grok: 'brand-grok',
  opencode: 'brand-opencode', cursor: 'brand-cursor', copilot: 'brand-copilot', kimi: 'brand-kimi', qoder: 'brand-qoder', iflow: 'brand-iflow', pi: 'brand-pi', workbuddy: 'brand-workbuddy',
}

/** `collab/avatars/<slug>.png` for a CLI, or undefined when it has no icon. */
export function cliIcon(cli: string): string | undefined {
  const slug = BRAND_OF[cli]
  return slug === undefined ? undefined : `collab/avatars/${slug}.png`
}

export type CliKind = 'scan' | 'missing' | 'login' | 'connect' | 'unknown' | 'offline' | 'ready'

/** One row: one CLI, where it stands, and the member that runs on it. */
export interface CliCard {
  readonly cli: string
  readonly label: string
  readonly kind: CliKind
  readonly member?: ChannelMember
}

export const agentOf = (members: readonly ChannelMember[], cli: string): ChannelMember | undefined =>
  members.find(m => m.kind !== 'human' && (m.cli as string | undefined) === cli)

export function cliLabel(check: CliCheck | null, cli: string): string {
  return check?.all?.find(a => a.cli === cli)?.label ?? CLI_LABEL[cli] ?? cli
}

/** Old page cliCard: installed? logged in? a member yet? */
export function cliCard(check: CliCheck | null, members: readonly ChannelMember[], cli: string): CliCard {
  const member = agentOf(members, cli)
  const label = cliLabel(check, cli)
  if (check === null || (check.error && !check.all && !check.clis.length)) return { cli, label, kind: 'scan', member }
  const c: CliStatus | undefined = check.all?.find(x => x.cli === cli) ?? check.clis.find(x => x.cli === cli)
  if (c?.installed !== true) return { cli, label, kind: 'missing', member }
  if ((member?.login !== undefined && member.login !== '') || c.login === 'not_logged_in') return { cli, label, kind: 'login', member }
  if (member === undefined && !check.clis.some(x => x.cli === cli)) return { cli, label, kind: 'connect' }
  if (c.login !== 'logged_in') return { cli, label, kind: 'unknown', member }
  if (!member) return { cli, label, kind: 'scan' }
  if (!member.online || member.error) return { cli, label, kind: 'offline', member }
  return { cli, label, kind: 'ready', member }
}

/** The rows listed first: the four. */
export function cliCards(check: CliCheck | null, members: readonly ChannelMember[]): CliCard[] {
  return GUIDE_CLIS.map(cli => cliCard(check, members, cli))
}

/** Supported by the bridge but not offered in the guide (user 12-06「接入代码先保留吧 只是不展示了」). */
const HIDDEN_CLIS: ReadonlySet<string> = new Set(['gemini'])

/** 更多命令行: every other CLI the bridge supports. */
export function moreCards(check: CliCheck | null, members: readonly ChannelMember[]): CliCard[] {
  const top = new Set(cliCards(check, members).map(c => c.cli))
  return (check?.all ?? []).filter(a => !top.has(a.cli) && !HIDDEN_CLIS.has(a.cli)).map(a => cliCard(check, members, a.cli))
}

/**
 * #2731 选主 bot: the AI members this user actually connected (no CLI is assumed: user 12-10「用户不准备接入claude code也设为主bot」).
 * External chat bots never lead (hub.mjs selectedPrimaryMember).
 */
export function primaryChoices(members: readonly ChannelMember[]): ChannelMember[] {
  return members.filter(m => m.kind !== 'human' && m.external !== true)
}

/**
 * #2733 返工: 选主 bot lists only the AI that is really connected. A CLI found on first start is a member before it is
 * logged in (or before 接 API), so a member on a listed CLI counts only when its row reads ready; members on something
 * not listed (a model member) count as they are.
 */
export function connectedChoices(cards: readonly CliCard[], members: readonly ChannelMember[]): ChannelMember[] {
  const byCli = new Map(cards.map(c => [c.cli, c]))
  return primaryChoices(members).filter((m) => {
    const card = byCli.get((m.cli as string | undefined) ?? '')
    return m.online && !m.error && !m.login && (card === undefined || card.kind === 'ready')
  })
}

/** 选主 bot is done once the user picked one of them, or by itself when only one is connected. */
export function primaryDone(choices: readonly ChannelMember[], leadId: string | null | undefined, picked: boolean): boolean {
  if (choices.length === 1) return true
  return picked && choices.some(m => m.id === leadId)
}

/** Someone (the owner or a member) has said something in this channel; system notices do not count. */
export const talked = (messages: readonly ChannelMessage[]): boolean => messages.some(m => m.author_kind !== 'system')

/**
 * #2733 the guide walks one step at a time (user 12-10「应该改成一步步的，现在用户根本不知道那些是下一步」):
 * 接上一个 AI → 选主 bot (done by itself with one AI) → 谁来接话 (#2734, only with two or more AIs) → 发第一条消息.
 * The current step is the first one not done; finished steps fold to ✓, later ones only show their title.
 */
export type GuideStepId = 'ai' | 'primary' | 'gate' | 'first'

export interface GuideStep {
  readonly id: GuideStepId
  readonly done: boolean
}

export interface GuideStepsInput {
  readonly aiDone: boolean
  readonly primaryDone: boolean
  /**
   * #2734 谁来接话 is listed: two or more AIs are connected (user 12-10「等用户接上第二个 AI 时，引导里再冒出「谁来接话」这一步」
   * →「加上」). With one AI there is nobody to choose between.
   */
  readonly gate?: boolean
  readonly gateDone?: boolean
  readonly talked: boolean
}

export function guideSteps({ aiDone, primaryDone, gate = false, gateDone = false, talked }: GuideStepsInput): { steps: GuideStep[]; current: number } {
  const steps: GuideStep[] = [
    { id: 'ai', done: aiDone },
    // Nobody to pick before an AI is connected: the step waits its turn instead of passing.
    { id: 'primary', done: aiDone && primaryDone },
  ]
  if (gate) steps.push({ id: 'gate', done: gateDone })
  steps.push({ id: 'first', done: talked })
  return { steps, current: steps.findIndex(s => !s.done) }
}

/**
 * 接上一个 AI is done once a CLI row reads ready, or an AI member runs on something other than a listed CLI (a model member).
 * A CLI found on first start is added as a member before it is logged in, so a member alone does not count.
 */
export function aiConnected(cards: readonly CliCard[], choices: readonly ChannelMember[]): boolean {
  return connectedNames(cards, choices).length > 0
}

/** Who 接上一个 AI counts as connected, for its ✓ line: ready CLI rows, then AI members not on a listed CLI. */
export function connectedNames(cards: readonly CliCard[], choices: readonly ChannelMember[]): string[] {
  const listed = new Set(cards.map(c => c.cli))
  return [...cards.filter(c => c.kind === 'ready').map(c => c.member?.name ?? c.label), ...choices.filter(m => !listed.has((m.cli as string | undefined) ?? '')).map(m => m.name)]
}

/** Step 1 lists only what this machine can use now (installed); the rest go under 更多. */
export function splitUsable(cards: readonly CliCard[], more: readonly CliCard[]): { usable: CliCard[]; later: CliCard[] } {
  const all = [...cards, ...more]
  return { usable: all.filter(c => c.kind !== 'missing'), later: all.filter(c => c.kind === 'missing') }
}

/** The one row in step 1 that gets the main button: the first usable row the user can act on. */
export function nextCli(usable: readonly CliCard[]): string | undefined {
  return (usable.find(c => c.kind === 'connect') ?? usable.find(c => c.kind === 'login'))?.cli
}

/** The bottom-left line (old renderFoot): installed of listed, and how many can be used. */
export function readiness(cards: readonly CliCard[]): { ready: number; installed: number; total: number } {
  return { ready: cards.filter(c => c.kind === 'ready').length, installed: cards.filter(c => c.kind !== 'missing' && c.kind !== 'scan').length, total: cards.length }
}

/** 发第一条消息: a line that @-mentions the main bot (#2731), else a connected member (old page starters()[0]). */
export function firstMessage(members: readonly ChannelMember[], leadId?: string | null): string | undefined {
  const agents = members.filter(m => m.kind !== 'human')
  if (agents.length === 0) return undefined
  const a = agents.find(m => m.id === leadId) ?? ['claude', 'codex', 'antigravity', 'gemini'].map(cli => agentOf(members, cli)).find(Boolean) ?? agents[0]!
  return a.name
}
