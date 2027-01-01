package core

// Team mode D: a chat channel of the primary role gets workspace channels in the same
// category, so the chat channel stays free for talking with the user while big work moves
// to a workspace. Workspaces are only created on request — by the lead or by the role doing
// the work (POST /team/workspace/new, `bothouse workspace new`), never automatically: the
// first request makes 「工作区1」, later ones 「工作区n+1」 (team mode E, user 2026-10-24 on
// creating 工作区1 when the lead first sees a channel:「先不用，干活了再建」).
//
// Source: user 2026-10-24 00:50「默认给我们频道建立工作区1，我们预期是一个频道管理全部工作……
// 如果工作区1频道繁忙的话，在聊天的频道会新建工作区n+1去分配工作……这个由工作角色或者主角色决定」;
// 00:52「做成产品功能」.
//
// The parent → workspaces relation lives in <data_dir>/team_workspaces.json so any
// project of the process can answer WorkspaceParent.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// ErrNotTeamChannel: the channel cannot have workspaces (DM, thread, voice, …).
var ErrNotTeamChannel = errors.New("not a guild text channel")

// ErrTeamWorkspacePermanent marks a platform error that retrying will not fix (Discord 4xx
// other than 429: no Manage Channels permission, channel deleted; Feishu: no im:chat). Each
// platform maps its own errors to it. The chat is then not
// retried until restart (code review of PR #135, item 2: no request flood per message).
var ErrTeamWorkspacePermanent = errors.New("permanent platform error")

// ErrTeamWorkspaceNotLeadChat: "new" was asked for a channel that is not a chat channel of
// the primary role on a platform with workspaces (code review of PR #135, item 3).
var ErrTeamWorkspaceNotLeadChat = errors.New("not a chat channel of the primary role on a platform with workspaces")

// TeamWorkspaceChannels is implemented by platforms that can create workspace channels
// (Discord, Feishu, cloud_web; team mode E, user 01:26「应该支持我们现有的dsh，discord，飞书，
// 自建平台」). Naming, n+1, backfill, the on/off switch and the lead check stay in core; the
// platform of a chat is the first segment of its session key ("<platform>:<id>").
type TeamWorkspaceChannels interface {
	// TeamGuildChannels returns channelID itself and every text channel of its guild.
	// It returns ErrNotTeamChannel (wrapped) when channelID is not a guild text channel.
	TeamGuildChannels(ctx context.Context, channelID string) (self TeamChannel, all []TeamChannel, err error)
	// CreateTeamWorkspaceChannel creates a text channel named name in the same guild
	// and category as besideChannelID.
	CreateTeamWorkspaceChannel(ctx context.Context, besideChannelID, name string) (TeamChannel, error)
}

// TeamChannelGoneChecker is implemented by platforms that can tell whether one channel is
// deleted (Discord: 404 Unknown Channel). The task board asks it about an item whose chat is not
// in the guild's text-channel list — a thread (子区), forum post or DM is a chat channel too and is
// never in that list — and hides the item only when the platform says the channel is gone.
type TeamChannelGoneChecker interface {
	TeamChannelGone(ctx context.Context, channelID string) (bool, error)
}

// TeamWorkspaceClaimer is implemented by platforms whose server records which chat channel a
// workspace belongs to (cloud_web: the DSH gateway's rooms.parent_id, which its unified exit
// routes by). ClaimTeamWorkspace calls it so a handoff to a free pool workspace moves it to the
// claiming chat channel there too; the gateway refuses a workspace another chat owns.
// It returns the platform's id of this claim, which a later release names (TeamWorkspaceReleaser).
type TeamWorkspaceClaimer interface {
	ClaimTeamWorkspaceChannel(ctx context.Context, chatID, workspaceID string) (claim string, err error)
}

// TeamWorkspaceReleaser is implemented by platforms that record the owner themselves
// (cloud_web: the DSH gateway). releaseTeamWorkspace calls it when the workspace session is
// reset after its last task, so the gateway frees the workspace too (it keeps it while its own
// task count is above 0). claim is the id the claim being ended got from the platform ("" =
// unknown, release whatever claim holds it); the platform refuses a release whose claim is no
// longer the current one with ErrTeamWorkspaceStaleClaim, so a late release never frees a
// workspace claimed again meanwhile.
type TeamWorkspaceReleaser interface {
	ReleaseTeamWorkspaceChannel(ctx context.Context, workspaceID, claim string) error
}

// ErrTeamWorkspaceStaleClaim: the release named a claim that is no longer the workspace's
// current one (it was claimed again since); nothing was released.
var ErrTeamWorkspaceStaleClaim = errors.New("workspace release names an earlier claim")

// ErrTeamWorkspaceOwned: the workspace belongs to another chat channel until it finishes its
// last task; the caller picks a free workspace or creates the next one.
var ErrTeamWorkspaceOwned = errors.New("workspace belongs to another chat channel")

// ErrTeamWorkspaceCooling: the project's model is cooling down after quota exhaustion, so a
// workspace in it cannot run the task either. Every session of a project (the chat channel and
// all its workspaces) shares one quota pool: hand the task off and it lands in front of a bot
// that answers "quota reached" without doing anything, while the ten-minute watch keeps waking
// it. The caller keeps the task until the cooldown ends or hands it to another role.
// Source: 2026-10-27 橘 hit 0% at 00:35 and four tasks were still handed to 工作区1/4/5/7,
// none started; user 2026-10-27 22:17「工作区15都出来了…之前不是修了吗」and 2026-10-28
// 02:08「基本上别人不可用的」.
var ErrTeamWorkspaceCooling = errors.New("project model is cooling down after quota exhaustion")

// TeamWorkspaceRenamer is implemented by platforms that can rename a channel (Discord,
// Feishu). Core uses it once per old 「<chat name>-工作区n」 workspace to move it into the
// shared 「工作区n」 pool; without it the old name is only recognised.
type TeamWorkspaceRenamer interface {
	RenameTeamWorkspaceChannel(ctx context.Context, channelID, name string) error
}

// TeamWorkspaceShelver is implemented by platforms that keep all workspaces in one category of
// their own (Discord 「工作区」), free or in use: the user wants one 「工作区」 category, not an
// idle/busy split (2026-11-10 「他不应该专门划分空闲跟繁忙直接就工作区类别」). Core asks it to
// move every pool workspace not there yet (gatherTeamWorkspaces), and a released one; nothing is
// moved back on a claim. The category belongs to the platform (found or created by name); the
// platform's listing marks such channels Shelved, and core counts them as pool workspaces wherever
// they sit (adoption, numbering, listing). Failures only log: a workspace that cannot be moved
// stays in the pool where it is.
type TeamWorkspaceShelver interface {
	// ShelveTeamWorkspaceChannel moves workspaceID into the workspace category.
	ShelveTeamWorkspaceChannel(ctx context.Context, workspaceID string) error
}

const (
	teamWorkspaceFile   = "team_workspaces.json"
	teamWorkspacePrefix = "工作区" // naming 「工作区n」: user 00:50「工作区1」「工作区n+1」
	// teamWorkspaceBarePlat is the platform of a bare channel ID (no "<platform>:"), the
	// form team mode D's API and the unified exit already accept for Discord.
	teamWorkspaceBarePlat = "discord"
)

// 「工作区」 without a number is a name used before they were numbered. Workspaces are one
// shared pool per server/category, numbered 「工作区1..n」 with unique numbers; any chat channel
// of the category uses the first free one and the pool grows by the lowest free 「工作区n」 (#2269). The chat
// channel that handed off to a workspace last owns its record, so asks and reports go back to
// it (team mode C). Replaces the per-chat 「<chat name>-工作区n」 prefix.
var teamWorkspaceName = regexp.MustCompile(`^` + teamWorkspacePrefix + `(\d*)$`)

// teamWorkspaceLegacyName is the per-chat name used before the shared pool,
// 「<chat channel name>-工作区n」. Recorded ones are renamed into the pool (teamWorkspaceMigrate).
var teamWorkspaceLegacyName = regexp.MustCompile(`^.+-` + teamWorkspacePrefix + `(\d+)$`)

// isTeamWorkspaceName: 「工作区n」 or the old 「<chat name>-工作区n」.
func isTeamWorkspaceName(name string) bool {
	return teamWorkspaceNum(name) > 0 || teamWorkspaceLegacyName.MatchString(name)
}

// TeamWorkspace is one workspace channel of a chat channel.
type TeamWorkspace struct {
	Name    string    `json:"name"`
	ID      string    `json:"id"`
	Created time.Time `json:"created,omitzero"`
	// Owner: in TeamWorkspacePool only, the chat channel ("<platform>:<id>") the workspace
	// belongs to now; "" = free, any chat channel may claim it.
	Owner string `json:"owner,omitempty"`
	// Home: in TeamWorkspacePool only, the chat channel ("<platform>:<id>") the workspace belongs
	// to also while it is free; only that chat channel may claim it (#762). "" = never handed off.
	Home string `json:"home,omitempty"`
	// Claim: the platform's id of the claim that gave this chat the workspace
	// (TeamWorkspaceClaimer; "" = none), named by the release that ends it.
	Claim string `json:"claim,omitempty"`
	// ReleasePending: the lead's session was reset after the last task, but the platform
	// (TeamWorkspaceReleaser) has not confirmed the release yet (busy or unreachable). The record
	// stays, so asks and reports still go to this chat; the release is retried on the next reset
	// and before every claim, create or pool listing on the platform (retryTeamWorkspaceReleases).
	ReleasePending bool `json:"release_pending,omitempty"`
	// FreeAtTurnEnd: its last task in work was paused by a park that left the turn running there
	// (th ask from that turn); the workspace is given back when the turn ends
	// (freeParkedWorkspace), or by the hourly reconcile when a restart ended the turn first.
	FreeAtTurnEnd bool `json:"free_at_turn_end,omitempty"`
	// Park: the pending release comes from ParkTeamWorkspace (its tasks were paused, not
	// finished). A platform that keeps its own task count (TeamWorkspaceParker: cloud_web/DSH)
	// is asked to pause them and release; without it the plain release is tried and retried.
	Park bool `json:"park,omitempty"`
	// Open and Parked: in TeamWorkspacePool only, the handoffs to the workspace that are in
	// work (not closed, not paused) and the paused ones, from the bridge's own record. Open
	// counts a turn running there too when that is more (#699 B: a turn is work in progress
	// even with no open handoff; a claim is refused while one runs). RunningTask identifies the
	// task of those running turns when no open handoff remains and all turns belong to one task.
	Open        int `json:"open,omitempty"`
	Parked      int `json:"parked,omitempty"`
	RunningTask int `json:"running_task,omitempty"`
	// WatchDue: in TeamWorkspacePool only, the earliest check time of the ten-minute watch on
	// its tasks in work (zero: not watched by the bridge).
	WatchDue time.Time `json:"watch_due,omitzero"`
}

// teamWorkspaceBusy: a workspace with this many tasks in work counts as busy; a new handoff
// does not adopt it. One task per workspace (user 2026-10-28 approved「一个工作区同一时间只做一件活」,
// team_rules/team-mode-rules.md).
const teamWorkspaceBusy = 1

// TeamWorkspaceParker is implemented by platforms that count a workspace's tasks themselves
// (cloud_web: the DSH gateway). ParkTeamWorkspace's release asks it to mark the workspace's
// tasks in work as paused (no longer counted) and release the workspace, naming the claim
// being ended like TeamWorkspaceReleaser. An older gateway without it answers like a plain
// release (busy while tasks are in work): the release stays pending and is retried.
type TeamWorkspaceParker interface {
	ParkTeamWorkspaceChannel(ctx context.Context, workspaceID, claim string) error
}

// A workspace belongs to one chat channel at a time (team mode C, single owner): the chat that
// handed off to it owns it until the workspace finishes its last task and its session is reset
// (releaseTeamWorkspace). Meanwhile no other chat channel can claim it, so its [ask]/[report]
// always go back to that one chat (WorkspaceParent).
type teamWorkspaceState struct {
	// Parents: "<platform>:<chat channel id>" → the workspaces it owns, in creation order.
	Parents map[string][]TeamWorkspace `json:"parents"`
	// Handoffs: "<platform>:<workspace id>" → every handoff to it, oldest first, with the chat
	// channel that handed it off. An open handoff made after the workspace session's last
	// activity keeps the workspace owned through a reset (the task was not worked on yet).
	Handoffs map[string][]TeamHandoff `json:"handoffs,omitempty"`
	// Version of the record format: 1 = single owner (a Parents record means the chat owns the
	// workspace now). 0 = written before; migrated on load (teamWorkspaceMigrateOwners).
	Version int `json:"version,omitempty"`
	// Rev counts the saves, so overlapped processes (handover.go) tell newer from older.
	Rev           int64                    `json:"rev,omitempty"`
	ScriptWatches map[string][]TeamHandoff `json:"script_watches,omitempty"`
	// Tasks: task-board id → the task's state record (#699, team_task_state.go). Kept in this
	// file so a claim or a park changes a task's state and its workspace records in one write.
	Tasks map[int]TeamTask `json:"tasks,omitempty"`
}

const teamWorkspaceStateVersion = 4

// teamWorkspaceMigrateStrayParents drops ownership records held by a channel no handoff ever
// came from. A Parents key is written by a claim, so it should always be a chat that handed
// something off; a key with no handoff anywhere is a record written by hand or by a claim that
// never happened (10-28 some state files carried such a key). Left alone it decides where a
// workspace's [report] goes, and a wrong chat means the user never sees the answer.
// A key that does appear in a handoff stays: choosing between two handoff chats is what
// forwardWorkspaceExit's cross-check does, not what a one-time migration guesses.
func teamWorkspaceMigrateStrayParents(st *teamWorkspaceState) bool {
	sources := make(map[string]bool, len(st.Handoffs))
	for _, list := range st.Handoffs {
		for _, h := range list {
			if h.Chat != "" {
				sources[teamChatKey(h.Chat)] = true
			}
		}
	}
	changed := false
	for parent := range st.Parents {
		if sources[teamChatKey(parent)] {
			continue
		}
		count := len(st.Parents[parent])
		delete(st.Parents, parent)
		changed = true
		slog.Warn("team workspace: dropped an ownership record no handoff came from",
			"chat", parent, "workspaces", count)
	}
	return changed
}

