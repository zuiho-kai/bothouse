/**
 * #2404: 账号与登录, moved from the old page's member column (dsh/collab/page.html accountNodes, #2230).
 * GET collab/api/accounts lists each CLI the members run on; picking one POSTs accounts/select, and
 * ＋ 添加账号 first says what happens (#2353 走查 8), then POSTs accounts/add, which opens the CLI's
 * login in the browser. The list is read again when `tick` changes (each state read, i.e. stream
 * open, and each `accounts` event) and when the member count changes, as the old page did.
 */
import { useCallback, useEffect, useState } from 'react'
import type { ChannelActions, CliAccounts } from '../channel-source.ts'
import type { T } from '../task-board.ts'
import { ConfirmDialog } from './ConfirmDialog.tsx'
import css from './panels.module.css'

export interface AccountsCardProps {
  readonly listAccounts: NonNullable<ChannelActions['listAccounts']>
  readonly selectAccount: NonNullable<ChannelActions['selectAccount']>
  readonly addAccount: NonNullable<ChannelActions['addAccount']>
  readonly roomId: number | undefined
  /** Read the list again when this changes (ChannelSnapshot.accountsTick). */
  readonly tick: number | undefined
  /** Member count: a new or removed CLI member changes which CLIs are listed. */
  readonly memberCount: number
  readonly t: T
}

export function AccountsCard({ listAccounts, selectAccount, addAccount, roomId, tick, memberCount, t }: AccountsCardProps) {
  const [clis, setClis] = useState<readonly CliAccounts[]>([])
  const [status, setStatus] = useState<Readonly<Record<string, { tone: 'success' | 'error'; text: string }>>>({})
  const [asking, setAsking] = useState<CliAccounts | undefined>(undefined)
  const load = useCallback(async () => {
    try { setClis(await listAccounts()) } catch { setClis([]) }
  }, [listAccounts])
  useEffect(() => { void load() }, [load, tick, memberCount])
  const say = (cli: string, tone: 'success' | 'error', text: string) => { setStatus(s => ({ ...s, [cli]: { tone, text } })) }
  const pick = async (c: CliAccounts, value: string) => {
    try {
      await selectAccount(c.cli, value || null)
      say(c.cli, 'success', t('acctSwitched'))
    } catch (error) {
      say(c.cli, 'error', t('acctSwitchFailed', { error: error instanceof Error ? error.message : String(error) }))
    }
    void load()
  }
  const add = async (c: CliAccounts) => {
    try { await addAccount(c.cli, roomId) } catch (error) {
      say(c.cli, 'error', t('acctAddFailed', { error: error instanceof Error ? error.message : String(error) }))
    }
    void load()
  }
  const answer = useCallback((ok: boolean) => {
    const c = asking
    setAsking(undefined)
    if (ok && c !== undefined) void add(c)
  }, [asking]) // eslint-disable-line react-hooks/exhaustive-deps
  if (clis.length === 0) return null
  return (
    <section className={css.acctCard} aria-label={t('acctTitle')}>
      <div className={css.acctHead}>{t('acctTitle')}</div>
      {clis.map(c => {
        const id = 'acct-' + c.cli
        const feedback = status[c.cli]
        const line = c.adding === true ? t('acctAddingHint') : feedback?.text ?? ''
        return (
          <div key={c.cli} className={css.account}>
            <div className={css.acctRow}>
              <label htmlFor={id}>{c.label}</label>
              <select id={id} value={c.active ?? ''} disabled={c.adding === true} onChange={e => { void pick(c, e.currentTarget.value) }}>
                <option value="">{t('acctDefault')}</option>
                {c.accounts.map(a => <option key={a.id} value={a.id}>{a.email || a.id}</option>)}
              </select>
            </div>
            <button type="button" className={css.acctAdd} disabled={c.adding === true} aria-busy={c.adding === true || undefined} onClick={() => { setAsking(c) }}>
              {c.adding === true && <span className="bh-spinner" aria-hidden="true" />}
              {c.adding === true ? t('acctAdding') : t('acctAdd')}
            </button>
            {line !== '' && <div className="bh-feedback" data-tone={c.adding === true ? 'pending' : feedback?.tone ?? 'pending'} role={feedback?.tone === 'error' ? 'alert' : 'status'}>{line}</div>}
          </div>
        )
      })}
      {asking !== undefined && <ConfirmDialog title={t('acctAddTitle', { label: asking.label })} text={t('acctAddText', { label: asking.label })} okLabel={t('acctAddOk')} onDone={answer} t={t} />}
    </section>
  )
}
