/**
 * Channels main panel: room list, message stream with composer, and member
 * activity panel, in a conversation-first layout. All data arrives through the
 * injected `useChannels` hook; posting goes through the injected actions.
 */
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type KeyboardEvent } from 'react'
import { MarkdownText } from '@deepseek-ai/dsh-client-ui-primitives'
import { softBreaksToHard } from './softBreaks.ts'
import type { InjectFace, PropsLocale, PropsRuntime, TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { HostObservable } from '@deepseek-ai/dsh-client-ui-slots'
import type {} from '@deepseek-ai/dsh-client-ui-layout/client'
import type { ChannelActions, ChannelMember, ChannelMemory, ChannelRoom, RoomFolders, ChannelMessage, ChannelQuote, ChannelSnapshot, ChannelTask, ErrorPlace, LockHolder, OutgoingAttachment } from './channel-source.ts'
import { DEFAULT_MAX_TEXT_CHARS, DEFAULT_MAX_UPLOAD_BYTES, MAX_MESSAGE_BODY, MAX_ROWS, UploadTooLarge, errorText, formatBytes, messageTooLarge, textTooLarge } from './channel-source.ts'
import { AttachmentList, PendingAttachments, useComposerAttachments, type PendingFile } from './Attachments.tsx'
import { dmRooms, splitRooms, workspaceDeleteText } from './channel-source.ts'
import { DeliveryPreview, deliverableOf, deliveredTasks } from './DeliveryPreview.tsx'
import { useCollabUrl } from './collab-url.ts'
import { boardGroupOf, boardTasks, isActiveTask, isLiveTask } from './task-board.ts'
import { TaskBoard, TaskCard } from './TaskBoard.tsx'
import { ProgressCard, channelProgress, loadProgressFolded, saveProgressFolded } from './ProgressCard.tsx'
import { CHAT_RUN_STEPS, StepChips, StepList, chipsOf, compactBrief, progressNarrationsOf, shortenPaths, stepKind, stepLine, type StepChip } from './StepChips.tsx'
import { hasExitMark, tidyNotice, withoutExitMark } from './notice-tidy.ts'
import { CapabilityList } from './CapabilityList.tsx'
import { SlashMenu } from './SlashMenu.tsx'
import { addressCommand, answerFailed, commandAnswers, commandLine, matchCommands, needsTarget, slashQuery, type SlashCommand } from './slash-commands.ts'
import { activeMention, applyMention, insertMention, rankMembers } from './mention-complete.ts'
import { HighlightedMarkdown, renderQuoteMentions, splitMentions } from './mention-highlight.tsx'
import { MemberDialog } from './MemberDialog.tsx'
import { listUploadedAvatars } from './avatar-upload.ts'
import { ChannelSettingsDialog, type SettingsTab } from './ChannelSettingsDialog.tsx'
import { FolderDialog, FolderLine, FolderTag } from './FolderControls.tsx'
import { AccountsCard } from './panels/AccountsCard.tsx'
import { StatusBar } from './panels/StatusBar.tsx'
import { DesktopMobileNav } from './DesktopRailShell.tsx'
import type { DesktopPage } from '../shared/desktopRail.ts'
import { peopleOf } from './panels/people.ts'
import { Avatar, memberLook } from './Avatar.tsx'
import { MemberPopout, type PopoutPlacement } from './MemberPopout.tsx'
import { HeadTeam, headTeam } from './HeadTeam.tsx'
import { PermissionCard, type PermissionCardData } from './PermissionCard.tsx'
import { DecideTray, openQuestions } from './DecideTray.tsx'
import type { NS } from './locales.ts'
import { createLiveTracker, ENTER_STAGGER_MS, fromOwner, lastOwnEditable, prefersReducedMotion, trackLive, unreadCount, WITHDRAW_UNDO_MS } from './chat-motion.ts'
import css from './ChannelsPage.module.css'
import { copyText } from './clipboard.ts'
import { useGuide } from './guide/useGuide.tsx'
import { cliCards, connectedChoices, moreCards, talked } from './guide/guide-model.ts'
import { isDesktopEmbed, useScheme } from './scheme.ts'
import { usePresence } from './interaction.ts'

/** Injected share: the channel snapshot source and its actions. */
export interface ChannelsInjected extends ChannelActions {
  /** Open the shell's model settings; absent where there is no shell. */
  readonly openModelSettings?: () => void
  readonly hooks: { readonly channels: HostObservable<ChannelSnapshot> }
}

/** How long a dropped connection may last before the page gives way to the notice. 来源：实现者定，就地启动角色实测不到 1 秒。 */
const DROP_NOTICE_MS = 5000

/** Full props of the channels main panel. */
export type ChannelsPageProps = PropsRuntime<'main'> & InjectFace<ChannelsInjected> & PropsLocale<typeof NS> & {
  /** #1016 转任务 on a message; absent hides the button. */
  readonly dispatchTask?: ChannelActions['dispatchTask']
  readonly openDm?: ChannelActions['openDm']
  readonly closeDm?: ChannelActions['closeDm']
  /** #1904: delete an idle workspace from the channel list; absent hides the button. */
  readonly deleteWorkspace?: ChannelActions['deleteWorkspace']
  /** Passed when wrapped by DesktopRailShell so mobile drawer can switch rail pages. */
  readonly onSelectDesktopPage?: (page: DesktopPage) => void
}

type T = TranslateNS<typeof NS>

const CLI_TAG = { claude: 'kindClaude', codex: 'kindCodex', gemini: 'kindGemini' } as const

function KindTag({ kind, cli, name, t }: { name?: string; kind: ChannelMember['kind'] | undefined; cli?: ChannelMember['cli']; t: T }) {
  if (cli !== undefined) {
    // #2404: a cli this page has no tag for (the server may add one first) shows no tag rather than t(undefined).
    const key = Object.hasOwn(CLI_TAG, cli) ? CLI_TAG[cli] : undefined
    if (key === undefined) return null
    const label = t(key)
    // #3117: a name that already says the CLI ("Codex CLI") needs no second "Codex" tag.
    return name !== undefined && name.toLowerCase().includes(label.toLowerCase()) ? null : <span className={css.tag}>{label}</span>
  }
  if (kind === 'dsh') return <span className={css.tag}>{t('kindDsh')}</span>
  if (kind === 'bot') return <span className={css.tag}>{t('kindBot')}</span>
  return null
}

/** IME candidate confirmation (desktop isComposing, iOS/Android keyCode 229) must not send/select/save. */
export function isImeEnter(event: { nativeEvent: KeyboardEvent | Event }): boolean {
  return Reflect.get(event.nativeEvent, 'isComposing') === true || Reflect.get(event.nativeEvent, 'keyCode') === 229
}

/**
 * #197: an object URL for an image the composer is about to send, so no base64 copy is
 * held for the thumbnail. A browser or test environment without createObjectURL simply
 * shows the 📎 instead of a preview.
 */
function previewOf(file: File): string | undefined {
  // 来源：沿用流式上传前 MAX_MESSAGE_BODY 的内联预览边界；大文件继续以附件发送。
  if (!/^image\/(png|jpeg|gif|webp)$/.test(file.type) || file.size > MAX_MESSAGE_BODY) return undefined
  if (typeof URL.createObjectURL !== 'function') return undefined
  try { return URL.createObjectURL(file) } catch { return undefined }
}

/** Touch or narrow screens get the short composer placeholder (the long one wraps beside the send button). */
function compactComposer(): boolean {
  return typeof window !== 'undefined' && typeof window.matchMedia === 'function' && window.matchMedia('(hover: none), (max-width: 600px)').matches
}

/** The quoted original above a reply; a deleted original shows only a placeholder. */
function Quote({ quote, authorName, t, members, onMention }: { quote: ChannelQuote; authorName?: string; t: T; members?: readonly ChannelMember[]; onMention?: (member: ChannelMember) => void }) {
  if (quote.deleted === true) return <div className={`${css.quote} ${css.quoteDeleted}`}>{t('replyDeleted')}</div>
  return (
    <div className={css.quote}>
      <span className={css.quoteAuthor}>{authorName ?? quote.name}</span>
      <span>{members ? renderQuoteMentions(quote.text, members, onMention) : quote.text}</span>
    </div>
  )
}

/**
 * 「简略」/「详细」 view of progress cards, remembered per room in the
 * browser so a reload or a new bundle starts in the last choice. Mirrors the
 * Discord card switch (bridge/platform/discord/card_view.go,
 * card_view_pref.go), default 简略 as there (cardViewDefault).
 */
export type CardView = 'detail' | 'brief'
const CARD_VIEW_DEFAULT: CardView = 'brief'
const CARD_VIEW_KEY = 'dsh-channels-card-view:'

export function loadCardView(roomId: number): CardView {
  try {
    const v = globalThis.localStorage?.getItem(CARD_VIEW_KEY + roomId)
    if (v === 'detail' || v === 'brief') return v
  } catch (error) { void error /* storage unavailable: use the default */ }
  return CARD_VIEW_DEFAULT
}

function saveCardView(roomId: number, view: CardView): void {
  try { globalThis.localStorage?.setItem(CARD_VIEW_KEY + roomId, view) } catch (error) { void error /* storage unavailable: keep the choice in memory */ }
}

/**
 * #3085 + user 12-11 (「让那个任务板可以变成类似现在的成员的常驻，可以手动关」): on a wide screen the task
 * board and the activity (members) column are two separate columns, each opened or closed by hand,
 * each remembered across reloads. Default: board open, members closed (#3085). The single
 * 'dsh-channels-side-panel' key of #3085 (board | members | none) is read once as the starting point.
 */
export interface SidePanels { readonly board: boolean; readonly members: boolean }
const SIDE_PANEL_KEY = 'dsh-channels-side-panel'
const BOARD_OPEN_KEY = 'dsh-channels-board-open'
const MEMBERS_OPEN_KEY = 'dsh-channels-members-open'

export function loadSidePanels(): SidePanels {
  let board = true
  // 12-11: the members now sit compactly under the board in the same column, so they show by default.
  let members = true
  try {
    const old = globalThis.localStorage?.getItem(SIDE_PANEL_KEY)
    if (old === 'members') { board = false; members = true } else if (old === 'none') { board = false; members = false } else if (old === 'board') members = false
    const b = globalThis.localStorage?.getItem(BOARD_OPEN_KEY)
    const m = globalThis.localStorage?.getItem(MEMBERS_OPEN_KEY)
    if (b === '1' || b === '0') board = b === '1'
    if (m === '1' || m === '0') members = m === '1'
  } catch (error) { void error /* storage unavailable: use the default */ }
  return { board, members }
}

function savePanel(which: keyof SidePanels, open: boolean): void {
  try { globalThis.localStorage?.setItem(which === 'board' ? BOARD_OPEN_KEY : MEMBERS_OPEN_KEY, open ? '1' : '0') } catch (error) { void error /* storage unavailable: keep the choice in memory */ }
}

/**
 * User 12-11 (「把成员栏压缩一下放在右下角」): in the right column the members sit under the board. The share of
 * the column's height they take (dragged on the bar between the two) and whether they are folded to one line
 * (「成员 · N」) are remembered.
 */
export const MEMBERS_SPLIT = { min: 0.15, max: 0.8, initial: 0.35 } as const
const MEMBERS_SPLIT_KEY = 'dsh-channels-members-split'
const MEMBERS_FOLDED_KEY = 'dsh-channels-members-folded'

export function clampSplit(share: number): number {
  return Math.round(Math.min(MEMBERS_SPLIT.max, Math.max(MEMBERS_SPLIT.min, share)) * 1000) / 1000
}

function loadSplit(): number {
  try {
    const v = Number(globalThis.localStorage?.getItem(MEMBERS_SPLIT_KEY) ?? '')
    if (Number.isFinite(v) && v > 0) return clampSplit(v)
  } catch (error) { void error /* storage unavailable: use the default */ }
  return MEMBERS_SPLIT.initial
}

function loadFolded(): boolean {
  try { return globalThis.localStorage?.getItem(MEMBERS_FOLDED_KEY) === '1' } catch { return false }
}

function saveStored(key: string, value: string): void {
  try { globalThis.localStorage?.setItem(key, value) } catch (error) { void error /* storage unavailable: keep it in memory */ }
}

/** The bar between the board and the members: drag up or down, arrow keys step 5%, double-click resets. */
function SplitResizer({ share, label, onShare }: { share: number; label: string; onShare: (share: number, done: boolean) => void }) {
  const drag = useRef<{ y: number; height: number; share: number; last: number } | undefined>(undefined)
  return (
    <div
      role="separator"
      aria-orientation="horizontal"
      aria-label={label}
      aria-valuemin={Math.round(MEMBERS_SPLIT.min * 100)}
      aria-valuemax={Math.round(MEMBERS_SPLIT.max * 100)}
      aria-valuenow={Math.round(share * 100)}
      tabIndex={0}
      title={label}
      data-resize="split"
      className={css.splitResizer}
      onPointerDown={(event) => {
        if (event.button !== 0) return
        event.preventDefault()
        const height = event.currentTarget.parentElement?.getBoundingClientRect().height ?? 0
        drag.current = { y: event.clientY, height: height > 0 ? height : 600, share, last: share }
        event.currentTarget.setPointerCapture?.(event.pointerId)
        document.body.dataset.bhResizing = 'row'
      }}
      onPointerMove={(event) => {
        const d = drag.current
        if (d === undefined) return
        // The members are below the bar: dragging up gives them more of the column.
        d.last = clampSplit(d.share - (event.clientY - d.y) / d.height)
        onShare(d.last, false)
      }}
      onPointerUp={(event) => {
        const d = drag.current
        if (d === undefined) return
        drag.current = undefined
        event.currentTarget.releasePointerCapture?.(event.pointerId)
        delete document.body.dataset.bhResizing
        onShare(d.last, true)
      }}
      onPointerCancel={() => {
        const d = drag.current
        drag.current = undefined
        delete document.body.dataset.bhResizing
        if (d !== undefined) onShare(d.last, true)
      }}
      onDoubleClick={() => { onShare(MEMBERS_SPLIT.initial, true) }}
      onKeyDown={(event) => {
        if (event.key === 'ArrowUp' || event.key === 'ArrowDown') {
          event.preventDefault()
          onShare(clampSplit(share + (event.key === 'ArrowUp' ? 0.05 : -0.05)), true)
        }
      }}
    />
  )
}

/** The side columns are drawers at this width (ChannelsPage.module.css). */
function narrowPage(): boolean {
  return typeof window.matchMedia === 'function' && window.matchMedia('(max-width: 900px)').matches
}

/**
 * User 12-11: 「这个左右两个栏 要可以左右拖动调大小」. Widths (px) of the wide-screen side columns, dragged
 * at their inner edge, clamped, and remembered. Defaults are the widths the columns had before (166/310/264).
 */
export type ColumnId = 'rooms' | 'side'
export const COLUMN_WIDTH: Readonly<Record<ColumnId, { readonly min: number; readonly max: number; readonly initial: number }>> = {
  rooms: { min: 140, max: 360, initial: 166 },
  // User 12-11 (「成员栏能不能跟任务版放在一起」): one right column, the board on top and the members under it.
  // With the board closed it can narrow to an avatar rail; with the board in it, it keeps SIDE_MIN_WITH_BOARD.
  side: { min: 64, max: 640, initial: 300 },
}
export const SIDE_MIN_WITH_BOARD = 280
const COLUMN_WIDTH_KEY = 'dsh-channels-column-width:'

export function clampWidth(column: ColumnId, width: number, floor?: number): number {
  const { min, max } = COLUMN_WIDTH[column]
  return Math.round(Math.min(max, Math.max(floor ?? min, width)))
}

export function loadColumnWidths(): Record<ColumnId, number> {
  const out = { rooms: COLUMN_WIDTH.rooms.initial, side: COLUMN_WIDTH.side.initial }
  for (const column of Object.keys(out) as ColumnId[]) {
    try {
      const v = Number(globalThis.localStorage?.getItem(COLUMN_WIDTH_KEY + column) ?? '')
      if (Number.isFinite(v) && v > 0) out[column] = clampWidth(column, v)
    } catch (error) { void error /* storage unavailable: use the default */ }
  }
  return out
}

function saveColumnWidth(column: ColumnId, width: number): void {
  try { globalThis.localStorage?.setItem(COLUMN_WIDTH_KEY + column, String(width)) } catch (error) { void error /* storage unavailable: keep the width in memory */ }
}

/**
 * Drag handle on a side column's inner edge. It is an absolutely positioned child of the page grid
 * placed in that column's grid area, so it takes no grid cell. `edge` is the side it sits on;
 * dragging away from the column's own side widens it. Arrow keys step 16px, double-click resets.
 */
function ColumnResizer({ column, gridColumn, edge, width, label, floor, onWidth }: {
  column: ColumnId
  gridColumn: number
  edge: 'start' | 'end'
  width: number
  label: string
  /** A higher minimum than the column's own (the right column while the board is in it). */
  floor?: number
  onWidth: (width: number, done: boolean) => void
}) {
  const drag = useRef<{ x: number; width: number; last: number } | undefined>(undefined)
  const sign = edge === 'end' ? 1 : -1
  const { max, initial } = COLUMN_WIDTH[column]
  const min = floor ?? COLUMN_WIDTH[column].min
  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label={label}
      aria-valuemin={min}
      aria-valuemax={max}
      aria-valuenow={width}
      tabIndex={0}
      title={label}
      data-resize={column}
      className={css.columnResizer}
      data-edge={edge}
      // Absolutely placed grid items read an `auto` end line as the padding edge, so name both lines.
      style={{ gridColumn: `${gridColumn} / ${gridColumn + 1}` }}
      onPointerDown={(event) => {
        if (event.button !== 0) return
        event.preventDefault()
        drag.current = { x: event.clientX, width, last: width }
        event.currentTarget.setPointerCapture?.(event.pointerId)
        document.body.dataset.bhResizing = '1'
      }}
      onPointerMove={(event) => {
        const d = drag.current
        if (d === undefined) return
        d.last = clampWidth(column, d.width + sign * (event.clientX - d.x), min)
        onWidth(d.last, false)
      }}
      onPointerUp={(event) => {
        const d = drag.current
        if (d === undefined) return
        drag.current = undefined
        event.currentTarget.releasePointerCapture?.(event.pointerId)
        delete document.body.dataset.bhResizing
        onWidth(d.last, true)
      }}
      onPointerCancel={() => {
        const d = drag.current
        drag.current = undefined
        delete document.body.dataset.bhResizing
        if (d !== undefined) onWidth(d.last, true)
      }}
      onDoubleClick={() => { onWidth(initial, true) }}
      onKeyDown={(event) => {
        const step = event.shiftKey ? 48 : 16
        if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
          event.preventDefault()
          const toward = event.key === 'ArrowRight' ? 1 : -1
          onWidth(clampWidth(column, width + toward * sign * step, min), true)
        } else if (event.key === 'Home' || event.key === 'End') {
          event.preventDefault()
          onWidth(event.key === 'Home' ? min : max, true)
        }
      }}
    />
  )
}

/** Card metadata stored in `ChannelMessage.card` (progress, permission, task, failure, …). */
interface CardMeta { title?: string; state?: string; action?: string; detail?: string; kind?: string; task_id?: number; brief?: string; steps?: number; elapsed_sec?: number; chips?: unknown }

export function parseCard(message: ChannelMessage): CardMeta | undefined {
  if (message.card === null) return undefined
  try { return JSON.parse(message.card) as CardMeta } catch (error) { void error /* unreadable card metadata: render the text alone */ }
  return undefined
}

/**
 * What the lead is doing, from real data only (11-04 review of the white scheme: the capsule
 * must say 「在干啥」— the current task's short name or the live progress-card brief; when
 * the lead is busy but reported nothing, say so instead of inventing text).
 * Order: failure/offline, then the lead's live task in this channel or its workspaces,
 * then the last line of its running progress card here, then busy-without-task, then idle.
 */