// teamWorkspaceMigrateOwners upgrades a state written before single owner. Back then a Parents
// record only named the last chat that handed off and was never removed, so every workspace
// ever used would count as owned forever. A record without an open handoff (none, or all
// Closed) is the end of finished work: dropped, the workspace is free. Runs once (Version).
func teamWorkspaceMigrateOwners(st *teamWorkspaceState) bool {
	changed := false
	if st.Version < 1 {
		changed = teamWorkspaceMigrateSingleOwner(st) || changed
	}
	if st.Version < 2 {
		changed = teamWorkspaceMigrateDirtyChats(st) || changed
	}
	if st.Version < 3 {
		changed = teamWorkspaceMigrateStrayParents(st) || changed
	}
	if st.Version < 4 {
		changed = teamWorkspaceMigrateHandoffOwners(st) || changed
	}
	st.Version = teamWorkspaceStateVersion
	return changed
}

// teamWorkspaceMigrateHandoffOwners names the owner of each unfinished handoff claimed without
// one: the primary role at the claim, which is its Sender (ClaimTeamWorkspaceTask).
func teamWorkspaceMigrateHandoffOwners(st *teamWorkspaceState) bool {
	changed := false
	for _, list := range st.Handoffs {
		for i := range list {
			if h := &list[i]; h.Closed.IsZero() && h.Owner == "" && h.Sender != "" {
				h.Owner, changed = h.Sender, true
			}
		}
	}
	return changed
}

// teamWorkspaceMigrateSingleOwner drops the ownership records written before single owner.
func teamWorkspaceMigrateSingleOwner(st *teamWorkspaceState) bool {
	for parent, list := range st.Parents {
		plat, _, _ := strings.Cut(parent, ":")
		var keep []TeamWorkspace
		for _, w := range list {
			for _, h := range st.Handoffs[plat+":"+w.ID] {
				if teamHandoffOpen(h) {
					keep = append(keep, w)
					break
				}
			}
		}
		if len(keep) == 0 {
			delete(st.Parents, parent)
		} else {
			st.Parents[parent] = keep
		}
	}
	return true
}

// teamWorkspaceMigrateDirtyChats repairs handoffs whose chat is another workspace channel.
// A workspace can only be handed off from a chat channel (ClaimTeamWorkspaceFor refuses a
// workspace source, #534/PR #541), so such a record could only come from a claim made before
// that check, or from a state file written by hand. Left alone it routes [report]/[ask] into a
// workspace, where nobody reads the chat channel (10-27 工作区1 的 #678/#680 收口结果被转进
// 工作区2). Repair: point it at the chat channel that owns that workspace now; if the workspace
// is free, drop the record (its late report belongs to no chat).
func teamWorkspaceMigrateDirtyChats(st *teamWorkspaceState) bool {
	workspaceChats := workspaceChannelKeysLocked(st)
	changed := false
	// The same rule for the ownership records: a workspace channel cannot own a workspace.
	for parent := range st.Parents {
		if workspaceChats[teamChatKey(parent)] {
			delete(st.Parents, parent)
			changed = true
			slog.Warn("team workspace: dropped an ownership record held by another workspace channel", "chat", parent)
		}
	}
	for key, list := range st.Handoffs {
		plat, _, _ := strings.Cut(key, ":")
		wsID := teamChannelID(key)
		kept := make([]TeamHandoff, 0, len(list))
		for _, h := range list {
			if h.Chat == "" || !workspaceChats[h.Chat] {
				kept = append(kept, h)
				continue
			}
			changed = true
			if owner, _ := teamWorkspaceOwnerLocked(st, plat, wsID); owner != "" {
				h.Chat = owner
				kept = append(kept, h)
				continue
			}
			// No chat channel to answer: keep the task record (the pool listing counts it),
			// only drop the unusable route.
			h.Chat = ""
			kept = append(kept, h)
			slog.Warn("team workspace: cleared a handoff chat recorded from another workspace channel",
				"workspace", key)
		}
		st.Handoffs[key] = kept
	}
	return changed
}

// TeamHandoff is one task handed from a chat channel to a pool workspace.
type TeamHandoff struct {
	Chat string    `json:"chat"` // "<platform>:<chat channel id>"
	At   time.Time `json:"at,omitzero"`
	// Closed: when the task ended (the workspace session was reset after working on it).
	Closed time.Time `json:"closed,omitzero"`
	// Parked: when the task was paused (ParkTeamWorkspace: stopped at a clean point, waiting
	// for the user or someone else). A parked task does not keep the workspace: it is the chat
	// channel's to-do and is handed off again (to any free workspace) when it resumes.
	Parked time.Time `json:"parked,omitzero"`
	// The ten-minute watch (team_watch.go). Owner: who the task was handed to (a platform
	// user/bot id, mentioned in the nudge; "" = nobody is mentioned). Title: the task's short
	// name for the nudge. Due: the next check time (zero: not watched, e.g. a handoff recorded
	// before the watch existed). Renewed: renewals given for progress. Nudged: the nudge was
	// sent. ParkFails: parks that failed at the check time (retried, then reported).
	Idle   watchIdleState `json:"idle,omitzero"`
	Sender string         `json:"sender,omitempty"` // caller project
	Board  int            `json:"board,omitempty"`  // task-board item watched at turn completion
	Owner  string         `json:"owner,omitempty"`
	Title  string         `json:"title,omitempty"`
	// Name: the workspace's name at the claim (「工作区n」). The Parents record goes at the release,
	// this stays, so the task board still names the workspace of a finished task (TeamWorkspaceName).
	Name        string           `json:"name,omitempty"`
	Due         time.Time        `json:"due,omitzero"`
	Renewed     int              `json:"renewed,omitempty"`
	QuietSent   bool             `json:"quiet_sent,omitempty"`
	Stages      *workspaceStages `json:"stages,omitempty"`
	BusyRenewed int              `json:"busy_renewed,omitempty"` // renewals given only because a session was busy
	BgRenewed   int              `json:"bg_renewed,omitempty"`   // renewals running given only because native background work was live
	Nudged      bool             `json:"nudged,omitempty"`
	ParkFails   int              `json:"park_fails,omitempty"`
	// AutoResumed: a check found no progress once and, instead of parking, stopped the stuck turn
	// and woke the workspace to continue; the next no-progress check parks.
	AutoResumed bool `json:"auto_resumed,omitempty"`
	// Since: the start of the window being checked (zero: Due - watchCheckAfter, or At if later).
	// #699 design §4: the channel-history read and its ReadFails retry are gone; progress is the
	// turn fact and the journal, which cannot fail to read.
	Since time.Time `json:"since,omitzero"`
	// CheckEvery: the check time the workspace estimated for this task, held
	// between the watch bounds (checkAfter); zero: the global check time.
	CheckEvery time.Duration `json:"check_every,omitempty"`
}

// teamHandoffOpen: the handoff is in work (neither closed nor paused).
func teamHandoffOpen(h TeamHandoff) bool { return h.Closed.IsZero() && h.Parked.IsZero() }

// teamWorkspaceCountsLocked returns the open and the paused handoffs to workspace key
// ("<platform>:<workspace id>"); caller holds teamWorkspaceStore.mu.
func teamWorkspaceCountsLocked(st *teamWorkspaceState, key string) (open, parked int) {
	for _, h := range st.Handoffs[key] {
		switch {
		case !h.Closed.IsZero():
		case !h.Parked.IsZero():
			parked++
		default:
			open++
		}
	}
	return open, parked
}

type teamWorkspaces struct {
	mu       sync.Mutex
	inflight map[string]bool  // chat keys with an operation running (one per chat at a time)
	failed   map[string]error // chat keys with a permanent platform error, not retried until restart
}

func newTeamWorkspaces() *teamWorkspaces {
	return &teamWorkspaces{inflight: map[string]bool{}, failed: map[string]error{}}
}

// teamWorkspaceStore serializes every read/write of the state files of this process.
// cache[path] is always the state as last read from or written to disk (committed[path], its
// bytes; nil: there was no file). A save that fails puts the cache back to that state, so a
// failed write never leaves in memory what the file does not hold, and never makes the next
// read go back to a disk that may not read (#715 review of #1632).
var teamWorkspaceStore struct {
	mu        teamWorkspaceMutex
	cache     map[string]*teamWorkspaceState // path → state
	committed map[string][]byte              // path → bytes of the cached state on disk
	stamp     map[string]os.FileInfo         // path → the file as last looked at (nil: look again)
}

// teamWorkspaceMutex takes up, at each Lock, what another process saved meanwhile. After a restart
// the retiring processes and the new one all write this file; each wrote its own cached copy
// back whole and dropped the others' claims, pauses and owners (#2536, 12-07 20:46).
type teamWorkspaceMutex struct{ sync.Mutex }

func (m *teamWorkspaceMutex) Lock() {
	m.Mutex.Lock()
	for path, cur := range teamWorkspaceStore.cache {
		fi, err := os.Stat(path)
		if err != nil {
			continue
		}
		if old := teamWorkspaceStore.stamp[path]; old != nil && os.SameFile(old, fi) && old.ModTime().Equal(fi.ModTime()) && old.Size() == fi.Size() {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		teamWorkspaceStore.stamp[path] = fi
		if bytes.Equal(raw, teamWorkspaceStore.committed[path]) {
			continue
		}
		// An older save (or one by a version without Rev) does not replace what is known here.
		if st, _, err := parseTeamWorkspaceState(raw); err == nil && st.Rev >= cur.Rev {
			teamWorkspaceStore.cache[path], teamWorkspaceStore.committed[path] = st, raw
		}
	}
}

func teamWorkspacePath(dataDir string) string {
	return filepath.Join(dataDir, teamWorkspaceFile)
}

// loadTeamWorkspacesLocked returns the cached state for path; caller holds teamWorkspaceStore.mu.
// Only a file that does not exist is an empty state. A file that cannot be read or does not
// parse is an error and nothing is cached: read as empty, every workspace would look free and
// the next save would write that over the records the file holds. The file is left as it is.
func loadTeamWorkspacesLocked(path string) (*teamWorkspaceState, error) {
	if st := teamWorkspaceStore.cache[path]; st != nil {
		return st, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("team workspace: read %s: %w", path, err)
	}
	if err != nil {
		raw = nil
	}
	st, migrated, err := parseTeamWorkspaceState(raw)
	if err != nil {
		return nil, fmt.Errorf("team workspace: %s does not parse, left untouched: %w", path, err)
	}
	teamWorkspaceCacheLocked(path, st, raw)
	if migrated {
		slog.Info("team workspace: state upgraded", "path", path, "version", st.Version)
		if err := saveTeamWorkspacesLocked(path, st); err != nil {
			slog.Warn("team workspace: save upgraded state", "path", path, "error", err)
			// The save put the cache back to the file as read; use that.
			return teamWorkspaceStore.cache[path], nil
		}
	}
	return st, nil
}

// parseTeamWorkspaceState decodes a state file (nil: no file yet) and applies the format
// migrations in memory; migrated reports whether they changed it.
func parseTeamWorkspaceState(raw []byte) (st *teamWorkspaceState, migrated bool, err error) {
	st = &teamWorkspaceState{Parents: map[string][]TeamWorkspace{}, Version: teamWorkspaceStateVersion}
	if raw == nil {
		return st, false, nil
	}
	st.Version = 0
	if err := json.Unmarshal(raw, st); err != nil {
		return nil, false, err
	}
	if st.Parents == nil {
		st.Parents = map[string][]TeamWorkspace{}
	}
	return st, teamWorkspaceMigrateOwners(st), nil
}

func teamWorkspaceCacheLocked(path string, st *teamWorkspaceState, raw []byte) {
	if teamWorkspaceStore.cache == nil {
		teamWorkspaceStore.cache = map[string]*teamWorkspaceState{}
		teamWorkspaceStore.committed = map[string][]byte{}
	}
	if teamWorkspaceStore.stamp == nil {
		teamWorkspaceStore.stamp = map[string]os.FileInfo{}
	}
	delete(teamWorkspaceStore.stamp, path)
	teamWorkspaceStore.cache[path] = st
	teamWorkspaceStore.committed[path] = raw
}

// saveTeamWorkspacesLocked writes st as the state of path in one atomic file write: that write
// is the commit point of every change made under one hold of teamWorkspaceStore.mu (workspace
// records and task states alike). On failure the file is unchanged and the cache is put back to
// it, dropping the caller's in-memory changes; the caller returns the error.
func saveTeamWorkspacesLocked(path string, st *teamWorkspaceState) error {
	if cur := teamWorkspaceStore.cache[path]; cur != nil && cur.Rev > st.Rev {
		st.Rev = cur.Rev
	}
	st.Rev++
	out, err := json.MarshalIndent(st, "", "  ")
	if err == nil {
		if err = os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
			err = AtomicWriteFile(path, out, 0o600)
		}
	}
	if err != nil {
		teamWorkspaceRollbackLocked(path)
		return err
	}
	teamWorkspaceCacheLocked(path, st, out)
	return nil
}

// teamWorkspaceRollbackLocked puts the cache of path back to the state last read or written.
// Those bytes parsed when they were cached, so this does not fail; with nothing cached the next
// load reads the file.
func teamWorkspaceRollbackLocked(path string) {
	raw, ok := teamWorkspaceStore.committed[path]
	if !ok {
		delete(teamWorkspaceStore.cache, path)
		return
	}
	st, _, err := parseTeamWorkspaceState(raw)
	if err != nil {
		delete(teamWorkspaceStore.cache, path)
		delete(teamWorkspaceStore.committed, path)
		return
	}
	teamWorkspaceStore.cache[path] = st
}

// teamChatKey normalizes "<platform>:123", "<platform>:123:user" to "<platform>:123" and a
// bare Discord "123" to "discord:123". Scheduled cron/timer side turns carry a
// "#cron:<id>"/"#timer:<id>" suffix, possibly after a workspace path prefix; drop both so
// goal-review replies match the task board chat (the same key turns run under).
func teamChatKey(channel string) string {
	channel = sessionOfInteractiveKey(channel)
	channel, _, _ = strings.Cut(channel, "#cron:")
	channel, _, _ = strings.Cut(channel, "#timer:")
	if !strings.Contains(channel, ":") {
		return teamWorkspaceBarePlat + ":" + channel
	}
	return chatOf(channel)
}

func teamChannelID(chatKey string) string {
	_, id, _ := strings.Cut(chatKey, ":")
	return id
}

// workspaceParentLocked returns the canonical parent chat key for key when st
// records it as a child workspace, ignoring parents that are themselves workspaces.
func workspaceParentLocked(st *teamWorkspaceState, key string) (string, bool) {
	if st == nil || key == "" {
		return "", false
	}
	normKey := teamChatKey(key)
	plat, _, _ := strings.Cut(normKey, ":")
	id := teamChannelID(normKey)
	workspaces := workspaceChannelKeysLocked(st)
	for parent, list := range st.Parents {
		if p, _, _ := strings.Cut(parent, ":"); p != plat {
			continue
		}
		// A workspace channel never owns another workspace: its [report] would land there.
		if workspaces[teamChatKey(parent)] {
			continue
		}
		for _, w := range list {
			if w.ID == id {
				return parent, true
			}
		}
	}
	return "", false
}

