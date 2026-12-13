/**
 * A member's permission request (#120): one title line (who, which tool), the
 * command, then the buttons in a row under it — or the outcome once decided.
 * The card JSON is written by dsh/collab/cloudweb.mjs; the decision goes to
 * POST collab/api/messages/{id}/permission, and the updated card arrives back
 * as a `message` event, so the state shown here always comes from the server.
 */
import { useState, type ReactNode } from 'react'
import type { TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { PermissionDecision } from './channel-source.ts'
import type { NS } from './locales.ts'
import css from './ChannelsPage.module.css'

type T = TranslateNS<typeof NS>

/** Permission card metadata as stored in `ChannelMessage.card`. */
export interface PermissionCardData {
  readonly kind: 'permission' | 'question'
  readonly state: 'pending' | 'allowed' | 'denied' | 'allowed_all' | 'allowed_channel' | 'expired' | 'answered'
  readonly actions: readonly { readonly decision: PermissionDecision; readonly label: string }[]
  readonly decided_by?: 'button' | 'text'
  /** What the tool will do, in plain words (#3207 C); bridge tools carry it as their approval line. */
  readonly purpose?: string
}

const STATE_TEXT = { allowed: 'permAllowed', denied: 'permDenied', allowed_all: 'permAllowedAll', allowed_channel: 'permAllowedChannel', expired: 'permExpired', answered: 'questionAnswered' } as const

/**
 * The bridge's prompt (core/i18n.go MsgPermissionPrompt) is a heading, a line
 * naming the tool in bold, and the input in a fence — the same shape in every
 * language. Text of any other shape yields `undefined` and is shown as written.
 */
export function parsePermissionText(text: string): { tool: string; command: string } | undefined {
  const fence = /```[^\n]*\n([\s\S]*?)\n?```/.exec(text)
  if (fence === null) return undefined
  const bold = [...text.slice(0, fence.index).matchAll(/\*\*([^*\n]+)\*\*/g)]
  const tool = bold.length > 1 ? bold.at(-1)?.[1] : undefined
  const command = fence[1]
  return tool === undefined || command === undefined ? undefined : { tool, command }
}

// Allow once is the solid one and comes first; the others share one outlined style, deny last.
const ALLOWS: readonly PermissionDecision[] = ['allow', 'allow_all', 'allow_channel']

export function PermissionCard({ messageId, name, text, card, avatar, fallback, t, onDecide }: {
  messageId: number
  /** Who asks. */
  name: string
  /** The request as the bridge wrote it. */
  text: string
  card: PermissionCardData
  avatar?: ReactNode
  /** The request rendered as written, for text `parsePermissionText` does not recognise. */
  fallback: ReactNode
  t: T
  onDecide: (messageId: number, decision: PermissionDecision) => Promise<void>
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | undefined>(undefined)
  const question = card.kind === 'question'
  const parsed = question ? undefined : parsePermissionText(text)
  const decide = (decision: PermissionDecision): void => {
    if (busy) return
    setBusy(true)
    setError(undefined)
    onDecide(messageId, decision)
      .catch((e: unknown) => { setError(e instanceof Error ? e.message : String(e)) })
      .finally(() => { setBusy(false) })
  }
  const actions = question ? card.actions : [
    ...ALLOWS.flatMap(d => card.actions.filter(a => a.decision === d)),
    ...card.actions.filter(a => !ALLOWS.includes(a.decision) && a.decision !== 'deny'),
    ...card.actions.filter(a => a.decision === 'deny'),
  ]
  return (
    <div className={css.permCard} data-state={card.state}>
      <div className={css.permTitle}>
        {avatar}
        <span className={css.permTitleText}>{question ? t('questionAsks', { name }) : parsed === undefined ? t('permAsks', { name }) : t('permTitle', { name, tool: parsed.tool })}</span>
        {card.state !== 'pending' && (
          <span className={css.permStatus} role="status">
            {t(STATE_TEXT[card.state])}
            {card.decided_by === 'text' && ` ${t('permByText')}`}
          </span>
        )}
      </div>
      {card.purpose !== undefined
        ? <div className={css.permPurpose}>{card.purpose}</div>
        : parsed === undefined ? fallback : <pre className={css.permCommand}>{parsed.command}</pre>}
      {card.state === 'pending' && (
        <div className={css.permActions}>
          {actions.map(a => (
            <button
              key={a.decision}
              type="button"
              className={a.decision === 'allow' ? css.primaryButton : css.secondaryButton}
              title={a.decision === 'allow_all' ? t('permAllowAllScope') : a.decision === 'allow_channel' ? t('permAllowChannelScope') : undefined}
              disabled={busy}
              aria-busy={busy || undefined}
              onClick={() => { decide(a.decision) }}
            >
              {busy && <span className="bh-spinner" aria-hidden="true" />}
              {a.decision === 'allow' ? t('permAllowOnce') : a.decision === 'allow_all' ? t('permAllowSession') : a.decision === 'allow_channel' ? t('permAllowChannel') : a.label}
            </button>
          ))}
          {error !== undefined && <div className="bh-feedback" data-tone="error" role="alert">{error}</div>}
        </div>
      )}
    </div>
  )
}
