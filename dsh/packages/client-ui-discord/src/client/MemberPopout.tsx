/**
 * The member card (user 12-11: 「重构一下 这块设计 还不如做成小弹唱窗 类似discord」). A click on an avatar — in a
 * message, in the member list, or in the top bar — opens this small card next to it; a click outside or Esc
 * closes it. Everything is edited where it shows (「点哪改哪」): the avatar opens the picker, the name turns into
 * an input, the persona is edited in place, and the model is a dropdown that saves on change. The old row of
 * text buttons is gone: @ and 私信 are icons, the rest sits in a 「…」 menu.
 *
 * Only members created in the UI are edited here; a member from the config file shows the same card read-only.
 */
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import type { TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { ChannelActions, ChannelMember, MemberModel, MemberPatch, ModelRoute } from './channel-source.ts'
import { errorText } from './channel-source.ts'
import type { NS } from './locales.ts'
import { Avatar, avatarColor, memberLook } from './Avatar.tsx'
import { AVATARS } from './avatars.ts'
import { loadAvatar, uploadAvatar } from './avatar-upload.ts'
import { useCollabUrl } from './collab-url.ts'
import { AvatarCropDialog } from './AvatarCropDialog.tsx'
import type { Mate } from './HeadTeam.tsx'
import { MemberQuota, showsQuota } from './panels/MemberQuota.tsx'
import css from './ChannelsPage.module.css'

type T = TranslateNS<typeof NS>
type Update = (id: string, patch: MemberPatch) => Promise<void>

/** Where the card sits: beside the anchor (message and member-list avatars) or under it (top bar). */
export type PopoutPlacement = 'side' | 'below'

const GAP = 8
const MARGIN = 8
const SEP = '\u0000'

/** Card position from the anchor's box: the preferred side first, the other side when it does not fit, then clamped. */
export function placePopout(anchor: DOMRect, card: { width: number; height: number }, view: { width: number; height: number }, placement: PopoutPlacement): { left: number; top: number } {
  const clamp = (v: number, lo: number, hi: number): number => Math.max(lo, Math.min(v, Math.max(lo, hi)))
  if (placement === 'below') {
    const below = anchor.bottom + GAP
    const top = below + card.height <= view.height - MARGIN ? below : anchor.top - GAP - card.height
    return { left: clamp(anchor.right - card.width, MARGIN, view.width - card.width - MARGIN), top: clamp(top, MARGIN, view.height - card.height - MARGIN) }
  }
  const right = anchor.right + GAP
  const left = right + card.width <= view.width - MARGIN ? right : anchor.left - GAP - card.width
  return { left: clamp(left, MARGIN, view.width - card.width - MARGIN), top: clamp(anchor.top, MARGIN, view.height - card.height - MARGIN) }
}

function modelText(member: ChannelMember, t: T): string {
  if (typeof member.model === 'string') return member.model || t('defaultModel')
  return member.model?.model ?? t('defaultModel')
}

function statusText(member: ChannelMember, mate: Mate | undefined, t: T): { readonly state: string; readonly text: string } {
  if (member.error) return { state: 'error', text: t('memberFailed') }
  if (member.login) return { state: 'login', text: t('needsLogin') }
  if (mate?.state === 'busy') return { state: 'busy', text: t('working') }
  if (!member.online) return { state: 'offline', text: t('offline') }
  return { state: 'idle', text: mate?.isLead === true ? `${t('leadPinned')} · ${t('online')}` : t('online') }
}

export function MemberPopout({ member, anchor, placement, mate, guest, editable, updateMember, listModels, listUploadedAvatars, memberQuota, onMention, onDm, onMoreSettings, onRemove, onClose, t }: {
  member: ChannelMember
  anchor: HTMLElement
  placement: PopoutPlacement
  /** The agent's live state from the top-bar team (busy, lead, current task); undefined for people. */
  mate?: Mate
  guest: boolean
  editable: boolean
  updateMember: Update
  listModels: () => Promise<readonly ModelRoute[]>
  listUploadedAvatars?: () => Promise<readonly string[]>
  memberQuota?: ChannelActions['memberQuota']
  onMention: (member: ChannelMember) => void
  onDm?: (member: ChannelMember) => void
  onMoreSettings?: (member: ChannelMember) => void
  onRemove?: (member: ChannelMember) => void
  onClose: (refocus: boolean) => void
  t: T
}) {
  const cardRef = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number } | undefined>(undefined)
  const [picker, setPicker] = useState(false)
  const [menu, setMenu] = useState(false)
  // The avatar just saved here, shown until the member list catches up.
  const [shown, setShown] = useState<{ readonly from: string; readonly avatar: string; readonly version?: string } | undefined>(undefined)
  const shownNow = shown !== undefined && shown.from === (member.avatar ?? '') ? shown : undefined

  // Place the card next to the anchor; again when the window scrolls or resizes, or the card grows (picker, menu).
  useLayoutEffect(() => {
    const place = (): void => {
      const card = cardRef.current
      if (card === null) return
      const box = anchor.isConnected ? anchor.getBoundingClientRect() : undefined
      if (box === undefined) return
      const next = placePopout(box, { width: card.offsetWidth, height: card.offsetHeight }, { width: window.innerWidth, height: window.innerHeight }, placement)
      setPos(prev => (prev !== undefined && prev.left === next.left && prev.top === next.top ? prev : next))
    }
    place()
    window.addEventListener('resize', place)
    window.addEventListener('scroll', place, true)
    const observer = typeof ResizeObserver === 'function' ? new ResizeObserver(place) : undefined
    if (cardRef.current !== null) observer?.observe(cardRef.current)
    return () => {
      window.removeEventListener('resize', place)
      window.removeEventListener('scroll', place, true)
      observer?.disconnect()
    }
  }, [anchor, placement, picker, menu])

  // Close on a press outside the card and its anchor (a click on the anchor toggles it itself), and on Esc.
  // A dialog opened from the card (the crop dialog, a confirm) is not "outside".
  useEffect(() => {
    const onPress = (event: Event): void => {
      const target = event.target as Element | null
      if (target === null || cardRef.current?.contains(target) === true || anchor.contains(target)) return
      if (target.closest?.('[role="dialog"]') != null) return
      onClose(false)
    }
    const onKey = (event: globalThis.KeyboardEvent): void => {
      if (event.key !== 'Escape' || event.defaultPrevented) return
      if (document.querySelector('[role="dialog"][aria-modal="true"]') !== null) return
      event.preventDefault()
      if (menu) { setMenu(false); return }
      if (picker) { setPicker(false); return }
      onClose(true)
    }
    document.addEventListener('pointerdown', onPress, true)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('pointerdown', onPress, true)
      document.removeEventListener('keydown', onKey)
    }
  }, [anchor, onClose, menu, picker])

  useEffect(() => { cardRef.current?.focus({ preventScroll: true }) }, [member.id])

  const status = statusText(member, mate, t)
  const human = member.kind === 'human'
  const moreItems: ReactNode[] = []
  if (onMoreSettings !== undefined) moreItems.push(<button key="more" type="button" role="menuitem" className={css.popoutMenuItem} onClick={() => { setMenu(false); onMoreSettings(member) }}>{t('memberMoreSettings')}</button>)
  if (onRemove !== undefined) moreItems.push(<button key="remove" type="button" role="menuitem" className={css.popoutMenuItem} data-danger="" onClick={() => { setMenu(false); onRemove(member) }}>{t('removeMember')}</button>)

  return (
    <div
      ref={cardRef}
      className={css.popout}
      role="dialog"
      aria-label={t('memberCard', { name: member.name })}
      data-member-popout={member.id}
      tabIndex={-1}
      style={pos === undefined ? { visibility: 'hidden', left: 0, top: 0 } : { left: pos.left, top: pos.top }}
    >
      <div className={css.popoutBanner} style={{ background: avatarColor(member.id) }}>
        <div className={css.popoutIcons}>
          <button type="button" className={css.popoutIcon} aria-label={t('memberMentionIcon', { name: member.name })} title={t('memberMentionIcon', { name: member.name })} onClick={() => { onMention(member); onClose(false) }}>
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="4" /><path d="M16 8v5a3 3 0 0 0 6 0v-1a10 10 0 1 0-4 8" /></svg>
          </button>
          {onDm !== undefined && !human && (
            <button type="button" className={css.popoutIcon} aria-label={t('memberDmIcon', { name: member.name })} title={t('memberDmIcon', { name: member.name })} onClick={() => { onClose(false); onDm(member) }}>
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" /></svg>
            </button>
          )}
          {moreItems.length > 0 && (
            <span className={css.popoutMenuWrap}>
              <button type="button" className={css.popoutIcon} aria-label={t('memberMore')} title={t('memberMore')} aria-haspopup="menu" aria-expanded={menu} onClick={() => { setMenu(!menu) }}>
                <svg width="16" height="16" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="2" /><circle cx="12" cy="12" r="2" /><circle cx="19" cy="12" r="2" /></svg>
              </button>
              {menu && <div className={css.popoutMenu} role="menu" aria-label={t('memberMore')}>{moreItems}</div>}
            </span>
          )}
        </div>
      </div>
      <div className={css.popoutBody}>
        <div className={css.popoutAvatarRow}>
          {editable
            ? (
                <button type="button" className={css.popoutAvatar} aria-label={t('memberAvatarChangeFor', { name: member.name })} title={t('memberAvatarChange')} aria-expanded={picker} onClick={() => { setPicker(!picker) }}>
                  <Avatar id={member.id} name={member.name} avatar={shownNow?.avatar ?? member.avatar} avatarVersion={shownNow?.version ?? member.avatarVersion} {...memberLook(member)} />
                  <span className={css.popoutAvatarHint} aria-hidden="true">
                    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"><path d="M12 20h9" /><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4z" /></svg>
                  </span>
                </button>
              )
            : <span className={css.popoutAvatar}><Avatar id={member.id} name={member.name} avatar={member.avatar} avatarVersion={member.avatarVersion} {...memberLook(member)} /></span>}
          <span className={css.popoutPill} data-state={status.state} title={status.state === 'login' ? member.login : undefined}>{status.text}</span>
        </div>
        {picker && editable && (
          <AvatarPicker
            member={member}
            current={shownNow?.avatar ?? member.avatar ?? ''}
            listUploadedAvatars={listUploadedAvatars}
            updateMember={updateMember}
            onSaved={(avatar, version) => { setShown({ from: member.avatar ?? '', avatar, version }); setPicker(false) }}
            t={t}
          />
        )}
        <NameField key={`name-${member.id}`} member={member} editable={editable} updateMember={updateMember} t={t} />
        {mate?.isLead === true && <div className={css.popoutSub}>{t('leadCardHint')}</div>}
        {!human && !guest && <PersonaField key={`persona-${member.id}`} member={member} editable={editable} updateMember={updateMember} t={t} />}
        {!human && !guest && <ModelField key={`model-${member.id}`} member={member} editable={editable && member.kind === 'dsh' && member.cli === undefined} listModels={listModels} updateMember={updateMember} t={t} />}
        {mate?.task !== undefined && (
          <div className={css.popoutSection}>
            <span className={css.popoutLabel}>{t('memberCurrentTask', { id: String(mate.task.id) })}</span>
            <div className={css.popoutText}>{mate.task.title}</div>
          </div>
        )}
        {memberQuota !== undefined && showsQuota(member, guest) && <div className={css.popoutSection}><MemberQuota member={member} memberQuota={memberQuota} t={t} /></div>}
        {!human && !guest && !editable && <div className={css.popoutNote}>{t('memberReadOnlyHint')}</div>}
      </div>
    </div>
  )
}

