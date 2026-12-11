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

export type CliKind = 'scan' | 'missing' | 'login' | 'connect' | 'ready'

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
  if (check === null) return { cli, label, kind: 'scan', member }
  const c: CliStatus | undefined = check.all?.find(x => x.cli === cli) ?? check.clis.find(x => x.cli === cli)
  if (c?.installed !== true) return { cli, label, kind: 'missing', member }
  if ((member?.login !== undefined && member.login !== '') || c.login === 'not_logged_in') return { cli, label, kind: 'login', member }
  if (member === undefined) return { cli, label, kind: check.clis.some(x => x.cli === cli) ? 'scan' : 'connect' }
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

/** 选主 bot is done once the user picked one of them, or by itself when only one is connected. */
export function primaryDone(choices: readonly ChannelMember[], leadId: string | null | undefined, picked: boolean): boolean {
  if (choices.length === 1) return true
  return picked && choices.some(m => m.id === leadId)
}

/** Someone (the owner or a member) has said something in this channel; system notices do not count. */
export const talked = (messages: readonly ChannelMessage[]): boolean => messages.some(m => m.author_kind !== 'system')

/**
 * The guide's counted steps: 连接一个 AI 队友, 选主 bot (#2731) and 发第一条消息 (the old page folded the guide once both were true,
 * #2353 走查 19: with one CLI installed the others stay 未安装 for good, so 「all ready」 can not be the bar).
 */
export function guideProgress(cards: readonly CliCard[], messages: readonly ChannelMessage[], primary = false): { done: number; total: number } {
  const steps = [cards.some(c => c.kind === 'ready'), primary, talked(messages)]
  return { done: steps.filter(Boolean).length, total: steps.length }
}

/** The bottom-left line (old renderFoot): installed of listed, and how many can be used. */
export function readiness(cards: readonly CliCard[]): { ready: number; installed: number; total: number } {
  return { ready: cards.filter(c => c.kind === 'ready').length, installed: cards.filter(c => c.kind !== 'missing').length, total: cards.length }
}

/** 发第一条消息: a line that @-mentions the main bot (#2731), else a connected member (old page starters()[0]). */
export function firstMessage(members: readonly ChannelMember[], leadId?: string | null): string | undefined {
  const agents = members.filter(m => m.kind !== 'human')
  if (agents.length === 0) return undefined
  const a = agents.find(m => m.id === leadId) ?? ['claude', 'codex', 'antigravity', 'gemini'].map(cli => agentOf(members, cli)).find(Boolean) ?? agents[0]!
  return a.name
}