export function leadDoing(lead: ChannelMember, { tasks, rooms, thinking, messages }: {
  tasks: readonly ChannelTask[]; rooms: ReadonlySet<number>; thinking: Readonly<Record<string, readonly string[]>>; messages: readonly ChannelMessage[]
}, t: (key: 'memberFailed' | 'offline' | 'headLeadIdle' | 'headLeadBusyUnreported') => string): string {
  if (lead.error) return t('memberFailed')
  if (lead.online === false) return t('offline')
  const task = tasks.filter(x => x.owner === lead.id && rooms.has(x.room_id) && boardGroupOf(x) === 'working').sort((a, b) => b.updated_at - a.updated_at)[0]
  if (task !== undefined) return `#${task.id} ${task.title}`
  for (let i = messages.length - 1; i >= 0; i--) {
    const m = messages[i]
    if (m.author !== lead.id) continue
    const card = parseCard(m)
    if (cardRole(card) !== 'progress' || card?.state !== 'running') continue
    const line = (card.brief ?? '').split('\n').map(x => x.trim()).filter(Boolean).at(-1)
    if (line) return line
    break
  }
  if ([...rooms].some(id => (thinking[String(id)] ?? []).includes(lead.id))) return t('headLeadBusyUnreported')
  return t('headLeadIdle')
}

/**
 * Where a card sits in the layout (#113): a progress card is a slim run strip
 * under its author's reply, a member failure is an inline error bar, a pending
 * permission request is pinned above the composer, a task notice from the
 * system is a centered divider; anything else keeps the plain card.
 */
export type CardRole = 'none' | 'progress' | 'failure' | 'permission' | 'task' | 'other'
export function cardRole(card: CardMeta | undefined): CardRole {
  if (card === undefined) return 'none'
  if (card.kind === 'permission') return 'permission'
  if (card.kind === 'task') return 'task'
  if (card.kind === undefined && card.action === undefined && (typeof card.steps === 'number' || typeof card.brief === 'string' || card.state === 'running' || card.state === 'completed')) return 'progress'
  if (card.action === 'configure-model' || card.state === 'failed' || card.state === 'retried') return 'failure'
  return 'other'
}

/** A pending permission request: it lives in the tray above the composer, not in the log. */
export function pendingPermission(message: ChannelMessage): boolean {
  const card = parseCard(message)
  return card?.kind === 'permission' && card.state === 'pending'
}

/** 用户 2026-11-04：完成的零/一步进度不占聊天行；失败步骤仍须可见。#2797：「详细」里一步的也显示。 */
function trivialProgress(message: ChannelMessage, view: CardView): boolean {
  const card = parseCard(message)
  return cardRole(card) === 'progress' && card?.state === 'completed'
    && typeof card.steps === 'number' && Number.isInteger(card.steps) && card.steps >= 0 && card.steps <= (view === 'detail' ? 0 : 1)
    && !chipsOf(card)?.some(chip => chip.state === 'failed')
    && !(card.brief ?? message.text).split('\n').some(line => line.startsWith('❌ '))
}

/** #1884: a finished run's failed steps, shown again on the newest reply of that run. */
export interface RunFailure { readonly cardId: number; readonly steps: readonly StepChip[] }

/**
 * #1884: the run strip sits on the first row of a turn, and a long turn ends many rows below it, so
 * its 「N 步出错」 is out of sight when the turn ends. Keyed by the id of the last reply the author
 * posted in that run: that row repeats which step failed. A reply belongs to the run when it comes
 * after the strip, before the author's next strip, and no later than the run ended (the strip's
 * created_at + elapsed_sec, plus the second elapsed_sec rounds down; the strip is posted after the turn
 * starts, so this never cuts a reply off).
 */
export function runFailures(messages: readonly ChannelMessage[]): Map<number, RunFailure> {
  const out = new Map<number, RunFailure>()
  const runs = new Map<string, { failure: RunFailure; until: number; last?: number }>()
  const close = (author: string): void => {
    const run = runs.get(author)
    if (run?.last !== undefined) out.set(run.last, run.failure)
    runs.delete(author)
  }
  for (const m of messages) {
    if (m.author_kind !== 'role') continue
    const card = parseCard(m)
    if (card === undefined) {
      const run = runs.get(m.author)
      if (run !== undefined && m.from_turn !== 0 && m.created_at <= run.until) run.last = m.id
      continue
    }
    if (cardRole(card) !== 'progress') continue
    close(m.author)
    const steps = card.state === 'running' ? [] : (chipsOf(card) ?? []).filter(chip => chip.state === 'failed')
    if (steps.length > 0 && typeof card.elapsed_sec === 'number') runs.set(m.author, { failure: { cardId: m.id, steps }, until: m.created_at + card.elapsed_sec + 1 })
  }
  for (const author of [...runs.keys()]) close(author)
  return out
}

