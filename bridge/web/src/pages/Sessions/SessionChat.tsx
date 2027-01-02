import { HistoricalSessionNotice, useSessionTarget } from '@/components/HistoricalSessionNotice';
import { useEffect, useState, useRef, useCallback } from 'react';
import { useTranslation } from 'react-i18next';
import { useParams, Link, useLocation, useNavigate } from 'react-router-dom';
import {
  ArrowLeft, Send, User, RotateCw, Circle, WifiOff,
  Copy, Check, FileText, Loader2, Slash, ChevronDown,
  Square, Zap, ListOrdered,
} from 'lucide-react';
import { Badge, Button } from '@/components/ui';
import { getSession, listSessions, type Session, type SessionDetail } from '@/api/sessions';
import { getProject, shownName } from '@/api/projects';
import { listRoles, type RoleInfo } from '@/api/roles';
import { stopProjectAtomic } from '@/api/uxActions';
import { EarlierHistoryButton } from '@/components/EarlierHistoryButton';
import { HISTORY_PAGE_SIZE, historyRows, useEarlierHistory } from '@/hooks/useEarlierHistory';
import { useSessionModel } from '@/hooks/useSessionModel';
import { useBridgeSocket, fetchBridgeConfig, type BridgeConfig, type BridgeIncoming, type BridgeStatus, type DeliveryMode } from '@/hooks/useBridgeSocket';
import Markdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import rehypeHighlight from 'rehype-highlight';
import { cn } from '@/lib/utils';
import { copyText } from '@/lib/clipboard';
import { LibraryAvatar } from '@/components/library/LibraryAvatar';
import { resolveRoleAvatar, useAvatarStyle } from '@/lib/avatarMap';
import CommandPalette, { type SlashCommand, slashCommands } from './CommandPalette';
import CommandResultPanel, { type CommandResult } from './CommandResultPanel';
import NewSessionDialog from './NewSessionDialog';
import RoleSessionDrawer from './RoleSessionDrawer';
import { RateLimitCard, type QueuedPrompt } from './RateLimitCard';
import { webSessionKey } from './sessionListModel';

// ── Markdown renderers ───────────────────────────────────────

function CopyButton({ code }: { code: string }) {
  const [copied, setCopied] = useState(false);
  const handleCopy = () => {
    void copyText(code);
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  };
  return (
    <button
      onClick={handleCopy}
      className="absolute top-2 right-2 p-1.5 rounded-md bg-gray-200/80 dark:bg-gray-700/80 hover:bg-gray-300 dark:hover:bg-gray-600 text-gray-500 dark:text-gray-400 opacity-0 group-hover:opacity-100 transition-opacity z-10"
    >
      {copied ? <Check size={12} /> : <Copy size={12} />}
    </button>
  );
}

function PreBlock({ children, ...props }: React.HTMLAttributes<HTMLPreElement>) {
  const codeEl = (children as any)?.props;
  const lang = codeEl?.className?.replace(/^language-/, '') || '';
  const code = typeof codeEl?.children === 'string' ? codeEl.children.replace(/\n$/, '') : '';
  return (
    <div className="not-prose relative group my-4">
      {lang && (
        <div className="absolute top-0 left-0 px-2.5 py-1 text-[10px] font-medium uppercase tracking-wider text-gray-400 dark:text-gray-500 bg-gray-100 dark:bg-gray-800 rounded-tl-lg rounded-br-lg border-b border-r border-gray-200 dark:border-gray-700 font-mono" data-ui="code-lang">
          {lang}
        </div>
      )}
      <CopyButton code={code} />
      <pre className="overflow-x-auto rounded-lg bg-[#fafafa] dark:bg-[#0d1117] border border-gray-200 dark:border-gray-700/60 p-4 pt-8 text-[13px] leading-[1.6] font-mono" {...props}>
        {children}
      </pre>
    </div>
  );
}

function InlineCode({ children, className, ...props }: React.HTMLAttributes<HTMLElement>) {
  if (className) return <code className={className} {...props}>{children}</code>;
  return (
    <code className="px-1.5 py-0.5 rounded-md bg-gray-100 dark:bg-gray-800 text-pink-600 dark:text-pink-400 text-[0.875em] font-mono border border-gray-200/60 dark:border-gray-700/40" {...props}>
      {children}
    </code>
  );
}

function RenderMarkdown({ content }: { content: string }) {
  return (
    <div className={cn(
      'prose max-w-none dark:prose-invert',
      'prose-headings:font-semibold prose-headings:tracking-tight',
      'prose-h1:text-xl prose-h1:mt-5 prose-h1:mb-3 prose-h1:pb-1.5 prose-h1:border-b prose-h1:border-gray-200 dark:prose-h1:border-gray-700', // taste-skill-ignore: markdown h1 下划线是正文排版，不是页面分割线
      'prose-h2:text-lg prose-h2:mt-5 prose-h2:mb-2',
      'prose-h3:text-base prose-h3:mt-4 prose-h3:mb-2',
      'prose-p:my-2.5 prose-p:leading-relaxed',
      'prose-li:my-0.5', 'prose-ul:my-2 prose-ol:my-2',
      'prose-a:text-accent prose-a:no-underline hover:prose-a:underline',
      'prose-strong:text-gray-900 dark:prose-strong:text-white prose-strong:font-semibold',
      'prose-blockquote:border-l-[3px] prose-blockquote:border-accent/40 prose-blockquote:bg-accent/[0.03] prose-blockquote:rounded-r-lg prose-blockquote:py-0.5 prose-blockquote:px-4 prose-blockquote:my-3 prose-blockquote:not-italic prose-blockquote:text-gray-600 dark:prose-blockquote:text-gray-300',
      'prose-hr:my-5 prose-hr:border-gray-200 dark:prose-hr:border-gray-700',
      'prose-table:text-sm prose-th:bg-gray-50 dark:prose-th:bg-gray-800 prose-th:px-3 prose-th:py-2 prose-td:px-3 prose-td:py-2',
      'prose-img:rounded-lg',
    )}>
      <Markdown remarkPlugins={[remarkGfm]} rehypePlugins={[rehypeHighlight]} components={{ pre: PreBlock as any, code: InlineCode as any }}>
        {content}
      </Markdown>
    </div>
  );
}

