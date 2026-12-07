import { useLayoutEffect, useRef, useState } from 'react';
import { getSession, type SessionDetail } from '@/api/sessions';

export const HISTORY_PAGE_SIZE = 200;

export function historyRows(detail: SessionDetail) {
  const start = detail.history_start ?? detail.history_count - detail.history.length;
  return detail.history.map((entry, i) => ({
    ...entry,
    id: `hist-${start + i}`,
    role: entry.role as 'user' | 'assistant',
    format: 'markdown' as const,
  }));
}

export function useEarlierHistory(project: string | undefined, detail: SessionDetail | null) {
  const viewport = useRef<HTMLDivElement>(null);
  const readingEarlier = useRef(false);
  const request = useRef<object | null>(null);
  const anchor = useRef<{ element: HTMLElement; top: number } | null>(null);
  const [rows, setRows] = useState<ReturnType<typeof historyRows>>([]);
  const [before, setBefore] = useState(0);
  const [status, setStatus] = useState<'idle' | 'loading' | 'error'>('idle');

  useLayoutEffect(() => {
    readingEarlier.current = false;
    setRows([]);
    setBefore(detail?.history_start ?? 0);
    setStatus('idle');
    return () => { request.current = null; anchor.current = null; };
  }, [project, detail]);

  useLayoutEffect(() => {
    const saved = anchor.current;
    if (saved && viewport.current?.contains(saved.element)) {
      viewport.current.scrollTop += saved.element.getBoundingClientRect().top - saved.top;
    }
    anchor.current = null;
  }, [rows]);

  async function load() {
    if (!project || !detail || !before || request.current) return;
    readingEarlier.current = true;
    const pending = {};
    request.current = pending;
    setStatus('loading');
    try {
      const page = await getSession(project, detail.id, HISTORY_PAGE_SIZE, before);
      if (request.current !== pending) return;
      if (page.history_start === undefined || page.history_start + page.history.length !== before) {
        throw new Error('Unexpected history range');
      }
      const container = viewport.current;
      if (container) {
        const top = container.getBoundingClientRect().top;
        const element = Array.from(container.querySelectorAll<HTMLElement>('[data-history-row]'))
          .find(row => row.getBoundingClientRect().bottom > top);
        if (element) anchor.current = { element, top: element.getBoundingClientRect().top };
      }
      const earlier = historyRows(page);
      setRows(previous => [...earlier, ...previous]);
      setBefore(page.history_start);
      setStatus('idle');
    } catch {
      if (request.current === pending) setStatus('error');
    } finally {
      if (request.current === pending) request.current = null;
    }
  }
  function onScroll() {
    const container = viewport.current;
    if (container && container.scrollHeight - container.clientHeight - container.scrollTop < 8) {
      readingEarlier.current = false;
    }
  }
  return { viewport, readingEarlier, onScroll, rows, before, status, load };
}