/** The name; a click turns it into an input that saves on Enter or when it loses focus, Esc cancels. */
function NameField({ member, editable, updateMember, t }: { member: ChannelMember; editable: boolean; updateMember: Update; t: T }) {
  const [draft, setDraft] = useState<string | undefined>(undefined)
  const [saved, setSaved] = useState<string | undefined>(undefined)
  const [error, setError] = useState<string>()
  const latest = useRef<{ draft: string | undefined; name: string }>({ draft, name: member.name })
  latest.current = { draft, name: member.name }
  const shownName = saved !== undefined && saved !== member.name && draft === undefined ? saved : member.name
  const commit = (value: string | undefined): void => {
    setDraft(undefined)
    const name = value?.trim() ?? ''
    if (name === '' || name === member.name) return
    setError(undefined)
    setSaved(name)
    updateMember(member.id, { name, nameCustomized: true }).catch((reason: unknown) => { setSaved(undefined); setError(errorText(reason, t, 'member', name)) })
  }
  // A rename still open when the card closes is kept, like a blur.
  useEffect(() => () => {
    const { draft: open, name } = latest.current
    const next = open?.trim() ?? ''
    if (next !== '' && next !== name) updateMember(member.id, { name: next, nameCustomized: true }).catch(() => { /* the card is gone; the list keeps the old name */ })
  }, [member.id, updateMember])
  if (!editable) return <h3 className={css.popoutName}>{member.name}</h3>
  return (
    <>
      {draft === undefined
        ? <button type="button" className={`${css.popoutName} ${css.popoutNameEdit}`} title={t('memberRenameHint')} aria-label={`${shownName} · ${t('memberRenameHint')}`} onClick={() => { setDraft(shownName) }}>{shownName}</button>
        : <input
            className={`${css.popoutName} ${css.popoutNameInput}`}
            aria-label={t('memberRenameLabel', { name: member.name })}
            value={draft}
            maxLength={40}
            autoFocus
            onChange={(event) => { setDraft(event.target.value) }}
            onBlur={() => { commit(draft) }}
            onKeyDown={(event) => {
              if (event.key === 'Enter') { event.preventDefault(); commit(draft) }
              if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); setDraft(undefined) }
            }}
          />}
      {error !== undefined && <div className={css.sendError} role="alert">{error}</div>}
    </>
  )
}

