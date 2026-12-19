/**
 * #2404 / #2434: the three places the guide shows up.
 * - GuideCard: the 新手引导 card at the top of the message log, one step at a time (#2733): 「第 n 步，共 N 步」,
 *   a progress bar and × in its head; done steps fold to ✓, later ones show only their title.
 * - InstallDialog: 添加 AI 队友, the install list on its own (old openInstallList), with 自定义添加 → MemberDialog.
 * - GuideFoot: the bottom-left CLI readiness line of the channel column (reopening the guide lives in the gear menu and /guide).
 */
import { useState, type ReactNode } from 'react'
import type { TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { NS } from '../locales.ts'
import { GATE_MODES, type GateMode, type GuideData } from './cli-source.ts'
import type { CliCard, GuideStep, GuideStepId } from './guide-model.ts'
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
  if (data.check?.error && !data.check.all && !data.check.clis.length) return <p role="alert">{t('guideDetectionFailed')}</p>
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
  const fresh = !data.checking && !data.check?.error && data.checkedAt > 0 && Date.now() - data.checkedAt < 2000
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
  /** undefined when the host can not set it (the step then only says who it is). */
  readonly onPick: ((id: string) => void) | undefined
}

/** #2734 谁来接话: the three choices of the setup wizard's step 4, written to the bridge config. */
export interface GateStep {
  /** The mode in the bridge config now; '' unknown or mixed. */
  readonly mode: GateMode | ''
  /** Answered in the guide (the bridge's mode is then shown as the pick). */
  readonly picked: boolean
  /** 判断模型 not ready yet (还在准备 …); '' when nothing to say. */
  readonly note: string
  readonly busy: boolean
  readonly error: string
  readonly onPick: (mode: GateMode) => void
}

const GATE_LABEL: Readonly<Record<GateMode, 'guideGateAddressed' | 'guideGateSmart' | 'guideGateOff'>> = {
  addressed: 'guideGateAddressed', smart: 'guideGateSmart', off: 'guideGateOff',
}
const GATE_HINT: Readonly<Record<GateMode, 'guideGateAddressedHint' | 'guideGateSmartHint' | 'guideGateOffHint'>> = {
  addressed: 'guideGateAddressedHint', smart: 'guideGateSmartHint', off: 'guideGateOffHint',
}

/** One radio per mode with its one-line hint, then 就这样 as the step's one main button. Default 点名才回 (user 12-10). */
function GateBody({ gate, t }: { readonly gate: GateStep; readonly t: T }) {
  const [chosen, setChosen] = useState<GateMode | null>(null)
  const selected: GateMode = chosen ?? (gate.picked && gate.mode !== '' ? gate.mode : 'addressed')
  return (
    <>
      <p className={css.stepDesc}>{t('guideGateDesc')}</p>
      <div className={css.gateChoices} role="radiogroup" aria-label={t('guideGateTitle')} data-gate-choices="">
        {GATE_MODES.map(mode => (
          <button key={mode} type="button" role="radio" aria-checked={mode === selected} data-mode={mode}
            className={css.gateChoice} disabled={gate.busy} onClick={() => { setChosen(mode) }}>
            <span className={css.gateLabel}>{t(GATE_LABEL[mode])}</span>
            <span className={css.gateHint}>{t(GATE_HINT[mode])}</span>
          </button>
        ))}
      </div>
      {gate.error !== '' && <p className={css.stepDesc} role="alert">{gate.error}</p>}
      {gate.note !== '' && <p className={css.gateNote} role="status">{gate.note}</p>}
      <div className={css.stepActions}>
        <button type="button" className={pageCss.primaryButton} disabled={gate.busy} onClick={() => { gate.onPick(selected) }}>
          {gate.busy ? t('guideGateSaving') : t('guideGateConfirm')}
        </button>
      </div>
    </>
  )
}

/** #2733 step 1: the CLIs usable here (one main button), the rest folded under 更多, and 重新检测本机. */
export interface AiStep {
  readonly usable: readonly CliCard[]
  readonly later: readonly CliCard[]
  /** The row that carries the main button. */
  readonly next: string | undefined
  readonly scanning: boolean
  /** Names for the ✓ line once done. */
  readonly connected: readonly string[]
}

