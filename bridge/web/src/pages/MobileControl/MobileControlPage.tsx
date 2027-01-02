import { useCallback, useEffect, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import {
  Check,
  Clock,
  CloudOff,
  Mic,
  MicOff,
  RefreshCw,
  Send,
  ShieldAlert,
  ShieldCheck,
  Terminal,
  Trash2,
  Wifi,
  WifiOff,
  X,
} from 'lucide-react';
import { Badge, Button, Card, EmptyState, LoadingState, PageHeader } from '@/components/ui';
import { answerInbox, listInbox, type InboxItem } from '@/api/inbox';
import {
  applyMemoryForget,
  approveMemoryPending,
  listMemoryPending,
  previewMemoryForget,
  rejectMemoryPending,
  type WikiForgetResult,
  type WikiPendingProposal,
} from '@/api/memory';
import { listRoles, type RoleInfo } from '@/api/roles';
import { listSessions, sendMessage, type Session } from '@/api/sessions';
import {
  enqueueOfflineAction,
  flushOfflineQueue,
  isLikelyNetworkError,
  loadOfflineQueue,
  removeOfflineAction,
  type OfflineAction,
} from '@/lib/offlineQueue';
import { cn, formatTime } from '@/lib/utils';

interface SpeechRecognitionAlternativeLike {
  transcript: string;
}
interface SpeechRecognitionResultLike {
  0: SpeechRecognitionAlternativeLike;
}
interface SpeechRecognitionEventLike {
  results: ArrayLike<SpeechRecognitionResultLike>;
}
interface SpeechRecognitionLike {
  lang: string;
  interimResults: boolean;
  maxAlternatives: number;
  onresult: ((e: SpeechRecognitionEventLike) => void) | null;
  onerror: ((e: { error?: string }) => void) | null;
  onend: (() => void) | null;
  start: () => void;
  stop: () => void;
}
type SpeechRecognitionCtor = new () => SpeechRecognitionLike;

const QUICK_STEER_PROMPTS = [
  'Pause and report current status',
  'Run tests before editing further',
  'Keep diff minimal and wait for review',
];

export default function MobileControlPage() {
  const [online, setOnline] = useState<boolean>(() => (typeof navigator === 'undefined' ? true : navigator.onLine));
  const [loading, setLoading] = useState(true);
  const [notice, setNotice] = useState('');
  const [error, setError] = useState('');

  // Approvals feed (Inbox + Wiki pending queue)
  const [inboxItems, setInboxItems] = useState<InboxItem[]>([]);
  const [pendingWiki, setPendingWiki] = useState<WikiPendingProposal[]>([]);
  const [replyDrafts, setReplyDrafts] = useState<Record<string, string>>({});

  // Steer / voice interrupt composer
  const [roles, setRoles] = useState<RoleInfo[]>([]);
  const [selectedProject, setSelectedProject] = useState('');
  const [sessions, setSessions] = useState<Session[]>([]);
  const [selectedSessionKey, setSelectedSessionKey] = useState('');
  const [steerText, setSteerText] = useState('');
  const [listening, setListening] = useState(false);
  const recognitionRef = useRef<SpeechRecognitionLike | null>(null);

  // Offline FIFO queue
  const [offlineQueue, setOfflineQueue] = useState<OfflineAction[]>(() => loadOfflineQueue());
  const [flushing, setFlushing] = useState(false);
  const flushingRef = useRef(false);

  // Raw Terminal drill-down toggle
  const [terminalOpen, setTerminalOpen] = useState(false);

  // Memory forget --dry-run -> explicit confirm
  const [forgetSessionId, setForgetSessionId] = useState('');
  const [forgetPreview, setForgetPreview] = useState<WikiForgetResult | null>(null);
  const [busyKey, setBusyKey] = useState('');

  const loadAll = useCallback(async () => {
    setLoading((prev) => (inboxItems.length === 0 && pendingWiki.length === 0 ? prev : false));
    try {
      const [inboxRes, pendingRes, rolesRes] = await Promise.all([
        listInbox().catch(() => ({ items: [] })),
        listMemoryPending({ status: 'pending' }).catch(() => ({ wiki_dir: '', items: [] })),
        listRoles().catch(() => ({ roles: [] })),
      ]);
      setInboxItems((inboxRes.items ?? []).filter((it) => it.kind !== 'result'));
      setPendingWiki(pendingRes.items ?? []);
      const roleList = rolesRes.roles ?? [];
      setRoles(roleList);
      setSelectedProject((prev) => prev || roleList[0]?.name || '');
      setError('');
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  }, [inboxItems.length, pendingWiki.length]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  useEffect(() => {
    if (!selectedProject) {
      setSessions([]);
      setSelectedSessionKey('');
      return;
    }
    let cancelled = false;
    listSessions(selectedProject)
      .then((res) => {
        if (cancelled) return;
        const list = res.sessions ?? [];
        setSessions(list);
        setSelectedSessionKey((prev) => prev || list[0]?.session_key || 'default');
      })
      .catch(() => {
        if (!cancelled) {
          setSessions([]);
          setSelectedSessionKey('default');
        }
      });
    return () => {
      cancelled = true;
    };
  }, [selectedProject]);

  const executeQueuedAction = useCallback(async (action: OfflineAction) => {
    if (action.kind === 'steer') {
      const project = String(action.payload.project || '');
      const sessionKey = String(action.payload.session_key || 'default');
      const message = String(action.payload.message || '');
      await sendMessage(project, { session_key: sessionKey, message });
      return;
    }
    if (action.kind === 'inbox_answer') {
      await answerInbox(String(action.payload.id), {
        decision: action.payload.decision as 'allow' | 'deny' | undefined,
        answer: action.payload.answer as string | undefined,
      });
      return;
    }
    if (action.kind === 'memory_approve') {
      await approveMemoryPending(String(action.payload.id), String(action.payload.note || ''));
      return;
    }
    if (action.kind === 'memory_reject') {
      await rejectMemoryPending(String(action.payload.id), String(action.payload.note || ''));
    }
  }, []);

  const handleFlushQueue = useCallback(async () => {
    if (flushingRef.current) return;
    flushingRef.current = true;
    setFlushing(true);
    try {
      const res = await flushOfflineQueue(executeQueuedAction);
      setOfflineQueue(res.remaining);
      if (res.sent > 0) {
        setNotice(`Reconnected: sent ${res.sent} queued action${res.sent === 1 ? '' : 's'}.`);
        await loadAll();
      }
    } finally {
      flushingRef.current = false;
      setFlushing(false);
    }
  }, [executeQueuedAction, loadAll]);

  useEffect(() => {
    const onOnline = () => {
      setOnline(true);
      void handleFlushQueue();
    };
    const onOffline = () => {
      setOnline(false);
    };
    window.addEventListener('online', onOnline);
    window.addEventListener('offline', onOffline);
    return () => {
      window.removeEventListener('online', onOnline);
      window.removeEventListener('offline', onOffline);
    };
  }, [handleFlushQueue]);

  useEffect(() => () => {
    recognitionRef.current?.stop();
  }, []);

  const enqueueAndNotify = (action: Omit<OfflineAction, 'id' | 'createdAt'>) => {
    const updated = enqueueOfflineAction(action);
    setOfflineQueue(updated);
    setNotice(`Offline: queued "${action.label}" for automatic resend when back online.`);
  };

  const handleInboxDecision = async (item: InboxItem, decision?: 'allow' | 'deny', answer?: string) => {
    const label = `${item.project}: ${decision ? decision.toUpperCase() : 'Reply'}`;
    if (!online) {
      enqueueAndNotify({
        kind: 'inbox_answer',
        label,
        payload: { id: item.id, decision, answer },
      });
      setInboxItems((prev) => prev.filter((x) => x.id !== item.id));
      return;
    }
    setBusyKey(item.id);
    try {
      await answerInbox(item.id, { decision, answer });
      setInboxItems((prev) => prev.filter((x) => x.id !== item.id));
      setNotice(`Submitted ${label}.`);
      setError('');
    } catch (e) {
      if (isLikelyNetworkError(e)) {
        enqueueAndNotify({
          kind: 'inbox_answer',
          label,
          payload: { id: item.id, decision, answer },
        });
        setInboxItems((prev) => prev.filter((x) => x.id !== item.id));
      } else {
        setError(e instanceof Error ? e.message : String(e));
      }
    } finally {
      setBusyKey('');
    }
  };

  const handleWikiDecision = async (proposal: WikiPendingProposal, approve: boolean) => {
    const label = `${approve ? 'Approve' : 'Reject'} wiki ${proposal.page}`;
    const kind = approve ? 'memory_approve' : 'memory_reject';
    if (!online) {
      enqueueAndNotify({ kind, label, payload: { id: proposal.id, note: '' } });
      setPendingWiki((prev) => prev.filter((x) => x.id !== proposal.id));
      return;
    }
    setBusyKey(proposal.id);
    try {
      if (approve) {
        await approveMemoryPending(proposal.id);
      } else {
        await rejectMemoryPending(proposal.id);
      }
      setPendingWiki((prev) => prev.filter((x) => x.id !== proposal.id));
      setNotice(`${approve ? 'Approved' : 'Rejected'} ${proposal.page}.`);
      setError('');
    } catch (e) {
      if (isLikelyNetworkError(e)) {
        enqueueAndNotify({ kind, label, payload: { id: proposal.id, note: '' } });
        setPendingWiki((prev) => prev.filter((x) => x.id !== proposal.id));
      } else {
        setError(e instanceof Error ? e.message : String(e));
      }
    } finally {
      setBusyKey('');
    }
  };

  const handleSteerSend = async () => {
    const message = steerText.trim();
    if (!message) return;
    const project = selectedProject || 'default';
    const sessionKey = selectedSessionKey || 'default';
    const label = `Steer ${project}: ${message.slice(0, 32)}`;

    if (!online) {
      enqueueAndNotify({ kind: 'steer', label, payload: { project, session_key: sessionKey, message } });
      setSteerText('');
      return;
    }
    setBusyKey('steer');
    try {
      await sendMessage(project, { session_key: sessionKey, message });
      setSteerText('');
      setNotice(`Sent interrupt to ${project} (${sessionKey}).`);
      setError('');
    } catch (e) {
      if (isLikelyNetworkError(e)) {
        enqueueAndNotify({ kind: 'steer', label, payload: { project, session_key: sessionKey, message } });
        setSteerText('');
      } else {
        setError(e instanceof Error ? e.message : String(e));
      }
    } finally {
      setBusyKey('');
    }
  };

  const toggleVoiceInput = () => {
    if (listening) {
      recognitionRef.current?.stop();
      setListening(false);
      return;
    }
    const w = window as unknown as {
      SpeechRecognition?: SpeechRecognitionCtor;
      webkitSpeechRecognition?: SpeechRecognitionCtor;
    };
    const Ctor = w.SpeechRecognition || w.webkitSpeechRecognition;
    if (!Ctor) {
      setNotice('Browser speech recognition is unavailable here; type your steer interrupt directly.');
      return;
    }
    const rec = new Ctor();
    rec.lang = navigator.language || 'en-US';
    rec.interimResults = false;
    rec.maxAlternatives = 1;
    rec.onresult = (event) => {
      const transcript = event.results?.[0]?.[0]?.transcript?.trim();
      if (transcript) {
        setSteerText((prev) => (prev ? `${prev} ${transcript}` : transcript));
      }
    };
    rec.onerror = (ev) => {
      setListening(false);
      setNotice(`Voice input stopped (${ev.error || 'unavailable'}).`);
    };
    rec.onend = () => setListening(false);
    recognitionRef.current = rec;
    setListening(true);
    rec.start();
  };

  const handleForgetPreview = async () => {
    const sid = forgetSessionId.trim();
    if (!sid) return;
    setBusyKey('forget-preview');
    try {
      const res = await previewMemoryForget(sid);
      setForgetPreview(res);
      setNotice(`Dry-run complete: ${res.matched_entries.length} AI entries matched, ${res.protected_skips.length} human-zone entries protected.`);
      setError('');
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusyKey('');
    }
  };

  const handleForgetApply = async () => {
    if (!forgetPreview) return;
    setBusyKey('forget-apply');
    try {
      const res = await applyMemoryForget(forgetPreview.session_id);
      setForgetPreview(res);
      setNotice(`Applied session forget: removed ${res.removed_lines} AI-zone line(s); human-locked zones untouched.`);
      setError('');
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusyKey('');
    }
  };

  const totalPendingApprovals = inboxItems.length + pendingWiki.length;

  return (
    <div className="mx-auto w-full max-w-3xl space-y-4 pb-20 sm:pb-6" data-testid="mobile-control-page">
      <PageHeader
        title="Mobile Control Plane"
        description="Approvals, voice/text steer interrupts, offline queue, memory dry-run, and raw terminal drill-down."
        actions={(
          <div className="flex flex-wrap items-center gap-2">
            <span data-testid="connectivity-badge">
              <Badge variant={online ? 'success' : 'warning'}>
                <span className="inline-flex items-center gap-1">
                  {online ? <Wifi size={12} /> : <WifiOff size={12} />}
                  {online ? 'Online' : 'Offline'}
                </span>
              </Badge>
            </span>
            <Button
              size="sm"
              variant={terminalOpen ? 'primary' : 'secondary'}
              onClick={() => setTerminalOpen((v) => !v)}
              data-testid="mobile-terminal-toggle"
            >
              <Terminal size={14} />{terminalOpen ? 'Chat UI' : 'Raw Terminal'}
            </Button>
            <Button size="sm" variant="secondary" onClick={() => void loadAll()} data-testid="mobile-refresh-btn">
              <RefreshCw size={14} />Refresh
            </Button>
          </div>
        )}
      />

      {error && (
        <div className="rounded-control border border-red-500/40 bg-red-500/10 px-3 py-2 text-xs text-red-700 dark:text-red-300" data-testid="mobile-error">
          {error}
        </div>
      )}
      {notice && (
        <div className="rounded-control border border-emerald-500/40 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300" data-testid="mobile-notice">
          {notice}
        </div>
      )}

      {/* Offline Queue Banner */}
      {offlineQueue.length > 0 && (
        <div data-testid="offline-queue-card">
          <Card className="space-y-2 border-amber-500/40 bg-amber-500/5 p-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 text-xs font-semibold text-ink">
                <CloudOff size={15} className="text-amber-600 dark:text-amber-400" />
                <span data-testid="offline-queue-count">{offlineQueue.length} queued offline action{offlineQueue.length === 1 ? '' : 's'}</span>
              </div>
              <Button
                size="sm"
                variant="secondary"
                disabled={!online || flushing}
                onClick={() => void handleFlushQueue()}
                data-testid="offline-flush-btn"
              >
                {flushing ? 'Resending...' : 'Resend Now'}
              </Button>
            </div>
            <ul className="space-y-1">
              {offlineQueue.map((item) => (
                <li key={item.id} className="flex items-center justify-between gap-2 rounded border border-hairline bg-surface px-2.5 py-1.5 text-xs" data-testid="offline-queue-item">
                  <div className="min-w-0 flex-1">
                    <div className="truncate font-medium text-ink">{item.label}</div>
                    {item.lastError && <div className="truncate text-[11px] text-red-600 dark:text-red-400">{item.lastError}</div>}
                  </div>
                  <button
                    type="button"
                    aria-label="Drop queued action"
                    onClick={() => setOfflineQueue(removeOfflineAction(item.id))}
                    className="grid h-8 w-8 shrink-0 place-items-center rounded text-ink-mute hover:text-red-600"
                  >
                    <Trash2 size={13} />
                  </button>
                </li>
              ))}
            </ul>
          </Card>
        </div>
      )}

      {/* Raw Terminal Drill-Down Panel */}
      {terminalOpen && (
        <div
          data-testid="mobile-raw-terminal"
          className="space-y-2 rounded-card border border-white/10 bg-[#0d1117] p-3.5 font-mono text-xs text-emerald-300 shadow-ui-1"
        >
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-white/10 pb-2">
            <span className="flex items-center gap-1.5 font-semibold text-white">
              <Terminal size={13} />Raw Terminal Drill-Down
            </span>
            {selectedProject && (
              <Link to={`/sessions/${selectedProject}`} className="text-sky-400 hover:underline">
                Open live session →
              </Link>
            )}
          </div>
          <div className="break-all">$ bothouse status --project {selectedProject || 'default'}</div>
          <div className="break-all">$ bothouse memory pending list</div>
          <div className="text-emerald-400/80">
            Pending approvals: {totalPendingApprovals} · Offline queue: {offlineQueue.length} · Link: {online ? 'online' : 'offline'}
          </div>
        </div>
      )}

      {/* Voice / Text Steer Interrupt Composer */}
      <div data-testid="steer-composer-card">
        <Card className="space-y-3 p-3.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-sm font-semibold text-ink">Voice / Text Steer Interrupt</h2>
            <div className="flex flex-wrap items-center gap-1.5">
              <select
                aria-label="Target project"
                value={selectedProject}
                onChange={(e) => setSelectedProject(e.target.value)}
                className="h-9 max-w-[140px] rounded-control border border-hairline bg-surface px-2 text-xs text-ink"
                data-testid="steer-project-select"
              >
                {roles.length === 0 ? (
                  <option value="">default</option>
                ) : (
                  roles.map((r) => (
                    <option key={r.name} value={r.name}>{r.name}</option>
                  ))
                )}
              </select>
              {sessions.length > 0 && (
                <select
                  aria-label="Target session"
                  value={selectedSessionKey}
                  onChange={(e) => setSelectedSessionKey(e.target.value)}
                  className="h-9 max-w-[140px] rounded-control border border-hairline bg-surface px-2 text-xs text-ink"
                  data-testid="steer-session-select"
                >
                  {sessions.map((s) => (
                    <option key={s.session_key} value={s.session_key}>{s.name || s.session_key}</option>
                  ))}
                </select>
              )}
            </div>
          </div>

          <div className="flex flex-wrap gap-1.5">
            {QUICK_STEER_PROMPTS.map((preset) => (
              <button
                key={preset}
                type="button"
                onClick={() => setSteerText(preset)}
                className="rounded-pill border border-hairline bg-surface-sunken/60 px-2.5 py-1 text-[11px] text-ink-soft hover:border-accent hover:text-ink"
              >
                {preset}
              </button>
            ))}
          </div>

          <div className="flex items-stretch gap-2">
            <button
              type="button"
              onClick={toggleVoiceInput}
              aria-label={listening ? 'Stop voice input' : 'Start voice input'}
              className={cn(
                'grid min-h-[44px] w-11 shrink-0 place-items-center rounded-control border transition-colors',
                listening
                  ? 'border-red-500 bg-red-500/15 text-red-600 dark:text-red-400'
                  : 'border-hairline bg-surface-sunken text-ink-soft hover:text-ink',
              )}
              data-testid="steer-voice-btn"
            >
              {listening ? <MicOff size={18} /> : <Mic size={18} />}
            </button>
            <input
              type="text"
              value={steerText}
              onChange={(e) => setSteerText(e.target.value)}
              onKeyDown={(e) => { if (e.key === 'Enter') void handleSteerSend(); }}
              placeholder={online ? 'Interrupt or steer active agent...' : 'Offline: message will queue & auto-send...'}
              className="min-h-[44px] min-w-0 flex-1 rounded-control border border-hairline bg-surface px-3 text-sm text-ink"
              data-testid="steer-input"
            />
            <Button
              size="sm"
              disabled={!steerText.trim() || busyKey === 'steer'}
              onClick={() => void handleSteerSend()}
              className="min-h-[44px] shrink-0 px-3"
              data-testid="steer-send-btn"
            >
              <Send size={15} />Send
            </Button>
          </div>
        </Card>
      </div>

      {/* Unified Approvals Feed: Agent Permissions/Asks + Wiki Pending Writes */}
      <div className="space-y-3" data-testid="approvals-section">
        <div className="flex items-center justify-between">
          <h2 className="text-sm font-semibold text-ink">Approvals &amp; Pending Memory ({totalPendingApprovals})</h2>
          <Link to="/review" className="text-xs text-accent-text hover:underline">Open Diff Review →</Link>
        </div>

        {loading ? (
          <LoadingState />
        ) : totalPendingApprovals === 0 ? (
          <EmptyState icon={ShieldCheck} message="All clear" hint="No pending agent permissions or background wiki proposals." />
        ) : (
          <div className="space-y-3">
            {inboxItems.map((item) => (
              <div key={item.id} data-testid={`approval-inbox-${item.id}`}>
                <Card className="space-y-2.5 p-3.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2 min-w-0">
                      <Badge variant={item.kind === 'exception' ? 'danger' : 'warning'}>{item.kind}</Badge>
                      <span className="truncate text-xs font-semibold text-ink">{item.project}</span>
                    </div>
                    {item.at && (
                      <span className="inline-flex items-center gap-1 text-[11px] text-ink-mute">
                        <Clock size={11} />{formatTime(item.at)}
                      </span>
                    )}
                  </div>
                  <div className="text-sm font-medium text-ink break-words">{item.title}</div>
                  {item.text && <p className="text-xs text-ink-soft whitespace-pre-wrap break-words">{item.text}</p>}

                  {item.kind === 'permission' ? (
                    <div className="grid grid-cols-2 gap-2 pt-1">
                      <Button
                        size="sm"
                        disabled={busyKey === item.id}
                        onClick={() => void handleInboxDecision(item, 'allow')}
                        className="min-h-[44px]"
                        data-testid={`inbox-allow-${item.id}`}
                      >
                        <Check size={14} />Allow
                      </Button>
                      <Button
                        size="sm"
                        variant="secondary"
                        disabled={busyKey === item.id}
                        onClick={() => void handleInboxDecision(item, 'deny')}
                        className="min-h-[44px]"
                        data-testid={`inbox-deny-${item.id}`}
                      >
                        <X size={14} />Deny
                      </Button>
                    </div>
                  ) : (
                    <div className="flex items-center gap-2 pt-1">
                      <input
                        type="text"
                        value={replyDrafts[item.id] ?? ''}
                        onChange={(e) => setReplyDrafts((prev) => ({ ...prev, [item.id]: e.target.value }))}
                        placeholder="Quick reply..."
                        className="min-h-[44px] min-w-0 flex-1 rounded-control border border-hairline bg-surface px-2.5 text-xs text-ink"
                      />
                      <Button
                        size="sm"
                        disabled={!(replyDrafts[item.id] ?? '').trim() || busyKey === item.id}
                        onClick={() => void handleInboxDecision(item, undefined, (replyDrafts[item.id] ?? '').trim())}
                        className="min-h-[44px] shrink-0"
                      >
                        Reply
                      </Button>
                    </div>
                  )}
                </Card>
              </div>
            ))}

            {pendingWiki.map((prop) => (
              <div key={prop.id} data-testid={`approval-wiki-${prop.id}`}>
                <Card className="space-y-2.5 p-3.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2 min-w-0">
                      <Badge variant="info">wiki pending</Badge>
                      <span className="truncate font-mono text-xs font-semibold text-ink">{prop.page}</span>
                    </div>
                    <span className="text-[11px] text-ink-mute">{prop.source}</span>
                  </div>
                  <p className="text-xs text-ink-soft break-words">{prop.summary}</p>
                  {prop.diff_preview && (
                    <pre className="max-h-36 overflow-auto rounded-control border border-hairline bg-surface-sunken p-2 font-mono text-[11px] text-ink-soft whitespace-pre-wrap break-words">
                      {prop.diff_preview}
                    </pre>
                  )}
                  <div className="grid grid-cols-2 gap-2 pt-1">
                    <Button
                      size="sm"
                      disabled={busyKey === prop.id}
                      onClick={() => void handleWikiDecision(prop, true)}
                      className="min-h-[44px]"
                      data-testid={`wiki-approve-${prop.id}`}
                    >
                      <Check size={14} />Approve Write
                    </Button>
                    <Button
                      size="sm"
                      variant="secondary"
                      disabled={busyKey === prop.id}
                      onClick={() => void handleWikiDecision(prop, false)}
                      className="min-h-[44px]"
                      data-testid={`wiki-reject-${prop.id}`}
                    >
                      <X size={14} />Reject
                    </Button>
                  </div>
                </Card>
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Session Memory Forget --dry-run -> Explicit Confirm */}
      <div data-testid="memory-forget-card">
        <Card className="space-y-3 p-3.5">
          <div className="flex items-center gap-2">
            <ShieldAlert size={16} className="text-amber-600 dark:text-amber-400" />
            <div>
              <h2 className="text-sm font-semibold text-ink">Memory Forget (Dry-Run First)</h2>
              <p className="text-xs text-ink-soft">Preview session-derived AI entries before forgetting. Human-locked zones are always preserved.</p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <input
              type="text"
              value={forgetSessionId}
              onChange={(e) => {
                setForgetSessionId(e.target.value);
                setForgetPreview(null);
              }}
              placeholder="Session ID (e.g. sess-alpha)"
              className="min-h-[44px] min-w-0 flex-1 rounded-control border border-hairline bg-surface px-3 text-sm text-ink"
              data-testid="forget-session-input"
            />
            <Button
              size="sm"
              variant="secondary"
              disabled={!forgetSessionId.trim() || busyKey === 'forget-preview'}
              onClick={() => void handleForgetPreview()}
              className="min-h-[44px]"
              data-testid="forget-preview-btn"
            >
              Preview (--dry-run)
            </Button>
          </div>

          {forgetPreview && (
            <div className="space-y-2 rounded-control border border-hairline bg-surface-sunken/50 p-3 text-xs" data-testid="forget-preview-result">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="font-semibold text-ink">
                  {forgetPreview.applied ? 'Applied' : 'Dry-Run Preview'}: {forgetPreview.matched_entries.length} removable · {forgetPreview.protected_skips.length} human-protected
                </span>
                {!forgetPreview.applied && forgetPreview.matched_entries.length > 0 && (
                  <Button
                    size="sm"
                    variant="danger"
                    disabled={busyKey === 'forget-apply'}
                    onClick={() => void handleForgetApply()}
                    data-testid="forget-confirm-btn"
                  >
                    Confirm Forget
                  </Button>
                )}
              </div>
              {forgetPreview.matched_entries.map((m, idx) => (
                <div key={`${m.page}-${m.line_number}-${idx}`} className="rounded bg-red-500/10 px-2 py-1 font-mono text-[11px] text-red-700 dark:text-red-300 break-words">
                  - {m.page}:{m.line_number} {m.line}
                </div>
              ))}
              {forgetPreview.protected_skips.map((s, idx) => (
                <div key={`${s.page}-${s.line_number}-${idx}`} className="rounded bg-emerald-500/10 px-2 py-1 font-mono text-[11px] text-emerald-700 dark:text-emerald-300 break-words">
                  LOCKED {s.page}:{s.line_number} {s.line}
                </div>
              ))}
            </div>
          )}
        </Card>
      </div>
    </div>
  );
}
