/**
 * React-free client of the CoNest collab channel service (`/collab/api/*`):
 * one observable snapshot of rooms, members, working state, and the selected
 * room's messages. The event stream opens on the first subscriber and closes
 * with the last, so an unopened panel holds no connection.
 */
import type { ObservableSnapshot } from '@deepseek-ai/dsh-client-store'
import type { TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { NS } from './locales.ts'
import { randomUUID } from './uuid.ts'
import { createCliGuide, NO_GUIDE, type GuideActions, type GuideData } from './guide/cli-source.ts'

/** One stored channel message, as the collab service serializes it. */
export interface ChannelMessage {
  readonly id: number
  readonly room_id: number
  readonly author_kind: 'user' | 'role' | 'system'
  readonly author: string
  readonly name: string
  readonly text: string
  /** Unix seconds. */
  readonly created_at: number
  /** Progress-card JSON (`title`, `state`), or null for an ordinary message. */
  readonly card: string | null
  readonly from_turn: number | null
  /** What this message replies to; absent for a plain message. */
  readonly reply_to?: ChannelQuote
  /** Uploaded images and files (#144); absent when there are none. */
  readonly attachments?: readonly ChannelAttachment[]
  /** Unix seconds of the author's last edit (#148); absent if never edited. */
  readonly edited_at?: number
  /** #1020: memory entries this reply used (cited by its author); absent when none. */
  readonly memories?: readonly ChannelMemory[]
}

/** #1020: one memory entry a reply used: `ref` is the 编号 in the push, `title` its wiki line ('' if the page moved). */
export interface ChannelMemory {
  readonly id: string
  readonly ref: string
  readonly page: string
  readonly title: string
}

/** One stored attachment; its bytes are at `attachmentUrl(id)`. */
export interface ChannelAttachment {
  readonly id: string
  readonly name: string
  readonly mime: string
  readonly size: number
}

/** A file already streamed to the service, named on the message by id (#197). */
export interface OutgoingAttachment {
  readonly id: string
  readonly name: string
  readonly mime: string
  readonly size: number
}

/** Relative URL of a stored attachment (same base as the other collab requests). */
export const attachmentUrl = (id: string): string => `collab/api/attachments/${encodeURIComponent(id)}`

// Same cap as collab's MAX_MESSAGE_BODY (dsh/collab/plugin.mjs): the message POST carries
// only text and attachment metadata now, the bytes go up the stream route (#197).
export const MAX_MESSAGE_BODY = 8 * 1024 * 1024

/** #197: fallback when the service does not report its cap (`max_upload_bytes`); matches collab's DEFAULT_MAX_UPLOAD_BYTES. */
export const DEFAULT_MAX_UPLOAD_BYTES = 1024 * 1024 * 1024

/**
 * #1445: fallback text cap when the service does not report `max_text_chars`.
 * 来源：dsh/collab/store.mjs:8 `MAX_TEXT = 128 * 1024`，同一数值也由 `/collab/api/state` 的
 * `max_text_chars` 回传；这份抄写只覆盖还没有该字段的旧宿主。
 */
export const DEFAULT_MAX_TEXT_CHARS = 128 * 1024

/**
 * #1445: whether the typed text alone exceeds the service's character cap. The service compares
 * `text.length` against MAX_TEXT (collab/store.mjs), so this must count characters too — a byte
 * count would let 131072 Chinese characters (about 400 KB) through to a `too-long` refusal.
 */
export const textTooLarge = (text: string, maxChars: number): boolean => text.length > maxChars

/** Whether a message with these attachments would exceed the server's body cap (checked before sending). */
export const messageTooLarge = (text: string, attachments: readonly OutgoingAttachment[]): boolean =>
  new TextEncoder().encode(JSON.stringify({ text, client_key: randomUUID(), reply_to: Number.MAX_SAFE_INTEGER, attachments })).length > MAX_MESSAGE_BODY

/** Bytes as a limit reads in the UI: 1 GB, 500 MB, 12.5 MB. */
export const formatBytes = (bytes: number): string => {
  if (bytes >= 1024 ** 3) return `${Number((bytes / 1024 ** 3).toFixed(2))} GB`
  if (bytes >= 1024 ** 2) return `${Number((bytes / 1024 ** 2).toFixed(1))} MB`
  return `${Math.max(1, Math.round(bytes / 1024))} KB`
}

/** The upload route's path for one file: a header cannot carry 中文, so name and type ride the query. */
export const uploadUrl = (file: File): string =>
  `collab/api/attachments?name=${encodeURIComponent(file.name || 'pasted')}&mime=${encodeURIComponent(file.type || 'application/octet-stream')}`

/** The quoted original of a reply: an excerpt, or only its id once it was deleted. */
export type ChannelQuote =
  | { readonly id: number; readonly deleted: true }
  | { readonly id: number; readonly deleted?: undefined; readonly author_kind: ChannelMessage['author_kind']; readonly author: string; readonly name: string; readonly text: string }

/** A provider route and model a DSH member runs on. */
export interface MemberModel {
  readonly provider: string
  readonly model: string
}

export interface MemberPersona { readonly slug: string; readonly name: string; readonly text: string; readonly avatar?: string }

/** One channel member: the human owner, a DSH-native member, or a bothouse bot. */
export interface ChannelMember {
  readonly rooms?: readonly number[]
  readonly id: string
  readonly name: string
  readonly kind: 'human' | 'dsh' | 'bot'
  readonly online: boolean
  readonly error?: string
  /** #1798: the member's CLI is not logged in (then online is false): how to log it in. */
  readonly login?: string
  /** DSH provider route, Claude CLI model ID, or null for the backend default. */
  readonly model?: MemberModel | string | null
  /** Local CLI members only: which CLI the member runs as. */
  readonly cli?: string
  /** #321: a stored third-party chat bot; it never leads. */
  readonly external?: boolean
  /** Local CLI members only: DSH permission preset for its tool calls; absent means DSH's default (workspace-write). */
  readonly permissionPreset?: PermissionPreset
  /** DSH members only. */
  readonly nameCustomized?: boolean
  readonly persona?: string
  /** DSH members only: created in the UI (editable) rather than the config file. */
  readonly editable?: boolean
  /** Built-in avatar slug or a bot's http(s) image URL; absent means the initial badge. */
  readonly avatarVersion?: string
  readonly avatar?: string
}

/** Fields the UI can set on a DSH member. */
export interface DshMemberInput {
  readonly avatarPng?: string
  readonly rooms?: readonly number[]
  readonly name: string
  readonly model: MemberModel | null
  readonly nameCustomized?: boolean
  readonly persona: string
  /** Built-in avatar slug, or '' for the initial badge. */
  readonly avatar?: string
}

/** A member backed by a CLI agent installed on this machine (Claude Code, Codex, Gemini). */
export interface CliMemberInput {
  readonly avatarPng?: string
  readonly rooms?: readonly number[]
  readonly name: string
  readonly nameCustomized?: boolean
  readonly persona: string
  /** CLI id as listed by `GET /collab/api/clis`. */
  readonly cli: string
  /** Claude CLI model ID; null follows the CLI default, omitted keeps the saved choice. */
  readonly model?: string | null
  /** DSH permission preset for the CLI's tool calls; omitted on edit keeps the stored one. */
  readonly permissionPreset?: PermissionPreset
  /** Built-in avatar slug, or '' for the initial badge. */
  readonly avatar?: string
}

/** DSH's built-in permission presets (same ids as DSH's `/permission`; see collab/cli-member.mjs PERMISSION_PRESETS). */
export type PermissionPreset = 'read-only' | 'workspace-write' | 'danger-full-access'

/** Body of `POST /collab/api/members` / `PATCH /collab/api/members/:id`. */
export type MemberInput = (DshMemberInput | CliMemberInput) & MemberHeartbeatInput

/** #2800: asked for while adding a member: wake by itself every so many minutes; absent = off. */
export interface MemberHeartbeatInput { readonly heartbeat?: { readonly interval_mins: number } }

/** A partial edit from the member panel (12-11): the host keeps every field left out (collab/roster.mjs update). */
export interface MemberPatch {
  readonly persona?: string
  /** Built-in avatar slug, an earlier `upload:<file>`, or '' for the initial badge. */
  readonly avatar?: string
  /** A rename from the member card; `nameCustomized` keeps a CLI's detected name from replacing it. */
  readonly name?: string
  readonly nameCustomized?: boolean
  /** A DSH member's model route or a Claude CLI model ID; null follows the default. */
  readonly model?: MemberModel | string | null
  readonly permissionPreset?: PermissionPreset
}

/** One CLI agent found on this machine, from `GET /collab/api/clis`. */
export interface LocalCli {
  readonly cli: string
  readonly path: string
}

/** One provider route and the models it lists, for the member picker. */
export interface ModelRoute {
  readonly provider: string
  readonly name: string
  readonly models: readonly { readonly id: string; readonly name: string }[]
  /** Set when the route could not list its models. */
  readonly error?: string
}

/** One room: a chat channel, or a workspace under one chat channel (#139). */
export type DispatchMode = 'solo' | 'team' | 'mixed'

export interface ChannelRoom {
  /** #2841: counts room-settings events that carried the access view, so a page reads the channel's folders again. */
  readonly access_rev?: number
  readonly lead_id?: string | null
  readonly effective_lead_id?: string | null
  readonly workspace_path?: string
  /** #2751: extra folders beside the main one; a workspace shows its channel's. */
  readonly extra_paths?: readonly string[]
  /** #2751: false while the owner chose no folder (workspace_path is then the instance default). */
  readonly folder_set?: boolean
  readonly dispatch_mode?: DispatchMode
  readonly dispatch_explicit?: boolean
  /** Relay cap for this channel (#445); workspaces show their chat channel's value. */
  readonly max_relay?: number
  readonly id: number
  readonly name: string
  /** Absent from older services: treated as a chat channel. */
  readonly kind?: 'chat' | 'workspace'
  /** The chat channel a workspace belongs to; null for chat channels. */
  readonly parent_id?: number | null
  /** Tasks in progress in this room. */
  readonly active?: number
  /** #1023: set on a private chat — the one agent member it is with. */
  readonly dm_member?: string | null
  /** #1904: on a workspace — no chat channel owns it now, so it may be deleted. Absent from older services. */
  readonly free?: boolean
}

/** #2751: how freely a channel's members change files — the freest member decides. */
export type AccessLevel = 'full' | 'edit' | 'ask' | 'readonly' | 'unknown'
/** #2841: the four levels a channel or member can be switched to. */
export type AccessChoice = 'readonly' | 'ask' | 'edit' | 'full'
/** #2841: how firmly a bound folder holds a member back from writing outside it, weakest first. */
export type AccessFence = 'off' | 'remind' | 'half' | 'full'

/** #2841: one member's level in the channel: `source` says where it comes from; `switchable` is false for members the bridge cannot switch per channel. */
export interface MemberAccess {
  readonly id: string
  readonly name: string
  readonly mode: string
  readonly level: AccessLevel
  readonly source: 'member' | 'channel' | 'config' | 'default'
  readonly fence?: AccessFence
  readonly switchable?: boolean
}

/** #2751: a channel's folders as the settings endpoint answers them. */
export interface RoomFolders {
  readonly workspace_path: string
  readonly extra_paths: readonly string[]
  readonly folder_set: boolean
  /** Other channels that use the main folder too. */
  readonly shared_with: readonly string[]
  /** Absent from services that cannot read the bridge config. */
  readonly access?: {
    readonly level: AccessLevel
    /** The channel-wide level; null when none was set or a member was set apart from it. Absent from older services. */
    readonly choice?: AccessChoice | null
    /** The weakest fence among members below full access; absent when none is known. */
    readonly fence?: AccessFence
    readonly members: readonly MemberAccess[]
  }
}

/** #2751: an older service answers no folder fields; read those as "no folder chosen". */
function foldersOf(raw: Partial<RoomFolders>): RoomFolders {
  return {
    workspace_path: raw.workspace_path ?? '',
    extra_paths: Array.isArray(raw.extra_paths) ? raw.extra_paths : [],
    folder_set: raw.folder_set === true,
    shared_with: Array.isArray(raw.shared_with) ? raw.shared_with : [],
    ...(raw.access !== undefined ? { access: raw.access } : {}),
  }
}

/** #2751: one level of folders on the computer, for picking a folder from a phone. */
export interface FolderListing {
  readonly path: string
  readonly parent: string | null
  readonly home: string
  readonly dirs: readonly { readonly name: string; readonly path: string }[]
  readonly roots?: readonly { readonly name: string; readonly path: string }[]
}

/** #2751: a folder some channel already uses. */
export interface RecentFolder { readonly path: string; readonly name: string; readonly rooms: readonly string[] }

/** One row of the channel list: a chat channel at depth 0, its workspaces at depth 1. */
export interface RoomRow {
  readonly room: ChannelRoom
  readonly depth: 0 | 1
}

/** #1023: the private chats, one per agent member, in id order. */
export const dmRooms = (rooms: readonly ChannelRoom[]): ChannelRoom[] => rooms.filter(r => r.dm_member != null)

/** One task workspace together with the chat channel it belongs to (if still present). */
export interface WorkspaceEntry {
  readonly room: ChannelRoom
  readonly parent: ChannelRoom | undefined
}

/**
 * Split non-DM rooms into top-level chat channels and an independent list of task
 * workspaces (each carrying its owning chat channel for display), in id order.
 */
export function splitRooms(allRooms: readonly ChannelRoom[]): {
  readonly chats: readonly ChannelRoom[]
  readonly workspaces: readonly WorkspaceEntry[]
} {
  const rooms = allRooms.filter(r => r.dm_member == null)
  const chats = rooms.filter(r => r.kind !== 'workspace')
  const byId = new Map(chats.map(r => [r.id, r]))
  const workspaces = rooms
    .filter(r => r.kind === 'workspace')
    .map(room => ({ room, parent: room.parent_id != null ? byId.get(room.parent_id) : undefined }))
  return { chats, workspaces }
}

/**
 * Order rooms as chat channel, then its workspaces, in id order. A workspace whose
 * chat channel is missing is shown at the top level so it stays reachable.
 */
export function groupRooms(allRooms: readonly ChannelRoom[]): RoomRow[] {
  // #1023: private chats have their own 私聊 group (dmRooms), not a row among the channels.
  const rooms = allRooms.filter(r => r.dm_member == null)
  const chats = new Set(rooms.filter(r => r.kind !== 'workspace').map(r => r.id))
  const under = new Map<number, ChannelRoom[]>()
  for (const r of rooms) {
    if (r.kind === 'workspace' && r.parent_id != null && chats.has(r.parent_id)) {
      under.set(r.parent_id, [...(under.get(r.parent_id) ?? []), r])
    }
  }
  const rows: RoomRow[] = []
  for (const r of rooms) {
    if (r.kind !== 'workspace') {
      rows.push({ room: r, depth: 0 })
      for (const w of under.get(r.id) ?? []) rows.push({ room: w, depth: 1 })
    } else if (r.parent_id == null || !chats.has(r.parent_id)) {
      rows.push({ room: r, depth: 0 })
    }
  }
  return rows
}

/** Task statuses (dsh/collab/tasks.mjs STATUS). */
export type TaskStatus = 'assigned' | 'accepted' | 'asked' | 'declined' | 'escalated' | 'returned' | 'done' | 'rework' | 'cancelled' | 'superseded' | 'failed'

/** One dispatched task (#139 team mode B), as `GET /collab/api/rooms/:id/tasks` serializes it. */
export interface ChannelTask {
  readonly termination_reason?: string | null
  readonly superseded_by?: number | null
  readonly id: number
  /** Room the task was dispatched in (the chat channel or one of its workspaces). */
  readonly room_id: number
  readonly parent_task: number | null
  readonly title: string
  readonly owner: string
  readonly owner_name: string
  readonly created_by: string
  readonly created_by_name: string
  readonly status: TaskStatus
  /** Unix seconds of the pending reminder, or null when none is pending. */
  readonly next_check_at: number | null
  /** Dispatch message (or its task record) to jump to. */
  readonly assign_msg_id: number | null
  /** Delivery message bound at hand-back. */
  readonly result_msg_id: number | null
  readonly note: string | null
  /** The last step a person or the lead reported (the board's 进度 column); null when there is none. */
  readonly progress?: string | null
  readonly created_at: number
  readonly updated_at: number
  readonly returned_at: number | null
  /** Unix seconds the hourly wrap-up parked the task (dsh/collab/tasks.mjs pause); null or absent when live. */
  readonly paused_at?: number | null
}

/** One message the human sent that the service has not confirmed yet. */
export interface OutboxMessage {
  /** Idempotency key sent as `client_key`; a retry reuses it so the service dedupes. */
  readonly clientKey: string
  /** Room the message belongs to; it is shown and retried only in this room. */
  readonly roomId: number
  readonly text: string
  /** Message this one replies to, resent unchanged on retry. */
  readonly replyTo?: number
  /** Attachments, resent unchanged on retry. */
  readonly attachments?: readonly OutgoingAttachment[]
  readonly state: 'sending' | 'failed'
  /** Why the last attempt failed; set only when `state` is `failed`. */
  readonly error?: string
}

/**
 * #216: the DSH process holding this machine's channel data, published by the refused
 * instance so its page can name the holder instead of blaming the configuration.
 */
export interface LockHolder {
  /** Process id of the DSH that holds the data. */
  readonly pid?: number
  /** When that process took the lock, in Unix milliseconds. */
  readonly startedAt?: number
  /** The shared data directory both instances point at. */
  readonly dataDir?: string
  /** Machine name the holder runs on. */
  readonly host?: string
}

/** Whole panel state; `phase` says whether the service answered. */
export interface ChannelSnapshot {
  readonly phase: 'idle' | 'loading' | 'ready' | 'reconnecting' | 'unavailable' | 'locked' | 'unauthorized' | 'error'
  readonly error: string | undefined
  /**
   * #216: set with `phase: 'locked'` — the DSH that holds this machine's channel data, as the
   * refused instance published it. Absent when the service is simply not configured, and also
   * when nobody holds the lock any more (see `lockFree`).
   */
  readonly lockHolder?: LockHolder
  /**
   * #216: with `phase: 'locked'` — the data directory the two DSHs share, as published by the
   * refused instance. Set even when the holder wrote no record, so the page can still say
   * where to look instead of guessing.
   */
  readonly lockDataDir?: string
  /**
   * #216: with `phase: 'locked'` — the lock file the contender could not take, as published by
   * the refused instance. The page quotes it so the unknown-holder case can say exactly which
   * file to look at (`lsof <lock>`) without rebuilding a path itself.
   */
  readonly lockPath?: string
  /**
   * #216: with `phase: 'locked'` — the holder has quit, so the lock is free, but this page's
   * plugin already refused to start and does not come back on a reload. Asking the user to
   * restart DSH is the honest step; naming the dead holder is not.
   */
  readonly lockFree?: boolean
  readonly rooms: readonly ChannelRoom[]
  readonly roomId: number | undefined
  readonly members: readonly ChannelMember[]
  /** Room id → ids of members currently working there. */
  readonly thinking: Readonly<Record<string, readonly string[]>>
  /** #1020: room id → member id → ids of the owner's messages waiting behind that member's running turn. */
  readonly queued?: Readonly<Record<string, Readonly<Record<string, readonly number[]>>>>
  /** Selected room's messages, ascending by id. */
  readonly messages: readonly ChannelMessage[]
  /** The selected primary role for the collab service, or null when no role is connected. */
  readonly leadId: string | null
  /** Effective fallback role shown in the selector before an explicit choice. */
  readonly effectiveLeadId?: string | null
  /** #2731: the user picked the primary role (an install's auto pick is not a pick): the guide's 选主 bot is done. */
  readonly leadPicked?: boolean
  /** Task board of the selected room's chat channel (itself and its workspaces), newest first. */
  readonly tasks?: readonly ChannelTask[]
  /** Chat channel the board belongs to. */
  readonly taskChat?: number
  /** True while `loadOlder` can still page further back in the selected room. */
  readonly hasMoreOlder: boolean
  /** #1030: true when newer rows than the last one held were dropped from the window; `loadNewer` pages them back in. */
  readonly hasMoreNewer?: boolean
  /** The selected room's messages shown before the service confirmed them, newest last. */
  readonly outbox: readonly OutboxMessage[]
  /** 11-05 体检 #2: room id → members' new messages that arrived while another room was shown. */
  readonly unread?: Readonly<Record<string, number>>
  /** #197: one attachment's cap in bytes, as the service reports it (composer checks before sending). */
  readonly maxUploadBytes?: number
  /** #1445: the service's message-text cap in characters (`max_text_chars`), read back from `/collab/api/state`. */
  readonly maxTextChars?: number
  /** #2404: the 新手引导 / 安装 slice (guide/cli-source.ts); absent until the first check. */
  readonly guide?: GuideData
  /** #2404 (#2186): this page is a friend's (state `guest: true`): no settings, quota, devices or joins. */
  readonly guest?: boolean
  /** #2404 (#2186 审稿 10): friends the owner invited; they show among the people. */
  readonly guests?: readonly ChannelMember[]
  /** #2404 (#2186 审稿 7): friends waiting for the owner's yes; only this machine's own page gets any. */
  readonly joins?: readonly JoinRequest[]
  /** #2404 (#2186 审稿 11): the page runs on this machine (not a remote owner's phone). */
  readonly local?: boolean
  /** #2404 (#2185): run without DSH (standalone.mjs). */
  readonly standalone?: boolean
  /** #2404 (#2186): who this page is (state `me`): `owner` on the owner's page, the friend's id on a friend's. */
  readonly me?: string
  /** #2404: bumped on each state read (stream open) and each `accounts` event: the accounts card reads its list again. */
  readonly accountsTick?: number
}

/** #2404: a friend asking to join through an invite link (dsh/collab/pairing.mjs joinList). */
export interface JoinRequest {
  readonly id: string
  readonly name: string
}

/** #2404 (#2230): one CLI's accounts, as GET collab/api/accounts lists them. */
export interface CliAccounts {
  readonly cli: string
  readonly label: string
  readonly accounts: readonly { readonly id: string; readonly email?: string }[]
  /** Account id in use; null = this machine's default login. */
  readonly active: string | null
  /** A login for a new account is open in the browser. */
  readonly adding?: boolean
}

/** #2404 (#2279): one quota window of a member (bridge GET /api/v1/roles quota). */
export interface QuotaWindow {
  readonly name?: string
  readonly label?: string
  readonly remaining_percent?: number
  readonly used_percent?: number
  readonly reset_after_seconds?: number
}

/** Actions the panel can take; each returns once the service answered. */
export interface ChannelActions {
  /** #2404: 新手引导 / 安装 (check, install, log in, connect, 接 API). */
  readonly guide: GuideActions
  /** Optional task actions supplied by the host. The bridge-backed channel board reads task state. */
  reviewTask?(id: number, verdict: 'done' | 'rework', note?: string): Promise<void>
  /** #1016 转任务: put a message on the task board for `owner`. The DSH channel host has none since #1662 (the board is the bridge's). */
  dispatchTask?(roomId: number, task: { readonly title: string; readonly owner: string; readonly messageId: number }): Promise<void>
  /** Show another room and load its recent messages. */
  selectRoom(roomId: number): Promise<void>
  /** Post a human message, or retry the room's latest failed submission when its contents match. */
  send(text: string, replyTo?: number, attachments?: readonly OutgoingAttachment[], roomId?: number): Promise<void>
  /**
   * #197: stream one file up before the message is posted; `onProgress` gets bytes sent and
   * total so the composer can draw a bar. Resolves with the metadata the message names.
   */
  uploadAttachment?(file: File, onProgress?: (sent: number, total: number) => void, signal?: AbortSignal): Promise<OutgoingAttachment>
  /** Re-post a failed message, reusing its `client_key` so the service dedupes. */
  retrySend(clientKey: string): Promise<void>
  /** Drop a failed message from the outbox without sending it. */
  dismissSend(clientKey: string): void
  /** Create a room and switch to it. */
  createRoom(name: string): Promise<void>
  /** #1023: open the private chat with one agent member (created on first use) and switch to it. */
  openDm?(memberId: string): Promise<void>
  /** #155: close one private chat: it leaves the list (history kept); openDm brings it back. */
  closeDm?(roomId: number): Promise<void>
  /** #1904: delete an idle workspace for good; refused with a reason while it has work or a paused task. */
  deleteWorkspace?(roomId: number): Promise<void>
  /** Rename a chat channel while preserving its identity and history. */
  renameRoom(roomId: number, name: string): Promise<void>
  /** Provider routes and their models for the member picker. */
  listModels(): Promise<readonly ModelRoute[]>
  /** CLI agents installed on this machine, for the "local CLI" member type. */
  listClis(): Promise<readonly LocalCli[]>
  listPersonas?(): Promise<readonly MemberPersona[]>
  /** Add a DSH member; rejects with the service's reason (name taken, model unavailable…). */
  addMember(input: MemberInput): Promise<void>
  /** Edit a UI-created DSH member. */
  updateMember(id: string, input: MemberInput | MemberPatch): Promise<void>
  /** Remove a UI-created DSH member. */
  removeMember(id: string): Promise<void>
  /** Select the member that owns the primary-role slot for this collab service. */
  setDispatchMode(roomId: number, mode: DispatchMode): Promise<void>
  /** Set the channel's relay cap (6–20, #445); workspaces write through to their chat channel. */
  setMaxRelay(roomId: number, maxRelay: number): Promise<void>
  setLead(id: string, roomId?: number): Promise<void>
  setWorkspacePath(roomId: number, path: string): Promise<void>
  /** #2751: the channel's folders, shared users and permission level. */
  roomFolders?(roomId: number): Promise<RoomFolders>
  /** #2751: change the main folder (null = none, which drops the extras too) and/or the extra folders. */
  setRoomFolders?(roomId: number, change: { readonly workspace_path?: string | null; readonly extra_paths?: readonly string[] }): Promise<RoomFolders>
  /** #2841: switch the whole channel to a level, or one member (`level: null` = follow the channel again). */
  setRoomAccess?(roomId: number, change: { readonly level: AccessChoice | null; readonly member?: string }): Promise<RoomFolders>
  /** #2751: this computer's own folder dialog; rejects with code `not-local` from a phone. */
  pickFolder?(): Promise<{ readonly path?: string; readonly cancelled?: boolean }>
  /** #2751: folders inside `path` (default: the home folder). */
  listFolders?(path?: string): Promise<FolderListing>
  /** #2751: folders channels already use. */
  recentFolders?(): Promise<readonly RecentFolder[]>
  renewRoom(roomId: number): Promise<void>
  /** Answer a bot's permission prompt (#120); rejects with the service's reason (already decided, expired, offline). */
  decidePermission(messageId: number, decision: PermissionDecision): Promise<void>
  /** Page further back in the selected room; resolves with how many rows arrived. */
  loadOlder(): Promise<number>
  /** #1030: page forward after a window that dropped its newest rows; resolves with how many rows arrived. */
  loadNewer?(): Promise<number>
  /** #1030: back at the newest message, drop the oldest rows beyond the window size. */
  keepLatest?(): void
  /** #1030: replace a window that dropped its newest rows with the newest page. */
  showLatest?(): Promise<void>
  /** Retry a failed message or system error card (#146). */
  retryMessage(messageId: number): Promise<void>
  /** Change the text of a message you wrote (#148); members that already read it are not asked again. */
  editMessage(messageId: number, text: string): Promise<void>
  /** Withdraw a message you wrote (#148); stopped names members whose running turn on it was cancelled, stillRunning those it could not reach. */
  withdrawMessage(messageId: number): Promise<{ readonly stopped: readonly string[]; readonly stillRunning: readonly string[] }>
  /** #2404 (#2230): the accounts of each CLI the members run on. */
  listAccounts?(): Promise<readonly CliAccounts[]>
  /** #2404: use account `id` (null = this machine's default login) from the next message on. */
  selectAccount?(cli: string, id: string | null): Promise<void>
  /** #2404: open the CLI's login in the browser to add another account. */
  addAccount?(cli: string, roomId: number | undefined): Promise<void>
  /** #2404 (#2279): a member's quota windows; null when the bridge has none yet. */
  memberQuota?(id: string): Promise<import('../shared/quota.ts').Quota | null>
  /** #2800: a member's heartbeat; null when it cannot have one. */
  memberHeartbeat?(id: string): Promise<import('../shared/HeartbeatControl.tsx').Heartbeat | null>
  /** #2800: wake every mins minutes in the open channel; 0 = off. */
  setMemberHeartbeat?(id: string, mins: number): Promise<import('../shared/HeartbeatControl.tsx').Heartbeat | null>
  /** #2404 (#2186 审稿 7): let a friend in, or not. */
  decideJoin?(id: string, approve: boolean): Promise<void>
  /** #2404: how many items wait for the owner in the management page's inbox; 0 when it does not answer. */
  inboxCount?(): Promise<number>
}

/** Decisions sent to the shared permission and question endpoint. */
export type PermissionDecision = 'allow' | 'deny' | 'allow_all' | 'allow_channel' | `askq:${number}:${number}`

/** Narrow EventSource surface used here, so tests can pass a fake. */
export type EventStreamLike = Pick<EventSource, 'close'> & {
  [K in 'onopen' | 'onmessage' | 'onerror']: OmitThisParameter<NonNullable<EventSource[K]>> | null
}

/** Injectable transport for tests; browsers use `fetch` and `EventSource`. */
export interface ChannelTransport {
  fetch(input: string, init?: RequestInit): Promise<Response>
  openEvents(url: string): EventStreamLike
  /** Resolve a service path against the document base. */
  url(path: string): string
  /** #197: one attachment streamed up, reporting bytes so the composer can draw progress. */
  upload?(url: string, body: Blob, onProgress: (sent: number, total: number) => void, signal?: AbortSignal): Promise<{ status: number; body: unknown }>
  /** Wait before a reconnect attempt; injectable so tests need no real clocks. */
  delay?(ms: number): Promise<void>
  /** Jitter source in `[0, 1)`; injectable so backoff is deterministic in tests. */
  random?(): number
}

type ServiceEvent =
  | { readonly type: 'message'; readonly message: ChannelMessage }
  | { readonly type: 'deleted'; readonly id: number; readonly room_id: number }
  | { readonly type: 'members'; readonly members: readonly ChannelMember[] }
  | { readonly type: 'thinking'; readonly room_id: number; readonly members: readonly string[] }
  | { readonly type: 'queue'; readonly room_id: number; readonly queued: Readonly<Record<string, readonly number[]>> }
  | { readonly type: 'rooms'; readonly rooms: readonly ChannelRoom[] }
  | { readonly type: 'room-settings'; readonly room_id: number; readonly lead_id: string | null; readonly effective_lead_id: string | null; readonly workspace_path: string; readonly max_relay?: number; readonly extra_paths?: readonly string[]; readonly folder_set?: boolean; readonly access?: unknown }
  | { readonly type: 'task'; readonly task: ChannelTask; readonly chat_id: number }
  /** #2404: the bridge's task board changed in chat channel room_id (dsh/collab/cloudweb.mjs boardChanged). */
  | { readonly type: 'board'; readonly room_id: number }
  | { readonly type: 'lead'; readonly lead_id: string | null; readonly effective_lead_id?: string | null; readonly lead_picked?: boolean }
  | { readonly type: 'clis'; readonly cli: string; readonly login?: string }
  /** #2404: dsh/collab/plugin.mjs emits these three: accounts changed, join requests, friends. */
  | { readonly type: 'accounts' }
  | { readonly type: 'joins'; readonly joins: readonly JoinRequest[] }
  | { readonly type: 'guests'; readonly guests: readonly ChannelMember[] }

const INITIAL: ChannelSnapshot = {
  phase: 'idle', error: undefined, rooms: [], roomId: undefined, members: [], thinking: {}, messages: [], leadId: null, tasks: [], taskChat: undefined,
  hasMoreOlder: false, outbox: [], maxUploadBytes: DEFAULT_MAX_UPLOAD_BYTES, maxTextChars: DEFAULT_MAX_TEXT_CHARS,
}

/** Position of message `id` in rows ascending by id, or -1. */
function indexOfId(rows: readonly ChannelMessage[], id: number): number {
  let lo = 0
  let hi = rows.length - 1
  while (lo <= hi) {
    const mid = (lo + hi) >> 1
    const at = (rows[mid] as ChannelMessage).id
    if (at === id) return mid
    if (at < id) lo = mid + 1
    else hi = mid - 1
  }
  return -1
}

/** Reconnect backoff: 1, 2, 4, 8… seconds, never beyond this cap. */
const MAX_BACKOFF_MS = 30_000

/** Messages requested per page, both for the first read and for `loadOlder`. */
const PAGE_SIZE = 100

/**
 * #3253: how often an open task board re-reads itself as a fallback. Board events still refresh it at once;
 * this only covers an event the page missed (a sleeping tab, a reconnected stream), so a finished or paused
 * task cannot stay on the board until the page is reloaded. 5 s = "几秒内" in the issue.
 */
const BOARD_POLL_MS = 5_000
/** Reads start() retries when the host is restarting the channel page (backoff 1, 2, 4… s, about a minute in all). */
const START_RETRIES = 6

/** A failure that a restarting host gives: a gateway status, or no answer at all (fetch rejects with TypeError). */
function transientFailure(error: unknown): boolean {
  if (error instanceof ServiceError) return error.status === 502 || error.status === 503 || error.status === 504
  return error instanceof TypeError
}

/**
 * #1030: rows the page holds at most. Paging back past it drops the newest rows
 * (`loadNewer` brings them back), and back at the newest message the oldest go
 * (`loadOlder` brings them back), so a channel with thousands of messages costs
 * the same to render, scroll and stream into as one with a few hundred.
 */
export const MAX_ROWS = 300

/** Browser storage key holding the channel the owner had open before a reload. */
const ROOM_KEY = 'dsh-collab.room'

/** Remember the open channel so reopening the panel returns to it instead of the first one. */
const rememberRoom = (roomId: number): void => {
  try {
    globalThis.localStorage?.setItem(ROOM_KEY, String(roomId))
  } catch (error) {
    void error // storage unavailable (private mode, disabled): the panel just opens the first channel
  }
}

/** Channel id remembered by an earlier visit, or undefined when absent or unreadable. */
const rememberedRoom = (): number | undefined => {
  try {
    const raw = globalThis.localStorage?.getItem(ROOM_KEY)
    const id = raw === null || raw === undefined || raw === '' ? Number.NaN : Number(raw)
    return Number.isInteger(id) ? id : undefined
  } catch (error) {
    void error // storage unavailable: fall back to the service's first channel
    return undefined
  }
}

/** Messages requested per catch-up read after a reconnect. */
const CATCH_UP_LIMIT = 200

/** #197: one file the composer holds beyond the service's cap, named so the message can say which. */
export class UploadTooLarge extends Error {
  constructor(readonly fileName: string, readonly size: number, readonly limit: number) {
    super(`${fileName}：${formatBytes(size)} > ${formatBytes(limit)}`)
    this.name = 'UploadTooLarge'
  }
}

/**
 * #216: where the instance that lost the lock publishes its holder. It is an exact route the
 * refused plugin registers before throwing, so it answers while every other `/collab/api/*`
 * path is a bare 404.
 */
const LOCK_HOLDER_PATH = 'collab/api/lock'

/** Status-coded service failure so the panel can tell "not enabled" from "not signed in". */
export class ServiceError extends Error {
  /**
   * @param status - HTTP status the service answered with.
   * @param message - the service's own sentence, kept for logs and the fallback line.
   * @param code - the machine code the service sends beside it (`conflict`, `invalid`, …), if any.
   */
  constructor(readonly status: number, message: string, readonly code?: string) {
    super(message)
    this.name = 'ServiceError'
  }
}

/**
 * Which field a failure came from, so one service code can be worded for it (#268).
 * `send` is the composer's own send failure: its fallback keeps the `发送失败` line, while the
 * codes it can word itself (a `too-long` text, #1445) replace that line instead.
 */
export type ErrorPlace = 'room' | 'member' | 'send' | 'other'

/** 工作区<n> is how a workspace is addressed, so the store refuses that shape for a chat channel (collab/store.mjs WORKSPACE_PREFIX). */
const WORKSPACE_NAME = /^工作区\d+$/

/** The cap the service puts on a member name; source: collab/roster.mjs `MAX_NAME = 32`. */
const MEMBER_NAME_MAX = 32

/** The one member name the service accepts with a space; source: collab/roster.mjs `validate` (`/^Claude Code(?:-\d+)?$/`). */
const MEMBER_NAME_SPACED = /^Claude Code(?:-\d+)?$/

/**
 * The member-name shape the service refuses, copied from collab/roster.mjs `validate` so a name it
 * accepted (say `Claude Code`) is never blamed for an unrelated `invalid` such as a missing model.
 * @param name - the name after the service's own trim.
 * @returns whether the service would word this as a bad name.
 */
function memberNameRefused(name: string): boolean {
  return name.length > MEMBER_NAME_MAX || /[@<>\r\n\t]/.test(name) || (/\s/.test(name) && !MEMBER_NAME_SPACED.test(name))
}

/** #1445: the caps a failed action can quote back, so the panel names the limit the service enforces. */
export interface ErrorLimits {
  /** Characters one message may hold; `/collab/api/state` publishes it as `max_text_chars`. */
  readonly textChars?: number
}

/**
 * #268: the collab service answers a refusal with `code` plus an English sentence, and the panel
 * used to show that sentence as-is. Word the failures a person can act on from the `code` alone —
 * never by matching the English text — and keep the service sentence only inside the last resort.
 * @param error - whatever the action rejected with.
 * @param t - the panel's dictionary, so an English UI stays English.
 * @param place - the field being edited when the action failed.
 * @param typed - the name the person typed, for the copy that names it.
 * @param limits - the caps the panel knows about, for the copy that quotes one back (#1445).
 * @returns one line to show under the form.
 */
export function errorText(error: unknown, t: TranslateNS<typeof NS>, place: ErrorPlace = 'other', typed = '', limits: ErrorLimits = {}): string {
  const message = error instanceof Error ? error.message : String(error)
  // Only the service's own refusals carry an English sentence into the panel; anything else
  // (a local check, a thrown string) already reads the way this panel meant it to.
  if (!(error instanceof ServiceError)) return message
  // #1445: the store refuses text over MAX_TEXT characters (`too-long`) — word the cap instead of
  // its English sentence. The cap holds for an edit as much as for a send, so no `place` here.
  if (error.code === 'too-long') return t('messageTooLarge', { limit: t('charCount', { count: limits.textChars ?? DEFAULT_MAX_TEXT_CHARS }) })
  const code = error.code
  if (code === 'reply-missing' && place === 'send') return t('replyUnavailable')
  // A channel name reaches the store with a leading # already dropped (collab/plugin.mjs), while a
  // member name is only trimmed (collab/roster.mjs), so word the name each one actually answered for.
  const name = place === 'room' ? typed.trim().replace(/^#/, '') : typed.trim()
  if (code === 'conflict' && place === 'room') {
    return WORKSPACE_NAME.test(name) ? t('channelNameReserved', { name }) : t('channelNameTaken', { name })
  }
  if (code === 'invalid' && place === 'room') return t('channelNameInvalid')
  if (code === 'conflict' && place === 'member') return t('memberNameTaken', { name })
  // A clash is `conflict`; a name the service would not accept at all is `invalid` beside any other
  // field, so only word it when the typed name itself breaks the rule the service states — an
  // `invalid` about something else (a model that is not available) falls through to the sentence.
  if (code === 'invalid' && place === 'member' && memberNameRefused(name)) return t('memberNameInvalid')
  // A send failure keeps its own verb; anything else keeps the generic line.
  return place === 'send' ? t('sendFailed', { message }) : t('actionFailed', { message })
}

/** #1904: why a workspace was not deleted, in the reader's words (the service answers a code). */
export function workspaceDeleteText(error: unknown, t: TranslateNS<typeof NS>, name: string): string {
  const code = error instanceof ServiceError ? error.code : undefined
  if (code === 'workspace-busy') return t('workspaceDeleteBusy', { name })
  if (code === 'workspace-paused') return t('workspaceDeletePaused', { name })
  if (code === 'bridge-unreachable') return t('workspaceDeleteUnreachable')
  return t('workspaceDeleteFailed', { message: error instanceof Error ? error.message : String(error) })
}

function json(method: string, body: unknown): RequestInit {
  return { method, headers: { 'content-type': 'application/json' }, body: JSON.stringify(body) }
}

/**
 * Browser transport over the page's own origin and document base.
 * @returns fetch and EventSource bound to the current document.
 */
export function browserTransport(): ChannelTransport {
  return {
    fetch: (input, init) => fetch(input, { credentials: 'same-origin', ...init }),
    // #197: XHR rather than fetch — it reports upload progress, which fetch does not.
    upload: (url, body, onProgress, signal) => new Promise((resolve, reject) => {
      const xhr = new XMLHttpRequest()
      xhr.open('POST', url)
      xhr.withCredentials = true
      xhr.setRequestHeader('content-type', body.type || 'application/octet-stream')
      xhr.upload.addEventListener('progress', (event) => { if (event.lengthComputable) onProgress(event.loaded, event.total) })
      xhr.addEventListener('load', () => {
        let parsed: unknown
        try { parsed = JSON.parse(xhr.responseText) } catch { parsed = undefined }
        resolve({ status: xhr.status, body: parsed })
      })
      xhr.addEventListener('error', () => { reject(new Error('Upload failed: the connection dropped')) })
      xhr.addEventListener('abort', () => { reject(new Error('Upload cancelled')) })
      signal?.addEventListener('abort', () => { xhr.abort() }, { once: true })
      xhr.send(body)
    }),
    openEvents: url => new EventSource(url, { withCredentials: true }),
    url: path => new URL(path, document.baseURI).toString(),
    delay: ms => new Promise(resolve => setTimeout(resolve, ms)),
    random: () => Math.random(),
  }
}

/**
 * Create the channel source and its actions.
 * @param transport - fetch/EventSource binding.
 * @returns the observable snapshot, the actions, and a disposer.
 */
export function createChannelSource(transport: ChannelTransport): {
  source: ObservableSnapshot<ChannelSnapshot>
  actions: ChannelActions
  dispose: () => void
} {
  let snapshot = INITIAL
  const listeners = new Set<() => void>()
  let stream: EventStreamLike | undefined
  let lifetime: object | undefined
  let pending: { controller: AbortController; events: ServiceEvent[] } | undefined
  /** Consecutive reconnect attempts since the stream last opened. */
  let attempt = 0
  /** Identifies the scheduled retry, so a stop() or a newer retry cancels it. */
  let reconnectToken: object | undefined
  /** Unconfirmed messages for every room; the snapshot exposes the selected room's. */
  /** #197: how big one attachment may be, as the service reported it (state) or the collab default. */
  let uploadLimit = DEFAULT_MAX_UPLOAD_BYTES
  /** #1445: how many characters one message may hold, as `/collab/api/state` reported it (`max_text_chars`). */
  let textLimit = DEFAULT_MAX_TEXT_CHARS
  let outbox: OutboxMessage[] = []
  /** Key for each room's latest submission, until it is confirmed or dismissed. */
  const lastSendByRoom = new Map<number, string>()
  /**
   * Page-back request in flight per room, tagged with the ticket and the epoch
   * it was issued under. Only a latch from the current epoch blocks a new page:
   * after a window rebuild (A → B → A, reconnect) the old request is aborted and
   * can no longer hold the room hostage until it returns.
   */
  const paging = new Map<number, { ticket: number; epoch: number; controller: AbortController }>()
  /** Ticket of the newest page-back request per room, so a page that lost its race is dropped. */
  const pageTicket = new Map<number, number>()
  let nextPageTicket = 0
  /**
   * Bumped whenever the cached window is rebuilt (room switch or reconnect
   * reconcile). A page-back response captured under an older epoch describes a
   * window that no longer exists, so merging it would resurrect stale rows —
   * e.g. A → B → back to A, where the room check alone passes again.
   */
  let historyEpoch = 0
  /** #1030: live rows newer than a trimmed window's last one, kept until `loadNewer` catches up. */
  const ahead = new Map<number, ChannelMessage>()
  // 11-05 体检 #2: message ids are global (collab store AUTOINCREMENT), so an id above every id
  // seen so far is a new message, not an edit of an old one; a streamed reply keeps its id.
  let newestSeen = 0
  const unreadIds = new Map<string, Set<number>>()
  const withoutUnread = (unread: ChannelSnapshot['unread'], roomId: number | undefined): ChannelSnapshot['unread'] => {
    if (roomId === undefined || unread?.[String(roomId)] === undefined) return unread
    const { [String(roomId)]: _gone, ...rest } = unread
    void _gone
    return rest
  }

  const set = (next: Partial<ChannelSnapshot>): void => {
    snapshot = { ...snapshot, ...next }
    for (const listener of listeners) listener()
  }

  /** Re-publishes the outbox, narrowed to the selected room. */
  const publishOutbox = (): void => {
    set({ outbox: outbox.filter(entry => entry.roomId === snapshot.roomId) })
  }

  const forgetSend = (clientKey: string): void => {
    const entry = outbox.find(row => row.clientKey === clientKey)
    if (entry !== undefined && lastSendByRoom.get(entry.roomId) === clientKey) lastSendByRoom.delete(entry.roomId)
    outbox = outbox.filter(row => row.clientKey !== clientKey)
    publishOutbox()
  }

  const request = async <T>(path: string, init?: RequestInit): Promise<T> => {
    const response = await transport.fetch(transport.url(path), init)
    if (!response.ok) {
      const body = await response.json().catch(() => ({})) as { error?: string; code?: string }
      throw new ServiceError(response.status, body.error ?? response.statusText, body.code)
    }
    return await response.json() as T
  }

  // #2404: the guide's slice lives here so a refresh (which rebuilds the snapshot) keeps it.
  let guideData: GuideData = NO_GUIDE
  const guide = createCliGuide({
    request,
    get: () => guideData,
    set: (next) => { guideData = next; set({ guide: next }) },
    delay: ms => transport.delay?.(ms) ?? new Promise(resolve => setTimeout(resolve, ms)),
    alive: () => lifetime !== undefined,
  })

  /**
   * #216: a 404 from the channel service means one of two things — no service is configured,
   * or another DSH on this machine already holds the channel data and its plugin refused to
   * start. Only the refusing instance knows which, and it publishes `busy` at
   * `collab/api/lock` before it gives up; a host without that route answers 404 there too, so
   * the plain "not configured" reading stands.
   */
  const readLockHolder = async (): Promise<{ holder?: LockHolder; dataDir?: string; lock?: string; free: boolean } | undefined> => {
    try {
      // The request helper turns every non-2xx into ServiceError; a host without the route
      // answers 404 and must read as "no record", not as a failure of the page.
      const body = await request<{ busy?: boolean; owner?: LockHolder | null; free?: boolean; dataDir?: string; lock?: string }>(LOCK_HOLDER_PATH)
      // `busy` alone decides: a refused instance whose holder wrote no record (an older
      // install) still means another DSH holds this data, only with the holder unknown.
      // Requiring `owner` here read that case as "not configured" — the very bug #216 fixes.
      if (body.busy !== true) return body.free === true ? { free: true } : undefined
      return { holder: body.owner ?? undefined, dataDir: body.dataDir, lock: body.lock, free: false }
    } catch (error) {
      void error // A host that does not know the route: the service is simply not configured.
      return undefined
    }
  }

  /** The error the last failed read ended on, so start() can tell a restarting service from a broken one. */
  let lastFailure: unknown
  const fail = async (error: unknown, current: () => boolean = () => true): Promise<void> => {
    lastFailure = error
    if (error instanceof ServiceError && error.status === 404) {
      const lock = await readLockHolder()
      // The read is a round trip: the panel may have been closed or pointed elsewhere since.
      if (!current()) return
      if (lock !== undefined) set({ phase: 'locked', lockHolder: lock.holder, lockDataDir: lock.dataDir, lockPath: lock.lock, lockFree: lock.free, error: undefined })
      else set({ phase: 'unavailable', lockHolder: undefined, lockDataDir: undefined, lockPath: undefined, lockFree: undefined, error: undefined })
    }
    else if (error instanceof ServiceError && error.status === 401) set({ phase: 'unauthorized', lockHolder: undefined, error: undefined })
    else set({ phase: 'error', error: error instanceof Error ? error.message : String(error) })
  }


  // Task events that arrive before the board of a newly selected room is known
  // (taskChat undefined) are kept here, newest per task, until loadBoard merges them.
  const earlyTasks = new Map<number, { chat: number; task: ChannelTask }>()
  const newer = (a: ChannelTask | undefined, b: ChannelTask): boolean => (a?.updated_at ?? -Infinity) <= b.updated_at

  const applyEvent = (current: ChannelSnapshot, event: ServiceEvent): ChannelSnapshot => {
    switch (event.type) {
      case 'message': {
        if (event.message.room_id !== current.roomId) {
          const m = event.message
          const key = String(m.room_id)
          const ids = unreadIds.get(key)
          const fresh = m.id > newestSeen
          newestSeen = Math.max(newestSeen, m.id)
          if (!fresh || ids?.has(m.id) === true || m.author_kind !== 'role' || m.card !== null) return current
          const next = ids ?? new Set<number>()
          next.add(m.id)
          unreadIds.set(key, next)
          return { ...current, unread: { ...current.unread, [key]: next.size } }
        }
        newestSeen = Math.max(newestSeen, event.message.id)
        const list = current.messages
        const id = event.message.id
        const first = list[0]
        const last = list.at(-1)
        // #1030: past either edge of a trimmed window a row comes back with its page, not on its own.
        if (current.hasMoreNewer === true && last !== undefined && id > last.id) { ahead.set(id, event.message); return current }
        if (current.hasMoreOlder && first !== undefined && id < first.id) return current
        // A streamed reply edits its row many times a second: replace in place or append, no full re-sort.
        if (last === undefined || id > last.id) return { ...current, messages: [...list, event.message] }
        const at = indexOfId(list, id)
        if (at >= 0) {
          const messages = list.slice()
          messages[at] = event.message
          return { ...current, messages }
        }
        const rows = new Map(list.map(m => [m.id, m]))
        rows.set(id, event.message)
        return { ...current, messages: [...rows.values()].sort((a, b) => a.id - b.id) }
      }
      case 'deleted':
        return event.room_id === current.roomId
          ? {
              ...current,
              // Replies to the removed message keep only its id, so its text stops showing.
              messages: current.messages.filter(m => m.id !== event.id)
                .map(m => (m.reply_to?.id === event.id ? { ...m, reply_to: { id: event.id, deleted: true as const } } : m)),
            }
          : current
      case 'members': return { ...current, members: event.members }
      case 'thinking': return { ...current, thinking: { ...current.thinking, [String(event.room_id)]: event.members } }
      case 'queue': return { ...current, queued: { ...current.queued, [String(event.room_id)]: event.queued } }
      case 'rooms': return { ...current, rooms: event.rooms.map(r => ({ ...current.rooms.find(old => old.id === r.id), ...r })) }
      case 'room-settings': return { ...current, rooms: current.rooms.map(r => r.id === event.room_id || r.parent_id === event.room_id ? { ...r, lead_id: event.lead_id, effective_lead_id: event.effective_lead_id, workspace_path: event.workspace_path, max_relay: event.max_relay ?? r.max_relay, extra_paths: event.extra_paths ?? r.extra_paths, folder_set: event.folder_set ?? r.folder_set, ...(event.access !== undefined ? { access_rev: (r.access_rev ?? 0) + 1 } : {}) } : r) }
      case 'lead': return { ...current, leadId: event.lead_id, effectiveLeadId: event.effective_lead_id ?? event.lead_id, leadPicked: event.lead_picked ?? current.leadPicked }
      case 'accounts': return { ...current, accountsTick: (current.accountsTick ?? 0) + 1 }
      case 'joins': return { ...current, joins: event.joins ?? [] }
      case 'guests': return { ...current, guests: event.guests ?? [] }
      case 'task': {
        if (current.taskChat === undefined) {
          if (newer(earlyTasks.get(event.task.id)?.task, event.task)) earlyTasks.set(event.task.id, { chat: event.chat_id, task: event.task })
          return current
        }
        if (event.chat_id !== current.taskChat) return current
        const rows = new Map((current.tasks ?? []).map(t => [t.id, t]))
        rows.set(event.task.id, event.task)
        return { ...current, tasks: [...rows.values()].sort((a, b) => b.id - a.id) }
      }
      default: return current // Unknown future events leave the snapshot unchanged.
    }
  }

  const onEvent = (event: ServiceEvent): void => {
    if (event.type === 'clis') { guide.onClisEvent(event.cli, event.login); return }
    pending?.events.push(event)
    set(applyEvent(snapshot, event))
    // #2404: the board is the bridge's; its change is a signal to read it again, as a whole (items leave it too).
    if (event.type === 'board' && lifetime !== undefined && snapshot.roomId !== undefined &&
      (snapshot.taskChat === undefined || snapshot.taskChat === event.room_id)) void loadBoard(lifetime, snapshot.roomId, true)
  }

  // The task board is off the critical path: messages render first, and a
  // collab service without team mode B (404) just leaves the board empty.
  let boardRead: AbortController | undefined
  // #3253: the fallback re-read (BOARD_POLL_MS) lives as long as the open page, not as long as one read.
  let boardPoll: ReturnType<typeof setInterval> | undefined
  const loadBoard = async (owner: object, roomId: number, whole = false): Promise<void> => {
    boardRead?.abort()
    const read = new AbortController()
    boardRead = read
    try {
      const board = await request<{ chat_id: number; tasks: ChannelTask[] }>(
        'collab/api/rooms/' + roomId + '/tasks', { signal: read.signal },
      )
      if (lifetime !== owner || boardRead !== read || snapshot.roomId !== roomId) return
      // Task events that arrived while the board was loading are newer than it.
      // A whole re-read (board event) replaces the list: the bridge drops finished and removed items.
      const live = !whole && snapshot.taskChat === board.chat_id ? snapshot.tasks ?? [] : []
      const early = [...earlyTasks.values()].filter(e => e.chat === board.chat_id).map(e => e.task)
      earlyTasks.clear()
      const rows = new Map(board.tasks.map(t => [t.id, t]))
      for (const t of [...live, ...early]) if (newer(rows.get(t.id), t)) rows.set(t.id, t)
      set({ tasks: [...rows.values()].sort((a, b) => b.id - a.id), taskChat: board.chat_id })
    } catch (error) {
      void error // Optional board: a missing or failed read leaves it as it was.
    } finally {
      if (boardRead === read) boardRead = undefined
    }
  }

  // A result belongs to one read and one subscription lifetime, even when the
  // user visits A -> B -> A. Live events replay over the HTTP baseline.
  const refresh = async (resume: boolean): Promise<void> => {
    const owner = lifetime
    if (owner === undefined) return
    pending?.controller.abort()
    const read = { controller: new AbortController(), events: [] as ServiceEvent[] }
    pending = read
    const previous = snapshot
    const current = (): boolean => lifetime === owner && pending === read && !read.controller.signal.aborted
    try {
      const state = await request<{ rooms: ChannelRoom[]; members: ChannelMember[]; thinking: Record<string, string[]>; queued?: Record<string, Record<string, number[]>>; lead_id?: string | null; effective_lead_id?: string | null; lead_picked?: boolean; max_upload_bytes?: number; max_text_chars?: number;
        guest?: boolean; guests?: ChannelMember[]; joins?: JoinRequest[]; local?: boolean; standalone?: boolean; me?: string }>(
        'collab/api/state', { signal: read.controller.signal },
      )
      if (!current()) return
      if (Number.isSafeInteger(state.max_upload_bytes) && (state.max_upload_bytes ?? 0) > 0) uploadLimit = state.max_upload_bytes as number
      if (Number.isSafeInteger(state.max_text_chars) && (state.max_text_chars ?? 0) > 0) textLimit = state.max_text_chars as number
      // #112: reopening the panel starts from `previous` empty, so fall back to the
      // channel this browser had open, then to the service's first channel.
      const remembered = previous.roomId === undefined ? rememberedRoom() : undefined
      const roomId = state.rooms.some(r => r.id === previous.roomId) ? previous.roomId
        : state.rooms.some(r => r.id === remembered) ? remembered
        : state.rooms[0]?.id
      const rows: ChannelMessage[] = []
      let hasMoreOlder = false
      let hasMoreNewer = false
      ahead.clear()
      if (roomId !== undefined) {
        if (resume && roomId === previous.roomId && previous.messages.length > 0) {
          // Design §4.3: a reconnect reconciles the WHOLE cached window, not just
          // the newest page. Cards can be edited or deleted while offline and
          // `after=` only reports rows that still exist, so the cached window is
          // re-read from its oldest held id and the service wins for every id in
          // it: an id the service still returns is overwritten with its current
          // content, an id it no longer returns was deleted and is dropped.
          const merged = new Map<number, ChannelMessage>(previous.messages.map(m => [m.id, m]))
          const oldest = previous.messages[0]!.id
          // #1030: a window that dropped its newest rows is re-read only up to its last row.
          const newest = previous.hasMoreNewer === true ? previous.messages.at(-1)!.id : undefined
          const present = new Set<number>()
          let cursor = oldest - 1
          while (current()) {
            const { messages } = await request<{ messages: ChannelMessage[] }>(
              'collab/api/rooms/' + roomId + '/messages?after=' + cursor + '&limit=' + CATCH_UP_LIMIT,
              { signal: read.controller.signal },
            )
            if (!current()) return
            // Ids are the merge key, so a row that also arrived through SSE is
            // folded in rather than duplicated.
            for (const row of messages) {
              merged.set(row.id, row)
              present.add(row.id)
            }
            if (messages.length < CATCH_UP_LIMIT) break
            const next = messages.at(-1)?.id
            if (next === undefined || next <= cursor) throw new Error('Channel history cursor did not advance')
            if (newest !== undefined && next >= newest) break
            cursor = next
          }
          for (const id of [...merged.keys()]) {
            if ((id >= oldest && !present.has(id)) || (newest !== undefined && id > newest)) merged.delete(id)
          }
          // The window was rebuilt from the service: pages started before this
          // point describe the old contents.
          historyEpoch += 1
          rows.push(...[...merged.values()].sort((a, b) => a.id - b.id))
          hasMoreOlder = previous.hasMoreOlder
          hasMoreNewer = newest !== undefined
        } else {
          // First read or a room switch: newest page, then page forward.
          let after: number | undefined
          while (current()) {
            const query = after === undefined ? 'limit=' + PAGE_SIZE : 'after=' + after + '&limit=' + CATCH_UP_LIMIT
            const { messages } = await request<{ messages: ChannelMessage[] }>(
              'collab/api/rooms/' + roomId + '/messages?' + query, { signal: read.controller.signal },
            )
            if (!current()) return
            rows.push(...messages)
            if (after === undefined) {
              hasMoreOlder = messages.length >= PAGE_SIZE
              break
            }
            if (messages.length < CATCH_UP_LIMIT) break
            const next = messages.at(-1)?.id
            if (next === undefined || next <= after) throw new Error('Channel history cursor did not advance')
            after = next
          }
        }
      }
      const keepBoard = roomId === previous.roomId
      if (!keepBoard) earlyTasks.clear()
      let next: ChannelSnapshot = {
        phase: 'ready', error: undefined, lockHolder: undefined, lockDataDir: undefined, lockPath: undefined, lockFree: undefined, rooms: state.rooms, roomId,
        members: state.members, thinking: state.thinking, queued: state.queued ?? {}, messages: rows, hasMoreOlder, hasMoreNewer,
        leadId: state.lead_id ?? null, effectiveLeadId: state.effective_lead_id ?? state.lead_id ?? null, leadPicked: state.lead_picked === true,
        maxUploadBytes: uploadLimit,
        maxTextChars: textLimit,
        tasks: keepBoard ? previous.tasks : [], taskChat: keepBoard ? previous.taskChat : undefined,
        outbox: outbox.filter(entry => entry.roomId === roomId),
        guide: guideData, guest: state.guest === true, guests: state.guests ?? [], joins: state.joins ?? [], local: state.local === true, standalone: state.standalone === true, me: state.me,
        accountsTick: (previous.accountsTick ?? 0) + 1,
      }
      for (const row of rows) newestSeen = Math.max(newestSeen, row.id)
      if (roomId !== undefined) unreadIds.delete(String(roomId))
      next = { ...next, unread: withoutUnread(snapshot.unread, roomId) }
      for (const event of read.events) next = applyEvent(next, event)
      pending = undefined
      set(next)
      if (roomId !== undefined) void loadBoard(owner, roomId)
    } catch (error) {
      if (!current()) return
      // Keep the read current while its lock diagnostic is pending, so a new refresh
      // or a closed panel prevents stale offline information replacing recovered data.
      await fail(error, current)
      if (pending === read) pending = undefined
    }
  }

  const selectRoom = async (roomId: number): Promise<void> => {
    // Any page still in flight for the previous window is stale from here on.
    historyEpoch += 1
    ahead.clear()
    // #112: a reload reopens this channel instead of the service's first one.
    rememberRoom(roomId)
    // The old board is not this room's: task events wait in earlyTasks until loadBoard.
    if (roomId !== snapshot.roomId) earlyTasks.clear()
    const shown = outbox.filter(entry => entry.roomId === roomId)
    unreadIds.delete(String(roomId))
    const unread = withoutUnread(snapshot.unread, roomId)
    set(roomId === snapshot.roomId ? { roomId, messages: [], hasMoreNewer: false, outbox: shown, unread } : { roomId, messages: [], hasMoreNewer: false, outbox: shown, tasks: [], taskChat: undefined, unread })
    await refresh(false)
  }

  /** Wait before the next attempt; tests inject a fake so no clock is needed. */
  const pause = (ms: number): Promise<void> =>
    transport.delay === undefined ? Promise.resolve() : transport.delay(ms)

  /** Jitter source in `[0, 1)`. */
  const random = (): number => transport.random?.() ?? 0.5

  /** Backoff before retry `attempt`: 1, 2, 4, 8… seconds, capped, then jittered. */
  const backoffMs = (attempt: number): number => {
    const base = Math.min(1000 * 2 ** attempt, MAX_BACKOFF_MS)
    // Jitter stays inside `[base/2, base]`, so the cap holds even after jitter.
    return Math.round(base / 2 + random() * (base / 2))
  }

  /** Opens the live stream; `onerror` schedules a backoff retry (design §4.3). */
  const listen = (owner: object): void => {
    if (lifetime !== owner || listeners.size === 0) return
    let events: EventStreamLike
    try {
      events = transport.openEvents(transport.url('collab/api/events'))
    } catch (error) {
      void fail(error)
      return
    }
    stream = events
    events.onopen = () => {
      if (lifetime !== owner || stream !== events) return
      attempt = 0
      void refresh(true)
    }
    events.onerror = () => {
      if (lifetime !== owner || stream !== events) return
      // The socket is dead: drop it, then retry on a fresh one.
      stream = undefined
      events.onopen = null
      events.onmessage = null
      events.onerror = null
      events.close()
      pending?.controller.abort()
      pending = undefined
      retry(owner)
      // EventSource hides the HTTP status. Re-read through fetch so the existing
      // 404/lock diagnostic also covers a host disappearing after initial load.
      // The stream retry stays active and reconnects when a host returns.
      void refresh(true)
    }
    events.onmessage = (event: MessageEvent<string>) => {
      if (lifetime !== owner || stream !== events) return
      try { onEvent(JSON.parse(event.data) as ServiceEvent) } catch (error) { void error /* malformed frames are repaired on reconnect */ }
    }
  }

  /** Enters `reconnecting` and resumes the stream after a jittered backoff. */
  const retry = (owner: object): void => {
    if (lifetime !== owner) return
    const token = { attempt }
    reconnectToken = token
    const wait = backoffMs(attempt)
    attempt += 1
    if (snapshot.phase !== 'locked' && snapshot.phase !== 'unavailable' && snapshot.phase !== 'unauthorized') {
      set({ phase: 'reconnecting', error: undefined })
    }
    void pause(wait).then(() => {
      if (lifetime !== owner || reconnectToken !== token) return
      reconnectToken = undefined
      listen(owner)
    })
  }

  const start = async (owner: object): Promise<void> => {
    set({ phase: 'loading', error: undefined })
    lastFailure = undefined
    await refresh(false)
    // The host answers 502/503/504, or drops the connection, while it restarts the channel page: right after
    // setup's 开始聊天 the bridge restarts it on the roles' scope. Keep loading and read again instead of
    // stopping on the error until a manual reload.
    for (let tries = 0; tries < START_RETRIES && snapshot.phase === 'error' && transientFailure(lastFailure); tries += 1) {
      if (lifetime !== owner || listeners.size === 0) return
      set({ phase: 'loading', error: undefined })
      lastFailure = undefined
      await pause(backoffMs(tries))
      if (lifetime !== owner || listeners.size === 0) return
      await refresh(false)
    }
    if (lifetime !== owner || listeners.size === 0 || snapshot.phase !== 'ready') return
    listen(owner)
    // #3253: a board event that never arrives must not leave the page on an old row: re-read while it is shown.
    boardPoll = setInterval(() => {
      if (lifetime !== owner || snapshot.roomId === undefined || snapshot.taskChat === undefined) return
      void loadBoard(owner, snapshot.roomId, true)
    }, BOARD_POLL_MS)
  }

  const stop = (): void => {
    lifetime = undefined
    reconnectToken = undefined
    attempt = 0
    for (const latch of paging.values()) latch.controller.abort()
    paging.clear()
    pageTicket.clear()
    pending?.controller.abort()
    pending = undefined
    boardRead?.abort()
    boardRead = undefined
    if (boardPoll !== undefined) {
      clearInterval(boardPoll)
      boardPoll = undefined
    }
    if (stream !== undefined) {
      stream.onopen = null
      stream.onmessage = null
      stream.onerror = null
      stream.close()
      stream = undefined
    }
  }

  const source: ObservableSnapshot<ChannelSnapshot> = {
    getSnapshot: () => snapshot,
    subscribe(listener: () => void) {
      listeners.add(listener)
      if (lifetime === undefined) {
        lifetime = {}
        void start(lifetime)
      }
      return () => {
        listeners.delete(listener)
        if (listeners.size === 0) stop()
      }
    },
  }

  /**
   * Posts one message under a stable `client_key`, showing it in the outbox
   * first (design §4.3). A retry reuses the key, so the service dedupes a
   * resend whose first attempt actually landed.
   */
  const post = async (roomId: number, clientKey: string, text: string, replyTo?: number, attachments?: readonly OutgoingAttachment[]): Promise<void> => {
    const files = attachments !== undefined && attachments.length > 0 ? attachments : undefined
    const owner = lifetime
    if (owner === undefined) throw new Error('No channel is open')
    const show = (state: OutboxMessage['state'], error?: string): void => {
      outbox = [...outbox.filter(entry => entry.clientKey !== clientKey), {
        clientKey, roomId, text, ...(replyTo === undefined ? {} : { replyTo }), ...(files === undefined ? {} : { attachments: files }), state, ...(error === undefined ? {} : { error }),
      }]
      publishOutbox()
    }
    show('sending')
    try {
      const { message } = await request<{ message: ChannelMessage }>(`collab/api/rooms/${roomId}/messages`, {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ text, client_key: clientKey, ...(replyTo === undefined ? {} : { reply_to: replyTo }), ...(files === undefined ? {} : { attachments: files }) }),
      })
      if (lifetime !== owner) return
      forgetSend(clientKey)
      onEvent({ type: 'message', message })
    } catch (error) {
      if (lifetime === owner) show('failed', error instanceof Error ? error.message : String(error))
      throw error
    }
  }

  /**
   * #197: stream one file to the service and return the metadata the message names.
   * The bytes never pass through the message JSON, so the size cap is the service's
   * `maxUploadBytes` instead of MAX_MESSAGE_BODY.
   */
  const upload = async (file: File, onProgress?: (sent: number, total: number) => void, signal?: AbortSignal): Promise<OutgoingAttachment> => {
    if (file.size > uploadLimit) throw new UploadTooLarge(file.name, file.size, uploadLimit)
    if (transport.upload === undefined) throw new Error('This browser cannot stream uploads')
    const { status, body } = await transport.upload(transport.url(uploadUrl(file)), file, onProgress ?? (() => {}), signal)
    const value = body as { attachment?: { id?: string; name?: string; mime?: string; size?: number }; error?: string; max_upload_bytes?: number } | undefined
    if (status === 413) {
      // The service may have a smaller cap than the one this browser last read from /state.
      uploadLimit = Number(value?.max_upload_bytes ?? uploadLimit)
      throw new UploadTooLarge(file.name, file.size, uploadLimit)
    }
    const stored = value?.attachment
    if (status >= 400 || stored?.id === undefined) throw new ServiceError(status, value?.error ?? 'Upload failed')
    return { id: stored.id, name: stored.name ?? file.name, mime: stored.mime ?? file.type, size: stored.size ?? file.size }
  }

  const actions: ChannelActions = {
    guide,
    uploadAttachment: upload,
    selectRoom,
    async send(text, replyTo, attachments, targetRoomId) {
      const roomId = targetRoomId ?? snapshot.roomId
      if (roomId === undefined) throw new Error('No channel is open')
      // The composer keeps its draft on failure. Sending that draft again retries
      // the last submission, whose POST might already have reached the service.
      const lastKey = lastSendByRoom.get(roomId)
      const failed = outbox.find(entry => entry.clientKey === lastKey && entry.state === 'failed')
      const files = attachments ?? []
      const previousFiles = failed?.attachments ?? []
      const sameSubmission = failed !== undefined && failed.text === text && failed.replyTo === replyTo
        && files.length === previousFiles.length && files.every((file, i) => {
          const previous = previousFiles[i]
          return previous?.id === file.id && previous.name === file.name && previous.mime === file.mime && previous.size === file.size
        })
      const clientKey = sameSubmission ? failed.clientKey : randomUUID()
      lastSendByRoom.set(roomId, clientKey)
      await post(roomId, clientKey, text, replyTo, attachments)
    },
    async retrySend(clientKey) {
      const roomId = snapshot.roomId
      const entry = outbox.find(row => row.clientKey === clientKey)
      // A message is retried only in the room it was written for, never elsewhere.
      if (entry === undefined || roomId === undefined || entry.roomId !== roomId) {
        throw new Error('That message does not belong to the selected channel')
      }
      await post(entry.roomId, entry.clientKey, entry.text, entry.replyTo, entry.attachments)
    },
    dismissSend: forgetSend,
    async createRoom(name) {
      const { room, workspace } = await request<{ room: ChannelRoom; workspace?: ChannelRoom }>('collab/api/rooms', json('POST', { name }))
      const added = [room, workspace].filter((r): r is ChannelRoom => r !== undefined && !snapshot.rooms.some(s => s.id === r.id))
      if (added.length > 0) set({ rooms: [...snapshot.rooms, ...added] })
      await selectRoom(room.id)
    },
    async openDm(memberId) {
      const { room } = await request<{ room: ChannelRoom }>('collab/api/dms', json('POST', { member: memberId }))
      if (!snapshot.rooms.some(r => r.id === room.id)) set({ rooms: [...snapshot.rooms, room] })
      await selectRoom(room.id)
    },
    async closeDm(roomId) {
      await request(`collab/api/dms/${roomId}`, { method: 'DELETE' })
      const rooms = snapshot.rooms.filter(r => r.id !== roomId)
      set({ rooms })
      // Closing the chat on screen moves to the first chat channel instead of an empty pane.
      const next = rooms.find(r => r.kind !== 'workspace' && r.dm_member == null)
      if (snapshot.roomId === roomId && next !== undefined) await selectRoom(next.id)
    },
    async deleteWorkspace(roomId) {
      await request(`collab/api/rooms/${roomId}`, { method: 'DELETE' })
      const gone = snapshot.rooms.find(r => r.id === roomId)
      const rooms = snapshot.rooms.filter(r => r.id !== roomId)
      set({ rooms })
      // Deleting the workspace on screen moves to its chat channel instead of an empty pane.
      const next = rooms.find(r => r.id === gone?.parent_id) ?? rooms.find(r => r.kind !== 'workspace' && r.dm_member == null)
      if (snapshot.roomId === roomId && next !== undefined) await selectRoom(next.id)
    },
    async renameRoom(roomId, name) {
      const { room } = await request<{ room: ChannelRoom }>(`collab/api/rooms/${roomId}`, json('PATCH', { name }))
      set({ rooms: snapshot.rooms.map(r => r.id === roomId ? { ...r, ...room } : r) })
    },
    async listModels() {
      const { routes } = await request<{ routes: ModelRoute[] }>('collab/api/models')
      return routes
    },
    async listPersonas() {
      return await request<MemberPersona[]>('collab/api/personas')
    },
    async listClis() {
      return await request<LocalCli[]>('collab/api/clis')
    },
    async addMember(input) {
      const roomId = snapshot.roomId
      if (roomId === undefined) throw new Error('No channel is open')
      const selected = snapshot.rooms.find(r => r.id === roomId)
      const chatId = selected?.parent_id ?? roomId
      const { avatarPng, heartbeat, ...fields } = input
      const { member } = await request<{ member: ChannelMember }>('collab/api/members', json('POST', { ...fields, rooms: [chatId] }))
      if (avatarPng) {
        try { await request(`collab/api/members/${encodeURIComponent(member.id)}/avatar`, json('POST', { png: avatarPng })) }
        catch (error) {
          await request(`collab/api/members/${encodeURIComponent(member.id)}`, { method: 'DELETE' })
          throw error
        }
      }
      if (heartbeat !== undefined) await request(`collab/api/members/${encodeURIComponent(member.id)}/heartbeat`, json('PATCH', { interval_mins: heartbeat.interval_mins, room: chatId }))
    },
    async updateMember(id, input) {
      await request(`collab/api/members/${encodeURIComponent(id)}`, json('PATCH', input))
    },
    async removeMember(id) {
      await request(`collab/api/members/${encodeURIComponent(id)}`, { method: 'DELETE' })
    },
    async setDispatchMode(roomId, mode) {
      const result = await request<{ dispatch_mode: DispatchMode; dispatch_explicit: boolean }>(`collab/api/rooms/${roomId}/mode`, json('PATCH', { dispatch_mode: mode }))
      const selected = snapshot.rooms.find(r => r.id === roomId)
      const chatId = selected?.parent_id ?? roomId
      set({ rooms: snapshot.rooms.map(r => r.id === chatId || r.parent_id === chatId ? { ...r, ...result } : r) })
    },
    async setMaxRelay(roomId, maxRelay) {
      const result = await request<{ lead_id: string | null; effective_lead_id: string | null; workspace_path: string; max_relay: number }>(`collab/api/rooms/${roomId}/settings`, json('PATCH', { max_relay: maxRelay }))
      const chat = snapshot.rooms.find(r => r.id === roomId)?.parent_id ?? roomId
      if (lifetime !== undefined) onEvent({ type: 'room-settings', room_id: chat, ...result })
    },
    async setLead(id, roomId = snapshot.roomId) {
      if (roomId === undefined) throw new Error('No channel is open')
      const result = await request<{ lead_id: string | null; effective_lead_id: string | null; workspace_path: string }>(`collab/api/rooms/${roomId}/settings`, json('PATCH', { lead_id: id }))
      const chat = snapshot.rooms.find(r => r.id === roomId)?.parent_id ?? roomId
      if (lifetime !== undefined) onEvent({ type: 'room-settings', room_id: chat, ...result })
    },
    async setWorkspacePath(roomId, path) {
      const result = await request<{ lead_id: string | null; effective_lead_id: string | null; workspace_path: string }>(`collab/api/rooms/${roomId}/settings`, json('PATCH', { workspace_path: path }))
      const chat = snapshot.rooms.find(r => r.id === roomId)?.parent_id ?? roomId
      if (lifetime !== undefined) onEvent({ type: 'room-settings', room_id: chat, ...result })
    },
    async roomFolders(roomId) {
      return foldersOf(await request<Partial<RoomFolders>>(`collab/api/rooms/${roomId}/settings`))
    },
    async setRoomFolders(roomId, change) {
      const result = await request<RoomFolders & { lead_id: string | null; effective_lead_id: string | null; max_relay?: number }>(`collab/api/rooms/${roomId}/settings`, json('PATCH', change))
      const chat = snapshot.rooms.find(r => r.id === roomId)?.parent_id ?? roomId
      if (lifetime !== undefined) onEvent({ type: 'room-settings', room_id: chat, ...result })
      return foldersOf(result)
    },
    async setRoomAccess(roomId, change) {
      const result = await request<RoomFolders & { lead_id: string | null; effective_lead_id: string | null; max_relay?: number }>(`collab/api/rooms/${roomId}/access`, json('PUT', change))
      const chat = snapshot.rooms.find(r => r.id === roomId)?.parent_id ?? roomId
      if (lifetime !== undefined) onEvent({ type: 'room-settings', room_id: chat, ...result })
      return foldersOf(result)
    },
    async pickFolder() {
      return await request<{ path?: string; cancelled?: boolean }>('collab/api/pick-folder', json('POST', {}))
    },
    async listFolders(path) {
      return await request<FolderListing>(`collab/api/folders${path ? `?path=${encodeURIComponent(path)}` : ''}`)
    },
    async recentFolders() {
      return (await request<{ folders?: RecentFolder[] }>('collab/api/folders/recent')).folders ?? []
    },
    async renewRoom(roomId) {
      await request(`collab/api/rooms/${roomId}/renew`, json('POST', {}))
    },
    async listAccounts() {
      return (await request<{ clis?: CliAccounts[] }>('collab/api/accounts')).clis ?? []
    },
    async selectAccount(cli, id) {
      await request('collab/api/accounts/select', json('POST', { cli, id }))
    },
    async addAccount(cli, roomId) {
      await request('collab/api/accounts/add', json('POST', { cli, room_id: roomId }))
    },
    async memberQuota(id) {
      return (await request<{ quota?: import('../shared/quota.ts').Quota | null }>(`collab/api/members/${encodeURIComponent(id)}/quota`)).quota ?? null
    },
    async memberHeartbeat(id) {
      return (await request<{ heartbeat: import('../shared/HeartbeatControl.tsx').Heartbeat | null }>(`collab/api/members/${encodeURIComponent(id)}/heartbeat`)).heartbeat
    },
    async setMemberHeartbeat(id, mins) {
      return (await request<{ heartbeat: import('../shared/HeartbeatControl.tsx').Heartbeat | null }>(`collab/api/members/${encodeURIComponent(id)}/heartbeat`, json('PATCH', { interval_mins: mins, room: snapshot.roomId }))).heartbeat
    },
    async decideJoin(id, approve) {
      await request(`collab/api/pair/joins/${encodeURIComponent(id)}`, json('POST', { approve }))
    },
    async inboxCount() {
      // The management inbox's badge count (unseen asks, permissions and exceptions; accepted results never count).
      try {
        const body = await request<{ data?: { badge_count?: unknown; items?: { kind?: unknown }[] } }>('collab/panel/api/v1/team/inbox', { headers: { accept: 'application/json' } })
        if (typeof body.data?.badge_count === 'number') return body.data.badge_count
        return (body.data?.items ?? []).filter(item => item?.kind !== 'result').length
      } catch (error) {
        void error
        return 0
      }
    },
    async decidePermission(messageId, decision) {
      const owner = lifetime
      const { message } = await request<{ message: ChannelMessage }>(`collab/api/messages/${messageId}/permission`, json('POST', { decision }))
      if (lifetime === owner) onEvent({ type: 'message', message })
    },
    async loadOlder() {
      const roomId = snapshot.roomId
      const owner = lifetime
      const oldest = snapshot.messages[0]?.id
      if (roomId === undefined || owner === undefined) throw new Error('No channel is open')
      // One page at a time per room: a second overlapping read would interleave
      // pages. Another room's page is independent and must not be blocked.
      const held = paging.get(roomId)
      if (held !== undefined && held.epoch === historyEpoch) return 0
      if (oldest === undefined || !snapshot.hasMoreOlder) return 0
      // A latch left over from an older window is stale: abort its request and
      // take the room over. Its finally sees a different ticket and leaves ours.
      held?.controller.abort()
      // Every page takes a ticket and records the window it was asked against;
      // both must still hold when it comes back, otherwise it is a stale page.
      const ticket = ++nextPageTicket
      const epoch = historyEpoch
      const controller = new AbortController()
      paging.set(roomId, { ticket, epoch, controller })
      pageTicket.set(roomId, ticket)
      try {
        let messages: ChannelMessage[]
        try {
          ({ messages } = await request<{ messages: ChannelMessage[] }>(
            `collab/api/rooms/${roomId}/messages?before=${oldest}&limit=${PAGE_SIZE}`,
            { signal: controller.signal },
          ))
        } catch (error) {
          if (controller.signal.aborted) return 0
          throw error
        }
        if (controller.signal.aborted) return 0
        // The page belongs to the room and the window that asked for it: after a
        // room switch (even one that came back) or a newer request, it is stale.
        if (lifetime !== owner || snapshot.roomId !== roomId) return 0
        if (epoch !== historyEpoch || pageTicket.get(roomId) !== ticket) return 0
        // Older rows and rows already on screen are one ordered set keyed by id.
        const merged = new Map<number, ChannelMessage>(snapshot.messages.map(m => [m.id, m]))
        for (const row of messages) merged.set(row.id, row)
        const rows = [...merged.values()].sort((a, b) => a.id - b.id)
        // #1030: past the window size the newest rows go; loadNewer brings them back.
        const trimmed = rows.length > MAX_ROWS
        if (trimmed) ahead.clear()
        set({
          messages: trimmed ? rows.slice(0, MAX_ROWS) : rows,
          hasMoreOlder: messages.length >= PAGE_SIZE,
          ...(trimmed ? { hasMoreNewer: true } : {}),
        })
        return messages.length
      } finally {
        // Only the request that owns the latch may release it.
        if (paging.get(roomId)?.ticket === ticket) paging.delete(roomId)
      }
    },
    async loadNewer() {
      const roomId = snapshot.roomId
      const owner = lifetime
      const newest = snapshot.messages.at(-1)?.id
      if (roomId === undefined || owner === undefined) throw new Error('No channel is open')
      const held = paging.get(roomId)
      if (held !== undefined && held.epoch === historyEpoch) return 0
      if (newest === undefined || snapshot.hasMoreNewer !== true) return 0
      held?.controller.abort()
      const ticket = ++nextPageTicket
      const epoch = historyEpoch
      const controller = new AbortController()
      paging.set(roomId, { ticket, epoch, controller })
      pageTicket.set(roomId, ticket)
      try {
        let messages: ChannelMessage[]
        try {
          ({ messages } = await request<{ messages: ChannelMessage[] }>(
            `collab/api/rooms/${roomId}/messages?after=${newest}&limit=${PAGE_SIZE}`,
            { signal: controller.signal },
          ))
        } catch (error) {
          if (controller.signal.aborted) return 0
          throw error
        }
        if (controller.signal.aborted) return 0
        if (lifetime !== owner || snapshot.roomId !== roomId) return 0
        if (epoch !== historyEpoch || pageTicket.get(roomId) !== ticket) return 0
        const merged = new Map<number, ChannelMessage>(snapshot.messages.map(m => [m.id, m]))
        for (const row of messages) merged.set(row.id, row)
        const caughtUp = messages.length < PAGE_SIZE
        // Live rows that arrived while the window was behind join once it reaches the end.
        if (caughtUp) for (const row of ahead.values()) merged.set(row.id, row)
        if (caughtUp) ahead.clear()
        const rows = [...merged.values()].sort((a, b) => a.id - b.id)
        const trimmed = rows.length > MAX_ROWS
        set({
          messages: trimmed ? rows.slice(-MAX_ROWS) : rows,
          hasMoreNewer: !caughtUp,
          ...(trimmed ? { hasMoreOlder: true } : {}),
        })
        return messages.length
      } finally {
        if (paging.get(roomId)?.ticket === ticket) paging.delete(roomId)
      }
    },
    keepLatest() {
      if (snapshot.hasMoreNewer === true || snapshot.messages.length <= MAX_ROWS) return
      // The oldest rows change: a page asked for before this describes the old window.
      historyEpoch += 1
      set({ messages: snapshot.messages.slice(-MAX_ROWS), hasMoreOlder: true })
    },
    async showLatest() {
      const roomId = snapshot.roomId
      const owner = lifetime
      if (roomId === undefined || owner === undefined || snapshot.hasMoreNewer !== true) return
      historyEpoch += 1
      const epoch = historyEpoch
      const { messages } = await request<{ messages: ChannelMessage[] }>(`collab/api/rooms/${roomId}/messages?limit=${PAGE_SIZE}`)
      if (lifetime !== owner || snapshot.roomId !== roomId || epoch !== historyEpoch) return
      const merged = new Map<number, ChannelMessage>(messages.map(m => [m.id, m]))
      const last = messages.at(-1)?.id ?? Number.NEGATIVE_INFINITY
      for (const row of ahead.values()) if (row.id > last) merged.set(row.id, row)
      ahead.clear()
      set({ messages: [...merged.values()].sort((a, b) => a.id - b.id), hasMoreOlder: messages.length >= PAGE_SIZE, hasMoreNewer: false })
    },
    async retryMessage(messageId) {
      await request<{ ok: boolean }>(`collab/api/messages/${messageId}/retry`, { method: 'POST' })
    },
    async editMessage(messageId, text) {
      const owner = lifetime
      const { message } = await request<{ message: ChannelMessage }>(`collab/api/messages/${messageId}`, json('PATCH', { text }))
      if (lifetime === owner) onEvent({ type: 'message', message })
    },
    async withdrawMessage(messageId) {
      const owner = lifetime
      const roomId = snapshot.roomId
      const { stopped, still_running } = await request<{ stopped?: string[]; still_running?: string[] }>(`collab/api/messages/${messageId}`, { method: 'DELETE' })
      if (lifetime === owner && roomId !== undefined) onEvent({ type: 'deleted', id: messageId, room_id: roomId })
      return { stopped: stopped ?? [], stillRunning: still_running ?? [] }
    },
  }

  return { source, actions, dispose: stop }
}