function AiBody({ ai, data, ui, on, t, onCheck }: Omit<RowsProps, 'cards' | 'more'> & { readonly ai: AiStep; readonly onCheck: () => void }) {
  const { usable, later, next, scanning } = ai
  if (data.check?.error && !data.check.all && !data.check.clis.length) return <><p role="alert">{t('guideDetectionFailed')}</p><Rescan data={data} onCheck={onCheck} t={t} /></>
  if (scanning) return <p className={css.stepDesc}>{t('guideDescScan')}</p>
  const visible = usable.length ? usable : later.slice(0, 1)
  const other = usable.length ? later : later.slice(1)
  const row = (card: CliCard) => <CliRow key={card.cli} card={card} data={data} ui={ui[card.cli] ?? NO_UI} on={on} t={t} emphasis={card.cli === next} />
  return (
    <>
      {data.check?.error && <p role="alert">{t('guideDetectionFailed')}</p>}
      <p className={css.stepDesc}>{usable.length > 0 ? t('guideAiDesc') : t('guideAiNone')}</p>
      <ul className={css.rows}>{visible.map(row)}</ul>
      {other.length > 0 && (
        <details className={css.more} data-guide-more="">
          <summary>{t('guideMoreLater', { count: String(other.length) })}</summary>
          <ul className={css.rows}>{other.map(row)}</ul>
        </details>
      )}
      <div className={css.stepActions}><Rescan data={data} onCheck={onCheck} t={t} /></div>
    </>
  )
}

function PrimaryBody({ primary, t }: { readonly primary: PrimaryStep; readonly t: T }) {
  const { choices, leadId, busy, error, onPick } = primary
  const [chosen, setChosen] = useState<string | null>(null)
  const selected = chosen ?? (choices.some(m => m.id === leadId) ? leadId : choices[0]?.id ?? null)
  if (choices.length < 2) {
    return <p className={css.stepDesc}>{choices.length === 0 ? t('guidePrimaryNone') : t('guidePrimaryOnly', { name: choices[0]!.name })}</p>
  }
  return (
    <>
      <p className={css.stepDesc}>{t('guidePrimaryDesc')}</p>
      <div className={css.choices} role="radiogroup" aria-label={t('guidePrimaryTitle')} data-primary-choices="">
        {choices.map(m => (
          <button key={m.id} type="button" role="radio" aria-checked={m.id === selected} data-member={m.id}
            className={css.choice} disabled={busy !== ''} onClick={() => { setChosen(m.id) }}>
            {m.name}
          </button>
        ))}
      </div>
      {error !== '' && <p className={css.stepDesc} role="alert">{error}</p>}
      <div className={css.stepActions}>
        <button type="button" className={pageCss.primaryButton} disabled={onPick === undefined || busy !== '' || selected === null}
          onClick={() => { if (selected !== null) onPick?.(selected) }}>
          {busy !== '' ? t('guidePrimarySaving') : t('guidePrimaryConfirm')}
        </button>
      </div>
    </>
  )
}

interface CardProps extends RowsProps {
  readonly connectOnly?: boolean
  readonly steps: readonly GuideStep[]
  /** Index of the step to do now; -1 when all are done. */
  readonly current: number
  readonly ai: AiStep
  /** #2731 选主 bot. */
  readonly primary: PrimaryStep
  /** #2734 谁来接话 (listed only with two or more AIs). */
  readonly gate: GateStep
  /** The 发第一条消息 line, when a member is connected. */
  readonly firstText: string | undefined
  /** #3119: the card folds to its head row so it stops filling the chat area. */
  readonly folded?: boolean
  readonly onToggleFold?: () => void
  readonly onFill: (text: string) => void
  readonly onCheck: () => void
  readonly onClose: () => void
}

const STEP_TITLE: Readonly<Record<GuideStepId, 'guideAiTitle' | 'guidePrimaryTitle' | 'guideGateTitle' | 'guideFirstTitle'>> = {
  ai: 'guideAiTitle', primary: 'guidePrimaryTitle', gate: 'guideGateTitle', first: 'guideFirstTitle',
}

