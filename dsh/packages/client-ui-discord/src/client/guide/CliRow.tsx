/**
 * #2404: one CLI row of the 新手引导 and of the 添加 AI 队友 list (old page cliCard + its buttons, page.html
 * 1255–1508): 安装 with progress, failure + copy command + 重试, 「让我的 AI 装」 prompt, 一键登录, 连接,
 * and the DSH CLI's 接 API form. The row's open forms and messages live in useGuide so both places agree.
 */
import { useState, type FormEvent } from 'react'
import type { TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { NS } from '../locales.ts'
import type { ChannelMember } from '../channel-source.ts'
import type { GuideData } from './cli-source.ts'
import { cliIcon, type CliCard } from './guide-model.ts'
import { useCollabUrl } from '../collab-url.ts'
import pageCss from '../ChannelsPage.module.css'
import css from './Guide.module.css'

type T = TranslateNS<typeof NS>

/** Per-row UI state, kept by useGuide. */
export interface RowUi {
  /** 「让我的 AI 装」 prompt text, when open. */
  readonly prompt?: string
  readonly promptCopy?: 'ok' | 'fail'
  readonly commandCopy?: 'ok' | 'fail'
  /** The DSH CLI's 接 API form is open. */
  readonly apiOpen?: boolean
  /** 连接 is running. */
  readonly connecting?: boolean
  /** Last 一键登录 / 连接 error, already worded. */
  readonly error?: string
}

/** What a row can ask useGuide to do. */
export interface RowHandlers {
  recheck(): void
  install(cli: string): void
  togglePrompt(cli: string): void
  copyPrompt(cli: string): void
  copyCommand(cli: string, command: string): void
  login(cli: string): void
  connect(cli: string): void
  toggleApi(cli: string): void
  saveApi(cli: string, mode: 'official' | 'relay', apiKey: string, baseUrl: string): Promise<string | undefined>
  openMember(member: ChannelMember): void
}

interface CliRowProps {
  readonly card: CliCard
  readonly data: GuideData
  readonly ui: RowUi
  readonly on: RowHandlers
  readonly t: T
  /** #2733 in the step-by-step guide only one row carries the main button; false draws this row's button as secondary. */
  readonly emphasis?: boolean
}

function rowTitle(card: CliCard, t: T): string {
  const name = card.label
  if (card.kind === 'missing') return t('guideRowInstall', { name })
  if (card.kind === 'connect') return t('guideRowConnect', { name })
  if (card.kind === 'login') return card.cli === 'dsh' ? t('guideRowApi', { name }) : t('guideRowLogin', { name })
  return name
}

/** One row; the ready row opens the member (avatar, persona). */
export function CliRow({ card, data, ui, on, t, emphasis }: CliRowProps) {
  const collabUrl = useCollabUrl()
  const icon = cliIcon(card.cli)
  const job = card.kind === 'missing' ? data.installs[card.cli] : undefined
  const loggingIn = data.loggingIn[card.cli] === true
  const ready = card.kind === 'ready'
  const failed = job?.state === 'failed'
  const failure = failed ? (job.error === 'not-detected' ? t('guideNotDetected') : job.error || t('guideUnknownError')) : undefined

  let desc: string
  if (job?.state === 'running') desc = t('guideInstalling', { sec: String(job.elapsed_s ?? 0) }) + (job.line ? ' · ' + job.line : '')
  else if (job?.state === 'done') desc = t('guideInstallDone')
  else if (card.kind === 'ready') desc = t('guideDescReady')
  else if (card.kind === 'unknown') desc = t('guideDescUnknown')
  else if (card.kind === 'offline') desc = t('guideDescOffline')
  else if (card.kind === 'connect') desc = t('guideDescConnect')
  else if (card.kind === 'login') desc = card.cli === 'dsh' ? t('guideDescLoginApi') : t('guideDescLogin')
  else if (card.kind === 'missing') desc = t('guideDescMissing')
  else desc = data.check === null ? t('guideDescScan') : t('guideDescStarting')

  let button: { label: string; run?: () => void; primary?: boolean } | undefined
  if (job?.state === 'running') button = { label: t('guideWaitInstalling') }
  else if (job?.state === 'done') button = { label: t('guideWait') }
  else if (card.kind === 'unknown' || card.kind === 'offline') button = data.checking ? { label: t('guideWaitChecking') } : { label: t('guideRescan'), run: on.recheck, primary: true }
  else if (card.kind === 'missing') button = failed ? { label: t('guideRetry'), run: () => { on.install(card.cli) }, primary: true } : { label: t('guideInstall'), run: () => { on.install(card.cli) }, primary: true }
  else if (card.kind === 'connect') button = ui.connecting === true ? { label: t('guideConnecting') } : { label: t('guideConnect'), run: () => { on.connect(card.cli) }, primary: true }
  else if (card.kind === 'login' && card.cli === 'dsh') button = { label: ui.apiOpen === true ? t('guideApiHide') : t('guideApi'), run: () => { on.toggleApi(card.cli) }, primary: ui.apiOpen !== true }
  else if (card.kind === 'login') button = loggingIn ? { label: t('guideLoginWaiting') } : { label: t('guideLogin'), run: () => { on.login(card.cli) }, primary: true }
  else if (card.kind === 'scan') button = { label: data.check === null ? t('guideWaitChecking') : t('guideStarting') }

  const main = (
    <>
      {icon !== undefined
        ? <img className={css.icon} src={collabUrl(icon)} alt="" aria-hidden="true" />
        : <span className={css.icon} aria-hidden="true">{card.label.slice(0, 1)}</span>}
      <span className={css.rowText}>
        <span className={css.rowTitle}>{rowTitle(card, t)}</span>
        <span className={css.rowDesc}>{desc}</span>
      </span>
    </>
  )

  return (
    <li className={css.row} data-cli={card.cli} data-kind={card.kind} data-state={job?.state}>
      <div className={css.rowHead}>
        {ready && card.member !== undefined
          ? <button type="button" className={css.rowMain} onClick={() => { on.openMember(card.member!) }}>{main}</button>
          : <div className={css.rowMain}>{main}</div>}
        {ready
          ? <span className={css.done} aria-label={t('guideDescReady')}>✓</span>
          : <span className={css.rowActions}>
              {card.kind === 'missing' && job?.state !== 'running' && (
                <button type="button" className={pageCss.secondaryButton} title={t('guideAskAiTitle')} aria-expanded={ui.prompt !== undefined} onClick={() => { on.togglePrompt(card.cli) }}>
                  {ui.prompt !== undefined ? t('guideAskAiHide') : t('guideAskAi')}
                </button>
              )}
              {button !== undefined && (
                <button type="button" className={button.primary === true && emphasis !== false ? pageCss.primaryButton : pageCss.secondaryButton} disabled={button.run === undefined} aria-busy={button.run === undefined || undefined} onClick={button.run}>
                  {button.run === undefined && <span className="bh-spinner" aria-hidden="true" />}
                  {button.label}
                </button>
              )}
            </span>}
      </div>
      {failure !== undefined && (
        <>
          <div className="bh-feedback" data-tone="error" role="alert">
            {job?.typed ? t('guideInstallFailed', { error: failure }) : t('guideInstallFailedNoCmd', { error: failure })}
          </div>
          {job?.typed && (
            <div className={css.command}>
              <code>{job.typed}</code>
              <button type="button" className={pageCss.secondaryButton} onClick={() => { on.copyCommand(card.cli, job.typed!) }}>
                {ui.commandCopy === 'ok' ? t('guideCopied') : ui.commandCopy === 'fail' ? t('guideCopyFailed') : t('guideCopyCommand')}
              </button>
            </div>
          )}
        </>
      )}
      {card.kind === 'login' && data.loginFailed?.[card.cli] && <div className="bh-feedback" data-tone="error" role="alert">{t('guideSignInAgain')}</div>}
      {!ready && ui.error !== undefined && <div className="bh-feedback" data-tone="error" role="alert">{ui.error}</div>}
      {ui.prompt !== undefined && (
        <div className={css.prompt}>
          <div className={css.rowDesc}>{t('guideAiPromptLead')}</div>
          <textarea className={css.promptText} readOnly value={ui.prompt} rows={5} onFocus={event => { event.currentTarget.select() }} />
          <div>
            <button type="button" className={pageCss.secondaryButton} onClick={() => { on.copyPrompt(card.cli) }}>
              {ui.promptCopy === 'ok' ? t('guideCopied') : ui.promptCopy === 'fail' ? t('guideCopyPromptFailed') : t('guideCopyPrompt')}
            </button>
          </div>
        </div>
      )}
      {ui.apiOpen === true && card.kind === 'login' && card.cli === 'dsh' && <DshApiForm cli={card.cli} on={on} t={t} />}
    </li>
  )
}

/** The DSH CLI's 接 API form (old page 1347–1385): official DeepSeek key, or a relay's address + key. */
function DshApiForm({ cli, on, t }: { readonly cli: string; readonly on: RowHandlers; readonly t: T }) {
  const [mode, setMode] = useState<'official' | 'relay'>('official')
  const [baseUrl, setBaseUrl] = useState('')
  const [apiKey, setApiKey] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | undefined>()
  const submit = (event: FormEvent): void => {
    event.preventDefault()
    if (mode === 'relay' && baseUrl.trim() === '') { setError(t('guideDshNeedBase')); return }
    if (apiKey.trim() === '') { setError(t('guideDshNeedKey')); return }
    setBusy(true)
    setError(undefined)
    void on.saveApi(cli, mode, apiKey.trim(), baseUrl.trim()).then((failed) => {
      setBusy(false)
      if (failed !== undefined) setError(t('guideDshSaveFailed', { message: failed }))
    })
  }
  return (
    <form className={css.apiForm} onSubmit={submit}>
      <div className={css.modes} role="radiogroup">
        {(['official', 'relay'] as const).map(m => (
          <label key={m} className={css.mode}>
            <input type="radio" name={`dsh-api-${cli}`} checked={mode === m} onChange={() => { setMode(m); setError(undefined) }} />
            {m === 'official' ? t('guideDshOfficial') : t('guideDshRelay')}
          </label>
        ))}
      </div>
      {mode === 'relay' && (
        <label className={css.field}>
          <span>{t('guideDshBaseLabel')}</span>
          <input type="url" value={baseUrl} placeholder={t('guideDshBasePlaceholder')} onChange={event => { setBaseUrl(event.target.value) }} />
          <span className={css.rowDesc}>{t('guideDshBaseHint')}</span>
        </label>
      )}
      <label className={css.field}>
        <span>{t('guideDshKey')}</span>
        <input type="password" autoComplete="off" value={apiKey} placeholder="sk-…" onChange={event => { setApiKey(event.target.value) }} />
      </label>
      {error !== undefined && <div className="bh-feedback" data-tone="error" role="alert">{error}</div>}
      <div className={css.formActions}>
        <button type="button" className={pageCss.secondaryButton} onClick={() => { on.toggleApi(cli) }}>{t('guideCancel')}</button>
        <button type="submit" className={pageCss.primaryButton} disabled={busy} aria-busy={busy || undefined}>
          {busy && <span className="bh-spinner" aria-hidden="true" />}
          {busy ? t('guideSaving') : t('guideSave')}
        </button>
      </div>
    </form>
  )
}