// ── Chat message types ───────────────────────────────────────

interface ChatMsg {
  id: string;
  role: 'user' | 'assistant' | 'system';
  content: string;
  format?: 'text' | 'markdown' | 'card' | 'buttons' | 'image' | 'file';
  card?: any;
  buttons?: { text: string; data: string }[][];
  imageUrl?: string;
  fileName?: string;
  fileSize?: number;
  streaming?: boolean;
  previewHandle?: string;
  timestamp?: string;
}

// ── Card renderer ────────────────────────────────────────────

function CardBlock({ card, onAction }: { card: any; onAction: (v: string) => void }) {
  if (!card) return null;
  return (
    <div className="rounded-xl border border-gray-200 dark:border-gray-700 overflow-hidden">
      {card.header && (
        <div className={cn('px-4 py-2.5 font-semibold text-sm text-white', colorToBg(card.header.color))}>
          {card.header.title}
        </div>
      )}
      <div className="p-4 space-y-3">
        {card.elements?.map((el: any, i: number) => (
          <CardElement key={i} el={el} onAction={onAction} />
        ))}
      </div>
    </div>
  );
}

function CardElement({ el, onAction }: { el: any; onAction: (v: string) => void }) {
  if (el.type === 'markdown') return <RenderMarkdown content={el.content} />;
  if (el.type === 'divider') return <hr data-ui="card-divider" className="border-gray-200 dark:border-gray-700" />;
  if (el.type === 'note') return <p className="text-xs text-gray-400">{el.text}</p>;
  if (el.type === 'actions') {
    return (
      <div className="flex flex-wrap gap-2">
        {el.buttons?.map((btn: any, j: number) => (
          <button key={j} onClick={() => onAction(btn.value)} className={cn(
            'px-3 py-1.5 rounded-lg text-xs font-medium transition-colors',
            btn.btn_type === 'primary' ? 'bg-accent text-white dark:text-black yellow:text-gray-900 hover:bg-accent-dim' :
            btn.btn_type === 'danger' ? 'bg-red-500 text-white hover:bg-red-600' :
            'bg-gray-100 dark:bg-gray-800 text-gray-700 dark:text-gray-300 hover:bg-gray-200 dark:hover:bg-gray-700',
          )}>
            {btn.text}
          </button>
        ))}
      </div>
    );
  }
  if (el.type === 'list_item') {
    return (
      <div className="flex items-center justify-between">
        <span className="text-sm text-gray-700 dark:text-gray-300">{el.text}</span>
        <button onClick={() => onAction(el.btn_value)} className="px-2.5 py-1 rounded-lg text-xs font-medium bg-accent text-white dark:text-black yellow:text-gray-900 hover:bg-accent-dim">
          {el.btn_text}
        </button>
      </div>
    );
  }
  if (el.type === 'select') {
    return (
      <select
        defaultValue={el.init_value}
        onChange={(e) => onAction(e.target.value)}
        className="w-full px-3 py-2 text-sm rounded-lg border border-gray-300 dark:border-gray-700 bg-white dark:bg-gray-800 text-gray-900 dark:text-white"
      >
        {el.options?.map((opt: any, j: number) => (
          <option key={j} value={opt.value}>{opt.text}</option>
        ))}
      </select>
    );
  }
  return null;
}

function colorToBg(c?: string) {
  const map: Record<string, string> = {
    blue: 'bg-blue-600', green: 'bg-green-600', red: 'bg-red-600', orange: 'bg-orange-500',
    purple: 'bg-purple-600', grey: 'bg-gray-600', turquoise: 'bg-teal-600', violet: 'bg-violet-600', // taste-skill-ignore: 平台卡片官方色名映射，取值来自消息数据
    indigo: 'bg-indigo-600', wathet: 'bg-sky-500', yellow: 'bg-yellow-500', carmine: 'bg-rose-600', // taste-skill-ignore: 同上，非页面强调色
  };
  return map[c || ''] || 'bg-gray-800';
}

// ── Buttons renderer ─────────────────────────────────────────

function ButtonsBlock({ content, buttons, onAction }: { content: string; buttons: { text: string; data: string }[][]; onAction: (v: string) => void }) {
  return (
    <div className="space-y-3">
      <RenderMarkdown content={content} />
      {buttons.map((row, i) => (
        <div key={i} className="flex flex-wrap gap-2">
          {row.map((btn, j) => (
            <button key={j} onClick={() => onAction(btn.data)} className="px-3 py-1.5 rounded-lg text-xs font-medium bg-accent text-white dark:text-black yellow:text-gray-900 hover:bg-accent-dim transition-colors">
              {btn.text}
            </button>
          ))}
        </div>
      ))}
    </div>
  );
}

// ── File/Image attachments ───────────────────────────────────

function FileBlock({ name, size }: { name: string; size?: number }) {
  return (
    <div className="flex items-center gap-2 px-3 py-2 rounded-lg bg-gray-50 dark:bg-gray-800 border border-gray-200 dark:border-gray-700">
      <FileText size={16} className="text-gray-400 shrink-0" />
      <div className="min-w-0">
        <div className="text-sm font-medium text-gray-900 dark:text-white truncate">{name}</div>
        {size !== undefined && <div className="text-xs text-gray-400">{(size / 1024).toFixed(1)} KB</div>}
      </div>
    </div>
  );
}

function ImageBlock({ url }: { url: string }) {
  return <img src={url} alt="" className="max-w-sm rounded-lg border border-gray-200 dark:border-gray-700" />;
}

// ── Connection status badge ──────────────────────────────────

