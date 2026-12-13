// Where to land after login. `next` comes from the URL the bridge prints (or from the path
// ProtectedRoute remembers), so only a same-site absolute path is allowed: an absolute URL or a
// protocol-relative `//host` would send the browser off-site right after a login.
export function sameSitePath(next: string | null | undefined): string {
  if (!next) return '/roles';
  if (!next.startsWith('/') || next.startsWith('//')) return '/roles';
  return next;
}
// A `/dsh/` target (the proxy's sign-in hop, #3149) is not an SPA route: it needs a full load with the
// panel token as `?token=`, which the DSH proxy trades for its /dsh/ cookie and then drops from the URL.
// Returns that URL, or null when `next` is an ordinary SPA path.
export function dshHandoffUrl(next: string | null | undefined, token: string): string | null {
  const path = sameSitePath(next);
  if (!path.startsWith('/dsh/') || !token) return null;
  // Parsed, so `/dsh/../x` cannot carry the token elsewhere and the token stays ahead of any `#`.
  const target = new URL(path, window.location.origin);
  if (!target.pathname.startsWith('/dsh/')) return null;
  target.searchParams.set('token', token);
  return target.pathname + target.search + target.hash;
}
