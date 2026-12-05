/**
 * #2404: the three places the guide shows up.
 * - GuideCard: the 新手引导 card at the top of the message log (old page 1519–1577), with 「新手引导 · 已完成 x/y」,
 *   a progress bar, 稍后再说 and × in its head (the old 关闭新手引导 link was hard to find, user 12-05).
 * - InstallDialog: 添加 AI 队友, the install list on its own (old openInstallList), with 自定义添加 → MemberDialog.
 * - GuideFoot: the bottom-left line of the channel column (old renderFoot 1578–1589) plus 「新手引导 x/y」 to reopen.
 */
import type { TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { NS } from '../locales.ts'
import type { GuideData } from './cli-source.ts'
import type { CliCard } from './guide-model.ts'
import { CliRow, type RowHandlers, type RowUi } from './CliRow.tsx'
import { useCollabUrl } from '../collab-url.ts'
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
    <button type="button" className={css.secondary} disabled={data.checking} onClick={onCheck}>
      {data.checking ? t('guideWaitChecking') : fresh ? t('guideChecked') : t('guideRescan')}
    </button>
  )
}

interface CardProps extends RowsProps {
  readonly progress: { readonly done: number; readonly total: number }
  /** The 发第一条消息 line, when a member is connected. */
  readonly firstText: string | undefined
  readonly talked: boolean
  /** Show 邀请朋友，或使用手机访问 (only on this machine's own page). */
  readonly invite: boolean
  readonly onFill: (text: string) => void
  readonly onCheck: () => void
  readonly onClose: () => void
  readonly onLater: () => void
}

/** The 新手引导 card at the top of the log. */
export function GuideCard({ progress, firstText, talked, invite, onFill, onCheck, onClose, onLater, ...rows }: CardProps) {
  const { data, t } = rows
  const collabUrl = useCollabUrl()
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
        <button type="button" className={css.later} onClick={onLater}>{t('guideLater')}</button>
        <button type="button" className={css.close} title={t('guideClose')} aria-label={t('guideClose')} onClick={onClose}>×</button>
      </header>
      <h3 className={css.welcome}>{t('guideWelcome')}</h3>
      <p className={css.intro}>{t('guideIntro')}</p>
      <Rows {...rows} />
      <ul className={css.rows}>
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
                    <span className={css.rowDesc}>{talked ? (firstText !== undefined ? t('guideFirstDesc', { text: firstText }) : t('guideFirstNone')) : t('guideFirstNone')}</span>
                  </span>
                </div>}
            {talked && <span className={css.done}>✓</span>}
          </div>
        </li>
        {invite && (
          <li className={css.row} data-step="invite">
            <div className={css.rowHead}>
              <a className={css.rowMain} href={collabUrl('collab/devices')} target="_blank" rel="noreferrer">
                <span className={css.stepIcon} aria-hidden="true">⇪</span>
                <span className={css.rowText}>
                  <span className={css.rowTitle}>{t('guideInviteTitle')}</span>
                  <span className={css.rowDesc}>{t('guideInviteDesc')}</span>
                </span>
              </a>
            </div>
          </li>
        )}
      </ul>
      <div className={css.cardFoot}><Rescan data={data} onCheck={onCheck} t={t} /></div>
    </section>
  )
}

interface DialogProps extends RowsProps {
  readonly onCheck: () => void
  readonly onCustom: () => void
  readonly onClose: () => void
}

/** 添加 AI 队友: the install list in a dialog. */
export function InstallDialog({ onCheck, onCustom, onClose, ...rows }: DialogProps) {
  const { data, t } = rows
  return (
    <div className={pageCss.dialogBackdrop} onMouseDown={(event) => { if (event.target === event.currentTarget) onClose() }}>
      <section className={`${pageCss.dialog} ${css.installDialog}`} role="dialog" aria-modal="true" aria-label={t('guideInstallTitle')} data-install-dialog="">
        <header className={css.dialogHead}>
          <h2 className={pageCss.dialogTitle}>{t('guideInstallTitle')}</h2>
          <button type="button" className={css.close} title={t('guideInstallClose')} aria-label={t('guideInstallClose')} onClick={onClose}>×</button>
        </header>
        <p className={css.intro}>{t('guideInstallSub')}</p>
        <Rows {...rows} />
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
  /** 「新手引导 x/y」 when the card is closed and not finished. */
  readonly reopen: { readonly done: number; readonly total: number } | undefined
  /** The readiness line (hidden while the card is open, like the old page). */
  readonly showReadiness: boolean
  readonly onReopen: () => void
  readonly onInstall: () => void
  readonly t: T
}

/** Bottom of the channel column. */
export function GuideFoot({ readiness, reopen, showReadiness, onReopen, onInstall, t }: FootProps) {
  if (reopen === undefined && !showReadiness) return null
  const all = readiness.ready === readiness.total
  return (
    <div className={css.foot} data-guide-foot="">
      {reopen !== undefined && (
        <button type="button" className={css.footGuide} title={t('guideFootTitle')} onClick={onReopen}>
          <span>{t('guideFoot', { done: String(reopen.done), total: String(reopen.total) })}</span>
          <span className={css.bar}><span className={css.barFill} style={{ width: `${reopen.total === 0 ? 0 : Math.round(reopen.done / reopen.total * 100)}%` }} /></span>
        </button>
      )}
      {showReadiness && (
        <button type="button" className={css.footLine} title={t('guideFootTitleInstall')} onClick={onInstall}>
          <span className={all ? css.dotOk : css.dot} aria-hidden="true" />
          {all
            ? t('guideFootReadyAll', { ready: String(readiness.ready), total: String(readiness.total) })
            : t('guideFootReady', { installed: String(readiness.installed), total: String(readiness.total), ready: String(readiness.ready) })}
        </button>
      )}
    </div>
  )
}