// WorkspaceParent returns the chat channel a workspace channel belongs to. channelID may be
// a bare Discord channel ID or a session key ("discord:<id>[:user]"); parentID has the same
// form as the input (bare ID in, bare ID out). ok is false for channels that are not a
// recorded workspace. Used by the unified exit (team mode C).
func (e *Engine) WorkspaceParent(channelID string) (parentID string, ok bool) {
	if e == nil || e.dataDir == "" || channelID == "" {
		return "", false
	}
	path := teamWorkspacePath(e.dataDir)
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(path)
	if err != nil {
		slog.Error("team workspace: state unreadable; owner unknown", "channel", teamChatKey(channelID), "error", err)
		return "", false
	}
	parent, found := workspaceParentLocked(st, channelID)
	if !found {
		return "", false
	}
	if strings.Contains(channelID, ":") {
		return parent, true
	}
	return teamChannelID(parent), true
}

// workspaceChannelKeysLocked returns every channel key the state knows as a workspace: a handoff
// target, or an entry of a chat channel's Parents list. Caller holds teamWorkspaceStore.mu.
func workspaceChannelKeysLocked(st *teamWorkspaceState) map[string]bool {
	out := make(map[string]bool, len(st.Handoffs))
	for key := range st.Handoffs {
		out[key] = true
	}
	for parent, list := range st.Parents {
		plat, _, _ := strings.Cut(teamChatKey(parent), ":")
		for _, w := range list {
			out[plat+":"+w.ID] = true
		}
	}
	return out
}

// teamHandoffID names one handoff of a workspace: its claim time. A role process started while the
// handoff is in work carries it as CC_HANDOFF (roleSessionEnv) and `bothouse send` passes it on.
func teamHandoffID(h TeamHandoff) string {
	if h.At.IsZero() {
		return ""
	}
	return strconv.FormatInt(h.At.UnixNano(), 10)
}

// Read the previous claim and current work from the same workspace snapshot.
func workspaceClaims(e *Engine, sessionKey, previousID string) (claims []TeamHandoff, previous TeamHandoff) {
	if e == nil || e.dataDir == "" || sessionKey == "" {
		return nil, previous
	}
	key := teamChatKey(sessionKey)
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		slog.Error("workspace: cannot read active handoffs", "workspace", key, "error", err)
		return nil, previous
	}
	for _, h := range st.Handoffs[key] {
		id := teamHandoffID(h)
		if id == "" {
			continue
		}
		if id == previousID {
			previous = h
		}
		if teamHandoffOpen(h) {
			claims = append(claims, h)
		}
	}
	return claims, previous
}

func (e *Engine) workspaceOpenHandoffs(sessionKey string) []TeamHandoff {
	claims, _ := workspaceClaims(e, sessionKey, "")
	return claims
}

func (e *Engine) workspaceOpenHandoffIDs(sessionKey string) []string {
	var ids []string
	for _, claim := range e.workspaceOpenHandoffs(sessionKey) {
		ids = append(ids, teamHandoffID(claim))
	}
	return ids
}

// workspaceHandoffID is the task a role process started now in sessionKey belongs to: the newest
// handoff in work in that workspace, "" when there is none (or sessionKey is not a workspace).
func (e *Engine) workspaceHandoffID(sessionKey string) string {
	ids := e.workspaceOpenHandoffIDs(sessionKey)
	if len(ids) == 0 {
		return ""
	}
	return ids[len(ids)-1]
}

// staleHandoffEnv: a live role process of sessionKey that carries handoff id (CC_HANDOFF, fixed
// when it started) was started outside every task now in work in its workspace: before the
// claim (someone talked to the role in the free workspace, a timer of an ended task woke it), or
// for a task that has since ended. The turn that starts now is on the task in work, so the
// process is started again with that task's id; otherwise the task's own attachments would be
// held back as an older task's.
func (e *Engine) staleHandoffEnv(sessionKey, id string) bool {
	ids := e.workspaceOpenHandoffIDs(sessionKey)
	return len(ids) > 0 && !slices.Contains(ids, id)
}

// freshForNewTask gives a workspace session an empty context when the task it was on has ended and a
// later one is in work there: one task, one conversation. A workspace that is released between tasks is
// reset anyway (ResetTeamWorkspaceSessions); this covers a workspace handed its next task before that,
// where the new task would re-read the whole previous one on every step. Reports whether it did; the
// caller saves the session.
func freshForNewTask(e *Engine, session *Session, sessionKey string) bool {
	session.mu.Lock()
	had := session.TaskHandoff
	session.mu.Unlock()
	claims, previous := workspaceClaims(e, sessionKey, had)
	if len(claims) == 0 {
		return false
	}
	newest := claims[len(claims)-1]
	session.mu.Lock()
	session.TaskHandoff = teamHandoffID(newest)
	session.mu.Unlock()
	if had == "" || !previous.At.IsZero() && teamHandoffOpen(previous) {
		return false
	}
	hadAt, err := strconv.ParseInt(had, 10, 64)
	if err != nil || newest.At.UnixNano() <= hadAt {
		return false // the later task ended first; this one goes on in the same conversation
	}
	// th ask parks the task. If th again reclaims it while the asking turn is
	// still running, only CC_HANDOFF changes. staleHandoffEnv restarts the
	// process with that new claim, resuming the same model conversation.
	if !previous.Parked.IsZero() && previous.Closed.IsZero() &&
		previous.Board > 0 && previous.Board == newest.Board &&
		previous.Chat != "" && previous.Chat == newest.Chat {
		return false
	}
	id := session.GetAgentSessionID()
	if id == "" || id == ContinueSession {
		return false
	}
	session.SetAgentSessionID("", "")
	session.TakeHandoffFrom()
	slog.Info("team workspace: new task, starting a fresh conversation", "session_key", sessionKey, "old_agent_session", id)
	return true
}

// WorkspaceLastChat returns the chat channel of the latest handoff to workspace channelID
// (same id form as WorkspaceParent). It covers a workspace that is no longer owned because
// its task was parked or closed while a turn there was still running: that turn's late
// [report]/[ask] still belongs to that chat (10-26 工作区6 事故).
func (e *Engine) WorkspaceLastChat(channelID string) (parentID string, ok bool) {
	if e == nil || e.dataDir == "" || channelID == "" {
		return "", false
	}
	key := teamChatKey(channelID)
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		slog.Error("team workspace: state unreadable", "channel", key, "error", err)
		return "", false
	}
	hs := st.Handoffs[key]
	// Never answer with another workspace channel: its [report] would land where the user does
	// not read it. teamWorkspaceMigrateDirtyChats repairs those records; this guards a state
	// loaded before the repair.
	// The scan goes back over every recorded handoff, so one empty chat (left by
	// teamWorkspaceMigrateDirtyChats when the workspace was free) does not cut the fallback.
	workspaces := workspaceChannelKeysLocked(st)
	for i := len(hs) - 1; i >= 0; i-- {
		if hs[i].Chat == "" {
			continue
		}
		if workspaces[teamChatKey(hs[i].Chat)] {
			continue
		}
		parent := hs[i].Chat
		if strings.Contains(channelID, ":") {
			return parent, true
		}
		return teamChannelID(parent), true
	}
	return "", false
}

// TeamWorkspacesOf returns the recorded workspaces of a chat channel (bare ID or session key).
func (e *Engine) TeamWorkspacesOf(channel string) []TeamWorkspace {
	if e == nil || e.dataDir == "" {
		return nil
	}
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		slog.Error("team workspace: state unreadable", "channel", channel, "error", err)
		return nil
	}
	return append([]TeamWorkspace(nil), st.Parents[teamChatKey(channel)]...)
}

// isTeamWorkspaceChat: session (a session key, chat key or bare channel ID) is a workspace
// channel in the team_workspaces.json record: a chat owns it now (WorkspaceParent) or it was
// handed a task before (Handoffs; a released workspace leaves Parents but is still a workspace).
// Big cards (who-is-doing-what board, progress card, 📋 task card) only go to workspace channels
// (user, 2026-10-26: 「那个任务卡只在工作区显示，任何非其他工作区都不要显示太大，太占位置了」).
func (e *Engine) isTeamWorkspaceChat(session string) bool {
	if e != nil && e.workspaceChatForTest != nil {
		return e.workspaceChatForTest(session)
	}
	if e == nil || e.dataDir == "" || session == "" {
		return false
	}
	key := teamChatKey(session)
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		slog.Error("team workspace: state unreadable", "channel", key, "error", err)
		return false
	}
	return isTeamWorkspaceChannelLocked(st, key, "")
}

// isTeamWorkspaceChannelLocked separates channel identity from its current owner.
// Release keeps Handoffs; a platform name also identifies workspaces with no history.
// Used by both new and claim. Caller holds teamWorkspaceStore.mu.
func isTeamWorkspaceChannelLocked(st *teamWorkspaceState, chat, name string) bool {
	plat, id, _ := strings.Cut(chat, ":")
	owner, _ := teamWorkspaceOwnerLocked(st, plat, id)
	return owner != "" || len(st.Handoffs[chat]) > 0 || isTeamWorkspaceName(name)
}

// isTeamChat: session (a session key, chat key or bare channel ID) is a team chat channel: one
// that owns workspaces now (Parents), that handed a task to a workspace before (Handoffs' chat;
// kept after its last workspace is released, so the answer does not flip), or the main chat the
// setup wizard bound the roles to (teamMainChat). Its pinned task-board summary stays (user chose
// A, 2026-10-26 10:47: 聊天频道置顶的任务板总表保留), but it gets no other big card. A channel that
// is neither this nor a workspace (isTeamWorkspaceChat), e.g. a side chat channel, gets none.
func (e *Engine) isTeamChat(session string) bool {
	if e == nil || e.dataDir == "" || session == "" {
		return false
	}
	key := teamChatKey(session)
	if teamMainChat(e.dataDir) == key {
		return true
	}
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		slog.Error("team workspace: state unreadable", "channel", key, "error", err)
		return false
	}
	if _, ok := st.Parents[key]; ok {
		return true
	}
	for _, list := range st.Handoffs {
		for _, h := range list {
			if h.Chat != "" && teamChatKey(h.Chat) == key {
				return true
			}
		}
	}
	return false
}

// TeamWorkspaceName returns the name (「工作区n」) of workspace ws ("<platform>:<id>"): its record
// under the chat that owns it now, else the name at its latest handoff (a released workspace, e.g.
// one whose last task is done today); "" when none is recorded. Only names, never the id: the
// task board shows it to users (#597 G36).
func (e *Engine) TeamWorkspaceName(ws string) string {
	if e == nil || e.dataDir == "" || ws == "" {
		return ""
	}
	key := teamChatKey(ws)
	plat, id, _ := strings.Cut(key, ":")
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		slog.Error("team workspace: state unreadable", "workspace", key, "error", err)
		return ""
	}
	if owner, w := teamWorkspaceOwnerLocked(st, plat, id); owner != "" && w.Name != "" {
		return w.Name
	}
	hs := st.Handoffs[key]
	for i := len(hs) - 1; i >= 0; i-- {
		if hs[i].Name != "" {
			return hs[i].Name
		}
	}
	return ""
}

// SetTeamWorkspaces turns team mode D on or off. It only acts on the primary role
// (team_status_inject) and creates nothing by itself.
func (e *Engine) SetTeamWorkspaces(on bool) {
	t := e.team
	if t == nil {
		return
	}
	t.mu.Lock()
	t.workspacesEnabled = on
	t.mu.Unlock()
	if !on || !e.isTeamLead() {
		e.teamWS = nil
		return
	}
	e.ensureTeamWS()
}

var teamWSInitMu sync.Mutex

// ensureTeamWS gives e the in-process workspace operation state (the workspace records
// themselves are in the shared team_workspaces.json).
func (e *Engine) ensureTeamWS() {
	teamWSInitMu.Lock()
	defer teamWSInitMu.Unlock()
	if e.teamWS == nil {
		e.teamWS = newTeamWorkspaces()
	}
}