/** Persona text, edited in place; saved when it loses focus or on ⌘/Ctrl+Enter, Esc puts the saved text back. */
function PersonaField({ member, editable, updateMember, t }: { member: ChannelMember; editable: boolean; updateMember: Update; t: T }) {
  const listed = member.persona ?? ''
  const [draft, setDraft] = useState(listed)
  const [base, setBase] = useState(listed)
  // The text saved here, kept until the member list shows it (the list updates a moment after the save).
  const [mine, setMine] = useState<string | undefined>(undefined)
  const saved = mine ?? listed
  const [note, setNote] = useState<'saving' | 'saved' | undefined>(undefined)
  const [error, setError] = useState<string>()
  const latest = useRef({ draft, saved })
  latest.current = { draft, saved }
  if (listed !== base) {
    setBase(listed)
    if (mine !== undefined) {
      if (listed === mine) setMine(undefined)
    } else if (draft === base) {
      // A newer saved text (another tab, the settings dialog) replaces an untouched draft.
      setDraft(listed)
    }
  }
  useEffect(() => () => {
    const { draft: open, saved: was } = latest.current
    if (open !== was) updateMember(member.id, { persona: open }).catch(() => { /* the card is gone */ })
  }, [member.id, updateMember])
  if (!editable) {
    if (saved.trim() === '') return null
    return (
      <div className={css.popoutSection}>
        <span className={css.popoutLabel}>{t('memberPersonaShort')}</span>
        <p className={css.popoutText}>{saved}</p>
      </div>
    )
  }
  const save = (): void => {
    if (draft === saved || note === 'saving') return
    setNote('saving')
    setError(undefined)
    const text = draft
    latest.current = { draft: text, saved: text }
    updateMember(member.id, { persona: text }).then(() => { setMine(text); setNote('saved') }).catch((reason: unknown) => { latest.current = { draft, saved }; setNote(undefined); setError(errorText(reason, t)) })
  }
  return (
    <div className={css.popoutSection}>
      <div className={css.popoutLabel}>
        <label htmlFor={`member-card-persona-${member.id}`}>{t('memberPersonaShort')}</label>
        {note === 'saved' && draft === saved && <span className={css.popoutSaved} role="status">{t('memberSaved')}</span>}
      </div>
      <textarea
        id={`member-card-persona-${member.id}`}
        className={css.popoutPersona}
        rows={3}
        maxLength={4000}
        value={draft}
        placeholder={t('memberPersonaPlaceholder')}
        onChange={(event) => { setDraft(event.target.value); setNote(undefined) }}
        onBlur={save}
        onKeyDown={(event) => {
          if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) { event.preventDefault(); save() }
          if (event.key === 'Escape' && draft !== saved) { event.preventDefault(); event.stopPropagation(); setDraft(saved) }
        }}
      />
      {error !== undefined && <div className={css.sendError} role="alert">{error}</div>}
    </div>
  )
}

