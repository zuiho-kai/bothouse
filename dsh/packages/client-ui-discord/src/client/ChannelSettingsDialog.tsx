import { useEffect, useRef, useState } from 'react'
import type { TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { ChannelActions, ChannelMember, ChannelRoom, DispatchMode } from './channel-source.ts'
import { errorText } from './channel-source.ts'
import type { NS } from './locales.ts'
import css from './ChannelsPage.module.css'

// #445 fixes the relay cap range and default; the dialog mirrors the service's rule.
const RELAY_CAP_MIN = 6
const RELAY_CAP_MAX = 20

export type SettingsTab = 'basic' | 'dispatch' | 'workspace'
type Tab = SettingsTab
const tabs = ['basic', 'dispatch', 'workspace'] as const
const tabLabels = { basic: 'settingsBasic', dispatch: 'settingsDispatch', workspace: 'settingsWorkspace' } as const

type Props = Pick<ChannelActions, 'renameRoom' | 'setDispatchMode' | 'setMaxRelay' | 'setLead' | 'setWorkspacePath' | 'renewRoom'> & {
  room: ChannelRoom
  members: readonly ChannelMember[]
  effectiveLead: string
  /** Tab to open on; the pinned lead card opens 'dispatch', where the lead is picked. */
  initialTab?: SettingsTab
  t: TranslateNS<typeof NS>
  onClose: () => void
}

/** Drafts and save outcomes live for the whole dialog, independently of the selected tab. */
export function ChannelSettingsDialog({ room, members, effectiveLead, renameRoom, setDispatchMode, setMaxRelay, setLead, setWorkspacePath, renewRoom, initialTab = 'basic', t, onClose }: Props) {
  const [tab, setTab] = useState<Tab>(initialTab)
  const [name, setName] = useState(room.name)
  const [mode, setMode] = useState<DispatchMode>(room.dispatch_mode ?? 'mixed')
  const [relay, setRelay] = useState(String(room.max_relay ?? RELAY_CAP_MIN))
  const [lead, setLeadDraft] = useState(room.lead_id === undefined ? effectiveLead : room.lead_id ?? '')
  const [directory, setDirectory] = useState(room.workspace_path ?? '')
  const [saved, setSaved] = useState({ name: room.name, mode: room.dispatch_mode ?? 'mixed', relay: String(room.max_relay ?? RELAY_CAP_MIN), lead: room.lead_id === undefined ? effectiveLead : room.lead_id ?? '', directory: room.workspace_path ?? '' })
  const [saving, setSaving] = useState<Partial<Record<Tab, boolean>>>({})
  const [errors, setErrors] = useState<Partial<Record<Tab, string>>>({})
  const [success, setSuccess] = useState<Partial<Record<Tab, boolean>>>({})
  const [renewPending, setRenewPending] = useState(false)
  const [renewing, setRenewing] = useState(false)
  const dialogRef = useRef<HTMLElement>(null)
  useEffect(() => { dialogRef.current?.focus() }, [])

  const relayValid = /^\d+$/.test(relay) && Number(relay) >= RELAY_CAP_MIN && Number(relay) <= RELAY_CAP_MAX
  const dirty = {
    basic: room.kind !== 'workspace' && name !== saved.name,
    dispatch: mode !== saved.mode || relay !== saved.relay || lead !== saved.lead,
    workspace: directory !== saved.directory,
  }
  const close = (): void => {
    if (Object.values(saving).some(Boolean) || renewing) return
    if (Object.values(dirty).some(Boolean) && !window.confirm(t('settingsDiscardConfirm'))) return
    onClose()
  }
  const clearFeedback = (target: Tab): void => {
    setErrors(previous => ({ ...previous, [target]: undefined }))
    setSuccess(previous => ({ ...previous, [target]: false }))
  }
  const save = async (target: Tab): Promise<void> => {
    if (saving[target] || !dirty[target]) return
    if (target === 'basic' && (!name || name.length > 32 || /\s/.test(name))) return
    if (target === 'dispatch' && !relayValid) return
    if (target === 'workspace' && (!directory || renewing || renewPending)) return
    setSaving(previous => ({ ...previous, [target]: true }))
    clearFeedback(target)
    try {
      if (target === 'basic') {
        await renameRoom(room.id, name)
        setSaved(previous => ({ ...previous, name }))
      } else if (target === 'dispatch') {
        // Separate existing endpoints: retain each successful field if the next one fails.
        if (mode !== saved.mode) {
          await setDispatchMode(room.id, mode)
          setSaved(previous => ({ ...previous, mode }))
        }
        if (lead !== saved.lead) {
          await setLead(lead, room.id)
          setSaved(previous => ({ ...previous, lead }))
        }
        if (relay !== saved.relay) {
          await setMaxRelay(room.id, Number(relay))
          setSaved(previous => ({ ...previous, relay }))
        }
      } else {
        await setWorkspacePath(room.id, directory)
        setSaved(previous => ({ ...previous, directory }))
        setRenewPending(true)
      }
      setSuccess(previous => ({ ...previous, [target]: true }))
    } catch (error) {
      setErrors(previous => ({ ...previous, [target]: errorText(error, t, target === 'basic' ? 'room' : 'other', name) }))
    } finally {
      setSaving(previous => ({ ...previous, [target]: false }))
    }
  }

  return <div className={`${css.dialogBackdrop} bh-motion-overlay`} onClick={close}>
    <section ref={dialogRef} tabIndex={-1} className={`${css.dialog} ${css.settingsDialog} bh-motion-modal`} role="dialog" aria-modal="true" aria-label={t('channelSettings')} onClick={event => { event.stopPropagation() }} onKeyDown={event => {
      if (event.key === 'Escape') { event.preventDefault(); close() }
      if (event.key !== 'Tab') return
      const controls = Array.from(event.currentTarget.querySelectorAll<HTMLElement>('button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), a[href], [tabindex="0"]')).filter(control => control.tabIndex >= 0)
      const first = controls[0]
      const last = controls[controls.length - 1]
      if (!controls.includes(document.activeElement as HTMLElement) || (event.shiftKey ? document.activeElement === first : document.activeElement === last)) {
        event.preventDefault()
        ;(event.shiftKey ? last : first)?.focus()
      }
    }}>
      <h2 className={css.dialogTitle}>{t('channelSettings')}</h2>
      <div className={css.boardTabs} role="tablist" aria-label={t('channelSettings')}>
        {tabs.map((value, index) => <button key={value} id={`settings-tab-${value}`} type="button" role="tab" aria-selected={tab === value} aria-controls={`settings-panel-${value}`} tabIndex={tab === value ? 0 : -1} onClick={() => { setTab(value) }} onKeyDown={event => {
          if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return
          event.preventDefault()
          const next = event.key === 'Home' ? tabs[0] : event.key === 'End' ? tabs[2] : tabs[(index + (event.key === 'ArrowRight' ? 1 : 2)) % tabs.length]
          setTab(next)
          document.getElementById(`settings-tab-${next}`)?.focus()
        }}>{t(tabLabels[value])}</button>)}
      </div>
      <div className={css.settingsBody} id={`settings-panel-${tab}`} role="tabpanel" aria-labelledby={`settings-tab-${tab}`}>
        <form id="channel-settings-form" className={css.settingsFields} onSubmit={event => { event.preventDefault(); void save(tab) }}>
          {tab === 'basic' && <>
            <label className={css.field}>{t('channelName')}
              <input className={css.fieldInput} aria-label={t('channelName')} value={name} disabled={saving.basic || room.kind === 'workspace'} onChange={event => { setName(event.target.value); clearFeedback('basic') }} onKeyDown={event => { if (event.key === 'Enter' && (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229)) event.preventDefault() }} />
              <span>{t(room.kind === 'workspace' ? 'workspaceNameFixed' : 'channelNameHint')}</span>
            </label>
          </>}
          {tab === 'dispatch' && <>
            <div className={css.field} role="radiogroup" aria-label={t('dispatchMode')}>
              <span>{t('dispatchMode')}</span>
              <div className={css.choiceColumn}>
                {(['solo', 'team', 'mixed'] as const).map(value => <label key={value} className={css.choice}>
                  <input type="radio" name="settings-dispatch-mode" disabled={saving.dispatch} checked={mode === value} onChange={() => { setMode(value); clearFeedback('dispatch') }} />
                  {t(value === 'solo' ? 'dispatchSolo' : value === 'team' ? 'dispatchTeam' : 'dispatchMixed')}
                </label>)}
              </div>
            </div>
            <label className={css.field}>{t('channelLead')}
              <select className={css.fieldInput} aria-label={t('channelLead')} value={lead} disabled={saving.dispatch} onChange={event => { setLeadDraft(event.target.value); clearFeedback('dispatch') }}>
                <option value="">{t('leadNone')}</option>
                {members.filter(member => member.kind !== 'human').map(member => <option key={member.id} value={member.id}>{member.name}</option>)}
              </select>
            </label>
            <label className={css.field}>{t('settingsRelay')}
              <input className={css.fieldInput} type="number" min={RELAY_CAP_MIN} max={RELAY_CAP_MAX} step={1} aria-label={t('settingsRelay')} value={relay} disabled={saving.dispatch} onChange={event => { setRelay(event.target.value); clearFeedback('dispatch') }} />
              <span>{t('settingsRelayHint')}</span>
            </label>
          </>}
          {tab === 'workspace' && <>
            <label className={css.field}>{t('workingDirectory')}
              <input className={css.fieldInput} aria-label={t('workingDirectory')} value={directory} disabled={saving.workspace || renewing || renewPending} onChange={event => { setDirectory(event.target.value); clearFeedback('workspace') }} />
              <span>{t('workingDirectoryHint')}</span>
            </label>
          </>}
        </form>
        {tab === 'workspace' && renewPending && <section className={css.settingsFields} role="alertdialog" aria-label={t('renewConfirm')}>
          <div className={css.field}>{t('renewConfirm')}</div>
          <div className={css.dialogActions}>
            <button type="button" className={css.secondaryButton} disabled={renewing} onClick={() => { setRenewPending(false) }}>{t('renewLater')}</button>
            <button type="button" className={css.primaryButton} disabled={renewing} aria-busy={renewing || undefined} onClick={() => {
              setRenewing(true); setErrors(previous => ({ ...previous, workspace: undefined }))
              renewRoom(room.id).then(() => { setRenewPending(false) }).catch((error: unknown) => {
                setErrors(previous => ({ ...previous, workspace: errorText(error, t) }))
              }).finally(() => { setRenewing(false) })
            }}>
              {renewing && <span className="bh-spinner" aria-hidden="true" />}
              {t('renewNow')}
            </button>
          </div>
        </section>}
      </div>
      {(errors[tab] !== undefined || success[tab]) && <div className={css.settingsFeedback}>
        {errors[tab] !== undefined ? <div className="bh-feedback" data-tone="error" role="alert">{errors[tab]}</div> : <div className="bh-feedback" data-tone="success" role="status">{t('settingsSaved')}</div>}
      </div>}
      <div className={css.dialogActions}>
        <button type="button" className={css.secondaryButton} disabled={Object.values(saving).some(Boolean) || renewing} onClick={close}>{t('close')}</button>
        <button type="submit" form="channel-settings-form" aria-busy={Boolean(saving[tab])} className={css.primaryButton} disabled={saving[tab] || !dirty[tab] || (tab === 'basic' && (!name || name.length > 32 || /\s/.test(name))) || (tab === 'dispatch' && !relayValid) || (tab === 'workspace' && (!directory || renewing || renewPending))}>
          {saving[tab] && <span className="bh-spinner" aria-hidden="true" />}
          {t(saving[tab] ? 'settingsSaving' : 'messageSave')}
        </button>
      </div>
    </section>
  </div>
}
