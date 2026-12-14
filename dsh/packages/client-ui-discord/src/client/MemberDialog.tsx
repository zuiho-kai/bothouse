/**
 * Add one channel member. It asks one thing only: which role to connect (DSH, or a CLI installed on this machine);
 * the name follows the software and the avatar is matched from it (#1798, user: 「最多搞个这个接入角色选择」
 * 「人设 名字 头像啥的都进阶玩法」). Editing a member is the member card (MemberPopout.tsx). Submission goes through
 * the injected action; the host's refusal is shown inline.
 */
import { useEffect, useState, type FormEvent } from 'react'
import type { TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { ChannelMember, LocalCli, MemberInput } from './channel-source.ts'
import { errorText } from './channel-source.ts'
import type { NS } from './locales.ts'
import { HeartbeatRow } from '../shared/HeartbeatControl.tsx'
import css from './ChannelsPage.module.css'

/**
 * DSH first, then the local CLIs (user request 2026-10-23). Gemini CLI is not offered (user 12-06: Google stopped
 * serving it to personal accounts on 2026-06-18; Antigravity CLI replaces it).
 */
const ROLE_CHOICES: readonly { readonly cli: string; readonly label: string }[] = [
  { cli: '', label: 'DSH' },
  { cli: 'claude', label: 'Claude Code' },
  { cli: 'codex', label: 'Codex' },
  { cli: 'antigravity', label: 'Antigravity' },
]

/** @returns a modal form. */
export function MemberDialog({ members = [], standalone, listClis, onSubmit, onClose, t }: {
  readonly members?: readonly ChannelMember[]
  /** #2404: run without DSH, where there is no DSH member to add. */
  readonly standalone?: boolean
  readonly listClis: () => Promise<readonly LocalCli[]>
  readonly onSubmit: (input: MemberInput) => Promise<void>
  readonly onClose: () => void
  readonly t: TranslateNS<typeof NS>
}) {
  const [picked, setCli] = useState<string>()
  const [clis, setClis] = useState<readonly LocalCli[]>()
  const choices = ROLE_CHOICES.filter(c => c.cli !== '' || standalone !== true)
  const cli = picked ?? choices.find(c => c.cli === '' || clis?.some(l => l.cli === c.cli))?.cli
  const [wake, setWake] = useState(0)
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)

  // Detect the local CLIs once; the list greys out what is missing.
  useEffect(() => {
    let live = true
    listClis().then((found) => { if (live) setClis(Array.isArray(found) ? found : []) }).catch((reason: unknown) => {
      if (live) { setClis([]); setError(errorText(reason, t)) }
    })
    return () => { live = false }
  }, [listClis])

  const submit = (event: FormEvent): void => {
    event.preventDefault()
    if (busy || cli === undefined) return
    setBusy(true)
    setError(undefined)
    const backend = ROLE_CHOICES.find(c => c.cli === cli)!.label
    // #3184: the service refuses a name equal to another member's id too (roster.mjs validate).
    const used = new Set(members.flatMap(m => [m.name.toLowerCase(), m.id.toLowerCase()]))
    let name = backend
    for (let n = 2; used.has(name.toLowerCase()); n++) name = `${backend}-${n}`
    const base = { name, nameCustomized: false, persona: '', avatar: '' }
    const input: MemberInput = cli === ''
      ? { ...base, model: null }
      : { ...base, cli, permissionPreset: 'workspace-write', ...(cli === 'claude' ? { model: null } : {}) }
    onSubmit(wake === 0 ? input : { ...input, heartbeat: { interval_mins: wake } }).then(onClose).catch((reason: unknown) => { setError(errorText(reason, t, 'member', name)) }).finally(() => { setBusy(false) })
  }

  return (
    <div className={`${css.dialogBackdrop} bh-motion-overlay`} onMouseDown={(event) => { if (event.target === event.currentTarget) onClose() }}>
      <form className={`${css.dialog} bh-motion-modal`} role="dialog" aria-modal="true" aria-label={t('memberDialogAdd')} onSubmit={submit} onKeyDown={(event) => { if (event.key === 'Escape') onClose() }}>
        <h2 className={css.dialogTitle}>{t('memberDialogAdd')}</h2>
        <div className={css.field} role="radiogroup" aria-label={t('memberRole')}>
          <span>{clis === undefined ? t('memberCliLoading') : t('memberRole')}</span>
          <span className={css.choiceRow}>
            {choices.map(({ cli: id, label }) => {
              const found = clis?.find(l => l.cli === id)
              const missing = id !== '' && found === undefined
              return (
                <label key={id || 'dsh'} className={css.choice} title={found?.path}>
                  <input type="radio" name="member-role" value={id || 'dsh'} checked={cli === id} disabled={missing} onChange={() => { setCli(id); setError(undefined) }} />
                  {missing && clis !== undefined ? `${label} (${t('memberCliMissing')})` : label}
                </label>
              )
            })}
          </span>
        </div>
        <HeartbeatRow id="new-member-heartbeat" mins={wake} onChange={setWake} t={t} />
        {error !== undefined && <div className="bh-feedback" data-tone="error" role="alert">{error}</div>}
        <div className={css.dialogActions}>
          <button type="button" className={css.secondaryButton} onClick={onClose}>{t('cancel')}</button>
          <button type="submit" className={css.primaryButton} disabled={busy || cli === undefined} aria-busy={busy || undefined}>
            {busy && <span className="bh-spinner" aria-hidden="true" />}
            {t('memberAddConfirm')}
          </button>
        </div>
      </form>
    </div>
  )
}