/** A DSH member's model: a dropdown that saves on change; a CLI member or a read-only one shows the text. */
function ModelField({ member, editable, listModels, updateMember, t }: { member: ChannelMember; editable: boolean; listModels: () => Promise<readonly ModelRoute[]>; updateMember: Update; t: T }) {
  const collabUrl = useCollabUrl()
  const [runningModel, setRunningModel] = useState<string>()
  const [routes, setRoutes] = useState<readonly ModelRoute[] | undefined>(undefined)
  const [picked, setPicked] = useState<string | undefined>(undefined)
  const [note, setNote] = useState<'saved' | undefined>(undefined)
  const [error, setError] = useState<string>()
  useEffect(() => {
    const request = new AbortController()
    const path = collabUrl(`collab/api/members/${encodeURIComponent(member.id)}/model`)
    void fetch(path, { signal: request.signal }).then(async response => {
      if (!response.ok) return
      const result: { model?: string | null } = await response.json()
      if (!request.signal.aborted) setRunningModel(result.model || undefined)
    }).catch(() => {})
    return () => request.abort()
  }, [member.id, collabUrl])
  useEffect(() => {
    if (!editable) return
    let live = true
    listModels().then((list) => { if (live) setRoutes(list) }).catch(() => { if (live) setRoutes([]) })
    return () => { live = false }
  }, [editable, listModels])
  const native = member.model !== null && typeof member.model === 'object' ? member.model : undefined
  const current = native !== undefined ? native.provider + SEP + native.model : ''
  if (!editable) {
    return (
      <div className={css.popoutSection}>
        <span className={css.popoutLabel}>{t('memberModelLabel')}</span>
        <div className={css.popoutText}>{runningModel || modelText(member, t)}</div>
      </div>
    )
  }
  const value = picked ?? current
  const listed = routes?.some(r => r.models.some(m => r.provider + SEP + m.id === value)) ?? false
  const choose = (key: string): void => {
    setPicked(key)
    setNote(undefined)
    setError(undefined)
    const [provider, model] = key.split(SEP)
    const next: MemberModel | null = key === '' || provider === undefined || model === undefined ? null : { provider, model }
    updateMember(member.id, { model: next }).then(() => { setNote('saved') }).catch((reason: unknown) => { setPicked(undefined); setError(errorText(reason, t)) })
  }
  return (
    <div className={css.popoutSection}>
      <div className={css.popoutLabel}>
        <label htmlFor={`member-card-model-${member.id}`}>{t('memberModelLabel')}</label>
        {note === 'saved' && <span className={css.popoutSaved} role="status">{t('memberSaved')}</span>}
      </div>
      {runningModel !== undefined && <p className={css.popoutText}>{runningModel}</p>}
      <select id={`member-card-model-${member.id}`} className={css.popoutSelect} value={value} disabled={routes === undefined} onChange={(event) => { choose(event.target.value) }}>
        <option value="">{routes === undefined ? t('memberModelLoading') : t('defaultModel')}</option>
        {value !== '' && !listed && (
          <option value={value}>{value.replace(SEP, '/')}</option>
        )}
        {routes?.map(route => (
          <optgroup key={route.provider} label={route.error === undefined ? route.name : t('memberModelRouteError', { route: route.name, error: route.error })}>
            {route.models.map(m => <option key={m.id} value={route.provider + SEP + m.id}>{m.name === m.id ? m.id : `${m.name} (${m.id})`}</option>)}
          </optgroup>
        ))}
      </select>
      {error !== undefined && <div className={css.sendError} role="alert">{error}</div>}
    </div>
  )
}

