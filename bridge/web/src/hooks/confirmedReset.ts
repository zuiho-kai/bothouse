import type { ResetTarget } from '@/api/sessionReset';

let sequence = 0;

// Old Bridge versions ignore this frame type. Never downgrade it to a plain /new.
export function confirmedReset(socket: WebSocket | null, project: string, target: ResetTarget): Promise<string | null> {
  if (!socket || socket.readyState !== WebSocket.OPEN) return Promise.reject(new Error('Disconnected'));
  const id = `web-reset-${Date.now()}-${++sequence}`;
  return new Promise((resolve, reject) => {
    const cleanup = () => {
      clearTimeout(timer);
      socket.removeEventListener('message', message);
      socket.removeEventListener('close', lost);
    };
    const lost = () => { cleanup(); reject(new Error('Reset result unavailable')); };
    const message = (event: MessageEvent) => {
      let reply;
      try { reply = JSON.parse(event.data); } catch { return; }
      if (reply?.type !== 'session_reset_result' || reply.msg_id !== id ||
          reply.project !== project || reply.session_key !== target.session_key) return;
      cleanup();
      if (reply.ok === false) resolve(null);
      else if (reply.ok === true && typeof reply.active_session_id === 'string' && reply.active_session_id) resolve(reply.active_session_id);
      else reject(new Error('Invalid reset result'));
    };
    const timer = setTimeout(lost, 150_000);
    socket.addEventListener('message', message);
    socket.addEventListener('close', lost);
    try {
      socket.send(JSON.stringify({
        type: 'confirmed_new_session', msg_id: id, project, session_key: target.session_key,
        user_id: 'web-admin', user_name: 'Web Admin', reply_ctx: target.session_key,
        content: '/new', reset_target: target,
      }));
    } catch { lost(); }
  });
}