function StatusBadge({ status }: { status: BridgeStatus }) {
  const { t } = useTranslation();
  if (status === 'connected') {
    return (
      <span className="flex items-center gap-1 text-[10px] text-emerald-600 dark:text-emerald-400 bg-emerald-50 dark:bg-emerald-900/20 px-1.5 py-0.5 rounded-full">
        <Circle size={5} className="fill-current" /> {t('sessions.bridgeConnected', 'connected')}
      </span>
    );
  }
  if (status === 'connecting' || status === 'registering') {
    return (
      <span className="flex items-center gap-1 text-[10px] text-yellow-600 dark:text-yellow-400 bg-yellow-50 dark:bg-yellow-900/20 px-1.5 py-0.5 rounded-full">
        <Loader2 size={9} className="animate-spin" /> {t('sessions.bridgeConnecting', 'connecting...')}
      </span>
    );
  }
  return (
    <span className="flex items-center gap-1 text-[10px] text-gray-400 bg-gray-100 dark:bg-gray-800 px-1.5 py-0.5 rounded-full">
      <WifiOff size={9} /> {t('sessions.bridgeDisconnected', 'disconnected')}
    </span>
  );
}

function SessionMsgCopyButton({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);
  const handleCopy = () => {
    void copyText(text);
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  };
  return (
    <button
      onClick={handleCopy}
      className="absolute -bottom-3 right-2 p-1 rounded-md bg-gray-100/90 dark:bg-gray-700/90 hover:bg-gray-200 dark:hover:bg-gray-600 text-gray-400 hover:text-gray-600 dark:hover:text-gray-200 opacity-0 group-hover/msg:opacity-100 transition-opacity"
      title="Copy"
    >
      {copied ? <Check size={12} /> : <Copy size={12} />}
    </button>
  );
}

// ── Slash commands ───────────────────────────────────────────

/** 这些命令改的是会话本身，结果进消息流；其余已知命令的第一条回复进右侧结果面板。 */
const CHAT_COMMANDS = new Set(['/new', '/stop', '/switch', '/delete-mode', '/upgrade']);
const KNOWN_COMMANDS = new Set(slashCommands.map(c => c.cmd));

// ── Main component ───────────────────────────────────────────

/**
 * 一条会话的聊天页。原「对话」页（/chat/:name）并进来以后，这里也管：
 * 斜杠命令面板和结果面板、同角色会话抽屉（切换 / 新建）、角色头像，
 * 以及没有 id 的 /sessions/:project —— 该角色的 Web 会话（bridge:web-admin:<project>），没有会话也能发第一句。
 */