// teamWorkspacesOn: team_workspaces is a team setting. It is on when this project or another
// member of the same team (same team_status_dir) has it on (config; default on), so a lead
// whose own project turned it off keeps the workspaces the team had.
func (e *Engine) teamWorkspacesOn() bool {
	on := func(x *Engine) bool {
		t := x.team
		if t == nil {
			return false
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		return t.workspacesEnabled
	}
	if e.team == nil {
		return false
	}
	if on(e) {
		return true
	}
	dir := e.teamStatusDir()
	for _, x := range e.watchEngines() {
		if x != e && x.teamStatusDir() == dir && on(x) {
			return true
		}
	}
	return false
}

// teamWorkspacePlatform returns the platform of chat ("<platform>:<id>") when it can have
// workspaces.
func (e *Engine) teamWorkspacePlatform(chat string) (TeamWorkspaceChannels, bool) {
	name, _, found := strings.Cut(chat, ":")
	if !found || name == "" {
		return nil, false
	}
	p, ok := e.platformForName(name).(TeamWorkspaceChannels)
	return p, ok
}

// teamLeadChats lists the distinct parent chats of the lead's loaded sessions on platforms
// that support team workspaces. Channel folders hold their sessions in the workspace pool.
func (e *Engine) teamLeadChats() []string {
	seen := map[string]bool{}
	var out []string
	for _, manager := range e.allSessionManagers() {
		for _, key := range manager.UserKeys() {
			chat := chatOf(key)
			if seen[chat] {
				continue
			}
			seen[chat] = true
			if _, ok := e.teamWorkspacePlatform(chat); ok && !e.isTeamWorkspaceChat(chat) {
				out = append(out, chat)
			}
		}
	}
	return out
}

// isTeamLeadChat assumes the caller has checked platform support. Without recorded workspaces,
// a channel-folder chat is recognized while its lead session is loaded. The lead's active turn
// keeps it loaded, and it can be reaped once idle. Recorded workspaces identify the parent
// even after the channel-folder session is reaped.
func (e *Engine) isTeamLeadChat(chat string) bool {
	return len(e.TeamWorkspacesOf(chat)) > 0 || slices.Contains(e.teamLeadChats(), chat)
}

var teamWorkspaceOpMu sync.Mutex

var errTeamIsWorkspace = errors.New("channel is a workspace")

// ErrTeamWorkspaceBusy: an operation for the same chat channel is already running.
var ErrTeamWorkspaceBusy = errors.New("a workspace is already being created for this chat channel")

// NewTeamWorkspace creates the next workspace of the chat channel of sessionKey: 「工作区1」
// when it has none (or adopts an unclaimed one), else 「工作区n+1」. Called from a workspace
// channel, it adds to that workspace's chat channel. Only one call per chat channel runs at
// a time (ErrTeamWorkspaceBusy), and after a permanent platform error the chat is not
// retried until restart, so the platform's failure note (Feishu) goes out once (code review
// of PR #139, item 2).
func (e *Engine) NewTeamWorkspace(sessionKey string) (parent string, w TeamWorkspace, err error) {
	ws := e.teamWS
	if ws == nil {
		return "", TeamWorkspace{}, fmt.Errorf("team workspaces are off for project %q (team_workspaces, lead only)", e.name)
	}
	if _, ok := e.teamWorkspacePlatform(chatOf(sessionKey)); !ok {
		return "", TeamWorkspace{}, fmt.Errorf("team workspace: session key %q: %w", sessionKey, ErrTeamWorkspaceNotLeadChat)
	}
	chat := chatOf(sessionKey)
	if p, ok := e.WorkspaceParent(chat); ok {
		chat = p
	}
	if !e.isTeamLeadChat(chat) {
		return chat, TeamWorkspace{}, fmt.Errorf("team workspace: %s: %w", chat, ErrTeamWorkspaceNotLeadChat)
	}
	ws.mu.Lock()
	if ferr := ws.failed[chat]; ferr != nil {
		ws.mu.Unlock()
		return chat, TeamWorkspace{}, fmt.Errorf("team workspace: %s: failed earlier, restart to retry: %w", chat, ferr)
	}
	if ws.inflight[chat] {
		ws.mu.Unlock()
		return chat, TeamWorkspace{}, fmt.Errorf("team workspace: %s: %w", chat, ErrTeamWorkspaceBusy)
	}
	ws.inflight[chat] = true
	ws.mu.Unlock()
	// Cleared by defer so a panic in platform code (recovered by net/http) does not leave
	// the chat busy until restart.
	defer func() {
		ws.mu.Lock()
		delete(ws.inflight, chat)
		ws.mu.Unlock()
	}()
	list, created, err := e.teamWorkspaceOp(chat, true)
	if errors.Is(err, ErrTeamWorkspacePermanent) {
		ws.mu.Lock()
		ws.failed[chat] = err
		ws.mu.Unlock()
		slog.Warn("team workspace: permanent failure, not retrying until restart", "chat", chat, "error", err)
	}
	if err == nil && created == nil {
		// Adopted an existing unclaimed 「工作区n」: that is the workspace of this request.
		if len(list) > 0 {
			return chat, list[len(list)-1], nil
		}
		return chat, TeamWorkspace{}, fmt.Errorf("team workspace: %s: nothing created", chat)
	}
	if errors.Is(err, errTeamIsWorkspace) {
		err = fmt.Errorf("team workspace: %s is itself a workspace channel; call this from its chat channel", chat)
	}
	if err != nil {
		return chat, TeamWorkspace{}, err
	}
	return chat, *created, nil
}

// teamWorkspaceOp reconciles chat's recorded workspaces with the guild and then either ensures
// 「工作区1」 (next=false) or creates the next 「工作区n+1」 (next=true). It returns the
// workspaces after the operation and the one it created (nil if none).
func (e *Engine) teamWorkspaceOp(chat string, next bool) ([]TeamWorkspace, *TeamWorkspace, error) {
	plat, ok := e.teamWorkspacePlatform(chat)
	if !ok || e.dataDir == "" {
		return nil, nil, fmt.Errorf("team workspace: %s: no platform with workspaces or no data dir", chat)
	}
	// One operation at a time, from listing the guild to saving, so two calls never both
	// create 「工作区1」 or read a guild listing taken before the other's create.
	teamWorkspaceOpMu.Lock()
	defer teamWorkspaceOpMu.Unlock()
	e.retryTeamWorkspaceReleases(chat)
	ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
	defer cancel()
	self, guild, err := plat.TeamGuildChannels(ctx, teamChannelID(chat))
	if err != nil {
		return nil, nil, err
	}
	var beside string
	self, beside = teamWorkspacePoolHome(self, guild)
	guild = e.teamWorkspaceMigrate(ctx, chat, plat, self, guild)
	if e.gatherTeamWorkspaces(ctx, plat, self, guild) {
		if _, again, err := plat.TeamGuildChannels(ctx, teamChannelID(chat)); err == nil {
			guild = again
		}
	}

	path := teamWorkspacePath(e.dataDir)
	list, name, changed, adopted, err := teamWorkspacePlan(path, chat, self, guild, next)
	if err != nil {
		return nil, nil, err
	}
	// Adopting a pool workspace is a handoff: tell a platform that records the parent itself.
	if c, ok := plat.(TeamWorkspaceClaimer); ok && adopted != "" {
		claim, err := c.ClaimTeamWorkspaceChannel(ctx, self.ID, adopted)
		if err != nil {
			return nil, nil, fmt.Errorf("team workspace: %s: claim %s: %w", chat, adopted, err)
		}
		for i := range list {
			if list[i].ID == adopted {
				list[i].Claim = claim
			}
		}
	}
	// Persist reconciling/adoption before the create, so a failed create keeps it.
	if changed {
		if err := teamWorkspaceStoreList(path, chat, list); err != nil {
			return list, nil, fmt.Errorf("team workspace: save state: %w", err)
		}
	}
	if name == "" {
		return list, nil, nil
	}
	// The platform request runs without teamWorkspaceStore.mu, so WorkspaceParent (reply path,
	// team mode C) never waits on the network; teamWorkspaceOpMu keeps operations serial.
	c, err := plat.CreateTeamWorkspaceChannel(ctx, beside, name)
	if err != nil {
		return list, nil, err
	}
	created := &TeamWorkspace{Name: c.Name, ID: c.ID, Created: time.Now().UTC(), Claim: c.Claim}
	list = append(list, *created)
	if err := teamWorkspaceStoreList(path, chat, list); err != nil {
		return list, created, fmt.Errorf("team workspace: save state: %w", err)
	}
	return list, created, nil
}

// teamWorkspacePoolHome returns self with ParentID set to the category of the shared pool, and
// the channel a new workspace is created beside. All chat channels share one 「工作区1..n」
// pool; a chat channel in another category (or none) must not start a second pool there.
// The pool lives in the category holding the most 「工作区n」 channels; with none, in self's.
// A shelved workspace (in the platform's workspace category, TeamWorkspaceShelver) votes for no
// category: that category is the platform's to fill, so it never becomes the pool home here.
// 来源：2026-10-28 无分类聊天频道 15:08 又建了一个「工作区1」（编号只数本分类），用户「这个是一个严重问题」。
func teamWorkspacePoolHome(self TeamChannel, guild []TeamChannel) (TeamChannel, string) {
	count := map[string]int{}
	first := map[string]TeamChannel{}
	for _, c := range guild {
		if c.ID == self.ID || c.Shelved || teamWorkspaceNum(c.Name) <= 0 {
			continue
		}
		count[c.ParentID]++
		if f, ok := first[c.ParentID]; !ok || teamWorkspaceNum(c.Name) < teamWorkspaceNum(f.Name) {
			first[c.ParentID] = c
		}
	}
	best, n := "", 0
	for parent, k := range count {
		if k > n || (k == n && teamWorkspaceNum(first[parent].Name) < teamWorkspaceNum(first[best].Name)) {
			best, n = parent, k
		}
	}
	if n == 0 || best == self.ParentID {
		return self, self.ID
	}
	self.ParentID = best
	return self, first[best].ID
}

// inPool: the guild channel c is a member of the pool of self (a chat channel, or the pool home
// teamWorkspacePoolHome returned): a 「工作区n」 in self's category, or one the platform keeps in
// its workspace category (Shelved, TeamWorkspaceShelver). Shelved channels are recognized by the
// platform, not by a category name here: Feishu and cloud_web never set Shelved.
func inPool(c, self TeamChannel) bool {
	return c.ParentID == self.ParentID || c.Shelved
}

// gatherTeamWorkspaces moves every pool workspace of self (the pool home) that is not in the
// platform's workspace category yet into it (TeamWorkspaceShelver), in use or free; there is no
// separate place for idle ones. It reports whether it moved any, so the caller lists again. A
// workspace that failed to move is not asked again until restart (each try is two requests).
func (e *Engine) gatherTeamWorkspaces(ctx context.Context, plat TeamWorkspaceChannels, self TeamChannel, guild []TeamChannel) bool {
	s, ok := plat.(TeamWorkspaceShelver)
	if !ok {
		return false
	}
	moved := false
	for _, c := range guild {
		if c.Shelved || c.ID == self.ID || teamWorkspaceNum(c.Name) <= 0 || !inPool(c, self) {
			continue
		}
		if _, failed := e.teamWSGatherFailed.Load(c.ID); failed {
			continue
		}
		if err := s.ShelveTeamWorkspaceChannel(ctx, c.ID); err != nil {
			e.teamWSGatherFailed.Store(c.ID, true)
			slog.Warn("team workspace: moving a workspace into the workspace category failed; left where it is",
				"workspace", c.ID, "error", err)
			continue
		}
		moved = true
	}
	return moved
}

// teamWorkspaceStoreList records chat's workspaces (none = drop the entry) and saves.
func teamWorkspaceStoreList(path, chat string, list []TeamWorkspace) error {
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(path)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		delete(st.Parents, chat)
	} else {
		st.Parents[chat] = append([]TeamWorkspace(nil), list...)
	}
	return saveTeamWorkspacesLocked(path, st)
}

// teamWorkspaceHome returns the chat channel ("<platform>:<id>") workspace c of platform plat
// belongs to also while it is free: only the record of a platform that keeps one itself (Home,
// cloud_web/DSH). "" = none: on Discord and Feishu a free workspace is any chat channel's to claim.
//
// #1729: until 11-17 a free workspace here also stayed with the chat of the latest task paused in
// it, 「so that task can still resume」 (#762, narrowed by #1640 and #1639). A paused task has not
// needed its old workspace since #699: it resumes in whichever workspace is free, with the session
// its state record saved. What the rule still did was keep every free workspace for some chat's
// paused task — 11-17 01:12 工作区2/3/4/5 were all free and all refused (「belongs to another chat
// channel …, also while free」), and the task waited in the queue.
func teamWorkspaceHome(plat string, c TeamChannel) string {
	if c.OwnerKnown && c.Home != "" {
		return plat + ":" + c.Home
	}
	return ""
}

// teamWorkspacePlan reconciles chat's recorded workspaces with the guild listing (under
// teamWorkspaceStore.mu, no network) and returns the list, the name to create ("" = none)
// and whether the list differs from the record.
// adopted is the ID of an unclaimed pool workspace taken over by this call ("" = none).
func teamWorkspacePlan(path, chat string, self TeamChannel, guild []TeamChannel, next bool) (list []TeamWorkspace, name string, changed bool, adopted string, err error) {
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(path)
	if err != nil {
		return nil, "", false, "", err
	}
	if isTeamWorkspaceChannelLocked(st, chat, self.Name) {
		return nil, "", false, "", errTeamIsWorkspace
	}

	// Channel IDs are only unique within a platform, so only this platform's records count.
	plat, _, _ := strings.Cut(chat, ":")
	claimed := map[string]string{} // workspace id → parent chat
	for parent, list := range st.Parents {
		if p, _, _ := strings.Cut(parent, ":"); p != plat {
			continue
		}
		for _, w := range list {
			claimed[w.ID] = parent
		}
	}
	byID := map[string]TeamChannel{}
	for _, c := range guild {
		byID[c.ID] = c
	}
	// The owner of a pool workspace: the platform's own record where it keeps one
	// (cloud_web/DSH, OwnerKnown), else the bridge's record. "" = free.
	ownerOf := func(c TeamChannel) string {
		if !c.OwnerKnown {
			return claimed[c.ID]
		}
		if c.Owner == "" {
			return ""
		}
		return plat + ":" + c.Owner
	}
	// Drop recorded workspaces whose channel was deleted, or that the platform says no longer
	// belong to this chat; keep the record's name up to date.
	for _, w := range st.Parents[chat] {
		c, ok := byID[w.ID]
		if !ok || ownerOf(c) != chat {
			changed = true
			continue
		}
		if c.Name != w.Name {
			w.Name, changed = c.Name, true
		}
		list = append(list, w)
	}
	// Take the lowest free 「工作区n」 of this chat channel (released by it after its last task,
	// or never handed off yet, e.g. made by th give) before creating one: when this chat has
	// none, or when it asks for the next one. A workspace another chat channel owns is skipped,
	// and so is one the platform keeps for another chat or lists with tasks in progress.
	if len(list) == 0 || next {
		mine := map[string]bool{}
		for _, w := range list {
			mine[w.ID] = true
		}
		var pick *TeamChannel
		for i, c := range guild {
			n := teamWorkspaceNum(c.Name)
			busy := c.Active > 0
			if !c.ActiveKnown { // Discord, Feishu: the bridge's own count of tasks in work
				open, _ := teamWorkspaceCountsLocked(st, plat+":"+c.ID)
				busy = busy || open >= teamWorkspaceBusy
			}
			// #699 B: a turn running there keeps it busy too — even a turn of no task (the
			// claim refuses those). 11-23 06:03 `new` adopted 工作区2 while its queued chatter
			// was still draining as a task #0 turn, and the claim of #1021 failed.
			busy = busy || teamTurnRunning(plat+":"+c.ID)
			home := teamWorkspaceHome(plat, c)
			if inPool(guild[i], self) && c.ID != self.ID && !mine[c.ID] && ownerOf(c) == "" && n > 0 && !busy &&
				(home == "" || home == chat) && (pick == nil || n < teamWorkspaceNum(pick.Name)) {
				pick = &guild[i]
			}
		}
		if pick != nil {
			// A stale bridge record of another chat (the platform freed the workspace) goes.
			if old := claimed[pick.ID]; old != "" && old != chat {
				teamWorkspaceDropLocked(st, old, pick.ID)
			}
			list = append(list, TeamWorkspace{Name: pick.Name, ID: pick.ID})
			return list, "", true, pick.ID, nil
		}

		// #2269: the lowest number free over the whole category pool, from 1, whichever chat
		// channel owns each — a deleted 工作区1 is handed out again (it used to be max+1, so a
		// freed low number never came back). A shelved workspace belongs to the pool too: its
		// number must not be handed out again.
		used := map[int]bool{}
		for _, c := range guild {
			if inPool(c, self) {
				used[teamWorkspaceNum(c.Name)] = true
			}
		}
		for _, w := range list {
			used[teamWorkspaceNum(w.Name)] = true
		}
		n := 1
		for used[n] {
			n++
		}
		name = teamWorkspacePrefix + strconv.Itoa(n)
	}
	return list, name, changed, "", nil
}

