/**
 * Add/edit dialog for one channel member. Adding asks one thing only: which
 * role to connect (DSH, or a CLI installed on this machine: Claude Code, Codex,
 * Gemini); the name follows the software and the avatar is matched from it
 * (#1798, user: 「最多搞个这个接入角色选择」「人设 名字 头像啥的都进阶玩法」).
 * Editing an existing member shows avatar, persona, name, model and permission
 * at once (12-11: no 「可选」 fold to open first). Submission goes through the injected action; the host's refusal
 * (name taken, model unavailable) is shown inline and the form keeps its values.
 */
import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import type { TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { ChannelMember, LocalCli, MemberInput, MemberPersona, ModelRoute, PermissionPreset } from './channel-source.ts'
import { errorText } from './channel-source.ts'
import type { NS } from './locales.ts'
import { Avatar } from './Avatar.tsx'
import { renamePersonaIdentity } from './persona.ts'
import { AVATARS } from './avatars.ts'
import { loadAvatar, uploadAvatar } from './avatar-upload.ts'
import { useCollabUrl } from './collab-url.ts'
import { AvatarCropDialog } from './AvatarCropDialog.tsx'
import { MemberQuota } from './panels/MemberQuota.tsx'
import type { QuotaWindow } from './channel-source.ts'
import css from './ChannelsPage.module.css'

/** Which member the dialog edits; absent member means "add". */
export interface MemberDialogProps {
  readonly member: ChannelMember | undefined
  readonly members?: readonly ChannelMember[]
  readonly listPersonas?: () => Promise<readonly MemberPersona[]>
  /** #3062: earlier uploads (upload:<file>) offered in the avatar picker; absent on a friend's page. */
  readonly listUploadedAvatars?: () => Promise<readonly string[]>
  readonly listModels: () => Promise<readonly ModelRoute[]>
  readonly listClis: () => Promise<readonly LocalCli[]>
  readonly onSubmit: (input: MemberInput) => Promise<void>
  readonly onClose: () => void
  /** #2404: the edited member's 额度 (old page profile quota part); absent on a friend's page. */
  readonly memberQuota?: (id: string) => Promise<{ readonly windows?: readonly QuotaWindow[] } | null>
  /** 12-11: quick actions (@ / 私信 / 移除) shown beside the avatar when editing, so the card needs no second stop. */
  readonly actions?: ReactNode
  readonly t: TranslateNS<typeof NS>
}

const SEP = '\u0000'

/**
 * CLI choices offered for a local-CLI member, in display order (user request 2026-10-23). Gemini CLI is not offered
 * (user 12-06: Google stopped serving it to personal accounts on 2026-06-18; the adapter stays, Antigravity CLI replaces it).
 */
const CLI_CHOICES: readonly { readonly cli: string; readonly label: string }[] = [
  { cli: 'claude', label: 'Claude Code' },
  { cli: 'codex', label: 'Codex' },
  { cli: 'antigravity', label: 'Antigravity' },
]

/** Roles offered when adding a member (#1798): DSH first, then the local CLIs. */
const ROLE_CHOICES: readonly { readonly cli: string; readonly label: string }[] = [
  { cli: '', label: 'DSH' },
  ...CLI_CHOICES,
]

const NO_MEMBERS: readonly ChannelMember[] = []

type MemberType = 'dsh' | 'cli'

/** DSH's built-in permission presets in DSH's own order; default = DSH default workspace-write (collab/cli-member.mjs DEFAULT_PERMISSION_PRESET). */
const PRESETS = [
  { id: 'read-only', label: 'permissionReadOnly', hint: 'permissionReadOnlyHint' },
  { id: 'workspace-write', label: 'permissionWorkspaceWrite', hint: 'permissionWorkspaceWriteHint' },
  { id: 'danger-full-access', label: 'permissionFullAccess', hint: 'permissionFullAccessHint' },
] as const satisfies readonly { readonly id: PermissionPreset; readonly label: string; readonly hint: string }[]
const DEFAULT_PRESET: PermissionPreset = 'workspace-write'

/**
 * Render the member dialog.
 * @param props - target member, actions, and copy.
 * @returns a modal form.
 */
export function MemberDialog({ member, members = NO_MEMBERS, listModels, listClis, listPersonas, listUploadedAvatars, onSubmit, onClose, memberQuota, actions, t }: MemberDialogProps) {
  const collabUrl = useCollabUrl()
  const [name, setName] = useState(member?.name ?? 'DSH')
  const [nameCustomized, setNameCustomized] = useState<boolean | undefined>(member === undefined ? false : member.nameCustomized)
  const [keepName, setKeepName] = useState(true)
  const [personas, setPersonas] = useState<readonly MemberPersona[]>([])
  const [personaSlug, setPersonaSlug] = useState('')
  const [persona, setPersona] = useState(member?.persona ?? '')
  const nativeModel = member?.model && typeof member.model !== 'string' ? member.model : undefined
  const [modelKey, setModelKey] = useState(nativeModel ? nativeModel.provider + SEP + nativeModel.model : '')
  const [claudeModel, setClaudeModel] = useState(member?.cli === 'claude' && typeof member.model === 'string' ? member.model : '')
  const [claudeModelChanged, setClaudeModelChanged] = useState(false)
  const [routes, setRoutes] = useState<readonly ModelRoute[] | undefined>(undefined)
  const [error, setError] = useState<string | undefined>(undefined)
  const [busy, setBusy] = useState(false)
  // Editing keeps the member's kind, so changing only its avatar does not turn a CLI member into a model one.
  const [type, setType] = useState<MemberType>(member?.cli !== undefined ? 'cli' : 'dsh')
  const [clis, setClis] = useState<readonly LocalCli[] | undefined>(undefined)
  const [cli, setCli] = useState<string>(member?.cli ?? '')
  const [preset, setPreset] = useState<PermissionPreset>(member?.permissionPreset ?? DEFAULT_PRESET)
  const [avatar, setAvatar] = useState(member?.avatar ?? '')
  const [uploads, setUploads] = useState<readonly string[]>(member?.avatar?.startsWith('upload:') ? [member.avatar] : [])
  const remember = (value: string): void => {
    if (value.startsWith('upload:')) setUploads(list => [value, ...list.filter(v => v !== value)])
  }
  const [pendingPng, setPendingPng] = useState<string | undefined>()
  const [preview, setPreview] = useState<string | undefined>()
  const fileInput = useRef<HTMLInputElement>(null)
  const [cropImage, setCropImage] = useState<HTMLImageElement>()
  useEffect(() => () => { if (cropImage) URL.revokeObjectURL(cropImage.src) }, [cropImage])
  const selectAvatar = async (file: File): Promise<void> => {
    setBusy(true)
    setError(undefined)
    try { setCropImage(await loadAvatar(file)) } catch (reason) {
      const message = reason instanceof Error ? reason.message : String(reason)
      setError(message === 'avatar-size' ? t('memberAvatarSizeError') : t('memberAvatarPngError'))
    } finally { setBusy(false) }
  }
  const changeAvatar = async (png?: string): Promise<void> => {
    setBusy(true)
    setError(undefined)
    try {
      if (member) {
        const updated = await uploadAvatar(member.id, png, collabUrl)
        setAvatar(updated.avatar ?? '')
        remember(updated.avatar ?? '')
      } else { setPendingPng(png); setAvatar('') }
      setPreview(png ? `data:image/png;base64,${png}` : undefined)
    } catch (reason) {
      const message = reason instanceof Error ? reason.message : String(reason)
      setError(message === 'avatar-png' ? t('memberAvatarPngError') : message === 'avatar-size' ? t('memberAvatarSizeError') : message === 'avatar-convert' ? t('memberAvatarConvertError') : errorText(reason, t))
    } finally { setBusy(false) }
  }

  const cliChoices = member?.cli && !CLI_CHOICES.some(choice => choice.cli === member.cli)
    ? [...CLI_CHOICES, { cli: member.cli, label: member.cli === 'dsh' ? 'DSH CLI' : member.cli === 'gemini' ? 'Gemini' : member.cli }]
    : CLI_CHOICES
  const backend = type === 'cli' ? cliChoices.find(c => c.cli === cli)?.label ?? cli : 'DSH'
  const automaticName = member?.cli === cli && !CLI_CHOICES.some(choice => choice.cli === cli) ? member.name : backend
  useEffect(() => {
    if (nameCustomized !== false || !automaticName) return
    const used = new Set(members.filter(m => m.id !== member?.id).map(m => m.name.toLowerCase()))
    let next = automaticName
    for (let n = 2; used.has(next.toLowerCase()); n++) next = `${automaticName}-${n}`
    if (next === name) return
    if (keepName && persona) setPersona(text => renamePersonaIdentity(text, name, next))
    setName(next)
  }, [automaticName, nameCustomized, members, member?.id, name, keepName, persona])
  useEffect(() => {
    if (listPersonas) listPersonas().then(setPersonas).catch(reason => setError(String(reason)))
  }, [listPersonas])
  // #3062: earlier uploads, once per opening; the member's own upload stays first while the list loads.
  useEffect(() => {
    if (!listUploadedAvatars || member === undefined) return
    let live = true
    listUploadedAvatars().then((list) => {
      if (live) setUploads(prev => [...new Set([...prev, ...list])])
    }).catch(() => { /* the built-in avatars still work */ })
    return () => { live = false }
  }, [listUploadedAvatars, member === undefined])
  // #3060: once the library is in, show which entry the member's saved persona came from (as-is or renamed to the member).
  const matchedPersona = useRef(false)
  useEffect(() => {
    if (matchedPersona.current || personas.length === 0) return
    matchedPersona.current = true
    const saved = (member?.persona ?? '').trim()
    if (!saved) return
    const hit = personas.find(p => p.text.trim() === saved || renamePersonaIdentity(p.text, p.name, member?.name ?? '').trim() === saved)
    if (hit) setPersonaSlug(hit.slug)
  }, [personas, member?.persona, member?.name])

  // One read of the host's model catalog per dialog opening.
  useEffect(() => {
    let live = true
    listModels().then((list) => { if (live) setRoutes(list) }).catch((reason: unknown) => {
      if (live) { setRoutes([]); setError(errorText(reason, t)) }
    })
    return () => { live = false }
  }, [listModels])

  // Detect local CLIs once: right away when adding (the role list greys out what is missing), else when a CLI member is edited.
  const adding = member === undefined
  const wantClis = (adding || type === 'cli') && clis === undefined
  useEffect(() => {
    if (!wantClis) return
    let live = true
    listClis().then((found) => {
      if (!live) return
      const list = Array.isArray(found) ? found : []
      setClis(list)
      if (!adding) setCli(prev => prev !== '' ? prev : CLI_CHOICES.find(c => list.some(l => l.cli === c.cli))?.cli ?? '')
    }).catch((reason: unknown) => {
      if (live) { setClis([]); setError(errorText(reason, t)) }
    })
    return () => { live = false }
  }, [wantClis, listClis, adding])

  const submit = (event: FormEvent): void => {
    event.preventDefault()
    if (busy || cropImage) return
    const [provider, model] = modelKey === '' ? [] : modelKey.split(SEP)
    setBusy(true)
    setError(undefined)
    const identity = nameCustomized === undefined ? {} : { nameCustomized }
    const input: MemberInput = type === 'cli'
      ? { name: name.trim(), ...identity, persona, avatar, ...(pendingPng ? { avatarPng: pendingPng } : {}), cli, permissionPreset: preset, ...(cli === 'claude' && (member?.cli !== 'claude' || claudeModelChanged) ? { model: claudeModel.trim() || null } : {}) }
      : { name: name.trim(), ...identity, persona, avatar, ...(pendingPng ? { avatarPng: pendingPng } : {}), model: provider !== undefined && model !== undefined ? { provider, model } : null }
    onSubmit(input).then(onClose).catch((reason: unknown) => {
      setError(errorText(reason, t, 'member', input.name))
    }).finally(() => { setBusy(false) })
  }

  const current = nativeModel ? nativeModel.provider + SEP + nativeModel.model : undefined
  const listed = routes?.some(r => r.models.some(m => r.provider + SEP + m.id === current)) ?? false

  return (
    <div className={css.dialogBackdrop} onMouseDown={(event) => { if (event.target === event.currentTarget) onClose() }}>
      <form
        className={css.dialog}
        role="dialog"
        aria-modal="true"
        aria-label={member === undefined ? t('memberDialogAdd') : t('memberDialogEdit', { name: member.name })}
        onSubmit={submit}
        onKeyDown={(event) => { if (event.key === 'Escape') onClose() }}
      >
        <h2 className={css.dialogTitle}>{member === undefined ? t('memberDialogAdd') : t('memberDialogEdit', { name: member.name })}</h2>
        {adding && (
          <div className={css.field} role="radiogroup" aria-label={t('memberRole')}>
            <span>{clis === undefined ? t('memberCliLoading') : t('memberRole')}</span>
            <span className={css.choiceRow}>
              {ROLE_CHOICES.map(({ cli: id, label }) => {
                const found = id === '' ? undefined : clis?.find(l => l.cli === id)
                const missing = id !== '' && found === undefined
                return (
                  <label key={id || 'dsh'} className={css.choice} title={found?.path}>
                    <input type="radio" name="member-role" value={id || 'dsh'} checked={id === '' ? type === 'dsh' : type === 'cli' && cli === id} disabled={missing}
                      onChange={() => { setType(id === '' ? 'dsh' : 'cli'); setCli(id); setError(undefined) }} />
                    {missing && clis !== undefined ? `${label} (${t('memberCliMissing')})` : label}
                  </label>
                )
              })}
            </span>
          </div>
        )}
        {!adding && <>
        {/* User 12-11: 「点击头像就能进入更换头像人设啥的界面」— editing opens with the avatar and persona
            in view (no 「可选」 fold to expand first); the big avatar itself picks a new image. */}
        <div className={css.memberEditHero}>
          <button type="button" className={css.memberEditAvatar} disabled={busy} title={t('memberAvatarChange')} aria-label={t('memberAvatarChange')} onClick={() => fileInput.current?.click()}>
            {preview ? <img src={preview} width={64} height={64} alt={t('memberAvatarCustom')} /> : <Avatar id={member?.id ?? 'new'} name={name.trim() || '?'} avatar={avatar} avatarVersion={avatar === member?.avatar ? member?.avatarVersion : undefined} />}
            <span className={css.memberEditAvatarHint} aria-hidden="true">{t('memberAvatarChange')}</span>
          </button>
          <div className={css.memberEditMeta}>
            <b>{name === backend ? name : `${name}·${backend}`}</b>
            {actions !== undefined && <div className={css.memberEditActions}>{actions}</div>}
          </div>
        </div>
        <div className={css.field}>
          <span id="member-avatar-label">{t('memberAvatar')}</span>
          <span className={css.avatarPicker} role="radiogroup" aria-labelledby="member-avatar-label">
            {['', ...AVATARS, ...(listUploadedAvatars ? uploads : [])].map(slug => (
              <button
                key={slug === '' ? 'none' : slug}
                type="button"
                role="radio"
                aria-checked={avatar === slug}
                className={css.avatarOption}
                title={slug === '' ? t('memberAvatarNone') : slug.startsWith('upload:') ? t('memberAvatarCustom') : slug}
                disabled={busy}
                onClick={() => { setAvatar(slug); setPendingPng(undefined); setPreview(undefined) }}
              >
                <Avatar id={member?.id ?? (name.trim() || 'new')} name={name.trim() || '?'} avatar={slug} />
              </button>
            ))}
          </span>
          <input ref={fileInput} type="file" accept="image/png,image/jpeg,image/webp" hidden aria-label={t('memberAvatarUpload')} onChange={event => {
            const file = event.target.files?.[0]
            event.target.value = ''
            if (file) void selectAvatar(file)
          }} />
          <button type="button" disabled={busy} className={css.secondaryButton} onClick={() => fileInput.current?.click()}>{t('memberAvatarUpload')}</button>
          {(preview || avatar.startsWith('upload:')) && <button type="button" disabled={busy} className={css.secondaryButton} onClick={() => { void changeAvatar() }}>{t('memberAvatarReset')}</button>}
          <span>{t('memberAvatarHint')}</span>
        </div>
        <label className={css.field}><span><input type="checkbox" checked={keepName} onChange={e => setKeepName(e.target.checked)} />{t('memberKeepName')}</span></label>
        <select className={css.fieldInput} aria-label={t('memberPersonaLibrary')} value={personaSlug} onChange={e => {
          setPersonaSlug(e.target.value)
          const p = personas.find(p => p.slug === e.target.value)
          setPersona(p ? (keepName ? renamePersonaIdentity(p.text, p.name, name) : p.text) : '')
          // #3061: the avatar is the member's own choice; picking a persona leaves it alone.
          if (p && !keepName) { setName(p.name); setNameCustomized(true) }
        }}><option value="">{t('memberPersonaNone')}</option>{personas.map(p => <option key={p.slug} value={p.slug}>{p.name}</option>)}</select>
        <label className={css.field}><span>{t('memberPersona')}</span><textarea className={css.fieldInput} rows={4} value={persona} maxLength={4000} onChange={e => setPersona(e.target.value)} /></label>
        <label className={css.field}>
          <span>{t('memberName')}</span>
          <input className={css.fieldInput} value={name} maxLength={32} onChange={(event) => {
            const next = event.target.value
            if (personaSlug && keepName && name) setPersona(renamePersonaIdentity(persona, name, next))
            setName(next)
            setNameCustomized(true)
          }} />
        </label>

        {type === 'cli' && (
          <div className={css.field} role="radiogroup" aria-label={t('memberCli')}>
            <span>{clis === undefined ? t('memberCliLoading') : t('memberCli')}</span>
            <span className={css.choiceRow}>
              {cliChoices.map(({ cli: id, label }) => {
                const found = clis?.find(l => l.cli === id)
                return (
                  <label key={id} className={css.choice} title={found?.path}>
                    <input type="radio" name="member-cli" value={id} checked={cli === id} disabled={found === undefined} onChange={() => { setCli(id) }} />
                    {found === undefined && clis !== undefined ? `${label} (${t('memberCliMissing')})` : label}
                  </label>
                )
              })}
            </span>
          </div>
        )}
        {type === 'cli' && cli === 'claude' && <label className={css.field}>
          <span>{t('memberModel')}</span>
          <input className={css.fieldInput} aria-label={t('memberModel')} value={claudeModel} placeholder={t('memberClaudeModelDefault')} onChange={event => { setClaudeModel(event.target.value); setClaudeModelChanged(true) }} />
          <span>{t('memberClaudeModelHint')}</span>
        </label>}
        {type === 'cli' && (
          <label className={css.field}>
            <span>{t('memberPermission')}</span>
            <select className={css.fieldInput} aria-label={t('memberPermission')} value={preset} onChange={(event) => { setPreset(event.target.value as PermissionPreset) }}>
              {PRESETS.map(p => <option key={p.id} value={p.id}>{t(p.label)}</option>)}
            </select>
            <span>{t(PRESETS.find(p => p.id === preset)?.hint ?? 'permissionWorkspaceWriteHint')}</span>
          </label>
        )}
        {type === 'dsh' && <label className={css.field}>
          <span>{t('memberModel')}</span>
          <select className={css.fieldInput} value={modelKey} disabled={routes === undefined} onChange={(event) => { setModelKey(event.target.value) }}>
            <option value="">{routes === undefined ? t('memberModelLoading') : t('memberModelDefault')}</option>
            {current !== undefined && !listed && nativeModel && (
              <option value={current}>{`${nativeModel.provider}/${nativeModel.model}`}</option>
            )}
            {routes?.map(route => (
              <optgroup key={route.provider} label={route.error === undefined ? route.name : t('memberModelRouteError', { route: route.name, error: route.error })}>
                {route.models.map(m => (
                  <option key={m.id} value={route.provider + SEP + m.id}>{m.name === m.id ? m.id : `${m.name} (${m.id})`}</option>
                ))}
              </optgroup>
            ))}
          </select>
        </label>}
        </>}
        {member !== undefined && memberQuota !== undefined && <MemberQuota member={member} memberQuota={memberQuota} t={t} />}
        {error !== undefined && <div className={css.sendError} role="alert">{error}</div>}
        <div className={css.dialogActions}>
          <button type="button" className={css.secondaryButton} onClick={onClose}>{t('cancel')}</button>
          <button type="submit" className={css.primaryButton} disabled={busy || name.trim() === '' || (type === 'cli' && cli === '')}>{adding ? t('memberAddConfirm') : t('save')}</button>
        </div>
      </form>
      {cropImage && <AvatarCropDialog image={cropImage} t={t} onCancel={() => setCropImage(undefined)} onConfirm={png => {
        setCropImage(undefined)
        void changeAvatar(png)
      }} />}
    </div>
  )
}