/** #1884: one failed step in a line: its kind, its call, and the first line of what it answered. */
export function failedStepLine(chip: StepChip, t: T): string {
  const { kind, input } = stepKind(chip, t)
  // a call given as JSON starts with a bare bracket: that line says nothing, so the kind stands alone
  const first = shortenPaths(stepLine(input))
  const call = /^[[{(]$/.test(first) ? '' : first
  const error = shortenPaths((chip.output ?? '').split('\n').map(line => line.trim()).find(line => line !== '') ?? '')
  return [call === '' ? kind : `${kind} ${call}`, error].filter(part => part !== '').join(' — ')
}

// 来源：沿用 #98 规范「连续消息合在一起显示」；5 分钟窗口沿用 Slack/Discord 连续消息合并的惯例。
const GROUP_WINDOW_SEC = 300

/** Same author, close in time, plain or progress: the row drops its avatar and name. */
export function continues(previous: ChannelMessage | undefined, message: ChannelMessage): boolean {
  if (previous === undefined || previous.author_kind === 'system' || message.author_kind === 'system') return false
  if (previous.author !== message.author || previous.author_kind !== message.author_kind) return false
  if (message.reply_to !== undefined || message.created_at - previous.created_at > GROUP_WINDOW_SEC) return false
  const role = cardRole(parseCard(message))
  const before = cardRole(parseCard(previous))
  return (role === 'none' || role === 'progress') && (before === 'none' || before === 'progress')
}

function clockOf(seconds: number): string {
  return new Date(seconds * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
}

/**
 * #216: fill the "held by another DSH" notice from the holder record. A record written by an
 * older build may miss a field, so each one falls back to its own unknown placeholder rather
 * than printing `undefined`. `dataDir` and `lock` come from the refused instance too: a holder
 * that wrote no record still leaves the page able to name the contended directory and file.
 */
function lockHolderText(holder: LockHolder | undefined, dataDir: string | undefined, lockPath: string | undefined, t: T): Record<string, unknown> {
  const unknown = t('lockedUnknown')
  return {
    pid: holder?.pid ?? unknown,
    started: holder?.startedAt === undefined ? unknown : new Date(holder.startedAt).toLocaleString([], {
      month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit',
    }),
    dataDir: holder?.dataDir ?? dataDir ?? unknown,
    lock: lockPath ?? unknown,
  }
}

/** #1020: the memory entries a reply used — a small badge that opens to their titles. */
function MemoryBadge({ items, t }: { items: readonly ChannelMemory[]; t: T }) {
  const [open, setOpen] = useState(false)
  return (
    <div className={css.memory}>
      <button type="button" className={css.memoryBadge} aria-expanded={open} onClick={() => { setOpen(!open) }}>
        <span aria-hidden="true">◇</span> {t('memoryBadge', { count: items.length })}
      </button>
      {open && (
        <ul className={css.memoryList} aria-label={t('memoryList')}>
          {items.map(item => (
            <li key={item.id} className={css.memoryItem}>
              <span className={css.memoryTitle}>{item.title || t('memoryMoved')}</span>
              <span className={css.memoryPage}>{item.page} #{item.ref}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

/** #148: inline editor state for one of your own messages. */
interface OwnActions {
  editing: string | undefined
  /** Another own message is being edited; that row's textarea owns focus. */
  editingOther: boolean
  onStartEdit: () => void
  onEditChange: (text: string) => void
  onEditSave: () => void
  onEditCancel: () => void
  onWithdraw: () => void
}


// 体检 #9: a touch press this long opens the message tools (common long-press length on phones).
const LONG_PRESS_MS = 450

/** #3118: a message taller than this folds to MESSAGE_FOLD_CLAMP px with a 展开全文 button. */
const MESSAGE_FOLD_AFTER = 400

function MessageRow({ message, member, members, quoteAuthor, t, onConfigure, avatarOpen = false, onAvatar, onMention, onReview, onDecide, onReply, onTask, onRetry, retrying, tasks, focused, cardView, onCardView, own, grouped, enter, queuedFor, taskCardShown = true, toolsOpen = false, onLongPress, chatRoom = false, runFailure, onShowRun }: {
  message: ChannelMessage
  quoteAuthor?: string
  /** #1884: this row is the newest reply of a run that had failed steps. */
  runFailure?: RunFailure
  onShowRun?: (cardId: number) => void
  /** #1588: a chat channel (not a workspace, not a DM): a running card there shows only its latest steps. */
  chatRoom?: boolean
  /** 体检 #8: a task record shows its card only when no earlier row of this task already does. */
  taskCardShown?: boolean
  /** 体检 #9: on touch screens the tools show only after a long press on this row. */
  toolsOpen?: boolean
  onLongPress?: () => void
  grouped: boolean
  /** Stagger slot when this row arrived live (#115); undefined for history. */
  enter: number | undefined
  cardView: CardView
  onCardView: (view: CardView, from: HTMLElement) => void
  own: OwnActions | undefined
  tasks: readonly ChannelTask[]
  focused: boolean
  member: ChannelMember | undefined
  members?: readonly ChannelMember[]
  t: T
  onConfigure?: () => void
  /** User 12-11: this row's avatar has the member card open. */
  avatarOpen?: boolean
  /** User 12-11 (「类似discord」): the avatar opens the member card next to it. */
  onAvatar: (anchor: HTMLElement) => void
  onMention: (member: ChannelMember) => boolean
  /** #1023 收下 on a delivered web page. */
  onReview?: (id: number, verdict: 'done' | 'rework', note?: string) => Promise<void>
  onDecide: ChannelActions['decidePermission']
  onReply: (message: ChannelMessage) => void
  /** #1016 转任务; undefined hides the button (no primary role or no endpoint). */
  onTask: ((message: ChannelMessage) => Promise<void>) | undefined
  onRetry: (messageId: number) => void
  retrying: boolean
  /** #1020: names of the members this own message waits for (queued behind their turn); undefined when it does not wait. */
  queuedFor?: readonly string[]
}) {
  const collabUrl = useCollabUrl()
  const labels = useMemo(() => ({ code: { copyLabel: t('copyCode'), copiedLabel: t('copiedCode') }, footnotes: t('footnotes') }), [t])
  const card = parseCard(message)
  const role = cardRole(card)
  // Parse once per text change: MessageRow re-renders on every composer keystroke.
  // #1616: notices and hand-backs read shorter on the page (notice-tidy.ts); the stored text is unchanged.
  const notice = message.author_kind === 'system' && (role === 'none' || role === 'task')
  const handBack = card === undefined && message.author_kind !== 'system' && message.author_kind !== 'user' && hasExitMark(message.text)
  const tidy = notice ? tidyNotice(message.text) : handBack ? tidyNotice(withoutExitMark(message.text)) : undefined
  const shown = tidy !== undefined ? tidy.text
    : typeof card?.brief === 'string' && cardView === 'brief' ? (role === 'progress' ? compactBrief(card.brief) : card.brief) : message.text
  const detailMarkdown = useMemo(() => (tidy?.detail === undefined ? '' : softBreaksToHard(tidy.detail.body)), [tidy?.detail?.body])
  const markdown = useMemo(() => softBreaksToHard(shown), [shown])
  // #3118: a tall bubble no longer pushes every earlier message off screen; it clamps
  // to a few lines with a 展开全文 button. scrollHeight keeps the full height even
  // while clamped, so re-measuring after a text edit still works.
  const textEl = useRef<HTMLElement | null>(null)
  const measureText = useCallback((el: HTMLElement | null): void => { textEl.current = el }, [])
  const [foldable, setFoldable] = useState(false)
  const [textExpanded, setTextExpanded] = useState(false)
  // A reply that streams in (its text grows while the row is on the page) stays open: the newest
  // lines are at its bottom, and folding it under the reader would hide them.
  const firstText = useRef<string | undefined>(message.text)
  useLayoutEffect(() => {
    const el = textEl.current
    setFoldable(el !== null && el.scrollHeight > MESSAGE_FOLD_AFTER)
    if (firstText.current !== undefined && firstText.current !== message.text) {
      firstText.current = undefined
      setTextExpanded(true)
    }
  }, [markdown])
  // #1588 (user 11-13「界面也是一团乱的」): work belongs in a workspace, so a run in a chat channel shows
  // its latest CHAT_RUN_STEPS steps and a count; the whole run stays visible in a workspace.
  // #1598: only while it runs, in the brief view; a finished card and the 「详细」 view list every step.
  const foldSteps = chatRoom && card?.state === 'running' && cardView === 'brief'
  const stepLines = role === 'progress' ? shown.slice(shown.indexOf('\n') + 1).split('\n') : []
  const steps = foldSteps && stepLines.length > CHAT_RUN_STEPS
    ? [t('stepsFolded', { total: String(stepLines.length) }), ...stepLines.slice(-CHAT_RUN_STEPS)].join('\n')
    : stepLines.join('\n')
  const stepsMarkdown = useMemo(() => (steps === '' ? '' : softBreaksToHard(steps)), [steps])
  const fullTime = new Date(message.created_at * 1000).toLocaleString()
  const editButtonRef = useRef<HTMLButtonElement>(null)
  // #1016 message tools: a short confirmation on the button that was used.
  const [toolNote, setToolNote] = useState<{ tool: 'copy' | 'task'; text: string } | undefined>(undefined)
  const noteTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  useEffect(() => () => { clearTimeout(noteTimer.current) }, [])
  // #235 返工：日志（.log）是滚动容器，提示浮在工具条上方时，行贴着日志上沿就会被裁掉，行在正上沿时整条不可见。
  // 默认仍在上面（贴底更常遇到），只在实测上方放不下时翻到工具条下方。
  const noteRef = useRef<HTMLSpanElement>(null)
  const [noteBelow, setNoteBelow] = useState(false)
  const showNote = (next: { tool: 'copy' | 'task'; text: string }): void => {
    clearTimeout(noteTimer.current)
    setNoteBelow(false)
    setToolNote(next)
  }
  useLayoutEffect(() => {
    if (toolNote === undefined || noteBelow) return
    const el = noteRef.current
    if (el === null) return
    // 裁切边是最近的可滚动祖先的 padding 盒上沿（overflow 在边框内侧裁）。
    let clip: HTMLElement | undefined
    for (let node = el.parentElement; node !== null; node = node.parentElement) {
      const overflowY = getComputedStyle(node).overflowY
      if (overflowY === 'auto' || overflowY === 'scroll') { clip = node; break }
    }
    if (clip === undefined) return
    if (el.getBoundingClientRect().top < clip.getBoundingClientRect().top + clip.clientTop) setNoteBelow(true)
  }, [toolNote, noteBelow])
  const note = (tool: 'copy' | 'task', text: string): void => {
    showNote({ tool, text })
    noteTimer.current = setTimeout(() => { setToolNote(undefined) }, 2000)
  }
  const copy = (): void => {
    const done = (): void => { note('copy', t('toolCopied')) }
    void copyText(message.text).then(ok => { if (ok) done(); else note('copy', t('toolCopyFailed')) })
  }
  const toTask = (): void => {
    if (onTask === undefined || toolNote?.tool === 'task') return
    setToolNote({ tool: 'task', text: t('toolTasking') })
    setNoteBelow(false)
    onTask(message).then(() => { note('task', t('toolTasked')) }, (error: unknown) => {
      note('task', t('toolTaskFailed', { message: error instanceof Error ? error.message : String(error) }))
    })
  }
  const press = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  useEffect(() => () => { clearTimeout(press.current) }, [])
  const startPress = (): void => {
    clearTimeout(press.current)
    if (onLongPress !== undefined) press.current = setTimeout(onLongPress, LONG_PRESS_MS)
  }
  const endPress = (): void => { clearTimeout(press.current) }
  const wasEditing = useRef(false)
  const isEditing = own?.editing !== undefined
  useEffect(() => {
    // The edit button is recreated after save/cancel; the old DOM node is detached.
    // Switching the edit to another row must not pull focus back here (PR934 F2).
    if (wasEditing.current && !isEditing && own?.editingOther !== true) editButtonRef.current?.focus()
    wasEditing.current = isEditing
  }, [isEditing, own?.editingOther])

  // #1540: a model error reads as one Chinese line; the provider's own words stay folded under it.
  const rawError = typeof card?.detail === 'string' && card.detail !== '' && (
    <details className={css.cardDetail}>
      <summary>{t('rawError')}</summary>
      <pre>{card.detail}</pre>
    </details>
  )
  const retryButtons = (role === 'failure' || card?.state === 'failed') && card !== undefined && (
    <div className={css.cardButtons}>
      {card.state !== 'retried' && (
        <button type="button" className={css.secondaryButton} disabled={retrying} aria-busy={retrying || undefined} onClick={() => onRetry(message.id)}>
          {retrying && <span className="bh-spinner" aria-hidden="true" />}
          {retrying ? t('retrying') : t('retry')}
        </button>
      )}
      {card.action === 'configure-model' && onConfigure !== undefined && (
        <button type="button" className={css.secondaryButton} onClick={onConfigure}>
          {t('configureModel')}
        </button>
      )}
    </div>
  )

  // #115: a row that arrived live rises in once (yours from the composer); history never animates.
  // #2186 审稿 10: a friend the owner invited is also author_kind 'user'; only the owner's own rows are "mine".
  const mine = fromOwner(message)
  const authorName = message.author_kind === 'role' && member?.kind !== 'human' ? member?.name ?? message.name : message.name
  const enterClass = enter === undefined ? '' : mine ? css.enterOwn : css.enter
  const enterStyle = enter ? { animationDelay: `${enter * ENTER_STAGGER_MS}ms` } : undefined

  // #113: a system notice (task reminders, joins) is a centered divider, not a member speaking;
  // a member failure posted by the system is an inline error bar with its retry right there.
  if (notice) {
    // #1616 返工（用户「两份汇报块之间空了一大片」）：整条只剩写给主角色的验收提示时，页面上不留空行。
    if (tidy?.detail === undefined && shown.trim() === '' && !(card?.kind === 'task' && taskCardShown)) return null
    return (
      <div className={[css.systemRecord, enterClass, focused ? css.focused : ''].filter(Boolean).join(' ')} style={enterStyle} data-message-id={message.id} role="note">
        {/* #1616: a notice is a quiet left-aligned line in the text column with its time, not a centered
            divider (Fable #34–36: two short rules hung beside wrapped lines); a multi-line one (a
            workspace's 📬 report) is a block, a 📬 细节 post folds under one line. */}
        {tidy?.detail !== undefined
          ? (
              <details className={`${css.systemLine} ${css.systemBlock} ${css.systemDetail}`}>
                <summary className={css.systemText} title={fullTime}>{tidy.detail.summary}</summary>
                <div className={css.systemText}><HighlightedMarkdown text={detailMarkdown} labels={labels} members={members} onMention={onMention} inline /></div>
              </details>
            )
          : (
              // #1616 返工：只有 📬 汇报是带框的块；多行的【交接】等通知仍是灰色小字，不再像一段挂在上一位成员名下的气泡。
              <div className={markdown.includes('\n') && markdown.trimStart().startsWith('📬') ? `${css.systemLine} ${css.systemBlock}` : css.systemLine}>
                <span className={css.systemText} title={fullTime}><HighlightedMarkdown text={markdown} labels={labels} members={members} onMention={onMention} inline /></span>
                <time className={css.systemTime} dateTime={new Date(message.created_at * 1000).toISOString()}>{clockOf(message.created_at)}</time>
              </div>
            )}
        {/* A task record keeps its live card, centered under the line. */}
        {card?.kind === 'task' && typeof card.task_id === 'number' && taskCardShown && <div className={`${css.card} ${css.taskRecord}`}><TaskCard taskId={card.task_id} tasks={tasks} t={t} /></div>}
      </div>
    )
  }
  if (message.author_kind === 'system' && role === 'failure') {
    return (
      <div className={[css.errorBar, enterClass, focused ? css.focused : ''].filter(Boolean).join(' ')} style={enterStyle} data-message-id={message.id} data-state={card?.state} role="alert">
        <span className={css.errorIcon} aria-hidden>!</span>
        <HighlightedMarkdown text={markdown} labels={labels} members={members} className={css.errorText} onMention={onMention} />
        {rawError}
        {retryButtons}
      </div>
    )
  }

  const classes = [
    css.message, grouped ? css.grouped : '', mine ? css.own : '', focused ? css.focused : '',
    enterClass, enter !== undefined && !mine ? css.enterGlow : '',
  ].filter(Boolean).join(' ')
  // A task opened from this message (an @ dispatch, a handoff) shows its card here: the server posts
  // no 派活 record beside it (dsh/collab/tasks.mjs assign). A task record carries its own card, and a
  // sub-task anchored here too is a row of its parent's card.
  const anchored = card?.kind === 'task' ? [] : tasks.filter(task => task.assign_msg_id === message.id)
  const anchoredIds = new Set(anchored.map(task => task.id))
  const taskCards = anchored.filter(task => task.parent_task === null || !anchoredIds.has(task.parent_task))
  const progressLines = role === 'progress' ? shown.split('\n') : []
  // #1023: a hand-back that delivers a web page shows the page itself.
  const deliveredFor = deliveredTasks(message, tasks)
  const deliveredPage = deliveredFor.length > 0 ? deliverableOf(message, collabUrl) : undefined
  const delivered = deliveredPage === undefined ? undefined
    : { page: deliveredPage, task: deliveredFor.find(task => task.status === 'returned') ?? deliveredFor[0] }

  // A finished run in the brief view folds to its summary line; running or detailed shows the steps.
  const progressFolded = role === 'progress' && cardView === 'brief' && card?.state === 'completed'
  const chips = role === 'progress' ? chipsOf(card) : undefined
  const failedSteps = chips?.filter(chip => chip.state === 'failed').length ?? 0
  const progressNarrations = role === 'progress' && chips !== undefined ? progressNarrationsOf(message.text, chips) : []
  // System notices and progress cards are not conversation turns, so they take no reply.
  // #1016: hover toolbar — copy the Markdown, reply with a quote, put the message on the task board.
  const tools = message.author_kind !== 'system' && card === undefined
    ? (
        <span className={css.msgTools} data-message-tools>
          {toolNote !== undefined && <span ref={noteRef} className={`${css.msgToolNote} ${noteBelow ? css.msgToolNoteBelow : ''}`} data-note-below={noteBelow ? '' : undefined} role="status">{toolNote.text}</span>}
          {/* #1017: icons with a label 80 ms after hover (data-tip); aria-label keeps the name for readers. */}
          {message.text !== '' && <button type="button" className={css.msgTool} data-tip={t('toolCopy')} data-bh-copied={toolNote?.tool === 'copy' && toolNote.text === t('toolCopied') ? 'true' : undefined} aria-label={t('toolCopy')} onClick={copy}>
            {toolNote?.tool === 'copy' && toolNote.text === t('toolCopied') ? (
              <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M5 13l4 4L19 7" /></svg>
            ) : (
              <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><rect x="9" y="9" width="11" height="11" rx="2" /><path d="M5 15V6a2 2 0 0 1 2-2h8" /></svg>
            )}
          </button>}
          <button type="button" className={`${css.msgTool} ${css.replyButton}`} data-tip={t('reply')} aria-label={t('reply')} onClick={() => { onReply(message) }}>
            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M9 14 4 9l5-5" /><path d="M4 9h10a6 6 0 0 1 6 6v5" /></svg>
          </button>
          {onTask !== undefined && message.text.trim() !== '' && <button type="button" className={css.msgTool} data-tip={t('toolTaskHint')} aria-label={t('toolTask')} disabled={toolNote?.tool === 'task' && toolNote.text === t('toolTasking')} onClick={toTask}>
            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><rect x="4" y="4" width="16" height="16" rx="2" /><path d="m8.5 12 2.5 2.5 4.5-5" /></svg>
          </button>}
        </span>
      )
    : undefined
  // #235: the toolbar sits beside the message's own bubble (text, or attachments when there is no text), not at the row's edge.
  const toolsBesideBubble = tools !== undefined && own?.editing === undefined && (message.text !== '' || (message.attachments?.length ?? 0) > 0)
  return (
    <div className={classes} data-message-id={message.id} data-queued={queuedFor !== undefined || undefined} data-tools-open={toolsOpen || undefined} style={enterStyle}
      onTouchStart={startPress} onTouchEnd={endPress} onTouchMove={endPress} onTouchCancel={endPress}
      onContextMenu={(event) => {
        // Android turns a long press into contextmenu; on touch screens it opens the tools instead.
        if (onLongPress === undefined || typeof window.matchMedia !== 'function' || !window.matchMedia('(hover: none)').matches) return
        event.preventDefault()
        onLongPress()
      }}>
      {grouped
        ? <time className={css.gutterTime} title={fullTime} dateTime={new Date(message.created_at * 1000).toISOString()}>{clockOf(message.created_at)}</time>
        : member === undefined || message.author_kind === 'system'
        ? <Avatar id={message.author} name={authorName} avatar={member?.avatar} avatarVersion={member?.avatarVersion} {...memberLook(member)} />
        : (
            // User 12-11 (「类似discord」): the avatar opens the member card beside it; a right click mentions.
            <span className={css.avatarAnchor}>
              <button type="button" className={css.avatarButton} aria-label={t('memberPanelOpen', { name: member.name })} title={t('memberPanelOpen', { name: member.name })} aria-haspopup="dialog" aria-expanded={avatarOpen} onClick={(event) => { onAvatar(event.currentTarget) }}
                onContextMenu={(event) => { if (onMention(member)) event.preventDefault() }}>
                <Avatar id={member.id} name={authorName} avatar={member.avatar} avatarVersion={member.avatarVersion} {...memberLook(member)} />
              </button>
            </span>
          )}
      <div className={css.messageBody}>
        {message.reply_to !== undefined && <Quote quote={message.reply_to} authorName={quoteAuthor} t={t} members={members} onMention={onMention} />}
        <div className={grouped ? `${css.messageHead} ${css.messageHeadGrouped}` : css.messageHead}>
          {!grouped && <span className={css.author}>{authorName}</span>}
          {!grouped && <time className={css.time} title={fullTime} dateTime={new Date(message.created_at * 1000).toISOString()}>{clockOf(message.created_at)}</time>}
          {message.edited_at !== undefined && <span className={css.edited} title={new Date(message.edited_at * 1000).toLocaleString()}>{t('messageEdited')}</span>}
          {queuedFor !== undefined && <span className={css.queuedTag} title={t('queuedFor', { names: queuedFor.join('、') })}>{t('queuedTag')}</span>}
          {own !== undefined && own.editing === undefined && (
            <span className={css.ownActions}>
              <button ref={editButtonRef} type="button" className={css.linkButton} onClick={own.onStartEdit}>{t('messageEdit')}</button>
              <button type="button" className={css.linkButton} onClick={own.onWithdraw}>{t('messageWithdraw')}</button>
            </span>
          )}
        </div>
        {own?.editing !== undefined
          ? (
              <div className={css.editBox}>
                <textarea
                  className={css.editInput}
                  value={own.editing}
                  aria-label={t('messageEdit')}
                  autoFocus
                  onChange={(event) => { own.onEditChange(event.target.value) }}
                  onKeyDown={(event) => {
                    if (event.key === 'Escape') { event.preventDefault(); own.onEditCancel() }
                    else if (event.key === 'Enter' && !event.shiftKey && !isImeEnter(event)) { event.preventDefault(); own.onEditSave() }
                  }}
                />
                <div className={css.editBar}>
                  <span className={css.time}>{t('messageEditHint')}</span>
                  <button type="button" className={css.secondaryButton} onClick={own.onEditCancel}>{t('messageCancel')}</button>
                  <button type="button" className={css.primaryButton} disabled={!own.editing.trim()} onClick={own.onEditSave}>{t('messageSave')}</button>
                </div>
              </div>
            )
          : card === undefined
          ? <>{message.text !== ''
                ? <div className={css.bubbleLine}><HighlightedMarkdown text={markdown} labels={labels} members={members} className={foldable && !textExpanded ? `${css.text} ${css.textFolded}` : css.text} measureRef={measureText} onMention={onMention} />{toolsBesideBubble && tools}</div>
                : toolsBesideBubble && <div className={css.bubbleLine}><AttachmentList attachments={message.attachments} t={t} />{tools}</div>}
              {foldable && message.text !== '' && (
                <button type="button" className={css.foldToggle} aria-expanded={textExpanded} onClick={() => { setTextExpanded(previous => !previous) }}>
                  {t(textExpanded ? 'messageFoldLess' : 'messageFoldMore')}
                </button>
              )}
              {(message.text !== '' || !toolsBesideBubble) && <AttachmentList attachments={message.attachments} t={t} />}
              {delivered !== undefined && <DeliveryPreview page={delivered.page} task={delivered.task} t={t} onReview={onReview} onRevise={() => { onReply(message) }} />}
              {runFailure !== undefined && (
                <button type="button" className={css.runFailedNote} title={t('runFailedOpen')} onClick={() => { onShowRun?.(runFailure.cardId) }}>
                  {t('runFailedHere', { count: String(runFailure.steps.length), step: failedStepLine(runFailure.steps[0]!, t) })}
                </button>
              )}</>
          : role === 'progress'
          ? (
              // #113: the run is a slim strip under the reply — spinner, step and time — that folds
              // to a summary once done; 简略/详细 stays as the strip's own switch.
              <div className={css.runStrip} data-state={card.state ?? 'running'}>
                <div className={css.runHead}>
                  <span className={css.runIcon} aria-hidden />
                  {/* #1616: the author's name is right above; the strip says only how the run went. */}
                  <span className={css.runTitle}>{runTitle(card.title, message.name)}</span>
                  <span className={css.runSummary}>{progressLines[0]}</span>
                  {failedSteps > 0 && card.state !== 'running' && <span className={css.runFailed}>{t('runFailedSteps', { count: String(failedSteps) })}</span>}
                  {/* #2797: every progress card has the switch; 详细 opens every step of a card with chips. */}
                  {(typeof card.brief === 'string' || chips !== undefined) && (
                    <div className={css.cardViews} role="group" aria-label={t('cardView')}>
                      {(['brief', 'detail'] as const).map(view => (
                        <button key={view} type="button" className={css.cardViewButton} aria-pressed={cardView === view} onClick={(event) => { onCardView(view, event.currentTarget) }}>
                          {t(view === 'detail' ? 'cardViewDetail' : 'cardViewBrief')}
                        </button>
                      ))}
                    </div>
                  )}
                </div>
                {progressNarrations.length > 0 && (
                  <div className={css.runNarration} data-state={card.state ?? 'running'}>
                    {(card.state === 'running' ? progressNarrations.slice(-2) : progressNarrations.slice(-1)).map((line, i) => (
                      <div key={i} className={css.runNarrationLine} title={line}>{line}</div>
                    ))}
                  </div>
                )}
                {/* #125: the brief view shows step chips when the card carries them; older cards keep the lines. */}
                {chips !== undefined
                  ? cardView === 'detail' ? <StepList chips={chips} runState={card.state} t={t} /> : <StepChips chips={chips} runState={card.state} t={t} latest={foldSteps ? CHAT_RUN_STEPS : undefined} />
                  : !progressFolded && progressLines.length > 1 && (
                      <HighlightedMarkdown text={stepsMarkdown} labels={labels} members={members} className={`${css.text} ${css.runSteps}`} dataCardText onMention={onMention} />
                    )}
                {retryButtons}
              </div>
            )
          : role === 'permission' || card.kind === 'question'
          ? (
              // Pending requests are not rows (visibleMessages): this is the decided one, with its outcome.
              <PermissionCard messageId={message.id} name={authorName} text={message.text} card={card as PermissionCardData} t={t} onDecide={onDecide}
                fallback={<HighlightedMarkdown text={markdown} labels={labels} members={members} className={css.text} onMention={onMention} />} />
            )
          : (
              <div className={css.card} data-state={card.state} data-role={role}>
                {card.title !== undefined && (
                  <div className={css.cardHead}>
                    <div className={css.cardTitle}>{card.title}</div>
                  </div>
                )}
                <HighlightedMarkdown text={markdown} labels={labels} members={members} className={css.text} onMention={onMention} />
                {rawError}
                {retryButtons}
                {card.kind === 'task' && typeof card.task_id === 'number' && <TaskCard taskId={card.task_id} tasks={tasks} t={t} />}
              </div>
            )}
        {taskCards.map(task => <div key={task.id} className={`${css.card} ${css.taskAnchor}`} data-anchored-task={task.id}><TaskCard taskId={task.id} tasks={tasks} t={t} /></div>)}
        {message.memories !== undefined && message.memories.length > 0 && <MemoryBadge items={message.memories} t={t} />}
      </div>
      {/* #235: no bubble to sit beside (editing, or nothing to show) — keep the row-edge toolbar. */}
      {tools !== undefined && !toolsBesideBubble && tools}
    </div>
  )
}

/** #1616: 「小橙 · 已完成」 under 小橙's own name reads 「已完成」; another author's card keeps its title. */
export function runTitle(title: unknown, author: string): string {
  const text = typeof title === 'string' ? title : ''
  const prefix = `${author} · `
  return author !== '' && text.startsWith(prefix) ? text.slice(prefix.length) : text
}

/** One pending permission request in the tray above the composer (#113). */
function PermTrayItem({ message, author, members, onMention, t, onDecide }: { message: ChannelMessage; author: ChannelMember | undefined; members?: readonly ChannelMember[]; onMention?: (member: ChannelMember) => void; t: T; onDecide: ChannelActions['decidePermission'] }) {
  const name = message.author_kind === 'role' && author?.kind !== 'human' ? author?.name ?? message.name : message.name
  const labels = useMemo(() => ({ code: { copyLabel: t('copyCode'), copiedLabel: t('copiedCode') }, footnotes: t('footnotes') }), [t])
  const markdown = useMemo(() => softBreaksToHard(message.text), [message.text])
  const card = useMemo(() => parseCard(message), [message])
  return (
    <div className={css.permTrayItem} data-message-id={message.id}>
      <PermissionCard messageId={message.id} name={name} text={message.text} card={card as PermissionCardData} t={t} onDecide={onDecide}
        avatar={<Avatar id={message.author} name={name} avatar={author?.avatar} avatarVersion={author?.avatarVersion} {...memberLook(author)} small />}
        fallback={<HighlightedMarkdown text={markdown} labels={labels} members={members} className={css.text} onMention={onMention} />} />
    </div>
  )
}

/**
 * #1017: an owner's bot command (`@橘 /model x`, `/stop all`) as one thin line — who it went to,
 * the command, and the bot's answer folded in (first line; click for all of it).
 */
function CommandRow({ message, target, command, answer, t }: {
  message: ChannelMessage
  target: string | undefined
  command: string
  answer: ChannelMessage | undefined
  t: T
}) {
  const [open, setOpen] = useState(false)
  const failed = answer !== undefined && answerFailed(answer.text)
  const first = answer?.text.split('\n').map(x => x.trim()).find(Boolean) ?? ''
  const more = answer !== undefined && answer.text.trim() !== first
  return (
    <div className={css.cmdLine} data-message-id={message.id} data-failed={failed} title={new Date(message.created_at * 1000).toLocaleString()}>
      <span>{target === undefined ? t('cmdToAll') : t('cmdTo', { name: target })}</span>
      <code>{command}</code>
      <span aria-hidden="true">·</span>
      {answer === undefined
        ? <span>{t('cmdSent')}</span>
        : more
          ? <button type="button" className={css.cmdResult} aria-expanded={open} onClick={() => { setOpen(!open) }}>{open ? answer.text : first}</button>
          : <span className={css.cmdResult}>{first}</span>}
    </div>
  )
}

// User 12-11 (「成员栏…压缩一下」): a row is an avatar, the name and a presence dot. A click opens the
// member card beside the row; a right click mentions the member (as in Discord).
function MemberGroup({ title, members, busy, leadId, openId, onPick, onOpen, t }: {
  title: string
  members: readonly ChannelMember[]
  busy: ReadonlySet<string>
  leadId?: string | null
  /** The member whose card was opened from this list. */
  openId?: string
  onPick: (member: ChannelMember) => void
  onOpen: (member: ChannelMember, anchor: HTMLElement) => void
  t: T
}) {
  if (members.length === 0) return null
  return (
    <>
      <h3 className={css.groupTitle}>{title}</h3>
      {members.map(m => {
        const status = m.error ? 'error' : m.login ? 'login' : busy.has(m.id) ? 'busy' : m.online ? 'online' : 'offline'
        const statusText = m.error ? t('memberFailed') : m.login ? t('needsLogin') : busy.has(m.id) ? t('working') : m.online ? t('online') : t('offline')
        return (
          <div key={m.id} className={`${css.memberRow} ${m.error ? css.memberFailed : m.online ? '' : css.offline}`}>
            <button
              type="button"
              className={css.member}
              aria-label={t('memberPanelOpen', { name: m.name })}
              aria-haspopup="dialog"
              aria-expanded={openId === m.id}
              title={`${m.name} · ${statusText}`}
              onClick={(event) => { onOpen(m, event.currentTarget) }}
              onContextMenu={(event) => { event.preventDefault(); onPick(m) }}
            >
              <span className={css.memberAvatar}>
                <Avatar id={m.id} name={m.name} avatar={m.avatar} avatarVersion={m.avatarVersion} {...memberLook(m)} small />
                <span className={css.presence} data-status={status} />
              </span>
              <span className={css.memberText}>
                <span className={css.memberName}>{m.name}</span>
              </span>
              {m.id === leadId && <span className={css.memberLead} title={t('leadPinned')} aria-hidden>★</span>}
              {status !== 'online' && <span className={css.memberState} data-status={status} aria-hidden>{statusText}</span>}
            </button>
          </div>
        )
      })}
    </>
  )
}

/** A member whose avatar and persona the owner can change here (UI-created DSH members). */
function canEdit(member: ChannelMember): boolean {
  return member.kind === 'dsh' && member.editable === true
}

/**
 * Render the channels panel.
 * @param props - framework, injected, and locale shares.
 * @returns the three-column channel view.
 */
export function ChannelsPage({ useChannels, selectRoom, send, uploadAttachment, reviewTask, dispatchTask, openDm, closeDm, deleteWorkspace, createRoom, renameRoom, listModels, listClis, listPersonas, addMember, updateMember, removeMember, setLead, setWorkspacePath, roomFolders, setRoomFolders, setRoomAccess, pickFolder, listFolders, recentFolders, renewRoom, setDispatchMode, setMaxRelay, decidePermission, retryMessage, editMessage, withdrawMessage, loadOlder, loadNewer, keepLatest, showLatest, openModelSettings, listAccounts, selectAccount, addAccount, memberQuota, memberHeartbeat, setMemberHeartbeat, decideJoin, inboxCount, guide, onSelectDesktopPage, t }: ChannelsPageProps) {
  const scheme = useScheme()
  const state = useChannels(snapshot => snapshot)
  // #3062: the owner's earlier uploads for the member dialog's avatar picker (a friend's page has none).
  const pageCollabUrl = useCollabUrl()
  const listUploads = useMemo(() => () => listUploadedAvatars(pageCollabUrl), [pageCollabUrl])
  // #148: the own message being edited, and the last edit/withdraw outcome to show.
  const [editing, setEditing] = useState<{ id: number; text: string } | undefined>(undefined)
  const [ownNotice, setOwnNotice] = useState<string | undefined>(undefined)
  // An edit started with ↑ in the composer returns there when it ends; one started from a
  // message's edit button returns to that button (PR934 F2, MessageRow).
  const editFromComposer = useRef(false)
  const [drafts, setDrafts] = useState<Record<number, string>>({})
  const [errors, setErrors] = useState<Record<number, string | undefined>>({})
  const [sending, setSending] = useState<Record<number, boolean>>({})
  // Per room: the message the next send replies to.
  const [replies, setReplies] = useState<Record<number, ChannelMessage | undefined>>({})
  // #197: files waiting to go out with the next send, each streaming up on its own with a
  // progress bar; the message names the ids the service returned (no base64 in the JSON).
  const [pendingFiles, setPendingFiles] = useState<Record<number, readonly PendingFile[]>>({})
  const pendingRef = useRef(pendingFiles)
  // Upload promises may settle before React renders their state update. Keep the current
  // queue synchronous so submit observes the completed file or error in that same turn.
  const updateFiles = (update: (current: typeof pendingFiles) => typeof pendingFiles): void => {
    pendingRef.current = update(pendingRef.current)
    setPendingFiles(pendingRef.current)
  }
  // One promise per file still on its way up, so a send waits for them instead of racing.
  const uploading = useRef(new Map<string, { done: Promise<void>; controller: AbortController }>())
  const patchFile = (roomId: number, key: string, change: (file: PendingFile) => PendingFile): void => {
    updateFiles(previous => ({
      ...previous,
      [roomId]: (previous[roomId] ?? []).map(file => (file.key === key ? change(file) : file)),
    }))
  }
  const limit = state.maxUploadBytes ?? DEFAULT_MAX_UPLOAD_BYTES
  /** #1445: the character cap the store enforces, read back from /state (MAX_TEXT there). */
  const textLimit = state.maxTextChars ?? DEFAULT_MAX_TEXT_CHARS
  /** #1445: a failure worded in the panel's language, quoting the caps this panel knows about. */
  const failure = (error: unknown, place: ErrorPlace = 'other', typed = ''): string =>
    errorText(error, t, place, typed, { textChars: textLimit })
  const attach = useComposerAttachments((picked) => {
    const roomId = state.roomId
    if (roomId === undefined) return
    const added: PendingFile[] = picked.map((file) => {
      // An image preview comes from the File itself, so no base64 copy is kept for it.
      const preview = previewOf(file)
      return {
        key: `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`,
        name: file.name || 'pasted',
        mime: file.type || 'application/octet-stream',
        size: file.size,
        progress: 0,
        ...(preview === undefined ? {} : { preview }),
        ...(uploadAttachment === undefined
          ? { error: t('uploadUnsupported') }
          : file.size > limit
            ? { error: t('attachmentTooLarge', { name: file.name || 'pasted', size: formatBytes(file.size), limit: formatBytes(limit) }) }
            : {}),
      }
    })
    updateFiles(previous => ({ ...previous, [roomId]: [...(previous[roomId] ?? []), ...added] }))
    picked.forEach((file, index) => {
      const entry = added[index] as PendingFile
      if (entry.error !== undefined || uploadAttachment === undefined) return
      const controller = new AbortController()
      const done = uploadAttachment(file, (sent, total) => {
        patchFile(roomId, entry.key, current => ({ ...current, progress: total === 0 ? 1 : Math.min(1, sent / total) }))
      }, controller.signal).then((attachment) => {
        patchFile(roomId, entry.key, current => ({ ...current, progress: 1, attachment }))
      }).catch((error: unknown) => {
        patchFile(roomId, entry.key, current => ({
          ...current,
          error: error instanceof UploadTooLarge
            ? t('attachmentTooLarge', { name: error.fileName, size: formatBytes(error.size), limit: formatBytes(error.limit) })
            : t('uploadFailed', { name: current.name, message: error instanceof Error ? error.message : String(error) }),
        }))
      }).finally(() => { uploading.current.delete(entry.key) })
      uploading.current.set(entry.key, { done, controller })
    })
  }, state.roomId === undefined || sending[state.roomId] === true)
  const removeFile = (roomId: number, key: string): void => {
    const gone = (pendingRef.current[roomId] ?? []).find(file => file.key === key)
    if (gone?.preview !== undefined) URL.revokeObjectURL(gone.preview)
    uploading.current.get(key)?.controller.abort()
    uploading.current.delete(key)
    updateFiles(previous => ({ ...previous, [roomId]: (previous[roomId] ?? []).filter(file => file.key !== key) }))
  }
  useEffect(() => () => {
    for (const job of uploading.current.values()) job.controller.abort()
    for (const room of Object.values(pendingRef.current)) {
      for (const file of room) if (file.preview !== undefined) URL.revokeObjectURL(file.preview)
    }
  }, [])
  const pendingRooms = useRef(new Set<number>())
  const draft = state.roomId === undefined ? '' : drafts[state.roomId] ?? ''
  const sendError = state.roomId === undefined ? undefined : errors[state.roomId]
  const replying = state.roomId === undefined ? undefined : replies[state.roomId]
  // The cached window can lose a row during paging without the message being deleted.
  const firstLoaded = state.messages[0]
  const lastLoaded = state.messages.at(-1)
  const replyDeleted = replying !== undefined && firstLoaded !== undefined && lastLoaded !== undefined
    && (!state.hasMoreOlder || replying.id >= firstLoaded.id)
    && (!state.hasMoreNewer || replying.id <= lastLoaded.id)
    && !state.messages.some(m => m.id === replying.id)
  const logRef = useRef<HTMLDivElement>(null)
  const stickRef = useRef(true)
  // #115 reading position: whether the reader is at the bottom, where unread rows
  // start (and whether the reader already reached them), and an older page in flight.
  const [atBottom, setAtBottom] = useState(true)
  const [unread, setUnread] = useState<{ roomId: number; fromId: number; seen: boolean } | undefined>(undefined)
  const [loadingOlder, setLoadingOlder] = useState(false)
  const olderAnchor = useRef<{ height: number; top: number } | undefined>(undefined)
  // #1030: a page that also drops rows at the far end keeps the row in view where it was.
  const rowAnchor = useRef<{ id: string; offset: number } | undefined>(undefined)
  const live = useRef(createLiveTracker())
  // #115 withdraw with undo: the row hidden for a few seconds before the request goes out.
  const [pendingWithdraw, setPendingWithdraw] = useState<{ id: number; commit: () => void } | undefined>(undefined)
  const withdrawTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const pendingWithdrawRef = useRef(pendingWithdraw)
  pendingWithdrawRef.current = pendingWithdraw
  // Leaving the page carries out a pending withdrawal instead of dropping it.
  useEffect(() => () => {
    clearTimeout(withdrawTimer.current)
    pendingWithdrawRef.current?.commit()
  }, [])
  const inputRef = useRef<HTMLTextAreaElement>(null)
  const inputHighlightsRef = useRef<HTMLDivElement>(null)
  const [composing, setComposing] = useState(false)
  // The native textarea owns editing, selection and IME. Only its ink is mirrored.
  const syncInputHighlights = (): void => {
    const input = inputRef.current
    const highlights = inputHighlightsRef.current
    if (!input || !highlights) return
    // Exclude the native scrollbar without rounding fractional layout widths (clientWidth rounds).
    highlights.style.width = `${input.getBoundingClientRect().width - (input.offsetWidth - input.clientWidth)}px`
    highlights.scrollTop = input.scrollTop
    highlights.scrollLeft = input.scrollLeft
  }
  useLayoutEffect(() => {
    syncInputHighlights()
    const input = inputRef.current
    if (!input || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(syncInputHighlights)
    observer.observe(input)
    return () => observer.disconnect()
  }, [draft, state.roomId])
  // Caret offset in the draft; drives which `@query` (if any) is being typed.
  const [caret, setCaret] = useState(0)
  // `@` start index whose popup the user closed with Esc; a new `@` reopens.
  const [dismissedAt, setDismissedAt] = useState<number | undefined>(undefined)
  const [highlight, setHighlight] = useState(0)
  // Caret to restore after a programmatic edit, applied once the draft rendered.
  const pendingCaret = useRef<number | undefined>(undefined)
  const [adding, setAdding] = useState(false)
  const [drawer, setDrawer] = useState<'rooms' | 'members' | undefined>(undefined)
  const roomsDrawer = usePresence(drawer === 'rooms')
  const membersDrawer = usePresence(drawer === 'members')
  const roomsRef = useRef<HTMLElement>(null)
  const membersRef = useRef<HTMLElement>(null)
  const chatRef = useRef<HTMLElement>(null)
  const roomsToggleRef = useRef<HTMLButtonElement>(null)
  const membersToggleRef = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (drawer === undefined) return
    const surface = drawer === 'rooms' ? roomsRef.current : membersRef.current
    const opener = drawer === 'rooms' ? roomsToggleRef.current : membersToggleRef.current
    if (surface === null) return
    const background = [chatRef.current, drawer === 'rooms' ? membersRef.current : roomsRef.current]
      .filter((node): node is HTMLElement => node !== null)
    const previousInert = background.map(node => node.inert)
    background.forEach(node => { node.inert = true })
    const controls = (): HTMLElement[] => Array.from(surface.querySelectorAll<HTMLElement>(
      'button:not(:disabled), a[href], input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])',
    )).filter(node => node.tabIndex >= 0 && node.getClientRects().length > 0)
    ;(controls()[0] ?? surface).focus()
    const onKey = (event: globalThis.KeyboardEvent): void => {
      // A nested task/settings dialog owns its own focus cycle and Escape.
      const target = event.target as HTMLElement
      const nested = target.closest('[role="dialog"][aria-modal="true"]')
      if (nested !== null && nested !== surface) return
      if (event.key === 'Escape') {
        event.preventDefault()
        event.stopPropagation()
        setDrawer(undefined)
      } else if (event.key === 'Tab') {
        const items = controls()
        const first = items[0]
        const last = items[items.length - 1]
        if (!items.includes(document.activeElement as HTMLElement) ||
            (event.shiftKey ? document.activeElement === first : document.activeElement === last)) {
          event.preventDefault()
          ;(event.shiftKey ? last ?? surface : first ?? surface).focus()
        }
      }
    }
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('keydown', onKey)
      background.forEach((node, index) => { node.inert = previousInert[index] as boolean })
      opener?.focus()
    }
  }, [drawer])
  // Wide-window side columns hidden by the user (#124 & #2461: remember left channel tree collapse state).
  const ROOMS_COLLAPSED_KEY = 'bothouse-rooms-collapsed'
  const [roomsHidden, setRoomsHiddenState] = useState(() => {
    try { return globalThis.localStorage?.getItem(ROOMS_COLLAPSED_KEY) === '1' } catch { return false }
  })
  const setRoomsHidden = (next: boolean): void => {
    setRoomsHiddenState(next)
    try { globalThis.localStorage?.setItem(ROOMS_COLLAPSED_KEY, next ? '1' : '0') } catch { /* ignore */ }
  }
  // #3085 + 12-11: board and activity columns open and close independently; both are remembered.
  const [initialPanels] = useState(loadSidePanels)
  const [membersHidden, setMembersHiddenState] = useState(!initialPanels.members)
  const setMembersHidden = (hidden: boolean): void => {
    setMembersHiddenState(hidden)
    savePanel('members', !hidden)
  }
  // 12-11: dragged widths of the wide-screen side columns (px), applied as CSS vars on the page grid.
  const [columnWidths, setColumnWidths] = useState(loadColumnWidths)
  const pageRef = useRef<HTMLDivElement>(null)
  const resizeColumn = (column: ColumnId, width: number, done: boolean, floor?: number): void => {
    setColumnWidths(prev => {
      // Keep the chat at least 360px wide: a side column only grows into what the chat can spare.
      const page = pageRef.current?.getBoundingClientRect().width ?? 0
      const chat = pageRef.current?.querySelector<HTMLElement>(':scope > section')?.getBoundingClientRect().width ?? 0
      const spare = page > 0 && chat > 0 ? Math.max(0, chat - 360) : Infinity
      const next = width > prev[column] ? Math.min(width, prev[column] + spare) : width
      const clamped = clampWidth(column, next, floor)
      if (done) saveColumnWidth(column, clamped)
      return clamped === prev[column] ? prev : { ...prev, [column]: clamped }
    })
  }
  // User 12-11 (「还不如做成小弹唱窗 类似discord」): the member card open next to the avatar that was clicked.
  // `source` names the avatar that opened it (`msg-<id>`, `list-<id>`, `head-<id>`), so that avatar shows it open.
  // `member` is the one clicked, used when it is not in the member list (a departed author, a guest).
  const [popout, setPopout] = useState<{ readonly id: string; readonly anchor: HTMLElement | undefined; readonly placement: PopoutPlacement; readonly source: string; readonly member?: ChannelMember } | undefined>(undefined)
  // 12-11: the members' share of the right column under the board, and whether they are folded to one line.
  const [membersSplit, setMembersSplit] = useState(loadSplit)
  const [membersFolded, setMembersFoldedState] = useState(loadFolded)
  const setMembersFolded = (folded: boolean): void => {
    setMembersFoldedState(folded)
    saveStored(MEMBERS_FOLDED_KEY, folded ? '1' : '0')
  }
  const [lowQuotaIds, setLowQuotaIds] = useState<ReadonlySet<string>>(new Set())
  const [roomFilterOpen, setRoomFilterOpen] = useState(false)
  const [roomFilter, setRoomFilter] = useState('')
  const [workspacesExpanded, setWorkspacesExpanded] = useState(false)
  const [boardWanted, setBoardWantedState] = useState(initialPanels.board)
  const setBoardWanted = (open: boolean): void => {
    setBoardWantedState(open)
    savePanel('board', open)
  }
  useEffect(() => {
    const onShortcut = (e: globalThis.KeyboardEvent): void => {
      if ((e.metaKey || e.ctrlKey) && e.key === '\\') {
        e.preventDefault()
        setRoomsHidden(!roomsHidden)
      } else if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        if (roomsHidden) setRoomsHidden(false)
        setRoomFilterOpen(v => !v)
      }
    }
    document.addEventListener('keydown', onShortcut)
    return () => { document.removeEventListener('keydown', onShortcut) }
  }, [roomsHidden])
  const [newRoom, setNewRoom] = useState<string | undefined>(undefined)
  const [roomError, setRoomError] = useState<string | undefined>(undefined)
  const [memberError, setMemberError] = useState<string | undefined>(undefined)
  const [retryingId, setRetryingId] = useState<number | undefined>(undefined)
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [settingsTab, setSettingsTab] = useState<SettingsTab>('basic')
  const settingsButtonRef = useRef<HTMLButtonElement>(null)
  const settingsReturnRef = useRef<HTMLButtonElement | null>(null)
  const leadCardRef = useRef<HTMLButtonElement | null>(null)
  useEffect(() => {
    if (!settingsOpen) return
    const opener = settingsReturnRef.current
    return () => { opener?.focus() }
  }, [settingsOpen])
  useEffect(() => { setSettingsOpen(false) }, [state.roomId])
  const [capabilitiesDismissed, setCapabilitiesDismissed] = useState(false)
  // #1016: the capability help moved behind /help; the / menu runs commands.
  const [helpOpen, setHelpOpen] = useState(false)
  const [slashHighlight, setSlashHighlight] = useState(0)
  // #1017 the stop key's feedback: 正在停止 until the bot stops answering, then 已停止.
  const [stopping, setStopping] = useState<{ botId: string; name: string; phase: 'stopping' | 'stopped' } | undefined>(undefined)
  useEffect(() => { setCapabilitiesDismissed(false); setHelpOpen(false); setStopping(undefined) }, [state.roomId])
  const composerRef = useRef<HTMLDivElement>(null)
  // `@` start of the popup currently shown, read by the outside-click listener.
  const openMentionAt = useRef<number | undefined>(undefined)

  // Close the @ popup on a press outside the composer, like Esc: the draft and
  // its `@` stay. Presses inside (options, textarea, @ button) keep their own
  // handling, so picking a member is not swallowed.
  useEffect(() => {
    const onPress = (event: MouseEvent): void => {
      const at = openMentionAt.current
      if (composerRef.current?.contains(event.target as Node) === true) return
      if (at !== undefined) setDismissedAt(at)
      if (slashQuery(draft) !== undefined && !capabilitiesDismissed) setCapabilitiesDismissed(true)
      setHelpOpen(false)
    }
    document.addEventListener('mousedown', onPress)
    return () => { document.removeEventListener('mousedown', onPress) }
  }, [draft, capabilitiesDismissed])

  const backToComposer = (): void => {
    if (editFromComposer.current) pendingCaret.current = caret
    editFromComposer.current = false
  }

  useEffect(() => {
    const input = inputRef.current
    const next = pendingCaret.current
    if (input === null || next === undefined) return
    pendingCaret.current = undefined
    input.focus()
    input.setSelectionRange(next, next)
  })

  // 体检 #9: the message whose tools a long press opened on a touch screen; a press elsewhere closes them.
  const [toolsFor, setToolsFor] = useState<number | undefined>(undefined)
  useEffect(() => {
    if (toolsFor === undefined) return
    const onPress = (event: Event): void => {
      if ((event.target as Element | null)?.closest?.(`[data-message-id="${toolsFor}"]`) == null) setToolsFor(undefined)
    }
    document.addEventListener('touchstart', onPress)
    document.addEventListener('mousedown', onPress)
    return () => { document.removeEventListener('touchstart', onPress); document.removeEventListener('mousedown', onPress) }
  }, [toolsFor])
  useEffect(() => { setToolsFor(undefined) }, [state.roomId])
  // 体检 #1: the 发私信 picker under the 私聊 heading.
  const [dmPicker, setDmPicker] = useState(false)
  const dmPickerPresence = usePresence(dmPicker)
  const [cardViews, setCardViews] = useState<Record<number, CardView>>({})
  const viewAnchor = useRef<Array<{ el: HTMLElement; top: number }> | undefined>(undefined)
  // #156: the 本频道进展 card folds away and stays folded across reloads, per room.
  const [progressFolded, setProgressFolded] = useState<Record<number, boolean>>({})
  const cardView = state.roomId === undefined ? CARD_VIEW_DEFAULT : cardViews[state.roomId] ?? loadCardView(state.roomId)
  const folded = state.roomId !== undefined && (progressFolded[state.roomId] ?? loadProgressFolded(state.roomId))
  const toggleProgress = (): void => {
    if (state.roomId === undefined) return
    const roomId = state.roomId
    saveProgressFolded(roomId, !folded)
    setProgressFolded(folds => ({ ...folds, [roomId]: !folded }))
  }
  const chooseCardView = (view: CardView, from: HTMLElement): void => {
    if (state.roomId === undefined) return
    // 简略 takes one-step cards off the page, so the clicked card may go: the rows below it, then above, stand in.
    const rows = [...logRef.current?.querySelectorAll<HTMLElement>('[data-message-id]') ?? []]
    const at = rows.findIndex(row => row.contains(from))
    viewAnchor.current = [from, ...rows.slice(at + 1), ...rows.slice(0, Math.max(at, 0)).reverse()].map(el => ({ el, top: el.getBoundingClientRect().top }))
    const roomId = state.roomId
    saveCardView(roomId, view)
    setCardViews(views => ({ ...views, [roomId]: view }))
    // The switched card text fades in instead of jumping (#115).
    if (prefersReducedMotion()) return
    requestAnimationFrame(() => {
      logRef.current?.querySelectorAll('[data-card-text]').forEach((el) => {
        el.animate?.([{ opacity: 0.25 }, { opacity: 1 }], { duration: 180, easing: 'cubic-bezier(.2,0,0,1)' })
      })
    })
  }

  // Filter before grouping and reading-position tracking; keep raw history for paging.
  // Task cards anchored to a progress message must remain reachable.
  // A pending permission request is shown once, in the tray above the composer; its row appears here when decided.
  const visibleMessages = useMemo(() => state.messages.filter(m => !pendingPermission(m) && (!trivialProgress(m, cardView) || state.tasks?.some(task => task.assign_msg_id === m.id))), [state.messages, state.tasks, cardView])
  const failures = useMemo(() => runFailures(visibleMessages), [visibleMessages])

  // Rows that arrived live animate in once; the first fill, a room switch and older pages do not.
  const fresh = useMemo(() => trackLive(live.current, state.roomId, state.messages), [state.messages, state.roomId])

  // #2797: the switch resizes every card in the room; the button that was clicked stays under the pointer.
  useLayoutEffect(() => {
    const log = logRef.current
    const anchor = viewAnchor.current?.find(({ el }) => el.isConnected)
    viewAnchor.current = undefined
    if (log !== null && anchor !== undefined) log.scrollTop += anchor.el.getBoundingClientRect().top - anchor.top
  }, [cardView])

  // An older page keeps the row the reader was looking at in place (#115).
  useLayoutEffect(() => {
    const log = logRef.current
    if (log === null) return
    const row = rowAnchor.current
    const el = row === undefined ? null : log.querySelector(`[data-message-id="${row.id}"]`)
    if (row !== undefined && el !== null) {
      // #1030: rows went at both ends; measure the row itself instead of the log height.
      rowAnchor.current = undefined
      olderAnchor.current = undefined
      log.scrollTop += el.getBoundingClientRect().top - log.getBoundingClientRect().top - row.offset
      return
    }
    const anchor = olderAnchor.current
    if (anchor === undefined) return
    olderAnchor.current = undefined
    rowAnchor.current = undefined
    log.scrollTop = log.scrollHeight - anchor.height + anchor.top
  }, [state.messages])

  // #1030: back at the newest message, the page sheds rows beyond the window size.
  useEffect(() => {
    if (stickRef.current && state.hasMoreNewer !== true && state.messages.length > MAX_ROWS) keepLatest?.()
  }, [state.messages, state.hasMoreNewer])

  // Follow new messages only while the reader is already at the bottom; otherwise
  // mark where the unread rows start so the divider and the pill can show them.
  const handled = useRef<{ roomId: number | undefined; id: number }>({ roomId: undefined, id: Number.NEGATIVE_INFINITY })
  useEffect(() => {
    const roomId = state.roomId
    const lastId = state.messages.length === 0 ? Number.NEGATIVE_INFINITY : (state.messages[state.messages.length - 1] as ChannelMessage).id
    const since = handled.current.roomId === roomId ? handled.current.id : lastId
    handled.current = { roomId, id: Math.max(since, lastId) }
    const log = logRef.current
    if (log !== null && stickRef.current) { log.scrollTop = log.scrollHeight; return }
    if (roomId === undefined) return
    const first = visibleMessages.find(m => m.id > since && fresh.has(m.id) && !fromOwner(m))
    if (first !== undefined && (unread === undefined || unread.roomId !== roomId || unread.seen)) setUnread({ roomId, fromId: first.id, seen: false })
    // #2797: state.tasks, not visibleMessages: switching 简略/详细 is no new message and must not jump to the bottom.
  }, [state.messages, state.roomId, state.tasks])

  // #113: the permission tray takes room from the log, never covers it; stay at the latest message.
  const pendingKey = state.messages.filter(pendingPermission).map(m => m.id).join(',')
  useEffect(() => {
    const log = logRef.current
    if (log !== null && stickRef.current) log.scrollTop = log.scrollHeight
  }, [pendingKey])

  // Switching rooms clears the unread mark and fades the new room's rows in.
  useEffect(() => {
    setUnread(undefined)
    setAtBottom(true)
    const log = logRef.current
    if (log === null || prefersReducedMotion()) return
    log.animate?.([{ opacity: 0, transform: 'translateX(6px)' }, { opacity: 1, transform: 'none' }], { duration: 200, easing: 'cubic-bezier(.2,0,0,1)' })
  }, [state.roomId])

  const scrollToLatest = (): void => {
    const log = logRef.current
    if (log === null) return
    stickRef.current = true
    setAtBottom(true)
    // #1030: the newest rows are not on the page; fetch them, then the stick effect lands at the bottom.
    if (state.hasMoreNewer === true) { void showLatest?.(); return }
    if (typeof log.scrollTo === 'function') log.scrollTo({ top: log.scrollHeight, behavior: prefersReducedMotion() ? 'auto' : 'smooth' })
    else log.scrollTop = log.scrollHeight
  }

  /** #1030: the first row at least partly in view and how far its top sits from the log's top. */
  const firstRowInView = (log: HTMLDivElement): { id: string; offset: number } | undefined => {
    const top = log.getBoundingClientRect().top
    for (const el of log.querySelectorAll('[data-message-id]')) {
      const box = el.getBoundingClientRect()
      if (box.bottom > top) return { id: el.getAttribute('data-message-id') ?? '', offset: box.top - top }
    }
    return undefined
  }

  /** #1030: the reader reached the bottom of a window that dropped its newest rows. */
  const pageForward = (): void => {
    const log = logRef.current
    if (log === null || loadNewer === undefined || loadingOlder || state.hasMoreNewer !== true) return
    rowAnchor.current = firstRowInView(log)
    setLoadingOlder(true)
    loadNewer().then((added) => { if (added === 0) rowAnchor.current = undefined }, (error: unknown) => {
      rowAnchor.current = undefined
      const roomId = state.roomId
      if (roomId !== undefined) setErrors(previous => ({ ...previous, [roomId]: error instanceof Error ? error.message : String(error) }))
    }).finally(() => { setLoadingOlder(false) })
  }

  const pageBack = (): void => {
    const log = logRef.current
    if (log === null || loadingOlder || state.hasMoreOlder !== true || state.messages.length === 0) return
    olderAnchor.current = { height: log.scrollHeight, top: log.scrollTop }
    // #1030: a full window also drops its newest rows, so the height alone no longer places the reader.
    if (state.messages.length + 100 > MAX_ROWS) rowAnchor.current = firstRowInView(log)
    setLoadingOlder(true)
    loadOlder().then((added) => { if (added === 0) olderAnchor.current = undefined }, (error: unknown) => {
      olderAnchor.current = undefined
      const roomId = state.roomId
      if (roomId !== undefined) setErrors(previous => ({ ...previous, [roomId]: error instanceof Error ? error.message : String(error) }))
    }).finally(() => { setLoadingOlder(false) })
  }

  // Task board link (#139 B): once the target room's messages are in, scroll to and mark the message.
  const [jump, setJump] = useState<{ roomId: number; messageId: number } | undefined>(undefined)
  const [focusedId, setFocusedId] = useState<number | undefined>(undefined)
  useEffect(() => {
    if (jump === undefined || jump.roomId !== state.roomId) return
    const el = logRef.current?.querySelector(`[data-message-id="${jump.messageId}"]`)
    if (el == null) return
    stickRef.current = false
    el.scrollIntoView?.({ block: 'center' })
    setFocusedId(jump.messageId)
    setJump(undefined)
  }, [jump, state.messages, state.roomId])
  // #1884: from the note under a run's newest reply to the run strip that lists the failed step.
  const showRun = (cardId: number): void => {
    if (state.roomId !== undefined) setJump({ roomId: state.roomId, messageId: cardId })
  }
  // User 12-11: a click on an avatar (message, member list, top bar) opens that member's card next to it;
  // the same avatar again closes it.
  const togglePopout = (memberId: string, anchor: HTMLElement | undefined, placement: PopoutPlacement, source: string, member?: ChannelMember): void => {
    setPopout(current => (current?.source === source ? undefined : { id: memberId, anchor, placement, source, member }))
  }
  const closePopout = useCallback((refocus: boolean): void => {
    setPopout((current) => {
      const anchor = current?.anchor
      if (refocus && anchor?.isConnected === true) setTimeout(() => { anchor.focus() }, 0)
      return undefined
    })
  }, [])
  // The top bar's 「+N」 and the 显示成员 button bring the member list back (a drawer on a phone).
  const showMembers = (): void => {
    if (narrowPage()) {
      setDrawer('members')
    } else {
      setMembersHidden(false)
      setMembersFolded(false)
    }
  }
  const openMessage = (roomId: number, messageId: number): void => {
    setDrawer(undefined)
    setJump({ roomId, messageId })
    if (roomId !== state.roomId) void selectRoom(roomId)
  }

  // #1017 stop key: 正在停止 turns into 已停止 once the bot no longer answers in this room.
  const stillAnswering = stopping !== undefined && state.roomId !== undefined && (state.thinking[String(state.roomId)] ?? []).includes(stopping.botId)
  useEffect(() => {
    if (stopping === undefined) return
    if (stopping.phase === 'stopping' && !stillAnswering) { setStopping({ ...stopping, phase: 'stopped' }); return }
    // 已停止 shows for a moment; a stop the bot never confirms gives the key back after 30 s.
    const timer = setTimeout(() => { setStopping(undefined) }, stopping.phase === 'stopped' ? 2000 : 30_000)
    return () => { clearTimeout(timer) }
  }, [stopping, stillAnswering])
  // #2404: 新手引导 card, 添加 AI 队友 dialog and the column foot (guide/); all null where the host has no CLI routes.
  // Called before the not-ready return so the hook order never changes; 发第一条消息 reaches setDraft through a ref.
  const guideFill = useRef<(text: string) => void>(() => {})
  const [scrollGuideTick, setScrollGuideTick] = useState(0)
  const firstRoom = state.rooms.find(room => room.kind !== 'workspace' && room.dm_member == null)
  const primaryRoom = firstRoom !== undefined && firstRoom.id === state.roomId
  const localChat = primaryRoom && state.standalone === true && !state.guest && guide !== undefined && state.guide?.supported !== false
  const firstTask = localChat && !state.leadPicked && !state.hasMoreOlder && !state.hasMoreNewer && !talked(state.messages)
  const check = state.guide?.check
  const responders = useMemo(() => {
    if (!firstTask || !check) return []
    const members = state.members.filter(member => !member.rooms?.length || member.rooms.includes(firstRoom.id))
    return connectedChoices([...cliCards(check, members), ...moreCards(check, members)], members)
  }, [firstTask, check, state.members, firstRoom])
  const defaultReply = firstRoom?.effective_lead_id
  const preferred = defaultReply ?? firstRoom?.lead_id ?? state.effectiveLeadId ?? state.leadId
  const responder = responders.find(member => member.id === preferred) ?? responders[0]
  const waitingForTool = firstTask && !responder
  useEffect(() => {
    if (firstTask && state.phase === 'ready' && !compactComposer() && document.activeElement === document.body) {
      inputRef.current?.focus({ preventScroll: true })
    }
  }, [firstTask, state.phase])
  const guideUi = useGuide({
    actions: guide, data: state.guide, guest: state.guest, standalone: state.standalone, roomId: state.roomId,
    dm: state.rooms.find(r => r.id === state.roomId)?.dm_member != null,
    // #3150: the onboarding card lives in the first chat channel only; a channel the
    // user creates starts as a blank conversation instead of a full-screen card.
    primary: localChat ? waitingForTool : primaryRoom,
    members: state.members, messages: state.messages, setHeartbeat: setMemberHeartbeat, t,
    leadId: state.effectiveLeadId ?? state.leadId, leadPicked: state.leadPicked,
    fill: (text) => { guideFill.current(text) },
    openMember: (member) => { setDrawer(undefined); if (member === null) setAdding(true); else togglePopout(member.id, undefined, 'side', `guide-${member.id}`, member) },
  })
  useEffect(() => {
    if (scrollGuideTick === 0) return
    const log = logRef.current
    if (log === null) return
    stickRef.current = false
    if (typeof log.scrollTo === 'function') log.scrollTo({ top: 0, behavior: prefersReducedMotion() ? 'auto' : 'smooth' })
    else log.scrollTop = 0
    setAtBottom(log.scrollHeight <= log.clientHeight + 40)
  }, [scrollGuideTick])
  // #3125: content that shrinks back inside the viewport (the guide card closing,
  // a message withdrawn) fires no scroll event when scrollTop stays 0, so the last
  // measured bottom state goes stale and the jump pill never hides. Re-measure
  // after the scroll adjustments above whenever the contents can have changed.
  useEffect(() => {
    const log = logRef.current
    if (log === null) return
    const bottom = log.scrollTop + log.clientHeight >= log.scrollHeight - 40 && state.hasMoreNewer !== true
    setAtBottom(prev => prev === bottom ? prev : bottom)
  }, [state.messages, state.hasMoreNewer, guideUi.card])
  // #2590: a bridge that starts its roles drops the connection for under a second. The page that was already up
  // stays (the notice would take the composer away under whoever is typing); a longer outage shows the notice.
  const wasReady = useRef(false)
  if (state.phase === 'ready') wasReady.current = true
  // #2751: the open channel's folders and access, read again whenever its folder changes.
  const folderRoom = state.rooms.find(r => r.id === state.roomId)
  const folderChat = folderRoom?.dm_member != null ? undefined : folderRoom?.parent_id ?? folderRoom?.id
  const folderChatRoom = state.rooms.find(r => r.id === folderChat)
  const folderKey = `${folderChat ?? ''}|${folderChatRoom?.workspace_path ?? ''}|${(folderChatRoom?.extra_paths ?? []).join('\n')}|${String(folderChatRoom?.folder_set)}|${folderChatRoom?.access_rev ?? 0}`
  const [folders, setFolders] = useState<{ readonly id: number; readonly data: RoomFolders }>()
  const [folderDialog, setFolderDialog] = useState<{ readonly id: number; readonly asking: boolean }>()
  const folderSeq = useRef(0)
  const folderChatRef = useRef(folderChat)
  folderChatRef.current = folderChat
  const mountedRef = useRef(true)
  useEffect(() => {
    mountedRef.current = true
    return () => { mountedRef.current = false }
  }, [])
  const askFolderNext = useRef(false)
  useEffect(() => {
    if (folderChat === undefined || state.guest || roomFolders === undefined) return
    let live = true
    const seq = ++folderSeq.current
    roomFolders(folderChat).then(data => { if (live && seq === folderSeq.current) setFolders({ id: folderChat, data }) }).catch(() => { /* the tags wait for the next change */ })
    return () => { live = false }
  }, [folderKey, state.guest]) // eslint-disable-line react-hooks/exhaustive-deps
  // Refresh folders and access when the dialog opens so stale data (e.g. before the bridge access table loaded) updates.
  // Keep writeback alive across dialog close for the same room, since this request supersedes the initial room load.
  useEffect(() => {
    if (folderDialog === undefined || state.guest || roomFolders === undefined) return
    const targetId = folderDialog.id
    const seq = ++folderSeq.current
    roomFolders(targetId).then(data => { if (mountedRef.current && seq === folderSeq.current && folderChatRef.current === targetId) setFolders({ id: targetId, data }) }).catch(() => { /* keep what is shown */ })
  }, [folderDialog?.id, folderDialog?.asking, state.guest]) // eslint-disable-line react-hooks/exhaustive-deps
  // #2751: a channel the owner just made asks which folder it works in, once.
  useEffect(() => {
    if (!askFolderNext.current || folderChat === undefined || folderRoom?.kind === 'workspace') return
    askFolderNext.current = false
    setFolderDialog({ id: folderChat, asking: true })
  }, [folderChat]) // eslint-disable-line react-hooks/exhaustive-deps
  const dropped = state.phase === 'reconnecting' || state.phase === 'error'
  const [dropLong, setDropLong] = useState(false)
  useEffect(() => {
    if (!dropped) { setDropLong(false); return }
    const timer = setTimeout(() => { setDropLong(true) }, DROP_NOTICE_MS)
    return () => { clearTimeout(timer) }
  }, [dropped])
  const membersFoldedNow = membersFolded && drawer !== 'members'
  const membersContent = usePresence(!membersFoldedNow)
  if (state.phase !== 'ready' && !(dropped && wasReady.current && !dropLong)) {
    const notice = state.phase === 'locked'
      ? state.lockFree === true ? t('lockedFree')
        : state.lockHolder === undefined ? t('lockedUnnamed', lockHolderText(undefined, state.lockDataDir, state.lockPath, t))
          : t('locked', lockHolderText(state.lockHolder, state.lockDataDir, state.lockPath, t))
      : state.phase === 'unavailable' ? t('unavailable')
        : state.phase === 'unauthorized' ? t('unauthorized')
          : state.phase === 'error' ? t('error', { message: state.error ?? '' })
            : t('loading')
    return <div className={css.page} data-dc-scheme={scheme}><div className={css.notice} role="status">{notice}</div></div>
  }

  const room = state.rooms.find(r => r.id === state.roomId)
  const channelId = room?.parent_id ?? room?.id
  // #1023: a private chat shows the owner and its one agent.
  const dmWith = room?.dm_member ?? undefined
  const visibleMembers = dmWith !== undefined
    ? state.members.filter(m => m.kind === 'human' || m.id === dmWith)
    : state.members.filter(m => !m.rooms?.length || (channelId !== undefined && m.rooms.includes(channelId)))
  const byId = new Map(visibleMembers.map(m => [m.id, m]))
  const rolesById = new Map(state.members.filter(m => m.kind !== 'human').map(m => [m.id, m]))
  const roleAuthor = (message: Pick<ChannelMessage, 'author_kind' | 'author'>) =>
    message.author_kind === 'role' ? rolesById.get(message.author) : undefined
  const messageMember = (message: ChannelMessage) => message.author_kind === 'role' ? roleAuthor(message) : byId.get(message.author)
  // A progress update may hide the original unread row; place the divider at
  // the next visible unread message without losing the original reading boundary.
  const firstUnread = unread !== undefined && unread.roomId === state.roomId
    ? visibleMessages.find(m => m.id >= unread.fromId && !fromOwner(m))?.id : undefined
  const visibleUnreadCount = unread !== undefined && unread.roomId === state.roomId && !unread.seen
    ? unreadCount(visibleMessages, unread.fromId) : 0
  const typingNames = (state.roomId === undefined ? [] : state.thinking[String(state.roomId)] ?? []).map(id => byId.get(id)?.name ?? id)
  // #1020: the owner's messages waiting behind a member's running turn here, and for whom.
  const queuedFor = new Map<number, string[]>()
  for (const [memberId, ids] of Object.entries(state.roomId === undefined ? {} : state.queued?.[String(state.roomId)] ?? {})) {
    for (const id of ids) queuedFor.set(id, [...(queuedFor.get(id) ?? []), byId.get(memberId)?.name ?? memberId])
  }
  const jumpToQueued = (): void => {
    const first = Math.min(...queuedFor.keys())
    document.querySelector(`[data-message-id="${first}"]`)?.scrollIntoView({ block: 'center', behavior: 'smooth' })
  }
  // #113 activity: who is at work in this channel (here or in one of its workspaces) and on what.
  const channelRooms = new Set(state.rooms.filter(r => r.id === channelId || r.parent_id === channelId).map(r => r.id))
  // The lead who dispatches and accepts here (tasks.mjs: the room's own lead, else the global one).
  // Not room.effective_lead_id: that is who answers an un-@'d message, null in an unset room with two
  // members, so a fresh install read 「未设主角色」 while its auto-picked lead dispatched (walk 11-14).
  const leadId = room?.lead_id != null ? room.lead_id : state.effectiveLeadId ?? state.leadId
  const lead = visibleMembers.find(member => member.id === leadId)
  // No lead yet: say whether none is set or the member list has not arrived, never a made-up status.
  const leadStatus = lead !== undefined
    ? leadDoing(lead, { tasks: state.tasks ?? [], rooms: channelRooms, thinking: state.thinking, messages: state.messages }, t)
    : leadId == null ? t('headLeadUnset') : t('headLeadLoading')
  // #2461: single-source busy calculation shared by topbar avatars and right member drawer.
  const mates = headTeam(visibleMembers, leadId, state.tasks ?? [], state.thinking, channelRooms)
  const busy = new Set(mates.filter(m => m.state === 'busy').map(m => m.member.id))
  const roomTasks = boardTasks(state.tasks ?? [], state.rooms, state.taskChat ?? (room?.kind === 'workspace' ? room.parent_id : room?.id) ?? undefined, state.roomId)
  const activeTaskCount = roomTasks.filter(isActiveTask).length
  const { chats, workspaces } = splitRooms(state.rooms)
  const filterQuery = roomFilter.trim().toLowerCase()
  const filteredChats = chats.filter(r => filterQuery === '' || r.name.toLowerCase().includes(filterQuery))
  const liveTaskRooms = new Set((state.tasks ?? []).filter(isLiveTask).map(task => task.room_id))
  const workspaceEntries = workspaces.map(({ room: r, parent }) => {
    const active = r.active ?? 0
    const workers = (state.thinking[String(r.id)] ?? [])
      .map(id => state.members.find(m => m.id === id))
      .filter((m): m is ChannelMember => m !== undefined)
    const fresh = r.id === state.roomId ? 0 : state.unread?.[String(r.id)] ?? 0
    const running = r.free === false || active > 0 || workers.length > 0 || liveTaskRooms.has(r.id)
    const urgent = running || fresh > 0 || r.id === state.roomId
    const matches = filterQuery === ''
      || r.name.toLowerCase().includes(filterQuery)
      || (parent?.name ?? '').toLowerCase().includes(filterQuery)
    return { room: r, parent, active, workers, fresh, running, urgent, matches }
  })
  const matchingWorkspaces = workspaceEntries.filter(w => w.matches)
  const runningWorkspaceCount = workspaceEntries.filter(w => w.running).length
  const visibleWorkspaces = filterQuery !== '' || workspacesExpanded
    ? matchingWorkspaces
    : matchingWorkspaces.filter(w => w.urgent)
  const desktopEmbed = isDesktopEmbed()
  const pendingPerms = state.messages.filter(pendingPermission)
  const questions = openQuestions(state.tasks ?? [], channelRooms)
  const mention = activeMention(draft, caret)
  const candidates = mention === undefined || mention.start === dismissedAt ? [] : rankMembers(visibleMembers, mention.query)
  const popupOpen = mention !== undefined && candidates.length > 0
  openMentionAt.current = popupOpen ? mention.start : undefined
  const selected = Math.min(highlight, Math.max(candidates.length - 1, 0))
  // #1016 / commands go to the primary role when it is a bothouse bot (only those run bridge commands).
  // 体检 #5: in a private chat the commands go to the one agent there.
  const dmPeer = dmWith === undefined ? undefined : byId.get(dmWith)
  const commandTarget = dmWith !== undefined ? (dmPeer?.kind === 'bot' ? dmPeer : undefined) : lead?.kind === 'bot' ? lead : undefined
  const openGuide = guideUi.reopen === undefined ? undefined : (): void => {
    setDrawer(undefined)
    guideUi.reopen?.()
    setScrollGuideTick(n => n + 1)
  }
  const slash = slashQuery(draft)
  // 体检 #5: a private chat has no 停频道全部 and no task board; /guide only appears when the guide is available in this room.
  const slashCommands = slash === undefined || capabilitiesDismissed || popupOpen ? []
    : matchCommands(slash, key => t(key)).filter(c =>
      (dmWith === undefined || (c.name !== 'stop all' && c.name !== 'board')) &&
      (c.name !== 'guide' || openGuide !== undefined))
  const slashOpen = slashCommands.length > 0
  const slashSelected = Math.min(slashHighlight, Math.max(slashCommands.length - 1, 0))
  // #1017: agents answering in this room; the send key stops one of them (the primary role
  // first) while the draft is empty. 停频道全部 and 改方向 live in the / menu only.
  // #299: a DSH member counts too — its stop key sends `@name /stop`, which DSH now honours out of
  // band (dsh-member.mjs plan). It used to be bots only, so the key never appeared for a DSH team.
  const workingBots = (state.roomId === undefined ? [] : state.thinking[String(state.roomId)] ?? [])
    .map(id => byId.get(id)).filter((m): m is ChannelMember => m !== undefined && (m.kind === 'bot' || m.kind === 'dsh'))
  const stopTarget = workingBots.find(m => m.id === commandTarget?.id) ?? workingBots[0]
  const roomFiles = state.roomId === undefined ? [] : pendingFiles[state.roomId] ?? []
  const stopMode = (stopTarget !== undefined || stopping?.phase === 'stopping') && draft.trim() === '' && roomFiles.length === 0
  // 体检 #8: one card per task — on its dispatch message when that is loaded, else on its first record.
  const taskCardAt = new Map<number, number>()
  for (const m of visibleMessages) {
    for (const task of state.tasks ?? []) if (task.assign_msg_id === m.id && !taskCardAt.has(task.id) && parseCard(m)?.kind !== 'task') taskCardAt.set(task.id, m.id)
  }
  for (const m of visibleMessages) {
    const card = m.author_kind === 'system' ? parseCard(m) : undefined
    if (card?.kind === 'task' && typeof card.task_id === 'number' && !taskCardAt.has(card.task_id)) taskCardAt.set(card.task_id, m.id)
  }
  const recordShowsCard = (m: ChannelMessage): boolean => {
    const card = parseCard(m)
    return card?.kind !== 'task' || typeof card.task_id !== 'number' || taskCardAt.get(card.task_id) === m.id
  }
  // #1017: owner command lines and the bridge's answers to them, shown as one thin line.
  const answers = commandAnswers(state.messages, id => byId.get(id)?.name)
  const answerIds = new Set([...answers.values()].map(m => m.id))

  // A private chat renders no board, so a board left open in a channel takes no room there.
  const boardOpen = dmWith === undefined && (boardWanted || drawer === 'members')
  // 12-11: the right column holds the board (top) and the members (bottom); it shows while either is in it.
  const membersAreaShown = !membersHidden || drawer === 'members'
  const sideShown = boardOpen || !membersHidden
  const sideWidth = boardOpen ? Math.max(columnWidths.side, SIDE_MIN_WITH_BOARD) : columnWidths.side
  // Narrow enough that a member row is just the avatar (the board is out, so the column can shrink to a rail).
  const sideNarrow = !boardOpen && sideWidth < 150
  const agentMembers = visibleMembers.filter(m => m.kind !== 'human')
  const people = peopleOf(visibleMembers.filter(m => m.kind === 'human'), state.guests, state.me, t)
  const popoutMember = popout === undefined ? undefined : byId.get(popout.id) ?? rolesById.get(popout.id) ?? people.find(m => m.id === popout.id) ?? popout.member
  const placeholder = dmWith !== undefined
    ? t('dmPlaceholder', { name: dmPeer?.name ?? room?.name ?? '' })
    : firstTask ? t('firstTaskPlaceholder')
    : t(compactComposer() || boardOpen ? 'placeholderShort' : 'placeholder', { room: room?.name ?? '' })
  // The right column holds the board; on a phone that column is the drawer.
  const toggleBoard = (open: boolean): void => {
    if (narrowPage()) setDrawer(open ? 'members' : undefined)
    else setBoardWanted(open)
  }

  const setDraft = (text: string, nextCaret: number): void => {
    const roomId = state.roomId
    if (roomId === undefined) return
    setDrafts(previous => ({ ...previous, [roomId]: text }))
    setCaret(nextCaret)
    setHighlight(0)
    pendingCaret.current = nextCaret
  }

  guideFill.current = (text) => { setDraft(text, text.length); inputRef.current?.focus() }
  const openAddMember = (): void => { setDrawer(undefined); if (guideUi.openInstall !== undefined) guideUi.openInstall(); else setAdding(true) }

  const choose = (member: ChannelMember): void => {
    if (mention === undefined) return
    const next = applyMention(draft, caret, mention, member)
    setDraft(next.text, next.caret)
  }

  const pickFromList = (member: ChannelMember): void => {
    setDrawer(undefined)
    const next = insertMention(draft, caret, member)
    setDraft(next.text, next.caret)
  }

  // #1023: open (or reopen) the private chat with one agent and switch to it.
  const startDm = openDm === undefined ? undefined : (member: ChannelMember): void => {
    setDrawer(undefined)
    stickRef.current = true
    openDm(member.id).catch((error: unknown) => {
      setRoomError(t('dmOpenFailed', { message: error instanceof Error ? error.message : String(error) }))
    })
  }
  // #155: close a private chat from the 私聊 list; its history stays and 发私信 reopens it.
  const endDm = closeDm === undefined ? undefined : (roomId: number): void => {
    closeDm(roomId).catch((error: unknown) => {
      setRoomError(t('dmCloseFailed', { message: error instanceof Error ? error.message : String(error) }))
    })
  }
  // #1904: delete an idle workspace from the list, after a confirmation; one with work says why not.
  const endWorkspace = deleteWorkspace === undefined ? undefined : (r: ChannelRoom, busy: boolean): void => {
    if (busy) { setRoomError(t('workspaceDeleteBusy', { name: r.name })); return }
    if (!window.confirm(t('workspaceDeleteConfirm', { name: r.name }))) return
    setRoomError(undefined)
    deleteWorkspace(r.id).catch((error: unknown) => { setRoomError(workspaceDeleteText(error, t, r.name)) })
  }
  // Historical profiles can come from another channel. Mention only a member of this one.
  const canMention = (member: ChannelMember): boolean => member.kind === 'human'
    ? people.some(person => person.id === member.id)
    : byId.get(member.id)?.kind === member.kind
  const mentionFromAvatar = (member: ChannelMember): boolean => {
    if (!canMention(member)) return false
    pickFromList(member)
    return true
  }

  const submitRoom = (): void => {
    const name = (newRoom ?? '').trim()
    if (!name) { setNewRoom(undefined); return }
    setRoomError(undefined)
    askFolderNext.current = setRoomFolders !== undefined
    createRoom(name).then(() => { setNewRoom(undefined) }).catch((error: unknown) => {
      askFolderNext.current = false
      setRoomError(errorText(error, t, 'room', name))
    })
  }

  const ownActions = (m: ChannelMessage): OwnActions | undefined => {
    if (!fromOwner(m) || m.card !== null) return undefined
    return {
      editing: editing?.id === m.id ? editing.text : undefined,
      editingOther: editing !== undefined && editing.id !== m.id,
      onStartEdit: () => { setOwnNotice(undefined); editFromComposer.current = false; setEditing({ id: m.id, text: m.text }) },
      onEditChange: (text) => { setEditing({ id: m.id, text }) },
      onEditCancel: () => { setEditing(undefined); backToComposer() },
      onEditSave: () => {
        if (editing?.id !== m.id || !editing.text.trim()) return
        if (editing.text === m.text) { setEditing(undefined); return }
        editMessage(m.id, editing.text).then(() => { setEditing(undefined); backToComposer() }, (error: unknown) => {
          setOwnNotice(error instanceof Error ? error.message : String(error))
        })
      },
      onWithdraw: () => {
        // #115: no confirm dialog; the row hides at once and the request goes out after a short undo window.
        setOwnNotice(undefined)
        clearTimeout(withdrawTimer.current)
        pendingWithdrawRef.current?.commit()
        let done = false
        const commit = (): void => {
          if (done) return
          done = true
          clearTimeout(withdrawTimer.current)
          setPendingWithdraw(current => (current?.id === m.id ? undefined : current))
          sendWithdraw(m.id)
        }
        setPendingWithdraw({ id: m.id, commit })
        withdrawTimer.current = setTimeout(commit, WITHDRAW_UNDO_MS)
      },
    }
  }

  const undoWithdraw = (): void => {
    clearTimeout(withdrawTimer.current)
    setPendingWithdraw(undefined)
  }

  const sendWithdraw = (id: number): void => {
        withdrawMessage(id).then(({ stopped, stillRunning }) => {
          const notes = [
            ...(stopped.length > 0 ? [t('withdrawStopped', { names: stopped.join('、') })] : []),
            ...(stillRunning.length > 0 ? [t('withdrawRunning', { names: stillRunning.join('、') })] : []),
          ]
          if (notes.length > 0) setOwnNotice(notes.join('；'))
        }, (error: unknown) => {
          setOwnNotice(error instanceof Error ? error.message : String(error))
        })
  }

  const confirmRemove = (member: ChannelMember): void => {
    if (!window.confirm(t('removeConfirm', { name: member.name }))) return
    setMemberError(undefined)
    removeMember(member.id).catch((error: unknown) => {
      setMemberError(errorText(error, t, 'member', member.name))
    })
  }

  const openPicker = (): void => {
    const before = draft.slice(0, caret)
    const insert = before === '' || /\s$/.test(before) ? '@' : ' @'
    setDismissedAt(undefined)
    setDraft(before + insert + draft.slice(caret), caret + insert.length)
  }

  const handleRetry = (messageId: number): void => {
    setRetryingId(messageId)
    retryMessage(messageId).catch((error: unknown) => {
      const msg = error instanceof Error ? error.message : String(error)
      const roomId = state.roomId
      if (roomId !== undefined) setErrors(previous => ({ ...previous, [roomId]: msg }))
    }).finally(() => {
      setRetryingId(undefined)
    })
  }

  /** Send one command line now, keeping the draft unless it was the command itself; resolves to whether it went out. */
  const sendCommand = (text: string, clearDraft: boolean): Promise<boolean> => {
    const roomId = state.roomId
    if (roomId === undefined) return Promise.resolve(false)
    setErrors(previous => ({ ...previous, [roomId]: undefined }))
    stickRef.current = true
    if (state.hasMoreNewer === true) void showLatest?.()
    return send(text).then(() => {
      if (clearDraft) setDrafts(previous => ({ ...previous, [roomId]: '' }))
      return true
    }, (error: unknown) => {
      // #1445: word a service refusal (a `too-long`, say) instead of splicing its English sentence.
      setErrors(previous => ({ ...previous, [roomId]: failure(error, 'send') }))
      return false
    })
  }

  const noTarget = (): void => {
    const roomId = state.roomId
    if (roomId !== undefined) setErrors(previous => ({ ...previous, [roomId]: t('slashNoLead') }))
  }

  const runSlash = (command: SlashCommand): void => {
    const run = command.run
    if (commandTarget === undefined && needsTarget(command)) { noTarget(); return }
    setSlashHighlight(0)
    if (run.kind === 'panel') {
      setDraft('', 0)
      if (run.panel === 'help') { setCapabilitiesDismissed(false); setHelpOpen(true); return }
      if (run.panel === 'guide') { openGuide?.(); return }
      toggleBoard(true)
      return
    }
    if (run.kind === 'send' && run.broadcast === true) { sendCommand(run.text, true); return }
    if (commandTarget === undefined) { noTarget(); return }
    const line = `@${commandTarget.name} ${run.text}`
    if (run.kind === 'fill') { setCapabilitiesDismissed(true); setDraft(line, line.length); return }
    sendCommand(line, true)
  }

  // #1017 the stop key: /stop to one bot — this reply of it, the session stays. 正在停止 until the
  // bot is no longer answering here, then 已停止 for a moment.
  const stopReply = (): void => {
    if (stopTarget === undefined || stopping?.phase === 'stopping') return
    const target = stopTarget
    setStopping({ botId: target.id, name: target.name, phase: 'stopping' })
    void sendCommand(`@${target.name} /stop`, false).then((sent) => { if (!sent) setStopping(undefined) })
  }

  const toTask = dispatchTask === undefined || state.roomId === undefined || leadId == null ? undefined : async (message: ChannelMessage): Promise<void> => {
    const line = message.text.split('\n').map(x => x.trim()).find(Boolean) ?? ''
    // 40 characters keeps the board row on one line (TaskBoard titles); the card links back to the full message.
    const title = line.length > 40 ? `${line.slice(0, 40)}…` : line
    await dispatchTask(message.room_id, { title, owner: leadId, messageId: message.id })
  }

  const submit = (): void => {
    const roomId = state.roomId
    const line = addressCommand(draft.trim(), commandTarget?.name)
    const held = roomId === undefined ? [] : pendingRef.current[roomId] ?? []
    if ((!line && held.length === 0) || roomId === undefined || pendingRooms.current.has(roomId)) return
    const addressed = firstTask && splitMentions(line, visibleMembers).some(segment => segment.member !== undefined)
    if (waitingForTool && !addressed && !line.startsWith('/')) {
      if (guideUi.card === null) openGuide?.()
      else setScrollGuideTick(previous => previous + 1)
      return
    }
    const text = responder && defaultReply !== responder.id && !addressed && !line.startsWith('/')
      ? insertMention(line, 0, responder).text : line
    const refused = held.filter(file => file.error !== undefined)
    if (refused.length > 0) {
      setErrors(previous => ({ ...previous, [roomId]: refused[0]?.error }))
      return
    }
    // #1445: the store refuses text over MAX_TEXT characters (dsh/collab/store.mjs:8), so count
    // characters here — the byte budget below never refused 131072 Chinese characters (~400 KB).
    const maxTextChars = state.maxTextChars ?? DEFAULT_MAX_TEXT_CHARS
    if (textTooLarge(text, maxTextChars)) {
      setErrors(previous => ({ ...previous, [roomId]: t('messageTooLarge', { limit: t('charCount', { count: maxTextChars }) }) }))
      return
    }
    // Text alone still has to fit the message POST (MAX_MESSAGE_BODY); attachments do not count any more.
    if (messageTooLarge(text, [])) {
      setErrors(previous => ({ ...previous, [roomId]: t('messageTooLarge', { limit: formatBytes(MAX_MESSAGE_BODY) }) }))
      return
    }
    pendingRooms.current.add(roomId)
    setSending(previous => ({ ...previous, [roomId]: true }))
    setErrors(previous => ({ ...previous, [roomId]: undefined }))
    stickRef.current = true
    if (state.hasMoreNewer === true) void showLatest?.()
    setUnread(undefined)
    const replyTo = replies[roomId]?.id
    /** Post the message; a file that failed while it streamed is reported instead of sent. */
    const go = (): Promise<void> => {
      const keys = new Set(held.map(file => file.key))
      const ready = (pendingRef.current[roomId] ?? []).filter(file => keys.has(file.key))
      const broken = ready.find(file => file.error !== undefined)
      if (broken?.error !== undefined) {
        setErrors(previous => ({ ...previous, [roomId]: broken.error }))
        return Promise.resolve()
      }
      const files = ready.map(file => file.attachment).filter((a): a is OutgoingAttachment => a !== undefined)
      if (!text && ready.length === 0) return Promise.resolve()
      return send(text, replyTo, files.length > 0 ? files : undefined, roomId).then(() => {
        for (const file of ready) if (file.preview !== undefined) URL.revokeObjectURL(file.preview)
        setDrafts(previous => ({ ...previous, [roomId]: '' }))
        updateFiles(previous => ({ ...previous, [roomId]: (previous[roomId] ?? []).filter(file => !keys.has(file.key)) }))
        setReplies(previous => ({ ...previous, [roomId]: undefined }))
      }).catch((error: unknown) => {
        // #1445: word a service refusal (a `too-long`, say) instead of splicing its English sentence.
        setErrors(previous => ({ ...previous, [roomId]: failure(error, 'send') }))
      })
    }
    const settle = (): void => {
      pendingRooms.current.delete(roomId)
      setSending(previous => ({ ...previous, [roomId]: false }))
    }
    // #197: a big file may still be streaming when Enter is pressed; the message goes out
    // once every file of this room landed (or one of them failed, which is shown instead).
    // Nothing in flight (the usual case) sends right away, as it always did.
    const waits = held.map(file => uploading.current.get(file.key)?.done).filter((job): job is Promise<void> => job !== undefined)
    if (waits.length === 0) {
      void go().finally(settle)
      return
    }
    void Promise.all(waits).then(go).finally(settle)
  }

  const startReply = (message: ChannelMessage): void => {
    const roomId = state.roomId
    if (roomId === undefined) return
    setReplies(previous => ({ ...previous, [roomId]: message }))
    pendingCaret.current = caret
  }

  const cancelReply = (): void => {
    const roomId = state.roomId
    if (roomId !== undefined) setReplies(previous => ({ ...previous, [roomId]: undefined }))
  }

  const onKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>): void => {
    if (slashOpen && !isImeEnter(event)) {
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
        event.preventDefault()
        const step = event.key === 'ArrowDown' ? 1 : -1
        setSlashHighlight((slashSelected + step + slashCommands.length) % slashCommands.length)
        return
      }
      if (event.key === 'Enter' || event.key === 'Tab') { event.preventDefault(); runSlash(slashCommands[slashSelected] as SlashCommand); return }
      if (event.key === 'Escape') { event.preventDefault(); setCapabilitiesDismissed(true); return }
    }
    if (popupOpen && !isImeEnter(event)) {
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
        event.preventDefault()
        const step = event.key === 'ArrowDown' ? 1 : -1
        setHighlight((selected + step + candidates.length) % candidates.length)
        return
      }
      if (event.key === 'Enter' || event.key === 'Tab') {
        event.preventDefault()
        choose(candidates[selected] as ChannelMember)
        return
      }
      if (event.key === 'Escape') {
        event.preventDefault()
        setDismissedAt(mention?.start)
        return
      }
    }
    // #115: ↑ in an empty composer edits your last message, as in most chat apps.
    if (event.key === 'ArrowUp' && draft === '' && !event.shiftKey && !event.altKey && !event.metaKey && !event.ctrlKey && !isImeEnter(event)) {
      const last = lastOwnEditable(state.messages, pendingWithdraw?.id)
      if (last !== undefined) {
        event.preventDefault()
        setOwnNotice(undefined)
        editFromComposer.current = true
        setEditing({ id: last.id, text: last.text })
        requestAnimationFrame(() => { logRef.current?.querySelector(`[data-message-id="${last.id}"]`)?.scrollIntoView?.({ block: 'nearest', behavior: prefersReducedMotion() ? 'auto' : 'smooth' }) })
        return
      }
    }
    // Same rule as DSH's own editor (dsh-client-ui-primitives: Enter sends unless Shift or an IME
    // is composing; keyCode 229 covers Safari/iOS, which reports composition that way).
    if (event.key === 'Enter' && !event.shiftKey && !isImeEnter(event)) {
      event.preventDefault()
      submit()
    }
  }

  return (
    <div
      ref={pageRef}
      // `membersHidden` on the page now means the whole right column (board and members) is out.
      className={[css.page, roomsHidden ? css.roomsHidden : '', sideShown ? '' : css.membersHidden, boardOpen ? css.panelOpen : '', membersAreaShown && !membersFoldedNow ? css.membersListed : ''].filter(Boolean).join(' ')}
      data-dc-scheme={scheme}
      style={{ '--bh-rooms-w': `${columnWidths.rooms}px`, '--bh-side-w': `${sideWidth}px` } as CSSProperties}
    >
      {(roomsDrawer.mounted || membersDrawer.mounted) && <button className={`${css.drawerBackdrop} bh-motion-overlay`} data-state={drawer === undefined ? 'closing' : 'open'} aria-label={t('closeDrawer')} onClick={() => setDrawer(undefined)} />}
      <nav ref={roomsRef} className={roomsDrawer.mounted ? `${css.rooms} ${css.drawerOpen} bh-motion-drawer-left` : css.rooms} data-state={roomsDrawer.mounted ? roomsDrawer.state : undefined} aria-label={t('rooms')} role={drawer === 'rooms' ? 'dialog' : undefined} aria-modal={drawer === 'rooms' ? true : undefined} tabIndex={drawer === 'rooms' ? -1 : undefined}>
        <div className={css.roomsScroll}>
          <div className={css.brandRow}>
            <span className={css.brandWordmark}>bothouse<b>.</b></span>
            {!roomsHidden && (
              <button
                type="button"
                className={css.sidebarCollapseBtn}
                title={t('collapseRooms')}
                aria-label={t('collapseRooms')}
                aria-expanded={true}
                onClick={() => { setRoomsHidden(true) }}
              >
                <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="3" width="18" height="18" rx="3" /><line x1="9" y1="3" x2="9" y2="21" /></svg>
              </button>
            )}
          </div>
          {onSelectDesktopPage !== undefined && (
            <DesktopMobileNav onSelect={(page) => { setDrawer(undefined); onSelectDesktopPage(page) }} t={t} />
          )}
          {roomFilterOpen && (
            <input
              className={css.roomInput}
              autoFocus
              value={roomFilter}
              placeholder={t('roomQuickFilterPlaceholder')}
              aria-label={t('roomQuickFilterPlaceholder')}
              onChange={(event) => { setRoomFilter(event.target.value) }}
              onKeyDown={(event) => {
                if (event.key === 'Escape') { setRoomFilter(''); setRoomFilterOpen(false) }
              }}
            />
          )}
          <div className={css.groupHead}>
            <h3 className={css.groupTitle}>{t('rooms')}</h3>
            <button type="button" className={css.iconButton} title={t('newRoom')} aria-label={t('newRoom')} onClick={() => { setNewRoom(''); setRoomError(undefined) }}>+</button>
          </div>
          {newRoom !== undefined && (
            <div className={css.roomCreate}>
              <input
                className={css.roomInput}
                autoFocus
                value={newRoom}
                maxLength={32}
                placeholder={t('newRoomPlaceholder')}
                aria-label={t('newRoom')}
                onChange={(event) => { setNewRoom(event.target.value) }}
                onKeyDown={(event) => {
                  if (event.key === 'Enter' && !isImeEnter(event)) { event.preventDefault(); submitRoom() }
                  if (event.key === 'Escape') { setNewRoom(undefined); setRoomError(undefined) }
                }}
                onBlur={() => { if ((newRoom ?? '').trim() === '') setNewRoom(undefined) }}
              />
              {/* #3121: explicit confirm/cancel; mousedown prevention keeps the input
                  focused so the row does not vanish before the click lands. */}
              <div className={css.roomCreateActions}>
                <button type="button" className={css.primaryButton} disabled={(newRoom ?? '').trim() === ''} onMouseDown={(event) => { event.preventDefault() }} onClick={submitRoom}>{t('newRoomCreate')}</button>
                <button type="button" className={css.secondaryButton} onMouseDown={(event) => { event.preventDefault() }} onClick={() => { setNewRoom(undefined); setRoomError(undefined) }}>{t('cancel')}</button>
              </div>
            </div>
          )}
          {roomError !== undefined && <div className="bh-feedback" data-tone="error" role="alert">{roomError}</div>}
          {filteredChats.map((r) => {
            const fresh = r.id === state.roomId ? 0 : state.unread?.[String(r.id)] ?? 0
            return (
              <button
                key={r.id}
                type="button"
                data-unread={fresh > 0 || undefined}
                className={[css.room, r.id === state.roomId ? css.roomActive : '', fresh > 0 ? css.roomUnread : ''].filter(Boolean).join(' ')}
                aria-current={r.id === state.roomId}
                onClick={() => { stickRef.current = true; setDrawer(undefined); void selectRoom(r.id) }}
              >
                <span className={css.hash} aria-hidden>#</span>
                <span className={css.roomLabel}>{r.name}</span>
                {fresh > 0 && <span className={css.unreadBadge} aria-label={t('roomUnread', { count: String(fresh) })}>{fresh > 99 ? '99+' : fresh}</span>}
              </button>
            )
          })}
          {matchingWorkspaces.length > 0 && (
            <div className={css.wsSection}>
              <div className={`${css.groupHead} ${css.wsGroupHead}`}>
                <button
                  type="button"
                  className={css.wsGroupToggle}
                  aria-expanded={workspacesExpanded}
                  onClick={() => { setWorkspacesExpanded(v => !v) }}
                >
                  <span className={css.wsCaret} aria-hidden>{workspacesExpanded ? '▾' : '▸'}</span>
                  <span className={css.groupTitle}>{t('workspacesGroup')}</span>
                </button>
                {runningWorkspaceCount > 0 && (
                  <span className={css.wsRunningBadge}>{t('workspacesRunning', { count: String(runningWorkspaceCount) })}</span>
                )}
              </div>
              {visibleWorkspaces.map(({ room: r, parent, active, workers, fresh, running }) => {
                const row = (
                  <button
                    key={r.id}
                    type="button"
                    data-unread={fresh > 0 || undefined}
                    className={[css.room, css.workspace, r.id === state.roomId ? css.roomActive : '', fresh > 0 ? css.roomUnread : ''].filter(Boolean).join(' ')}
                    aria-current={r.id === state.roomId}
                    title={parent !== undefined ? `${r.name} · #${parent.name}` : r.name}
                    onClick={() => { stickRef.current = true; setDrawer(undefined); void selectRoom(r.id) }}
                  >
                    {running && <span className={css.pulseAmber} aria-hidden />}
                    <span className={css.roomLabel}>{r.name}</span>
                    {parent !== undefined && <span className={css.wsParentTag} aria-hidden>{parent.name}</span>}
                    {fresh > 0 && <span className={css.unreadBadge} aria-label={t('roomUnread', { count: String(fresh) })}>{fresh > 99 ? '99+' : fresh}</span>}
                  </button>
                )
                if (endWorkspace === undefined) return row
                const wsBusy = r.free === false || active > 0 || workers.length > 0
                return (
                  <div key={r.id} className={css.dmRow}>
                    {row}
                    <button type="button" className={css.dmClose} data-ws-delete={r.id} aria-disabled={wsBusy || undefined}
                      title={wsBusy ? t('workspaceDeleteBusy', { name: r.name }) : t('workspaceDelete')} aria-label={t('workspaceDeleteNamed', { name: r.name })}
                      onClick={() => { endWorkspace(r, wsBusy) }}>×</button>
                  </div>
                )
              })}
            </div>
          )}
          <div className={`${css.groupHead} ${css.dmHead}`}>
            <h3 className={css.groupTitle}>{t('dmGroup')}</h3>
            {startDm !== undefined && <button type="button" className={css.iconButton} title={t('dmNew')} aria-label={t('dmNew')} aria-expanded={dmPicker} onClick={() => { setDmPicker(!dmPicker) }}>+</button>}
          </div>
          {dmPickerPresence.mounted && startDm !== undefined && (
            <div className={`${css.dmPicker} bh-motion-popover bh-motion-popover-down`} data-state={dmPickerPresence.state} role="menu" aria-label={t('dmPickTitle')}>
              {state.members.filter(m => m.kind !== 'human').length === 0
                ? <div className={css.dmPickNone}>{t('dmPickNone')}</div>
                : state.members.filter(m => m.kind !== 'human').map(m => (
                    <button key={m.id} type="button" role="menuitem" className={css.room} onClick={() => { setDmPicker(false); startDm(m) }}>
                      <span className={css.dmAvatar}><Avatar id={m.id} name={m.name} avatar={m.avatar} avatarVersion={m.avatarVersion} {...memberLook(m)} small /></span>
                      <span className={css.roomLabel}>{m.name}</span>
                    </button>
                  ))}
            </div>
          )}
          {dmRooms(state.rooms)
            .filter(r => {
              if (roomFilter.trim() === '') return true
              const peer = state.members.find(m => m.id === r.dm_member)
              return (peer?.name ?? r.name).toLowerCase().includes(roomFilter.trim().toLowerCase())
            })
            .map(r => {
              const peer = state.members.find(m => m.id === r.dm_member)
              const label = peer?.name ?? r.name
              const fresh = r.id === state.roomId ? 0 : state.unread?.[String(r.id)] ?? 0
              return (
                <div key={r.id} className={css.dmRow}>
                  <button
                    type="button"
                    data-unread={fresh > 0 || undefined}
                    className={[css.room, r.id === state.roomId ? css.roomActive : '', fresh > 0 ? css.roomUnread : ''].filter(Boolean).join(' ')}
                    aria-current={r.id === state.roomId}
                    data-dm-room={r.dm_member}
                    onClick={() => { stickRef.current = true; setDrawer(undefined); void selectRoom(r.id) }}
                  >
                    <span className={css.dmAvatar}><Avatar id={r.dm_member ?? ''} name={label} avatar={peer?.avatar} avatarVersion={peer?.avatarVersion} {...memberLook(peer)} small /></span>
                    <span className={css.roomLabel}>{label}</span>
                    {fresh > 0 && <span className={css.unreadBadge} aria-label={t('roomUnread', { count: String(fresh) })}>{fresh > 99 ? '99+' : fresh}</span>}
                  </button>
                  {endDm !== undefined && (
                    <button type="button" className={css.dmClose} data-dm-close={r.id} title={t('dmClose')} aria-label={t('dmCloseNamed', { name: label })} onClick={() => { endDm(r.id) }}>×</button>
                  )}
                </div>
              )
            })}
        </div>
        <button type="button" className={css.roomFootHint} onClick={() => { setRoomFilterOpen(v => !v) }}>
          <kbd className={css.roomFootHintKey} aria-hidden="true">⌘K</kbd>{' '}{t('roomQuickSwitch')}
        </button>
      </nav>
      <section
        ref={chatRef}
        className={css.chat}
        data-dragging={attach.dragging ? 'true' : undefined}
        onDragEnter={attach.onDragEnter}
        onDragOver={attach.onDragOver}
        onDragLeave={attach.onDragLeave}
        onDrop={attach.onDrop}
      >
        {attach.dragging && (
          <div className={css.dropOverlay} role="status" aria-live="polite">
            <div className={css.dropCard}>{t('dropFilesHint')}</div>
          </div>
        )}
        <header className={css.chatHead}>
          <button ref={roomsToggleRef} type="button" className={css.mobileButton} aria-label={t('showRooms')} aria-expanded={drawer === 'rooms'} onClick={() => setDrawer(drawer === 'rooms' ? undefined : 'rooms')}>☰</button>
          {roomsHidden && (
            <button type="button" className={css.panelToggle} title={t('expandRooms')} aria-label={t('expandRooms')} aria-expanded={false} onClick={() => { setRoomsHidden(false) }}>
              <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><rect x="3" y="3" width="18" height="18" rx="3" /><line x1="9" y1="3" x2="9" y2="21" /></svg>
            </button>
          )}
          {!state.guest && room !== undefined ? (
            <button
              ref={leadCardRef}
              type="button"
              className={css.roomTitleBtn}
              title={t('channelSettings')}
              aria-label={t('channelSettings')}
              onClick={() => { settingsReturnRef.current = leadCardRef.current; setDrawer(undefined); setSettingsTab('basic'); setSettingsOpen(true) }}
            >
              <span className={css.hash} aria-hidden>{dmWith !== undefined ? '@' : '#'}</span>
              <span className={css.roomName}>{dmWith !== undefined ? (state.members.find(m => m.id === dmWith)?.name ?? room?.name) : room?.name}</span>
              <span className={css.roomCaret} aria-hidden>▾</span>
            </button>
          ) : (
            <span className={css.roomTitleStatic}>
              <span className={css.hash} aria-hidden>{dmWith !== undefined ? '@' : '#'}</span>
              <span className={css.roomName}>{dmWith !== undefined ? (state.members.find(m => m.id === dmWith)?.name ?? room?.name) : room?.name}</span>
            </span>
          )}
          {!state.guest && dmWith === undefined && folders !== undefined && folders.id === folderChat && (
            folderRoom?.kind === 'workspace'
              ? <FolderLine folders={folders.data} channel={folderChatRoom?.name ?? ''} t={t} />
              : <FolderTag folders={folders.data} t={t} onOpen={() => { setFolderDialog({ id: folders.id, asking: false }) }} />
          )}
          {dmWith === undefined && (
            <button type="button" className={css.taskBoardTrigger} data-active={activeTaskCount > 0 || undefined} aria-label={t('taskBoardOpen')} aria-expanded={boardOpen} onClick={() => { toggleBoard(!boardOpen) }}>
              {activeTaskCount > 0 && <span className={css.pulseAmber} aria-hidden="true" />}
              <span>{activeTaskCount > 0 ? t('taskPillCount', { count: String(activeTaskCount) }) : t('taskPillIdle')}</span>
            </button>
          )}
          <span className={css.headSpacer} />
          {dmWith === undefined && (
            <HeadTeam
              mates={mates}
              selectedId={popout?.source.startsWith('head-') === true ? popout.id : undefined}
              lowQuotaIds={lowQuotaIds}
              t={t}
              onOpen={(id, anchor) => { togglePopout(id, anchor, 'below', `head-${id}`) }}
              onMore={showMembers}
            />
          )}
          {!state.guest && dmWith === undefined && <button type="button" className={css.inviteButton} aria-label={`+ ${t('addMember')}`} onClick={openAddMember}>{t('inviteAi')}</button>}
          {membersHidden && dmWith === undefined && (
            <button type="button" className={css.membersShowButton} title={t('membersShow')} aria-label={t('membersShow')} onClick={showMembers}>
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2" /><circle cx="9" cy="7" r="4" /><path d="M22 21v-2a4 4 0 0 0-3-3.87M16 3.13a4 4 0 0 1 0 7.75" /></svg>
            </button>
          )}
          <button ref={membersToggleRef} type="button" className={css.mobileButton} aria-label={t('showMembers')} aria-expanded={drawer === 'members'} onClick={() => setDrawer(drawer === 'members' ? undefined : 'members')}>{t('membersButton')}</button>
        </header>
        {/* #115: the log and its floating pill/undo toast share one box, so they sit just above the composer and any tray. */}
        <div className={css.logWrap}>
        <div
          ref={logRef}
          className={css.log}
          role="log"
          aria-live="polite"
          onScroll={(event) => {
            const el = event.currentTarget
            const edge = el.scrollTop + el.clientHeight >= el.scrollHeight - 40
            // #1030: the bottom of a window that dropped its newest rows is not the newest message.
            if (edge && state.hasMoreNewer === true) pageForward()
            const bottom = edge && state.hasMoreNewer !== true
            stickRef.current = bottom
            if (bottom !== atBottom) setAtBottom(bottom)
            if (bottom && unread !== undefined && !unread.seen) setUnread({ ...unread, seen: true })
            // Same 40px margin as the bottom check: near the top, page further back.
            if (el.scrollTop <= 40) pageBack()
          }}
        >
          {/* #1145: the empty-channel guide offers the same add entry, which a private chat cannot take. */}
          {firstTask && <div className={css.firstTask} data-first-task="">
            <strong>{t('firstTaskPlaceholder')}</strong>
            <span role="status">{responder ? t('firstTaskResponder', { name: responder.name }) : check ? t('firstTaskConnect') : t('guideDescScan')}</span>
            {guideUi.card === null && openGuide && <button type="button" className={css.linkButton} onClick={openGuide}>{t(responder ? 'gearGuide' : 'guideAiTitle')}</button>}
          </div>}
          {guideUi.card}
          {!firstTask && dmWith === undefined && guideUi.card === null && !visibleMembers.some(m => m.kind !== 'human') && (
            <div className={css.guide}>
              <div>{t('guideNoMembers')}</div>
              <button type="button" className={css.primaryButton} onClick={openAddMember}>{t('addMember')}</button>
            </div>
          )}
          {loadingOlder && <div className={css.olderLoading} role="status">{t('loadingOlder')}</div>}
          {visibleMessages.length === 0
            ? !firstTask && <div className={css.empty}>{dmWith !== undefined ? t('dmEmpty', { name: dmPeer?.name ?? room?.name ?? '' }) : t('empty')}</div>
            : visibleMessages.map((m, index) => [
                firstUnread === m.id
                  ? <div key={`unread-${m.id}`} className={css.unreadDivider} role="separator">{t('newMessagesDivider')}</div>
                  : null,
                pendingWithdraw?.id === m.id
                  ? <div key={m.id} className={css.withdrawnRow} data-message-id={m.id}>{t('withdrawPending')}</div>
                  : answerIds.has(m.id) ? null
                  : fromOwner(m) && m.card === null && commandLine(m.text) !== undefined
                  ? <CommandRow key={m.id} message={m} target={commandLine(m.text)?.target} command={commandLine(m.text)?.command ?? ''} answer={answers.get(m.id)} t={t} />
                  : <MessageRow
                  key={m.id}
                  enter={fresh.get(m.id)}
                  message={m}
                  // #1017: a command line or its folded answer above is no bubble to group under.
                  grouped={continues(visibleMessages[index - 1], m) && !answerIds.has(visibleMessages[index - 1]?.id ?? -1) && !(fromOwner(visibleMessages[index - 1]) && commandLine(visibleMessages[index - 1]?.text ?? '') !== undefined)}
                  member={messageMember(m)}
                  quoteAuthor={m.reply_to && !m.reply_to.deleted ? roleAuthor(m.reply_to)?.name : undefined}
                  members={visibleMembers}
                  t={t}
                  onConfigure={openModelSettings}
                  avatarOpen={popout?.source === `msg-${m.id}`}
                  cardView={cardView}
                  onCardView={chooseCardView}
                  onAvatar={(anchor) => { togglePopout(m.author, anchor, 'side', `msg-${m.id}`) }}
                  onMention={mentionFromAvatar}
                  onReview={reviewTask}
                  onDecide={decidePermission}
                  onRetry={handleRetry}
                  retrying={retryingId === m.id}
                  tasks={state.tasks ?? []}
                  focused={focusedId === m.id}
                  onReply={startReply}
                  onTask={toTask}
                  own={ownActions(m)}
                  queuedFor={queuedFor.get(m.id)}
                  taskCardShown={recordShowsCard(m)}
                  toolsOpen={toolsFor === m.id}
                  onLongPress={() => { setToolsFor(m.id) }}
                  chatRoom={room?.kind !== 'workspace' && room?.dm_member == null}
                  runFailure={failures.get(m.id)}
                  onShowRun={showRun}
                />,
              ])}
        </div>
        {pendingWithdraw !== undefined && (
          <div className={`${css.undoToast} bh-motion-popover bh-motion-popover-up`} role="status">
            <span>{t('withdrawToast')}</span>
            <button type="button" className={css.undoButton} onClick={undoWithdraw}>{t('withdrawUndo')}</button>
            <span className={css.undoBar} style={{ animationDuration: `${WITHDRAW_UNDO_MS}ms` }} aria-hidden="true" />
          </div>
        )}
        </div>
        <div className={css.working} aria-live="polite">
          {typingNames.length > 0 && <><span className={css.typingDots} aria-hidden="true"><i /><i /><i /></span>{t('workingList', { names: typingNames.join('、') })}</>}
          {queuedFor.size > 0 && <button type="button" className={css.queuedButton} title={t('queuedJump')} onClick={jumpToQueued}>{t('queuedCount', { count: queuedFor.size })}</button>}
          {/* #1616 返工（用户「回到最新按钮压住最后一行系统通知」）：放在日志下面这一行的右边，不再浮在消息上。 */}
          {(!atBottom || state.hasMoreNewer === true) && state.messages.length > 0 && (
            <button type="button" className={css.jumpLatest} onClick={scrollToLatest}>
              <span aria-hidden="true">↓</span> {t('jumpLatest')}
              {visibleUnreadCount > 0
                && <span className={css.jumpCount}>{t('jumpLatestCount', { count: visibleUnreadCount })}</span>}
            </button>
          )}
        </div>
        {/* #113/#125/#2461: questions, pending permissions, and join requests stay pinned together above the composer. */}
        <DecideTray
          questions={questions}
          permissionCount={pendingPerms.length}
          permissions={pendingPerms.length > 0 && (
            <div className={css.permTray} role="region" aria-label={t('permTray', { count: pendingPerms.length })}>
              {pendingPerms.map(m => <PermTrayItem key={m.id} message={m} author={messageMember(m)} members={visibleMembers} onMention={mentionFromAvatar} t={t} onDecide={decidePermission} />)}
            </div>
          )}
          joins={!state.guest ? (state.joins ?? []) : []}
          decideJoin={!state.guest ? decideJoin : undefined}
          t={t}
        />
        <div className={css.composer} ref={composerRef}>
          {helpOpen && <CapabilityList key={state.roomId} t={t} onClose={() => { setHelpOpen(false) }} />}
          {slashOpen && <SlashMenu commands={slashCommands} selected={slashSelected} target={commandTarget?.name} leadName={dmWith === undefined && commandTarget === undefined ? lead?.name : undefined} dmName={dmWith === undefined ? undefined : dmPeer?.name ?? room?.name} disabled={c => commandTarget === undefined && needsTarget(c)} grouped={slash === ''} t={t} onPick={runSlash} onHover={setSlashHighlight} />}
          {sendError !== undefined && <div className="bh-feedback" data-tone="error" role="alert">{sendError}</div>}
          {ownNotice !== undefined && <div className="bh-feedback" role="status">{ownNotice}</div>}
          {popupOpen && (
            <div className={`${css.mentionPopup} bh-motion-popover bh-motion-popover-up`}>
              <div className={css.mentionTitle}>
                {mention.query === '' ? t('mentionTitle') : t('mentionTitleQuery', { query: mention.query })}
              </div>
              <div role="listbox" id="channel-mention-list" aria-label={t('mentionTitle')}>
                {candidates.map((m, index) => (
                  <div
                    key={m.id}
                    id={`channel-mention-${m.id}`}
                    role="option"
                    aria-selected={index === selected}
                    className={index === selected ? `${css.mentionItem} ${css.mentionActive}` : css.mentionItem}
                    // Keep focus in the textarea so typing continues after a click.
                    onMouseDown={(event) => { event.preventDefault() }}
                    onMouseEnter={() => { setHighlight(index) }}
                    onClick={() => { choose(m) }}
                  >
                    <span className={css.memberAvatar}>
                      <Avatar id={m.id} name={m.name} avatar={m.avatar} avatarVersion={m.avatarVersion} {...memberLook(m)} small />
                      {m.online && <span className={m.error ? `${css.presence} ${css.errorPresence}` : css.presence} />}
                    </span>
                    <span className={css.mentionName}>{m.name}</span>
                    <KindTag name={m.name} kind={m.kind} cli={m.cli} t={t} />
                    <span className={css.mentionMeta} title={m.login}>
                      {m.error ? t('memberFailed') : m.login ? t('needsLogin') : busy.has(m.id) ? t('working') : m.online ? (m.kind === 'human' ? '' : `@${m.id}`) : t('offline')}
                    </span>
                  </div>
                ))}
              </div>
              <div className={css.mentionHint}>{t('mentionHint')}</div>
            </div>
          )}
          <div className={css.composerBox}>
            {replying !== undefined && (
              <div className={css.replyBar}>
                <span className={css.replyBarText}>
                  {t('replyingTo', { name: roleAuthor(replying)?.name ?? replying.name })}
                  {replyDeleted && ` · ${t('replyDeleted')}`}
                </span>
                <button type="button" className={css.replyCancel} title={t('cancelReply')} aria-label={t('cancelReply')} onClick={cancelReply}>×</button>
              </div>
            )}
            {state.roomId !== undefined && (
              <PendingAttachments
                files={pendingFiles[state.roomId] ?? []}
                removeLabel={t('removeAttachment')}
                labels={{ uploading: t('attachmentUploading'), queued: t('attachmentQueued') }}
                onRemove={(key) => removeFile(state.roomId as number, key)}
              />
            )}
            <div className={composing ? `${css.inputSurface} ${css.inputComposing}` : css.inputSurface}>
              <textarea
                ref={inputRef}
                className={css.input}
                rows={1}
                enterKeyHint="send"
                value={draft}
                disabled={state.roomId === undefined || sending[state.roomId] === true}
                placeholder={placeholder}
                role="combobox"
                aria-expanded={popupOpen || slashOpen}
                aria-controls={slashOpen ? 'channel-slash-list' : 'channel-mention-list'}
                aria-autocomplete="list"
                aria-activedescendant={popupOpen ? `channel-mention-${(candidates[selected] as ChannelMember).id}` : slashOpen ? `channel-slash-${slashSelected}` : undefined}
                onChange={(event) => {
                  const roomId = state.roomId
                  const value = event.target.value
                  if (roomId !== undefined) setDrafts(previous => ({ ...previous, [roomId]: value }))
                  setCapabilitiesDismissed(false)
                  setHelpOpen(false)
                  setCaret(event.target.selectionStart)
                  setHighlight(0)
                  setSlashHighlight(0)
                }}
                onSelect={(event) => { setCaret(event.currentTarget.selectionStart) }}
                onScroll={syncInputHighlights}
                onCompositionStart={() => setComposing(true)}
                onCompositionEnd={() => setComposing(false)}
                onKeyDown={onKeyDown}
                onPaste={attach.onPaste}
              />
              <div ref={inputHighlightsRef} className={css.inputHighlights} data-composer-highlights aria-hidden="true">
                {splitMentions(draft, visibleMembers).map((segment, index) => segment.member
                  ? <span key={index} className={`${css.mentionBadge} ${css.inputMention}`} data-mention={segment.member.id}>{segment.text}</span>
                  : segment.text)}
                {/* A final empty line must occupy the same line box as in a textarea. */}
                {'\n'}
              </div>
            </div>
            <div className={css.composerToolbar}>
              {attach.button(t('attachButton'), state.roomId === undefined || sending[state.roomId] === true)}
              <button
                type="button"
                className={css.mentionButton}
                title={t('mentionButton')}
                aria-label={t('mentionButton')}
                disabled={state.roomId === undefined || sending[state.roomId] === true}
                onClick={openPicker}
              >
                @
              </button>
              {/* Touch keyboards may not send Enter (or insert a newline instead), so the composer always
                  has a send button, as the desktop chat does; it runs the same submit as Enter. */}
              {stopping !== undefined && <span className={css.stopNote} role="status">{t(stopping.phase === 'stopping' ? 'stopPending' : 'stopDone', { name: stopping.name })}</span>}
              {stopMode ? (
                // #1017: while a bot answers and the draft is empty, the send key stops that bot's reply.
                <button
                  type="button"
                  className={`${css.sendButton} ${css.stopButton}`}
                  title={t('stopReply', { name: (stopTarget ?? stopping)?.name ?? '' })}
                  aria-label={t('stopReply', { name: (stopTarget ?? stopping)?.name ?? '' })}
                  data-phase={stopping?.phase}
                  aria-disabled={stopping?.phase === 'stopping'}
                  onMouseDown={(event) => { event.preventDefault() }}
                  onClick={stopReply}
                >
                  <svg width="14" height="14" viewBox="0 0 24 24" aria-hidden="true"><rect x="5" y="5" width="14" height="14" rx="2.5" fill="currentColor" /></svg>
                </button>
              ) : (
                <button
                  type="button"
                  className={css.sendButton}
                  title={t('sendButton')}
                  aria-label={t('sendButton')}
                  aria-busy={state.roomId !== undefined && sending[state.roomId] === true ? true : undefined}
                  disabled={state.roomId === undefined || sending[state.roomId] === true || (draft.trim() === '' && (pendingFiles[state.roomId] ?? []).length === 0)}
                  // Keep focus (and the soft keyboard) in the textarea when tapped.
                  onMouseDown={(event) => { event.preventDefault() }}
                  onClick={submit}
                >
                  <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M12 19V5m-6 6 6-6 6 6" /></svg>
                </button>
              )}
            </div>
          </div>
        </div>
      </section>
      {!roomsHidden && <ColumnResizer column="rooms" gridColumn={1} edge="end" width={columnWidths.rooms} label={t('resizeRooms')} onWidth={(w, done) => { resizeColumn('rooms', w, done) }} />}
      {sideShown && <ColumnResizer column="side" gridColumn={roomsHidden ? 2 : 3} edge="start" width={sideWidth} floor={boardOpen ? SIDE_MIN_WITH_BOARD : undefined} label={t('resizeSide')} onWidth={(w, done) => { resizeColumn('side', w, done, boardOpen ? SIDE_MIN_WITH_BOARD : undefined) }} />}
      {/* User 12-11 (「成员栏能不能跟任务版放在一起」): one right column, the task board on top (TaskBoard renders
          into the dock) and the members compressed under it, split by a bar that drags. */}
      <aside ref={membersRef} className={membersDrawer.mounted ? `${css.members} ${css.drawerOpen} bh-motion-drawer-right` : css.members} data-state={membersDrawer.mounted ? membersDrawer.state : undefined} role={drawer === 'members' ? 'dialog' : undefined} aria-modal={drawer === 'members' ? true : undefined} aria-label={t('activityPanel')} tabIndex={drawer === 'members' ? -1 : undefined} data-side-narrow={sideNarrow && drawer !== 'members' ? '' : undefined}>
        {boardOpen && <TaskBoard tasks={roomTasks} rooms={state.rooms} members={state.members} roomId={state.roomId} t={t} onClose={() => { if (drawer === 'members') setDrawer(undefined); else setBoardWanted(false) }} />}
        {boardOpen && membersAreaShown && !membersFoldedNow && <SplitResizer share={membersSplit} label={t('resizeSplit')} onShare={(share, done) => { setMembersSplit(share); if (done) saveStored(MEMBERS_SPLIT_KEY, String(share)) }} />}
        {membersAreaShown && (
          <div
            className={css.membersArea}
            data-folded={membersFoldedNow ? '' : undefined}
            style={boardOpen && !membersFoldedNow ? { flex: `0 0 ${(membersSplit * 100).toFixed(1)}%` } : undefined}
          >
            <div className={css.membersHead}>
              <button
                type="button"
                className={css.membersFold}
                aria-expanded={!membersFoldedNow}
                title={drawer === 'members' ? undefined : t(membersFoldedNow ? 'membersExpand' : 'membersCollapse')}
                disabled={drawer === 'members'}
                onClick={() => { setMembersFolded(!membersFolded) }}
              >
                <span className={css.membersFoldText}>{t('membersArea', { count: String(visibleMembers.length) })}</span>
                <span className={css.membersFoldCount} aria-hidden="true">{visibleMembers.length}</span>
                {drawer !== 'members' && <span className={css.membersChevron} aria-hidden="true">{membersFoldedNow ? '▸' : '▾'}</span>}
              </button>
              {!(boardOpen && drawer === 'members') && (
              <button
                type="button"
                className={css.sidePanelClose}
                aria-label={t('membersClose')}
                title={t('membersClose')}
                onClick={() => { if (drawer === 'members') setDrawer(undefined); else setMembersHidden(true) }}
              >
                ×
              </button>
              )}
            </div>
            {membersContent.mounted && (
              <div className={`${css.membersScroll} bh-motion-popover bh-motion-popover-down`} data-state={membersContent.state}>
                {!state.guest && drawer === 'members' && (
                  <button ref={settingsButtonRef} type="button" className={`${css.addMemberButton} ${css.settingsButton}`} disabled={room === undefined} onClick={() => { settingsReturnRef.current = membersToggleRef.current; setDrawer(undefined); setSettingsTab('basic'); setSettingsOpen(true) }}>
                    {t('channelSettings')}
                  </button>
                )}
                {memberError !== undefined && <div className="bh-feedback" data-tone="error" role="alert">{memberError}</div>}
                <MemberGroup title={t('agents', { count: String(agentMembers.length) })} members={agentMembers} busy={busy} leadId={leadId} openId={popout?.source.startsWith('list-') === true ? popout.id : undefined} onPick={pickFromList} onOpen={(m, anchor) => { togglePopout(m.id, anchor, 'side', `list-${m.id}`, m) }} t={t} />
                <MemberGroup title={t('humans', { count: String(people.length) })} members={people} busy={busy} leadId={leadId} openId={popout?.source.startsWith('list-') === true ? popout.id : undefined} onPick={pickFromList} onOpen={(m, anchor) => { togglePopout(m.id, anchor, 'side', `list-${m.id}`, m) }} t={t} />
                {!desktopEmbed && !state.guest && listAccounts !== undefined && selectAccount !== undefined && addAccount !== undefined && (
                  <AccountsCard listAccounts={listAccounts} selectAccount={selectAccount} addAccount={addAccount} roomId={state.roomId} tick={state.accountsTick ?? 0} memberCount={state.members.length} t={t} />
                )}
              </div>
            )}
          </div>
        )}
      </aside>
      {popoutMember !== undefined && popout !== undefined && (
        <MemberPopout
          key={popout.source}
          member={popoutMember}
          anchor={popout.anchor}
          placement={popout.placement}
          mate={mates.find(m => m.member.id === popoutMember.id)}
          guest={state.guest === true}
          editable={state.guest !== true && canEdit(popoutMember)}
          updateMember={updateMember}
          listModels={listModels}
          listUploadedAvatars={state.guest === true ? undefined : listUploads}
          listPersonas={listPersonas}
          memberHeartbeat={memberHeartbeat}
          setMemberHeartbeat={setMemberHeartbeat}
          access={folders?.id === folderChat ? folders?.data.access?.members.find(m => m.id === popoutMember.id) : undefined}
          folderSet={folders?.id === folderChat ? folders?.data.folder_set : undefined}
          onPickAccess={setRoomAccess === undefined || folderChat === undefined ? undefined : async (level) => { setFolders({ id: folderChat, data: await setRoomAccess(folderChat, { level, member: popoutMember.id }) }) }}
          onMention={canMention(popoutMember) ? mentionFromAvatar : undefined}
          onDm={dmWith === undefined ? startDm : undefined}
          onRemove={state.guest !== true && popoutMember.kind === 'dsh' && popoutMember.editable === true ? (m) => { closePopout(false); confirmRemove(m) } : undefined}
          onClose={closePopout}
          t={t}
        />
      )}
      <StatusBar state={state} members={visibleMembers} memberQuota={memberQuota} onLowQuotaChange={setLowQuotaIds} t={t} />
      {folderDialog !== undefined && setRoomFolders !== undefined && pickFolder !== undefined && listFolders !== undefined && recentFolders !== undefined && <FolderDialog
        key={`${folderDialog.id}-${String(folderDialog.asking)}`}
        roomId={folderDialog.id}
        folders={folders?.id === folderDialog.id ? folders.data : { workspace_path: '', extra_paths: [], folder_set: false, shared_with: [] }}
        asking={folderDialog.asking}
        actions={{ setRoomFolders, setRoomAccess, pickFolder, listFolders, recentFolders }}
        t={t}
        onClose={() => { setFolderDialog(undefined) }}
        onSaved={data => { folderSeq.current++; setFolders({ id: folderDialog.id, data }) }}
      />}
      {settingsOpen && room !== undefined && <ChannelSettingsDialog
        key={room.id}
        room={room}
        members={visibleMembers}
        initialTab={settingsTab}
        effectiveLead={room.effective_lead_id === undefined ? state.effectiveLeadId ?? state.leadId ?? '' : room.effective_lead_id ?? ''}
        renameRoom={renameRoom}
        setDispatchMode={setDispatchMode}
        setMaxRelay={setMaxRelay}
        setLead={setLead}
        setWorkspacePath={setWorkspacePath}
        renewRoom={renewRoom}
        t={t}
        onClose={() => { setSettingsOpen(false) }}
      />}
      {adding && <MemberDialog standalone={state.standalone} listClis={listClis} members={state.members} onSubmit={addMember} onClose={() => { setAdding(false) }} t={t} />}
      {guideUi.dialog}
    </div>
  )
}
