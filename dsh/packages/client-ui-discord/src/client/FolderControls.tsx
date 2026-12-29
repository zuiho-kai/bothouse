/**
 * #2751: which folder a channel works in, and how freely its members change files there.
 * The header shows both in one tag; the tag opens the dialog that changes the folders.
 * #2818: laid out after the Codex app's "Edit project" (a primary folder, "Add folder" for more,
 * the primary is where work starts) and its permission wording ("Full access: ... any file on
 * your computer"); every change saves at once, like picking a project folder there.
 */
import { useEffect, useRef, useState } from 'react'
import type { TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { AccessChoice, AccessFence, AccessLevel, ChannelActions, MemberAccess, FolderListing, RecentFolder, RoomFolders } from './channel-source.ts'
import { ServiceError } from './channel-source.ts'
import type { NS } from './locales.ts'
import base from './ChannelsPage.module.css'
import css from './FolderControls.module.css'

type T = TranslateNS<typeof NS>
type FolderActions = Required<Pick<ChannelActions, 'setRoomFolders' | 'pickFolder' | 'listFolders' | 'recentFolders'>> & Pick<ChannelActions, 'setRoomAccess'>

const ACCESS_LABEL = { full: 'accessFull', edit: 'accessEdit', ask: 'accessAsk', readonly: 'accessReadonly', unknown: 'accessUnknown' } as const
const ACCESS_HINT = { full: 'accessFullHint', edit: 'accessEditHint', ask: 'accessAskHint', readonly: 'accessReadonlyHint', unknown: 'accessUnknownHint' } as const
const FENCE_TEXT = { full: 'fenceFull', half: 'fenceHalf', remind: 'fenceRemind', off: 'fenceOff' } as const
const FENCE_SHORT = { full: 'fenceTagFull', half: 'fenceTagHalf', remind: 'fenceTagRemind' } as const
export const ACCESS_CHOICES = ['readonly', 'ask', 'edit', 'full'] as const satisfies readonly AccessChoice[]

/** What a bound folder does to writes outside it at this level; full access has no fence. */
export function fenceText(level: AccessLevel, fence: AccessFence | undefined, t: T): string | undefined {
  if (level === 'unknown') return undefined
  if (level === 'full') return t('fenceOff')
  // The bridge did not say how far the fence reaches (no access table): claim nothing.
  return fence === undefined ? undefined : t(FENCE_TEXT[fence])
}

/**
 * The four levels as one segmented control (radio group). `value` is the selected level, if one applies to everybody.
 * Used for the whole channel in the folder dialog and for one member on the member card.
 */
export function AccessSegments({ value, label, disabled, fullDisabled, onPick, t }: { value: AccessLevel | undefined; label: string; disabled?: boolean; fullDisabled?: boolean; onPick: (level: AccessChoice) => void; t: T }) {
  return <div className={css.segments} role="radiogroup" aria-label={label}>
    {ACCESS_CHOICES.map(level => <button key={level} type="button" role="radio" aria-checked={value === level} data-level={level} className={css.segment} disabled={disabled || (fullDisabled && level === 'full')} onClick={() => { if (value !== level) onPick(level) }}>{t(ACCESS_LABEL[level])}</button>)}
  </div>
}

const LEVEL_FREEDOM: Readonly<Record<AccessLevel, number>> = { readonly: 0, ask: 1, edit: 2, unknown: 3, full: 4 }
const FENCE_STRENGTH: readonly AccessFence[] = ['off', 'remind', 'half', 'full']

/**
 * What the channel as a whole runs at. With a channel-wide pick that is the pick, its fence is the weakest one among the
 * members it governs (those the bridge can switch), and members already freer than the pick are listed as exceptions.
 * Without a pick it is the freest member's level and the service's weakest fence, as before.
 */
export function channelAccess(access: NonNullable<RoomFolders['access']>): { level: AccessLevel; fence: AccessFence | undefined; exceptions: readonly MemberAccess[] } {
  const choice = access.choice ?? undefined
  if (choice === undefined) return { level: access.level, fence: access.fence, exceptions: [] }
  const governed = access.members.filter(member => member.switchable === true && member.level !== 'full')
  const fences = governed.flatMap(member => (member.fence === undefined ? [] : [FENCE_STRENGTH.indexOf(member.fence)]))
  return {
    level: choice,
    fence: choice === 'full' || fences.length === 0 ? undefined : FENCE_STRENGTH[Math.min(...fences)],
    exceptions: access.members.filter(member => LEVEL_FREEDOM[member.level] > LEVEL_FREEDOM[choice]),
  }
}

/** The level the dialog shows as picked: the channel's pick, else the one level every member has. */
export function shownChoice(access: NonNullable<RoomFolders['access']>): AccessChoice | undefined {
  if (access.choice) return access.choice
  const levels = new Set(access.members.map(member => member.level))
  const only = levels.size === 1 ? [...levels][0] : undefined
  return ACCESS_CHOICES.find(level => level === only)
}

/** Last part of a path, for the tag: `/Users/me/proj` → `proj`, `C:\` → `C:\`. */
export function folderName(path: string): string {
  const parts = path.split(/[\\/]+/).filter(Boolean)
  return parts[parts.length - 1] ?? path
}

/** A service refusal is already a plain sentence; anything else keeps its own text. */
function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

function FolderIcon() {
  return <svg className={css.icon} width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z" /></svg>
}

/** The header tag: the channel's folder and its members' access, one button that opens the dialog. */
export function FolderTag({ folders, t, onOpen }: { folders: RoomFolders; t: T; onOpen: () => void }) {
  const shown = folders.access === undefined ? undefined : channelAccess(folders.access)
  const level = shown?.level
  const fence = folders.folder_set && level !== undefined && level !== 'full' ? shown?.fence : undefined
  const extras = folders.extra_paths.length
  const except = shown?.exceptions ?? []
  const title = folders.folder_set ? t('folderTagTitle', { path: [folders.workspace_path, ...folders.extra_paths].join('\n') }) : t('folderNoneTitle')
  const fullTitle = level === undefined ? title : [title, t(ACCESS_HINT[level]), folders.folder_set ? fenceText(level, shown?.fence, t) : undefined,
    ...(except.length > 0 ? [t('accessExceptTitle'), ...except.map(member => `${member.name}: ${t(ACCESS_LABEL[member.level])}`)] : [])].filter(line => line !== undefined && line !== '').join('\n')
  return <button type="button" className={css.tag} data-unset={!folders.folder_set || undefined} title={fullTitle} onClick={onOpen}>
    <FolderIcon />
    <span className={css.tagName}>{folders.folder_set ? folderName(folders.workspace_path) : t('folderChoose')}</span>
    {folders.folder_set && extras > 0 && <span className={css.tagMore}>{t('folderExtras', { count: extras })}</span>}
    {level !== undefined && <span className={css.tagAccess} data-level={level}>{t(ACCESS_LABEL[level])}</span>}
    {fence !== undefined && fence !== 'off' && <span className={css.tagFence} data-fence={fence}>{t(FENCE_SHORT[fence])}</span>}
    {except.length > 0 && <span className={css.tagMore} data-except="true">{t('accessExcept')}</span>}
  </button>
}

/**
 * #2855: the same folder in a workspace, as plain text. A workspace works in its chat channel's folder and cannot
 * change it, so there is nothing to click; the path and the channel it follows are in the hover text. A channel
 * with no folder shows nothing here.
 */
export function FolderLine({ folders, channel, t }: { folders: RoomFolders; channel: string; t: T }) {
  if (!folders.folder_set) return null
  return <span className={css.line} title={t('folderLineTitle', { path: [folders.workspace_path, ...folders.extra_paths].join('\n'), channel })}>
    <FolderIcon />
    <span className={css.lineName}>{folderName(folders.workspace_path)}</span>
  </span>
}

/** One folder: its name over its path, and what can be done with it on the right. */
function FolderRow({ path, children }: { path: string; children: React.ReactNode }) {
  return <div className={css.item}>
    <FolderIcon />
    <span className={css.itemText}><strong>{folderName(path)}</strong><code title={path}>{path}</code></span>
    {children}
  </div>
}

/**
 * A channel's main folder, its extras and its members' access. Every change saves at once.
 * `asking` is the question a new channel opens with: it stays open after picking a folder so access can be adjusted too.
 */
export function FolderDialog({ roomId, folders, asking = false, actions, t, onClose, onSaved }: {
  roomId: number
  folders: RoomFolders
  asking?: boolean
  actions: FolderActions
  t: T
  onClose: () => void
  onSaved: (folders: RoomFolders) => void
}) {
  const main = folders.folder_set ? folders.workspace_path : ''
  const extras = folders.extra_paths
  // Which folder the in-page folder list is choosing, when this computer's own dialog cannot open.
  const [browsing, setBrowsing] = useState<{ readonly extra: boolean; readonly grantFull: boolean; readonly listing: FolderListing }>()
  const [recent, setRecent] = useState<readonly RecentFolder[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [notice, setNotice] = useState<string>()
  const dialogRef = useRef<HTMLElement>(null)
  useEffect(() => { dialogRef.current?.focus() }, [])
  useEffect(() => {
    let live = true
    actions.recentFolders().then(list => { if (live) setRecent(list) }).catch(() => { /* the list is a shortcut only */ })
    return () => { live = false }
  }, []) // eslint-disable-line react-hooks/exhaustive-deps
  // Escape closes even after the clicked button is gone (a folder list replaced it) and focus fell to the page.
  const closeRef = useRef(() => {})
  closeRef.current = () => { if (!busy) onClose() }
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape') closeRef.current() }
    window.addEventListener('keydown', onKey)
    return () => { window.removeEventListener('keydown', onKey) }
  }, [])

  async function run<R>(work: () => Promise<R>): Promise<R | undefined> {
    setBusy(true); setError(undefined)
    try { return await work() } catch (caught) { setError(messageOf(caught)); return undefined } finally { setBusy(false) }
  }

  async function save(nextMain: string, nextExtras: readonly string[], grantFull = false) {
    const hadFull = !nextMain && access !== undefined && (access.choice === 'full' || access.members.some(member => member.level === 'full'))
    const result = await run(() => actions.setRoomFolders(roomId, nextMain ? { workspace_path: nextMain, extra_paths: nextExtras } : { workspace_path: null }))
    if (result === undefined) return
    onSaved(result)
    if (hadFull) {
      const next = result.access
      const onlyReadonly = next !== undefined
        && next.level === 'readonly'
        && (next.choice == null || next.choice === 'readonly')
        && next.members.every(member => member.level === 'readonly')
      setNotice(t(onlyReadonly ? 'folderRemovedFullDowngraded' : 'folderRemovedFullCleared'))
      return
    }
    setNotice(undefined)
    if (nextMain && grantFull && actions.setRoomAccess !== undefined) {
      const upgraded = await run(() => actions.setRoomAccess!(roomId, { level: 'full' }))
      if (upgraded !== undefined) onSaved(upgraded)
    }
  }

  async function chosen(path: string, extra: boolean, grantFull = false) {
    setBrowsing(undefined)
    if (!extra) await save(path, extras.filter(item => item !== path), grantFull)
    else if (path !== main && !extras.includes(path)) await save(main, [...extras, path])
  }

  async function browse(extra: boolean, path?: string, grantFull = false) {
    const listing = await run(() => actions.listFolders(path))
    if (listing !== undefined) setBrowsing({ extra, grantFull, listing })
  }

  /** This computer's own folder dialog; a phone or a remote page walks the folders in the page instead. */
  async function pick(extra: boolean, grantFull = false) {
    setBusy(true); setError(undefined); setNotice(t('folderPicking'))
    try {
      const result = await actions.pickFolder()
      setBusy(false)
      if (result.path) { setNotice(undefined); await chosen(result.path, extra, grantFull) }
      else setNotice(grantFull ? t('accessFullCancelled') : undefined)
    } catch (caught) {
      setBusy(false)
      if (caught instanceof ServiceError && (caught.code === 'not-local' || caught.code === 'unsupported' || caught.status === 403 || caught.status === 501)) {
        setNotice(caught.message); await browse(extra, main || undefined, grantFull); return
      }
      setNotice(undefined); setError(messageOf(caught))
    }
  }

  const access = folders.access
  const canSwitch = access !== undefined && actions.setRoomAccess !== undefined && access.choice !== undefined && access.members.some(member => member.switchable === true)
  const title = t(asking ? 'folderAskTitle' : 'folderDialogTitle')
  const listing = browsing?.listing
  return <div className={`${base.dialogBackdrop} bh-motion-overlay`} onClick={() => { if (!busy) onClose() }}>
    <section ref={dialogRef} tabIndex={-1} className={`${base.dialog} ${css.dialog} bh-motion-modal`} role="dialog" aria-modal="true" aria-label={title} onClick={event => { event.stopPropagation() }}>
      <h2 className={base.dialogTitle}>{title}</h2>
      {listing !== undefined
        ? <div className={css.group}>
          <div className={css.browserHead}>
            <button type="button" className={css.textButton} disabled={busy || listing.parent === null} onClick={() => { void browse(browsing!.extra, listing.parent ?? undefined, browsing!.grantFull) }}>{t('folderUp')}</button>
            <button type="button" className={css.textButton} disabled={busy} onClick={() => { void browse(browsing!.extra, listing.home, browsing!.grantFull) }}>{t('folderHome')}</button>
            {listing.roots?.map(root => <button key={root.path} type="button" className={css.textButton} disabled={busy} onClick={() => { void browse(browsing!.extra, root.path, browsing!.grantFull) }}>{root.name}</button>)}
          </div>
          <code className={css.browserPath}>{listing.path}</code>
          <ul className={css.list}>
            {listing.dirs.length === 0 && <li className={css.hint}>{t('folderEmpty')}</li>}
            {listing.dirs.map(dir => <li key={dir.path}><button type="button" disabled={busy} onClick={() => { void browse(browsing!.extra, dir.path, browsing!.grantFull) }}><FolderIcon />{dir.name}</button></li>)}
          </ul>
        </div>
        : <>
          <div className={css.group}>
            <div className={css.groupHead}><strong>{t('folderMain')}</strong><span className={css.hint}>{t('folderMainHint')}</span></div>
            {main
              ? <FolderRow path={main}>
                <button type="button" className={css.textButton} disabled={busy} onClick={() => { void pick(false) }}>{t('folderChange')}</button>
                <button type="button" className={css.textButton} disabled={busy} onClick={() => { void save('', []) }}>{t('folderRemove')}</button>
              </FolderRow>
              : <button type="button" className={`${css.item} ${css.itemEmpty}`} disabled={busy} onClick={() => { void pick(false) }}><FolderIcon /><span className={css.itemText}><strong>{t('folderChoose')}</strong><span>{t('folderNoneTitle')}</span></span></button>}
            {main && folders.shared_with.length > 0 && <span className={css.shared} role="note">{t('folderShared', { rooms: folders.shared_with.map(name => `#${name}`).join('、') })}</span>}
            {!main && recent.length > 0 && <>
              <span className={css.hint}>{t('folderRecent')}</span>
              <ul className={css.list}>
                {recent.map(folder => <li key={folder.path}><button type="button" disabled={busy} title={folder.path} onClick={() => { void chosen(folder.path, false) }}>
                  <FolderIcon />
                  <span className={css.itemText}><strong>{folder.name}</strong><code>{folder.path}</code></span>
                  {folder.rooms.length > 0 && <span className={css.hint}>{t('folderRecentRooms', { rooms: folder.rooms.map(name => `#${name}`).join('、') })}</span>}
                </button></li>)}
              </ul>
            </>}
          </div>
          {main && <div className={css.group}>
            <div className={css.groupHead}><strong>{t('folderExtraTitle')}</strong><span className={css.hint}>{t('folderExtraHint')}</span></div>
            {extras.map(path => <FolderRow key={path} path={path}>
              <button type="button" className={css.textButton} disabled={busy} onClick={() => { void save(main, extras.filter(item => item !== path)) }}>{t('folderRemove')}</button>
            </FolderRow>)}
            <button type="button" className={`${css.item} ${css.itemEmpty}`} disabled={busy} onClick={() => { void pick(true) }}><span className={css.plus} aria-hidden="true">+</span><span className={css.itemText}><strong>{t('folderAddExtra')}</strong></span></button>
          </div>}
          {access !== undefined && <div className={css.group}>
            <div className={css.groupHead}><strong>{t('accessTitle')}</strong></div>
            {canSwitch
              && <AccessSegments value={shownChoice(access)} disabled={busy} label={t('accessGroupLabel')} t={t} onPick={level => {
                if (level === 'full' && !folders.folder_set) { void pick(false, true); return }
                setNotice(undefined)
                void run(() => actions.setRoomAccess!(roomId, { level })).then(result => { if (result !== undefined) onSaved(result) })
              }} />}
            <div className={css.access} data-level={channelAccess(access).level}>
              {!folders.folder_set && <span className={css.hint}>{t(canSwitch ? 'accessChooseFolderAction' : 'accessChooseFolder')}</span>}
              <span>{t(ACCESS_HINT[channelAccess(access).level])}</span>
              {folders.folder_set && fenceText(channelAccess(access).level, channelAccess(access).fence, t) !== undefined && <span className={css.hint}>{fenceText(channelAccess(access).level, channelAccess(access).fence, t)}</span>}
              {access.members.length > 0 && <ul className={css.members}>
                {access.members.map(member => <li key={member.id} title={member.switchable === false ? t('accessFixed') : undefined}>
                  <span>{member.name}</span>
                  <span className={css.tagAccess} data-level={member.level}>{t(ACCESS_LABEL[member.level])}</span>
                  {member.source === 'default' && <span className={css.hint}>{t('accessDefault')}</span>}
                  {member.switchable === false && <span className={css.hint}>{t('accessFixed')}</span>}
                  {folders.folder_set && fenceText(member.level, member.fence, t) !== undefined && <span className={css.hint}>{fenceText(member.level, member.fence, t)}</span>}
                </li>)}
              </ul>}
            </div>
          </div>}
        </>}
      {notice !== undefined && <div className={css.hint} role="status">{notice}</div>}
      {error !== undefined && <div className="bh-feedback" data-tone="error" role="alert">{error}</div>}
      <div className={base.dialogActions}>
        {listing !== undefined
          ? <>
            <button type="button" className={base.secondaryButton} disabled={busy} onClick={() => { setNotice(browsing?.grantFull ? t('accessFullCancelled') : undefined); setBrowsing(undefined) }}>{t('cancel')}</button>
            <button type="button" className={base.primaryButton} disabled={busy} onClick={() => { void chosen(listing.path, browsing!.extra, browsing!.grantFull) }}>{t('folderUseThis')}</button>
          </>
          : <button type="button" className={asking && main ? base.primaryButton : base.secondaryButton} disabled={busy} onClick={onClose}>{t(asking ? (main ? 'folderDone' : 'folderSkip') : 'close')}</button>}
      </div>
    </section>
  </div>
}