export default function SessionChat() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  // Keep ?embed=desktop and other params when switching sessions inside the page.
  const { search } = useLocation();
  const { project = '', id = '' } = useParams<{ project: string; id: string }>();
  const webMode = !id;
  const [session, setSession] = useState<SessionDetail | null>(null);
  const [roleSessions, setRoleSessions] = useState<Session[]>([]);
  const [unavailable, setUnavailable] = useState(false);
  const [shown, setShown] = useState('');
  const [agentType, setAgentType] = useState<string | undefined>();
  useEffect(() => {
    setShown('');
    setAgentType(undefined);
    if (project) getProject(project).then((p) => { setShown(shownName(p)); setAgentType(p.agent_type); }).catch(() => {});
  }, [project]);
  const avatarStyle = useAvatarStyle();
  const roleName = shown || project;
  const avatarUrl = resolveRoleAvatar({ name: roleName, agentType }, avatarStyle);
  const [messages, setMessages] = useState<ChatMsg[]>([]);
  const [input, setInput] = useState('');
  const [sending, setSending] = useState(false);
  const [loading, setLoading] = useState(true);
  const [typing, setTyping] = useState(false);
  const [bridgeCfg, setBridgeCfg] = useState<BridgeConfig | null>(null);
  const [deliveryMode, setDeliveryMode] = useState<DeliveryMode>('queue');
  const [stopping, setStopping] = useState(false);
  const [stopNotice, setStopNotice] = useState('');
  const [roleMeta, setRoleMeta] = useState<RoleInfo | null>(null);
  const [coolingUntilMs, setCoolingUntilMs] = useState(0);
  const [queuedPrompts, setQueuedPrompts] = useState<QueuedPrompt[]>([]);
  const queuedPromptsRef = useRef<QueuedPrompt[]>([]);
  queuedPromptsRef.current = queuedPrompts;
  const messagesEnd = useRef<HTMLDivElement>(null);

  const refreshRoleMeta = useCallback(async (proj: string) => {
    if (!proj) return;
    try {
      const res = await listRoles();
      const found = (res.roles || []).find(r => r.name === proj) || null;
      setRoleMeta(found);
      const ts = found?.cooling_until ? Date.parse(found.cooling_until) : NaN;
      setCoolingUntilMs(Number.isFinite(ts) && ts > Date.now() ? ts : 0);
    } catch {
      // Older backend or isolated test without /roles mock.
    }
  }, []);

  useEffect(() => {
    setRoleMeta(null);
    setCoolingUntilMs(0);
    setStopNotice('');
    if (project) void refreshRoleMeta(project);
  }, [project, refreshRoleMeta]);

  // Command palette / result panel / session drawer
  const [cmdOpen, setCmdOpen] = useState(false);
  const [drawerOpen, setDrawerOpen] = useState(false);
  // The new-session confirmation, bound to the view that opened it (project, viewed session, routing key).
  const [newSessionView, setNewSessionView] = useState<{ project: string; viewedId: string; key: string }>();
  const [cmdResult, setCmdResult] = useState<CommandResult | null>(null);
  const cmdBtnRef = useRef<HTMLButtonElement>(null);
  // A slash command waiting for its first reply, which goes to the result panel instead of the stream.
  const pendingCmdRef = useRef<string | null>(null);
  // Mirrors cmdResult.command so card actions inside the panel route their follow-up back to it.
  const cmdPanelRef = useRef<string | null>(null);
  useEffect(() => {
    cmdPanelRef.current = cmdResult?.command ?? null;
  }, [cmdResult]);

  const webKey = project ? webSessionKey(project) : '';
  const sessionKey = webMode ? webKey : session?.session_key || '';
  const sessionKeyRef = useRef('');
  sessionKeyRef.current = sessionKey;
  const sessionModel = useSessionModel(project, webMode || session?.id === id ? sessionKey : '', session?.id || id);
  // The storage session this page shows. A send carries its ID so the Bridge refuses it when the
  // key has moved on to another session (another tab ran /new or switched) instead of writing there.
  // The role's Web page with no session yet learns its ID from the first send (session_bound).
  const [bound, setBound] = useState<{ key: string; id: string }>();
  const loaded = session && (webMode || session.id === id) ? session : null;
  const displayed = webMode && bound?.key === webKey
    ? { id: bound.id, session_key: webKey, active: true } : loaded;
  const target = useSessionTarget(project, displayed);

  // Load session data + bridge config + this role's other sessions (for the drawer)
  const loadVersion = useRef(0);
  const fetchSession = useCallback(async () => {
    if (!project) return;
    const version = ++loadVersion.current;
    try {
      setLoading(true);
      setUnavailable(false);
      const [list, cfg] = await Promise.all([
        listSessions(project).then(r => r.sessions || []).catch(() => [] as Session[]),
        fetchBridgeConfig(),
      ]);
      if (loadVersion.current !== version) return;
      const sorted = [...list].sort(
        (a, b) => (b.updated_at || b.created_at || '').localeCompare(a.updated_at || a.created_at || ''),
      );
      setRoleSessions(sorted);
      setBridgeCfg(cfg);
      const targetId = webMode ? sorted.find(s => s.active && s.session_key === webSessionKey(project))?.id : id;
      if (!targetId) {
        setSession(null);
        setMessages([]);
        return;
      }
      const data = await getSession(project, targetId, HISTORY_PAGE_SIZE).catch(() => null);
      if (loadVersion.current !== version) return;
      if (!data) {
        setUnavailable(true);
        return;
      }
      setSession(data);
      setMessages(historyRows(data));
    } finally {
      if (loadVersion.current === version) setLoading(false);
    }
  }, [project, id, webMode]);

  useEffect(() => {
    setSession(null);
    setBound(undefined);
    setMessages([]);
    setCmdResult(null);
    pendingCmdRef.current = null;
    setNewSessionView(undefined);
    void fetchSession();
    return () => { loadVersion.current++; };
  }, [fetchSession]);

  // Handle bridge incoming messages — only the ones for this conversation
  const handleBridgeMessage = useCallback((msg: BridgeIncoming) => {
    if (msg.type === 'session_bound') {
      if (webMode && msg.project === project && msg.session_key === webKey) {
        setBound({ key: webKey, id: msg.active_session_id });
      } else if (msg.expected_session_id && msg.active_session_id !== msg.expected_session_id) {
        target.reject({ ...msg, type: 'session_changed' });
      }
      return;
    }
    if (msg.type === 'session_changed') {
      if (target.reject(msg)) {
        setMessages(prev => prev.filter(m => m.id !== msg.msg_id));
        if (msg.draft) setInput(prev => prev ? `${msg.draft}\n${prev}` : msg.draft);
      }
      return;
    }
    const msgKey = (msg as { session_key?: string }).session_key;
    if (msgKey && sessionKeyRef.current && msgKey !== sessionKeyRef.current) return;

    // A pending slash command: its first reply/card/buttons goes to the result panel.
    const pending = pendingCmdRef.current;
    if (pending && (msg.type === 'reply' || msg.type === 'card' || msg.type === 'buttons')) {
      pendingCmdRef.current = null;
      if (msg.type === 'card') {
        setCmdResult({ command: pending, content: '', format: 'card', card: msg.card });
      } else if (msg.type === 'buttons') {
        setCmdResult({ command: pending, content: msg.content, format: 'buttons', buttons: msg.buttons });
      } else if (msg.type === 'reply') {
        setCmdResult({ command: pending, content: msg.content, format: 'markdown' });
      }
      setTyping(false);
      return;
    }

    if (msg.type === 'reply') {
      setMessages(prev => {
        const streamIdx = prev.findIndex(m => m.streaming && !m.previewHandle && m.role === 'assistant');
        if (streamIdx >= 0) {
          const updated = [...prev];
          updated[streamIdx] = { ...updated[streamIdx], content: msg.content, format: (msg as any).format === 'markdown' ? 'markdown' : 'text', streaming: false };
          return updated;
        }
        return [...prev, {
          id: `reply-${Date.now()}`,
          role: 'assistant',
          content: msg.content,
          format: (msg as any).format === 'markdown' ? 'markdown' : 'text',
        }];
      });
      setTyping(false);
    } else if (msg.type === 'reply_stream') {
      const stream = msg as Extract<BridgeIncoming, { type: 'reply_stream' }>;
      setMessages(prev => {
        const idx = stream.preview_handle
          ? prev.findIndex(m => m.previewHandle === stream.preview_handle)
          : prev.findIndex(m => m.streaming && !m.previewHandle);
        if (idx >= 0) {
          const updated = [...prev];
          updated[idx] = { ...updated[idx], content: stream.full_text, streaming: !stream.done };
          return updated;
        }
        if (stream.preview_handle) return prev;
        return [...prev, { id: `stream-${Date.now()}`, role: 'assistant', content: stream.full_text, format: 'markdown', streaming: !stream.done }];
      });
      if (stream.done) setTyping(false);
    } else if (msg.type === 'card') {
      const card = msg as Extract<BridgeIncoming, { type: 'card' }>;
      setMessages(prev => [...prev, {
        id: `card-${Date.now()}`,
        role: 'assistant',
        content: '',
        format: 'card',
        card: card.card,
      }]);
      setTyping(false);
    } else if (msg.type === 'buttons') {
      const btns = msg as Extract<BridgeIncoming, { type: 'buttons' }>;
      setMessages(prev => [...prev, {
        id: `btn-${Date.now()}`,
        role: 'assistant',
        content: btns.content,
        format: 'buttons',
        buttons: btns.buttons,
      }]);
      setTyping(false);
    } else if (msg.type === 'typing_start') {
      setTyping(true);
    } else if (msg.type === 'typing_stop') {
      setMessages(prev => prev.map(m => m.previewHandle && m.streaming ? { ...m, streaming: false } : m));
      setTyping(false);
    } else if (msg.type === 'preview_start') {
      const ps = msg as Extract<BridgeIncoming, { type: 'preview_start' }>;
      const handle = `web-preview-${ps.ref_id}`;
      sendPreviewAck(ps.ref_id, handle);
      setMessages(prev => [...prev, {
        id: `stream-${handle}`,
        previewHandle: handle,
        role: 'assistant',
        content: ps.content,
        format: 'markdown',
        streaming: true,
      }]);
    } else if (msg.type === 'update_message') {
      const um = msg as Extract<BridgeIncoming, { type: 'update_message' }>;
      if (!um.preview_handle) return;
      setMessages(prev => prev.map(m => m.previewHandle === um.preview_handle ? { ...m, content: um.content } : m));
    } else if (msg.type === 'delete_message') {
      const deleted = msg as Extract<BridgeIncoming, { type: 'delete_message' }>;
      if (!deleted.preview_handle) return;
      setMessages(prev => prev.filter(m => m.previewHandle !== deleted.preview_handle));
    } else if (msg.type === 'error') {
      const errMsg = `${(msg as { code?: string }).code || ''} ${(msg as { message?: string }).message || ''}`;
      if (/429|rate[_\s-]?limit|quota|too many requests|限流/i.test(errMsg)) {
        setCoolingUntilMs(prev => Math.max(prev, Date.now() + 60_000));
        if (project) void refreshRoleMeta(project);
      }
      setTyping(false);
    }
  }, [target.reject, webMode, project, webKey, refreshRoleMeta]);

  const { status: bridgeStatus, sendMessage: bridgeSend, sendCardAction, sendPreviewAck, resetSession } = useBridgeSocket({
    bridgeCfg: sessionKey && !target.readOnly && (webMode || loaded) ? bridgeCfg : null,
    expectedSessionId: displayed?.id ?? '',
    sessionKey,
    projectName: project,
    deliveryMode,
    onMessage: handleBridgeMessage,
  });

  const earlier = useEarlierHistory(project, session);
  const visibleMessages: ChatMsg[] = [...earlier.rows, ...messages];
  const { readingEarlier } = earlier;
  useEffect(() => {
    if (!readingEarlier.current) messagesEnd.current?.scrollIntoView({ behavior: 'smooth' });
  }, [messages, typing, readingEarlier]);

  useEffect(() => {
    if (!sending) return;
    const timer = setTimeout(() => setSending(false), 300);
    return () => clearTimeout(timer);
  }, [sending]);

  const dispatchPrompt = useCallback((rawText: string) => {
    const content = rawText.trim();
    if (!content) return false;
    const msgId = bridgeSend(rawText);
    if (!msgId) return false;
    setSending(true);
    setStopNotice('');
    const cmdToken = content.split(' ')[0];
    if (KNOWN_COMMANDS.has(cmdToken) && !CHAT_COMMANDS.has(cmdToken)) {
      pendingCmdRef.current = cmdToken;
    } else {
      setMessages(prev => [...prev, {
        id: msgId,
        role: 'user',
        content,
      }]);
    }
    return true;
  }, [bridgeSend]);

  const flushQueuedPrompts = useCallback((summaryPrefix?: string) => {
    const pending = queuedPromptsRef.current;
    setQueuedPrompts([]);
    if (bridgeStatus !== 'connected' || target.readOnly) return;
    if (summaryPrefix) {
      const merged = pending.length > 0
        ? `${summaryPrefix}\n\n${pending.map(p => p.content).join('\n')}`
        : summaryPrefix;
      dispatchPrompt(merged);
      return;
    }
    for (const item of pending) {
      dispatchPrompt(item.content);
    }
  }, [bridgeStatus, target.readOnly, dispatchPrompt]);

  const handleSend = useCallback(() => {
    if (target.readOnly || !input.trim() || bridgeStatus !== 'connected') return;
    const content = input.trim();
    const cmdToken = content.split(' ')[0];
    const isSlash = KNOWN_COMMANDS.has(cmdToken);
    if (coolingUntilMs > Date.now() && !isSlash) {
      setQueuedPrompts(prev => [
        ...prev,
        { id: `q-${Date.now()}-${prev.length + 1}`, content, createdAt: Date.now() },
      ]);
      setInput('');
      return;
    }
    if (dispatchPrompt(input)) {
      setInput('');
    }
  }, [input, bridgeStatus, target.readOnly, coolingUntilMs, dispatchPrompt]);

  const handleAtomicStop = useCallback(async () => {
    if (!project || stopping) return;
    setStopping(true);
    setStopNotice('');
    try {
      const res = await stopProjectAtomic(project, { session_key: sessionKey, pause_watchdog: true });
      setTyping(false);
      setStopNotice(t('chat.stopAtomicNotice', { retries: res.cancelled_retries ?? 0 }));
    } catch {
      if (bridgeStatus === 'connected' && !target.readOnly) {
        bridgeSend('/stop');
      }
      setTyping(false);
      setStopNotice(t('chat.stopAtomicFallback'));
    } finally {
      setStopping(false);
    }
  }, [project, stopping, sessionKey, t, bridgeStatus, target.readOnly, bridgeSend]);

  const handleBackupSwitched = useCallback((newHome: string) => {
    setCoolingUntilMs(0);
    setRoleMeta(prev => prev ? {
      ...prev,
      cooling_until: undefined,
      account_home: newHome,
      backup_account_homes: (prev.backup_account_homes || []).filter(h => h !== newHome),
    } : prev);
    flushQueuedPrompts();
  }, [flushQueuedPrompts]);

  const handleModelSwitchedWithSummary = useCallback((_model: string, summary: string) => {
    setCoolingUntilMs(0);
    setRoleMeta(prev => prev ? { ...prev, cooling_until: undefined } : prev);
    flushQueuedPrompts(summary || undefined);
  }, [flushQueuedPrompts]);

  const handleCooldownExpired = useCallback(() => {
    setCoolingUntilMs(0);
    flushQueuedPrompts();
  }, [flushQueuedPrompts]);

  const defaultHandoffSummary = (() => {
    const recent = [...messages].reverse().find(m => m.content.trim())?.content.trim() || '';
    const snippet = recent.length > 160 ? `${recent.slice(0, 159)}…` : recent;
    return snippet ? `[Handoff summary] ${snippet}` : '';
  })();

  const handleKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      handleSend();
    }
    if (e.key === '/' && !input) {
      e.preventDefault();
      setCmdOpen(true);
    }
  };

  const handleCmdSelect = useCallback((cmd: SlashCommand) => {
    setCmdOpen(false);
    if (target.readOnly || bridgeStatus !== 'connected') return;
    const msgId = bridgeSend(cmd.cmd);
    if (!msgId) return;
    if (CHAT_COMMANDS.has(cmd.cmd)) {
      setMessages(prev => [...prev, { id: msgId, role: 'user', content: cmd.cmd }]);
    } else {
      pendingCmdRef.current = cmd.cmd;
    }
  }, [bridgeStatus, bridgeSend, target.readOnly]);

  const handleCardAction = useCallback((value: string) => {
    if (target.readOnly || bridgeStatus !== 'connected') return;
    if (cmdPanelRef.current) pendingCmdRef.current = cmdPanelRef.current;
    sendCardAction(value);
  }, [bridgeStatus, sendCardAction, target.readOnly]);

  // Opens a confirmation naming the session /new would clear; the reset itself is bound to it (confirmed_new_session).
  const handleNewSession = useCallback(() => {
    if (!project || !sessionKey || loading) return;
    setNewSessionView({ project, viewedId: session?.id || '', key: sessionKey });
    setDrawerOpen(false);
  }, [project, sessionKey, loading, session?.id]);

  const switchToSession = useCallback((s: Pick<Session, 'id'>) => {
    setDrawerOpen(false);
    navigate({ pathname: `/sessions/${project}/${s.id}`, search });
  }, [navigate, project, search]);

  const openWebSession = useCallback(() => {
    setDrawerOpen(false);
    navigate({ pathname: `/sessions/${project}`, search });
  }, [navigate, project, search]);

  if (loading && !session && roleSessions.length === 0) {
    return <div className="flex items-center justify-center h-64 text-gray-400">{t('common.loading')}</div>;
  }

  const canSend = !!sessionKey && bridgeStatus === 'connected';
  const title = webMode ? t('chat.defaultSession') : session?.name || id;

  return (
    <div className="flex h-[calc(100dvh-8rem)] flex-col animate-fade-in">
      {/* Header */}
      <div data-ui="chat-header" className="flex items-center justify-between pb-4 border-b border-gray-200 dark:border-gray-800">
        <div className="flex min-w-0 items-center gap-3">
          <Link to="/sessions" aria-label={t('common.back', '返回')} className="p-2 rounded-lg hover:bg-gray-100 dark:hover:bg-gray-800 transition-[background-color,transform] active:scale-[0.97] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50">
            <ArrowLeft size={18} className="text-gray-400" />
          </Link>
          <LibraryAvatar url={avatarUrl} name={roleName} size={40} />
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={() => setDrawerOpen(true)}
                title={t('chat.sessions')}
                className="flex min-w-0 items-center gap-1 rounded-md text-lg font-semibold text-gray-900 transition-[color,transform] hover:text-accent active:scale-[0.97] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50 dark:text-white"
              >
                <span className="truncate">{title}</span>
                <ChevronDown size={14} className="shrink-0 text-gray-400" />
              </button>
              <StatusBadge status={bridgeStatus} />
            </div>
            <div className="flex items-center gap-2 mt-0.5">
              <Badge>{roleName}</Badge>
              {session?.platform && <Badge variant="info">{session.platform}</Badge>}
              {sessionModel && <Badge className="min-w-0 max-w-40"><span className="truncate" title={`${t('providers.model')} · ${sessionModel}`}>{sessionModel}</span></Badge>}
              <span className="truncate text-xs text-gray-500">{sessionKey}</span>
            </div>
          </div>
        </div>
        <Button size="sm" variant="ghost" onClick={fetchSession}>
          <RotateCw size={14} /> {t('common.refresh')}
        </Button>
      </div>

      {/* Messages */}
      <div ref={earlier.viewport} onScroll={earlier.onScroll} className="flex-1 overflow-y-auto py-6 space-y-5">
        {earlier.before > 0 && <EarlierHistoryButton status={earlier.status} load={earlier.load} />}
        {messages.length === 0 && !loading && (
          <div className="flex flex-col items-center justify-center py-12 text-center">
            <div className="mb-4"><LibraryAvatar url={avatarUrl} name={roleName} size={64} /></div>
            <p className="mb-1 text-sm text-gray-400">{webMode ? t('chat.emptyHint') : t('sessions.noMessages')}</p>
            <p className="text-xs text-gray-400">{t('chat.slashHint')}</p>
          </div>
        )}
        {visibleMessages.map((msg) => {
          const isUser = msg.role === 'user';
          const isEmpty = !msg.content && !msg.card && !msg.buttons && !msg.imageUrl && !msg.fileName;
          return (
            <div key={msg.id} data-history-row={msg.id} className={cn('flex gap-3', isUser ? 'justify-end' : 'justify-start')}>
              {!isUser && (
                <div className="mt-1 shrink-0"><LibraryAvatar url={avatarUrl} name={roleName} size={32} /></div>
              )}
              <div className={cn(
                'group/msg relative rounded-2xl px-5 py-3.5 text-sm',
                isUser
                  ? 'bh-own-message max-w-[70%] bg-accent text-white dark:text-black yellow:text-gray-900 rounded-br-md'
                  : 'max-w-[85%] bg-white dark:bg-gray-800/80 border border-gray-200 dark:border-gray-700/60 text-gray-900 dark:text-gray-100 rounded-bl-md',
                msg.streaming && 'animate-pulse-subtle',
              )}>
                {isEmpty ? (
                  <p className="text-xs text-gray-400 dark:text-gray-500 italic">{t('chat.unsupportedMessage', '[Unsupported message]')}</p>
                ) : msg.format === 'card' ? (
                  <CardBlock card={msg.card} onAction={handleCardAction} />
                ) : msg.format === 'buttons' && msg.buttons ? (
                  <ButtonsBlock content={msg.content} buttons={msg.buttons} onAction={handleCardAction} />
                ) : msg.format === 'image' && msg.imageUrl ? (
                  <ImageBlock url={msg.imageUrl} />
                ) : msg.format === 'file' && msg.fileName ? (
                  <FileBlock name={msg.fileName} size={msg.fileSize} />
                ) : isUser ? (
                  <div className="whitespace-pre-wrap">{msg.content}</div>
                ) : (
                  <RenderMarkdown content={msg.content} />
                )}
                {msg.streaming && (
                  <span className="inline-block w-1.5 h-4 bg-accent/60 rounded-sm ml-0.5 animate-pulse" />
                )}
                {!isUser && !msg.streaming && msg.content && (
                  <SessionMsgCopyButton text={msg.content} />
                )}
              </div>
              {isUser && (
                <div className="w-8 h-8 rounded-lg bg-gray-200 dark:bg-gray-700 flex items-center justify-center shrink-0 mt-1">
                  <User size={16} className="text-gray-500" />
                </div>
              )}
            </div>
          );
        })}
        {typing && !messages.some(m => m.streaming) && (
          <div className="flex gap-3 justify-start">
            <div className="mt-1 shrink-0"><LibraryAvatar url={avatarUrl} name={roleName} size={32} /></div>
            <div className="rounded-2xl px-5 py-3.5 text-sm bg-white dark:bg-gray-800/80 border border-gray-200 dark:border-gray-700/60 rounded-bl-md">
              <div className="flex gap-1.5">
                <span className="w-2 h-2 bg-gray-400 rounded-full animate-bounce motion-reduce:animate-none" style={{ animationDelay: '0ms' }} />
                <span className="w-2 h-2 bg-gray-400 rounded-full animate-bounce motion-reduce:animate-none" style={{ animationDelay: '150ms' }} />
                <span className="w-2 h-2 bg-gray-400 rounded-full animate-bounce motion-reduce:animate-none" style={{ animationDelay: '300ms' }} />
              </div>
            </div>
          </div>
        )}
        <div ref={messagesEnd} />
      </div>

      {/* Input */}
      <div data-ui="chat-composer-rule" className="border-t border-gray-200 dark:border-gray-800 pt-3 pb-1 shrink-0">
        {!target.readOnly && (
          <RateLimitCard
            project={project}
            vendor={roleMeta?.vendor}
            currentModel={sessionModel || roleMeta?.conversation_model || roleMeta?.model}
            accountHome={roleMeta?.account_home}
            backupAccountHomes={roleMeta?.backup_account_homes}
            coolingUntilMs={coolingUntilMs}
            queuedPrompts={queuedPrompts}
            defaultSummary={defaultHandoffSummary}
            onBackupSwitched={handleBackupSwitched}
            onModelSwitchedWithSummary={handleModelSwitchedWithSummary}
            onFlushQueuedNow={() => flushQueuedPrompts()}
            onRemoveQueued={qid => setQueuedPrompts(prev => prev.filter(p => p.id !== qid))}
            onCooldownExpired={handleCooldownExpired}
          />
        )}
        {target.readOnly ? (
          <HistoricalSessionNotice draft={input} href={target.activeId ? `/sessions/${encodeURIComponent(project)}/${encodeURIComponent(target.activeId)}` : undefined} />
        ) : canSend ? (
          <div className="space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
              <div
                role="radiogroup"
                aria-label={t('chat.deliveryModeLabel')}
                className="inline-flex items-center rounded-lg border border-gray-200 bg-gray-50 p-0.5 dark:border-gray-700 dark:bg-gray-800/80"
              >
                <button
                  type="button"
                  role="radio"
                  aria-checked={deliveryMode === 'steer'}
                  data-testid="composer-mode-steer"
                  onClick={() => setDeliveryMode('steer')}
                  title={t('chat.deliverySteerHint')}
                  className={cn(
                    'inline-flex items-center gap-1 rounded-md px-2.5 py-1 text-[11px] font-medium transition-colors',
                    deliveryMode === 'steer'
                      ? 'bg-amber-500 text-white shadow-sm'
                      : 'text-gray-600 hover:text-gray-900 dark:text-gray-300 dark:hover:text-white',
                  )}
                >
                  <Zap size={11} />
                  {t('chat.deliverySteer')}
                </button>
                <button
                  type="button"
                  role="radio"
                  aria-checked={deliveryMode === 'queue'}
                  data-testid="composer-mode-queue"
                  onClick={() => setDeliveryMode('queue')}
                  title={t('chat.deliveryQueueHint')}
                  className={cn(
                    'inline-flex items-center gap-1 rounded-md px-2.5 py-1 text-[11px] font-medium transition-colors',
                    deliveryMode === 'queue'
                      ? 'bg-accent text-white shadow-sm dark:text-black'
                      : 'text-gray-600 hover:text-gray-900 dark:text-gray-300 dark:hover:text-white',
                  )}
                >
                  <ListOrdered size={11} />
                  {t('chat.deliveryQueue')}
                </button>
              </div>

              <div className="flex items-center gap-2">
                {stopNotice && (
                  <span
                    data-testid="composer-stop-notice"
                    role="status"
                    className="rounded-md bg-red-500/10 px-2 py-0.5 text-[11px] font-medium text-red-700 dark:text-red-300"
                  >
                    {stopNotice}
                  </span>
                )}
                <button
                  type="button"
                  data-testid="composer-stop-btn"
                  disabled={stopping}
                  onClick={() => { void handleAtomicStop(); }}
                  title={t('chat.stopAtomicHint')}
                  className="inline-flex items-center gap-1 rounded-lg border border-red-500/35 bg-red-500/10 px-2.5 py-1 text-[11px] font-semibold text-red-700 transition-colors hover:bg-red-500/20 disabled:opacity-50 dark:text-red-300"
                >
                  <Square size={10} className="fill-current" />
                  {t('chat.stopAtomic')}
                </button>
              </div>
            </div>

            <div className="flex gap-3">
              {/* Slash command palette trigger */}
              <div className="relative">
                <button
                  ref={cmdBtnRef}
                  type="button"
                  onClick={() => setCmdOpen(!cmdOpen)}
                  title={t('chat.commands')}
                  aria-label={t('chat.commands')}
                  aria-expanded={cmdOpen}
                  className={cn(
                    'grid h-full min-h-[46px] w-12 place-items-center rounded-xl border transition-[background-color,color,transform] active:scale-[0.97] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50',
                    cmdOpen
                      ? 'border-accent/40 bg-accent/10 text-accent'
                      : 'border-gray-300 text-gray-400 hover:bg-gray-100 hover:text-gray-600 dark:border-gray-700 dark:hover:bg-gray-800 dark:hover:text-gray-200',
                  )}
                >
                  <Slash size={18} />
                </button>
                <CommandPalette
                  open={cmdOpen}
                  onClose={() => setCmdOpen(false)}
                  onSelect={handleCmdSelect}
                  anchorRef={cmdBtnRef}
                />
              </div>
              <input
                value={input}
                onChange={(e) => setInput(e.target.value)}
                onKeyDown={handleKeyDown}
                placeholder={coolingUntilMs > Date.now() ? t('chat.rateLimitInputPlaceholder') : t('chat.inputPlaceholder')}
                className="flex-1 px-4 py-3 text-sm rounded-xl border border-gray-300 dark:border-gray-700 bg-white dark:bg-gray-800 text-gray-900 dark:text-white focus:outline-none focus:ring-2 focus:ring-accent/50 focus:border-accent transition-colors placeholder:text-gray-400"
                disabled={sending}
              />
              <button
                onClick={handleSend}
                disabled={sending || !input.trim()}
                aria-label={t('chat.send', '发送')}
                className="px-4 py-3 rounded-xl bg-accent text-white dark:text-black yellow:text-gray-900 hover:bg-accent-dim transition-[background-color,transform] active:scale-[0.97] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50 disabled:opacity-50 flex items-center gap-2"
              >
                {sending ? (
                  <Loader2 size={18} className="animate-spin" />
                ) : (
                  <Send size={18} />
                )}
              </button>
            </div>
          </div>
        ) : unavailable || (!webMode && !sessionKey && !loading) ? (
          <p className="px-4 py-3 text-sm text-gray-400">{t('chat.sessionUnavailable', 'Conversation unavailable. Choose another from the session list.')}</p>
        ) : !bridgeCfg ? (
          <div className="flex items-center gap-2 px-4 py-3 text-sm text-amber-600 dark:text-amber-400 bg-amber-50 dark:bg-amber-900/20 rounded-xl">
            <WifiOff size={14} />
            <span>{t('sessions.bridgeNotAvailable', 'Bridge not available. Enable [bridge] in config.toml to chat from web.')}</span>
          </div>
        ) : bridgeStatus === 'disconnected' || bridgeStatus === 'error' ? (
          <div className="flex items-center gap-2 px-4 py-3 text-sm text-amber-600 dark:text-amber-400 bg-amber-50 dark:bg-amber-900/20 rounded-xl">
            <WifiOff size={14} />
            <span>{t('sessions.bridgeDisconnected', 'Bridge disconnected.')}</span>
          </div>
        ) : (
          <div className="flex items-center gap-2 px-4 py-3 text-sm text-gray-400 bg-gray-50 dark:bg-gray-800/50 rounded-xl">
            <Loader2 size={14} className="animate-spin" />
            <span>{t('sessions.bridgeConnecting', 'Connecting to bridge...')}</span>
          </div>
        )}
      </div>

      {/* Same-role session drawer: switch, open the role's Web session, start a new one */}
      <RoleSessionDrawer
        open={drawerOpen}
        onClose={() => setDrawerOpen(false)}
        sessions={roleSessions}
        currentSessionId={session?.id || ''}
        onSelect={switchToSession}
        onNewSession={handleNewSession}
        onOpenWebSession={webMode ? undefined : openWebSession}
      />

      {newSessionView && newSessionView.project === project && newSessionView.key === sessionKey &&
        newSessionView.viewedId === (session?.id || '') &&
        <NewSessionDialog project={newSessionView.project} sessionKey={newSessionView.key} viewedId={newSessionView.viewedId}
          activeHref={sid => `/sessions/${encodeURIComponent(project)}/${encodeURIComponent(sid)}${search}`}
          send={resetSession} onClose={() => setNewSessionView(undefined)}
          onCreated={newId => {
            setNewSessionView(undefined);
            if (webMode) void fetchSession();
            else switchToSession({ id: newId });
          }} />}

      {/* Slash command result panel */}
      <CommandResultPanel
        result={cmdResult}
        onClose={() => setCmdResult(null)}
        onCardAction={handleCardAction}
      />
    </div>
  );
}
