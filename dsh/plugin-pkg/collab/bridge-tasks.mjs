// #2404: the channels page's task board, progress card and teammates' busy line read
// GET /collab/api/rooms/:id/tasks. Since #1662 this plugin keeps no tasks of its own: the team
// task board lives in the bridge (board.jsonl, written by `board`). plugin.mjs reads the bridge's
// GET /team/board?done=1 (bridge/core/management_team_board.go) through Bridge.teamBoard, the
// same management client every other bridge read uses, and this module keeps the items that show
// in one channel or its workspaces, serialized as ChannelTask
// (packages/client-ui-discord/src/client/channel-source.ts).

/**
 * Bridge board state (management_team_board.go teamBoardStateName) -> ChannelTask status.
 * paused/release/on_hold are work parked by the lead: accepted with paused_at set, which the
 * page's boardGroupOf puts in the parked group. stuck needs the owner: failed is in the decide group.
 */
const STATUS = {
  running: 'accepted', waiting: 'asked', review: 'returned', stuck: 'failed', done: 'done',
  paused: 'accepted', release: 'accepted', on_hold: 'accepted',
};
const PARKED = new Set(['paused', 'release', 'on_hold']);

/**
 * board.py records pause times as RFC 3339. The board also carries local "MM-DD HH:MM"
 * and "YYYY-MM-DD HH:MM" times. A date without a year that lands in the future is last year's.
 * @returns {number | null} unix seconds
 */
export function boardTime(value, now = new Date()) {
  const text = String(value ?? '').trim();
  if (/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/.test(text)) {
    const ms = Date.parse(text);
    return Number.isNaN(ms) ? null : Math.floor(ms / 1000);
  }
  const m = /^(?:(\d{4})-)?(\d{2})-(\d{2})[ T](\d{2}):(\d{2})/.exec(text);
  if (m === null) return null;
  const year = m[1] === undefined ? now.getFullYear() : Number(m[1]);
  let at = new Date(year, Number(m[2]) - 1, Number(m[3]), Number(m[4]), Number(m[5]));
  if (m[1] === undefined && at > now) at = new Date(year - 1, Number(m[2]) - 1, Number(m[3]), Number(m[4]), Number(m[5]));
  return Math.floor(at.getTime() / 1000);
}

/** The step someone reported; null for what the bridge fills in itself (team_task_board.go teamTaskBoardHumanStatus). */
function reportedStep(status) {
  const text = String(status ?? '').trim();
  return text === '' || text === '已交接' || text.startsWith('在做：') ? null : text;
}

/** The DSH member a board name (Who / dispatcher) means: same id or same display name. */
function memberOf(name, members) {
  const key = String(name ?? '').trim().toLowerCase();
  if (key === '') return undefined;
  return members.find(m => String(m.id).toLowerCase() === key || String(m.name ?? '').trim().toLowerCase() === key);
}

/**
 * The board items that show in chat channel `chatId` (or its workspaces), as ChannelTask rows.
 * @param {object[] | undefined} items - `items` of GET /team/board; undefined (bridge down) = none
 * @param {{chatId:number, chatOf:(id:number)=>number|undefined, members:{id:string,name?:string}[]}} ctx
 *   chatOf: the chat channel a DSH room belongs to (itself for a channel), undefined for no such room
 */
export function chatTasks(items, { chatId, chatOf, members }, now = new Date()) {
  const tasks = [];
  for (const it of items ?? []) {
    // chats are "<platform>:<chat>"; a DSH room is cloud_web:room-<id> (cloudweb.mjs roomKey).
    const here = (it.chats ?? []).map(c => /^cloud_web:room-(\d+)$/.exec(String(c))).filter(Boolean).map(m => Number(m[1])).filter(id => chatOf(id) === chatId);
    if (here.length === 0) continue;
    // A workspace item names its workspace and the channel that handed it off; it belongs to the workspace.
    const room = here.find(id => id !== chatId) ?? here[0];
    const owner = memberOf(it.who, members);
    const by = memberOf(it.dispatcher || it.assigner, members);
    const paused = PARKED.has(it.state) ? (boardTime(it.paused_at, now) ?? Math.floor(now.getTime() / 1000)) : null;
    const done = it.state === 'done' ? boardTime(it.done_at, now) : null;
    const progress = typeof it.progress_at === 'number' && it.progress_at > 0 ? Math.floor(it.progress_at) : null;
    // `at` is optional on the board (team_task_board.go:37, e.g. an item first written paused); without it the
    // earliest time we do know stands in, never 0, which the page would show as 「用时 499020 小时」.
    const known = [paused, done, progress, it.returned_at ? Number(it.returned_at) : null].filter(v => typeof v === 'number' && v > 0);
    // at_ts (when the board keeps it) is the start to the second; `at` is only to the minute.
    const startTs = typeof it.at_ts === 'number' && it.at_ts > 0 ? Math.floor(it.at_ts) : null;
    const created = startTs ?? boardTime(it.at, now) ?? (known.length > 0 ? Math.min(...known) : Math.floor(now.getTime() / 1000));
    tasks.push({
      id: Number(it.id), room_id: room, parent_task: null,
      title: String(it.name || it.what || ''),
      owner: owner?.id ?? String(it.who ?? ''), owner_name: owner?.name ?? String(it.who ?? ''),
      created_by: by?.id ?? String(it.dispatcher || it.assigner || ''), created_by_name: by?.name ?? String(it.dispatcher || it.assigner || ''),
      status: STATUS[it.state] ?? 'accepted',
      next_check_at: typeof it.next_ts === 'number' && it.next_ts > 0 ? it.next_ts : null,
      assign_msg_id: null, result_msg_id: null,
      note: it.note ? String(it.note) : null,
      progress: reportedStep(it.status),
      created_at: created,
      updated_at: Math.max(created, progress ?? 0, paused ?? 0, done ?? 0, it.returned_at ?? 0),
      returned_at: it.returned_at ? Number(it.returned_at) : null,
      paused_at: paused,
    });
  }
  return tasks.sort((a, b) => b.id - a.id);
}

/** A bridge board message (platform/cloud-web/board.go ref_id "teamboard-…", cloudweb.mjs preview clientKey) was posted or edited. */
export function isBoardMessage(clientKey) {
  return typeof clientKey === 'string' && clientKey.includes(':teamboard-');
}
