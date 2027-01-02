import { Fragment, useCallback, useEffect, useMemo, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import {
  AlertOctagon,
  Check,
  CheckCircle2,
  Clock,
  ExternalLink,
  GitBranch,
  History,
  MessageSquarePlus,
  Pencil,
  Pin,
  RotateCcw,
  RotateCw,
  Send,
  ShieldAlert,
  ShieldCheck,
  Terminal,
  Trash2,
} from 'lucide-react';
import { Badge, Button, Card, EmptyState, Input, LoadingState, PageHeader, Textarea } from '@/components/ui';
import {
  createGitCheckpoint,
  createReviewNote,
  deleteReviewNote,
  getReviewDiff,
  openReviewEscape,
  rollbackGitCheckpoint,
  sendReviewNotesBatch,
  updateReviewChecks,
  updateReviewNote,
  type ReviewCheckGate,
  type ReviewDiffFile,
  type ReviewDiffLine,
  type ReviewDiffPayload,
  type ReviewEscapeResult,
  type ReviewNote,
} from '@/api/review';
import { cn, formatTime } from '@/lib/utils';

function gateVariant(status: ReviewCheckGate['status']): 'success' | 'warning' | 'danger' | 'default' {
  if (status === 'pass') return 'success';
  if (status === 'warn') return 'warning';
  if (status === 'fail') return 'danger';
  return 'default';
}

export default function ReviewPage() {
  const [searchParams] = useSearchParams();
  const projectParam = searchParams.get('project') || '';
  const repoParam = searchParams.get('repo') || '';

  const [data, setData] = useState<ReviewDiffPayload | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  // Inline note composer state
  const [composer, setComposer] = useState<{ file: string; line: number; side: 'add' | 'del' | 'context'; snippet: string } | null>(null);
  const [composerBody, setComposerBody] = useState('');
  const [editingNoteId, setEditingNoteId] = useState<string | null>(null);
  const [editingBody, setEditingBody] = useState('');

  // Batch Send N notes target controls
  const [targetRole, setTargetRole] = useState<'author' | 'reviewer' | 'rework'>('author');
  const [targetModel, setTargetModel] = useState('');
  const [sendingBatch, setSendingBatch] = useState(false);

  // Checks update drawer state
  const [showChecksForm, setShowChecksForm] = useState(false);
  const [authorModel, setAuthorModel] = useState('');
  const [reviewerModel, setReviewerModel] = useState('');
  const [reviewVerdict, setReviewVerdict] = useState('approved');
  const [testStatus, setTestStatus] = useState('passed');
  const [testCommand, setTestCommand] = useState('go test ./...');

  // Escape hatches: external IDE + Chat UI <-> Raw Terminal toggle
  const [editor, setEditor] = useState<'vscode' | 'cursor' | 'zed'>('vscode');
  const [escapeInfo, setEscapeInfo] = useState<ReviewEscapeResult | null>(null);
  const [terminalMode, setTerminalMode] = useState(false);

  // Turn checkpoints panel
  const [showCheckpoints, setShowCheckpoints] = useState(true);
  const [checkpointLabel, setCheckpointLabel] = useState('');
  const [busyAction, setBusyAction] = useState('');

  const load = useCallback(async () => {
    setLoading((prev) => (data === null ? true : prev));
    try {
      const payload = await getReviewDiff({ project: projectParam || undefined, repo: repoParam || undefined });
      setData(payload);
      setAuthorModel((prev) => prev || payload.checks.record.author_model || '');
      setReviewerModel((prev) => prev || payload.checks.record.reviewer_model || '');
      setReviewVerdict(payload.checks.record.review_verdict || 'approved');
      setTestStatus(payload.checks.record.test_status || 'passed');
      setTestCommand((prev) => payload.checks.record.test_command || prev);
      setError('');
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  }, [projectParam, repoParam]);

  useEffect(() => {
    void load();
  }, [load]);

  const pinnedNotes = useMemo(
    () => (data?.notes ?? []).filter((n) => n.status !== 'resolved'),
    [data?.notes],
  );

  const notesByLine = useMemo(() => {
    const map = new Map<string, ReviewNote[]>();
    for (const note of data?.notes ?? []) {
      const key = `${note.file}:${note.line}:${note.side}`;
      const list = map.get(key) ?? [];
      list.push(note);
      map.set(key, list);
    }
    return map;
  }, [data?.notes]);

  const handleCreateNote = async () => {
    if (!composer || !composerBody.trim()) return;
    setBusyAction('note-add');
    try {
      await createReviewNote({
        project: data?.project || projectParam || undefined,
        repo: repoParam || undefined,
        file: composer.file,
        line: composer.line,
        side: composer.side,
        snippet: composer.snippet,
        body: composerBody.trim(),
        author: reviewerModel || 'reviewer',
      });
      setComposer(null);
      setComposerBody('');
      setNotice('Pinned inline review note.');
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusyAction('');
    }
  };

  const handleSaveEdit = async (note: ReviewNote) => {
    if (!editingBody.trim()) return;
    setBusyAction(`edit-${note.id}`);
    try {
      await updateReviewNote({
        project: data?.project || projectParam || undefined,
        repo: repoParam || undefined,
        id: note.id,
        body: editingBody.trim(),
      });
      setEditingNoteId(null);
      setEditingBody('');
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusyAction('');
    }
  };

  const handleToggleResolve = async (note: ReviewNote) => {
    setBusyAction(`resolve-${note.id}`);
    try {
      const nextStatus = note.status === 'resolved' ? 'pinned' : 'resolved';
      await updateReviewNote({
        project: data?.project || projectParam || undefined,
        repo: repoParam || undefined,
        id: note.id,
        status: nextStatus,
      });
      setNotice(nextStatus === 'resolved' ? 'Note resolved.' : 'Note re-pinned.');
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusyAction('');
    }
  };

  const handleDeleteNote = async (note: ReviewNote) => {
    setBusyAction(`del-${note.id}`);
    try {
      await deleteReviewNote(note.id, data?.project || projectParam || undefined);
      setNotice('Note deleted.');
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusyAction('');
    }
  };

  const handleSendBatch = async () => {
    if (pinnedNotes.length === 0) return;
    setSendingBatch(true);
    try {
      const pkt = await sendReviewNotesBatch({
        project: data?.project || projectParam || undefined,
        repo: repoParam || undefined,
        target_role: targetRole,
        target_model: targetModel.trim() || undefined,
      });
      setNotice(`Sent ${pkt.notes.length} pinned note(s) in batch ${pkt.id} to ${pkt.target_role}${pkt.target_model ? ` (${pkt.target_model})` : ''}.`);
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSendingBatch(false);
    }
  };

  const handleUpdateChecks = async () => {
    setBusyAction('checks');
    try {
      await updateReviewChecks({
        project: data?.project || projectParam || undefined,
        repo: repoParam || undefined,
        author_model: authorModel.trim() || undefined,
        reviewer_model: reviewerModel.trim() || undefined,
        review_verdict: reviewVerdict,
        test_status: testStatus,
        test_command: testCommand.trim() || undefined,
      });
      setShowChecksForm(false);
      setNotice('Updated merge gate checks.');
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusyAction('');
    }
  };

  const handleCreateCheckpoint = async () => {
    setBusyAction('cp-create');
    try {
      const cp = await createGitCheckpoint({
        project: data?.project || projectParam || undefined,
        repo: repoParam || undefined,
        label: checkpointLabel.trim() || 'manual review snapshot',
      });
      setCheckpointLabel('');
      setNotice(`Saved private checkpoint ${cp.ref}.`);
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusyAction('');
    }
  };

  const handleRollback = async (ref: string) => {
    setBusyAction(`rb-${ref}`);
    try {
      const res = await rollbackGitCheckpoint({
        project: data?.project || projectParam || undefined,
        repo: repoParam || undefined,
        ref,
      });
      setNotice(`Rolled back worktree to ${res.target_ref} (restored ${res.restored_files} file(s); safety snapshot saved).`);
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusyAction('');
    }
  };

  const handleOpenIDE = async (file?: string, line?: number) => {
    setBusyAction('escape-ide');
    try {
      const res = await openReviewEscape({
        project: data?.project || projectParam || undefined,
        repo: repoParam || undefined,
        editor,
        file,
        line,
      });
      setEscapeInfo(res);
      setNotice(`External IDE URI ready: ${res.ide_uri}`);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusyAction('');
    }
  };

  const renderDiffLine = (file: ReviewDiffFile, line: ReviewDiffLine, idx: number) => {
    if (line.type === 'hunk') {
      return (
        <tr key={`${file.path}-h-${idx}`} className="bg-surface-sunken/80 font-mono text-[11px] text-ink-mute">
          <td colSpan={4} className="px-3 py-1">{line.content}</td>
        </tr>
      );
    }
    const lineNum = line.type === 'del' ? (line.old_line ?? 0) : (line.new_line ?? line.old_line ?? 0);
    const side: 'add' | 'del' | 'context' = line.type === 'del' ? 'del' : line.type === 'add' ? 'add' : 'context';
    const lineNotes = notesByLine.get(`${file.path}:${lineNum}:${side}`) ?? [];
    const isComposing = composer?.file === file.path && composer?.line === lineNum && composer?.side === side;

    return (
      <Fragment key={`${file.path}-${side}-${lineNum}-${idx}`}>
        <tr
          className={cn(
            'group font-mono text-xs leading-5',
            line.type === 'add' && 'bg-emerald-500/10 text-emerald-950 dark:text-emerald-200',
            line.type === 'del' && 'bg-red-500/10 text-red-950 dark:text-red-200',
          )}
          data-testid={`diff-line-${file.path}-${lineNum}`}
        >
          <td className="w-10 select-none px-2 py-0.5 text-right text-[11px] text-ink-mute">{line.old_line || ''}</td>
          <td className="w-10 select-none px-2 py-0.5 text-right text-[11px] text-ink-mute">{line.new_line || ''}</td>
          <td className="w-8 px-1 py-0.5 text-center">
            {lineNum > 0 && (
              <button
                type="button"
                aria-label={`Add note on ${file.path}:${lineNum}`}
                data-testid={`add-note-btn-${lineNum}`}
                onClick={() => {
                  setComposer({ file: file.path, line: lineNum, side, snippet: line.content });
                  setComposerBody('');
                }}
                className="inline-flex h-5 w-5 items-center justify-center rounded bg-accent/15 text-accent-text opacity-70 transition-opacity hover:bg-accent hover:text-white group-hover:opacity-100"
              >
                <MessageSquarePlus size={12} />
              </button>
            )}
          </td>
          <td className="whitespace-pre-wrap break-all px-2 py-0.5">
            <span className="mr-1 select-none opacity-60">{line.type === 'add' ? '+' : line.type === 'del' ? '-' : ' '}</span>
            {line.content}
          </td>
        </tr>

        {lineNotes.map((note) => (
          <tr key={note.id} className="bg-surface-raised">
            <td colSpan={4} className="px-3 py-2">
              <div
                data-testid={`review-note-${note.id}`}
                className={cn(
                  'rounded-control border p-3 text-xs',
                  note.status === 'resolved'
                    ? 'border-hairline bg-surface-sunken/50 opacity-75'
                    : 'border-amber-500/40 bg-amber-500/5',
                )}
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <Badge variant={note.status === 'resolved' ? 'success' : 'warning'}>
                      {note.status === 'resolved' ? (
                        <span className="inline-flex items-center gap-1"><Check size={11} />Resolved</span>
                      ) : (
                        <span className="inline-flex items-center gap-1"><Pin size={11} />Pinned</span>
                      )}
                    </Badge>
                    <span className="font-mono text-ink-soft">{note.file}:{note.line}</span>
                    {note.author && <span className="text-ink-mute">· {note.author}</span>}
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <Button
                      size="sm"
                      variant="secondary"
                      data-testid={`edit-note-${note.id}`}
                      onClick={() => { setEditingNoteId(note.id); setEditingBody(note.body); }}
                    >
                      <Pencil size={12} />Edit
                    </Button>
                    <Button
                      size="sm"
                      variant={note.status === 'resolved' ? 'secondary' : 'primary'}
                      data-testid={`resolve-note-${note.id}`}
                      disabled={busyAction === `resolve-${note.id}`}
                      onClick={() => void handleToggleResolve(note)}
                    >
                      <CheckCircle2 size={12} />{note.status === 'resolved' ? 'Re-pin' : 'Resolve'}
                    </Button>
                    <Button
                      size="sm"
                      variant="secondary"
                      data-testid={`delete-note-${note.id}`}
                      disabled={busyAction === `del-${note.id}`}
                      onClick={() => void handleDeleteNote(note)}
                    >
                      <Trash2 size={12} />
                    </Button>
                  </div>
                </div>

                {editingNoteId === note.id ? (
                  <div className="mt-2 space-y-2">
                    <Textarea
                      value={editingBody}
                      rows={2}
                      onChange={(e) => setEditingBody(e.target.value)}
                      data-testid={`edit-note-input-${note.id}`}
                    />
                    <div className="flex gap-2">
                      <Button size="sm" onClick={() => void handleSaveEdit(note)} data-testid={`save-note-${note.id}`}>Save</Button>
                      <Button size="sm" variant="secondary" onClick={() => setEditingNoteId(null)}>Cancel</Button>
                    </div>
                  </div>
                ) : (
                  <p className="mt-2 whitespace-pre-wrap text-[13px] text-ink">{note.body}</p>
                )}
              </div>
            </td>
          </tr>
        ))}

        {isComposing && (
          <tr className="bg-surface-raised">
            <td colSpan={4} className="px-3 py-2">
              <div className="space-y-2 rounded-control border border-accent/40 bg-surface p-3" data-testid="note-composer">
                <div className="text-xs font-medium text-ink">
                  Add pinned note at <span className="font-mono">{composer.file}:{composer.line}</span>
                </div>
                <Textarea
                  value={composerBody}
                  rows={2}
                  placeholder="Describe the change needed on this line..."
                  onChange={(e) => setComposerBody(e.target.value)}
                  data-testid="note-composer-input"
                />
                <div className="flex gap-2">
                  <Button
                    size="sm"
                    disabled={!composerBody.trim() || busyAction === 'note-add'}
                    onClick={() => void handleCreateNote()}
                    data-testid="note-composer-submit"
                  >
                    <Pin size={12} />Pin Note
                  </Button>
                  <Button size="sm" variant="secondary" onClick={() => setComposer(null)}>Cancel</Button>
                </div>
              </div>
            </td>
          </tr>
        )}
      </Fragment>
    );
  };

  return (
    <div className="space-y-5 overflow-x-hidden" data-testid="review-page">
      <PageHeader
        title="Cross-Model Review & Checks"
        description={data ? `${data.project} · ${data.branch || 'HEAD'} @ ${data.head || 'working tree'}` : 'Line-level diff notes, Checks merge gate, and turn checkpoints'}
        icon={GitBranch}
        actions={
          <div className="flex flex-wrap items-center gap-2" data-testid="review-escape-bar">
            <select
              aria-label="External IDE"
              value={editor}
              onChange={(e) => setEditor(e.target.value as 'vscode' | 'cursor' | 'zed')}
              className="h-9 rounded-control border border-hairline bg-surface px-2 text-xs text-ink"
              data-testid="escape-editor-select"
            >
              <option value="vscode">VS Code</option>
              <option value="cursor">Cursor</option>
              <option value="zed">Zed</option>
            </select>
            <Button
              size="sm"
              variant="secondary"
              onClick={() => void handleOpenIDE()}
              disabled={busyAction === 'escape-ide'}
              data-testid="escape-open-ide"
            >
              <ExternalLink size={14} />Open in IDE
            </Button>
            <Button
              size="sm"
              variant={terminalMode ? 'primary' : 'secondary'}
              onClick={() => setTerminalMode((v) => !v)}
              data-testid="escape-terminal-toggle"
            >
              <Terminal size={14} />{terminalMode ? 'Back to Review UI' : 'Raw Terminal'}
            </Button>
            <Button size="sm" variant="secondary" onClick={() => void load()}>
              <RotateCw size={14} />Refresh
            </Button>
          </div>
        }
      />

      {error && (
        <div className="rounded-card border border-red-500/40 bg-red-500/10 px-3 py-2 text-sm text-red-700 dark:text-red-300" role="alert">
          {error}
        </div>
      )}
      {notice && (
        <div className="break-all rounded-card border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-sm text-emerald-800 dark:text-emerald-200" role="status" data-testid="review-notice">
          {notice}
        </div>
      )}

      {escapeInfo && (
        <div data-testid="escape-ide-banner">
          <Card className="flex flex-wrap items-center justify-between gap-2 p-3 text-xs">
            <div className="min-w-0">
              <span className="font-medium text-ink">External IDE link: </span>
              <a href={escapeInfo.ide_uri} className="break-all font-mono text-accent-text hover:underline">{escapeInfo.ide_uri}</a>
            </div>
            <Link to={escapeInfo.terminal_route} className="text-accent-text hover:underline">Open Session Stream</Link>
          </Card>
        </div>
      )}

      {terminalMode && data && (
        <div
          data-testid="raw-terminal-panel"
          className="space-y-3 overflow-x-hidden rounded-card border border-white/10 bg-[#0d1117] p-4 font-mono text-xs text-emerald-300 shadow-ui-1"
        >
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-white/10 pb-2">
            <span className="flex items-center gap-2 font-semibold text-white">
              <Terminal size={14} />Raw Terminal Drill-Down ({data.project})
            </span>
            <Link to={`/sessions/${data.project}`} className="text-sky-400 hover:underline">
              Open live session terminal →
            </Link>
          </div>
          <div className="break-all whitespace-pre-wrap">$ cd {JSON.stringify(data.repo_dir)}</div>
          <div className="break-all whitespace-pre-wrap">$ git status -sb # branch: {data.branch} ({data.head})</div>
          <div className="break-all whitespace-pre-wrap">Changed files: {data.files.length} (+{data.additions} / -{data.deletions}) · Pinned notes: {pinnedNotes.length} · Checkpoints: {data.checkpoints.length}</div>
        </div>
      )}

      {loading && !data ? (
        <LoadingState />
      ) : !data ? (
        <EmptyState icon={GitBranch} message="No review repository available" hint="Open a project with an active Git worktree to inspect diffs, checks, and turn checkpoints." />
      ) : (
        <>
          {/* Checks Merge Gate Card */}
          <div data-testid="checks-merge-gate">
          <Card className="space-y-4 p-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex items-center gap-2">
                {data.checks.ready_to_merge ? (
                  <ShieldCheck size={20} className="text-emerald-600 dark:text-emerald-400" />
                ) : (
                  <ShieldAlert size={20} className="text-red-600 dark:text-red-400" />
                )}
                <div>
                  <h2 className="text-base font-semibold text-ink">Checks Merge Gate</h2>
                  <p className="text-xs text-ink-soft">
                    4 required gates: cross-model review, test run, unresolved notes, diff size
                  </p>
                </div>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <span data-testid="merge-gate-status">
                  <Badge variant={data.checks.ready_to_merge ? 'success' : 'danger'}>
                    {data.checks.ready_to_merge
                      ? 'Ready to Merge'
                      : `Blocked (${data.checks.blockers.length} Blocker${data.checks.blockers.length === 1 ? '' : 's'})`}
                  </Badge>
                </span>
                <Button size="sm" variant="secondary" onClick={() => setShowChecksForm((v) => !v)} data-testid="toggle-checks-form">
                  {showChecksForm ? 'Close' : 'Record Verdict / Tests'}
                </Button>
              </div>
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
              {data.checks.gates.map((gate) => (
                <div
                  key={gate.key}
                  data-testid={`check-gate-${gate.key}`}
                  className={cn(
                    'rounded-control border p-3',
                    gate.blocker ? 'border-red-500/40 bg-red-500/5' : 'border-hairline bg-surface-sunken/40',
                  )}
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-semibold text-ink">{gate.label}</span>
                    {gate.blocker ? (
                      <span data-testid="gate-blocker-badge">
                        <Badge variant="danger">
                          <span className="inline-flex items-center gap-1"><AlertOctagon size={11} />Blocker</span>
                        </Badge>
                      </span>
                    ) : (
                      <Badge variant={gateVariant(gate.status)}>{gate.status.toUpperCase()}</Badge>
                    )}
                  </div>
                  <p className="mt-1.5 text-xs text-ink-soft">{gate.summary}</p>
                  {gate.detail && <p className="mt-1 text-[11px] text-ink-mute">{gate.detail}</p>}
                </div>
              ))}
            </div>

            {showChecksForm && (
              <div className="grid grid-cols-1 gap-3 rounded-control border border-hairline bg-surface-sunken/40 p-3 sm:grid-cols-3" data-testid="checks-form">
                <Input label="Author Model" value={authorModel} onChange={(e) => setAuthorModel(e.target.value)} placeholder="e.g. model-a" data-testid="checks-author-model" />
                <Input label="Reviewer Model" value={reviewerModel} onChange={(e) => setReviewerModel(e.target.value)} placeholder="e.g. model-b" data-testid="checks-reviewer-model" />
                <div className="space-y-1">
                  <label className="block text-xs font-medium text-ink-soft">Review Verdict</label>
                  <select
                    value={reviewVerdict}
                    onChange={(e) => setReviewVerdict(e.target.value)}
                    className="h-9 w-full rounded-control border border-hairline bg-surface px-2 text-xs text-ink"
                    data-testid="checks-verdict-select"
                  >
                    <option value="pending">Pending</option>
                    <option value="approved">Approved</option>
                    <option value="changes_requested">Changes Requested</option>
                  </select>
                </div>
                <div className="space-y-1">
                  <label className="block text-xs font-medium text-ink-soft">Test Status</label>
                  <select
                    value={testStatus}
                    onChange={(e) => setTestStatus(e.target.value)}
                    className="h-9 w-full rounded-control border border-hairline bg-surface px-2 text-xs text-ink"
                    data-testid="checks-test-select"
                  >
                    <option value="pending">Pending</option>
                    <option value="passed">Passed</option>
                    <option value="failed">Failed</option>
                  </select>
                </div>
                <Input label="Test Command" value={testCommand} onChange={(e) => setTestCommand(e.target.value)} data-testid="checks-test-cmd" />
                <div className="flex items-end">
                  <Button size="sm" onClick={() => void handleUpdateChecks()} disabled={busyAction === 'checks'} data-testid="checks-submit-btn">
                    Save Checks
                  </Button>
                </div>
              </div>
            )}
          </Card>
          </div>

          {/* Batch Send N Notes Bar */}
          <div data-testid="batch-send-bar">
          <Card className="flex flex-wrap items-center justify-between gap-3 p-3">
            <div className="flex flex-wrap items-center gap-2 text-sm">
              <span data-testid="pinned-notes-count">
                <Badge variant={pinnedNotes.length > 0 ? 'warning' : 'success'}>
                  {pinnedNotes.length} pinned note{pinnedNotes.length === 1 ? '' : 's'}
                </Badge>
              </span>
              <span className="text-xs text-ink-soft">Bundle unresolved line notes into one dispatch to prevent back-and-forth churn.</span>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <select
                aria-label="Dispatch target role"
                value={targetRole}
                onChange={(e) => setTargetRole(e.target.value as 'author' | 'reviewer' | 'rework')}
                className="h-9 rounded-control border border-hairline bg-surface px-2 text-xs text-ink"
                data-testid="batch-target-role"
              >
                <option value="author">Original Author</option>
                <option value="reviewer">Cross-Model Reviewer</option>
                <option value="rework">Rework Model</option>
              </select>
              <input
                type="text"
                value={targetModel}
                onChange={(e) => setTargetModel(e.target.value)}
                placeholder="Model override (optional)"
                className="h-9 w-40 rounded-control border border-hairline bg-surface px-2.5 text-xs text-ink"
                data-testid="batch-target-model"
              />
              <Button
                size="sm"
                disabled={pinnedNotes.length === 0 || sendingBatch}
                onClick={() => void handleSendBatch()}
                data-testid="send-notes-batch-btn"
              >
                <Send size={13} />Send {pinnedNotes.length} note{pinnedNotes.length === 1 ? '' : 's'}
              </Button>
            </div>
          </Card>
          </div>

          {/* Turn-Level Private Git Ref Checkpoints */}
          <div data-testid="checkpoints-panel">
          <Card className="space-y-3 p-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <button
                type="button"
                onClick={() => setShowCheckpoints((v) => !v)}
                className="flex items-center gap-2 text-sm font-semibold text-ink"
              >
                <History size={16} />Turn Checkpoints ({data.checkpoints.length})
              </button>
              <div className="flex flex-wrap items-center gap-2">
                <input
                  type="text"
                  value={checkpointLabel}
                  onChange={(e) => setCheckpointLabel(e.target.value)}
                  placeholder="Snapshot label..."
                  className="h-8 w-44 rounded-control border border-hairline bg-surface px-2 text-xs text-ink"
                  data-testid="checkpoint-label-input"
                />
                <Button size="sm" variant="secondary" onClick={() => void handleCreateCheckpoint()} disabled={busyAction === 'cp-create'} data-testid="checkpoint-create-btn">
                  Save Snapshot
                </Button>
              </div>
            </div>

            {showCheckpoints && (
              data.checkpoints.length === 0 ? (
                <p className="text-xs text-ink-soft">No private turn checkpoints yet (`refs/bothouse/checkpoints/...`).</p>
              ) : (
                <ul className="divide-y divide-hairline">
                  {data.checkpoints.map((cp) => (
                    <li key={cp.ref} className="flex flex-wrap items-center justify-between gap-2 py-2 text-xs" data-testid="checkpoint-row">
                      <div className="min-w-0">
                        <div className="font-medium text-ink">{cp.label || cp.turn_id || 'Turn snapshot'}</div>
                        <div className="flex flex-wrap items-center gap-2 font-mono text-[11px] text-ink-mute">
                          <span className="truncate">{cp.ref}</span>
                          <span>· {cp.files_count} files</span>
                          <span className="inline-flex items-center gap-1"><Clock size={10} />{formatTime(cp.created_at)}</span>
                        </div>
                      </div>
                      <Button
                        size="sm"
                        variant="secondary"
                        disabled={busyAction === `rb-${cp.ref}`}
                        onClick={() => void handleRollback(cp.ref)}
                        data-testid="checkpoint-rollback-btn"
                      >
                        <RotateCcw size={12} />Rollback
                      </Button>
                    </li>
                  ))}
                </ul>
              )
            )}
          </Card>
          </div>

          {/* Diff Files & Line Annotations */}
          {data.files.length === 0 ? (
            <EmptyState icon={CheckCircle2} message="Working tree matches HEAD" hint="No unstaged or untracked diffs to review right now." />
          ) : (
            <div className="space-y-4">
              {data.files.map((file) => (
                <div key={file.path} data-testid={`diff-file-${file.path}`}>
                <Card className="overflow-hidden">
                  <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline bg-surface-sunken/60 px-3 py-2 text-xs">
                    <div className="flex items-center gap-2">
                      <span className="font-mono font-semibold text-ink">{file.path}</span>
                      <Badge variant="default">{file.status}</Badge>
                      <span className="font-mono text-emerald-700 dark:text-emerald-400">+{file.additions}</span>
                      <span className="font-mono text-red-700 dark:text-red-400">-{file.deletions}</span>
                    </div>
                    <Button size="sm" variant="secondary" onClick={() => void handleOpenIDE(file.path, 1)}>
                      <ExternalLink size={12} />Open file in IDE
                    </Button>
                  </div>
                  <div className="overflow-x-auto">
                    <table className="w-full border-collapse">
                      <tbody>{file.lines.map((line, idx) => renderDiffLine(file, line, idx))}</tbody>
                    </table>
                  </div>
                </Card>
                </div>
              ))}
            </div>
          )}
        </>
      )}
    </div>
  );
}
