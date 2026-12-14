// #2404: the old page's #2279 / #2351 card rules (were tested against dsh/collab/page.html), now on guide-model.ts.
import { expect, it } from 'vitest'
import type { ChannelMember } from '../src/client/channel-source.ts'
import type { CliCheck } from '../src/client/guide/cli-source.ts'
import { cliCards, cliIcon, moreCards } from '../src/client/guide/guide-model.ts'

const members = [
  { id: 'g', kind: 'agent', cli: 'gemini', name: 'Gemini CLI', online: false },
  { id: 'c', kind: 'agent', cli: 'claude', name: 'Claude Code', online: true },
] as unknown as ChannelMember[]

it('#2279 four cards, never Gemini CLI (not shown, even when installed); a missing CLI is never the ready member', () => {
  const check: CliCheck = { clis: [
    { cli: 'claude', installed: true, login: 'logged_in' }, { cli: 'codex', installed: false, login: null },
    { cli: 'antigravity', installed: false, login: null }, { cli: 'gemini', installed: false, login: null },
  ] } as CliCheck
  let cards = cliCards(check, members)
  expect(cards.map(c => c.cli), 'a Gemini member alone does not bring the Gemini card').toEqual(['claude', 'codex', 'antigravity', 'dsh'])
  for (const c of cards.filter(c => c.cli !== 'claude')) expect(c.kind).toBe('missing')
  const on = { clis: check.clis.map(c => c.cli === 'gemini' ? { ...c, installed: true } : c) } as CliCheck
  cards = cliCards(on, members)
  expect(cards.map(c => c.cli)).toEqual(['claude', 'codex', 'antigravity', 'dsh'])
  expect(cards[0]!.kind).toBe('ready')
  expect(cliIcon('antigravity')).toBe('collab/avatars/brand-antigravity.png')
})

it('#2351 更多命令行 = the bridge list (check.all) minus the cards above; an installed one offers 连接', () => {
  const all = ['claude', 'codex', 'antigravity', 'dsh', 'gemini', 'opencode', 'cursor', 'zed-fake']
    .map(cli => ({ cli, label: cli, installed: cli === 'cursor' || cli === 'gemini', login: null }))
  const check = { clis: [], all } as unknown as CliCheck
  expect(moreCards(check, members).map(c => [c.cli, c.kind])).toEqual([['opencode', 'missing'], ['cursor', 'connect'], ['zed-fake', 'missing']])  // gemini is installed but hidden
  expect(cliCards(check, members).find(c => c.cli === 'dsh')!.kind).toBe('missing')
})