/** Avatar picker that saves on a click: built-in portraits, earlier uploads, or a new upload (cropped first). */
function AvatarPicker({ member, current, listUploadedAvatars, updateMember, onSaved, t }: {
  member: ChannelMember
  current: string
  listUploadedAvatars?: () => Promise<readonly string[]>
  updateMember: Update
  onSaved: (avatar: string, version?: string) => void
  t: T
}) {
  const collabUrl = useCollabUrl()
  const [uploads, setUploads] = useState<readonly string[]>(current.startsWith('upload:') ? [current] : [])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [cropImage, setCropImage] = useState<HTMLImageElement>()
  const fileInput = useRef<HTMLInputElement>(null)
  useEffect(() => () => { if (cropImage) URL.revokeObjectURL(cropImage.src) }, [cropImage])
  useEffect(() => {
    if (!listUploadedAvatars) return
    let live = true
    listUploadedAvatars().then((list) => { if (live) setUploads(prev => [...new Set([...prev, ...list])]) }).catch(() => { /* built-ins still work */ })
    return () => { live = false }
  }, [listUploadedAvatars])
  const pick = (slug: string): void => {
    if (busy || slug === current) return
    setBusy(true)
    setError(undefined)
    updateMember(member.id, { avatar: slug }).then(() => { onSaved(slug) }).catch((reason: unknown) => { setError(errorText(reason, t)) }).finally(() => { setBusy(false) })
  }
  const upload = (png: string): void => {
    setBusy(true)
    setError(undefined)
    uploadAvatar(member.id, png, collabUrl).then((updated) => { onSaved(updated.avatar ?? '', updated.avatarVersion) }).catch((reason: unknown) => {
      const message = reason instanceof Error ? reason.message : String(reason)
      setError(message === 'avatar-png' ? t('memberAvatarPngError') : message === 'avatar-size' ? t('memberAvatarSizeError') : message === 'avatar-convert' ? t('memberAvatarConvertError') : errorText(reason, t))
    }).finally(() => { setBusy(false) })
  }
  return (
    <div className={css.popoutPicker}>
      <span className={css.popoutPickerGrid} role="radiogroup" aria-label={t('memberAvatar')}>
        {['', ...AVATARS, ...(listUploadedAvatars ? uploads : [])].map(slug => (
          <button
            key={slug === '' ? 'none' : slug}
            type="button"
            role="radio"
            aria-checked={current === slug}
            className={css.avatarOption}
            title={slug === '' ? t('memberAvatarNone') : slug.startsWith('upload:') ? t('memberAvatarCustom') : slug}
            disabled={busy}
            onClick={() => { pick(slug) }}
          >
            <Avatar id={member.id} name={member.name} avatar={slug} small />
          </button>
        ))}
        <button type="button" className={`${css.avatarOption} ${css.popoutUpload}`} title={t('memberAvatarUpload')} aria-label={t('memberAvatarUpload')} disabled={busy} onClick={() => fileInput.current?.click()}>
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M12 5v14M5 12h14" /></svg>
        </button>
      </span>
      <input ref={fileInput} type="file" accept="image/png,image/jpeg,image/webp" hidden onChange={(event) => {
        const file = event.target.files?.[0]
        event.target.value = ''
        if (!file) return
        setError(undefined)
        loadAvatar(file).then(setCropImage).catch((reason: unknown) => {
          setError(reason instanceof Error && reason.message === 'avatar-size' ? t('memberAvatarSizeError') : t('memberAvatarPngError'))
        })
      }} />
      {error !== undefined && <div className={css.sendError} role="alert">{error}</div>}
      {cropImage && <AvatarCropDialog image={cropImage} t={t} onCancel={() => { setCropImage(undefined) }} onConfirm={(png) => { setCropImage(undefined); upload(png) }} />}
    </div>
  )
}
