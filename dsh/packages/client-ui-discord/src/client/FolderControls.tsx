/**
 * #2751: which folder a channel works in, and how freely its members change files there.
 * The header always shows both; the folder tag opens the dialog that changes them.
 * Wording borrows from Codex app projects and Claude Code desktop: one main folder, some extras.
 */
import { useEffect, useRef, useState } from 'react'
import type { TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { AccessLevel, ChannelActions, FolderListing, RecentFolder, RoomFolders } from './channel-source.ts'
import { ServiceError } from './channel-source.ts'
import type { NS } from './locales.ts'
import base from './ChannelsPage.module.css'
import css from './FolderControls.module.css'

type T = TranslateNS<typeof NS>
type FolderActions = Required<Pick<ChannelActions, 'setRoomFolders' | 'pickFolder' | 'listFolders' | 'recentFolders'>>

const ACCESS_LABEL = { full: 'accessFull', edit: 'accessEdit', ask: 'accessAsk', readonly: 'accessReadonly', unknown: 'accessUnknown' } as const
const ACCESS_HINT = { full: 'accessFullHint', edit: 'accessEditHint', ask: 'accessAskHint', readonly: 'accessReadonlyHint', unknown: 'accessUnknownHint' } as const

/** Last part of a path, for the tag: `/Users/me/proj` → `proj`, `C:\` → `C:\`. */
export function folderName(path: string): string {
  const parts = path.split(/[\\/]+/).filter(Boolean)
  return parts[parts.length - 1] ?? path
}

/** A service refusal is already a plain sentence; anything else keeps its own text. */
function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

/** The two header tags (folder, access) and the shared-folder line. */
export function FolderTags({ folders, t, onOpen }: { folders: RoomFolders; t: T; onOpen: () => void }) {
  const [explain, setExplain] = useState(false)
  const box = useRef<HTMLSpanElement>(null)
  useEffect(() => {
    if (!explain) return
    const away = (event: MouseEvent) => { if (!box.current?.contains(event.target as Node)) setExplain(false) }
    document.addEventListener('mousedown', away)
    return () => { document.removeEventListener('mousedown', away) }
  }, [explain])
  const level: AccessLevel | undefined = folders.access?.level
  const extras = folders.extra_paths.length
  return <span className={css.tags}>
    {folders.folder_set
      ? <button type="button" className={css.folderTag} title={t('folderTagTitle', { path: [folders.workspace_path, ...folders.extra_paths].join('\n') })} onClick={onOpen}>
          <span aria-hidden="true">📁</span>
          <span className={css.tagName}>{folderName(folders.workspace_path)}</span>
          {extras > 0 && <span className={css.tagMore}>{t('folderExtras', { count: extras })}</span>}
        </button>
      : <button type="button" className={`${css.folderTag} ${css.folderUnset}`} title={t('folderNoneTitle')} onClick={onOpen}>
          <span aria-hidden="true">📁</span>{t('folderNone')}
        </button>}
    {level !== undefined && <span ref={box} className={css.accessBox}>
      <button type="button" className={`${css.accessTag} ${css[`access_${level}`]}`} aria-expanded={explain} title={t(ACCESS_HINT[level])} onClick={() => { setExplain(open => !open) }}>
        {level === 'full' && <span aria-hidden="true">⚠</span>}{t(ACCESS_LABEL[level])}
      </button>
      {explain && <span className={css.accessPop} role="dialog" aria-label={t(ACCESS_LABEL[level])}>
        <strong>{t(ACCESS_HINT[level])}</strong>
        {(folders.access?.members.length ?? 0) > 0 && <>
          <span className={css.popLabel}>{t('accessMembers')}</span>
          <ul className={css.popList}>
            {folders.access?.members.map(member => <li key={member.id}>
              <span>{member.name}</span>
              <span className={css[`access_${member.level}`]}>{t(ACCESS_LABEL[member.level])}</span>
              {member.source === 'default' && <span className={css.popDim}>{t('accessDefault')}</span>}
            </li>)}
          </ul>
        </>}
      </span>}
    </span>}
    {folders.folder_set && folders.shared_with.length > 0 && <span className={css.shared} role="note">{t('folderShared', { rooms: folders.shared_with.map(name => `#${name}`).join('、') })}</span>}
  </span>
}

type Target = 'main' | number | 'add'

/**
 * Change a channel's main folder and its extras. `asking` is the question a new channel opens
 * with: choosing a folder saves at once, and 先不选 closes without one.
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
  const [main, setMain] = useState(folders.folder_set ? folders.workspace_path : '')
  const [extras, setExtras] = useState<string[]>([...folders.extra_paths])
  const [target, setTarget] = useState<Target | undefined>(asking ? 'main' : undefined)
  const [view, setView] = useState<'menu' | 'browse' | 'recent'>('menu')
  const [listing, setListing] = useState<FolderListing>()
  const [recent, setRecent] = useState<readonly RecentFolder[]>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [notice, setNotice] = useState<string>()
  const dialogRef = useRef<HTMLElement>(null)
  useEffect(() => { dialogRef.current?.focus() }, [])
  // Escape closes even after the clicked button is gone (a folder list replaced it) and focus fell to the page.
  const closeRef = useRef(() => {})
  closeRef.current = () => { if (!busy) onClose() }
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape') closeRef.current() }
    window.addEventListener('keydown', onKey)
    return () => { window.removeEventListener('keydown', onKey) }
  }, [])

  const dirty = main !== (folders.folder_set ? folders.workspace_path : '') || extras.join('\n') !== folders.extra_paths.join('\n')

  async function save(nextMain: string, nextExtras: readonly string[]) {
    setBusy(true); setError(undefined)
    try {
      const result = await actions.setRoomFolders(roomId, nextMain ? { workspace_path: nextMain, extra_paths: nextExtras } : { workspace_path: null })
      onSaved(result)
      return true
    } catch (caught) {
      setError(messageOf(caught))
      return false
    } finally { setBusy(false) }
  }

  async function chosen(path: string) {
    const at = target
    setTarget(undefined); setView('menu'); setListing(undefined)
    if (at === 'main') {
      if (asking) { if (await save(path, extras)) onClose(); else setTarget('main'); return }
      setMain(path)
    } else if (at === 'add') setExtras(list => list.includes(path) ? list : [...list, path])
    else if (typeof at === 'number') setExtras(list => list.map((item, index) => index === at ? path : item))
  }

  async function browse(path?: string) {
    setBusy(true); setError(undefined)
    try { setListing(await actions.listFolders(path)); setView('browse') } catch (caught) { setError(messageOf(caught)) } finally { setBusy(false) }
  }

  async function pick() {
    setBusy(true); setError(undefined); setNotice(t('folderPicking'))
    try {
      const result = await actions.pickFolder()
      setNotice(undefined)
      if (result.path) await chosen(result.path)
    } catch (caught) {
      setNotice(undefined)
      // A phone, or a computer with no dialog to open: walk the folders in the page instead.
      if (caught instanceof ServiceError && (caught.code === 'not-local' || caught.code === 'unsupported' || caught.status === 403 || caught.status === 501)) {
        setNotice(caught.message); setBusy(false); await browse(main || undefined); return
      }
      setError(messageOf(caught))
    } finally { setBusy(false) }
  }

  async function showRecent() {
    setBusy(true); setError(undefined)
    try { setRecent(await actions.recentFolders()); setView('recent') } catch (caught) { setError(messageOf(caught)) } finally { setBusy(false) }
  }

  const chooser = target !== undefined && <section className={css.chooser} aria-label={t('folderChoose')}>
    {view === 'menu' && <div className={css.choices}>
      <button type="button" className={base.primaryButton} disabled={busy} onClick={() => { void pick() }}>{t('folderPickLocal')}</button>
      <button type="button" className={base.secondaryButton} disabled={busy} onClick={() => { void browse(main || undefined) }}>{t('folderBrowse')}</button>
      <button type="button" className={base.secondaryButton} disabled={busy} onClick={() => { void showRecent() }}>{t('folderRecent')}</button>
      {asking
        ? <button type="button" className={base.secondaryButton} disabled={busy} onClick={onClose}>{t('folderSkip')}</button>
        : <button type="button" className={base.secondaryButton} disabled={busy} onClick={() => { setTarget(undefined) }}>{t('cancel')}</button>}
    </div>}
    {view === 'browse' && listing && <div className={css.browser}>
      <div className={css.browserHead}>
        <button type="button" className={base.secondaryButton} disabled={busy || listing.parent === null} onClick={() => { void browse(listing.parent ?? undefined) }}>{t('folderUp')}</button>
        <button type="button" className={base.secondaryButton} disabled={busy} onClick={() => { void browse(listing.home) }}>{t('folderHome')}</button>
        {listing.roots?.map(root => <button key={root.path} type="button" className={base.secondaryButton} disabled={busy} onClick={() => { void browse(root.path) }}>{root.name}</button>)}
      </div>
      <code className={css.browserPath}>{listing.path}</code>
      <ul className={css.dirList}>
        {listing.dirs.length === 0 && <li className={css.popDim}>{t('folderEmpty')}</li>}
        {listing.dirs.map(dir => <li key={dir.path}><button type="button" disabled={busy} onClick={() => { void browse(dir.path) }}><span aria-hidden="true">📁</span>{dir.name}</button></li>)}
      </ul>
      <div className={base.dialogActions}>
        <button type="button" className={base.secondaryButton} disabled={busy} onClick={() => { setView('menu') }}>{t('cancel')}</button>
        <button type="button" className={base.primaryButton} disabled={busy} onClick={() => { void chosen(listing.path) }}>{t('folderUseThis')}</button>
      </div>
    </div>}
    {view === 'recent' && recent && <div className={css.browser}>
      <ul className={css.dirList}>
        {recent.length === 0 && <li className={css.popDim}>{t('folderRecentNone')}</li>}
        {recent.map(folder => <li key={folder.path}><button type="button" disabled={busy} title={folder.path} onClick={() => { void chosen(folder.path) }}>
          <span aria-hidden="true">📁</span>
          <span className={css.recentName}>{folder.name}<code>{folder.path}</code></span>
          {folder.rooms.length > 0 && <span className={css.popDim}>{t('folderRecentRooms', { rooms: folder.rooms.map(name => `#${name}`).join('、') })}</span>}
        </button></li>)}
      </ul>
      <div className={base.dialogActions}>
        <button type="button" className={base.secondaryButton} disabled={busy} onClick={() => { setView('menu') }}>{t('cancel')}</button>
      </div>
    </div>}
  </section>

  return <div className={`${base.dialogBackdrop} bh-motion-overlay`} onClick={() => { if (!busy) onClose() }}>
    <section ref={dialogRef} tabIndex={-1} className={`${base.dialog} ${css.dialog} bh-motion-modal`} role="dialog" aria-modal="true" aria-label={t(asking ? 'folderAskTitle' : 'folderDialogTitle')} onClick={event => { event.stopPropagation() }}>
      <h2 className={base.dialogTitle}>{t(asking ? 'folderAskTitle' : 'folderDialogTitle')}</h2>
      {asking
        ? <p className={css.hint}>{t('folderAskHint')}</p>
        : <>
          <div className={css.row}>
            <div className={css.rowHead}><strong>{t('folderMain')}</strong><span className={css.hint}>{t('folderMainHint')}</span></div>
            <div className={css.pathLine}>
              {main ? <code className={css.path}>{main}</code> : <span className={css.folderUnset}>{t('folderNone')}</span>}
              <button type="button" className={base.secondaryButton} disabled={busy} onClick={() => { setTarget('main'); setView('menu') }}>{t(main ? 'folderChange' : 'folderChoose')}</button>
              {main && <button type="button" className={base.secondaryButton} disabled={busy} onClick={() => { setMain(''); setExtras([]) }}>{t('folderClear')}</button>}
            </div>
            {target === 'main' && chooser}
          </div>
          <div className={css.row}>
            <div className={css.rowHead}><strong>{t('folderExtraTitle')}</strong><span className={css.hint}>{t('folderExtraHint')}</span></div>
            {extras.map((path, index) => <div key={path} className={css.pathLine}>
              <code className={css.path}>{path}</code>
              <button type="button" className={base.secondaryButton} disabled={busy} onClick={() => { setExtras(list => list.filter((_, at) => at !== index)) }}>{t('folderRemove')}</button>
            </div>)}
            {target !== 'main' && target !== undefined && chooser}
            {target === undefined && <button type="button" className={`${base.secondaryButton} ${css.addExtra}`} disabled={busy || !main} onClick={() => { setTarget('add'); setView('menu') }}>{t('folderAddExtra')}</button>}
          </div>
        </>}
      {asking && chooser}
      {notice !== undefined && <div className={css.hint} role="status">{notice}</div>}
      {error !== undefined && <div className="bh-feedback" data-tone="error" role="alert">{error}</div>}
      {!asking && <div className={base.dialogActions}>
        <button type="button" className={base.secondaryButton} disabled={busy} onClick={onClose}>{t('close')}</button>
        <button type="button" className={base.primaryButton} disabled={busy || !dirty} aria-busy={busy || undefined} onClick={() => { void save(main, extras).then(ok => { if (ok) onClose() }) }}>
          {busy && <span className="bh-spinner" aria-hidden="true" />}
          {t('folderSave')}
        </button>
      </div>}
    </section>
  </div>
}
