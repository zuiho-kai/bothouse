/**
 * #2404 / #2434: the three places the guide shows up.
 * - GuideCard: the 新手引导 card at the top of the message log, with 「新手引导 · 已完成 x/y」,
 *   a progress bar, and × in its head (stays at the top of the log until the user clicks ×).
 * - InstallDialog: 添加 AI 队友, the install list on its own (old openInstallList), with 自定义添加 → MemberDialog.
 * - GuideFoot: the bottom-left CLI readiness line of the channel column (reopening the guide lives in the gear menu and /guide).
 */
import type { ReactNode } from 'react'
import type { TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { NS } from '../locales.ts'
import type { GuideData } from './cli-source.ts'
import type { CliCard } from './guide-model.ts'
import type { ChannelMember } from '../channel-source.ts'
import { CliRow, type RowHandlers, type RowUi } from './CliRow.tsx'
import pageCss from '../ChannelsPage.module.css'
import css from './Guide.module.css'

type T = TranslateNS<typeof NS>

interface RowsProps {
  readonly cards: readonly CliCard[]
  readonly more: readonly CliCard[]
  readonly data: GuideData
  readonly ui: Readonly<Record<string, RowUi>>
  readonly on: RowHandlers
  readonly t: T
}

const NO_UI: RowUi = {}

/** The listed CLIs, then 更多命令行（N 个） folded. */
function Rows({ cards, more, data, ui, on, t }: RowsProps) {
  return (
    <>
      <ul className={css.rows}>
        {cards.map(card => <CliRow key={card.cli} card={card} data={data} ui={ui[card.cli] ?? NO_UI} on={on} t={t} />)}
      </ul>
      {more.length > 0 && (
        <details className={css.more}>
          <summary>{t('guideMore', { count: String(more.length) })}</summary>
          <ul className={css.rows}>
            {more.map(card => <CliRow key={card.cli} card={card} data={data} ui={ui[card.cli] ?? NO_UI} on={on} t={t} />)}
          </ul>
        </details>
      )}
    </>
  )
}

function Rescan({ data, onCheck, t }: { readonly data: GuideData; readonly onCheck: () => void; readonly t: T }) {
  const fresh = !data.checking && data.checkedAt > 0 && Date.now() - data.checkedAt < 2000
  return (
    <button type="button" className={pageCss.secondaryButton} disabled={data.checking} aria-busy={data.checking || undefined} onClick={onCheck}>
      {data.checking && <span className="bh-spinner" aria-hidden="true" />}
      {data.checking ? t('guideWaitChecking') : fresh ? t('guideChecked') : t('guideRescan')}
    </button>
  )
}

/** #2731 选主 bot: the connected AI members to pick from, the current primary, and the pick. */
export interface PrimaryStep {
  readonly choices: readonly ChannelMember[]
  readonly leadId: string | null
  readonly done: boolean
  /** The member id whose pick is on its way. */
  readonly busy: string
  readonly error: string
  /** undefined when the host can not set it (the row then only says who it is). */
  readonly onPick: ((id: string) => void) | undefined
}

function PrimaryRow({ primary, t }: { readonly primary: PrimaryStep; readonly t: T }) {
  const { choices, leadId, done, busy, error, onPick } = primary
  const current = choices.find(m => m.id === leadId)
  const desc = choices.length === 0 ? t('guidePrimaryNone')
    : choices.length === 1 ? t('guidePrimaryOnly', { name: choices[0]!.name })
    : done && current !== undefined ? t('guidePrimaryDone', { name: current.name })
    : t('guidePrimaryDesc')
  return (
    <li className={css.row} data-step="primary">
      <div className={css.rowHead}>
        <div className={css.rowMain}>
          <span className={css.stepIcon} aria-hidden="true">★</span>
          <span className={css.rowText}>
            <span className={css.rowTitle}>{t('guidePrimaryTitle')}</span>
            <span className={css.rowDesc}>{desc}</span>
          </span>
        </div>
        {done && <span className={css.done}>✓</span>}
      </div>
      {choices.length > 1 && (
        <div className={css.choices} role="radiogroup" aria-label={t('guidePrimaryTitle')} data-primary-choices="">
          {choices.map(m => {
            const on = m.id === leadId
            return (
              <button key={m.id} type="button" role="radio" aria-checked={on} data-member={m.id}
                className={on ? css.primary : css.secondary} disabled={onPick === undefined || busy !== ''}
                onClick={() => { if (!on || !done) onPick?.(m.id) }}>
                {busy === m.id ? t('guidePrimarySaving') : m.name}
              </button>
            )
          })}
        </div>
      )}
      {error !== '' && <p className={css.rowDesc} role="alert">{error}</p>}
    </li>
  )
}

interface CardProps extends RowsProps {
  readonly progress: { readonly done: number; readonly total: number }
  /** #2731 选主 bot. */
  readonly primary: PrimaryStep
  /** The 发第一条消息 line, when a member is connected. */
  readonly firstText: string | undefined
  readonly talked: boolean
  /** #3119: the card folds to its head row so it stops filling the chat area. */
  readonly folded?: boolean
  readonly onToggleFold?: () => void
  readonly onFill: (text: string) => void
  readonly onCheck: () => void
  readonly onClose: () => void
}

/** The 新手引导 card at the top of the log. */
export function GuideCard({ progress, primary, firstText, talked, folded = false, onToggleFold, onFill, onCheck, onClose, ...rows }: CardProps) {
  const { data, t } = rows
  const percent = progress.total === 0 ? 0 : Math.round(progress.done / progress.total * 100)
  return (
    <section className={css.card} aria-label={t('guideProgress', { done: String(progress.done), total: String(progress.total) })} data-guide-card="">
      <header className={css.cardHead}>
        <div className={css.progressBox}>
          <span className={css.progressLabel}>{t('guideProgress', { done: String(progress.done), total: String(progress.total) })}</span>
          <span className={css.bar} role="progressbar" aria-valuemin={0} aria-valuemax={progress.total} aria-valuenow={progress.done}>
            <span className={css.barFill} style={{ width: `${percent}%` }} />
          </span>
        </div>
        {onToggleFold !== undefined && (
          <button type="button" className={css.fold} title={t(folded ? 'guideUnfold' : 'guideFold')} aria-label={t(folded ? 'guideUnfold' : 'guideFold')} aria-expanded={!folded} onClick={onToggleFold}>
            {folded ? '▸' : '▾'}
          </button>
        )}
        <button type="button" className={css.close} title={t('guideClose')} aria-label={t('guideClose')} onClick={onClose}>×</button>
      </header>
      {!folded && <>
      <h3 className={css.welcome}>{t('guideWelcome')}</h3>
      <p className={css.intro}>{t('guideIntro')}</p>
      <Rows {...rows} />
      <ul className={css.rows}>
        <PrimaryRow primary={primary} t={t} />
        <li className={css.row} data-step="first">
          <div className={css.rowHead}>
            {firstText !== undefined && !talked
              ? <button type="button" className={css.rowMain} onClick={() => { onFill(firstText) }}>
                  <span className={css.stepIcon} aria-hidden="true">✎</span>
                  <span className={css.rowText}>
                    <span className={css.rowTitle}>{t('guideFirstTitle')}</span>
                    <span className={css.rowDesc}>{t('guideFirstDesc', { text: firstText })}</span>
                  </span>
                </button>
              : <div className={css.rowMain}>
                  <span className={css.stepIcon} aria-hidden="true">✎</span>
                  <span className={css.rowText}>
                    <span className={css.rowTitle}>{t('guideFirstTitle')}</span>
                    <span className={css.rowDesc}>{talked ? t('guideFirstDone') : t('guideFirstNone')}</span>
                  </span>
                </div>}
            {talked && <span className={css.done}>✓</span>}
          </div>
        </li>
      </ul>
      <div className={css.cardFoot}><Rescan data={data} onCheck={onCheck} t={t} /></div>
      </>}
    </section>
  )
}

interface DialogProps extends RowsProps {
  /** #2800: the heartbeat of the members added here. */
  readonly heartbeat?: ReactNode
  readonly onCheck: () => void
  readonly onCustom: () => void
  readonly onClose: () => void
}

/** 添加 AI 队友: the install list in a dialog. */
export function InstallDialog({ heartbeat, onCheck, onCustom, onClose, ...rows }: DialogProps) {
  const { data, t } = rows
  return (
    <div className={`${pageCss.dialogBackdrop} bh-motion-overlay`} onMouseDown={(event) => { if (event.target === event.currentTarget) onClose() }}>
      <section className={`${pageCss.dialog} ${css.installDialog} bh-motion-modal`} role="dialog" aria-modal="true" aria-label={t('guideInstallTitle')} data-install-dialog="">
        <header className={css.dialogHead}>
          <h2 className={pageCss.dialogTitle}>{t('guideInstallTitle')}</h2>
          <button type="button" className={css.close} title={t('guideInstallClose')} aria-label={t('guideInstallClose')} onClick={onClose}>×</button>
        </header>
        <p className={css.intro}>{t('guideInstallSub')}</p>
        <Rows {...rows} />
        {heartbeat}
        <div className={css.dialogFoot}>
          <button type="button" className={css.linkButton} onClick={onCustom}>{t('guideInstallCustom')}</button>
          <Rescan data={data} onCheck={onCheck} t={t} />
        </div>
      </section>
    </div>
  )
}

interface FootProps {
  readonly readiness: { readonly ready: number; readonly installed: number; readonly total: number }
  /** The readiness line (hidden while the card is open, like the old page). */
  readonly showReadiness: boolean
  readonly onInstall: () => void
  readonly t: T
}

/** Bottom of the channel column. */
export function GuideFoot({ readiness, showReadiness, onInstall, t }: FootProps) {
  if (!showReadiness) return null
  const all = readiness.ready === readiness.total
  return (
    <div className={css.foot} data-guide-foot="">
      <button type="button" className={css.footLine} title={t('guideFootTitleInstall')} onClick={onInstall}>
        <span className={all ? css.dotOk : css.dot} aria-hidden="true" />
        {all
          ? t('guideFootReadyAll', { ready: String(readiness.ready), total: String(readiness.total) })
          : t('guideFootReady', { installed: String(readiness.installed), total: String(readiness.total), ready: String(readiness.ready) })}
      </button>
    </div>
  )
}