// teamWorkspaceMigrate renames every recorded old 「<chat name>-工作区n」 workspace in self's
// category to 「工作区(max+1)」 through the platform, so the shared pool has unique numbers.
// It updates the records and returns the guild listing with the new names. A platform
// without TeamWorkspaceRenamer, or a failed rename, keeps the old name; it is still
// recognised as a workspace and listed in the pool. Caller holds teamWorkspaceOpMu.
func (e *Engine) teamWorkspaceMigrate(ctx context.Context, chat string, plat TeamWorkspaceChannels, self TeamChannel, guild []TeamChannel) []TeamChannel {
	path := teamWorkspacePath(e.dataDir)
	recorded := map[string]bool{}
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(path)
	if err != nil {
		teamWorkspaceStore.mu.Unlock()
		slog.Error("team workspace: state unreadable; names not migrated", "chat", chat, "error", err)
		return guild
	}
	pname, _, _ := strings.Cut(chat, ":")
	for parent, list := range st.Parents {
		if p, _, _ := strings.Cut(parent, ":"); p != pname {
			continue
		}
		for _, w := range list {
			recorded[w.ID] = true
		}
	}
	teamWorkspaceStore.mu.Unlock()

	var old []int // indexes into guild
	top := 0
	for i, c := range guild {
		if !inPool(c, self) {
			continue
		}
		top = max(top, teamWorkspaceNum(c.Name))
		if recorded[c.ID] && teamWorkspaceLegacyName.MatchString(c.Name) {
			old = append(old, i)
		}
	}
	if len(old) == 0 {
		return guild
	}
	r, ok := plat.(TeamWorkspaceRenamer)
	if !ok {
		return guild
	}
	legacyNum := func(name string) int {
		n, _ := strconv.Atoi(teamWorkspaceLegacyName.FindStringSubmatch(name)[1])
		return n
	}
	sort.SliceStable(old, func(a, b int) bool {
		x, y := guild[old[a]], guild[old[b]]
		if nx, ny := legacyNum(x.Name), legacyNum(y.Name); nx != ny {
			return nx < ny
		}
		return x.ID < y.ID
	})
	out := append([]TeamChannel(nil), guild...)
	renamed := map[string]string{}
	for _, i := range old {
		name := teamWorkspacePrefix + strconv.Itoa(top+1)
		if err := r.RenameTeamWorkspaceChannel(ctx, out[i].ID, name); err != nil {
			slog.Warn("team workspace: rename of old workspace failed; kept in the pool under its old name",
				"channel", out[i].ID, "name", out[i].Name, "to", name, "error", err)
			continue
		}
		slog.Info("team workspace: moved old workspace into the shared pool", "channel", out[i].ID, "from", out[i].Name, "to", name)
		top++
		out[i].Name = name
		renamed[out[i].ID] = name
	}
	if len(renamed) > 0 {
		teamWorkspaceStore.mu.Lock()
		st, err := loadTeamWorkspacesLocked(path)
		if err != nil {
			teamWorkspaceStore.mu.Unlock()
			slog.Error("team workspace: state unreadable; renames not recorded", "error", err)
			return out
		}
		for parent, list := range st.Parents {
			if p, _, _ := strings.Cut(parent, ":"); p != pname {
				continue
			}
			for j := range list {
				if n, ok := renamed[list[j].ID]; ok {
					list[j].Name = n
				}
			}
		}
		if err := saveTeamWorkspacesLocked(path, st); err != nil {
			slog.Warn("team workspace: save state after rename", "error", err)
		}
		teamWorkspaceStore.mu.Unlock()
	}
	return out
}

// teamWorkspaceNum returns n for 「工作区n」 (1 when unnumbered), 0 otherwise.
func teamWorkspaceNum(name string) int {
	m := teamWorkspaceName.FindStringSubmatch(name)
	if m == nil {
		return 0
	}
	if m[1] == "" {
		return 1
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// teamWorkspaceDropLocked removes workspace wsID from chat's record (caller holds
// teamWorkspaceStore.mu; does not save).
func teamWorkspaceDropLocked(st *teamWorkspaceState, chat, wsID string) {
	list := st.Parents[chat]
	for i, x := range list {
		if x.ID == wsID {
			rest := append(append([]TeamWorkspace(nil), list[:i]...), list[i+1:]...)
			if len(rest) == 0 {
				delete(st.Parents, chat)
			} else {
				st.Parents[chat] = rest
			}
			return
		}
	}
}

// teamWorkspaceOwnerLocked returns the chat channel whose record holds workspace wsID on
// platform plat ("" = none) and that record (caller holds teamWorkspaceStore.mu).
func teamWorkspaceOwnerLocked(st *teamWorkspaceState, plat, wsID string) (string, TeamWorkspace) {
	for parent, list := range st.Parents {
		if p, _, _ := strings.Cut(parent, ":"); p != plat {
			continue
		}
		for _, x := range list {
			if x.ID == wsID {
				return parent, x
			}
		}
	}
	return "", TeamWorkspace{}
}

// ClaimTeamWorkspace records chat (bare ID or session key) as the owner of workspace wsID, so
// its asks and reports (WorkspaceParent) go to chat. A workspace belongs to one chat channel at
// a time: one owned by another chat is refused with ErrTeamWorkspaceOwned until it is released
// (releaseTeamWorkspace, after its last task); the caller then takes a free one or creates the
// next. The owner handing off again is fine (several tasks of one chat may share a workspace).
// On a platform that records the owner itself (TeamWorkspaceClaimer: cloud_web/DSH) its
// listing decides who owns the workspace, and the platform is told first. name is the
// workspace's channel name, kept when it is not recorded yet. Runs under teamWorkspaceOpMu
// like teamWorkspaceOp, so a claim never interleaves with a create that is saving a listing
// taken before the claim.
func (e *Engine) ClaimTeamWorkspace(channel, wsID, name string) error {
	return e.ClaimTeamWorkspaceFor(channel, wsID, name, "", "")
}

// ClaimTeamWorkspaceFor is ClaimTeamWorkspace naming who the task goes to (taskOwner, optional:
// mentioned when the ten-minute watch nudges) and its short title (optional). Once the watch is
// started on e, every claim is watched: its handoff gets a check time watchCheckAfter() from now
// (team_watch.go); before that no check time is recorded.
func (e *Engine) ClaimTeamWorkspaceFor(channel, wsID, name, taskOwner, title string) error {
	return e.ClaimTeamWorkspaceTask(channel, wsID, name, taskOwner, title, 0)
}

// ClaimTeamWorkspaceTask is ClaimTeamWorkspaceFor for task-board item board (0: a claim without a
// board item). The handoff records board, and the task's state record moves to dispatched in
// this workspace in the same step (#699): the watch writes progress to exactly that item instead
// of guessing the row from the workspace and the title (handoffBoardID put #679's renewals on the
// paused #677, 11-11). A task the state does not allow to be dispatched (closed) is refused.
func (e *Engine) ClaimTeamWorkspaceTask(channel, wsID, name, taskOwner, title string, board int, checks ...func(*teamWorkspaceState) TeamWorkspaceCheckResult) error {
	committed := false // the claim was saved; a platform claim made below is undone otherwise
	if e == nil || e.dataDir == "" || channel == "" || wsID == "" {
		return errors.New("team workspace claim: chat channel and workspace id are required")
	}
	chat := teamChatKey(channel)
	if teamChannelID(chat) == wsID {
		return fmt.Errorf("team workspace claim: %s cannot hand off to itself", chat)
	}
	// The project that works the task (taskOwner when it names a role of this bridge, else this
	// lead's own project) cannot take it while its model is cooling.
	worker := e
	plat, _, _ := strings.Cut(chat, ":")
	if taskOwner != "" {
		for _, x := range e.watchEngines() {
			p := x.lookupReadyPlatform(plat)
			if taskOwner == x.name || taskOwner == x.DisplayName() {
				m, ok := p.(SelfMentioner)
				if !ok || watchOwnerID(m.SelfMention()) == "" {
					return fmt.Errorf("team workspace claim: owner %q has no ready platform identity; pass its platform user ID", taskOwner)
				}
				taskOwner = watchOwnerID(m.SelfMention())
				worker = x
				break
			}
			if p != nil && x.watchOwns(p, taskOwner) {
				worker = x
				break
			}
		}
		if worker == e && e.watchOwnerIsPerson(plat, chat, taskOwner) {
			// A person's id (e.g. the user who asked for the task), not a role:
			// the watch would mention that person to hand back. The lead works it instead.
			slog.Warn("team workspace claim: owner is a person, not a role; claiming for the lead", "chat", chat, "owner", taskOwner)
			taskOwner = ""
		}
	}
	if taskOwner == "" {
		// Recorded, not left to mean "the primary role": a later role switch would move the task to
		// the new lead, and the role working it could not hand it back (#2516, 12-07 20:38).
		taskOwner = e.name
		if m, ok := e.lookupReadyPlatform(plat).(SelfMentioner); ok {
			if id := watchOwnerID(m.SelfMention()); id != "" {
				taskOwner = id
			}
		}
	}
	// #2868: quotaDeadFor, not the deadline alone: exhausted with no reset time is refused too, and
	// the error names who is free so the dispatcher (th prints it) can hand the work to one of them.
	if until, dead := quotaDeadFor(worker, worker.admissionQuotaScope(worker.agent, chat, plat+":"+wsID), time.Now()); dead {
		slog.Warn("team workspace claim: project has no quota, task not handed off",
			"chat", chat, "workspace", wsID, "project", worker.name, "cooling_until", until)
		return fmt.Errorf("team workspace claim: %s → %s: %w: %s",
			chat, wsID, ErrTeamWorkspaceCooling, quotaDeadNotice(worker, until, chat, e.name))
	}
	path := teamWorkspacePath(e.dataDir)
	var bindTo, bindName string
	// Registered before the locks below, so it runs after both are released (defers run LIFO):
	// the board row is board.py's file under its own lock, never taken inside the workspace locks.
	defer func() {
		if committed && board > 0 {
			e.bindBoardRow(board, bindTo, bindName+worker.DisplayName())
		}
	}()

	teamWorkspaceOpMu.Lock()
	defer teamWorkspaceOpMu.Unlock()

	// #699 B (#698 item 3): a workspace with a turn still running is not free, whatever its
	// records say; only the same task may be claimed into it again (a resume into its own turn).
	// 11-11 15:52 #679 was claimed into 工作区3 while #677's parked turn still ran there.
	for _, f := range teamTurnsOf(plat + ":" + wsID) {
		if board == 0 || f.TaskID != board {
			return fmt.Errorf("team workspace claim: %s → %s: %w (a turn of task #%d is still running there)", chat, wsID, ErrTeamWorkspaceOwned, f.TaskID)
		}
	}
	if board > 0 {
		if runningWS := teamTurnOtherWorkspaceOfTask(board, plat+":"+wsID); runningWS != "" {
			return fmt.Errorf("team workspace claim: %s → %s: %w (a turn of task #%d is still running in %s)", chat, wsID, ErrTeamWorkspaceOwned, board, runningWS)
		}
	}

	// Validate the original source before release retries, platform claims or state writes.
	// Do not redirect a workspace request through a possibly stale parent record.
	p, hasPlatform := e.teamWorkspacePlatform(chat)
	var sourceName string
	var source TeamChannel
	var guild []TeamChannel
	if hasPlatform {
		ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
		self, channels, err := p.TeamGuildChannels(ctx, teamChannelID(chat))
		cancel()
		if err == nil {
			sourceName, guild = self.Name, channels
			source = self
		}
	}
	teamWorkspaceStore.mu.Lock()
	st0, err := loadTeamWorkspacesLocked(path)
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		return fmt.Errorf("team workspace claim: %w", err)
	}
	isWorkspace := isTeamWorkspaceChannelLocked(st0, chat, sourceName)
	if isWorkspace {
		return fmt.Errorf("team workspace claim: %s: %w; run workspace claim from the original chat channel, or complete the assigned task in this workspace", chat, errTeamIsWorkspace)
	}
	e.retryTeamWorkspaceReleases(chat)
	// A release retry can change the platform's owner. Refresh its listing before
	// deciding whether the target is available; the source check must still run first.
	if _, releases := p.(TeamWorkspaceReleaser); releases {
		ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
		self, channels, err := p.TeamGuildChannels(ctx, teamChannelID(chat))
		cancel()
		guild = nil
		if err == nil {
			guild = channels
			if source.ID == "" { // the first listing failed; this one knows the chat channel
				source = self
			}
		}
	}

	// The workspace's recorded entry (under any chat) wins over the given name.
	teamWorkspaceStore.mu.Lock()
	st1, err := loadTeamWorkspacesLocked(path)
	var owner string
	var w TeamWorkspace
	if err == nil {
		owner, w = teamWorkspaceOwnerLocked(st1, plat, wsID)
	}
	home := "" // the platform's own record of whose it is while free (cloud_web/DSH)
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		return fmt.Errorf("team workspace claim: %w", err)
	}
	if owner == "" {
		w = TeamWorkspace{ID: wsID, Name: name}
	}
	w.ReleasePending, w.Park = false, false
	if w.Name == "" {
		w.Name = name
	}
	if w.Name == "" {
		// Not recorded and not given (th give passes only the id): the listing fetched above
		// names it. #1729: the claim API used to build the whole pool for this one name — a second
		// guild listing with its migrations under the workspace lock on every claim, and a claim
		// refused as 「"" is not a 工作区n channel」 whenever that listing failed.
		for _, c := range guild {
			if c.ID == wsID {
				w.Name = c.Name
			}
		}
	}
	if !isTeamWorkspaceName(w.Name) {
		return fmt.Errorf("team workspace claim: %q is not a 「%sn」 channel", w.Name, teamWorkspacePrefix)
	}

	// A platform that records the owner itself (cloud_web/DSH) supplies the owner
	// in the listing fetched above without teamWorkspaceStore.mu.
	if hasPlatform {
		for _, c := range guild {
			if c.ID == wsID && c.OwnerKnown {
				owner = ""
				if c.Owner != "" {
					owner = plat + ":" + c.Owner
				}
				home = teamWorkspaceHome(plat, c)
			}
		}
		if home != "" && home != chat {
			return fmt.Errorf("team workspace claim: %s → %s: %w (%s's, also while free)", chat, wsID, ErrTeamWorkspaceOwned, home)
		}
	}
	if owner != "" && owner != chat {
		return fmt.Errorf("team workspace claim: %s → %s: %w (%s, until it finishes its last task)", chat, wsID, ErrTeamWorkspaceOwned, owner)
	}
	if c, ok := p.(TeamWorkspaceClaimer); ok {
		ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
		claim, err := c.ClaimTeamWorkspaceChannel(ctx, teamChannelID(chat), wsID)
		cancel()
		if err != nil {
			return fmt.Errorf("team workspace claim: %s → %s: %w", chat, wsID, err)
		}
		w.Claim = claim
		if r, ok := p.(TeamWorkspaceReleaser); ok && owner == "" {
			// #1492: a claim refused or failed below (closed task, unreadable state) is rolled
			// back here; the platform's claim is undone too, or it keeps the workspace owned
			// with no local record to release it. Only a fresh claim: one this chat already
			// held stays its own.
			defer func() {
				if !committed {
					ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
					if rerr := r.ReleaseTeamWorkspaceChannel(ctx, wsID, claim); rerr != nil {
						slog.Warn("team workspace claim: undoing the platform claim failed", "workspace", wsID, "claim", claim, "error", rerr)
					}
					cancel()
				}
			}()
		}
	}

	// A workspace still beside the chat channels (from before the workspace category) moves
	// into it now. A failure only logs, the handoff goes on.
	if hasPlatform && source.ID != "" {
		home, _ := teamWorkspacePoolHome(source, guild)
		ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
		e.gatherTeamWorkspaces(ctx, p, home, guild)
		cancel()
	}

	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(path)
	if err != nil {
		return fmt.Errorf("team workspace claim: %w", err)
	}
	if board > 0 && len(checks) > 0 {
		check := checks[0](st)
		if !check.Allowed {
			return workspaceCheckError(check)
		}
	}
	// Only a stale record is left under another chat here (the platform freed the workspace).
	for parent := range st.Parents {
		if p, _, _ := strings.Cut(parent, ":"); p == plat && parent != chat {
			teamWorkspaceDropLocked(st, parent, wsID)
		}
	}
	// This claim replaces an earlier one of the same chat, and ends a release still pending.
	found := false
	for i, x := range st.Parents[chat] {
		if x.ID == wsID {
			found = true
			st.Parents[chat][i].ReleasePending = false
			st.Parents[chat][i].Park = false
			if w.Claim != "" {
				st.Parents[chat][i].Claim = w.Claim
			}
		}
	}
	if !found {
		st.Parents[chat] = append(st.Parents[chat], w)
	}
	if st.Handoffs == nil {
		st.Handoffs = map[string][]TeamHandoff{}
	}
	wk := plat + ":" + wsID
	now := time.Now()
	h := TeamHandoff{Chat: chat, At: now, Sender: e.name, Owner: taskOwner, Title: title, Name: w.Name, Board: board}
	if e.handoffWatchOn.Load() {
		h.Due = now.Add(watchCheckAfter())
	}
	st.Handoffs[wk] = append(st.Handoffs[wk], h)
	// The handoff and the task's dispatched state are saved together, or neither (a refused or
	// failed transition drops the in-memory claim, ownership included).
	ev := teamTaskEvent{}
	if board > 0 {
		ev = teamTaskEvent{ID: board, To: TeamTaskDispatched, WS: wk, Chat: chat, By: "claim"}
	}
	prev := teamTasksOfLocked(st)[board]
	if err := commitTeamTaskAndWorkspacesLocked(e.dataDir, path, st, ev, now); err != nil {
		return fmt.Errorf("team workspace claim: %w", err)
	}
	committed = true
	bindTo, bindName = wk, w.Name
	if board > 0 {
		worker.restoreTeamTaskSession(prev, wk)
	}
	return nil
}