/** The 新手引导 card at the top of the log: one step at a time (#2733). */
export function GuideCard({ steps, current, ai, primary, gate, firstText, folded = false, onToggleFold, onFill, onCheck, onClose, connectOnly, ...rows }: CardProps) {
  const { data, ui, on, t } = rows
  const [opened, setOpened] = useState<GuideStepId | null>(null)
  if (connectOnly) return (
    <section className={css.card} aria-label={t('guideAiTitle')} data-guide-card="" data-current="ai">
      <header className={css.cardHead}>
        <strong className={css.progressBox}>{t('guideAiTitle')}</strong>
        <button type="button" className={css.close} title={t('guideClose')} aria-label={t('guideClose')} onClick={onClose}>×</button>
      </header>
      <AiBody ai={ai} data={data} ui={ui} on={on} t={t} onCheck={onCheck} />
    </section>
  )
  const total = steps.length
  const doneCount = steps.filter(s => s.done).length
  const percent = total === 0 ? 0 : Math.round(doneCount / total * 100)
  const label = current < 0 ? t('guideAllDone') : t('guideStepOf', { n: String(current + 1), total: String(total) })
  const lead = primary.choices.find(m => m.id === primary.leadId)

  const summary = (id: GuideStepId): string => {
    if (id === 'ai') return t('guideAiDone', { names: ai.connected.join('、') })
    if (id === 'primary') {
      if (lead === undefined) return t('guideStepDone')
      return t(primary.choices.length === 1 ? 'guidePrimaryAuto' : 'guidePrimaryPicked', { name: lead.name })
    }
    if (id === 'gate') return gate.mode === '' ? t('guideStepDone') : t(GATE_LABEL[gate.mode])
    return t('guideFirstDone')
  }

  const body = (id: GuideStepId) => {
    if (id === 'ai') return <AiBody ai={ai} data={data} ui={ui} on={on} t={t} onCheck={onCheck} />
    if (id === 'primary') return <PrimaryBody primary={primary} t={t} />
    if (id === 'gate') return <GateBody gate={gate} t={t} />
    return (
      <>
        <p className={css.stepDesc}>{firstText !== undefined ? t('guideFirstHint', { text: firstText }) : t('guideFirstNone')}</p>
        {firstText !== undefined && (
          <div className={css.stepActions}>
            <button type="button" className={pageCss.primaryButton} onClick={() => { onFill(firstText) }}>{t('guideFirstFill')}</button>
          </div>
        )}
      </>
    )
  }

  return (
    <section className={css.card} aria-label={label} data-guide-card="" data-current={current < 0 ? 'done' : steps[current]!.id}>
      <header className={css.cardHead}>
        <div className={css.progressBox}>
          <span className={css.progressLabel}>{label}</span>
          <span className={css.bar} role="progressbar" aria-valuemin={0} aria-valuemax={total} aria-valuenow={doneCount}>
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
      {current === 0 && <h3 className={css.welcome}>{t('guideWelcome')}</h3>}
      <ol className={css.steps}>
        {steps.map((step, i) => {
          const state = i === current ? 'current' : step.done ? 'done' : 'todo'
          const open = state === 'current' || (state === 'done' && opened === step.id)
          const title = t(STEP_TITLE[step.id])
          return (
            <li key={step.id} className={css.step} data-step={step.id} data-state={state} aria-current={state === 'current' ? 'step' : undefined}>
              {state === 'done'
                ? <button type="button" className={css.stepHead} aria-expanded={open} onClick={() => { setOpened(open ? null : step.id) }}>
                    <span className={css.badgeDone} aria-hidden="true">✓</span>
                    <span className={css.stepTitle}>{title}</span>
                    <span className={css.stepSummary}>{summary(step.id)}</span>
                  </button>
                : <div className={css.stepHead}>
                    <span className={state === 'current' ? css.badgeNow : css.badge} aria-hidden="true">{i + 1}</span>
                    <span className={css.stepTitle}>{title}</span>
                  </div>}
              {open && <div className={css.stepBody}>{body(step.id)}</div>}
              {/* #2734 判断模型 still preparing: said under the folded ✓ too, not only inside the opened step. */}
              {step.id === 'gate' && state === 'done' && !open && gate.note !== '' && <p className={css.gateNote} role="status">{gate.note}</p>}
            </li>
          )
        })}
      </ol>
      {current < 0 && <p className={css.stepDesc}>{t('guideAllDoneDesc')}</p>}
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