// bindBoardRow records a committed claim of board item id into workspace ws on the board row,
// as th's update + rebind do after their claim (#3253): a claim made through the API alone
// (bothouse workspace claim --board) left the row on its old workspace, owner and pause, so
// board list and the chat page kept showing them. A row already bound to ws keeps its status;
// a row the user paused (user_paused) keeps its pause. A failure only logs: the claim stands.
func (e *Engine) bindBoardRow(id int, ws, who string) {
	if e.team == nil || ws == "" {
		return
	}
	_, err := team.UpdateBoardRow(e.team.dir, id, func(row map[string]json.RawMessage) (bool, error) {
		if string(row["step_pending"]) == "true" {
			return false, nil
		}
		if team.BoardRowString(row, "ws") != ws {
			row["status"] = team.RawJSON(boardHandedOff)
		}
		row["ws"], row["sk"] = team.RawJSON(ws), team.RawJSON(ws)
		delete(row, "ch") // as board.py rebind: the channel is the workspace's, set below for Discord
		if plat, ch, _ := strings.Cut(ws, ":"); plat == "discord" {
			row["ch"] = team.RawJSON(ch)
		}
		row["bound"] = team.RawJSON(time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00")) // board.py _bound_now
		row["who"] = team.RawJSON(who)
		drop := []string{"ws_was", "returned_at", "review_rejected", "pr_merge", "await_deploy", "deployed"}
		// As board.py _clear_reviewer: a registered swap verifier stays with the swap record.
		verifier := team.BoardRowString(row, "reviewer")
		switch team.BoardRowString(row, "swap_state") {
		case "awaiting_author_verify", "escalated", "resolved":
			if swapVerifyMatchesActor(e, verifier, team.BoardRowString(row, "fix_author")) {
				verifier = ""
			}
		default:
			verifier = ""
		}
		if verifier == "" {
			drop = append(drop, "reviewer")
		}
		var userPaused bool
		_ = json.Unmarshal(row["user_paused"], &userPaused)
		if !userPaused {
			drop = append(drop, "paused", "pause_why", "halted")
		}
		for _, k := range drop {
			delete(row, k)
		}
		return true, nil
	})
	if err != nil && !errors.Is(err, team.ErrBoardRowMissing) && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("team workspace claim: board row not updated", "task", id, "workspace", ws, "error", err)
	}
}

// teamWorkspaceAgentSession returns the agent session ID (and agent type) of this engine's
// session in workspace key, without creating one.
func (e *Engine) teamWorkspaceAgentSession(key string) (id, agentType string) {
	if e == nil || e.sessions == nil {
		return "", ""
	}
	for _, k := range e.sessions.UserKeys() {
		if chatOf(k) != key {
			continue
		}
		_, sm := e.sessionContextForKey(k)
		if sm == nil {
			continue
		}
		for _, s := range sm.ListSessions(k) {
			if sid := s.GetAgentSessionID(); sid != "" && sid != ContinueSession {
				s.mu.Lock()
				agentType = s.AgentType
				s.mu.Unlock()
				return sid, agentType
			}
		}
	}
	return "", ""
}

// restoreTeamTaskSession gives the session of workspace wk the agent session task t saved when
// it was paused (design §3.2: resume → dispatched with the saved session), when it is valid here:
// the same engine, and the same workspace unless this engine runs every channel in one work dir.
// A session already holding a context is left alone. Caller holds teamWorkspaceStore.mu (the
// session manager has its own locks).
func (e *Engine) restoreTeamTaskSession(t TeamTask, wk string) {
	if e == nil || e.sessions == nil || t.Session == "" || t.SessionEngine != e.name {
		return
	}
	if teamChatKey(t.SessionWS) != teamChatKey(wk) && (e.multiWorkspace || e.workspacePool != nil) {
		return
	}
	_, sm := e.sessionContextForKey(wk)
	if sm == nil {
		return
	}
	s := sm.GetOrCreateActive(wk)
	if s.GetAgentSessionID() != "" {
		return
	}
	s.SetAgentSessionID(t.Session, t.SessionAgent)
	sm.Save()
	slog.Info("team task: resumed with its saved session", "board", t.ID, "workspace", wk, "from", t.SessionWS)
}

// teamWorkspaceFree reports whether sessionKey is a team workspace channel that no chat channel
// owns right now (it went back to the pool). A chat channel, a thread or an unknown channel is
// not free: only a recorded workspace can be. A release still pending on the platform keeps
// its owner and so is not free yet. Unreadable workspace state is an error, never "free".
func (e *Engine) teamWorkspaceFree(sessionKey string) (bool, error) {
	if e == nil || e.dataDir == "" || sessionKey == "" {
		return false, nil
	}
	key := teamChatKey(sessionKey)
	plat, _, _ := strings.Cut(key, ":")
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		return false, err
	}
	if !workspaceChannelKeysLocked(st)[key] {
		return false, nil
	}
	owner, _ := teamWorkspaceOwnerLocked(st, plat, teamChannelID(key))
	return owner == "", nil
}

// releaseTeamWorkspace frees workspace sessionKey ("<platform>:<id>[:user]"): its handoffs up to
// lastActive are closed and, unless keep is set or a handoff came after lastActive (not worked
// on yet, the owner's next task), its owner record is dropped. On a platform that records the
// owner itself (TeamWorkspaceReleaser) the platform is asked first and the record is dropped only
// once it agrees: until then the record stays (ReleasePending) and the release is retried
// (retryTeamWorkspaceReleases), so the workspace neither stays owned on the platform forever nor
// goes to another chat while the platform still routes it here. Returns whether the workspace
// was freed or its release is pending.
func (e *Engine) releaseTeamWorkspace(sessionKey string, lastActive time.Time, keep bool) bool {
	key := teamChatKey(sessionKey)
	plat, _, _ := strings.Cut(key, ":")
	wsID := teamChannelID(key)
	path := teamWorkspacePath(e.dataDir)
	_, platformReleases := e.platformForName(plat).(TeamWorkspaceReleaser)
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(path)
	if err != nil {
		teamWorkspaceStore.mu.Unlock()
		slog.Error("team workspace: state unreadable; not released", "workspace", key, "error", err)
		return false
	}
	owner, _ := teamWorkspaceOwnerLocked(st, plat, wsID)
	if owner == "" {
		teamWorkspaceStore.mu.Unlock()
		return false
	}
	for _, h := range st.Handoffs[key] {
		keep = keep || teamHandoffOpen(h) && h.At.After(lastActive)
	}
	// Review #2076 round 2: the task's model goes back before anything of the release is marked
	// (st is the store's cached copy): an unsaved restore leaves the workspace and its handoffs as
	// they were, and the next handback tries again.
	undo := func() error { return nil }
	if !keep {
		if undo, err = e.restoreWorkspaceHandoffModels(key); err != nil {
			teamWorkspaceStore.mu.Unlock()
			slog.Error("team workspace: not released", "workspace", key, "error", err)
			return false
		}
	}
	now := time.Now()
	for i, h := range st.Handoffs[key] {
		if !teamHandoffOpen(h) || h.At.After(lastActive) { // closed or paused; or newer, keeps the workspace
			continue
		}
		st.Handoffs[key][i].Closed = now
	}
	if !keep {
		if platformReleases {
			for i, x := range st.Parents[owner] {
				if x.ID == wsID {
					st.Parents[owner][i].ReleasePending = true
				}
			}
		} else {
			teamWorkspaceDropLocked(st, owner, wsID)
		}
	}
	err = saveTeamWorkspacesLocked(path, st)
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		// The save put the state back to the file: the workspace is still owned and its handoffs
		// open. Not released, so callers do not reset its sessions or hand it to the queue; the
		// task kept there keeps its model (review #2076 round 3).
		slog.Error("team workspace: save state on release failed; not released", "workspace", key, "error", err)
		if uerr := undo(); uerr != nil {
			slog.Error("team workspace: release not saved and the task's model not given back", "workspace", key, "error", uerr)
		}
		return false
	}
	if keep {
		return false
	}
	if !platformReleases {
		slog.Info("team workspace: released after its last task", "workspace", key, "owner", owner)
		// Moving it to the workspace category is cosmetic: off the reset path, and a failure only
		// logs. A platform that releases itself shelves once its release succeeded.
		if _, ok := e.platformForName(plat).(TeamWorkspaceShelver); ok {
			go func() {
				teamWorkspaceOpMu.Lock()
				defer teamWorkspaceOpMu.Unlock()
				e.shelveTeamWorkspace(plat, wsID)
			}()
		}
		return true
	}
	// The platform request runs under teamWorkspaceOpMu like claims, so a claim and a release
	// never interleave; off the reset path, which must not wait on the network.
	go func() {
		teamWorkspaceOpMu.Lock()
		defer teamWorkspaceOpMu.Unlock()
		e.retryTeamWorkspaceReleases(key)
	}()
	return true
}

// shelveTeamWorkspace asks the platform to move a workspace that just went back to the pool into
// its workspace category (TeamWorkspaceShelver: Discord 「工作区」) if it is not there yet. A platform without it (Feishu, cloud_web) does nothing, and a
// failure only logs: the workspace is in the pool wherever it sits. Caller holds
// teamWorkspaceOpMu (the request never runs under teamWorkspaceStore.mu).
func (e *Engine) shelveTeamWorkspace(plat, wsID string) {
	s, ok := e.platformForName(plat).(TeamWorkspaceShelver)
	if !ok {
		return
	}
	// A claim may have taken it again before this ran (both hold teamWorkspaceOpMu, but the
	// shelve is queued from the release): a workspace a chat works in stays in its category.
	if e.dataDir != "" {
		teamWorkspaceStore.mu.Lock()
		st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
		owner := ""
		if err == nil {
			owner, _ = teamWorkspaceOwnerLocked(st, plat, wsID)
		}
		teamWorkspaceStore.mu.Unlock()
		if err != nil {
			slog.Error("team workspace: state unreadable; not shelved", "workspace", wsID, "error", err)
			return
		}
		if owner != "" {
			return
		}
	}
	ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
	defer cancel()
	if err := s.ShelveTeamWorkspaceChannel(ctx, wsID); err != nil {
		slog.Warn("team workspace: moving a free workspace into the workspace category failed; left where it is",
			"workspace", plat+":"+wsID, "error", err)
		return
	}
	slog.Info("team workspace: moved into the workspace category", "workspace", plat+":"+wsID)
}

// ErrTeamWorkspaceNotOwned: park named a workspace no chat channel owns (already free).
var ErrTeamWorkspaceNotOwned = errors.New("workspace is not owned by any chat channel")

// ParkTeamWorkspace pauses one task of workspace ("<platform>:<id>[:user]", or a bare Discord
// id): the oldest handoff still in work is marked Parked. A paused task stopped at a clean
// point (waiting for the user's feedback or someone else's change); its handoff file, branch and
// PR stay, it becomes the chat channel's to-do and is handed off again with claim/new when it
// resumes, to whichever workspace is free then. When no other task is in work there, the
// workspace goes back to the pool right away (the same release as after its last task, through
// the platform where it records the owner itself, asking it to pause its own tasks:
// TeamWorkspaceParker) and the lead's sessions there are reset, so the next task does not
// continue the paused one's context. Pausing is explicit (board pause, `bothouse workspace
// park`); nothing decides by itself that a task stopped. Returns whether the workspace was freed
// (or its release is pending on the platform).
func (e *Engine) ParkTeamWorkspace(workspace string) (freed bool, err error) {
	return e.ParkTeamWorkspaceFor(workspace, "", time.Time{})
}

// ParkTeamWorkspaceFor is ParkTeamWorkspace for one chat channel's task (the board pausing the
// task it handed off): chat ("<platform>:<chat id>", or a workspace of it) must own the
// workspace now, and only a handoff that chat recorded is parked — the newest one at or before
// `before` (when the board bound the task; zero: the oldest). The workspace may have finished
// that task, gone back to the pool and been claimed by another chat channel (or by the same one
// for a later task) since; parking then would pause someone else's task, free the workspace
// under them and stop their running agent. So: owned by another chat, or no such handoff in
// work → ErrTeamWorkspaceNotOwned and nothing changes. chat "" is the workspace pausing its own
// task (`bothouse workspace park` inside it): the oldest handoff in work, as before.
func (e *Engine) ParkTeamWorkspaceFor(workspace, chat string, before time.Time) (freed bool, err error) {
	return e.ParkTeamWorkspaceWhy(workspace, chat, before, "workspace park", false)
}

// ParkTeamWorkspaceWhy is ParkTeamWorkspaceFor with the reason recorded on the task's state
// (#699). A park is one transition with its effects in a fixed order: the handoff and the task's
// state record are marked paused together (same lock), then — when that freed the workspace and
// stop is set — every role's turn running there is stopped, and only then are the sessions reset
// and the workspace given back for the next task. teamWorkspaceOpMu is held throughout, so no
// claim can take the workspace between "freed" and "stopped".
//
// stop says who pauses: anyone outside the workspace's own turn (the user's board pause, the
// watch) stops it; the turn pausing itself (th ask, a board pause typed inside the
// workspace) does not, its reply is the [ask] that ends it. The watch is outside the turn but
// parked with stop=false (team_watch.go:174 before #699), so on 11-11 15:42 the paused #677 kept
// running in 工作区3 while the queue drain handed #679 to the same workspace (15:52).
func (e *Engine) ParkTeamWorkspaceWhy(workspace, chat string, before time.Time, why string, stop bool) (freed bool, err error) {
	if e == nil || e.dataDir == "" || workspace == "" {
		return false, errors.New("team workspace park: workspace is required")
	}
	teamWorkspaceOpMu.Lock()
	defer teamWorkspaceOpMu.Unlock()
	key := teamChatKey(workspace)
	plat, _, _ := strings.Cut(key, ":")
	wsID := teamChannelID(key)
	path := teamWorkspacePath(e.dataDir)
	_, platformReleases := e.platformForName(plat).(TeamWorkspaceReleaser)
	if chat != "" {
		chat = teamChatKey(chat)
		if p, ok := e.WorkspaceParent(chat); ok {
			chat = p
		}
	}

	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(path)
	if err != nil {
		teamWorkspaceStore.mu.Unlock()
		return false, fmt.Errorf("team workspace park: %s: %w", key, err)
	}
	owner, w := teamWorkspaceOwnerLocked(st, plat, wsID)
	if owner == "" || (chat != "" && owner != chat) {
		teamWorkspaceStore.mu.Unlock()
		if owner != "" {
			return false, fmt.Errorf("team workspace park: %s belongs to %s, not %s: %w", key, owner, chat, ErrTeamWorkspaceNotOwned)
		}
		return false, fmt.Errorf("team workspace park: %s: %w", key, ErrTeamWorkspaceNotOwned)
	}
	pick := -1
	for i, h := range st.Handoffs[key] {
		if !teamHandoffOpen(h) {
			continue
		}
		if chat != "" && (teamChatKey(h.Chat) != chat || (!before.IsZero() && h.At.After(before))) {
			continue
		}
		pick = i
		if chat == "" || before.IsZero() { // the oldest; with `before`, the newest at or before it
			break
		}
	}
	if pick < 0 {
		open, _ := teamWorkspaceCountsLocked(st, key)
		if !stop || !before.IsZero() || !w.FreeAtTurnEnd || open > 0 {
			teamWorkspaceStore.mu.Unlock()
			return false, fmt.Errorf("team workspace park: %s: no task of %s in work there: %w", key, chat, ErrTeamWorkspaceNotOwned)
		}
		undo, err := e.restoreWorkspaceHandoffModels(key)
		if err != nil {
			teamWorkspaceStore.mu.Unlock()
			return false, fmt.Errorf("team workspace park: %s: not given back: %w", key, err)
		}
		teamWorkspaceGiveBackLocked(st, owner, wsID, platformReleases, true)
		err = saveTeamWorkspacesLocked(path, st)
		teamWorkspaceStore.mu.Unlock()
		if err != nil {
			if uerr := undo(); uerr != nil {
				err = errors.Join(err, uerr)
			}
			return false, fmt.Errorf("team workspace park: %s: save: %w", key, err)
		}
		finishParkedWorkspaceRelease(e, plat, key, owner, platformReleases, true, why)
		return true, nil
	}
	// The task this handoff was claimed for moves to paused in the same commit as the handoff's
	// Parked mark and the release below. Its state is read first: an unreadable task store
	// refuses the park (nothing marked, nothing freed). A task no longer in work here (moved on,
	// handed back) keeps its state; only the handoff is parked.
	ev := teamTaskEvent{}
	if id := st.Handoffs[key][pick].Board; id > 0 {
		_, inWork, terr := teamTaskInWorkOnLocked(e.dataDir, id, key)
		if terr != nil {
			teamWorkspaceStore.mu.Unlock()
			return false, fmt.Errorf("team workspace park: %s: %w", key, terr)
		}
		if inWork {
			ev = teamTaskEvent{ID: id, To: TeamTaskPaused, By: "park", Why: why}
			// Save the session the task ran in before the reset below clears it (#698 item 4:
			// the paused #677 lost its context and its held message started a fresh session).
			worker := e
			if t := e.watchTarget(key, st.Handoffs[key][pick].Owner); t != nil {
				worker = t
			}
			if sid, agent := worker.teamWorkspaceAgentSession(key); sid != "" {
				ev.Session, ev.SessionWS, ev.SessionEngine, ev.SessionAgent = sid, key, worker.name, agent
			}
		}
	}
	open := 0 // the other tasks still open there once this one is parked
	for i, h := range st.Handoffs[key] {
		if i != pick && teamHandoffOpen(h) {
			open++
		}
	}
	later := open == 0 && !stop && teamTurnRunning(key)
	// Review #2076 round 2: the task's model goes back before anything of the give-back is marked
	// (st is the store's cached copy): an unsaved restore refuses the whole park.
	undo := func() error { return nil }
	if open == 0 && !later {
		if undo, err = e.restoreWorkspaceHandoffModels(key); err != nil {
			teamWorkspaceStore.mu.Unlock()
			return false, fmt.Errorf("team workspace park: %s: not given back: %w", key, err)
		}
	}
	now := time.Now()
	st.Handoffs[key][pick].Parked = now
	// #1729: a park that does not stop the turn (th ask run by the workspace's own turn) while
	// a turn still runs there only pauses the task now; the workspace is given back when that turn
	// ends (freeParkedWorkspace, the same moment a handback frees it). Freeing it here reset the
	// session of the turn that was running the command: the close waited two minutes for that turn
	// under teamWorkspaceOpMu, so every workspace list, claim and park on the bridge waited too
	// (11-17 00:40 and 00:52: 「slow agent session close elapsed=2m0s」, later hand-offs
	// failed with 「workspace list … context deadline exceeded」), the work the turn went on doing
	// was cut off, and the workspace was in the pool with a turn still running in it.
	if later {
		for i, x := range st.Parents[owner] {
			if x.ID == wsID {
				st.Parents[owner][i].FreeAtTurnEnd = true
			}
		}
	} else if open == 0 {
		teamWorkspaceGiveBackLocked(st, owner, wsID, platformReleases, true)
	}
	err = commitTeamTaskAndWorkspacesLocked(e.dataDir, path, st, ev, now)
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		// Nothing of the park was saved: the task stays in work in its workspace, on its model
		// (review #2076 round 3: the restore above is rolled back with it).
		if uerr := undo(); uerr != nil {
			err = errors.Join(err, uerr)
		}
		return false, fmt.Errorf("team workspace park: %s: save: %w", key, err)
	}
	if open > 0 {
		slog.Info("team workspace: task paused; other tasks keep the workspace", "workspace", key, "owner", owner, "open", open)
		return false, nil
	}
	if later {
		slog.Info("team workspace: task paused; the workspace is given back when the turn running there ends", "workspace", key, "owner", owner, "why", why)
		return false, nil
	}
	finishParkedWorkspaceRelease(e, plat, key, owner, platformReleases, stop, why)
	return true, nil
}

func finishParkedWorkspaceRelease(e *Engine, plat, key, owner string, platformReleases, stop bool, why string) {
	stopped := 0
	if stop {
		for _, x := range e.watchEngines() {
			stopped += x.stopChannel(plat, key, "")
		}
		clearTeamTurns(key)
	}
	for _, x := range e.watchEngines() {
		x.ResetTeamWorkspaceSessions(key)
	}
	slog.Info("team workspace: released, its tasks are paused", "workspace", key, "owner", owner, "stopped_turns", stopped, "why", why)
	e.afterWorkspaceGivenBack(key, owner, platformReleases)
}

// teamWorkspaceGiveBackLocked takes workspace wsID from its owner chat in st: dropped at once, or
// marked ReleasePending where the platform records the owner itself (park: it pauses its own
// tasks too). Caller holds teamWorkspaceStore.mu and saves st.
func teamWorkspaceGiveBackLocked(st *teamWorkspaceState, owner, wsID string, platformReleases, park bool) {
	if !platformReleases {
		teamWorkspaceDropLocked(st, owner, wsID)
		return
	}
	for i, x := range st.Parents[owner] {
		if x.ID == wsID {
			st.Parents[owner][i].ReleasePending = true
			st.Parents[owner][i].Park = park
			st.Parents[owner][i].FreeAtTurnEnd = false
		}
	}
}

// freeParkedWorkspace gives workspace key back to the pool when the turn that paused its last task
// has ended (FreeAtTurnEnd): the owner record goes, every engine's sessions there are reset. A
// workspace that was handed a task again in the meantime (the answer came before the turn ended)
// is kept and only loses the mark. Reports whether the workspace was given back.
func (e *Engine) freeParkedWorkspace(key string) bool {
	if e == nil || e.dataDir == "" {
		return false
	}
	key = teamChatKey(key)
	plat, _, _ := strings.Cut(key, ":")
	wsID := teamChannelID(key)
	path := teamWorkspacePath(e.dataDir)
	_, platformReleases := e.platformForName(plat).(TeamWorkspaceReleaser)
	teamWorkspaceOpMu.Lock()
	defer teamWorkspaceOpMu.Unlock()
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(path)
	if err != nil {
		teamWorkspaceStore.mu.Unlock()
		slog.Error("team workspace: state unreadable; paused workspace not given back", "workspace", key, "error", err)
		return false
	}
	owner, w := teamWorkspaceOwnerLocked(st, plat, wsID)
	if owner == "" || !w.FreeAtTurnEnd {
		teamWorkspaceStore.mu.Unlock()
		return false
	}
	open, _ := teamWorkspaceCountsLocked(st, key)
	undo := func() error { return nil }
	if open > 0 {
		for i, x := range st.Parents[owner] {
			if x.ID == wsID {
				st.Parents[owner][i].FreeAtTurnEnd = false
			}
		}
	} else {
		if undo, err = e.restoreWorkspaceHandoffModels(key); err != nil {
			teamWorkspaceStore.mu.Unlock()
			slog.Error("team workspace: paused workspace not given back", "workspace", key, "error", err)
			return false
		}
		teamWorkspaceGiveBackLocked(st, owner, wsID, platformReleases, true)
	}
	err = saveTeamWorkspacesLocked(path, st)
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		slog.Error("team workspace: save state failed; paused workspace not given back", "workspace", key, "error", err)
		if uerr := undo(); uerr != nil {
			slog.Error("team workspace: give-back not saved and the task's model not given back", "workspace", key, "error", uerr)
		}
		return false
	}
	if open > 0 {
		return false
	}
	for _, x := range e.watchEngines() {
		x.ResetTeamWorkspaceSessions(key)
	}
	slog.Info("team workspace: released, its tasks are paused", "workspace", key, "owner", owner, "stopped_turns", 0, "why", "the turn that paused them ended")
	e.afterWorkspaceGivenBack(key, owner, platformReleases)
	return true
}

// afterWorkspaceGivenBack runs once workspace key has left its owner chat with its sessions
// reset: the platform is told (release where it records the owner, else the move into the workspace category). Caller holds teamWorkspaceOpMu.
func (e *Engine) afterWorkspaceGivenBack(key, owner string, platformReleases bool) {
	plat, _, _ := strings.Cut(key, ":")
	wsID := teamChannelID(key)
	if platformReleases {
		go func() {
			teamWorkspaceOpMu.Lock()
			defer teamWorkspaceOpMu.Unlock()
			e.retryTeamWorkspaceReleases(key)
		}()
	} else if _, ok := e.platformForName(plat).(TeamWorkspaceShelver); ok {
		go func() {
			teamWorkspaceOpMu.Lock()
			defer teamWorkspaceOpMu.Unlock()
			e.shelveTeamWorkspace(plat, wsID)
		}()
	}
}

// TeamHandoffOf returns chat's newest handoff to workspace at or before bound (bound zero: chat's
// newest; chat "": any chat's), using the same pick rule as ParkTeamWorkspaceFor.
func (e *Engine) TeamHandoffOf(workspace, chat string, bound time.Time) (TeamHandoff, bool) {
	if e == nil || e.dataDir == "" || workspace == "" {
		return TeamHandoff{}, false
	}
	key := teamChatKey(workspace)
	if chat != "" {
		chat = teamChatKey(chat)
	}
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		slog.Error("team workspace: state unreadable", "workspace", key, "error", err)
		return TeamHandoff{}, false
	}
	pick := -1
	list := st.Handoffs[key]
	for i, h := range list {
		if (chat != "" && teamChatKey(h.Chat) != chat) || (!bound.IsZero() && h.At.After(bound)) {
			continue
		}
		pick = i
	}
	if pick < 0 {
		return TeamHandoff{}, false
	}
	return list[pick], true
}

// TeamHandoffEnded reports whether the workspace has stopped working on chat's task handed off
// at or before bound: that handoff is closed (the workspace finished it and its session was reset,
// releaseTeamWorkspace) or paused. The pick is ParkTeamWorkspaceFor's: chat's newest handoff at or
// before bound (bound zero: chat's newest; chat "": any chat's). false when no such handoff is
// recorded (not known to have ended). The team board uses it for a handoff item's live state.
func (e *Engine) TeamHandoffEnded(workspace, chat string, bound time.Time) bool {
	h, ok := e.TeamHandoffOf(workspace, chat, bound)
	return ok && !teamHandoffOpen(h)
}

// TeamOpenWorkspaceHandoffs returns each workspace's newest open, unreturned handoff that carries a
// task identity (title or board ID) and source chat, so the native board can reconcile active
// workspace executions even when board.jsonl missed or prematurely paused the item.
func (e *Engine) TeamOpenWorkspaceHandoffs() map[string]TeamHandoff {
	if e == nil || e.dataDir == "" {
		return nil
	}
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		slog.Error("team workspace: state unreadable", "error", err)
		return nil
	}
	var out map[string]TeamHandoff
	for key, list := range st.Handoffs {
		for i := len(list) - 1; i >= 0; i-- {
			h := list[i]
			if !teamHandoffOpen(h) || h.Idle.Returned || h.Chat == "" {
				continue
			}
			if strings.TrimSpace(h.Title) == "" && h.Board <= 0 {
				continue
			}
			if out == nil {
				out = make(map[string]TeamHandoff)
			}
			out[teamChatKey(key)] = h
			break
		}
	}
	return out
}

// TeamIdleWorkspaceNames returns the sorted names (「工作区n」) of known pool workspaces on chat's
// platform that currently have no open handoff and are not claimed by an active parent record.
func (e *Engine) TeamIdleWorkspaceNames(chat string) []string {
	if e == nil || e.dataDir == "" || chat == "" {
		return nil
	}
	plat, _, _ := strings.Cut(teamChatKey(chat), ":")
	if plat == "" {
		return nil
	}
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		teamWorkspaceStore.mu.Unlock()
		// Unknown is not idle: no workspace is named as free.
		slog.Error("team workspace: state unreadable; no idle workspace listed", "chat", chat, "error", err)
		return nil
	}
	nameByID := map[string]string{}
	busyID := map[string]bool{}
	for wsKey, list := range st.Handoffs {
		p, id, _ := strings.Cut(teamChatKey(wsKey), ":")
		if p != plat || id == "" {
			continue
		}
		for _, h := range list {
			if isTeamWorkspaceName(h.Name) {
				nameByID[id] = h.Name
			}
			if teamHandoffOpen(h) {
				busyID[id] = true
			}
		}
	}
	for parent, list := range st.Parents {
		p, _, _ := strings.Cut(teamChatKey(parent), ":")
		if p != plat {
			continue
		}
		for _, w := range list {
			if isTeamWorkspaceName(w.Name) {
				nameByID[w.ID] = w.Name
			}
			if !w.ReleasePending {
				busyID[w.ID] = true
			}
		}
	}
	// #699 B: a task in work there or a running turn keeps it busy too (team_turn_fact.go).
	for _, t := range st.Tasks {
		if p, id, _ := strings.Cut(t.WS, ":"); teamTaskInWork(t.State) && p == plat && id != "" {
			busyID[id] = true
		}
	}
	teamWorkspaceStore.mu.Unlock()
	for id := range nameByID {
		if teamTurnRunning(plat + ":" + id) {
			busyID[id] = true
		}
	}

	teamTaskBoardChannels.Lock()
	liveIDs := teamTaskBoardChannels.ids[plat]
	teamTaskBoardChannels.Unlock()

	busyName := map[string]bool{}
	allNames := map[string]bool{}
	for id, name := range nameByID {
		if len(liveIDs) > 0 && !liveIDs[id] {
			continue
		}
		allNames[name] = true
		if busyID[id] {
			busyName[name] = true
		}
	}
	var out []string
	for name := range allNames {
		if !busyName[name] {
			out = append(out, name)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		ni, nj := teamWorkspaceNum(out[i]), teamWorkspaceNum(out[j])
		if (ni > 0) != (nj > 0) {
			return ni > 0
		}
		if ni != nj {
			return ni < nj
		}
		return out[i] < out[j]
	})
	return out
}

func isTaskScopedRelayKey(k string) bool {
	return strings.HasPrefix(k, "relay:") && strings.Contains(k, ":task:")
}

// ResetTeamWorkspaceSessions gives every session of this engine in workspace key
// ("<platform>:<id>") — including peer relay sessions ("relay:<from>:<ws>" and
// task-scoped variants) — a fresh, empty context: the running agent is stopped
// and the old transcript is not handed on (unlike /new), so the next task there
// starts clean. Used when a workspace is released with its tasks paused
// (ParkTeamWorkspace; the API server calls it on the teammates' engines too).
// Returns how many sessions were reset.
func (e *Engine) ResetTeamWorkspaceSessions(key string) int {
	if e == nil || e.sessions == nil {
		return 0
	}
	// A persisted binding may outlive its loaded workspace after reaping or restart.
	// Resolve it before taking the pool snapshot so its saved sessions are reset too.
	e.sessionContextForKey(key)
	stoppedRelays := e.relaySessions.stopWorkspace(key)
	n := 0
	for _, sessions := range e.allSessionManagers() {
		var relays, direct []string
		for _, k := range sessions.UserKeys() {
			if normIsoChat(k) != key {
				continue
			}
			if strings.HasPrefix(k, "relay:") {
				relays = append(relays, k)
			} else {
				direct = append(direct, k)
			}
		}
		// Detach relay conversations before the slow closes below. The stopped relays can
		// no longer write their IDs, so a relay that arrives meanwhile starts clean and keeps
		// its own conversation.
		before := n
		for _, k := range relays {
			e.dropPendingReset(k)
			old := sessions.GetOrCreateActive(k)
			if _, ok := sessions.resetActiveSession(k, old, old.GetAgentSessionID(), isTaskScopedRelayKey(k), false); ok {
				n++
			}
		}
		if n > before {
			sessions.Save()
		}
		for _, k := range relays {
			e.cleanupInteractiveState(e.interactiveKeyForSessionKey(k))
		}
		for _, k := range direct {
			e.dropPendingReset(k)
			old := sessions.GetOrCreateActive(k)
			oldID := old.GetAgentSessionID()
			e.cleanupInteractiveState(e.interactiveKeyForSessionKey(k))
			// The close above can wait two minutes; a new task claimed in that window may
			// already run in this session. Clearing it now would cut that task off and start a
			// second process for it, so leave a session that changed while the old one closed.
			fresh, ok := sessions.resetActiveSession(k, old, oldID, false, true)
			if !ok {
				slog.Info("team workspace: session taken by a new turn while the old process closed, reset skipped",
					"session_key", k, "old_agent_session", oldID, "active_session", sessions.ActiveSessionID(k))
				continue
			}
			n++
			// The next turn here (a handoff or a timer) reads the channel only from now on,
			// not the last 3 hours of the task that just ended. Off the reset path: one network read.
			go func(sessions *SessionManager, fresh *Session) {
				plat, _, _ := strings.Cut(key, ":")
				p := e.platformForName(plat)
				if id := newestChannelMsgID(p, teamChannelID(key)); id != "" {
					markSeen(p, fresh, &Message{MessageID: id})
					sessions.Save()
				}
			}(sessions, fresh)
		}
	}
	for _, run := range stoppedRelays {
		run.closeStopped(e)
	}
	return n
}

// retryTeamWorkspaceReleases (true when it released any) asks the platform of chat ("<platform>:<id>") to release every
// workspace of that platform whose release is pending (ReleasePending), naming the claim being
// ended, and drops the record of each one the platform released (or that it says was claimed
// again since, ErrTeamWorkspaceStaleClaim: that claim is over). A busy or failed release keeps
// the record for the next try. Caller holds teamWorkspaceOpMu.
func (e *Engine) retryTeamWorkspaceReleases(chat string) (released bool) {
	if e == nil || e.dataDir == "" {
		return false
	}
	plat, _, _ := strings.Cut(chat, ":")
	r, ok := e.platformForName(plat).(TeamWorkspaceReleaser)
	if !ok {
		return false
	}
	path := teamWorkspacePath(e.dataDir)
	type pending struct {
		owner, id, claim string
		park             bool
	}
	var todo []pending
	teamWorkspaceStore.mu.Lock()
	st0, err := loadTeamWorkspacesLocked(path)
	if err != nil {
		teamWorkspaceStore.mu.Unlock()
		slog.Error("team workspace: state unreadable; releases not retried", "chat", chat, "error", err)
		return false
	}
	for parent, list := range st0.Parents {
		if p, _, _ := strings.Cut(parent, ":"); p != plat {
			continue
		}
		for _, w := range list {
			if w.ReleasePending {
				todo = append(todo, pending{parent, w.ID, w.Claim, w.Park})
			}
		}
	}
	teamWorkspaceStore.mu.Unlock()
	for _, x := range todo {
		ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
		var err error
		if pk, ok := r.(TeamWorkspaceParker); ok && x.park {
			err = pk.ParkTeamWorkspaceChannel(ctx, x.id, x.claim)
		} else {
			err = r.ReleaseTeamWorkspaceChannel(ctx, x.id, x.claim)
		}
		cancel()
		key := plat + ":" + x.id
		if err != nil && !errors.Is(err, ErrTeamWorkspaceStaleClaim) {
			slog.Warn("team workspace: platform release failed; kept, retried later", "workspace", key, "owner", x.owner, "error", err)
			continue
		}
		teamWorkspaceStore.mu.Lock()
		st, err := loadTeamWorkspacesLocked(path)
		if err != nil {
			teamWorkspaceStore.mu.Unlock()
			slog.Error("team workspace: state unreadable; release kept pending", "workspace", key, "error", err)
			continue
		}
		// Only the record this release was for (claims run under teamWorkspaceOpMu too).
		if owner, w := teamWorkspaceOwnerLocked(st, plat, x.id); owner == x.owner && w.ReleasePending && w.Claim == x.claim {
			teamWorkspaceDropLocked(st, owner, x.id)
			if err := saveTeamWorkspacesLocked(path, st); err != nil {
				slog.Warn("team workspace: save state on release failed", "workspace", key, "error", err)
			}
		}
		teamWorkspaceStore.mu.Unlock()
		slog.Info("team workspace: released after its last task", "workspace", key, "owner", x.owner, "stale_claim", err != nil)
		released = true
		if err == nil {
			e.shelveTeamWorkspace(plat, x.id)
		}
	}
	return released
}

// TeamWorkspacePool returns every workspace in the server/category of chat, 「工作区n」 lowest
// number first, then old 「<chat name>-工作区n」 ones a platform could not rename, each with
// the chat channel that owns it now (Owner, "" = free). Callers pick the first one that is
// free or their own; ClaimTeamWorkspace refuses one another chat owns. Recorded old names
// are renamed into the pool first (teamWorkspaceMigrate).
func (e *Engine) TeamWorkspacePool(channel string) ([]TeamWorkspace, error) {
	chat := teamChatKey(channel)
	if p, ok := e.WorkspaceParent(chat); ok {
		chat = p
	}
	plat, ok := e.teamWorkspacePlatform(chat)
	if !ok {
		return nil, fmt.Errorf("team workspace: %s: no platform with workspaces", chat)
	}
	ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
	defer cancel()
	// The listing is read before teamWorkspaceOpMu, so a slow platform holds up only this call,
	// not every claim, park and turn-end release on the bridge; it is read again under the lock
	// only when a pending release changed the channels.
	self, guild, err := plat.TeamGuildChannels(ctx, teamChannelID(chat))
	if err != nil {
		return nil, err
	}
	teamWorkspaceOpMu.Lock()
	defer teamWorkspaceOpMu.Unlock()
	if e.retryTeamWorkspaceReleases(chat) {
		if self, guild, err = plat.TeamGuildChannels(ctx, teamChannelID(chat)); err != nil {
			return nil, err
		}
	}
	self, _ = teamWorkspacePoolHome(self, guild)
	if e.dataDir != "" {
		guild = e.teamWorkspaceMigrate(ctx, chat, plat, self, guild)
	}
	if e.gatherTeamWorkspaces(ctx, plat, self, guild) {
		if _, again, err := plat.TeamGuildChannels(ctx, teamChannelID(chat)); err == nil {
			guild = again
		}
	}
	pname, _, _ := strings.Cut(chat, ":")
	owners := map[string]string{}
	counts := map[string][2]int{}  // workspace id → open, parked handoffs
	dues := map[string]time.Time{} // workspace id → watch check time (watch started only)
	watched := e.handoffWatchOn.Load()
	if e.dataDir != "" {
		teamWorkspaceStore.mu.Lock()
		st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
		if err != nil {
			teamWorkspaceStore.mu.Unlock()
			return nil, err
		}
		for key := range st.Handoffs {
			if p, id, _ := strings.Cut(key, ":"); p == pname {
				open, parked := teamWorkspaceCountsLocked(st, key)
				counts[id] = [2]int{open, parked}
				if watched {
					dues[id] = teamWorkspaceWatchDueLocked(st, key)
				}
			}
		}
		for parent, list := range st.Parents {
			if p, _, _ := strings.Cut(parent, ":"); p == pname {
				for _, w := range list {
					owners[w.ID] = parent
				}
			}
		}
		teamWorkspaceStore.mu.Unlock()
	}
	var out []TeamWorkspace
	for _, c := range guild {
		if inPool(c, self) && c.ID != self.ID && isTeamWorkspaceName(c.Name) {
			owner := owners[c.ID]
			if c.OwnerKnown {
				owner = ""
				if c.Owner != "" {
					owner = pname + ":" + c.Owner
				}
			}
			w := TeamWorkspace{Name: c.Name, ID: c.ID, Owner: owner, Home: teamWorkspaceHome(pname, c)}
			w.Open, w.Parked = counts[c.ID][0], counts[c.ID][1]
			// #699 B: a turn running there is work in progress even with no open handoff — a
			// claim refuses it, so the pool does not list it free either.
			turns := teamTurnsOf(pname + ":" + c.ID)
			if n := len(turns); n > w.Open {
				w.Open = n
			}
			if counts[c.ID][0] == 0 && len(turns) > 0 {
				rt := turns[0].TaskID
				for _, f := range turns {
					if f.TaskID <= 0 || f.TaskID != rt {
						rt = 0
						break
					}
				}
				w.RunningTask = rt
			}
			w.WatchDue = dues[c.ID]
			out = append(out, w)
		}
	}
	order := func(name string) int {
		if n := teamWorkspaceNum(name); n > 0 {
			return n
		}
		return math.MaxInt // old names a platform could not rename go last
	}
	sort.SliceStable(out, func(i, j int) bool { return order(out[i].Name) < order(out[j].Name) })
	return out, nil
}
